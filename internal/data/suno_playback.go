package data

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	sunoGCMNonceLen = 12
	sunoWrappedLen  = 44 // nonce(12) + ciphertext(16) + tag(16)
	sunoCTRKeyLen   = 16
	sunoCTRIVLen    = 16
)

// decryptSunoPlayback unwraps Studio /api/mango/rights blobs with SHA-256(jwt)
// as the AES-256-GCM wrapping key (AAD = clipID) and AES-128-CTR-decrypts the
// CloudFront ciphertext. jwt must be the exact Bearer JWT used to fetch rights.
func decryptSunoPlayback(jwt, clipID, keyB64, ivB64 string, ciphertext []byte) ([]byte, string, error) {
	jwt = strings.TrimSpace(jwt)
	clipID = strings.TrimSpace(clipID)
	if jwt == "" {
		return nil, "", fmt.Errorf("%w: suno decrypt: empty jwt", biz.ErrSunoMediaInvalid)
	}
	if clipID == "" {
		return nil, "", fmt.Errorf("%w: suno decrypt: empty clip id", biz.ErrSunoMediaInvalid)
	}
	if len(ciphertext) == 0 {
		return nil, "", fmt.Errorf("%w: suno decrypt: empty ciphertext", biz.ErrSunoMediaInvalid)
	}

	wrapKey := sha256.Sum256([]byte(jwt))
	aad := []byte(clipID)

	ctrKey, err := unwrapSunoGCM(keyB64, wrapKey[:], aad)
	if err != nil {
		return nil, "", fmt.Errorf("%w: suno decrypt key: %v", biz.ErrSunoMediaInvalid, err)
	}
	if len(ctrKey) != sunoCTRKeyLen {
		return nil, "", fmt.Errorf("%w: suno decrypt key: inner key is %d bytes, want %d", biz.ErrSunoMediaInvalid, len(ctrKey), sunoCTRKeyLen)
	}

	ctrIV, err := unwrapSunoGCM(ivB64, wrapKey[:], aad)
	if err != nil {
		return nil, "", fmt.Errorf("%w: suno decrypt iv: %v", biz.ErrSunoMediaInvalid, err)
	}
	if len(ctrIV) != sunoCTRIVLen {
		return nil, "", fmt.Errorf("%w: suno decrypt iv: inner iv is %d bytes, want %d", biz.ErrSunoMediaInvalid, len(ctrIV), sunoCTRIVLen)
	}

	plain, err := decryptSunoAESCTR(ctrKey, ctrIV, ciphertext)
	if err != nil {
		return nil, "", fmt.Errorf("%w: suno decrypt aes-ctr: %v", biz.ErrSunoMediaInvalid, err)
	}
	ct, ok := detectAudioContentType(plain)
	if !ok {
		return nil, "", fmt.Errorf("%w: suno decrypt: plaintext is not a recognized audio container", biz.ErrSunoMediaInvalid)
	}
	return plain, ct, nil
}

// detectAudioContentType inspects magic bytes to verify an audio container and
// return its MIME type.
func detectAudioContentType(buf []byte) (string, bool) {
	if len(buf) < 12 {
		return "", false
	}
	if string(buf[4:8]) == "ftyp" {
		return "audio/mp4", true
	}
	if string(buf[:4]) == "OggS" {
		return "audio/ogg", true
	}
	if string(buf[:4]) == "RIFF" && string(buf[8:12]) == "WAVE" {
		return "audio/wav", true
	}
	if string(buf[:3]) == "ID3" {
		return "audio/mpeg", true
	}
	// Raw MPEG audio frame stream: validate full header fields and verify a
	// matching second MPEG frame sync at the computed frame length offset.
	if isValidMPEGFrameStream(buf) {
		return "audio/mpeg", true
	}
	return "", false
}

var (
	mpeg1SampleRates  = [3]int{44100, 48000, 32000}
	mpeg2SampleRates  = [3]int{22050, 24000, 16000}
	mpeg25SampleRates = [3]int{11025, 12000, 8000}

	mpeg1Layer1Bitrates = [15]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448}
	mpeg1Layer2Bitrates = [15]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384}
	mpeg1Layer3Bitrates = [15]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	mpeg2Layer1Bitrates = [15]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256}
	mpeg2Layer23Bitrate = [15]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
)

