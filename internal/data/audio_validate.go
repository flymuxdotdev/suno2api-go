package data

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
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

	// maxVorbisCodebookEntries bounds a single Vorbis codebook's entry count so
	// jfreymuth/vorbis cannot allocate huge Huffman tables or value arrays.
	maxVorbisCodebookEntries = 65536

	// maxVorbisCodebookValues bounds the float32 values array per codebook
	// (262144 * 4 bytes = 1 MiB) and across all codebooks in a stream (4 MiB).
	maxVorbisCodebookValues      = 262144
	maxVorbisTotalCodebookValues = 1048576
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
		case "moov", "trak", "mdia", "minf":
			if err := validateMP4Boxes(payload, fileSize, depth+1); err != nil {
				return err
			}
		case "stbl":
			if err := validateMP4Boxes(payload, fileSize, depth+1); err != nil {
				return err
			}
			if err := validateMP4Stbl(payload, fileSize); err != nil {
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
			if err := validateMP4TableCount(boxType, payload, 8, 12, maxMP4Samples); err != nil {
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

type mp4ByteSpan struct {
	start uint64
	end   uint64
}

// validateMP4Stbl cross-checks stsz, stsc, and stco/co64 inside an stbl box so
// go-mediatoolkit's resolveSampleOffsets and sliceAccessUnits cannot alias
// overlapping byte ranges, read out of bounds, or spin on malformed stsc runs.
func validateMP4Stbl(stblPayload []byte, fileSize uint64) error {
	var stsz, stsc, stco, co64 []byte
	pos := uint64(0)
	limit := uint64(len(stblPayload))
	for pos < limit {
		rawSize := uint64(binary.BigEndian.Uint32(stblPayload[pos : pos+4]))
		boxType := string(stblPayload[pos+4 : pos+8])
		hdrSize := uint64(8)
		var boxSize uint64
		switch rawSize {
		case 0:
			boxSize = limit - pos
		case 1:
			boxSize = binary.BigEndian.Uint64(stblPayload[pos+8 : pos+16])
			hdrSize = 16
		default:
			boxSize = rawSize
		}
		payload := stblPayload[pos+hdrSize : pos+boxSize]
		switch boxType {
		case "stsz":
			if stsz == nil {
				stsz = payload
			}
		case "stsc":
			if stsc == nil {
				stsc = payload
			}
		case "stco":
			if stco == nil {
				stco = payload
			}
		case "co64":
			if co64 == nil {
				co64 = payload
			}
		}
		pos += boxSize
	}

	if stsz == nil {
		return nil
	}
	constSampleSize := uint64(binary.BigEndian.Uint32(stsz[4:8]))
	sampleCount := uint64(binary.BigEndian.Uint32(stsz[8:12]))
	if sampleCount == 0 {
		return nil
	}

	// Match go-mediatoolkit's precedence: stco is used when present, else co64.
	var chunkTable []byte
	isCo64 := false
	if stco != nil {
		chunkTable = stco
	} else if co64 != nil {
		chunkTable = co64
		isCo64 = true
	}
	if stsc == nil || chunkTable == nil {
		return nil
	}

	numChunks := uint64(binary.BigEndian.Uint32(chunkTable[4:8]))
	if numChunks == 0 {
		return errors.New("MP4 stbl has samples without chunk offsets")
	}
	stscCount := uint64(binary.BigEndian.Uint32(stsc[4:8]))
	if stscCount == 0 {
		return errors.New("MP4 stbl has samples without stsc entries")
	}

	sampleSizeAt := func(idx uint64) uint64 {
		if constSampleSize != 0 {
			return constSampleSize
		}
		return uint64(binary.BigEndian.Uint32(stsz[12+idx*4 : 16+idx*4]))
	}
	chunkOffsetAt := func(chunk1Based uint64) uint64 {
		i := chunk1Based - 1
		if isCo64 {
			return binary.BigEndian.Uint64(chunkTable[8+i*8 : 16+i*8])
		}
		return uint64(binary.BigEndian.Uint32(chunkTable[8+i*4 : 12+i*4]))
	}

	spans := make([]mp4ByteSpan, 0, min(numChunks, sampleCount))
	var sampleIdx uint64
	var prevFirstChunk uint64

	for run := uint64(0); run < stscCount; run++ {
		o := 8 + run*12
		firstChunk := uint64(binary.BigEndian.Uint32(stsc[o : o+4]))
		samplesPerChunk := uint64(binary.BigEndian.Uint32(stsc[o+4 : o+8]))
		if firstChunk < 1 || firstChunk > numChunks || firstChunk <= prevFirstChunk {
			return fmt.Errorf("MP4 stsc run %d has invalid first_chunk %d", run, firstChunk)
		}
		prevFirstChunk = firstChunk

		lastChunk := numChunks
		if run+1 < stscCount {
			nextFirst := uint64(binary.BigEndian.Uint32(stsc[o+12 : o+16]))
			if nextFirst <= firstChunk || nextFirst-1 > numChunks {
				return fmt.Errorf("MP4 stsc run %d has invalid next first_chunk %d", run+1, nextFirst)
			}
			lastChunk = nextFirst - 1
		}

		for chunk := firstChunk; chunk <= lastChunk; chunk++ {
			if samplesPerChunk > sampleCount-sampleIdx {
				return errors.New("MP4 stsc maps more samples than stsz declares")
			}
			chunkStart := chunkOffsetAt(chunk)
			var chunkBytes uint64
			for s := uint64(0); s < samplesPerChunk; s++ {
				sz := sampleSizeAt(sampleIdx)
				sampleIdx++
				if sz > fileSize || chunkBytes > fileSize-sz {
					return fmt.Errorf("MP4 chunk %d sample sizes exceed file size", chunk)
				}
				chunkBytes += sz
			}
			if chunkStart > fileSize || chunkBytes > fileSize-chunkStart {
				return fmt.Errorf("MP4 chunk %d range [%d, +%d) exceeds file size %d", chunk, chunkStart, chunkBytes, fileSize)
			}
			if chunkBytes > 0 {
				spans = append(spans, mp4ByteSpan{start: chunkStart, end: chunkStart + chunkBytes})
			}
		}
	}

	if sampleIdx != sampleCount {
		return fmt.Errorf("MP4 stsc maps %d samples, stsz declares %d", sampleIdx, sampleCount)
	}

	slices.SortFunc(spans, func(a, b mp4ByteSpan) int {
		return cmp.Compare(a.start, b.start)
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return fmt.Errorf("MP4 sample chunks overlap at byte offset %d", spans[i].start)
		}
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

// validateVorbisHeader checks Vorbis I identification, comment, and setup
// headers before passing them to jfreymuth/vorbis, which otherwise allocates
// slices directly from untrusted counts (comment count, codebook entries,
// codebook lookup tables) or infinite-loops / underflows on malformed trees
// and residue ranges. channels is the channel count from the identification
// header (0 before it has been read).
func validateVorbisHeader(packet []byte, channels int) error {
	if len(packet) < 7 || string(packet[1:7]) != "vorbis" {
		return errors.New("malformed Vorbis header packet")
	}
	switch packet[0] {
	case 1:
		return validateVorbisIdentHeader(packet[7:])
	case 3:
		return validateVorbisCommentHeader(packet[7:])
	case 5:
		return validateVorbisSetupHeader(packet[7:], channels)
	default:
		return fmt.Errorf("unexpected Vorbis header type %d", packet[0])
	}
}

func validateVorbisIdentHeader(h []byte) error {
	if len(h) < 23 {
		return errors.New("truncated Vorbis identification header")
	}
	channels := int(h[4])
	if channels == 0 || channels > maxChannels {
		return fmt.Errorf("Vorbis identification header has invalid channel count %d", channels)
	}
	exp0 := h[21] & 0x0F
	exp1 := h[21] >> 4
	if exp0 < 6 || exp1 > 13 || exp0 > exp1 {
		return fmt.Errorf("invalid Vorbis blocksize exponents %d/%d", exp0, exp1)
	}
	if h[22]&1 == 0 {
		return errors.New("Vorbis identification header missing framing bit")
	}
	return nil
}

func validateVorbisCommentHeader(h []byte) error {
	if len(h) < 4 {
		return errors.New("truncated Vorbis comment header")
	}
	vendorLen := uint64(binary.LittleEndian.Uint32(h[0:4]))
	h = h[4:]
	if vendorLen > uint64(len(h)) {
		return errors.New("Vorbis vendor string exceeds packet length")
	}
	h = h[vendorLen:]
	if len(h) < 4 {
		return errors.New("truncated Vorbis comment count")
	}
	numComments := uint64(binary.LittleEndian.Uint32(h[0:4]))
	h = h[4:]
	if numComments > uint64(len(h))/4 {
		return fmt.Errorf("Vorbis comment header declares %d comments beyond packet length", numComments)
	}
	for i := uint64(0); i < numComments; i++ {
		if len(h) < 4 {
			return errors.New("truncated Vorbis comment entry")
		}
		clen := uint64(binary.LittleEndian.Uint32(h[0:4]))
		h = h[4:]
		if clen > uint64(len(h)) {
			return errors.New("Vorbis comment entry exceeds packet length")
		}
		h = h[clen:]
	}
	return nil
}

type vorbisCodebookMeta struct {
	dims       uint32
	lookupType uint32
}

func validateVorbisSetupHeader(h []byte, channels int) error {
	r := vorbisBitReader{buf: h}
	codebookCount, ok := r.readBits(8)
	if !ok {
		return errors.New("truncated Vorbis setup header")
	}
	codebookCount++

	codebooks := make([]vorbisCodebookMeta, codebookCount)
	var totalValues uint64
	const fullKraft = uint64(1) << 32

	for i := uint32(0); i < codebookCount; i++ {
		sync, ok := r.readBits(24)
		if !ok || sync != 0x564342 {
			return errors.New("invalid Vorbis codebook sync pattern")
		}
		dims, ok := r.readBits(16)
		if !ok {
			return errors.New("truncated Vorbis codebook dimensions")
		}
		entries, ok := r.readBits(24)
		if !ok {
			return errors.New("truncated Vorbis codebook entries")
		}
		// jfreymuth/vorbis calls newHuffmanBuilder(numEntries*2 - 2), which
		// underflows uint32 when entries == 0, allocates length 0 when entries == 1
		// (panicking on Put), and allocates proportionally to entries otherwise.
		if entries < 2 || entries > maxVorbisCodebookEntries {
			return fmt.Errorf("Vorbis codebook entry count %d out of range", entries)
		}
		ordered, ok := r.readBits(1)
		if !ok {
			return errors.New("truncated Vorbis codebook ordering flag")
		}

		var usedSymbols uint32
		var kraft uint64
		addCodeword := func(length uint32) error {
			if length < 1 || length > 32 {
				return fmt.Errorf("invalid Vorbis codebook codeword length %d", length)
			}
			weight := uint64(1) << (32 - length)
			if kraft > fullKraft-weight {
				return errors.New("over-populated Vorbis Huffman codebook")
			}
			kraft += weight
			usedSymbols++
			return nil
		}

		if ordered == 0 {
			sparse, ok := r.readBits(1)
			if !ok {
				return errors.New("truncated Vorbis codebook sparse flag")
			}
			for e := uint32(0); e < entries; e++ {
				if sparse == 1 {
					flag, ok := r.readBits(1)
					if !ok {
						return errors.New("truncated Vorbis sparse codebook")
					}
					if flag == 0 {
						continue
					}
				}
				rawLen, ok := r.readBits(5)
				if !ok {
					return errors.New("truncated Vorbis codebook codeword length")
				}
				if err := addCodeword(rawLen + 1); err != nil {
					return err
				}
			}
		} else {
			curLen, ok := r.readBits(5)
			if !ok {
				return errors.New("truncated Vorbis ordered codebook start length")
			}
			curLen++
			cur := uint32(0)
			for cur < entries {
				bits := vorbisILog(entries - cur)
				num, ok := r.readBits(bits)
				if !ok || num == 0 || num > entries-cur {
					return errors.New("invalid Vorbis ordered codebook run")
				}
				if curLen > 32 {
					return fmt.Errorf("invalid Vorbis ordered codebook codeword length %d", curLen)
				}
				weight := uint64(1) << (32 - curLen)
				if uint64(num) > (fullKraft-kraft)/weight {
					return errors.New("over-populated Vorbis ordered Huffman codebook")
				}
				kraft += uint64(num) * weight
				usedSymbols += num
				cur += num
				curLen++
			}
		}

		// jfreymuth/vorbis's huffmanCode.Lookup loops `for i&1 == 0 { i = h[i+r.Read1()] }`:
		// any zero-symbol sparse codebook or under-populated Huffman tree leaves 0 in
		// reachable slots, causing an infinite loop when decoding audio packets.
		if usedSymbols == 0 {
			return errors.New("Vorbis codebook has zero active symbols")
		}
		if usedSymbols == 1 {
			if kraft != fullKraft/2 {
				return errors.New("invalid single-symbol Vorbis Huffman codebook")
			}
			// Even a valid 1-symbol tree leaves h[1]==0 in jfreymuth/vorbis,
			// which infinite-loops on a 1 bit.
			return errors.New("unsupported single-symbol Vorbis Huffman codebook")
		}
		if kraft != fullKraft {
			return errors.New("under-populated Vorbis Huffman codebook")
		}

		lookupType, ok := r.readBits(4)
		if !ok || lookupType > 2 {
			return errors.New("invalid Vorbis codebook lookup type")
		}
		codebooks[i] = vorbisCodebookMeta{dims: dims, lookupType: lookupType}
		if lookupType == 0 {
			continue
		}
		if dims == 0 {
			return errors.New("Vorbis codebook has lookup table with zero dimensions")
		}
		values := uint64(entries) * uint64(dims)
		if values > maxVorbisCodebookValues || totalValues+values > maxVorbisTotalCodebookValues {
			return fmt.Errorf("Vorbis codebook value table too large (%d values)", values)
		}
		totalValues += values

		// minimumValue(32) + deltaValue(32) + valueBits(4) + sequenceP(1)
		if !r.skipBits(64) {
			return errors.New("truncated Vorbis codebook lookup header")
		}
		valueBits, ok := r.readBits(4)
		if !ok {
			return errors.New("truncated Vorbis codebook value bits")
		}
		valueBits++
		if !r.skipBits(1) {
			return errors.New("truncated Vorbis codebook sequence flag")
		}

		var lookupValues uint64
		if lookupType == 1 {
			lookupValues = vorbisLookup1Values(entries, dims)
		} else {
			lookupValues = values
		}
		if lookupValues == 0 {
			return errors.New("Vorbis codebook lookup table is empty")
		}
		if !r.skipBits(lookupValues * uint64(valueBits)) {
			return errors.New("truncated Vorbis codebook multiplicands")
		}
	}

	// Time domain transforms (all placeholder values must be 0).
	timeCount, ok := r.readBits(6)
	if !ok {
		return errors.New("truncated Vorbis time domain transform count")
	}
	timeCount++
	for i := uint32(0); i < timeCount; i++ {
		v, ok := r.readBits(16)
		if !ok || v != 0 {
			return errors.New("invalid Vorbis time domain transform")
		}
	}

	// Floors.
	floorCount, ok := r.readBits(6)
	if !ok {
		return errors.New("truncated Vorbis floor count")
	}
	floorCount++
	for i := uint32(0); i < floorCount; i++ {
		floorType, ok := r.readBits(16)
		if !ok {
			return errors.New("truncated Vorbis floor type")
		}
		switch floorType {
		case 0:
			order, ok := r.readBits(8)
			if !ok || order == 0 {
				return errors.New("invalid Vorbis floor0 order")
			}
			rate, ok := r.readBits(16)
			if !ok || rate == 0 {
				return errors.New("invalid Vorbis floor0 rate")
			}
			barkMapSize, ok := r.readBits(16)
			if !ok || barkMapSize == 0 {
				return errors.New("invalid Vorbis floor0 bark map size")
			}
			ampBits, ok := r.readBits(6)
			if !ok || ampBits == 0 || ampBits > 32 {
				return errors.New("invalid Vorbis floor0 amplitude bits")
			}
			if !r.skipBits(8) { // amplitudeOffset
				return errors.New("truncated Vorbis floor0 amplitude offset")
			}
			numBooks, ok := r.readBits(4)
			if !ok {
				return errors.New("truncated Vorbis floor0 book count")
			}
			numBooks++
			for b := uint32(0); b < numBooks; b++ {
				book, ok := r.readBits(8)
				if !ok || book >= codebookCount {
					return errors.New("invalid Vorbis floor0 codebook index")
				}
				if codebooks[book].dims == 0 || codebooks[book].lookupType == 0 {
					return errors.New("Vorbis floor0 references non-vector codebook")
				}
			}
		case 1:
			partitions, ok := r.readBits(5)
			if !ok {
				return errors.New("truncated Vorbis floor1 partitions")
			}
			partClasses := make([]uint32, partitions)
			var maxClass uint32
			for p := uint32(0); p < partitions; p++ {
				c, ok := r.readBits(4)
				if !ok {
					return errors.New("truncated Vorbis floor1 partition class")
				}
				partClasses[p] = c
				if c > maxClass {
					maxClass = c
				}
			}
			classDims := make([]uint32, maxClass+1)
			for c := uint32(0); c <= maxClass; c++ {
				dim, ok := r.readBits(3)
				if !ok {
					return errors.New("truncated Vorbis floor1 class dimension")
				}
				classDims[c] = dim + 1
				subclass, ok := r.readBits(2)
				if !ok {
					return errors.New("truncated Vorbis floor1 subclass")
				}
				if subclass != 0 {
					masterbook, ok := r.readBits(8)
					if !ok || masterbook >= codebookCount {
						return errors.New("invalid Vorbis floor1 masterbook index")
					}
				}
				nSub := uint32(1) << subclass
				for s := uint32(0); s < nSub; s++ {
					rawBook, ok := r.readBits(8)
					if !ok {
						return errors.New("truncated Vorbis floor1 subclass book")
					}
					if rawBook != 0 {
						book := rawBook - 1
						if book >= codebookCount {
							return errors.New("invalid Vorbis floor1 subclass book index")
						}
					}
				}
			}
			if !r.skipBits(2) { // multiplier
				return errors.New("truncated Vorbis floor1 multiplier")
			}
			rangeBits, ok := r.readBits(4)
			if !ok {
				return errors.New("truncated Vorbis floor1 rangebits")
			}
			xList := make([]uint32, 0, 65)
			xList = append(xList, 0, uint32(1)<<rangeBits)
			seenX := map[uint32]struct{}{0: {}, uint32(1) << rangeBits: {}}
			for _, c := range partClasses {
				for k := uint32(0); k < classDims[c]; k++ {
					x, ok := r.readBits(uint(rangeBits))
					if !ok {
						return errors.New("truncated Vorbis floor1 x_list")
					}
					if len(xList) >= 65 {
						return errors.New("Vorbis floor1 x_list exceeds 65 points")
					}
					if _, dup := seenX[x]; dup {
						return errors.New("duplicate value in Vorbis floor1 x_list")
					}
					seenX[x] = struct{}{}
					xList = append(xList, x)
				}
			}
		default:
			return fmt.Errorf("invalid Vorbis floor type %d", floorType)
		}
	}

	// Residues.
	residueCount, ok := r.readBits(6)
	if !ok {
		return errors.New("truncated Vorbis residue count")
	}
	residueCount++
	for i := uint32(0); i < residueCount; i++ {
		resType, ok := r.readBits(16)
		if !ok || resType > 2 {
			return errors.New("invalid Vorbis residue type")
		}
		begin, ok := r.readBits(24)
		if !ok {
			return errors.New("truncated Vorbis residue begin")
		}
		end, ok := r.readBits(24)
		if !ok {
			return errors.New("truncated Vorbis residue end")
		}
		// jfreymuth/vorbis computes nToRead := end - begin as uint32; begin > end
		// underflows into ~4B and triggers a 16 GiB allocation.
		if begin > end {
			return fmt.Errorf("invalid Vorbis residue range [%d, %d)", begin, end)
		}
		partSizeMinus1, ok := r.readBits(24)
		if !ok {
			return errors.New("truncated Vorbis residue partition size")
		}
		partitionSize := partSizeMinus1 + 1
		if partitionSize == 0 {
			return errors.New("invalid Vorbis residue partition size")
		}
		classifications, ok := r.readBits(6)
		if !ok {
			return errors.New("truncated Vorbis residue classifications")
		}
		classifications++
		classbook, ok := r.readBits(8)
		if !ok || classbook >= codebookCount {
			return errors.New("invalid Vorbis residue classbook index")
		}
		// classWordsPerCodeword == classbook.dimensions; dims == 0 infinite-loops
		// residue.Decode because partitionCount never advances.
		if codebooks[classbook].dims == 0 {
			return errors.New("Vorbis residue classbook has zero dimensions")
		}
		cascade := make([]uint32, classifications)
		for c := uint32(0); c < classifications; c++ {
			lowBits, ok := r.readBits(3)
			if !ok {
				return errors.New("truncated Vorbis residue cascade low bits")
			}
			hasHigh, ok := r.readBits(1)
			if !ok {
				return errors.New("truncated Vorbis residue cascade flag")
			}
			var highBits uint32
			if hasHigh == 1 {
				highBits, ok = r.readBits(5)
				if !ok {
					return errors.New("truncated Vorbis residue cascade high bits")
				}
			}
			cascade[c] = highBits*8 + lowBits
		}
		for c := uint32(0); c < classifications; c++ {
			for pass := uint(0); pass < 8; pass++ {
				if cascade[c]&(1<<pass) == 0 {
					continue
				}
				book, ok := r.readBits(8)
				if !ok || book >= codebookCount {
					return errors.New("invalid Vorbis residue codebook index")
				}
				// residue.Decode calls DecodeVector and divides/loops by dims.
				if codebooks[book].dims == 0 || codebooks[book].lookupType == 0 {
					return errors.New("Vorbis residue references non-vector codebook")
				}
				if resType == 0 && partitionSize%codebooks[book].dims != 0 {
					return errors.New("Vorbis residue0 partition size not divisible by codebook dimensions")
				}
			}
		}
	}

	// Mappings (requires channel count from identification header).
	if channels < 1 || channels > maxChannels {
		return fmt.Errorf("invalid Vorbis channel count %d for setup header", channels)
	}
	mappingCount, ok := r.readBits(6)
	if !ok {
		return errors.New("truncated Vorbis mapping count")
	}
	mappingCount++
	chBits := vorbisILog(uint32(channels - 1))
	for i := uint32(0); i < mappingCount; i++ {
		mappingType, ok := r.readBits(16)
		if !ok || mappingType != 0 {
			return errors.New("invalid Vorbis mapping type")
		}
		submaps := uint32(1)
		hasSubmaps, ok := r.readBits(1)
		if !ok {
			return errors.New("truncated Vorbis mapping submap flag")
		}
		if hasSubmaps == 1 {
			n, ok := r.readBits(4)
			if !ok {
				return errors.New("truncated Vorbis mapping submap count")
			}
			submaps = n + 1
		}
		hasCoupling, ok := r.readBits(1)
		if !ok {
			return errors.New("truncated Vorbis mapping coupling flag")
		}
		if hasCoupling == 1 {
			steps, ok := r.readBits(8)
			if !ok {
				return errors.New("truncated Vorbis mapping coupling steps")
			}
			steps++
			for s := uint32(0); s < steps; s++ {
				mag, ok := r.readBits(chBits)
				if !ok {
					return errors.New("truncated Vorbis mapping magnitude")
				}
				ang, ok := r.readBits(chBits)
				if !ok {
					return errors.New("truncated Vorbis mapping angle")
				}
				if mag >= uint32(channels) || ang >= uint32(channels) || mag == ang {
					return errors.New("invalid Vorbis mapping coupling channel")
				}
			}
		}
		reserved, ok := r.readBits(2)
		if !ok || reserved != 0 {
			return errors.New("invalid Vorbis mapping reserved bits")
		}
		if submaps > 1 {
			for ch := 0; ch < channels; ch++ {
				mux, ok := r.readBits(4)
				if !ok || mux >= submaps {
					return errors.New("invalid Vorbis mapping channel mux")
				}
			}
		}
		for s := uint32(0); s < submaps; s++ {
			if !r.skipBits(8) { // unused time configuration
				return errors.New("truncated Vorbis mapping submap time")
			}
			fl, ok := r.readBits(8)
			if !ok || fl >= floorCount {
				return errors.New("invalid Vorbis mapping floor index")
			}
			res, ok := r.readBits(8)
			if !ok || res >= residueCount {
				return errors.New("invalid Vorbis mapping residue index")
			}
		}
	}

	// Modes.
	modeCount, ok := r.readBits(6)
	if !ok {
		return errors.New("truncated Vorbis mode count")
	}
	modeCount++
	for i := uint32(0); i < modeCount; i++ {
		if _, ok := r.readBits(1); !ok { // blockflag
			return errors.New("truncated Vorbis mode blockflag")
		}
		winType, ok := r.readBits(16)
		if !ok || winType != 0 {
			return errors.New("invalid Vorbis mode window type")
		}
		transType, ok := r.readBits(16)
		if !ok || transType != 0 {
			return errors.New("invalid Vorbis mode transform type")
		}
		mapping, ok := r.readBits(8)
		if !ok || mapping >= mappingCount {
			return errors.New("invalid Vorbis mode mapping index")
		}
	}

	framing, ok := r.readBits(1)
	if !ok || framing != 1 {
		return errors.New("Vorbis setup header missing framing bit")
	}
	return nil
}

type vorbisBitReader struct {
	buf []byte
	pos uint64 // bit offset from start of buf
}

func (r *vorbisBitReader) readBits(n uint) (uint32, bool) {
	if n == 0 {
		return 0, true
	}
	if r.pos+uint64(n) > uint64(len(r.buf))*8 {
		return 0, false
	}
	var out uint32
	for i := uint(0); i < n; i++ {
		byteIdx := r.pos >> 3
		bitIdx := r.pos & 7
		if (r.buf[byteIdx]>>bitIdx)&1 != 0 {
			out |= 1 << i
		}
		r.pos++
	}
	return out, true
}

func (r *vorbisBitReader) skipBits(n uint64) bool {
	if n > uint64(len(r.buf))*8-r.pos {
		return false
	}
	r.pos += n
	return true
}

func vorbisILog(v uint32) uint {
	var n uint
	for v > 0 {
		n++
		v >>= 1
	}
	return n
}

func vorbisLookup1Values(entries, dims uint32) uint64 {
	if dims == 0 || entries == 0 {
		return 0
	}
	r := uint64(math.Floor(math.Pow(float64(entries), 1.0/float64(dims))))
	for powUint64(r+1, dims) <= uint64(entries) {
		r++
	}
	for r > 0 && powUint64(r, dims) > uint64(entries) {
		r--
	}
	return r
}

func powUint64(base uint64, exp uint32) uint64 {
	res := uint64(1)
	for i := uint32(0); i < exp; i++ {
		if base > 0 && res > math.MaxUint64/base {
			return math.MaxUint64
		}
		res *= base
	}
	return res
}
