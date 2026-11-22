package data

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"testing"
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

	// Wrong JWT fails GCM unwrap.
	if _, _, err := decryptSunoPlayback("wrong-jwt", clipID, keyB64, ivB64, ct); err == nil {
		t.Fatal("expected error with wrong jwt")
	}
	// Wrong clipID (AAD) fails GCM unwrap.
	if _, _, err := decryptSunoPlayback(jwt, "other-clip", keyB64, ivB64, ct); err == nil {
		t.Fatal("expected error with wrong clipID")
	}

	// Non-audio plaintext is rejected.
	key2, iv2, ct2 := encryptTestPlayback(t, jwt, clipID, []byte("not-an-audio-file-at-all"))
	if _, _, err := decryptSunoPlayback(jwt, clipID, key2, iv2, ct2); err == nil {
		t.Fatal("expected error for non-audio plaintext")
	}
}
