package data

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/daniel-sullivan/go-mediatoolkit/resample"
	"github.com/go-kratos/kratos/v3/log"
)

// Converting recordings.
//
// Suno's Android voice recorder produces 44.1 kHz mono 16-bit PCM WAV
// (705.6 kbps, ByteRate 88,200 B/s). Verification recordings and rebuild
// samples are decoded, mixed down to mono and resampled to that with nothing
// but Go.

const (
	wavSampleRate = 44100
	wavChannels   = 1

	// Nothing longer is kept in a single converted WAV, whatever a caller
	// asks for. A recording slice is at most 30 seconds anyway and a demo
	// clip is seconds long; the ceiling bounds the memory one conversion takes.
	maxDecodeSeconds = 120.0
	// Maximum position decoded when seeking to a vocal_start_s offset in a
	// source recording (15 minutes, matching Android's upload duration limit).
	maxRangeDecodeSeconds = 900.0
	// A format outside these is no recording of a voice.
	minSampleRate, maxSampleRate = 8000, 192000
	maxChannels                  = 8

	// decodeChunk is how many samples are asked of a decoder at a time.
	// 8400 is a multiple of lcm(1..8)=840 so every valid channel count (1..8)
	// stays frame-aligned even on the very first read before channels is known.
	decodeChunk = 8400

	// resampleChunkFrames is kept strictly below go-mediatoolkit/resample's
	// parallelThreshold (256) so sincConverter.Process never spawns unrecovered
	// worker goroutines.
	resampleChunkFrames = 200
)

// errDecoderFault says a decoder faulted on a recording, which no decoder
// should; it is kept apart from the errors a bad recording earns.
var errDecoderFault = errors.New("a decoder faulted on the recording")

// audioConverter turns uploaded audio into the WAV Suno takes.
type audioConverter struct{}

// NewAudioConverter creates a biz.AudioConverter.
func NewAudioConverter() biz.AudioConverter { return audioConverter{} }

// ToWAV converts a recording to 44.1 kHz mono 16-bit PCM WAV, keeping its
// first maxSeconds (all of it, up to a ceiling, when maxSeconds is 0). It
// returns the WAV and its length in seconds.
func (audioConverter) ToWAV(ctx context.Context, input []byte, ext string, maxSeconds float64) (wav []byte, duration float64, err error) {
	if len(input) == 0 {
		return nil, 0, errors.New("audio is empty")
	}
	// A decoder meets whatever bytes were uploaded. A fault in one is a
	// recording that could not be read, not a server to take down. The
	// tests look for errDecoderFault, so that a fault is never mistaken
	// for a recording that was merely refused.
	defer func() {
		if p := recover(); p != nil {
			log.Warn("audio decoder faulted", "err", p)
			wav, duration, err = nil, 0, fmt.Errorf("%w: %v", errDecoderFault, p)
		}
	}()

	mono, _, _, err := decodeMonoRange(ctx, input, ext, 0, maxSeconds, maxSeconds)
	if err != nil {
		return nil, 0, err
	}
	return encodeWAV(mono), float64(len(mono)) / wavSampleRate, nil
}

// ToWAVRange extracts [startSeconds, endSeconds] (capped to maxSpanSeconds)
// from input as a 44.1 kHz mono 16-bit PCM WAV without modifying input.
func (audioConverter) ToWAVRange(ctx context.Context, input []byte, ext string, startSeconds, endSeconds, maxSpanSeconds float64) (res *biz.AudioRangeResult, err error) {
	if len(input) == 0 {
		return nil, errors.New("audio is empty")
	}
	defer func() {
		if p := recover(); p != nil {
			log.Warn("audio decoder faulted", "err", p)
			res, err = nil, fmt.Errorf("%w: %v", errDecoderFault, p)
		}
	}()

	mono, actualStart, detectedExt, err := decodeMonoRange(ctx, input, ext, startSeconds, endSeconds, maxSpanSeconds)
	if err != nil {
		return nil, err
	}
	dur := float64(len(mono)) / wavSampleRate
	return &biz.AudioRangeResult{
		WAV:           encodeWAV(mono),
		StartSeconds:  actualStart,
		EndSeconds:    actualStart + dur,
		SliceDuration: dur,
		DetectedExt:   detectedExt,
	}, nil
}

// ToStereoWAV decodes input (mp3, m4a/aac/opus, wav, flac, ogg, webm) and
// streams a full-length 16-bit PCM WAV preserving the original sample rate and
// channels. It fails with an error instead of silently truncating when audio
// exceeds maxRangeDecodeSeconds (15 minutes).
func (audioConverter) ToStereoWAV(ctx context.Context, input []byte, ext string) ([]byte, error) {
	return toStereoWAVWithLimit(ctx, input, ext, maxRangeDecodeSeconds)
}

