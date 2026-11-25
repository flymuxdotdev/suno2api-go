package data

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/daniel-sullivan/go-mediatoolkit/resample"
	"github.com/go-kratos/kratos/v3/log"
)

// Converting recordings.
//
// Suno's voice recordings are 48 kHz mono 16-bit PCM WAV. Whatever a
// customer uploads is decoded, cut to the length asked for, mixed down to
// mono and resampled to that, with nothing but Go.

const (
	wavSampleRate = 48000
	wavChannels   = 1

	// Nothing longer is decoded, whatever a caller asks for. A recording
	// is cut at 30 seconds anyway and a demo clip is seconds long; the
	// ceiling only bounds the memory one conversion takes.
	maxDecodeSeconds = 120.0
	// A format outside these is no recording of a voice.
	minSampleRate, maxSampleRate = 8000, 192000
	maxChannels                  = 8

	// decodeChunk is how many samples are asked of a decoder at a time.
	decodeChunk = 1 << 13
)

// errDecoderFault says a decoder faulted on a recording, which no decoder
// should; it is kept apart from the errors a bad recording earns.
var errDecoderFault = errors.New("a decoder faulted on the recording")

// audioConverter turns uploaded audio into the WAV Suno takes.
type audioConverter struct{}

// NewAudioConverter creates a biz.AudioConverter.
func NewAudioConverter() biz.AudioConverter { return audioConverter{} }

// ToWAV converts a recording to 48 kHz mono 16-bit PCM WAV, keeping its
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

	mono, err := decodeMono(ctx, input, ext, maxSeconds)
	if err != nil {
		return nil, 0, err
	}
	return encodeWAV(mono), float64(len(mono)) / wavSampleRate, nil
}

// decodeMono decodes a recording to mono float64 samples, at its own
// rate, and resamples them to 48 kHz.
func decodeMono(ctx context.Context, input []byte, ext string, maxSeconds float64) ([]float64, error) {
	dec, format, err := openAudioDecoder(input, ext)
	if err != nil {
		return nil, err
	}
	buf := make([]float64, decodeChunk)
	// The decoders of a stream say what it is once they have read its
	// first frame, so that is read before anything is judged.
	audio, rerr := dec.Read(buf)
	rate, channels := dec.SampleRate(), dec.Channels()
	if channels < 1 || channels > maxChannels || rate < minSampleRate || rate > maxSampleRate {
		return nil, unsupportedAudio(fmt.Sprintf("%d Hz audio with %d channels, which is no recording of a voice", rate, channels))
	}
	if maxSeconds <= 0 || maxSeconds > maxDecodeSeconds {
		maxSeconds = maxDecodeSeconds
	}
	// Decoding stops once enough has been read, so a long recording costs
	// no more than the seconds that are kept.
	limit := int(maxSeconds * float64(rate))
	mono := make([]float64, 0, min(limit, 1<<20))
	keep := func(samples []float64) []float64 {
		return mixDown(mono, samples[:min(len(samples), (limit-len(mono))*channels)], channels)
	}
	mono = keep(audio.Data)
	for len(mono) < limit && rerr == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := min(len(buf), (limit-len(mono))*channels)
		if audio, rerr = dec.Read(buf[:want]); rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
		}
		mono = keep(audio.Data)
	}
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, fmt.Errorf("the %s file could not be decoded: %w", format, rerr)
	}
	if len(mono) == 0 {
		return nil, errors.New("the recording has no audio")
	}
	if rate == wavSampleRate {
		return mono, nil
	}
	resampled, err := resample.Simple(mono, resample.SincMediumQuality, wavChannels, resample.Ratio{InputRate: rate, OutputRate: wavSampleRate})
	if err != nil {
		return nil, fmt.Errorf("resampling %d Hz audio: %w", rate, err)
	}
	return resampled, nil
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

// encodeWAV writes samples as a 48 kHz mono 16-bit PCM WAV file.
func encodeWAV(samples []float64) []byte {
	data := len(samples) * 2
	out := make([]byte, 44+data)
	copy(out[0:], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(36+data))
	copy(out[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	// PCM, one channel, 48 kHz, 16 bits: 96,000 bytes a second.
	binary.LittleEndian.PutUint16(out[20:], 1)
	binary.LittleEndian.PutUint16(out[22:], wavChannels)
	binary.LittleEndian.PutUint32(out[24:], wavSampleRate)
	binary.LittleEndian.PutUint32(out[28:], wavSampleRate*2)
	binary.LittleEndian.PutUint16(out[32:], 2)
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(data))
	for i, s := range samples {
		s = max(-1, min(1, s))
		binary.LittleEndian.PutUint16(out[44+i*2:], uint16(int16(math.Round(s*32767))))
	}
	return out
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
