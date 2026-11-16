package secure

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"math/big"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

const (
	// TOTPStep is the code period.
	TOTPStep = 30 * time.Second
	// totpDrift accepts the previous and next step to tolerate clock drift.
	totpDrift = 1

	RecoveryCodeCount = 10
	// No 0/O/1/I, so codes survive being read aloud or written down.
	recoveryAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// NewTOTP returns a new secret and its otpauth:// URI for the account.
func NewTOTP(issuer, account string) (secret, uri string, err error) {
	key, err := totp.Generate(totp.GenerateOpts{Issuer: issuer, AccountName: account})
	if err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// VerifyTOTP returns the time step code matches at, or -1. A step at or
// before lastStep is rejected, so an observed code cannot be replayed
// within its validity window; pass -1 when there is none.
func VerifyTOTP(secret, code string, lastStep int64, now time.Time) int64 {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return -1
	}
	current := now.Unix() / int64(TOTPStep/time.Second)
	for step := current - totpDrift; step <= current+totpDrift; step++ {
		if step <= lastStep {
			continue
		}
		want, err := totp.GenerateCodeCustom(secret, time.Unix(step*int64(TOTPStep/time.Second), 0), totp.ValidateOpts{
			Period: uint(TOTPStep / time.Second), Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
		})
		if err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return step
		}
	}
	return -1
}

// NewRecoveryCodes returns RecoveryCodeCount codes like ABCD-EFGH-JKLM.
func NewRecoveryCodes() []string {
	codes := make([]string, RecoveryCodeCount)
	max := big.NewInt(int64(len(recoveryAlphabet)))
	for i := range codes {
		var b strings.Builder
		for j := range 12 {
			if j > 0 && j%4 == 0 {
				b.WriteByte('-')
			}
			n, err := rand.Int(rand.Reader, max)
			if err != nil {
				panic(err)
			}
			b.WriteByte(recoveryAlphabet[n.Int64()])
		}
		codes[i] = b.String()
	}
	return codes
}

// HashRecoveryCode normalises case, dashes and spaces before hashing, so
// the code is accepted however it was typed.
func HashRecoveryCode(code string) string {
	normalized := strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(strings.TrimSpace(code)))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}
