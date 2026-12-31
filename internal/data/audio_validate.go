package data

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// maxMP4BoxDepth bounds recursive MP4 container traversal against deeply
	// nested malformed inputs.
	maxMP4BoxDepth = 16

	// maxMP4Samples bounds the number of samples and sample-table entries in an
	// MP4 track so go-mediatoolkit's mp4.NewReader cannot allocate huge per-sample
	// slices ([]uint32, []sampleLocation, [][]byte) from a small file. At 48 kHz
	// AAC-LC (1024 samples/frame), 1<<18 frames is ~93 minutes of audio.
	maxMP4Samples = 1 << 18
)

// validateWAV scans RIFF/WAVE chunks before handing the buffer to
// go-mediatoolkit's wav.NewReader, which allocates make([]byte, size) for every
// non-data chunk and make([]CuePoint, 0, count) for cue chunks without checking
// the remaining input length.
func validateWAV(b []byte) error {
	if len(b) < 12 || !bytes.Equal(b[0:4], []byte("RIFF")) || !bytes.Equal(b[8:12], []byte("WAVE")) {
		return errors.New("malformed RIFF/WAVE header")
	}
	pos := uint64(12)
	total := uint64(len(b))
	for pos < total {
		if total-pos < 8 {
			return errors.New("truncated WAV chunk header")
		}
		id := string(b[pos : pos+4])
		size := uint64(binary.LittleEndian.Uint32(b[pos+4 : pos+8]))
		pos += 8

		if id == "data" {
			// wav.NewReader returns immediately on "data" using io.LimitReader,
			// so no chunk-sized allocation happens here.
			return nil
		}
		if size > total-pos {
			return fmt.Errorf("WAV chunk %q declares %d bytes beyond end of file", id, size)
		}
		if id == "cue " {
			body := b[pos : pos+size]
			if len(body) >= 4 {
				count := uint64(binary.LittleEndian.Uint32(body[0:4]))
				// Each CuePoint record is 24 bytes in the RIFF WAVE spec.
				if count*24 > uint64(len(body)-4) {
					return fmt.Errorf("WAV cue chunk declares %d cue points beyond chunk length", count)
				}
			}
		}
		pos += size
		if size%2 == 1 {
			if pos >= total {
				return errors.New("truncated WAV chunk padding")
			}
			pos++
		}
	}
	return nil
}

// validateMP4 walks the ISO BMFF box tree before handing the buffer to
// go-mediatoolkit's mp4.NewReader, rejecting sample tables (stsz, stsc, stco,
// co64, stts) whose declared counts or sample sizes exceed the container or
// file bounds.
func validateMP4(b []byte) error {
	return validateMP4Boxes(b, uint64(len(b)), 0)
}

func validateMP4Boxes(buf []byte, fileSize uint64, depth int) error {
	if depth > maxMP4BoxDepth {
		return errors.New("MP4 box nesting too deep")
	}
	pos := uint64(0)
	limit := uint64(len(buf))
	for pos < limit {
		if limit-pos < 8 {
			return errors.New("truncated MP4 box header")
		}
		rawSize := uint64(binary.BigEndian.Uint32(buf[pos : pos+4]))
		boxType := string(buf[pos+4 : pos+8])
		hdrSize := uint64(8)
		var boxSize uint64
		switch rawSize {
		case 0:
			boxSize = limit - pos
		case 1:
			if limit-pos < 16 {
				return fmt.Errorf("truncated MP4 extended box header for %q", boxType)
			}
			boxSize = binary.BigEndian.Uint64(buf[pos+8 : pos+16])
			hdrSize = 16
		default:
			boxSize = rawSize
		}
		if boxSize < hdrSize || boxSize > limit-pos {
			return fmt.Errorf("MP4 box %q declares invalid size %d", boxType, boxSize)
		}
		payload := buf[pos+hdrSize : pos+boxSize]

		// Only recurse along the track/sample-table path (moov -> trak -> mdia
		// -> minf -> stbl -> stsd -> mp4a/Opus -> esds). Metadata and auxiliary
		// containers (meta, udta, ilst, edts, dinf) never carry sample tables
		// or esds, and real-world encoders such as Android MediaMuxer / QuickTime
		// write QuickTime-style moov/meta boxes without an ISO FullBox 4-byte
		// version+flags header (and QuickTime udta with a 4-byte zero terminator).
		switch boxType {
		case "moov", "trak", "mdia", "minf", "stbl":
			if err := validateMP4Boxes(payload, fileSize, depth+1); err != nil {
				return err
			}
		case "stsd":
			// FullBox(4) + entryCount(4) + sample entries.
			if len(payload) >= 8 {
				if err := validateMP4Boxes(payload[8:], fileSize, depth+1); err != nil {
					return err
				}
			}
		case "mp4a", "Opus":
			// Fixed 28-byte AudioSampleEntry header before child boxes (esds, dOps, ...).
			if len(payload) >= 28 {
				if err := validateMP4Boxes(payload[28:], fileSize, depth+1); err != nil {
					return err
				}
			}
		case "esds":
			if err := validateMP4Esds(payload); err != nil {
				return err
			}
		case "stsz":
			if err := validateMP4Stsz(payload, fileSize); err != nil {
				return err
			}
		case "stsc":
			if err := validateMP4Stsc(payload); err != nil {
				return err
			}
		case "stco":
			if err := validateMP4TableCount(boxType, payload, 8, 4, maxMP4Samples); err != nil {
				return err
			}
		case "co64":
			if err := validateMP4TableCount(boxType, payload, 8, 8, maxMP4Samples); err != nil {
				return err
			}
		case "stts":
			if err := validateMP4TableCount(boxType, payload, 8, 8, maxMP4Samples); err != nil {
				return err
			}
		}

		pos += boxSize
	}
	return nil
}

