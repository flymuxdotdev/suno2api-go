package service

import (
	"context"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SunoGroupService adapts the Suno group control-plane HTTP API to biz.SunoGroupUsecase.
type SunoGroupService struct {
	sunov1.UnimplementedSunoGroupServiceServer
	uc *biz.SunoGroupUsecase
}

// NewSunoGroupService creates a SunoGroupService.
func NewSunoGroupService(uc *biz.SunoGroupUsecase) *SunoGroupService {
	return &SunoGroupService{uc: uc}
}

func (s *SunoGroupService) ListSunoGroups(ctx context.Context, _ *emptypb.Empty) (*sunov1.ListSunoGroupsReply, error) {
	res, err := s.uc.ListWithQueue(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoGroup, len(res.Groups))
	for i, g := range res.Groups {
		out[i] = sunoGroupToProto(g)
	}
	return &sunov1.ListSunoGroupsReply{
		Groups:                out,
		UngroupedWaitingTasks: int32(res.UngroupedWaitingTasks),
	}, nil
}

func (s *SunoGroupService) CreateSunoGroup(ctx context.Context, req *sunov1.CreateSunoGroupRequest) (*sunov1.SunoGroup, error) {
	g, err := s.uc.Create(ctx, biz.SunoGroupInput{
		Name:          req.GetName(),
		Description:   req.GetDescription(),
		Dispatch:      req.GetDispatch(),
		PriorityOrder: req.GetPriorityOrder(),
		Models:        req.GetModels(),
		AllowedTiers:  req.GetAllowedTiers(),
	})
	if err != nil {
		return nil, err
	}
	return sunoGroupToProto(g), nil
}

func (s *SunoGroupService) UpdateSunoGroup(ctx context.Context, req *sunov1.UpdateSunoGroupRequest) (*sunov1.SunoGroup, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid group id")
	}
	g, err := s.uc.Update(ctx, id, biz.SunoGroupInput{
		Name:          req.GetName(),
		Description:   req.GetDescription(),
		Dispatch:      req.GetDispatch(),
		PriorityOrder: req.GetPriorityOrder(),
		Models:        req.GetModels(),
		AllowedTiers:  req.GetAllowedTiers(),
	})
	if err != nil {
		return nil, err
	}
	return sunoGroupToProto(g), nil
}

func (s *SunoGroupService) DeleteSunoGroups(ctx context.Context, req *sunov1.DeleteSunoGroupsRequest) (*sunov1.DeleteSunoGroupsReply, error) {
	ids, err := parseUUIDListNamed(req.GetIds(), "invalid group id")
	if err != nil {
		return nil, err
	}
	deleted, err := s.uc.Delete(ctx, ids)
	if err != nil {
		return nil, err
	}
	return &sunov1.DeleteSunoGroupsReply{Deleted: int32(deleted)}, nil
}

func sunoGroupToProto(g *biz.SunoGroup) *sunov1.SunoGroup {
	return &sunov1.SunoGroup{
		Id:            g.ID.String(),
		Name:          g.Name,
		Description:   g.Description,
		Dispatch:      g.Dispatch,
		PriorityOrder: g.PriorityOrder,
		Models:        g.Models,
		AllowedTiers:  g.AllowedTiers,
		CreatedAt:     timestamppb.New(g.CreatedAt),
		AccountCount:  int32(g.AccountCount),
		KeyCount:      int32(g.KeyCount),
		WaitingTasks:  int32(g.WaitingTasks),
	}
}
