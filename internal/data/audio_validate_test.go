package data

import (
	"encoding/binary"
	"testing"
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

func TestValidateVorbisHeader_RejectsOOMPackets(t *testing.T) {
	// Comment header declaring 0x80000000 comments -> would allocate 32 GiB.
	comment := make([]byte, 7+4+4)
	comment[0] = 3
	copy(comment[1:7], "vorbis")
	binary.LittleEndian.PutUint32(comment[7:11], 0)           // vendorLen = 0
	binary.LittleEndian.PutUint32(comment[11:15], 0x80000000) // numComments = 2^31

	if err := validateVorbisHeader(comment); err == nil {
		t.Fatal("expected error for Vorbis comment header with huge numComments, got nil")
	}

	// Setup header with codebook entries == 0 (would underflow numEntries*2 - 2 to 0xFFFFFFFE).
	setupZero := make([]byte, 7+1+3+2+3+1)
	setupZero[0] = 5
	copy(setupZero[1:7], "vorbis")
	setupZero[7] = 0 // 1 codebook
	// Sync 0x564342 in little-endian bits: 0x42, 0x43, 0x56
	setupZero[8] = 0x42
	setupZero[9] = 0x43
	setupZero[10] = 0x56
	// dims = 2, entries = 0
	setupZero[11] = 2
	setupZero[12] = 0
	setupZero[13] = 0
	setupZero[14] = 0
	setupZero[15] = 0

	if err := validateVorbisHeader(setupZero); err == nil {
		t.Fatal("expected error for Vorbis setup header with 0 codebook entries, got nil")
	}
}
