package data

import (
	"testing"
	"time"
)

func TestEvaluateSessionExpiryAbsoluteLifetime(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	sessionTTL := 7 * 24 * time.Hour
	maxTTL := 30 * 24 * time.Hour

	// Past 30-day absolute lifetime -> expired.
	d := evaluateSessionExpiry(now.Add(-31*24*time.Hour).Unix(), 5*24*time.Hour, sessionTTL, maxTTL, now)
	if !d.expired {
		t.Fatalf("session older than 30d not expired: %+v", d)
	}

	// Missing/zero created_at -> expired.
	if d := evaluateSessionExpiry(0, 5*24*time.Hour, sessionTTL, maxTTL, now); !d.expired {
		t.Fatalf("zero created_at not expired: %+v", d)
	}

	// Fresh session in first half of TTL -> no renewal or clamp.
	d = evaluateSessionExpiry(now.Add(-24*time.Hour).Unix(), 6*24*time.Hour, sessionTTL, maxTTL, now)
	if d.expired || d.renewTTL != 0 || d.clampTTL != 0 {
		t.Fatalf("fresh session decision = %+v, want no-op", d)
	}

	// Second half of TTL with plenty of absolute lifetime -> slides to full sessionTTL.
	d = evaluateSessionExpiry(now.Add(-10*24*time.Hour).Unix(), 2*24*time.Hour, sessionTTL, maxTTL, now)
	if d.expired || d.renewTTL != sessionTTL {
		t.Fatalf("normal sliding decision = %+v, want renewTTL=%v", d, sessionTTL)
	}

	// Second half of TTL near 30-day cap -> slides only to remaining absolute lifetime (2 days).
	d = evaluateSessionExpiry(now.Add(-28*24*time.Hour).Unix(), 1*24*time.Hour, sessionTTL, maxTTL, now)
	if d.expired || d.renewTTL != 2*24*time.Hour {
		t.Fatalf("capped sliding decision = %+v, want renewTTL=48h", d)
	}

	// Left TTL exceeds remaining absolute lifetime -> clamped down to remaining.
	d = evaluateSessionExpiry(now.Add(-29*24*time.Hour).Unix(), 4*24*time.Hour, sessionTTL, maxTTL, now)
	if d.expired || d.clampTTL != 24*time.Hour || d.renewTTL != 0 {
		t.Fatalf("clamp decision = %+v, want clampTTL=24h", d)
	}
}
