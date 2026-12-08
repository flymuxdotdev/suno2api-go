package service

import (
	"context"
	"time"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SunoProxyService adapts the outbound proxy control-plane HTTP API to biz.SunoProxyUsecase.
type SunoProxyService struct {
	sunov1.UnimplementedSunoProxyServiceServer
	uc *biz.SunoProxyUsecase
}

// NewSunoProxyService creates a SunoProxyService.
func NewSunoProxyService(uc *biz.SunoProxyUsecase) *SunoProxyService {
	return &SunoProxyService{uc: uc}
}

func (s *SunoProxyService) ListSunoProxies(ctx context.Context, _ *emptypb.Empty) (*sunov1.ListSunoProxiesReply, error) {
	proxies, err := s.uc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoProxy, len(proxies))
	for i, p := range proxies {
		out[i] = sunoProxyToProto(p)
	}
	return &sunov1.ListSunoProxiesReply{Proxies: out}, nil
}

func (s *SunoProxyService) ListSunoProxyAccounts(ctx context.Context, req *sunov1.ListSunoProxyAccountsRequest) (*sunov1.ListSunoProxyAccountsReply, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid proxy id")
	}
	accounts, err := s.uc.ListAccounts(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoProxyAccountRef, len(accounts))
	for i, a := range accounts {
		out[i] = &sunov1.SunoProxyAccountRef{
			Id:       a.ID.String(),
			Name:     a.Name,
			AuthType: a.AuthType,
			Status:   a.Status,
			Note:     a.Note,
		}
	}
	return &sunov1.ListSunoProxyAccountsReply{Accounts: out}, nil
}

func (s *SunoProxyService) CreateSunoProxies(ctx context.Context, req *sunov1.CreateSunoProxiesRequest) (*sunov1.CreateSunoProxiesReply, error) {
	inputs := make([]biz.SunoProxyInput, len(req.GetProxies()))
	for i, p := range req.GetProxies() {
		in, err := convertSunoProxyInput(p)
		if err != nil {
			return nil, err
		}
		inputs[i] = in
	}
	created, err := s.uc.CreateMany(ctx, inputs)
	if err != nil {
		return nil, err
	}
	return &sunov1.CreateSunoProxiesReply{Created: int32(created)}, nil
}

func (s *SunoProxyService) UpdateSunoProxy(ctx context.Context, req *sunov1.UpdateSunoProxyRequest) (*sunov1.SunoProxy, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid proxy id")
	}
	in, err := convertSunoProxyInput(req.GetProxy())
	if err != nil {
		return nil, err
	}
	p, err := s.uc.Update(ctx, id, in)
	if err != nil {
		return nil, err
	}
	return sunoProxyToProto(p), nil
}

func (s *SunoProxyService) DeleteSunoProxies(ctx context.Context, req *sunov1.DeleteSunoProxiesRequest) (*sunov1.DeleteSunoProxiesReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.Delete(ctx, ids)
	if err != nil {
		return nil, err
	}
	return &sunov1.DeleteSunoProxiesReply{
		Deleted: int32(res.Deleted),
		Skipped: int32(res.Skipped),
	}, nil
}

func (s *SunoProxyService) SetSunoProxiesStatus(ctx context.Context, req *sunov1.SetSunoProxiesStatusRequest) (*emptypb.Empty, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	if err := s.uc.SetStatus(ctx, ids, req.GetStatus()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (s *SunoProxyService) TestSunoProxies(ctx context.Context, req *sunov1.TestSunoProxiesRequest) (*sunov1.TestSunoProxiesReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	tested, err := s.uc.TestProxies(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoProxy, len(tested))
	for i, p := range tested {
		out[i] = sunoProxyToProto(p)
	}
	return &sunov1.TestSunoProxiesReply{Proxies: out}, nil
}

func convertSunoProxyInput(in *sunov1.SunoProxyInput) (biz.SunoProxyInput, error) {
	if in == nil {
		return biz.SunoProxyInput{}, biz.Invalid("proxy is required")
	}
	backupID, err := parseOptionalUUID("backup_proxy_id", in.GetBackupProxyId())
	if err != nil {
		return biz.SunoProxyInput{}, err
	}
	upstreamID, err := parseOptionalUUID("upstream_proxy_id", in.GetUpstreamProxyId())
	if err != nil {
		return biz.SunoProxyInput{}, err
	}
	var maxAccounts *int
	if in.GetHasMaxAccounts() {
		v := int(in.GetMaxAccounts())
		maxAccounts = &v
	}
	var expiresAt *time.Time
	if in.GetExpiresAt() != nil {
		t := in.GetExpiresAt().AsTime().UTC()
		expiresAt = &t
	}
	return biz.SunoProxyInput{
		Name:            in.GetName(),
		Protocol:        in.GetProtocol(),
		Host:            in.GetHost(),
		Port:            int(in.GetPort()),
		Username:        in.GetUsername(),
		Password:        in.GetPassword(),
		MaxAccounts:     maxAccounts,
		ExpiresAt:       expiresAt,
		Fallback:        in.GetFallback(),
		BackupProxyID:   backupID,
		UpstreamProxyID: upstreamID,
		Note:            in.GetNote(),
	}, nil
}

func sunoProxyToProto(p *biz.SunoProxy) *sunov1.SunoProxy {
	out := &sunov1.SunoProxy{
		Id:           p.ID.String(),
		Name:         p.Name,
		Protocol:     p.Protocol,
		Host:         p.Host,
		Port:         int32(p.Port),
		Username:     p.Username,
		HasAuth:      p.HasAuth,
		Status:       p.Status,
		AccountCount: int32(p.AccountCount),
		Fallback:     p.Fallback,
		Note:         p.Note,
		CreatedAt:    timestamppb.New(p.CreatedAt),
		Display:      p.Display(),
	}
	if p.MaxAccounts != nil {
		out.HasMaxAccounts = true
		out.MaxAccounts = int32(*p.MaxAccounts)
	}
	if p.ExpiresAt != nil {
		out.ExpiresAt = timestamppb.New(*p.ExpiresAt)
	}
	if p.BackupProxyID != nil {
		out.BackupProxyId = p.BackupProxyID.String()
	}
	if p.UpstreamProxyID != nil {
		out.UpstreamProxyId = p.UpstreamProxyID.String()
	}
	if p.Check != nil {
		c := &sunov1.SunoProxyCheck{
			Ok:        p.Check.OK,
			ExitIp:    p.Check.ExitIP,
			Country:   p.Check.Country,
			City:      p.Check.City,
			Suno:      p.Check.Suno,
			Error:     p.Check.Error,
			CheckedAt: timestamppb.New(p.Check.CheckedAt),
		}
		if p.Check.LatencyMs != nil {
			c.HasLatency = true
			c.LatencyMs = int32(*p.Check.LatencyMs)
		}
		out.Check = c
	}
	return out
}
