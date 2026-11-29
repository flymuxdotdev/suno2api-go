package data

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/daniel-sullivan/go-mediatoolkit/codec"
	opuscodec "github.com/daniel-sullivan/go-mediatoolkit/codec/opus"
	"github.com/daniel-sullivan/go-mediatoolkit/mutations"
)

// Reading Opus in MP4 / M4A (ISO BMFF, "Opus" + "dOps").
//
// Suno's decrypted playback streams are 48 kHz stereo Opus packaged in a
// standard non-fragmented MP4 container (ftyp + moov/trak/mdia/minf/stbl +
// mdat). go-mediatoolkit's mp4 reader only supports AAC (mp4a/esds), so this
// file extracts raw Opus packets from the validated sample tables and feeds
// them to go-mediatoolkit's pure-Go Opus decoder.

type mp4OpusTrack struct {
	channels int
	preSkip  int
	packets  [][]byte
}

// mp4Opus decodes an Opus audio track from a validated ISO BMFF buffer.
// It returns (nil, nil) when the MP4 contains no Opus sample entry so the
// caller can fall back to the AAC decoder.
func mp4Opus(b []byte) (codec.Decoder, error) {
	track, found, err := parseMP4OpusTrack(b)
	if err != nil || !found {
		return nil, err
	}
	next := 0
	base, err := opuscodec.NewDecoder(opuscodec.PacketReaderFunc(func() ([]byte, error) {
		for next < len(track.packets) {
			pkt := track.packets[next]
			next++
			if len(pkt) > 0 {
				return pkt, nil
			}
		}
		return nil, io.EOF
	}), 48000, track.channels)
	if err != nil {
		return nil, err
	}
	if track.preSkip <= 0 {
		return base, nil
	}
	return &preSkipDecoder{
		inner:    base,
		channels: track.channels,
		skipLeft: track.preSkip * track.channels,
	}, nil
}

// preSkipDecoder discards the initial dOps pre_skip samples produced by an
// Opus decoder before passing audio through.
type preSkipDecoder struct {
	inner    codec.Decoder
	channels int
	skipLeft int
}

func (d *preSkipDecoder) SampleRate() int { return d.inner.SampleRate() }
func (d *preSkipDecoder) Channels() int   { return d.inner.Channels() }

func (d *preSkipDecoder) Read(dst []float64) (mutations.Audio, error) {
	for {
		a, err := d.inner.Read(dst)
		if d.skipLeft <= 0 || len(a.Data) == 0 {
			return a, err
		}
		if len(a.Data) <= d.skipLeft {
			d.skipLeft -= len(a.Data)
			if err != nil {
				return mutations.Audio{Data: nil, SampleRate: a.SampleRate, Channels: a.Channels}, err
			}
			continue
		}
		trimmed := a.Data[d.skipLeft:]
		d.skipLeft = 0
		n := copy(dst, trimmed)
		return mutations.Audio{Data: dst[:n], SampleRate: a.SampleRate, Channels: a.Channels}, err
	}
}

func parseMP4OpusTrack(file []byte) (*mp4OpusTrack, bool, error) {
	moov, ok := findMP4Box(file, "moov")
	if !ok {
		return nil, false, nil
	}
	var foundOpus bool
	var parseErr error
	var result *mp4OpusTrack

	walkMP4Boxes(moov, func(boxType string, payload []byte) bool {
		if boxType != "trak" {
			return true
		}
		mdia, ok := findMP4Box(payload, "mdia")
		if !ok {
			return true
		}
		minf, ok := findMP4Box(mdia, "minf")
		if !ok {
			return true
		}
		stbl, ok := findMP4Box(minf, "stbl")
		if !ok {
			return true
		}
		ch, preSkip, isOpus, err := parseMP4StsdOpus(stbl)
		if err != nil {
			foundOpus = true
			parseErr = err
			return false
		}
		if !isOpus {
			return true
		}
		foundOpus = true
		packets, err := extractMP4StblPackets(file, stbl)
		if err != nil {
			parseErr = err
			return false
		}
		result = &mp4OpusTrack{
			channels: ch,
			preSkip:  preSkip,
			packets:  packets,
		}
		return false
	})
	if !foundOpus {
		return nil, false, nil
	}
	if parseErr != nil {
		return nil, true, parseErr
	}
	return result, true, nil
}

