package service

import (
	"context"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// AccountService is the signed-in user's own account.
type AccountService struct {
	v1.UnimplementedAccountServiceServer

	uc      *biz.AccountUsecase
	cookies *Cookies
	ips     *clientip.Resolver
}

func NewAccountService(uc *biz.AccountUsecase, cookies *Cookies, ips *clientip.Resolver) *AccountService {
	return &AccountService{uc: uc, cookies: cookies, ips: ips}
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
	newToken, err := s.uc.ChangePassword(ctx, req.GetCurrentPassword(), req.GetNewPassword(), clientOf(ctx, s.ips))
	if err != nil {
		return nil, err
	}
	if s.cookies != nil && newToken != "" {
		s.cookies.setSession(ctx, newToken, s.uc.SessionTTL(ctx))
	}
	return &emptypb.Empty{}, nil
}

func (s *AccountService) ListAdminApiKeys(ctx context.Context, _ *emptypb.Empty) (*v1.AdminApiKeyList, error) {
	keys, err := s.uc.ListAdminAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*v1.AdminApiKey, len(keys))
	for i, k := range keys {
		out[i] = adminAPIKeyReply(k)
	}
	return &v1.AdminApiKeyList{Keys: out}, nil
}

func (s *AccountService) CreateAdminApiKey(ctx context.Context, req *v1.CreateAdminApiKeyRequest) (*v1.CreateAdminApiKeyReply, error) {
	key, plain, err := s.uc.CreateAdminAPIKey(ctx, req.GetName(), req.GetExpiresInDays())
	if err != nil {
		return nil, err
	}
	return &v1.CreateAdminApiKeyReply{
		ApiKey:   adminAPIKeyReply(key),
		PlainKey: plain,
	}, nil
}

func (s *AccountService) DeleteAdminApiKey(ctx context.Context, req *v1.DeleteAdminApiKeyRequest) (*emptypb.Empty, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, s.uc.DeleteAdminAPIKey(ctx, id)
}

func adminAPIKeyReply(k *biz.AdminAPIKey) *v1.AdminApiKey {
	return &v1.AdminApiKey{
		Id:         k.ID.String(),
		Name:       k.Name,
		MaskedKey:  k.MaskedKey,
		ExpiresAt:  timestampOrNil(k.ExpiresAt),
		LastUsedAt: timestampOrNil(k.LastUsedAt),
		CreatedAt:  timestamppb.New(k.CreatedAt),
	}
}
