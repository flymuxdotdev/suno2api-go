package data

import (
	"bytes"
	"encoding/binary"
	"math"
	"runtime"
	"testing"

	"github.com/daniel-sullivan/go-mediatoolkit/containers/mp4"
)

func TestValidateWAV_RejectsOOMChunks(t *testing.T) {
	// 36-byte WAV whose "fmt " chunk declares 0xFFFFFFFF bytes (~4 GiB).
	malformedFmt := make([]byte, 36)
	copy(malformedFmt[0:4], "RIFF")
	binary.LittleEndian.PutUint32(malformedFmt[4:8], 28)
	copy(malformedFmt[8:12], "WAVE")
	copy(malformedFmt[12:16], "fmt ")
	binary.LittleEndian.PutUint32(malformedFmt[16:20], 0xFFFFFFFF)

	if _, _, err := openAudioDecoder(malformedFmt, ".wav"); err == nil {
		t.Fatal("expected error for WAV with oversized fmt chunk, got nil")
	}

	// WAV with a small "cue " chunk declaring 0xFFFFFFFF cue points.
	malformedCue := make([]byte, 24)
	copy(malformedCue[0:4], "RIFF")
	binary.LittleEndian.PutUint32(malformedCue[4:8], 16)
	copy(malformedCue[8:12], "WAVE")
	copy(malformedCue[12:16], "cue ")
	binary.LittleEndian.PutUint32(malformedCue[16:20], 4)
	binary.LittleEndian.PutUint32(malformedCue[20:24], 0xFFFFFFFF)

	if _, _, err := openAudioDecoder(malformedCue, ".wav"); err == nil {
		t.Fatal("expected error for WAV with oversized cue count, got nil")
	}
}

