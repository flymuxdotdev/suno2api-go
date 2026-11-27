package data

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/daniel-sullivan/go-mediatoolkit/mutations"
)

// AIFF and AIFF-C, the format of Mac recording and editing tools. It is
// RIFF's older sibling: big-endian samples in "FORM" chunks. The toolkit
// reads neither, so it is read here in the shape of its decoders.

// aiffDecoder reads interleaved float64 samples out of an AIFF file.
type aiffDecoder struct {
	data     []byte // the sound data
	channels int
	rate     int
	// order is that of the bytes of a sample, and floating says they are
	// a float's rather than an integer's.
	order    binary.ByteOrder
	floating bool
	stride   int // the bytes one frame takes
	next     int // the byte the next frame starts at
}

func newAIFFDecoder(b []byte) (*aiffDecoder, error) {
	if len(b) < 12 || !has(b, 8, "AIFF") && !has(b, 8, "AIFC") {
		return nil, errors.New("not an AIFF file")
	}
	d := &aiffDecoder{order: binary.BigEndian}
	var comm, ssnd bool
	for at := 12; at+8 <= len(b); {
		id, size := string(b[at:at+4]), int(binary.BigEndian.Uint32(b[at+4:at+8]))
		body := at + 8
		if size < 0 || body+size > len(b) {
			return nil, io.ErrUnexpectedEOF
		}
		chunk := b[body : body+size]
		var err error
		switch id {
		case "COMM":
			if comm {
				return nil, errors.New("the AIFF file has duplicate COMM chunks")
			}
			err = d.readComm(chunk, has(b, 8, "AIFC"))
			comm = true
		case "SSND":
			if len(chunk) < 8 {
				return nil, errors.New("the AIFF file's SSND chunk is too short")
			}
			// The data starts offset bytes in, past whatever the block
			// size describes.
			rawOffset := binary.BigEndian.Uint32(chunk[:4])
			if uint64(rawOffset) > uint64(len(chunk)-8) {
				return nil, errors.New("the AIFF file's SSND chunk is too short")
			}
			offset := int(rawOffset)
			if offset < 0 || offset > len(chunk)-8 {
				return nil, errors.New("the AIFF file's SSND chunk is too short")
			}
			d.data = chunk[8+offset:]
			ssnd = true
		}
		if err != nil {
			return nil, err
		}
		at = body + size + size%2
	}
	if !comm || !ssnd {
		return nil, errors.New("the AIFF file has no sound")
	}
	return d, nil
}

// readComm reads the format of the samples: how many channels, how wide,
// in what order and with what rate. An AIFF-C file names its encoding;
// plain AIFF has the one.
func (d *aiffDecoder) readComm(chunk []byte, aifc bool) error {
	d.order = binary.BigEndian
	d.floating = false
	if len(chunk) < 18 {
		return errors.New("the AIFF file's COMM chunk is too short")
	}
	d.channels = int(int16(binary.BigEndian.Uint16(chunk[0:2])))
	bits := int(int16(binary.BigEndian.Uint16(chunk[6:8])))
	d.rate = int(math.Round(extended(chunk[8:18])))
	encoding := "NONE"
	if aifc {
		if len(chunk) < 22 {
			return errors.New("the AIFF-C file's COMM chunk is too short")
		}
		encoding = string(chunk[18:22])
	}
	if d.channels < 1 || d.rate < 1 {
		return errors.New("the AIFF file's format is not valid")
	}
	// "twos", "in24" and "in32" are Apple's names for plain big-endian
	// integers; "sowt" is "twos" with the bytes the other way round.
	switch encoding {
	case "NONE", "twos", "in24", "in32", "sowt":
		if bits != 8 && bits != 16 && bits != 24 && bits != 32 {
			return unsupportedAudio(fmt.Sprintf("AIFF of %d-bit samples", bits))
		}
		if encoding == "sowt" {
			d.order = binary.LittleEndian
		}
	case "fl32", "fl64":
		if bits != 32 && bits != 64 {
			return unsupportedAudio(fmt.Sprintf("AIFF-C of %d-bit floats", bits))
		}
		d.floating = true
	default:
		return unsupportedAudio("AIFF-C compressed as " + encoding)
	}
	d.stride = d.channels * bits / 8
	return nil
}

func (d *aiffDecoder) Read(buf []float64) (mutations.Audio, error) {
	n := 0
	width := d.stride / d.channels
	for d.next+d.stride <= len(d.data) && n+d.channels <= len(buf) {
		for at := d.next; at < d.next+d.stride; at += width {
			buf[n] = d.sample(d.data[at : at+width])
			n++
		}
		d.next += d.stride
	}
	err := error(nil)
	if n == 0 {
		err = io.EOF
	}
	return mutations.Audio{Data: buf[:n], SampleRate: d.rate, Channels: d.channels}, err
}

func (d *aiffDecoder) Channels() int   { return d.channels }
func (d *aiffDecoder) SampleRate() int { return d.rate }

// sample reads one sample, of one to four bytes, out of its bytes.
func (d *aiffDecoder) sample(b []byte) float64 {
	switch {
	case d.floating && len(b) == 4:
		return float64(math.Float32frombits(d.order.Uint32(b)))
	case d.floating:
		return math.Float64frombits(d.order.Uint64(b))
	case len(b) == 1:
		// AIFF's 8-bit samples are signed, unlike WAV's.
		return float64(int8(b[0])) / 128
	case len(b) == 2:
		return float64(int16(d.order.Uint16(b))) / 32768
	case len(b) == 3:
		// A 24-bit sample is read up into the scale of 32 before it is
		// given its sign.
		var value uint32
		if d.order == binary.LittleEndian {
			value = uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
		} else {
			value = uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2])
		}
		return float64(int32(value<<8)) / 2147483648
	default:
		return float64(int32(d.order.Uint32(b))) / 2147483648
	}
}

// extended reads the 80-bit IEEE floating point AIFF stores rates in.
func extended(b []byte) float64 {
	exponent := int(b[0]&0x7F)<<8 | int(b[1])
	mantissa := binary.BigEndian.Uint64(b[2:10])
	if exponent == 0 && mantissa == 0 {
		return 0
	}
	value := math.Ldexp(float64(mantissa), exponent-16383-63)
	if b[0]&0x80 != 0 {
		return -value
	}
	return value
}