func validateMP4Stsz(body []byte, fileSize uint64) error {
	if len(body) < 12 {
		return errors.New("truncated MP4 stsz box")
	}
	sampleSize := uint64(binary.BigEndian.Uint32(body[4:8]))
	sampleCount := uint64(binary.BigEndian.Uint32(body[8:12]))
	if sampleCount > maxMP4Samples {
		return fmt.Errorf("MP4 stsz declares %d samples exceeding limit %d", sampleCount, maxMP4Samples)
	}
	if sampleSize != 0 {
		// Constant sample size: every sample occupies sampleSize bytes in mdat,
		// so sampleCount * sampleSize cannot exceed the file size.
		if sampleSize > fileSize || sampleCount > fileSize/sampleSize {
			return fmt.Errorf("MP4 stsz declares %d samples of %d bytes exceeding file size", sampleCount, sampleSize)
		}
		return nil
	}
	if sampleCount > uint64(len(body)-12)/4 {
		return fmt.Errorf("MP4 stsz declares %d samples beyond box length", sampleCount)
	}
	var totalBytes uint64
	for i := uint64(0); i < sampleCount; i++ {
		sz := uint64(binary.BigEndian.Uint32(body[12+i*4 : 16+i*4]))
		if sz > fileSize || totalBytes > fileSize-sz {
			return fmt.Errorf("MP4 stsz total sample size exceeds file size at sample %d", i)
		}
		totalBytes += sz
	}
	return nil
}

func validateMP4Stsc(body []byte) error {
	if err := validateMP4TableCount("stsc", body, 8, 12, maxMP4Samples); err != nil {
		return err
	}
	count := uint64(binary.BigEndian.Uint32(body[4:8]))
	var prev uint32
	for i := uint64(0); i < count; i++ {
		o := 8 + i*12
		firstChunk := binary.BigEndian.Uint32(body[o : o+4])
		if firstChunk < 1 || firstChunk <= prev {
			return fmt.Errorf("MP4 stsc entry %d has invalid first_chunk %d", i, firstChunk)
		}
		prev = firstChunk
	}
	return nil
}

func validateMP4TableCount(boxType string, body []byte, hdrBytes, entryBytes, maxEntries uint64) error {
	if uint64(len(body)) < hdrBytes {
		return fmt.Errorf("truncated MP4 %s box", boxType)
	}
	count := uint64(binary.BigEndian.Uint32(body[4:8]))
	if count > maxEntries {
		return fmt.Errorf("MP4 %s declares %d entries exceeding limit %d", boxType, count, maxEntries)
	}
	if count > (uint64(len(body))-hdrBytes)/entryBytes {
		return fmt.Errorf("MP4 %s declares %d entries beyond box length", boxType, count)
	}
	return nil
}

// validateMP4Esds validates MPEG-4 descriptors inside an esds FullBox before
// go-mediatoolkit's mp4.parseESDS runs. ISO/IEC 14496-1 caps descriptor length
// varints at 4 bytes; an uncapped varint in go-mediatoolkit can overflow int
// into a negative size where i+size == 0 (infinite loop) or i+size < 0 (panic).
func validateMP4Esds(body []byte) error {
	if len(body) < 4 {
		return errors.New("truncated MP4 esds box")
	}
	return validateMP4Descriptors(body[4:], 0)
}

func validateMP4Descriptors(p []byte, depth int) error {
	if depth > 8 {
		return errors.New("MP4 esds descriptor nesting too deep")
	}
	for len(p) >= 2 {
		tag := p[0]
		i := 1
		size := 0
		varintBytes := 0
		for {
			if i >= len(p) {
				return errors.New("truncated MP4 esds descriptor length")
			}
			varintBytes++
			if varintBytes > 4 {
				return errors.New("MP4 esds descriptor length exceeds 4 bytes")
			}
			b := p[i]
			i++
			size = (size << 7) | int(b&0x7f)
			if b&0x80 == 0 {
				break
			}
		}
		if size < 0 || i+size <= 0 || i+size > len(p) {
			return fmt.Errorf("MP4 esds descriptor tag 0x%02x declares invalid size %d", tag, size)
		}
		descBody := p[i : i+size]
		switch tag {
		case 0x03: // ES_Descriptor
			if len(descBody) < 3 {
				return errors.New("truncated MP4 ES_Descriptor")
			}
			flags := descBody[2]
			q := descBody[3:]
			if flags&0x80 != 0 {
				if len(q) < 2 {
					return errors.New("truncated MP4 ES_Descriptor dependsOn")
				}
				q = q[2:]
			}
			if flags&0x40 != 0 {
				if len(q) < 1 {
					return errors.New("truncated MP4 ES_Descriptor URL length")
				}
				urlLen := int(q[0])
				if len(q) < 1+urlLen {
					return errors.New("truncated MP4 ES_Descriptor URL")
				}
				q = q[1+urlLen:]
			}
			if flags&0x20 != 0 {
				if len(q) < 2 {
					return errors.New("truncated MP4 ES_Descriptor OCR")
				}
				q = q[2:]
			}
			if err := validateMP4Descriptors(q, depth+1); err != nil {
				return err
			}
		case 0x04: // DecoderConfigDescriptor
			if len(descBody) < 13 {
				return errors.New("truncated MP4 DecoderConfigDescriptor")
			}
			if err := validateMP4Descriptors(descBody[13:], depth+1); err != nil {
				return err
			}
		}
		p = p[i+size:]
	}
	return nil
}
