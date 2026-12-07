package data

import (
	"bytes"
	"errors"
	"testing"
)

func encodeEBMLVintSize(n int) []byte {
	switch {
	case n < 0x7f:
		return []byte{byte(0x80 | n)}
	case n < 0x3fff:
		return []byte{byte(0x40 | (n >> 8)), byte(n)}
	case n < 0x1fffff:
		return []byte{byte(0x20 | (n >> 16)), byte(n >> 8), byte(n)}
	default:
		return []byte{byte(0x10 | (n >> 24)), byte(n >> 16), byte(n >> 8), byte(n)}
	}
}

func makeEBMLElement(id []byte, body []byte) []byte {
	var out bytes.Buffer
	out.Write(id)
	out.Write(encodeEBMLVintSize(len(body)))
	out.Write(body)
	return out.Bytes()
}

func TestWebMAudioTrackCapsPacketCount(t *testing.T) {
	// Build a minimal valid WebM header + Tracks (track 1, audio, A_OPUS, 1 channel)
	// followed by laced SimpleBlocks whose total packet count exceeds maxWebMPackets.
	ebmlHeader := makeEBMLElement([]byte{0x1A, 0x45, 0xDF, 0xA3}, nil)

	trackNumber := makeEBMLElement([]byte{0xD7}, []byte{1})
	trackType := makeEBMLElement([]byte{0x83}, []byte{2}) // audio
	codecID := makeEBMLElement([]byte{0x86}, []byte("A_OPUS"))
	trackEntry := makeEBMLElement([]byte{0xAE}, append(append(trackNumber, trackType...), codecID...))
	tracks := makeEBMLElement([]byte{0x16, 0x54, 0xAE, 0x6B}, trackEntry)

	// One fixed-laced SimpleBlock with 256 1-byte frames:
	// track VINT(1)=0x81, timecode=0x00,0x00, flags=0x04 (fixed lacing=2),
	// frameCount-1=255 (256 frames), 256 bytes of 1-byte frames.
	blockBody := make([]byte, 0, 5+256)
	blockBody = append(blockBody, 0x81, 0x00, 0x00, 0x04, 255)
	blockBody = append(blockBody, bytes.Repeat([]byte{0x01}, 256)...)
	simpleBlock := makeEBMLElement([]byte{0xA3}, blockBody)

	// 1025 blocks * 256 frames = 262,400 frames > maxWebMPackets (262,144).
	blocksNeeded := maxWebMPackets/256 + 1
	var clusterBody bytes.Buffer
	clusterBody.Grow(blocksNeeded * len(simpleBlock))
	for range blocksNeeded {
		clusterBody.Write(simpleBlock)
	}
	cluster := makeEBMLElement([]byte{0x1F, 0x43, 0xB6, 0x75}, clusterBody.Bytes())
	segment := makeEBMLElement([]byte{0x18, 0x53, 0x80, 0x67}, append(tracks, cluster...))

	webm := append(ebmlHeader, segment...)
	_, _, err := webmAudioTrack(webm)
	if !errors.Is(err, errWebMTooManyPackets) {
		t.Fatalf("webmAudioTrack err = %v; want errWebMTooManyPackets", err)
	}
}
