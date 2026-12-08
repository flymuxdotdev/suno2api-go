package data

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func encryptTestPlayback(t *testing.T, jwt, clipID string, plain []byte) (keyB64, ivB64 string, ciphertext []byte) {
	t.Helper()
	ctrKey := []byte("0123456789abcdef")
	ctrIV := []byte("fedcba9876543210")

	block, err := aes.NewCipher(ctrKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext = make([]byte, len(plain))
	cipher.NewCTR(block, ctrIV).XORKeyStream(ciphertext, plain)

	wrap := sha256.Sum256([]byte(jwt))
	wrapBlock, err := aes.NewCipher(wrap[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(wrapBlock)
	if err != nil {
		t.Fatal(err)
	}
	nonce1 := []byte("111111111111")
	nonce2 := []byte("222222222222")
	keyBlob := append(append([]byte{}, nonce1...), gcm.Seal(nil, nonce1, ctrKey, []byte(clipID))...)
	ivBlob := append(append([]byte{}, nonce2...), gcm.Seal(nil, nonce2, ctrIV, []byte(clipID))...)
	return base64.StdEncoding.EncodeToString(keyBlob), base64.StdEncoding.EncodeToString(ivBlob), ciphertext
}

func TestDecryptSunoPlayback(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.payload.sig"
	clipID := "11111111-2222-3333-4444-555555555555"
	m4a := append([]byte{0x00, 0x00, 0x00, 0x18}, []byte("ftypM4A \x00\x00\x00\x00M4A mp42")...)

	keyB64, ivB64, ct := encryptTestPlayback(t, jwt, clipID, m4a)

	plain, contentType, err := decryptSunoPlayback(jwt, clipID, keyB64, ivB64, ct)
	if err != nil {
		t.Fatalf("decryptSunoPlayback: %v", err)
	}
	if !bytes.Equal(plain, m4a) {
		t.Fatalf("plaintext mismatch")
	}
	if contentType != "audio/mp4" {
		t.Fatalf("contentType=%q want audio/mp4", contentType)
	}

	// Wrong JWT fails GCM unwrap and wraps biz.ErrSunoMediaInvalid.
	if _, _, err := decryptSunoPlayback("wrong-jwt", clipID, keyB64, ivB64, ct); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("wrong jwt err = %v; want wrapped biz.ErrSunoMediaInvalid", err)
	}
	// Wrong clipID (AAD) fails GCM unwrap and wraps biz.ErrSunoMediaInvalid.
	if _, _, err := decryptSunoPlayback(jwt, "other-clip", keyB64, ivB64, ct); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("wrong clipID err = %v; want wrapped biz.ErrSunoMediaInvalid", err)
	}

	// Non-audio plaintext is rejected and wraps biz.ErrSunoMediaInvalid.
	key2, iv2, ct2 := encryptTestPlayback(t, jwt, clipID, []byte("not-an-audio-file-at-all"))
	if _, _, err := decryptSunoPlayback(jwt, clipID, key2, iv2, ct2); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("non-audio err = %v; want wrapped biz.ErrSunoMediaInvalid", err)
	}
}

func TestDetectAudioContentTypeStrictMPEGAndRIFF(t *testing.T) {
	// 1. Random ciphertext starting with 0xFF 0xE0..0xFF must NOT false-positive as MP3.
	for _, bogus := range [][]byte{
		append([]byte{0xFF, 0xE0, 0x00, 0x00}, make([]byte, 512)...), // reserved version/layer/bitrate
		append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 512)...), // valid first frame header, NO second frame sync at offset 417
		append([]byte{0xFF, 0xFB, 0xF0, 0x00}, make([]byte, 512)...), // bad bitrate index 1111
		append([]byte{0xFF, 0xFB, 0x9C, 0x00}, make([]byte, 512)...), // reserved sample rate 11
	} {
		if ct, ok := detectAudioContentType(bogus); ok {
			t.Errorf("expected bogus bytes %x to be rejected, got %q", bogus[:4], ct)
		}
	}

	// 2. Valid MPEG-1 Layer III (128kbps, 44100Hz, no padding -> frameLen = 417) with second frame sync at offset 417.
	mp3 := make([]byte, 417*2)
	// Frame 1: 0xFF 0xFB 0x90 0x00 (MPEG1=11, LayerIII=01, noCRC=1, bitrate=1001=128k, sr=00=44.1k, pad=0)
	copy(mp3[0:4], []byte{0xFF, 0xFB, 0x90, 0x00})
	// Frame 2 at offset 417: matching MPEG1 Layer III header.
	copy(mp3[417:421], []byte{0xFF, 0xFB, 0x90, 0x00})
	if ct, ok := detectAudioContentType(mp3); !ok || ct != "audio/mpeg" {
		t.Fatalf("valid 2-frame MP3 = %q, %v; want audio/mpeg", ct, ok)
	}

	// 3. RIFF requires WAVE at bytes 8..12 (reject WEBP / AVI).
	if ct, ok := detectAudioContentType([]byte("RIFF\x24\x00\x00\x00WEBPxxxx")); ok {
		t.Fatalf("RIFF/WEBP should not match audio/wav, got %q", ct)
	}
	if ct, ok := detectAudioContentType([]byte("RIFF\x24\x00\x00\x00WAVEfmt ")); !ok || ct != "audio/wav" {
		t.Fatalf("RIFF/WAVE = %q, %v; want audio/wav", ct, ok)
	}
}
