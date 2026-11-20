package service

import (
	"context"

	v1 "github.com/aapeli/suno2api-go/api/iam/v1"
	"github.com/aapeli/suno2api-go/internal/biz"

	"google.golang.org/protobuf/types/known/emptypb"
)

// AccountService is the signed-in user's own account.
type AccountService struct {
	v1.UnimplementedAccountServiceServer

	uc *biz.AccountUsecase
}

func NewAccountService(uc *biz.AccountUsecase) *AccountService {
	return &AccountService{uc: uc}
}

func (s *AccountService) UpdateProfile(ctx context.Context, req *v1.UpdateProfileRequest) (*v1.User, error) {
	name, err := validDisplayName(req.GetDisplayName())
	if err != nil {
		return nil, err
	}
	u, err := s.uc.UpdateProfile(ctx, name)
	if err != nil {
		return nil, err
	}
	return userReply(u), nil
}

func (s *AccountService) ChangePassword(ctx context.Context, req *v1.ChangePasswordRequest) (*emptypb.Empty, error) {
	if err := validPasswordInput("currentPassword", req.GetCurrentPassword()); err != nil {
		return nil, err
	}
	if err := validNewPassword("newPassword", req.GetNewPassword()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, s.uc.ChangePassword(ctx, req.GetCurrentPassword(), req.GetNewPassword())
}