func parseMPEGFrameHeader(hdr []byte) (frameLen int, version, layer byte, ok bool) {
	if len(hdr) < 4 {
		return 0, 0, 0, false
	}
	if hdr[0] != 0xFF || (hdr[1]&0xE0) != 0xE0 {
		return 0, 0, 0, false
	}
	version = (hdr[1] >> 3) & 0x03
	layer = (hdr[1] >> 1) & 0x03
	bitrateIdx := (hdr[2] >> 4) & 0x0F
	srIdx := (hdr[2] >> 2) & 0x03
	padding := int((hdr[2] >> 1) & 0x01)

	// Reject reserved version (01), reserved layer (00), free/bad bitrate (0000/1111), reserved sample rate (11).
	if version == 0x01 || layer == 0x00 || bitrateIdx == 0x00 || bitrateIdx == 0x0F || srIdx == 0x03 {
		return 0, 0, 0, false
	}

	var sampleRate int
	switch version {
	case 0x03: // MPEG 1
		sampleRate = mpeg1SampleRates[srIdx]
	case 0x02: // MPEG 2
		sampleRate = mpeg2SampleRates[srIdx]
	case 0x00: // MPEG 2.5
		sampleRate = mpeg25SampleRates[srIdx]
	}

	var bitrateKbps int
	if version == 0x03 {
		switch layer {
		case 0x03: // Layer I
			bitrateKbps = mpeg1Layer1Bitrates[bitrateIdx]
		case 0x02: // Layer II
			bitrateKbps = mpeg1Layer2Bitrates[bitrateIdx]
		case 0x01: // Layer III
			bitrateKbps = mpeg1Layer3Bitrates[bitrateIdx]
		}
	} else {
		switch layer {
		case 0x03: // Layer I
			bitrateKbps = mpeg2Layer1Bitrates[bitrateIdx]
		case 0x02, 0x01: // Layer II / III
			bitrateKbps = mpeg2Layer23Bitrate[bitrateIdx]
		}
	}
	if bitrateKbps <= 0 || sampleRate <= 0 {
		return 0, 0, 0, false
	}
	bitrate := bitrateKbps * 1000

	switch layer {
	case 0x03: // Layer I
		frameLen = (12*bitrate/sampleRate + padding) * 4
	case 0x02: // Layer II
		frameLen = 144*bitrate/sampleRate + padding
	case 0x01: // Layer III
		if version == 0x03 {
			frameLen = 144*bitrate/sampleRate + padding
		} else {
			frameLen = 72*bitrate/sampleRate + padding
		}
	}
	if frameLen < 4 {
		return 0, 0, 0, false
	}
	return frameLen, version, layer, true
}

func isValidMPEGFrameStream(buf []byte) bool {
	frameLen, ver1, layer1, ok := parseMPEGFrameHeader(buf)
	if !ok || frameLen+4 > len(buf) {
		return false
	}
	_, ver2, layer2, ok2 := parseMPEGFrameHeader(buf[frameLen : frameLen+4])
	return ok2 && ver1 == ver2 && layer1 == layer2
}

func unwrapSunoGCM(b64 string, wrapKey, aad []byte) ([]byte, error) {
	blob, err := decodeSunoB64(b64)
	if err != nil {
		return nil, err
	}
	if len(blob) != sunoWrappedLen {
		return nil, fmt.Errorf("expected %d-byte wrapped blob, got %d", sunoWrappedLen, len(blob))
	}
	block, err := aes.NewCipher(wrapKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, blob[:sunoGCMNonceLen], blob[sunoGCMNonceLen:], aad)
	if err != nil {
		return nil, fmt.Errorf("aes-gcm unwrap: %w", err)
	}
	return plain, nil
}

func decryptSunoAESCTR(key, counter, data []byte) ([]byte, error) {
	nonce := make([]byte, aes.BlockSize)
	copy(nonce, counter)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	cipher.NewCTR(block, nonce).XORKeyStream(out, data)
	return out, nil
}

func decodeSunoB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("empty base64")
	}
	enc := base64.StdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.URLEncoding
	}
	if n := len(s) % 4; n != 0 {
		s += strings.Repeat("=", 4-n)
	}
	return enc.DecodeString(s)
}
