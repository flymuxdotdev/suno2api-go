package biz

import (
	"context"
	"time"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"
)

// AccountUsecase is the signed-in user's own account.
type AccountUsecase struct {
	users UserRepo
	state AuthStateRepo
	box   *secure.Box
	opts  AuthOptions
}

func NewAccountUsecase(users UserRepo, state AuthStateRepo, box *secure.Box, opts AuthOptions) *AccountUsecase {
	return &AccountUsecase{users: users, state: state, box: box, opts: opts}
}

func (uc *AccountUsecase) UpdateProfile(ctx context.Context, displayName string) (*User, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, err
	}
	return uc.users.SetDisplayName(ctx, p.User.ID, displayName)
}

// ChangePassword signs out every other session.
func (uc *AccountUsecase) ChangePassword(ctx context.Context, current, next string) error {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return err
	}
	if !secure.VerifyPassword(p.User.PasswordHash, current) {
		return ErrInvalidPassword
	}
	if err := uc.users.SetPasswordHash(ctx, p.User.ID, secure.HashPassword(next)); err != nil {
		return err
	}
	return uc.state.RevokeSessions(ctx, p.User.ID, p.Session.TokenHash)
}

// TotpStatus is whether two-factor authentication is on.
type TotpStatus struct {
	EnabledAt              *time.Time
	RecoveryCodesRemaining int
}

func (uc *AccountUsecase) TotpStatus(ctx context.Context) (*TotpStatus, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, err
	}
	n, err := uc.users.CountRecoveryCodes(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}
	return &TotpStatus{EnabledAt: p.User.TotpEnabledAt, RecoveryCodesRemaining: n}, nil
}

// StartTotpSetup returns a secret and its otpauth URI. It becomes active
// only when EnableTotp confirms a code.
func (uc *AccountUsecase) StartTotpSetup(ctx context.Context) (secret, uri string, err error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return "", "", err
	}
	if p.User.TotpEnabled() {
		return "", "", ErrTotpAlreadyEnabled
	}
	secret, uri, err = secure.NewTOTP(uc.opts.TotpIssuer, p.User.Email)
	if err != nil {
		return "", "", err
	}
	return secret, uri, uc.state.SetTotpSetup(ctx, p.User.ID, secret, totpSetupTTL)
}

// EnableTotp confirms the setup and returns recovery codes, shown once.
func (uc *AccountUsecase) EnableTotp(ctx context.Context, code string) ([]string, error) {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return nil, err
	}
	if p.User.TotpEnabled() {
		return nil, ErrTotpAlreadyEnabled
	}
	secret, err := uc.state.TotpSetup(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}
	if secret == "" {
		return nil, ErrTotpSetupExpired
	}
	step := secure.VerifyTOTP(secret, code, -1, time.Now())
	if step < 0 {
		return nil, ErrTotpInvalid
	}
	codes := secure.NewRecoveryCodes()
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = secure.HashRecoveryCode(c)
	}
	if err := uc.users.EnableTotp(ctx, p.User.ID, uc.box.Seal(secret), hashes); err != nil {
		return nil, err
	}
	if err := uc.state.DeleteTotpSetup(ctx, p.User.ID); err != nil {
		return nil, err
	}
	// The code just used must not also work for a sign-in.
	return codes, uc.state.SetTotpLastStep(ctx, p.User.ID, step)
}

// DisableTotp needs the password again.
func (uc *AccountUsecase) DisableTotp(ctx context.Context, password string) error {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return err
	}
	if !secure.VerifyPassword(p.User.PasswordHash, password) {
		return ErrInvalidPassword
	}
	return uc.users.DisableTotp(ctx, p.User.ID)
}
