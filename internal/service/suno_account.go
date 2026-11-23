package service

import (
	"context"
	"strings"

	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/clientip"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SunoAccountService adapts the Suno account control-plane HTTP API to biz.SunoAccountUsecase.
type SunoAccountService struct {
	sunov1.UnimplementedSunoAccountServiceServer
	uc  *biz.SunoAccountUsecase
	gw  *biz.SunoGatewayUsecase
	ips *clientip.Resolver
}

// NewSunoAccountService creates a SunoAccountService.
func NewSunoAccountService(uc *biz.SunoAccountUsecase, gw *biz.SunoGatewayUsecase, ips *clientip.Resolver) *SunoAccountService {
	return &SunoAccountService{uc: uc, gw: gw, ips: ips}
}

func (s *SunoAccountService) StartMcpAuth(ctx context.Context, _ *emptypb.Empty) (*sunov1.McpAuthFlow, error) {
	flow, err := s.uc.StartMcpAuth(ctx)
	if err != nil {
		return nil, err
	}
	return &sunov1.McpAuthFlow{
		FlowId:  flow.FlowID,
		AuthUrl: flow.AuthURL,
		State:   flow.State,
	}, nil
}

func (s *SunoAccountService) ListSunoAccounts(ctx context.Context, _ *emptypb.Empty) (*sunov1.ListSunoAccountsReply, error) {
	accounts, err := s.uc.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoAccount, len(accounts))
	for i, a := range accounts {
		out[i] = sunoAccountToProto(a)
	}
	return &sunov1.ListSunoAccountsReply{Accounts: out}, nil
}

func (s *SunoAccountService) ImportSunoAccount(ctx context.Context, req *sunov1.ImportSunoAccountRequest) (*sunov1.SunoAccount, error) {
	groupID, err := parseOptionalUUID("group_id", req.GetGroupId())
	if err != nil {
		return nil, err
	}
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	a, err := s.uc.ImportAccount(ctx, biz.SunoAccountImportInput{
		Credentials: convertSunoCredentials(req.GetCredentials()),
		GroupID:     groupID,
		Weight:      int(req.GetWeight()),
		ProxyID:     proxyID,
	})
	if err != nil {
		return nil, err
	}
	return sunoAccountToProto(a), nil
}

func (s *SunoAccountService) BatchImportSunoAccounts(ctx context.Context, req *sunov1.BatchImportSunoAccountsRequest) (*sunov1.BatchImportSunoAccountsReply, error) {
	groupID, err := parseOptionalUUID("group_id", req.GetGroupId())
	if err != nil {
		return nil, err
	}
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	items := make([]biz.SunoCredentialsInput, len(req.GetAccounts()))
	for i, c := range req.GetAccounts() {
		items[i] = convertSunoCredentials(c)
	}
	res, err := s.uc.BatchImportAccounts(ctx, items, groupID, int(req.GetWeight()), proxyID)
	if err != nil {
		return nil, err
	}
	return &sunov1.BatchImportSunoAccountsReply{
		Imported: int32(res.Succeeded),
		Failed:   int32(res.Failed),
		Errors:   res.Errors,
	}, nil
}

func (s *SunoAccountService) ReimportSunoAccountToken(ctx context.Context, req *sunov1.ReimportSunoAccountTokenRequest) (*sunov1.SunoAccount, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	a, err := s.uc.ReimportToken(ctx, id, convertSunoCredentials(req.GetCredentials()))
	if err != nil {
		return nil, err
	}
	return sunoAccountToProto(a), nil
}

func (s *SunoAccountService) UpdateSunoAccount(ctx context.Context, req *sunov1.UpdateSunoAccountRequest) (*sunov1.SunoAccount, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	groupID, err := parseOptionalUUID("group_id", req.GetGroupId())
	if err != nil {
		return nil, err
	}
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	a, err := s.uc.UpdateAccount(ctx, id, biz.SunoAccountUpdateInput{
		Name:     req.GetName(),
		Note:     req.GetNote(),
		Priority: int(req.GetPriority()),
		Weight:   int(req.GetWeight()),
		GroupID:  groupID,
		ProxyID:  proxyID,
	})
	if err != nil {
		return nil, err
	}
	return sunoAccountToProto(a), nil
}

