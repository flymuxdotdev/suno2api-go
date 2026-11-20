package biz

import (
	"context"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"
)

// AccountUsecase is the signed-in user's own account.
type AccountUsecase struct {
	users UserRepo
	state AuthStateRepo
	opts  AuthOptions
}

func NewAccountUsecase(users UserRepo, state AuthStateRepo, opts AuthOptions) *AccountUsecase {
	return &AccountUsecase{users: users, state: state, opts: opts}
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
