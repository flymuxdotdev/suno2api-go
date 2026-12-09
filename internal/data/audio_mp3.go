package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	mp3codec "github.com/daniel-sullivan/go-mediatoolkit/codec/mp3"
	"github.com/daniel-sullivan/go-mediatoolkit/mutations"
	"github.com/daniel-sullivan/go-mediatoolkit/resample"
	"github.com/go-kratos/kratos/v3/log"
)

const (
	// mp3BitRate and mp3Quality select up to 192 kbps CBR Joint Stereo/Mono
	// encoding (192 kbps for MPEG-1 32-48 kHz; capped by MPEG-2 at 160 kbps and
	// MPEG-2.5 at 64 kbps), matching Suno's compressed playback quality while
	// keeping duration seeking compatible with players that mishandle VBR.
	mp3BitRate            = 192000
	mp3Quality            = 3
	mp3FallbackSampleRate = 48000
)

// errMP3EncoderNotCompiled says this build does not encode MP3.
var errMP3EncoderNotCompiled = errors.New("this build does not encode MP3; build with -tags mp3lame")

// MP3EncodingEnabled reports whether this build encodes MP3 (requires -tags mp3lame).
func MP3EncodingEnabled() bool { return mp3EncoderCompiled }

// ToMP3 decodes input (m4a/opus/aac, wav, flac, ogg, webm, mp3) and streams a
// full-length CBR MP3 (192 kbps for MPEG-1 32-48 kHz; capped at 160 kbps for
// MPEG-2 and 64 kbps for MPEG-2.5) preserving mono/stereo layout and legal MPEG
// sample rates (downmixing >2 channels to stereo and resampling non-MPEG rates
// to 48 kHz). It fails instead of silently truncating when audio exceeds
// maxRangeDecodeSeconds (15 minutes).
func (audioConverter) ToMP3(ctx context.Context, input []byte, ext string) ([]byte, error) {
	return toMP3WithLimit(ctx, input, ext, maxRangeDecodeSeconds)
}

