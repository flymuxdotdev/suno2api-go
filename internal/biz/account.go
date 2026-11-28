package biz

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

// AccountUsecase is the signed-in user's own account.
type AccountUsecase struct {
	users    UserRepo
	state    AuthStateRepo
	keys     AdminAPIKeyRepo
	settings SettingRepo
}

func NewAccountUsecase(users UserRepo, state AuthStateRepo, keys AdminAPIKeyRepo, settings SettingRepo) *AccountUsecase {
	return &AccountUsecase{users: users, state: state, keys: keys, settings: settings}
}

// SessionTTL returns the live session cookie lifetime from system settings.
func (uc *AccountUsecase) SessionTTL(ctx context.Context) time.Duration {
	if uc == nil {
		return DefaultAuthSettings.SessionTTL()
	}
	s, err := loadAuthSettings(ctx, uc.settings)
	if err != nil {
		return DefaultAuthSettings.SessionTTL()
	}
	return s.SessionTTL()
}

func (uc *AccountUsecase) UpdateProfile(ctx context.Context, displayName string) (*User, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, err
	}
	return uc.users.SetDisplayName(ctx, p.User.ID, displayName)
}

// ChangePassword updates the password, rotates the caller's session token,
// revokes every previous session and personal admin API key, and returns the
// new session token. Requires an interactive session.
func (uc *AccountUsecase) ChangePassword(ctx context.Context, current, next string, client Client) (string, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return "", err
	}
	if p.Session == nil {
		return "", ErrForbidden
	}
	ok, err := uc.state.Hit(ctx, limitChangePassword.scope, p.User.ID.String(), limitChangePassword.limit, limitChangePassword.window)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrRateLimited
	}
	if !secure.VerifyPassword(p.User.PasswordHash, current) {
		return "", ErrInvalidPassword
	}
	if err := uc.users.SetPasswordHash(ctx, p.User.ID, secure.HashPassword(next)); err != nil {
		return "", err
	}
	_ = uc.state.ResetHits(ctx, limitChangePassword.scope, p.User.ID.String())
	if err := revokeResetLinks(ctx, uc.state, uc.settings, p.User.ID); err != nil {
		return "", err
	}
	newToken, err := uc.state.CreateSession(ctx, p.User.ID, client.IP, client.UserAgent, uc.SessionTTL(ctx))
	if err != nil {
		return "", err
	}
	if err := uc.state.RevokeSessions(ctx, p.User.ID, secure.HashToken(newToken)); err != nil {
		return "", err
	}
	if err := uc.state.RevokeSession(ctx, p.Session); err != nil {
		return "", err
	}
	if uc.keys != nil {
		if err := uc.keys.DeleteAllByUser(ctx, p.User.ID); err != nil {
			return "", err
		}
	}
	return newToken, nil
}

// ListAdminAPIKeys returns the caller's own personal admin API keys.
func (uc *AccountUsecase) ListAdminAPIKeys(ctx context.Context) ([]*AdminAPIKey, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, err
	}
	if uc.keys == nil {
		return nil, nil
	}
	return uc.keys.ListByUser(ctx, p.User.ID)
}

// CreateAdminAPIKey issues a new personal admin API key bound to the caller.
// Requires an interactive browser session so an API key cannot mint new keys.
func (uc *AccountUsecase) CreateAdminAPIKey(ctx context.Context, name string, expiresInDays int32) (*AdminAPIKey, string, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, "", err
	}
	if p.Session == nil {
		return nil, "", ErrForbidden
	}
	if uc.keys == nil {
		return nil, "", ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxAdminAPIKeyNameLen {
		return nil, "", Invalid("name: required, at most 64 characters")
	}
	if expiresInDays < 0 || expiresInDays > maxAdminAPIKeyDays {
		return nil, "", Invalid("expiresInDays: must be between 0 and 3650")
	}
	existing, err := uc.keys.ListByUser(ctx, p.User.ID)
	if err != nil {
		return nil, "", err
	}
	if len(existing) >= maxAdminAPIKeysPerUser {
		return nil, "", Invalid("at most 20 admin API keys per user")
	}
	plain, hash, masked, err := generateAdminAPIKey()
	if err != nil {
		return nil, "", err
	}
	var expiresAt *time.Time
	if expiresInDays > 0 {
		t := time.Now().UTC().Add(time.Duration(expiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}
	created, err := uc.keys.Create(ctx, &AdminAPIKey{
		UserID:    p.User.ID,
		Name:      name,
		KeyHash:   hash,
		MaskedKey: masked,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		return nil, "", err
	}
	return created, plain, nil
}

// DeleteAdminAPIKey revokes one of the caller's personal admin API keys.
// Requires an interactive browser session.
func (uc *AccountUsecase) DeleteAdminAPIKey(ctx context.Context, id uuid.UUID) error {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return err
	}
	if p.Session == nil {
		return ErrForbidden
	}
	if uc.keys == nil {
		return ErrAdminAPIKeyNotFound
	}
	return uc.keys.DeleteByUser(ctx, p.User.ID, id)
}
