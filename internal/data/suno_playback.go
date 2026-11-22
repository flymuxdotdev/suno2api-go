package data

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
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
		return nil, "", fmt.Errorf("suno decrypt: empty jwt")
	}
	if clipID == "" {
		return nil, "", fmt.Errorf("suno decrypt: empty clip id")
	}
	if len(ciphertext) == 0 {
		return nil, "", fmt.Errorf("suno decrypt: empty ciphertext")
	}

	wrapKey := sha256.Sum256([]byte(jwt))
	aad := []byte(clipID)

	ctrKey, err := unwrapSunoGCM(keyB64, wrapKey[:], aad)
	if err != nil {
		return nil, "", fmt.Errorf("suno decrypt key: %w", err)
	}
	if len(ctrKey) != sunoCTRKeyLen {
		return nil, "", fmt.Errorf("suno decrypt key: inner key is %d bytes, want %d", len(ctrKey), sunoCTRKeyLen)
	}

	ctrIV, err := unwrapSunoGCM(ivB64, wrapKey[:], aad)
	if err != nil {
		return nil, "", fmt.Errorf("suno decrypt iv: %w", err)
	}
	if len(ctrIV) != sunoCTRIVLen {
		return nil, "", fmt.Errorf("suno decrypt iv: inner iv is %d bytes, want %d", len(ctrIV), sunoCTRIVLen)
	}

	plain, err := decryptSunoAESCTR(ctrKey, ctrIV, ciphertext)
	if err != nil {
		return nil, "", err
	}
	ct, ok := detectAudioContentType(plain)
	if !ok {
		return nil, "", fmt.Errorf("suno decrypt: plaintext is not a recognized audio container")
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
	switch string(buf[:4]) {
	case "OggS":
		return "audio/ogg", true
	case "RIFF":
		return "audio/wav", true
	}
	if string(buf[:3]) == "ID3" {
		return "audio/mpeg", true
	}
	// Raw MP3 frame sync (MPEG-1/2 Layer III).
	if buf[0] == 0xFF && (buf[1]&0xE0) == 0xE0 {
		return "audio/mpeg", true
	}
	return "", false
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
