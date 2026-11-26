package biz

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

const (
	// AdminAPIKeyPrefix distinguishes console personal access tokens from
	// client data-plane keys (sk-suno-...).
	AdminAPIKeyPrefix = "sk-admin-"

	maxAdminAPIKeysPerUser = 20
	maxAdminAPIKeyNameLen  = 64
	maxAdminAPIKeyDays     = 3650
)

// ErrAdminAPIKeyNotFound is returned when deleting a missing or non-owned key.
var ErrAdminAPIKeyNotFound = kerrors.NotFound("NOT_FOUND", "API key not found")

// AdminAPIKey is a personal access token bound to a console user for calling
// /api/ control-plane endpoints programmatically.
type AdminAPIKey struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Name       string
	KeyHash    string
	MaskedKey  string
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// Expired reports whether the key has passed its optional expiry time.
func (k *AdminAPIKey) Expired(now time.Time) bool {
	return k != nil && k.ExpiresAt != nil && now.After(*k.ExpiresAt)
}

// AdminAPIKeyRepo persists personal admin API keys in Postgres.
type AdminAPIKeyRepo interface {
	ListByUser(ctx context.Context, userID uuid.UUID) ([]*AdminAPIKey, error)
	GetByHash(ctx context.Context, keyHash string) (*AdminAPIKey, error)
	Create(ctx context.Context, key *AdminAPIKey) (*AdminAPIKey, error)
	TouchLastUsed(ctx context.Context, id uuid.UUID, at time.Time) error
	DeleteByUser(ctx context.Context, userID, id uuid.UUID) error
	DeleteAllByUser(ctx context.Context, userID uuid.UUID) error
}

func generateAdminAPIKey() (plain, hash, masked string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("admin api key rand: %w", err)
	}
	plain = AdminAPIKeyPrefix + base64.RawURLEncoding.EncodeToString(buf)
	hash = hashAdminAPIKey(plain)
	masked = maskAdminAPIKey(plain)
	return plain, hash, masked, nil
}

func hashAdminAPIKey(plain string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(plain)))
	return hex.EncodeToString(sum[:])
}

func maskAdminAPIKey(plain string) string {
	if len(plain) <= len(AdminAPIKeyPrefix)+8 {
		return AdminAPIKeyPrefix + "****"
	}
	return plain[:len(AdminAPIKeyPrefix)+4] + "…" + plain[len(plain)-4:]
}
