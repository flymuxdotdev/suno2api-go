// Package secure holds the security primitives sign-in is built on:
// password hashing, opaque tokens and encryption of small secrets.
package secure

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argon2id parameters per the OWASP Password Storage Cheat Sheet
// (m=19 MiB, t=2, p=1). Hashes made with other parameters still verify;
// NeedsRehash reports them so a successful login can upgrade them.
const (
	argonMemory  = 19 * 1024
	argonTime    = 2
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16
)

var b64 = base64.RawStdEncoding

// dummyHash is verified against when an account does not exist, so a login
// for an unknown email costs as much as one with a wrong password.
var dummyHash = HashPassword("suno2api-dummy-password")

// HashPassword returns an argon2id hash in PHC string format.
func HashPassword(password string) string {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key))
}

// VerifyPassword reports whether password matches hash. An empty hash
// (unknown account) is checked against a dummy hash and always fails, in
// about the same time as a real check.
func VerifyPassword(hash, password string) bool {
	if hash == "" {
		_, _ = verify(dummyHash, password)
		return false
	}
	ok, err := verify(hash, password)
	return err == nil && ok
}

// NeedsRehash reports whether hash was made with other parameters than the
// current ones.
func NeedsRehash(hash string) bool {
	p, err := parse(hash)
	return err != nil || p.memory != argonMemory || p.time != argonTime || p.threads != argonThreads || len(p.key) != argonKeyLen
}

type argonParams struct {
	memory    uint32
	time      uint32
	threads   uint8
	salt, key []byte
}

func parse(hash string) (*argonParams, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return nil, errors.New("secure: not an argon2id hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return nil, errors.New("secure: unsupported argon2 version")
	}
	var p argonParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil {
		return nil, fmt.Errorf("secure: argon2 parameters: %w", err)
	}
	if p.time < 1 || p.threads < 1 || p.memory < 8*uint32(p.threads) {
		return nil, errors.New("secure: invalid argon2 parameters")
	}
	var err error
	if p.salt, err = b64.DecodeString(parts[4]); err != nil {
		return nil, err
	}
	if p.key, err = b64.DecodeString(parts[5]); err != nil {
		return nil, err
	}
	if len(p.key) < 16 {
		return nil, errors.New("secure: argon2 key too short")
	}
	return &p, nil
}

func verify(hash, password string) (bool, error) {
	p, err := parse(hash)
	if err != nil {
		return false, err
	}
	key := argon2.IDKey([]byte(password), p.salt, p.time, p.memory, p.threads, uint32(len(p.key)))
	return subtle.ConstantTimeCompare(key, p.key) == 1, nil
}
