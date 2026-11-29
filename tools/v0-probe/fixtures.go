package main

import (
	"encoding/binary"
	"math"
)

// makeSyntheticWAV generates a valid 44.1 kHz 16-bit stereo PCM WAV containing
// a gentle multi-tone chord (A4 + E5) of the requested duration in seconds.
func makeSyntheticWAV(durationSec float64) []byte {
	const (
		sampleRate = 44100
		channels   = 2
	)
	frames := int(math.Round(durationSec * sampleRate))
	if frames < 1 {
		frames = sampleRate
	}
	dataBytes := frames * channels * 2
	out := make([]byte, 44+dataBytes)
	copy(out[0:], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(36+dataBytes))
	copy(out[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:], channels)
	binary.LittleEndian.PutUint32(out[24:], sampleRate)
	binary.LittleEndian.PutUint32(out[28:], sampleRate*channels*2)
	binary.LittleEndian.PutUint16(out[32:], channels*2)
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(dataBytes))

	off := 44
	for i := 0; i < frames; i++ {
		t := float64(i) / sampleRate
		env := 1.0
		if i < 2000 {
			env = float64(i) / 2000.0
		} else if i > frames-2000 {
			env = float64(frames-i) / 2000.0
		}
		l := 0.25 * env * (math.Sin(2*math.Pi*440.0*t) + 0.5*math.Sin(2*math.Pi*659.25*t))
		r := 0.25 * env * (math.Sin(2*math.Pi*440.0*t) + 0.5*math.Sin(2*math.Pi*554.37*t))
		lv := uint16(int16(math.Round(l * 32767)))
		rv := uint16(int16(math.Round(r * 32767)))
		binary.LittleEndian.PutUint16(out[off:], lv)
		binary.LittleEndian.PutUint16(out[off+2:], rv)
		off += 4
	}
	return out
}

// makeSyntheticMIDI generates a minimal valid Standard MIDI File (Format 0,
// 480 TPQN, 4-note C major arpeggio) for testing /v0/midi/uploads.
func makeSyntheticMIDI() []byte {
	track := []byte{
		// Tempo meta event: 120 BPM (500000 us/quarter = 0x07A120)
		0x00, 0xFF, 0x51, 0x03, 0x07, 0xA1, 0x20,
		// Program change ch0 -> Acoustic Grand Piano (0)
		0x00, 0xC0, 0x00,
		// C4 on / off
		0x00, 0x90, 0x3C, 0x64,
		0x83, 0x60, 0x80, 0x3C, 0x00,
		// E4 on / off
		0x00, 0x90, 0x40, 0x64,
		0x83, 0x60, 0x80, 0x40, 0x00,
		// G4 on / off
		0x00, 0x90, 0x43, 0x64,
		0x83, 0x60, 0x80, 0x43, 0x00,
		// C5 on / off
		0x00, 0x90, 0x48, 0x64,
		0x83, 0x60, 0x80, 0x48, 0x00,
		// End of track
		0x00, 0xFF, 0x2F, 0x00,
	}
	header := []byte{
		'M', 'T', 'h', 'd',
		0x00, 0x00, 0x00, 0x06, // header length = 6
		0x00, 0x00, // format 0
		0x00, 0x01, // 1 track
		0x01, 0xE0, // 480 ticks per quarter note
		'M', 'T', 'r', 'k',
		0, 0, 0, 0, // placeholder track length
	}
	binary.BigEndian.PutUint32(header[len(header)-4:], uint32(len(track)))
	return append(header, track...)
}
