package secure

import (
	"strings"
	"testing"
)

func TestPassword(t *testing.T) {
	hash := HashPassword("correct horse")
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("hash = %q, want argon2id PHC with the OWASP parameters", hash)
	}
	if !VerifyPassword(hash, "correct horse") {
		t.Fatal("the right password was rejected")
	}
	if VerifyPassword(hash, "correct horsE") || VerifyPassword(hash, "") {
		t.Fatal("a wrong password was accepted")
	}
	if VerifyPassword("", "correct horse") {
		t.Fatal("an unknown account (empty hash) was accepted")
	}
	if VerifyPassword("$argon2id$garbage", "x") {
		t.Fatal("a malformed hash was accepted")
	}
	if first, second := HashPassword("same"), HashPassword("same"); first == second {
		t.Fatal("hashes are not salted")
	}
	if NeedsRehash(hash) {
		t.Fatal("a current hash wants a rehash")
	}
	weaker := "$argon2id$v=19$m=4096,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$" + strings.Repeat("A", 43)
	if !NeedsRehash(weaker) {
		t.Fatal("a hash with old parameters does not want a rehash")
	}
	// Malformed/degenerate parameters must be rejected without panicking.
	for _, bad := range []string{
		"$argon2id$v=19$m=19456,t=0,p=1$c2FsdHNhbHRzYWx0c2FsdA$" + strings.Repeat("A", 43),
		"$argon2id$v=19$m=19456,t=2,p=0$c2FsdHNhbHRzYWx0c2FsdA$" + strings.Repeat("A", 43),
		"$argon2id$v=19$m=7,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$" + strings.Repeat("A", 43),
		"$argon2id$v=19$m=15,t=2,p=2$c2FsdHNhbHRzYWx0c2FsdA$" + strings.Repeat("A", 43),
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$AAAA", // 3-byte key (<16)
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$",     // 0-byte key
	} {
		if VerifyPassword(bad, "anything") {
			t.Errorf("degenerate hash %q was accepted", bad)
		}
		if !NeedsRehash(bad) {
			t.Errorf("degenerate hash %q did not report NeedsRehash", bad)
		}
	}
}

func TestTokens(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == b || len(a) != 43 {
		t.Fatalf("tokens %q, %q: want distinct 256-bit URL-safe strings", a, b)
	}
	if h1, h2 := HashToken(a), HashToken(a); h1 == a || h1 != h2 || len(h1) != 64 {
		t.Fatal("HashToken is not a stable SHA-256 hex digest")
	}
}

func TestBox(t *testing.T) {
	if _, err := NewBox("short", "p"); err == nil {
		t.Fatal("a short secret key was accepted")
	}
	key := strings.Repeat("k", 32)
	box, err := NewBox(key, "purpose-a")
	if err != nil {
		t.Fatal(err)
	}
	sealed := box.Seal("JBSWY3DPEHPK3PXP")
	if sealed == box.Seal("JBSWY3DPEHPK3PXP") {
		t.Fatal("sealing is deterministic (nonce reuse)")
	}
	if got, err := box.Open(sealed); err != nil || got != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	other, _ := NewBox(key, "purpose-b")
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("a box for another purpose opened the secret")
	}
	tampered := []byte(sealed)
	tampered[len(tampered)-2] ^= 1
	if _, err := box.Open(string(tampered)); err == nil {
		t.Fatal("tampered ciphertext was accepted")
	}
}