func (s *SunoAccountService) ReorderSunoAccounts(ctx context.Context, req *sunov1.ReorderSunoAccountsRequest) (*emptypb.Empty, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	if err := s.uc.ReorderAccounts(ctx, ids); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (s *SunoAccountService) RunSunoAccountAction(ctx context.Context, req *sunov1.RunSunoAccountActionRequest) (*sunov1.RunSunoAccountActionReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.RunAction(ctx, req.GetAction(), ids)
	if err != nil {
		return nil, err
	}
	return &sunov1.RunSunoAccountActionReply{
		Succeeded: int32(res.Succeeded),
		Failed:    int32(res.Failed),
		Errors:    res.Errors,
	}, nil
}

func (s *SunoAccountService) RefreshSunoAccountBilling(ctx context.Context, req *sunov1.RefreshSunoAccountBillingRequest) (*sunov1.SunoAccount, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	a, err := s.uc.RefreshBilling(ctx, id)
	if err != nil {
		return nil, err
	}
	return sunoAccountToProto(a), nil
}

func (s *SunoAccountService) TestSunoAccountGenerate(ctx context.Context, req *sunov1.TestSunoAccountGenerateRequest) (*sunov1.TestSunoAccountGenerateReply, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	res, err := s.gw.TestAccountGenerate(ctx, id, biz.SunoAccountTestGenerateInput{
		Model:        req.GetModel(),
		Description:  req.GetDescription(),
		Title:        req.GetTitle(),
		Style:        req.GetStyle(),
		Lyrics:       req.GetLyrics(),
		Instrumental: req.GetInstrumental(),
	})
	if err != nil {
		return nil, err
	}
	return &sunov1.TestSunoAccountGenerateReply{
		ClipId:    res.ClipID,
		Status:    res.Status,
		CreatedAt: res.CreatedAt,
		LatencyMs: res.LatencyMs,
	}, nil
}

func (s *SunoAccountService) GetSunoAccountTestClip(ctx context.Context, req *sunov1.GetSunoAccountTestClipRequest) (*sunov1.GetSunoAccountTestClipReply, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	res, err := s.gw.GetAccountTestClip(ctx, id, req.GetClipId())
	if err != nil {
		return nil, err
	}
	reply := &sunov1.GetSunoAccountTestClipReply{
		Id:            res.ID,
		Title:         res.Title,
		Status:        res.Status,
		CreatedAt:     res.CreatedAt,
		SongUrl:       res.SongURL,
		CoverImageUrl: res.CoverImageURL,
		Error:         res.Error,
		Model:         res.Model,
		Style:         res.Style,
		Lyrics:        res.Lyrics,
		LatencyMs:     res.LatencyMs,
	}
	if res.Duration != nil {
		reply.HasDuration = true
		reply.Duration = *res.Duration
	}
	return reply, nil
}

func (s *SunoAccountService) TestSunoAccountGenerateStream(req *sunov1.TestSunoAccountGenerateRequest, stream sunov1.SunoAccountService_TestSunoAccountGenerateStreamServer) error {
	ctx := stream.Context()
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return biz.Invalid("invalid account id")
	}
	client := clientOf(ctx, s.ips)
	return s.gw.StreamAccountTestGenerate(ctx, id, biz.SunoAccountTestGenerateInput{
		Model:        req.GetModel(),
		Description:  req.GetDescription(),
		Title:        req.GetTitle(),
		Style:        req.GetStyle(),
		Lyrics:       req.GetLyrics(),
		Instrumental: req.GetInstrumental(),
	}, client.IP, client.UserAgent, func(ev biz.SunoAccountTestEvent) error {
		msg := &sunov1.SunoAccountTestEvent{
			Stage:         ev.Stage,
			Message:       ev.Message,
			ElapsedMs:     ev.ElapsedMs,
			RequestId:     ev.RequestID,
			ClipId:        ev.ClipID,
			Status:        ev.Status,
			Title:         ev.Title,
			Model:         ev.Model,
			Style:         ev.Style,
			Lyrics:        ev.Lyrics,
			SongUrl:       ev.SongURL,
			CoverImageUrl: ev.CoverImageURL,
			Error:         ev.Error,
		}
		if ev.Duration != nil {
			msg.HasDuration = true
			msg.Duration = *ev.Duration
		}
		return stream.Send(msg)
	})
}