func parseMP4StsdOpus(stbl []byte) (channels int, preSkip int, found bool, err error) {
	stsd, ok := findMP4Box(stbl, "stsd")
	if !ok || len(stsd) < 8 {
		return 0, 0, false, nil
	}
	entries := stsd[8:]
	opusBox, ok := findMP4Box(entries, "Opus")
	if !ok {
		return 0, 0, false, nil
	}
	// AudioSampleEntry fixed header is 28 bytes:
	//   reserved[6], data_ref_idx[2], reserved[8], channelcount[2], samplesize[2],
	//   pre_defined[2], reserved[2], samplerate[4]
	if len(opusBox) < 28 {
		return 0, 0, true, errors.New("mp4: truncated Opus sample entry")
	}
	channels = int(binary.BigEndian.Uint16(opusBox[16:18]))
	if dOps, ok := findMP4Box(opusBox[28:], "dOps"); ok {
		// OpusSpecificBox (dOps): Version(1), OutputChannelCount(1), PreSkip(2),
		// InputSampleRate(4), OutputGain(2), ChannelMappingFamily(1).
		if len(dOps) < 11 {
			return 0, 0, true, errors.New("mp4: truncated dOps box")
		}
		if dOps[0] != 0 {
			return 0, 0, true, fmt.Errorf("mp4: unsupported dOps version %d", dOps[0])
		}
		if dOps[1] > 0 {
			channels = int(dOps[1])
		}
		preSkip = int(binary.BigEndian.Uint16(dOps[2:4]))
		// go-mediatoolkit's Opus decoder handles mono and stereo (mapping family 0).
		if dOps[10] != 0 {
			return 0, 0, true, fmt.Errorf("mp4: unsupported Opus channel mapping family %d", dOps[10])
		}
	}
	if channels < 1 || channels > 2 {
		return 0, 0, true, fmt.Errorf("mp4: unsupported Opus channel count %d", channels)
	}
	return channels, preSkip, true, nil
}