func toMP3WithLimit(ctx context.Context, input []byte, ext string, maxSeconds float64) (mp3Bytes []byte, err error) {
	if !mp3EncoderCompiled {
		return nil, errMP3EncoderNotCompiled
	}
	if len(input) == 0 {
		return nil, errors.New("audio is empty")
	}
	defer func() {
		if p := recover(); p != nil {
			log.Warn("audio codec faulted during mp3 transcode", "err", p)
			mp3Bytes, err = nil, fmt.Errorf("%w: %v", errDecoderFault, p)
		}
	}()

	dec, format, err := openAudioDecoder(input, ext)
	if err != nil {
		return nil, err
	}
	buf := make([]float64, decodeChunk)
	audio, rerr := dec.Read(buf)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
	}
	rate, channels := dec.SampleRate(), dec.Channels()
	if channels < 1 || channels > maxChannels || rate < minSampleRate || rate > maxSampleRate {
		return nil, unsupportedAudio(fmt.Sprintf("%d Hz audio with %d channels", rate, channels))
	}
	maxFrames := int(maxSeconds * float64(rate))
	if maxFrames < 1 {
		maxFrames = 1
	}

	outChannels := channels
	if outChannels > 2 {
		outChannels = 2
	}
	outRate := rate
	if !isMPEGSampleRate(outRate) {
		outRate = mp3FallbackSampleRate
	}
	targetBitRate := mp3BitRateForSampleRate(outRate)

	var outBuf bytes.Buffer
	enc, err := mp3codec.NewEncoder(
		&outBuf,
		outRate,
		outChannels,
		mp3codec.WithBitRate(targetBitRate),
		mp3codec.WithQuality(mp3Quality),
	)
	if err != nil {
		return nil, fmt.Errorf("initialize mp3 encoder (%d Hz, %d ch): %w", outRate, outChannels, err)
	}

	var (
		resampler   resample.Converter
		resampRatio resample.Ratio
		resampOut   []float64
		foldBuf     []float64
	)
	if outRate != rate {
		resampRatio = resample.Ratio{InputRate: rate, OutputRate: outRate}
		resampler, err = resample.New(resample.SincMediumQuality, outChannels)
		if err != nil {
			return nil, fmt.Errorf("initialize resampler (%d -> %d Hz): %w", rate, outRate, err)
		}
		defer resampler.Close()
		// Keep output buffer strictly below go-mediatoolkit/resample's 256-frame
		// parallel threshold so Process never spawns unrecovered goroutines.
		resampOut = make([]float64, resampleChunkFrames*outChannels)
	}

	writeEncoded := func(samples []float64) error {
		if len(samples) == 0 {
			return nil
		}
		sanitizeSamples(samples)
		_, werr := enc.Write(mutations.Audio{
			Data:       samples,
			SampleRate: outRate,
			Channels:   outChannels,
		})
		return werr
	}

	pumpResampler := func(samples []float64, endOfInput bool) error {
		inPos := 0
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			d := &resample.Data{
				DataIn:     samples[inPos:],
				DataOut:    resampOut,
				EndOfInput: endOfInput,
				Ratio:      resampRatio,
			}
			if err := resampler.Process(d); err != nil {
				return fmt.Errorf("resampling %d Hz audio to %d Hz: %w", rate, outRate, err)
			}
			inPos += d.InputFramesUsed * outChannels
			if d.OutputFramesGen > 0 {
				if err := writeEncoded(resampOut[:d.OutputFramesGen*outChannels]); err != nil {
					return err
				}
			}
			if !endOfInput && inPos >= len(samples) {
				break
			}
			if d.InputFramesUsed == 0 && d.OutputFramesGen == 0 {
				break
			}
		}
		return nil
	}

	seenFrames := 0
	exceededErr := fmt.Errorf("audio exceeds maximum %.0f-second MP3 transcode limit", maxSeconds)
	consume := func(in []float64) error {
		frames := len(in) / channels
		if frames == 0 {
			return nil
		}
		if seenFrames+frames > maxFrames {
			return exceededErr
		}
		n := frames * channels
		samples := in[:n]
		if channels > 2 {
			foldBuf = foldToStereo(foldBuf[:0], samples, channels)
			samples = foldBuf
		}
		sanitizeSamples(samples)
		if resampler != nil {
			if err := pumpResampler(samples, false); err != nil {
				return err
			}
		} else {
			if err := writeEncoded(samples); err != nil {
				return err
			}
		}
		seenFrames += frames
		return nil
	}

	alignedChunk := (len(buf) / channels) * channels
	if err := consume(audio.Data); err != nil {
		return nil, err
	}
	for seenFrames < maxFrames && rerr == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := alignedChunk
		if rem := (maxFrames - seenFrames) * channels; rem < want {
			want = rem
		}
		if audio, rerr = dec.Read(buf[:want]); rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
		}
		if err := consume(audio.Data); err != nil {
			return nil, err
		}
	}
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
	}
	if seenFrames == maxFrames && rerr == nil {
		probe, perr := dec.Read(buf[:channels])
		if perr != nil && !errors.Is(perr, io.EOF) {
			return nil, fmt.Errorf("the %s file could not be decoded: %w", format, perr)
		}
		if len(probe.Data)/channels > 0 {
			return nil, exceededErr
		}
	}
	if seenFrames == 0 {
		return nil, errors.New("audio has no decodable samples")
	}
	if resampler != nil {
		if err := pumpResampler(nil, true); err != nil {
			return nil, err
		}
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("finalize mp3 stream: %w", err)
	}
	if outBuf.Len() == 0 {
		return nil, errors.New("mp3 encoder produced empty output")
	}
	return outBuf.Bytes(), nil
}

// isMPEGSampleRate reports whether rate is a legal MPEG-1/2/2.5 Layer III rate.
func isMPEGSampleRate(rate int) bool {
	switch rate {
	case 8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000:
		return true
	default:
		return false
	}
}

// mp3BitRateForSampleRate clamps the target CBR bitrate to the legal MPEG
// Layer III ceiling for rate so LAME never silently downgrades it:
//   - MPEG-1 (32/44.1/48 kHz): 192 kbps
//   - MPEG-2 (16/22.05/24 kHz): 160 kbps max
//   - MPEG-2.5 (8/11.025/12 kHz): 64 kbps max
func mp3BitRateForSampleRate(rate int) int {
	switch {
	case rate >= 32000:
		return mp3BitRate
	case rate >= 16000:
		return min(mp3BitRate, 160000)
	default:
		return min(mp3BitRate, 64000)
	}
}

// foldToStereo downmixes >2-channel interleaved frames into stereo by averaging
// even-indexed channels into Left and odd-indexed channels into Right.
func foldToStereo(dst, interleaved []float64, channels int) []float64 {
	frames := len(interleaved) / channels
	leftCount := (channels + 1) / 2
	rightCount := channels / 2
	for i := range frames {
		base := i * channels
		var lSum, rSum float64
		for c := 0; c < channels; c++ {
			if c%2 == 0 {
				lSum += interleaved[base+c]
			} else {
				rSum += interleaved[base+c]
			}
		}
		dst = append(dst, lSum/float64(leftCount), rSum/float64(rightCount))
	}
	return dst
}
