package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// Box encrypts small secrets at rest (such as the SSO client secret) with AES-256-GCM under a
// key derived from the configured secret for one purpose.
type Box struct {
	aead cipher.AEAD
}

// MinSecretKeyLen is the shortest secret key accepted.
const MinSecretKeyLen = 32

// DeriveKey derives a 32-byte domain-separated key for purpose from secretKey
// using HKDF-SHA256.
func DeriveKey(secretKey, purpose string) ([]byte, error) {
	if len(secretKey) < MinSecretKeyLen {
		return nil, errors.New("secure: secret key must be at least 32 bytes")
	}
	return hkdf.Key(sha256.New, []byte(secretKey), nil, purpose, 32)
}

// NewBox derives a key for purpose from secretKey.
func NewBox(secretKey, purpose string) (*Box, error) {
	key, err := DeriveKey(secretKey, purpose)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext; the result is base64 and safe to store as text.
func (b *Box) Seal(plaintext string) string {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return base64.RawStdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plaintext), nil))
}

// Open decrypts what Seal returned.
func (b *Box) Open(sealed string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("secure: malformed ciphertext")
	}
	plain, err := b.aead.Open(nil, raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():], nil)
	if err != nil {
		return "", errors.New("secure: cannot decrypt")
	}
	return string(plain), nil
}
