package data

import (
	"context"
	"encoding/binary"
	"testing"
)

func makeOpusTestMP4Box(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func buildSyntheticOpusMP4(channels uint8, preSkip uint16, packets [][]byte) []byte {
	// ftyp box
	ftyp := makeOpusTestMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isommp41"))

	// dOps box: ver=0, ch, preSkip, in_sr=48000, gain=0, map=0
	dOpsPayload := make([]byte, 11)
	dOpsPayload[0] = 0
	dOpsPayload[1] = channels
	binary.BigEndian.PutUint16(dOpsPayload[2:4], preSkip)
	binary.BigEndian.PutUint32(dOpsPayload[4:8], 48000)
	dOps := makeOpusTestMP4Box("dOps", dOpsPayload)

	// Opus AudioSampleEntry: 28-byte fixed header + dOps child box
	opusHdr := make([]byte, 28)
	binary.BigEndian.PutUint16(opusHdr[6:8], 1) // data_reference_index
	binary.BigEndian.PutUint16(opusHdr[16:18], uint16(channels))
	binary.BigEndian.PutUint16(opusHdr[18:20], 16)
	binary.BigEndian.PutUint32(opusHdr[24:28], 48000<<16)
	opusBox := makeOpusTestMP4Box("Opus", append(opusHdr, dOps...))

	// stsd FullBox(4) + entry_count(4) + Opus
	stsdPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(stsdPayload[4:8], 1)
	stsd := makeOpusTestMP4Box("stsd", append(stsdPayload, opusBox...))

	// stsc FullBox(4) + entry_count(4) + (first_chunk=1, samples_per_chunk=len(packets), sdi=1)
	stscPayload := make([]byte, 20)
	binary.BigEndian.PutUint32(stscPayload[4:8], 1)
	binary.BigEndian.PutUint32(stscPayload[8:12], 1)
	binary.BigEndian.PutUint32(stscPayload[12:16], uint32(len(packets)))
	binary.BigEndian.PutUint32(stscPayload[16:20], 1)
	stsc := makeOpusTestMP4Box("stsc", stscPayload)

	// stsz FullBox(4) + sample_size(4)=0 + sample_count(4) + per-sample sizes
	stszPayload := make([]byte, 12+4*len(packets))
	binary.BigEndian.PutUint32(stszPayload[8:12], uint32(len(packets)))
	var mdatBody []byte
	for i, pkt := range packets {
		binary.BigEndian.PutUint32(stszPayload[12+i*4:16+i*4], uint32(len(pkt)))
		mdatBody = append(mdatBody, pkt...)
	}
	stsz := makeOpusTestMP4Box("stsz", stszPayload)

	// Build with placeholder stco first so we know exact moov size, then patch chunk offset.
	buildWithOffset := func(chunkOff uint32) []byte {
		stcoPayload := make([]byte, 12)
		binary.BigEndian.PutUint32(stcoPayload[4:8], 1)
		binary.BigEndian.PutUint32(stcoPayload[8:12], chunkOff)
		stco := makeOpusTestMP4Box("stco", stcoPayload)

		var stblBody []byte
		stblBody = append(stblBody, stsd...)
		stblBody = append(stblBody, stsc...)
		stblBody = append(stblBody, stsz...)
		stblBody = append(stblBody, stco...)
		stbl := makeOpusTestMP4Box("stbl", stblBody)
		minf := makeOpusTestMP4Box("minf", stbl)
		mdia := makeOpusTestMP4Box("mdia", minf)
		trak := makeOpusTestMP4Box("trak", mdia)
		moov := makeOpusTestMP4Box("moov", trak)
		mdat := makeOpusTestMP4Box("mdat", mdatBody)

		var out []byte
		out = append(out, ftyp...)
		out = append(out, moov...)
		out = append(out, mdat...)
		return out
	}

	probe := buildWithOffset(0)
	mdatPayloadOff := uint32(len(probe) - len(mdatBody))
	return buildWithOffset(mdatPayloadOff)
}

func TestMP4OpusDecodeToStereoWAV(t *testing.T) {
	// Standard RFC 6716 Opus stereo 20ms CELT-only silence frame (0xFC 0xFF 0xFE).
	// 5 frames * 960 samples/frame = 4800 frames; with preSkip=312 => 4488 frames.
	pkt := []byte{0xFC, 0xFF, 0xFE}
	packets := [][]byte{pkt, pkt, pkt, pkt, pkt}
	m4a := buildSyntheticOpusMP4(2, 312, packets)

	wav, err := NewAudioConverter().ToStereoWAV(context.Background(), m4a, "m4a")
	if err != nil {
		t.Fatalf("ToStereoWAV(m4a-opus): %v", err)
	}
	if len(wav) <= 44 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid WAV header: len=%d", len(wav))
	}
	ch := binary.LittleEndian.Uint16(wav[22:24])
	sr := binary.LittleEndian.Uint32(wav[24:28])
	bps := binary.LittleEndian.Uint16(wav[34:36])
	dataBytes := binary.LittleEndian.Uint32(wav[40:44])
	gotFrames := int(dataBytes) / (int(ch) * int(bps/8))
	wantFrames := 5*960 - 312
	if ch != 2 || sr != 48000 || bps != 16 {
		t.Fatalf("wav format = ch=%d sr=%d bps=%d; want 2/48000/16", ch, sr, bps)
	}
	if gotFrames != wantFrames {
		t.Fatalf("decoded frames = %d; want %d (pre_skip=312 honored)", gotFrames, wantFrames)
	}
}

func TestMP4OpusNonOpusReturnsNil(t *testing.T) {
	// An MP4 without an Opus sample entry must return (nil, nil) so AAC path runs.
	ftyp := makeOpusTestMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isommp41"))
	moov := makeOpusTestMP4Box("moov", makeOpusTestMP4Box("trak", makeOpusTestMP4Box("mdia", makeOpusTestMP4Box("minf", makeOpusTestMP4Box("stbl", nil)))))
	dec, err := mp4Opus(append(ftyp, moov...))
	if err != nil || dec != nil {
		t.Fatalf("expected (nil, nil) for non-Opus MP4, got dec=%v err=%v", dec, err)
	}
}
