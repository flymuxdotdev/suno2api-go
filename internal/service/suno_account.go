package service

import (
	"context"
	"maps"
	"strings"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"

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

func (s *SunoAccountService) ListSunoAccounts(ctx context.Context, req *sunov1.ListSunoAccountsRequest) (*sunov1.ListSunoAccountsReply, error) {
	res, err := s.uc.ListAccountsWithQueueFilter(ctx, req.GetAuthType())
	if err != nil {
		return nil, err
	}
	out := make([]*sunov1.SunoAccount, len(res.Accounts))
	for i, a := range res.Accounts {
		out[i] = sunoAccountToProto(a)
	}
	groupWaiting := make(map[string]int32, len(res.GroupWaitingTasks))
	for k, n := range res.GroupWaitingTasks {
		groupWaiting[k] = int32(n)
	}
	return &sunov1.ListSunoAccountsReply{
		Accounts:          out,
		PoolWaitingTasks:  int32(res.PoolWaitingTasks),
		GroupWaitingTasks: groupWaiting,
	}, nil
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
	maxConc, err := parseOptionalNonNegInt("max_concurrency", req.MaxConcurrency)
	if err != nil {
		return nil, err
	}
	priority, err := parseOptionalNonNegInt("priority", req.Priority)
	if err != nil {
		return nil, err
	}
	a, err := s.uc.ImportAccount(ctx, biz.SunoAccountImportInput{
		Credentials:    convertSunoCredentials(req.GetCredentials()),
		Name:           req.GetName(),
		Note:           req.GetNote(),
		Priority:       priority,
		GroupID:        groupID,
		Weight:         int(req.GetWeight()),
		MaxConcurrency: maxConc,
		ProxyID:        proxyID,
		Models:         convertSunoAccountModels(req.GetModels()),
		ModelMapping:   req.GetModelMapping(),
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
	maxConc, err := parseOptionalNonNegInt("max_concurrency", req.MaxConcurrency)
	if err != nil {
		return nil, err
	}
	items := make([]biz.SunoCredentialsInput, len(req.GetAccounts()))
	for i, c := range req.GetAccounts() {
		items[i] = convertSunoCredentials(c)
	}
	res, err := s.uc.BatchImportAccounts(ctx, items, groupID, int(req.GetWeight()), maxConc, proxyID, convertSunoAccountModels(req.GetModels()), req.GetModelMapping())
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
	maxConc, err := parseOptionalNonNegInt("max_concurrency", req.MaxConcurrency)
	if err != nil {
		return nil, err
	}
	a, err := s.uc.UpdateAccount(ctx, id, biz.SunoAccountUpdateInput{
		Name:           req.GetName(),
		Note:           req.GetNote(),
		Priority:       int(req.GetPriority()),
		Weight:         int(req.GetWeight()),
		MaxConcurrency: maxConc,
		GroupID:        groupID,
		ProxyID:        proxyID,
		Models:         convertSunoAccountModels(req.GetModels()),
		ModelMapping:   req.GetModelMapping(),
		Tier:           req.GetTier(),
		BaseURL:        req.GetBaseUrl(),
		APIKey:         req.GetApiKey(),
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

func (s *SunoAccountService) BatchGetSunoAccountBilling(ctx context.Context, req *sunov1.BatchGetSunoAccountBillingRequest) (*sunov1.BatchGetSunoAccountBillingReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.BatchGetBilling(ctx, ids, req.GetForce())
	if err != nil {
		return nil, err
	}
	reply := &sunov1.BatchGetSunoAccountBillingReply{
		Items:  make(map[string]*sunov1.AccountBillingSnapshot, len(res.Items)),
		Errors: make(map[string]string, len(res.Errors)),
	}
	for id, snap := range res.Items {
		if snap == nil {
			continue
		}
		pbSnap := &sunov1.AccountBillingSnapshot{
			Tier:           snap.Tier,
			Billing:        sunoAccountBillingToProto(snap.Billing),
			BillingError:   snap.BillingError,
			CooldownReason: snap.CooldownReason,
		}
		if snap.CooldownUntil != nil {
			pbSnap.CooldownUntil = timestamppb.New(*snap.CooldownUntil)
		}
		reply.Items[id.String()] = pbSnap
	}
	for id, msg := range res.Errors {
		reply.Errors[id.String()] = msg
	}
	return reply, nil
}

func (s *SunoAccountService) ProbeSunoAccountModels(ctx context.Context, req *sunov1.ProbeSunoAccountModelsRequest) (*sunov1.ProbeSunoAccountModelsReply, error) {
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.ProbeAccountModels(ctx, convertSunoCredentials(req.GetCredentials()), proxyID)
	if err != nil {
		return nil, err
	}
	return &sunov1.ProbeSunoAccountModelsReply{
		Name:   res.Name,
		Tier:   res.Tier,
		Models: sunoAccountModelsToProto(res.Models),
	}, nil
}

func (s *SunoAccountService) FetchSunoAccountModels(ctx context.Context, req *sunov1.FetchSunoAccountModelsRequest) (*sunov1.FetchSunoAccountModelsReply, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	res, err := s.uc.FetchAccountModels(ctx, id)
	if err != nil {
		return nil, err
	}
	return &sunov1.FetchSunoAccountModelsReply{
		Tier:   res.Tier,
		Models: sunoAccountModelsToProto(res.Models),
	}, nil
}

func (s *SunoAccountService) TestSunoAccountGenerateStream(req *sunov1.TestSunoAccountGenerateRequest, stream sunov1.SunoAccountService_TestSunoAccountGenerateStreamServer) error {
	ctx := stream.Context()
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return biz.Invalid("invalid account id")
	}
	client := clientOf(ctx, s.ips)
	return s.gw.StreamAccountTestGenerate(ctx, id, biz.SunoAccountTestGenerateInput{
		Model:         req.GetModel(),
		Description:   req.GetDescription(),
		Title:         req.GetTitle(),
		Style:         req.GetStyle(),
		NegativeStyle: req.GetNegativeStyle(),
		Lyrics:        req.GetLyrics(),
		Instrumental:  req.GetInstrumental(),
		VocalGender:   req.GetVocalGender(),
		Weirdness:     req.Weirdness,
		StyleWeight:   req.StyleWeight,
	}, client.IP, client.UserAgent, func(ev biz.SunoAccountTestEvent) error {
		clips := make([]*sunov1.SunoAccountTestClip, 0, len(ev.Clips))
		for _, c := range ev.Clips {
			pc := &sunov1.SunoAccountTestClip{
				Id:            c.ID,
				Status:        c.Status,
				Title:         c.Title,
				Model:         c.Model,
				Style:         c.Style,
				Lyrics:        c.Lyrics,
				SongUrl:       c.SongURL,
				AudioUrl:      c.AudioURL,
				CoverImageUrl: c.CoverImageURL,
				Error:         c.Error,
			}
			if c.Duration != nil {
				pc.HasDuration = true
				pc.Duration = *c.Duration
			}
			clips = append(clips, pc)
		}
		return stream.Send(&sunov1.SunoAccountTestEvent{
			Stage:     ev.Stage,
			Message:   ev.Message,
			ElapsedMs: ev.ElapsedMs,
			RequestId: ev.RequestID,
			Clips:     clips,
			Error:     ev.Error,
		})
	})
}

func (s *SunoAccountService) CheckSunoAccountConnectivity(ctx context.Context, req *sunov1.CheckSunoAccountConnectivityRequest) (*sunov1.CheckSunoAccountConnectivityReply, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	res, err := s.uc.CheckConnectivity(ctx, id)
	if err != nil {
		return nil, err
	}
	return &sunov1.CheckSunoAccountConnectivityReply{
		Ok:         res.OK,
		StatusCode: int32(res.StatusCode),
		LatencyMs:  res.LatencyMs,
		Message:    res.Message,
	}, nil
}

func convertSunoCredentials(in *sunov1.AccountCredentialsInput) biz.SunoCredentialsInput {
	if in == nil {
		return biz.SunoCredentialsInput{}
	}
	return biz.SunoCredentialsInput{
		AuthType:          in.GetAuthType(),
		OAuthRefreshToken: in.GetOauthRefreshToken(),
		OAuthSessionID:    in.GetOauthSessionId(),
		V0BaseURL:         in.GetV0BaseUrl(),
		V0APIKey:          in.GetV0ApiKey(),
	}
}

func convertSunoAccountModels(in []*sunov1.AccountModel) []biz.SunoAccountModel {
	if len(in) == 0 {
		return nil
	}
	out := make([]biz.SunoAccountModel, 0, len(in))
	for _, m := range in {
		if m == nil {
			continue
		}
		out = append(out, biz.SunoAccountModel{
			Name:        m.GetName(),
			MV:          m.GetMv(),
			Label:       m.GetLabel(),
			Description: m.GetDescription(),
			IsDefault:   m.GetIsDefault(),
		})
	}
	return out
}

func parseOptionalNonNegInt(field string, v *int32) (*int, error) {
	if v == nil {
		return nil, nil
	}
	if *v < 0 {
		return nil, biz.Invalid(field + " must be at least 0")
	}
	n := int(*v)
	return &n, nil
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
	tier := a.Tier
	if a.AuthType == biz.SunoAuthTypeV0 {
		tier = ""
	}
	out := &sunov1.SunoAccount{
		Id:                  a.ID.String(),
		Name:                a.Name,
		Note:                a.Note,
		AuthType:            a.AuthType,
		BaseUrl:             a.BaseURL,
		Status:              a.Status,
		StatusMessage:       a.StatusMessage,
		CooldownReason:      a.CooldownReason,
		Tier:                tier,
		BillingError:        a.BillingError,
		Priority:            int32(a.Priority),
		Weight:              int32(a.Weight),
		MaxConcurrency:      int32(a.MaxConcurrency),
		CreatedAt:           timestamppb.New(a.CreatedAt),
		SuccessCount:        a.SuccessCount,
		FailureCount:        a.FailureCount,
		RefreshFailureCount: int32(a.RefreshFailureCount),
		Position:            int32(a.Position),
		TodayTasks:          int32(a.TodayTasks),
		Rpm:                 int32(a.RPM),
		ActiveTasks:         int32(a.ActiveTasks),
		WaitingTasks:        int32(a.WaitingTasks),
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
		out.Billing = sunoAccountBillingToProto(a.Billing)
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
		out.Models = sunoAccountModelsToProto(a.Models)
	}
	if len(a.ModelMapping) > 0 {
		out.ModelMapping = maps.Clone(a.ModelMapping)
	}
	return out
}

func sunoAccountBillingToProto(billing *biz.SunoAccountBilling) *sunov1.AccountBilling {
	if billing == nil {
		return nil
	}
	b := &sunov1.AccountBilling{
		Credits:            billing.Credits,
		MonthlyUsage:       billing.MonthlyUsage,
		MonthlyLimit:       billing.MonthlyLimit,
		VisualCredits:      billing.VisualCredits,
		DownloadsRemaining: billing.DownloadsRemaining,
		BillingPeriod:      billing.BillingPeriod,
		IsPastDue:          billing.IsPastDue,
		FetchedAt:          timestamppb.New(billing.FetchedAt),
	}
	if billing.NextBillingAt != nil {
		b.NextBillingAt = timestamppb.New(*billing.NextBillingAt)
	}
	if billing.Replenish != nil {
		b.Replenish = &sunov1.AccountBillingReplenish{
			Credits:      billing.Replenish.Credits,
			IntervalSecs: billing.Replenish.IntervalSecs,
		}
	}
	return b
}

func sunoAccountModelsToProto(models []biz.SunoAccountModel) []*sunov1.AccountModel {
	if len(models) == 0 {
		return nil
	}
	out := make([]*sunov1.AccountModel, len(models))
	for i, m := range models {
		out[i] = &sunov1.AccountModel{
			Name:        m.Name,
			Mv:          m.MV,
			Label:       m.Label,
			Description: m.Description,
			IsDefault:   m.IsDefault,
		}
	}
	return out
}
