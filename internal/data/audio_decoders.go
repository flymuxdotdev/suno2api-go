package data

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/daniel-sullivan/go-mediatoolkit/codec"
	aaccodec "github.com/daniel-sullivan/go-mediatoolkit/codec/aac"
	flaccodec "github.com/daniel-sullivan/go-mediatoolkit/codec/flac"
	mp3codec "github.com/daniel-sullivan/go-mediatoolkit/codec/mp3"
	opuscodec "github.com/daniel-sullivan/go-mediatoolkit/codec/opus"
	pcmcodec "github.com/daniel-sullivan/go-mediatoolkit/codec/pcm"
	"github.com/daniel-sullivan/go-mediatoolkit/containers/adts"
	"github.com/daniel-sullivan/go-mediatoolkit/containers/mp4"
	"github.com/daniel-sullivan/go-mediatoolkit/containers/ogg"
	"github.com/daniel-sullivan/go-mediatoolkit/containers/wav"
)

// Audio decoders.
//
// Everything here is pure Go, so the server needs no ffmpeg. A recording
// is recognised by its content, never by its file name, and decoded by
// go-mediatoolkit. The two containers it does not read, AIFF and WebM,
// are parsed here and handed to its codecs. audio_webm.go reads WebM with
// nothing but bounds-checked integer parsing: a recording is not to be
// trusted, and no panic of a library's goroutine can be caught here.

// AACDecodingEnabled reports whether this build decodes AAC (M4A, MP4 and
// ADTS recordings), which takes the aacfdk build tag.
func AACDecodingEnabled() bool { return aacCompiled }

// errAudioUnsupported says what the gateway does decode. It goes with the
// reason a recording is none of that; converting the file is the only way.
var errAudioUnsupported = errors.New(
	"the gateway decodes WAV, AIFF, FLAC, MP3, M4A and MP4 (AAC and Opus), ADTS (AAC), Ogg (Opus) and WebM (Opus)")

// errAACNotCompiled says this build does not decode AAC.
var errAACNotCompiled = errors.New("this build does not decode AAC; build with -tags aacfdk")

// unsupportedAudio refuses a recording for the reason given.
func unsupportedAudio(reason string) error {
	return fmt.Errorf("the recording is in a format the gateway cannot decode, %s: %w", reason, errAudioUnsupported)
}

// audioFormat is a container family, as audioFormatOf recognises it.
type audioFormat string

const (
	formatWAV  audioFormat = "WAV"
	formatAIFF audioFormat = "AIFF"
	formatFLAC audioFormat = "FLAC"
	formatMP3  audioFormat = "MP3"
	formatMP4  audioFormat = "M4A/MP4"
	formatADTS audioFormat = "ADTS"
	formatOgg  audioFormat = "Ogg"
	formatWebM audioFormat = "WebM"
)

// ext returns the canonical lowercase file extension for a recognised container.
func (f audioFormat) ext() string {
	switch f {
	case formatWAV:
		return "wav"
	case formatAIFF:
		return "aiff"
	case formatFLAC:
		return "flac"
	case formatMP3:
		return "mp3"
	case formatMP4:
		return "m4a"
	case formatADTS:
		return "aac"
	case formatOgg:
		return "ogg"
	case formatWebM:
		return "webm"
	default:
		return "wav"
	}
}

var (
	ebmlMagic = []byte{0x1A, 0x45, 0xDF, 0xA3}
	opusHead  = []byte("OpusHead")
)

func has(b []byte, at int, magic string) bool {
	return len(b) >= at+len(magic) && string(b[at:at+len(magic)]) == magic
}

