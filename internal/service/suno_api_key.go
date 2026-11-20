package service

import (
	"context"

	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SunoAPIKeyService adapts the client API key control-plane HTTP API to biz.SunoAPIKeyUsecase.
type SunoAPIKeyService struct {
	sunov1.UnimplementedSunoAPIKeyServiceServer
	uc *biz.SunoAPIKeyUsecase
}

// NewSunoAPIKeyService creates a SunoAPIKeyService.
func NewSunoAPIKeyService(uc *biz.SunoAPIKeyUsecase) *SunoAPIKeyService {
	return &SunoAPIKeyService{uc: uc}
}

func (s *SunoAPIKeyService) ListSunoAPIKeys(ctx context.Context, _ *emptypb.Empty) (*sunov1.ListSunoAPIKeysReply, error) {
	keys, err := s.uc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoAPIKey, len(keys))
	for i, k := range keys {
		out[i] = sunoAPIKeyToProto(k)
	}
	return &sunov1.ListSunoAPIKeysReply{Keys: out}, nil
}

func (s *SunoAPIKeyService) CreateSunoAPIKey(ctx context.Context, req *sunov1.CreateSunoAPIKeyRequest) (*sunov1.IssuedSunoAPIKey, error) {
	in, err := convertSunoAPIKeyInput(req.GetKey())
	if err != nil {
		return nil, err
	}
	issued, err := s.uc.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	return &sunov1.IssuedSunoAPIKey{
		Id:   issued.ID.String(),
		Name: issued.Name,
		Key:  issued.Key,
	}, nil
}

func (s *SunoAPIKeyService) UpdateSunoAPIKey(ctx context.Context, req *sunov1.UpdateSunoAPIKeyRequest) (*sunov1.SunoAPIKey, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid key id")
	}
	in, err := convertSunoAPIKeyInput(req.GetKey())
	if err != nil {
		return nil, err
	}
	k, err := s.uc.Update(ctx, id, in)
	if err != nil {
		return nil, err
	}
	return sunoAPIKeyToProto(k), nil
}

func (s *SunoAPIKeyService) RotateSunoAPIKey(ctx context.Context, req *sunov1.RotateSunoAPIKeyRequest) (*sunov1.IssuedSunoAPIKey, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid key id")
	}
	issued, err := s.uc.Rotate(ctx, id)
	if err != nil {
		return nil, err
	}
	return &sunov1.IssuedSunoAPIKey{
		Id:   issued.ID.String(),
		Name: issued.Name,
		Key:  issued.Key,
	}, nil
}

func (s *SunoAPIKeyService) RunSunoAPIKeyAction(ctx context.Context, req *sunov1.RunSunoAPIKeyActionRequest) (*sunov1.RunSunoAPIKeyActionReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	affected, err := s.uc.RunAction(ctx, req.GetAction(), ids)
	if err != nil {
		return nil, err
	}
	return &sunov1.RunSunoAPIKeyActionReply{Affected: int32(affected)}, nil
}

func convertSunoAPIKeyInput(in *sunov1.SunoAPIKeyInput) (biz.SunoAPIKeyInput, error) {
	if in == nil {
		return biz.SunoAPIKeyInput{}, biz.Invalid("key is required")
	}
	groupID, err := parseOptionalUUID("group_id", in.GetGroupId())
	if err != nil {
		return biz.SunoAPIKeyInput{}, err
	}
	out := biz.SunoAPIKeyInput{
		Name:        in.GetName(),
		Description: in.GetDescription(),
		GroupID:     groupID,
		BillingMode: in.GetBillingMode(),
	}
	if in.GetHasLimit() {
		v := in.GetLimit()
		if out.BillingMode == biz.SunoKeyBillingCalls {
			out.CallLimit = &v
		} else {
			out.CreditLimit = &v
		}
	}
	return out, nil
}

func sunoAPIKeyToProto(k *biz.SunoAPIKey) *sunov1.SunoAPIKey {
	out := &sunov1.SunoAPIKey{
		Id:              k.ID.String(),
		Name:            k.Name,
		Description:     k.Description,
		MaskedKey:       k.MaskedKey,
		Disabled:        k.Disabled,
		BillingMode:     k.BillingMode,
		TotalCalls:      k.TotalCalls,
		SuccessfulCalls: k.SuccessfulCalls,
		Songs:           k.Songs,
		Credits:         k.Credits,
		CreatedAt:       timestamppb.New(k.CreatedAt),
	}
	if k.GroupID != nil && k.GroupName != "" {
		out.Group = &sunov1.AccountGroupRef{
			Id:   k.GroupID.String(),
			Name: k.GroupName,
		}
	}
	if k.CreditLimit != nil {
		out.HasCreditLimit = true
		out.CreditLimit = *k.CreditLimit
	}
	if k.CallLimit != nil {
		out.HasCallLimit = true
		out.CallLimit = *k.CallLimit
	}
	if k.LastUsedAt != nil {
		out.LastUsedAt = timestamppb.New(*k.LastUsedAt)
	}
	return out
}