func toStereoWAVWithLimit(ctx context.Context, input []byte, ext string, maxSeconds float64) (wav []byte, err error) {
	if len(input) == 0 {
		return nil, errors.New("audio is empty")
	}
	defer func() {
		if p := recover(); p != nil {
			log.Warn("audio decoder faulted during stereo wav transcode", "err", p)
			wav, err = nil, fmt.Errorf("%w: %v", errDecoderFault, p)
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

	// Reserve 44 bytes for the RIFF/WAVE header and stream 16-bit PCM directly
	// to avoid holding the entire track as float64 samples in memory.
	out := make([]byte, 44, min(44+maxFrames*channels*2, 44+(1<<20)))
	seenFrames := 0
	exceededErr := fmt.Errorf("audio exceeds maximum %.0f-second WAV transcode limit", maxSeconds)
	consume := func(in []float64) error {
		frames := len(in) / channels
		if frames == 0 {
			return nil
		}
		if seenFrames+frames > maxFrames {
			return exceededErr
		}
		n := frames * channels
		out = appendPCM16Samples(out, in[:n])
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
	// If we filled maxFrames without reaching EOF, probe one frame further so
	// longer tracks fail cleanly instead of being silently truncated and cached.
	if seenFrames == maxFrames && rerr == nil {
		probe, perr := dec.Read(buf[:channels])
		if perr != nil && !errors.Is(perr, io.EOF) {
			return nil, fmt.Errorf("the %s file could not be decoded: %w", format, perr)
		}
		if len(probe.Data)/channels > 0 {
			return nil, exceededErr
		}
	}
	dataBytes := len(out) - 44
	if dataBytes == 0 {
		return nil, errors.New("audio has no decodable samples")
	}
	writeWAVHeader(out, rate, channels, dataBytes)
	return out, nil
}

// decodeMonoRange decodes a recording's [startSeconds, endSeconds] window to
// mono float64 samples at its own rate, skipping samples before startSeconds
// without buffering them, and resamples the kept slice to 44.1 kHz.
func decodeMonoRange(ctx context.Context, input []byte, ext string, startSeconds, endSeconds, maxSpanSeconds float64) ([]float64, float64, string, error) {
	if startSeconds < 0 || startSeconds >= maxRangeDecodeSeconds {
		startSeconds = 0
	}
	if maxSpanSeconds <= 0 || maxSpanSeconds > maxDecodeSeconds {
		maxSpanSeconds = maxDecodeSeconds
	}
	span := maxSpanSeconds
	if endSeconds > startSeconds {
		span = min(endSeconds-startSeconds, maxSpanSeconds)
	}

	dec, format, err := openAudioDecoder(input, ext)
	if err != nil {
		return nil, 0, "", err
	}
	buf := make([]float64, decodeChunk)
	// The decoders of a stream say what it is once they have read its
	// first frame, so that is read before anything is judged.
	audio, rerr := dec.Read(buf)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, 0, "", fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
	}
	rate, channels := dec.SampleRate(), dec.Channels()
	if channels < 1 || channels > maxChannels || rate < minSampleRate || rate > maxSampleRate {
		return nil, 0, "", unsupportedAudio(fmt.Sprintf("%d Hz audio with %d channels, which is no recording of a voice", rate, channels))
	}

	startFrame := int(math.Round(startSeconds * float64(rate)))
	spanFrames := int(math.Round(span * float64(rate)))
	maxEndFrame := int(maxRangeDecodeSeconds * float64(rate))
	endFrame := min(startFrame+spanFrames, maxEndFrame)

	mono := make([]float64, 0, min(spanFrames, 1<<20))
	seenFrames := 0
	consume := func(samples []float64) {
		chunkFrames := len(samples) / channels
		if chunkFrames == 0 {
			return
		}
		if seenFrames+chunkFrames > startFrame && seenFrames < endFrame {
			from := max(0, startFrame-seenFrames)
			to := min(chunkFrames, endFrame-seenFrames)
			if to > from {
				mono = mixDown(mono, samples[from*channels:to*channels], channels)
			}
		}
		seenFrames += chunkFrames
	}

	alignedChunk := (len(buf) / channels) * channels
	consume(audio.Data)
	for seenFrames < endFrame && rerr == nil {
		if err := ctx.Err(); err != nil {
			return nil, 0, "", err
		}
		want := alignedChunk
		if rem := (endFrame - seenFrames) * channels; rem < want {
			want = rem
		}
		if audio, rerr = dec.Read(buf[:want]); rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, 0, "", fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
		}
		consume(audio.Data)
	}
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, 0, "", fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
	}
	if len(mono) == 0 {
		// If the caller asked for a start offset past the end of a non-empty
		// recording, fall back to starting from 0.
		if startSeconds > 0 && seenFrames > 0 {
			return decodeMonoRange(ctx, input, ext, 0, 0, maxSpanSeconds)
		}
		return nil, 0, "", errors.New("the recording has no audio")
	}
	sanitizeSamples(mono)
	if rate == wavSampleRate {
		return mono, startSeconds, format.ext(), nil
	}
	resampled, err := resampleMonoSingleGoroutine(ctx, mono, rate, wavSampleRate)
	if err != nil {
		return nil, 0, "", fmt.Errorf("resampling %d Hz audio: %w", rate, err)
	}
	sanitizeSamples(resampled)
	return resampled, startSeconds, format.ext(), nil
}