// audioFormatOf recognises a recording by its first bytes. It is "" when
// they match no format the gateway decodes.
func audioFormatOf(b []byte) audioFormat {
	sync := len(b) >= 4 && b[0] == 0xFF && b[1]&0xE0 == 0xE0
	layer, version := byte(0), byte(0)
	if sync {
		layer, version = (b[1]>>1)&3, (b[1]>>3)&3
	}
	switch {
	case has(b, 0, "RIFF") && has(b, 8, "WAVE"), has(b, 0, "RF64") && has(b, 8, "WAVE"):
		return formatWAV
	case has(b, 0, "FORM") && (has(b, 8, "AIFF") || has(b, 8, "AIFC")):
		return formatAIFF
	case has(b, 0, "fLaC"):
		return formatFLAC
	case has(b, 0, "OggS"):
		return formatOgg
	case bytes.HasPrefix(b, ebmlMagic):
		return formatWebM
	case has(b, 4, "ftyp"):
		return formatMP4
	case has(b, 0, "ID3"):
		return formatMP3
	case sync && layer == 0:
		// MPEG audio keeps one layer number for AAC in ADTS frames.
		return formatADTS
	case sync && version != 1 && b[2]&0xF0 != 0xF0 && b[2]&0x0C != 0x0C:
		// Neither the version, the bitrate nor the sampling rate is the
		// reserved value: an MPEG audio frame header.
		return formatMP3
	}
	return ""
}

// openAudioDecoder starts decoding a recording. ext is the file name's
// extension; it only helps say what was refused.
func openAudioDecoder(b []byte, ext string) (codec.Decoder, audioFormat, error) {
	format := audioFormatOf(b)
	if format == "" {
		what := "which the gateway does not recognise"
		if ext = trimDot(ext); ext != "" {
			what = "a *." + ext + " file the gateway does not recognise"
		}
		return nil, "", unsupportedAudio(what)
	}
	dec, err := decoderFor(format, b)
	if err == nil || errors.Is(err, errAudioUnsupported) || errors.Is(err, errAACNotCompiled) {
		return dec, format, err
	}
	return nil, format, fmt.Errorf("the %s file could not be read: %w", format, err)
}

func trimDot(ext string) string {
	if len(ext) > 0 && ext[0] == '.' {
		return ext[1:]
	}
	return ext
}

func decoderFor(format audioFormat, b []byte) (codec.Decoder, error) {
	r := bytes.NewReader(b)
	switch format {
	case formatWAV:
		if err := validateWAV(b); err != nil {
			return nil, err
		}
		rd, err := wav.NewReader(r)
		if err != nil {
			return nil, err
		}
		h := rd.Header()
		return pcmcodec.NewDecoder(rd.Data(), h.SampleRate, h.Channels, h.SampleFormat)

	case formatAIFF:
		return newAIFFDecoder(b)

	case formatFLAC:
		return flaccodec.NewDecoder(r)

	case formatMP3:
		return mp3codec.NewDecoder(r)

	case formatMP4:
		if err := validateMP4(b); err != nil {
			return nil, err
		}
		if dec, err := mp4Opus(b); err != nil || dec != nil {
			return dec, err
		}
		if !aacCompiled {
			return nil, errAACNotCompiled
		}
		rd, err := mp4.NewReader(r)
		if err != nil {
			return nil, err
		}
		h := rd.Header()
		if h.Extra.Config.ObjectType == 0 {
			return nil, unsupportedAudio("an M4A or MP4 file whose audio is not AAC or Opus")
		}
		return aaccodec.NewDecoder(newAACEndGuard(rd.Packets()), h.Extra.Config)

	case formatADTS:
		if !aacCompiled {
			return nil, errAACNotCompiled
		}
		rd, err := adts.NewReader(r)
		if err != nil {
			return nil, err
		}
		return aaccodec.NewDecoder(newAACEndGuard(rd), rd.ASC())

	case formatOgg:
		return oggDecoder(b)

	case formatWebM:
		return webmOpus(b)
	}
	return nil, unsupportedAudio(string(format))
}

// oggDecoder decodes the one stream of an Ogg file: Opus.
func oggDecoder(b []byte) (codec.Decoder, error) {
	rd, err := ogg.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	streams := rd.Streams()
	if len(streams) != 1 {
		return nil, unsupportedAudio(fmt.Sprintf("an Ogg file of %d streams", len(streams)))
	}
	switch hint := streams[0].CodecHint; hint {
	case "opus":
		or, err := ogg.NewOpusReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		h := or.Header()
		// Per RFC 7845, OpusHead.SampleRate is purely informational (often 0
		// or the original source rate); Opus always decodes at 48 kHz.
		return opuscodec.NewDecoder(or, 48000, h.Channels)
	default:
		return nil, unsupportedAudio("Ogg " + hint)
	}
}