func makeMP4Box(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func TestValidateMP4_RejectsOOMSampleTables(t *testing.T) {
	// Constant sampleSize=1, sampleCount=0xFFFFFFFF -> would allocate 16 GiB.
	stszConst := make([]byte, 12)
	binary.BigEndian.PutUint32(stszConst[4:8], 1)
	binary.BigEndian.PutUint32(stszConst[8:12], 0xFFFFFFFF)

	ftyp := makeMP4Box("ftyp", []byte("M4A \x00\x00\x00\x00M4A "))
	moov := makeMP4Box("moov", makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", makeMP4Box("stsz", stszConst))))))
	malformed := append(ftyp, moov...)

	if err := validateMP4(malformed); err == nil {
		t.Fatal("expected error for MP4 with oversized constant stsz sampleCount, got nil")
	}

	// Variable sampleSize=0, sampleCount=0x7FFFFFFF with empty table body.
	stszVar := make([]byte, 12)
	binary.BigEndian.PutUint32(stszVar[4:8], 0)
	binary.BigEndian.PutUint32(stszVar[8:12], 0x7FFFFFFF)
	moovVar := makeMP4Box("moov", makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", makeMP4Box("stsz", stszVar))))))
	if err := validateMP4(append(append([]byte(nil), ftyp...), moovVar...)); err == nil {
		t.Fatal("expected error for MP4 with oversized variable stsz sampleCount, got nil")
	}

	// Oversized stco entry count.
	stco := make([]byte, 8)
	binary.BigEndian.PutUint32(stco[4:8], 0x7FFFFFFF)
	moovStco := makeMP4Box("moov", makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", makeMP4Box("stco", stco))))))
	if err := validateMP4(append(append([]byte(nil), ftyp...), moovStco...)); err == nil {
		t.Fatal("expected error for MP4 with oversized stco count, got nil")
	}
}

func makeMP4StsdAAC() []byte {
	// Minimal esds carrying AAC-LC 44.1 kHz mono AudioSpecificConfig (0x12 0x08).
	dsi := []byte{0x05, 0x02, 0x12, 0x08}
	decCfgBody := make([]byte, 13+len(dsi))
	decCfgBody[0] = 0x40 // MPEG-4 Audio
	decCfgBody[1] = 0x15 // audio stream
	copy(decCfgBody[13:], dsi)
	decCfg := append([]byte{0x04, byte(len(decCfgBody))}, decCfgBody...)

	esBody := append([]byte{0x00, 0x00, 0x00}, decCfg...)
	es := append([]byte{0x03, byte(len(esBody))}, esBody...)

	esdsPayload := append([]byte{0x00, 0x00, 0x00, 0x00}, es...)
	esdsBox := makeMP4Box("esds", esdsPayload)

	mp4aPayload := make([]byte, 28, 28+len(esdsBox))
	binary.BigEndian.PutUint16(mp4aPayload[16:18], 1)  // channelCount
	binary.BigEndian.PutUint16(mp4aPayload[18:20], 16) // sampleSize
	binary.BigEndian.PutUint32(mp4aPayload[24:28], 44100<<16)
	mp4aPayload = append(mp4aPayload, esdsBox...)
	mp4aBox := makeMP4Box("mp4a", mp4aPayload)

	stsdPayload := make([]byte, 8, 8+len(mp4aBox))
	binary.BigEndian.PutUint32(stsdPayload[4:8], 1) // entryCount
	stsdPayload = append(stsdPayload, mp4aBox...)
	return makeMP4Box("stsd", stsdPayload)
}

func makeMP4StszVar(sizes []uint32) []byte {
	body := make([]byte, 12+len(sizes)*4)
	binary.BigEndian.PutUint32(body[8:12], uint32(len(sizes)))
	for i, sz := range sizes {
		binary.BigEndian.PutUint32(body[12+i*4:16+i*4], sz)
	}
	return makeMP4Box("stsz", body)
}

func makeMP4StszConst(sampleSize, sampleCount uint32) []byte {
	body := make([]byte, 12)
	binary.BigEndian.PutUint32(body[4:8], sampleSize)
	binary.BigEndian.PutUint32(body[8:12], sampleCount)
	return makeMP4Box("stsz", body)
}

type testStscEntry struct {
	firstChunk      uint32
	samplesPerChunk uint32
}

func makeMP4Stsc(entries []testStscEntry) []byte {
	body := make([]byte, 8+len(entries)*12)
	binary.BigEndian.PutUint32(body[4:8], uint32(len(entries)))
	for i, e := range entries {
		o := 8 + i*12
		binary.BigEndian.PutUint32(body[o:o+4], e.firstChunk)
		binary.BigEndian.PutUint32(body[o+4:o+8], e.samplesPerChunk)
		binary.BigEndian.PutUint32(body[o+8:o+12], 1)
	}
	return makeMP4Box("stsc", body)
}

func makeMP4Stco(offsets []uint32) []byte {
	body := make([]byte, 8+len(offsets)*4)
	binary.BigEndian.PutUint32(body[4:8], uint32(len(offsets)))
	for i, off := range offsets {
		binary.BigEndian.PutUint32(body[8+i*4:12+i*4], off)
	}
	return makeMP4Box("stco", body)
}

func makeMP4Co64(offsets []uint64) []byte {
	body := make([]byte, 8+len(offsets)*8)
	binary.BigEndian.PutUint32(body[4:8], uint32(len(offsets)))
	for i, off := range offsets {
		binary.BigEndian.PutUint64(body[8+i*8:16+i*8], off)
	}
	return makeMP4Box("co64", body)
}

func makeMP4FromStbl(stblChildren []byte, extraBoxes ...[]byte) []byte {
	ftyp := makeMP4Box("ftyp", []byte("M4A \x00\x00\x00\x00M4A "))
	trak := makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", stblChildren))))
	moovPayload := append([]byte(nil), trak...)
	var out []byte
	out = append(out, ftyp...)
	out = append(out, makeMP4Box("moov", moovPayload)...)
	for _, b := range extraBoxes {
		out = append(out, b...)
	}
	return out
}

func TestValidateMP4_RejectsOverlappingSampleBomb(t *testing.T) {
	// Construct an ~80 KB MP4 where 10,000 samples each point to offset 0 and
	// claim nearly the entire file length. Without total-size and overlap checks,
	// go-mediatoolkit's sliceAccessUnits would allocate ~750 MiB.
	const numSamples = 10000
	sizes := make([]uint32, numSamples)
	offsets := make([]uint32, numSamples)
	for i := range sizes {
		sizes[i] = 75000
		offsets[i] = 0
	}

	var stbl []byte
	stbl = append(stbl, makeMP4StsdAAC()...)
	stbl = append(stbl, makeMP4StszVar(sizes)...)
	stbl = append(stbl, makeMP4Stsc([]testStscEntry{{firstChunk: 1, samplesPerChunk: 1}})...)
	stbl = append(stbl, makeMP4Stco(offsets)...)
	bomb := makeMP4FromStbl(stbl)

	if len(bomb) <= 75000 || len(bomb) > 100000 {
		t.Fatalf("unexpected bomb size %d", len(bomb))
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	if err := validateMP4(bomb); err == nil {
		t.Fatal("expected validateMP4 to reject overlapping sample bomb, got nil")
	}
	if aacCompiled {
		if _, _, err := openAudioDecoder(bomb, ".m4a"); err == nil {
			t.Fatal("expected openAudioDecoder to reject overlapping sample bomb, got nil")
		}
	}

	runtime.ReadMemStats(&after)
	allocDelta := after.TotalAlloc - before.TotalAlloc
	if allocDelta > 16<<20 {
		t.Fatalf("rejecting 80 KB MP4 bomb allocated %d bytes (want <= 16 MiB)", allocDelta)
	}
}

func TestValidateMP4_RejectsSampleTableAbuse(t *testing.T) {
	t.Run("chunk range exceeds file size", func(t *testing.T) {
		var stbl []byte
		stbl = append(stbl, makeMP4StsdAAC()...)
		stbl = append(stbl, makeMP4StszVar([]uint32{32})...)
		stbl = append(stbl, makeMP4Stsc([]testStscEntry{{firstChunk: 1, samplesPerChunk: 1}})...)
		stbl = append(stbl, makeMP4Stco([]uint32{10000})...)
		mp4Bytes := makeMP4FromStbl(stbl)

		if _, err := mp4.NewReader(bytes.NewReader(mp4Bytes)); err == nil {
			t.Fatal("expected error for out-of-bounds MP4 chunk offset, got nil")
		}
	})

	t.Run("co64 chunk offset overflow", func(t *testing.T) {
		var stbl []byte
		stbl = append(stbl, makeMP4StsdAAC()...)
		stbl = append(stbl, makeMP4StszVar([]uint32{16})...)
		stbl = append(stbl, makeMP4Stsc([]testStscEntry{{firstChunk: 1, samplesPerChunk: 1}})...)
		stbl = append(stbl, makeMP4Co64([]uint64{math.MaxUint64 - 4})...)
		mp4Bytes := makeMP4FromStbl(stbl)

		if _, err := mp4.NewReader(bytes.NewReader(mp4Bytes)); err == nil {
			t.Fatal("expected error for overflowing co64 chunk offset, got nil")
		}
	})

	t.Run("constant sampleSize=1 exceeding maxMP4Samples", func(t *testing.T) {
		mdat := makeMP4Box("mdat", make([]byte, maxMP4Samples+16))
		var stbl []byte
		stbl = append(stbl, makeMP4StsdAAC()...)
		stbl = append(stbl, makeMP4StszConst(1, maxMP4Samples+1)...)
		stbl = append(stbl, makeMP4Stsc([]testStscEntry{{firstChunk: 1, samplesPerChunk: maxMP4Samples + 1}})...)
		stbl = append(stbl, makeMP4Stco([]uint32{0})...)
		mp4Bytes := makeMP4FromStbl(stbl, mdat)

		if err := validateMP4(mp4Bytes); err == nil {
			t.Fatal("expected error for MP4 stsz exceeding maxMP4Samples, got nil")
		}
	})

	t.Run("non-monotonic stsc first_chunk", func(t *testing.T) {
		mdat := makeMP4Box("mdat", make([]byte, 256))
		var stbl []byte
		stbl = append(stbl, makeMP4StsdAAC()...)
		stbl = append(stbl, makeMP4StszVar([]uint32{16, 16})...)
		stbl = append(stbl, makeMP4Stsc([]testStscEntry{
			{firstChunk: 1, samplesPerChunk: 1},
			{firstChunk: 1, samplesPerChunk: 1},
		})...)
		stbl = append(stbl, makeMP4Stco([]uint32{0, 32})...)
		mp4Bytes := makeMP4FromStbl(stbl, mdat)

		if err := validateMP4(mp4Bytes); err == nil {
			t.Fatal("expected error for non-monotonic stsc first_chunk, got nil")
		}
	})
}

func TestValidateMP4_AllowsValidLayouts(t *testing.T) {
	t.Run("out-of-order non-overlapping chunks", func(t *testing.T) {
		mdat := makeMP4Box("mdat", make([]byte, 256))
		var stbl []byte
		stbl = append(stbl, makeMP4StsdAAC()...)
		stbl = append(stbl, makeMP4StszVar([]uint32{16, 16, 16})...)
		stbl = append(stbl, makeMP4Stsc([]testStscEntry{
			{firstChunk: 1, samplesPerChunk: 2},
			{firstChunk: 2, samplesPerChunk: 1},
		})...)
		// Chunk 1 at [100, 132), Chunk 2 at [40, 56): out of order, non-overlapping.
		stbl = append(stbl, makeMP4Stco([]uint32{100, 40})...)
		mp4Bytes := makeMP4FromStbl(stbl, mdat)

		if err := validateMP4(mp4Bytes); err != nil {
			t.Fatalf("expected valid out-of-order non-overlapping MP4 to pass, got: %v", err)
		}
		// Confirm our synthetic MP4 helper parses all the way through
		// go-mediatoolkit's mp4.NewReader (including esds + sliceAccessUnits).
		rd, err := mp4.NewReader(bytes.NewReader(mp4Bytes))
		if err != nil {
			t.Fatalf("expected mp4.NewReader to accept valid synthetic MP4, got: %v", err)
		}
		if got := len(rd.AccessUnits()); got != 3 {
			t.Fatalf("mp4.NewReader access units = %d, want 3", got)
		}
	})

	t.Run("auxiliary track with zero samples", func(t *testing.T) {
		ftyp := makeMP4Box("ftyp", []byte("M4A \x00\x00\x00\x00M4A "))
		emptyStbl := append(makeMP4StszVar(nil), makeMP4Stsc(nil)...)
		emptyStbl = append(emptyStbl, makeMP4Stco(nil)...)
		emptyTrak := makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", emptyStbl))))

		var audioStbl []byte
		audioStbl = append(audioStbl, makeMP4StsdAAC()...)
		audioStbl = append(audioStbl, makeMP4StszVar([]uint32{16})...)
		audioStbl = append(audioStbl, makeMP4Stsc([]testStscEntry{{firstChunk: 1, samplesPerChunk: 1}})...)
		audioStbl = append(audioStbl, makeMP4Stco([]uint32{0})...)
		audioTrak := makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", audioStbl))))

		moov := makeMP4Box("moov", append(emptyTrak, audioTrak...))
		mp4Bytes := append(ftyp, moov...)

		if err := validateMP4(mp4Bytes); err != nil {
			t.Fatalf("expected MP4 with empty auxiliary track to pass, got: %v", err)
		}
	})

	t.Run("Android/QuickTime moov meta without FullBox header", func(t *testing.T) {
		ftyp := makeMP4Box("ftyp", []byte("mp42\x00\x00\x00\x00isommp42"))
		mdat := makeMP4Box("mdat", make([]byte, 64))

		// Android MediaMuxer writes a QuickTime-style moov/meta container whose
		// child boxes (hdlr, keys, ilst) begin immediately at offset 0 with no
		// 4-byte ISO FullBox version+flags prefix.
		hdlrBody := make([]byte, 25)
		copy(hdlrBody[8:12], "mdta")
		hdlr := makeMP4Box("hdlr", hdlrBody)
		keys := makeMP4Box("keys", []byte("\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x1bmdtacom.android.version"))
		qtMeta := makeMP4Box("meta", append(hdlr, keys...))

		var stbl []byte
		stbl = append(stbl, makeMP4StsdAAC()...)
		stbl = append(stbl, makeMP4StszVar([]uint32{16})...)
		stbl = append(stbl, makeMP4Stsc([]testStscEntry{{firstChunk: 1, samplesPerChunk: 1}})...)
		stbl = append(stbl, makeMP4Stco([]uint32{0})...)
		trak := makeMP4Box("trak", makeMP4Box("mdia", makeMP4Box("minf", makeMP4Box("stbl", stbl))))
		moov := makeMP4Box("moov", append(qtMeta, trak...))

		mp4Bytes := append(append(ftyp, moov...), mdat...)
		if err := validateMP4(mp4Bytes); err != nil {
			t.Fatalf("expected Android/QuickTime moov/meta MP4 to pass validateMP4, got: %v", err)
		}
		if _, err := mp4.NewReader(bytes.NewReader(mp4Bytes)); err != nil {
			t.Fatalf("expected mp4.NewReader to accept Android/QuickTime moov/meta MP4, got: %v", err)
		}
	})
}

func TestValidateMP4_RejectsEsdsVarintOverflow(t *testing.T) {
	wrapEsds := func(esdsPayload []byte) []byte {
		esdsBox := makeMP4Box("esds", esdsPayload)
		mp4aPayload := make([]byte, 28, 28+len(esdsBox))
		binary.BigEndian.PutUint16(mp4aPayload[16:18], 1)
		binary.BigEndian.PutUint16(mp4aPayload[18:20], 16)
		binary.BigEndian.PutUint32(mp4aPayload[24:28], 44100<<16)
		mp4aPayload = append(mp4aPayload, esdsBox...)
		mp4aBox := makeMP4Box("mp4a", mp4aPayload)
		stsdPayload := make([]byte, 8, 8+len(mp4aBox))
		binary.BigEndian.PutUint32(stsdPayload[4:8], 1)
		stsdPayload = append(stsdPayload, mp4aBox...)
		return makeMP4FromStbl(makeMP4Box("stsd", stsdPayload))
	}

	t.Run("overlong varint causing int overflow infinite loop", func(t *testing.T) {
		// 10-byte varint with continuation bits set, crafted to overflow 64-bit int
		// to a negative number such that i+size == 0 in go-mediatoolkit's findDescriptor.
		esdsPayload := []byte{
			0x00, 0x00, 0x00, 0x00, // FullBox version+flags
			0x01,                                                       // non-matching tag
			0x81, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x75, // 10-byte varint (>4 bytes)
		}
		if err := validateMP4(wrapEsds(esdsPayload)); err == nil {
			t.Fatal("expected validateMP4 to reject >4-byte esds descriptor varint")
		}
	})

	t.Run("5-byte varint exceeds ISO 14496-1 4-byte cap", func(t *testing.T) {
		esdsPayload := []byte{
			0x00, 0x00, 0x00, 0x00,
			0x03,
			0x80, 0x80, 0x80, 0x80, 0x03, // 5-byte varint
			0x00, 0x00, 0x00,
		}
		if err := validateMP4(wrapEsds(esdsPayload)); err == nil {
			t.Fatal("expected validateMP4 to reject 5-byte esds descriptor varint")
		}
	})

	t.Run("nested DecoderConfigDescriptor overlong varint", func(t *testing.T) {
		badInner := []byte{0x05, 0x80, 0x80, 0x80, 0x80, 0x02, 0x12, 0x08}
		decCfgBody := make([]byte, 13+len(badInner))
		copy(decCfgBody[13:], badInner)
		decCfg := append([]byte{0x04, byte(len(decCfgBody))}, decCfgBody...)
		esBody := append([]byte{0x00, 0x00, 0x00}, decCfg...)
		es := append([]byte{0x03, byte(len(esBody))}, esBody...)
		esdsPayload := append([]byte{0x00, 0x00, 0x00, 0x00}, es...)
		if err := validateMP4(wrapEsds(esdsPayload)); err == nil {
			t.Fatal("expected validateMP4 to reject overlong varint inside nested esds descriptor")
		}
	})
}