// sanitizeSamples zeros non-finite samples (NaN / ±Inf) and clamps out-of-range
// values so neither the sinc resampler nor PCM encoding sees malformed floats.
func sanitizeSamples(samples []float64) {
	for i, s := range samples {
		if math.IsNaN(s) || math.IsInf(s, 0) {
			samples[i] = 0
		} else if s < -1 {
			samples[i] = -1
		} else if s > 1 {
			samples[i] = 1
		}
	}
}

// resampleMonoSingleGoroutine resamples mono samples using a streaming
// resample.Converter with output chunks strictly smaller than resample's
// 256-frame parallel threshold, ensuring zero unrecovered worker goroutines
// are spawned.
func resampleMonoSingleGoroutine(ctx context.Context, mono []float64, inRate, outRate int) ([]float64, error) {
	ratio := resample.Ratio{InputRate: inRate, OutputRate: outRate}
	conv, err := resample.New(resample.SincMediumQuality, wavChannels)
	if err != nil {
		return nil, err
	}
	defer conv.Close()

	estOut := int(math.Ceil(float64(len(mono))*ratio.Float64())) + 32
	out := make([]float64, 0, max(estOut, resampleChunkFrames))
	scratch := make([]float64, resampleChunkFrames)

	inPos := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d := &resample.Data{
			DataIn:     mono[inPos:],
			DataOut:    scratch,
			EndOfInput: true,
			Ratio:      ratio,
		}
		if err := conv.Process(d); err != nil {
			return nil, err
		}
		inPos += d.InputFramesUsed
		if d.OutputFramesGen > 0 {
			out = append(out, scratch[:d.OutputFramesGen]...)
		}
		if d.InputFramesUsed == 0 && d.OutputFramesGen == 0 {
			break
		}
	}
	return out, nil
}

// mixDown appends interleaved samples to dst mixed down to mono, each
// channel counting equally. Averaging never overshoots, where weighting
// the channels up by 3 dB could clip a stereo recording of one voice.
func mixDown(dst, interleaved []float64, channels int) []float64 {
	frames := len(interleaved) / channels
	for i := range frames {
		sum := 0.0
		for c := 0; c < channels; c++ {
			sum += interleaved[i*channels+c]
		}
		dst = append(dst, sum/float64(channels))
	}
	return dst
}

// encodeWAV writes samples as a 44.1 kHz mono 16-bit PCM WAV file.
func encodeWAV(samples []float64) []byte {
	return encodePCM16WAV(samples, wavSampleRate, wavChannels)
}

// encodePCM16WAV writes interleaved float64 samples as a 16-bit PCM RIFF/WAVE
// file with the given sample rate and channel count.
func encodePCM16WAV(samples []float64, sampleRate, channels int) []byte {
	data := len(samples) * 2
	out := make([]byte, 44, 44+data)
	writeWAVHeader(out, sampleRate, channels, data)
	return appendPCM16Samples(out, samples)
}

func writeWAVHeader(out []byte, sampleRate, channels, dataBytes int) {
	copy(out[0:], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(36+dataBytes))
	copy(out[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:], uint32(sampleRate*channels*2))
	binary.LittleEndian.PutUint16(out[32:], uint16(channels*2))
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(dataBytes))
}

func appendPCM16Samples(dst []byte, samples []float64) []byte {
	for _, s := range samples {
		if math.IsNaN(s) || math.IsInf(s, 0) {
			s = 0
		} else if s < -1 {
			s = -1
		} else if s > 1 {
			s = 1
		}
		v := uint16(int16(math.Round(s * 32767)))
		dst = append(dst, byte(v), byte(v>>8))
	}
	return dst
}

// wavDuration returns the playing time of a PCM WAV file by walking its
// RIFF chunks for the "fmt " and "data" ones.
func wavDuration(b []byte) (float64, bool) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return 0, false
	}
	var byteRate, dataBytes uint32
	for off := 12; off+8 <= len(b); {
		id := b[off : off+4]
		size := int(binary.LittleEndian.Uint32(b[off+4:]))
		body := off + 8
		if size < 0 || body+size > len(b) {
			// A streamed writer leaves the data size at 0xFFFFFFFF: the
			// data then runs to the end of the file.
			if string(id) == "data" && byteRate > 0 {
				return float64(len(b)-body) / float64(byteRate), true
			}
			return 0, false
		}
		switch {
		case string(id) == "fmt " && size >= 12:
			byteRate = binary.LittleEndian.Uint32(b[body+8:])
		case string(id) == "data":
			dataBytes = uint32(size)
		}
		off = body + size + size%2
	}
	if byteRate == 0 || dataBytes == 0 {
		return 0, false
	}
	return float64(dataBytes) / float64(byteRate), true
}