func extractMP4StblPackets(file, stbl []byte) ([][]byte, error) {
	stsz, ok := findMP4Box(stbl, "stsz")
	if !ok || len(stsz) < 12 {
		return nil, errors.New("mp4: missing stsz box")
	}
	stsc, ok := findMP4Box(stbl, "stsc")
	if !ok || len(stsc) < 8 {
		return nil, errors.New("mp4: missing stsc box")
	}
	stco, hasStco := findMP4Box(stbl, "stco")
	co64, hasCo64 := findMP4Box(stbl, "co64")
	if !hasStco && !hasCo64 {
		return nil, errors.New("mp4: missing stco/co64 box")
	}

	// Sample sizes from stsz.
	constSize := uint64(binary.BigEndian.Uint32(stsz[4:8]))
	sampleCount := uint64(binary.BigEndian.Uint32(stsz[8:12]))
	if sampleCount == 0 {
		return nil, errors.New("mp4: Opus track has no samples")
	}
	if sampleCount > maxMP4Samples {
		return nil, fmt.Errorf("mp4: sample count %d exceeds limit", sampleCount)
	}
	sampleSizes := make([]uint64, sampleCount)
	if constSize != 0 {
		for i := range sampleSizes {
			sampleSizes[i] = constSize
		}
	} else {
		if uint64(len(stsz)-12) < sampleCount*4 {
			return nil, errors.New("mp4: truncated stsz table")
		}
		for i := uint64(0); i < sampleCount; i++ {
			sampleSizes[i] = uint64(binary.BigEndian.Uint32(stsz[12+i*4 : 16+i*4]))
		}
	}

	// Chunk offsets from stco or co64.
	var chunkOffsets []uint64
	if hasStco {
		if len(stco) < 8 {
			return nil, errors.New("mp4: truncated stco box")
		}
		n := uint64(binary.BigEndian.Uint32(stco[4:8]))
		if n > maxMP4Samples || uint64(len(stco)-8) < n*4 {
			return nil, errors.New("mp4: invalid stco table")
		}
		chunkOffsets = make([]uint64, n)
		for i := uint64(0); i < n; i++ {
			chunkOffsets[i] = uint64(binary.BigEndian.Uint32(stco[8+i*4 : 12+i*4]))
		}
	} else {
		if len(co64) < 8 {
			return nil, errors.New("mp4: truncated co64 box")
		}
		n := uint64(binary.BigEndian.Uint32(co64[4:8]))
		if n > maxMP4Samples || uint64(len(co64)-8) < n*8 {
			return nil, errors.New("mp4: invalid co64 table")
		}
		chunkOffsets = make([]uint64, n)
		for i := uint64(0); i < n; i++ {
			chunkOffsets[i] = binary.BigEndian.Uint64(co64[8+i*8 : 16+i*8])
		}
	}
	if len(chunkOffsets) == 0 {
		return nil, errors.New("mp4: empty chunk offset table")
	}

	// Sample-to-chunk mapping from stsc.
	type stscRun struct {
		firstChunk      uint64
		samplesPerChunk uint64
	}
	runCount := uint64(binary.BigEndian.Uint32(stsc[4:8]))
	if runCount == 0 || runCount > maxMP4Samples || uint64(len(stsc)-8) < runCount*12 {
		return nil, errors.New("mp4: invalid stsc table")
	}
	runs := make([]stscRun, runCount)
	for i := uint64(0); i < runCount; i++ {
		off := 8 + i*12
		runs[i] = stscRun{
			firstChunk:      uint64(binary.BigEndian.Uint32(stsc[off : off+4])),
			samplesPerChunk: uint64(binary.BigEndian.Uint32(stsc[off+4 : off+8])),
		}
		if runs[i].firstChunk == 0 {
			return nil, errors.New("mp4: invalid stsc first_chunk=0")
		}
	}

	fileLen := uint64(len(file))
	packets := make([][]byte, 0, sampleCount)
	sampleIdx := uint64(0)
	numChunks := uint64(len(chunkOffsets))

	for rIdx := range runs {
		startChunk := runs[rIdx].firstChunk // 1-based
		endChunk := numChunks + 1
		if rIdx+1 < len(runs) && runs[rIdx+1].firstChunk < endChunk {
			endChunk = runs[rIdx+1].firstChunk
		}
		for chunk := startChunk; chunk < endChunk && sampleIdx < sampleCount; chunk++ {
			if chunk < 1 || chunk > numChunks {
				return nil, fmt.Errorf("mp4: chunk index %d out of range", chunk)
			}
			pos := chunkOffsets[chunk-1]
			for s := uint64(0); s < runs[rIdx].samplesPerChunk && sampleIdx < sampleCount; s++ {
				sz := sampleSizes[sampleIdx]
				if pos > fileLen || sz > fileLen-pos {
					return nil, fmt.Errorf("mp4: sample %d out of bounds", sampleIdx)
				}
				packets = append(packets, file[pos:pos+sz])
				pos += sz
				sampleIdx++
			}
		}
	}
	if sampleIdx != sampleCount {
		return nil, fmt.Errorf("mp4: resolved %d of %d Opus samples", sampleIdx, sampleCount)
	}
	return packets, nil
}

func walkMP4Boxes(buf []byte, fn func(boxType string, payload []byte) bool) {
	pos := uint64(0)
	limit := uint64(len(buf))
	for pos+8 <= limit {
		rawSize := uint64(binary.BigEndian.Uint32(buf[pos : pos+4]))
		boxType := string(buf[pos+4 : pos+8])
		hdr := uint64(8)
		var size uint64
		switch rawSize {
		case 0:
			size = limit - pos
		case 1:
			if limit-pos < 16 {
				return
			}
			size = binary.BigEndian.Uint64(buf[pos+8 : pos+16])
			hdr = 16
		default:
			size = rawSize
		}
		if size < hdr || size > limit-pos {
			return
		}
		if !fn(boxType, buf[pos+hdr:pos+size]) {
			return
		}
		pos += size
	}
}

func findMP4Box(buf []byte, want string) ([]byte, bool) {
	var out []byte
	var found bool
	walkMP4Boxes(buf, func(boxType string, payload []byte) bool {
		if boxType == want {
			out = payload
			found = true
			return false
		}
		return true
	})
	return out, found
}
