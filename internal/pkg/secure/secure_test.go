package secure

import (
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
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
	if HashPassword("same") == HashPassword("same") {
		t.Fatal("hashes are not salted")
	}
	if NeedsRehash(hash) {
		t.Fatal("a current hash wants a rehash")
	}
	weaker := "$argon2id$v=19$m=4096,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$" + strings.Repeat("A", 43)
	if !NeedsRehash(weaker) {
		t.Fatal("a hash with old parameters does not want a rehash")
	}
}

func TestTokens(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == b || len(a) != 43 {
		t.Fatalf("tokens %q, %q: want distinct 256-bit URL-safe strings", a, b)
	}
	if HashToken(a) == a || HashToken(a) != HashToken(a) || len(HashToken(a)) != 64 {
		t.Fatal("HashToken is not a stable SHA-256 hex digest")
	}
}

func TestVerifyTOTP(t *testing.T) {
	secret, uri, err := NewTOTP("Suno2API", "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "otpauth://totp/Suno2API:a@example.com?") {
		t.Fatalf("uri = %q", uri)
	}
	now := time.Unix(1_800_000_000, 0)
	step := now.Unix() / 30
	code := func(at time.Time) string {
		c, err := totp.GenerateCode(secret, at)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	if got := VerifyTOTP(secret, code(now), -1, now); got != step {
		t.Fatalf("current code matched step %d, want %d", got, step)
	}
	if got := VerifyTOTP(secret, code(now.Add(-30*time.Second)), -1, now); got != step-1 {
		t.Fatal("the previous step is not accepted for clock drift")
	}
	if got := VerifyTOTP(secret, code(now.Add(-60*time.Second)), -1, now); got != -1 {
		t.Fatal("a code two steps old was accepted")
	}
	// Replay guard: a step at or before the last accepted one fails.
	if got := VerifyTOTP(secret, code(now), step, now); got != -1 {
		t.Fatal("a replayed code was accepted")
	}
	if got := VerifyTOTP(secret, code(now.Add(30*time.Second)), step, now); got != step+1 {
		t.Fatal("the next step was rejected after a login at the current one")
	}
	if VerifyTOTP(secret, "12345", -1, now) != -1 || VerifyTOTP(secret, "abcdef", -1, now) != -1 {
		t.Fatal("a malformed code was accepted")
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes := NewRecoveryCodes()
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("got %d codes", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 14 || c[4] != '-' || c[9] != '-' || strings.ContainsAny(c, "01OI") {
			t.Fatalf("code %q is not XXXX-XXXX-XXXX from the unambiguous alphabet", c)
		}
		seen[c] = true
	}
	if len(seen) != len(codes) {
		t.Fatal("duplicate recovery codes")
	}
	c := codes[0]
	typed := strings.ToLower(strings.ReplaceAll(c, "-", " "))
	if HashRecoveryCode(typed) != HashRecoveryCode(c) {
		t.Fatal("case and separators change the recovery code hash")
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