func convertSunoCredentials(in *sunov1.AccountCredentialsInput) biz.SunoCredentialsInput {
	if in == nil {
		return biz.SunoCredentialsInput{}
	}
	return biz.SunoCredentialsInput{
		AuthType:          in.GetAuthType(),
		MCPFlowID:         in.GetMcpFlowId(),
		MCPCode:           in.GetMcpCode(),
		MCPClientID:       in.GetMcpClientId(),
		MCPRefreshToken:   in.GetMcpRefreshToken(),
		OAuthRefreshToken: in.GetOauthRefreshToken(),
		OAuthSessionID:    in.GetOauthSessionId(),
	}
}

func parseOptionalUUID(field, raw string) (*uuid.UUID, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, biz.Invalid("invalid " + field)
	}
	return &id, nil
}

func parseUUIDList(raw []string) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		id, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			return nil, biz.Invalid("invalid account id")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func sunoAccountToProto(a *biz.SunoAccount) *sunov1.SunoAccount {
	out := &sunov1.SunoAccount{
		Id:                  a.ID.String(),
		Name:                a.Name,
		Note:                a.Note,
		AuthType:            a.AuthType,
		Status:              a.Status,
		StatusMessage:       a.StatusMessage,
		CooldownReason:      a.CooldownReason,
		Tier:                a.Tier,
		BillingError:        a.BillingError,
		Priority:            int32(a.Priority),
		Weight:              int32(a.Weight),
		CreatedAt:           timestamppb.New(a.CreatedAt),
		SuccessCount:        a.SuccessCount,
		FailureCount:        a.FailureCount,
		RefreshFailureCount: int32(a.RefreshFailureCount),
		Position:            int32(a.Position),
		TodayTasks:          int32(a.TodayTasks),
		Rpm:                 int32(a.RPM),
	}
	if a.MCP != nil {
		out.Mcp = &sunov1.McpGrant{
			ClientId: a.MCP.ClientID,
			Scopes:   a.MCP.Scopes,
		}
	}
	if a.GroupID != nil && a.GroupName != "" {
		out.Group = &sunov1.AccountGroupRef{
			Id:   a.GroupID.String(),
			Name: a.GroupName,
		}
	}
	if a.ProxyID != nil && a.ProxyName != "" {
		out.Proxy = &sunov1.AccountProxyRef{
			Id:      a.ProxyID.String(),
			Name:    a.ProxyName,
			Display: a.ProxyDisplay,
		}
	}
	if a.CooldownUntil != nil {
		out.CooldownUntil = timestamppb.New(*a.CooldownUntil)
	}
	if a.TokenExpiresAt != nil {
		out.TokenExpiresAt = timestamppb.New(*a.TokenExpiresAt)
	}
	if a.LastUsedAt != nil {
		out.LastUsedAt = timestamppb.New(*a.LastUsedAt)
	}
	if a.Billing != nil {
		b := &sunov1.AccountBilling{
			Credits:            a.Billing.Credits,
			MonthlyUsage:       a.Billing.MonthlyUsage,
			MonthlyLimit:       a.Billing.MonthlyLimit,
			VisualCredits:      a.Billing.VisualCredits,
			DownloadsRemaining: a.Billing.DownloadsRemaining,
			BillingPeriod:      a.Billing.BillingPeriod,
			IsPastDue:          a.Billing.IsPastDue,
			FetchedAt:          timestamppb.New(a.Billing.FetchedAt),
		}
		if a.Billing.NextBillingAt != nil {
			b.NextBillingAt = timestamppb.New(*a.Billing.NextBillingAt)
		}
		if a.Billing.Replenish != nil {
			b.Replenish = &sunov1.AccountBillingReplenish{
				Credits:      a.Billing.Replenish.Credits,
				IntervalSecs: a.Billing.Replenish.IntervalSecs,
			}
		}
		out.Billing = b
	}
	if len(a.Health) > 0 {
		out.Health = make([]*sunov1.AccountHealthBucket, len(a.Health))
		for i, h := range a.Health {
			out.Health[i] = &sunov1.AccountHealthBucket{
				HasData: h.HasData,
				Rate:    h.Rate,
			}
		}
	}
	if len(a.Models) > 0 {
		out.Models = make([]*sunov1.AccountModel, len(a.Models))
		for i, m := range a.Models {
			out.Models[i] = &sunov1.AccountModel{
				Name:        m.Name,
				Mv:          m.MV,
				Label:       m.Label,
				Description: m.Description,
				IsDefault:   m.IsDefault,
			}
		}
	}
	return out
}
