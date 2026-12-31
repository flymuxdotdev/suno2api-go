package service

import (
	"context"
	"strings"

	acev1 "github.com/flymuxdotdev/suno2api-go/api/ace/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// AceAccountService implements acev1.AceAccountServiceHTTPServer.
type AceAccountService struct {
	acev1.UnimplementedAceAccountServiceServer

	uc *biz.AceAccountUsecase
	gw *biz.AceGatewayUsecase
}

func NewAceAccountService(uc *biz.AceAccountUsecase, gw *biz.AceGatewayUsecase) *AceAccountService {
	return &AceAccountService{uc: uc, gw: gw}
}

func (s *AceAccountService) ListAceAccounts(ctx context.Context, _ *emptypb.Empty) (*acev1.ListAceAccountsReply, error) {
	items, err := s.uc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*acev1.AceAccount, len(items))
	for i, a := range items {
		out[i] = aceAccountToProto(a)
	}
	return &acev1.ListAceAccountsReply{Accounts: out}, nil
}

func (s *AceAccountService) ImportAceAccount(ctx context.Context, req *acev1.ImportAceAccountRequest) (*acev1.AceAccount, error) {
	groupID, err := parseOptionalUUID("group_id", req.GetGroupId())
	if err != nil {
		return nil, err
	}
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	acc, err := s.uc.Import(ctx, biz.AceAccountImportInput{
		Credentials:  convertAceCredentials(req.GetCredentials()),
		GroupID:      groupID,
		Weight:       int(req.GetWeight()),
		ProxyID:      proxyID,
		Models:       convertAceModels(req.GetModels()),
		ModelMapping: req.GetModelMapping(),
		Note:         req.GetNote(),
	})
	if err != nil {
		return nil, err
	}
	return aceAccountToProto(acc), nil
}

func (s *AceAccountService) BatchImportAceAccounts(ctx context.Context, req *acev1.BatchImportAceAccountsRequest) (*acev1.BatchImportAceAccountsReply, error) {
	groupID, err := parseOptionalUUID("group_id", req.GetGroupId())
	if err != nil {
		return nil, err
	}
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	creds := make([]biz.AceCredentialsInput, 0, len(req.GetAccounts()))
	for _, c := range req.GetAccounts() {
		creds = append(creds, convertAceCredentials(c))
	}
	imported, failed, errs, err := s.uc.BatchImport(ctx, creds, groupID, int(req.GetWeight()), proxyID, convertAceModels(req.GetModels()), req.GetModelMapping())
	if err != nil {
		return nil, err
	}
	return &acev1.BatchImportAceAccountsReply{
		Imported: int32(imported),
		Failed:   int32(failed),
		Errors:   errs,
	}, nil
}

func (s *AceAccountService) ReimportAceAccountToken(ctx context.Context, req *acev1.ReimportAceAccountTokenRequest) (*acev1.AceAccount, error) {
	id, err := uuid.Parse(strings.TrimSpace(req.GetId()))
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	acc, err := s.uc.ReimportToken(ctx, id, convertAceCredentials(req.GetCredentials()))
	if err != nil {
		return nil, err
	}
	return aceAccountToProto(acc), nil
}

func (s *AceAccountService) UpdateAceAccount(ctx context.Context, req *acev1.UpdateAceAccountRequest) (*acev1.AceAccount, error) {
	id, err := uuid.Parse(strings.TrimSpace(req.GetId()))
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
	acc, err := s.uc.Update(ctx, id, biz.AceAccountUpdateInput{
		Name:         req.GetName(),
		Note:         req.GetNote(),
		Priority:     int(req.GetPriority()),
		Weight:       int(req.GetWeight()),
		GroupID:      groupID,
		ProxyID:      proxyID,
		Models:       convertAceModels(req.GetModels()),
		ModelMapping: req.GetModelMapping(),
	})
	if err != nil {
		return nil, err
	}
	return aceAccountToProto(acc), nil
}

func (s *AceAccountService) ReorderAceAccounts(ctx context.Context, req *acev1.ReorderAceAccountsRequest) (*emptypb.Empty, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	if err := s.uc.Reorder(ctx, ids); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (s *AceAccountService) RunAceAccountAction(ctx context.Context, req *acev1.RunAceAccountActionRequest) (*acev1.RunAceAccountActionReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	succeeded, failed, errs, err := s.uc.RunAction(ctx, req.GetAction(), ids)
	if err != nil {
		return nil, err
	}
	return &acev1.RunAceAccountActionReply{
		Succeeded: int32(succeeded),
		Failed:    int32(failed),
		Errors:    errs,
	}, nil
}

func (s *AceAccountService) RefreshAceAccountBilling(ctx context.Context, req *acev1.RefreshAceAccountBillingRequest) (*acev1.AceAccount, error) {
	id, err := uuid.Parse(strings.TrimSpace(req.GetId()))
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	acc, err := s.uc.RefreshBilling(ctx, id)
	if err != nil {
		return nil, err
	}
	return aceAccountToProto(acc), nil
}

func (s *AceAccountService) BatchGetAceAccountBilling(ctx context.Context, req *acev1.BatchGetAceAccountBillingRequest) (*acev1.BatchGetAceAccountBillingReply, error) {
	ids, err := parseUUIDList(req.GetIds())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.BatchGetBilling(ctx, ids, req.GetForce())
	if err != nil {
		return nil, err
	}
	items := make(map[string]*acev1.AceAccountBillingSnapshot, len(res.Items))
	for id, snap := range res.Items {
		if snap == nil {
			continue
		}
		pbSnap := &acev1.AceAccountBillingSnapshot{
			Tier:           snap.Tier,
			Billing:        aceBillingToProto(snap.Billing),
			BillingError:   snap.BillingError,
			CooldownReason: snap.CooldownReason,
		}
		if snap.CooldownUntil != nil {
			pbSnap.CooldownUntil = timestamppb.New(*snap.CooldownUntil)
		}
		items[id.String()] = pbSnap
	}
	errs := make(map[string]string, len(res.Errors))
	for id, msg := range res.Errors {
		errs[id.String()] = msg
	}
	return &acev1.BatchGetAceAccountBillingReply{
		Items:  items,
		Errors: errs,
	}, nil
}

func (s *AceAccountService) ProbeAceAccountModels(ctx context.Context, req *acev1.ProbeAceAccountModelsRequest) (*acev1.ProbeAceAccountModelsReply, error) {
	proxyID, err := parseOptionalUUID("proxy_id", req.GetProxyId())
	if err != nil {
		return nil, err
	}
	res, err := s.uc.ProbeModels(ctx, convertAceCredentials(req.GetCredentials()), proxyID)
	if err != nil {
		return nil, err
	}
	return &acev1.ProbeAceAccountModelsReply{
		Name:   res.Name,
		Tier:   res.Tier,
		Models: aceModelsToProto(res.Models),
	}, nil
}

func (s *AceAccountService) FetchAceAccountModels(ctx context.Context, req *acev1.FetchAceAccountModelsRequest) (*acev1.FetchAceAccountModelsReply, error) {
	id, err := uuid.Parse(strings.TrimSpace(req.GetId()))
	if err != nil {
		return nil, biz.Invalid("invalid account id")
	}
	tier, models, err := s.uc.FetchModels(ctx, id)
	if err != nil {
		return nil, err
	}
	return &acev1.FetchAceAccountModelsReply{
		Tier:   tier,
		Models: aceModelsToProto(models),
	}, nil
}

func (s *AceAccountService) TestAceAccountGenerateStream(req *acev1.TestAceAccountGenerateRequest, stream grpc.ServerStreamingServer[acev1.AceAccountTestEvent]) error {
	ctx := stream.Context()
	id, err := uuid.Parse(strings.TrimSpace(req.GetId()))
	if err != nil {
		return biz.Invalid("invalid account id")
	}
	return s.gw.StreamAccountTestGenerate(ctx, id, biz.AceTestGenerateInput{
		Model:        req.GetModel(),
		Description:  req.GetDescription(),
		Title:        req.GetTitle(),
		Style:        req.GetStyle(),
		Lyrics:       req.GetLyrics(),
		Instrumental: req.GetInstrumental(),
		Duration:     req.Duration,
	}, func(ev biz.AceTestEvent) error {
		clips := make([]*acev1.AceAccountTestClip, 0, len(ev.Clips))
		for _, c := range ev.Clips {
			pc := &acev1.AceAccountTestClip{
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
		return stream.Send(&acev1.AceAccountTestEvent{
			Stage:     ev.Stage,
			Message:   ev.Message,
			ElapsedMs: ev.ElapsedMs,
			RequestId: ev.RequestID,
			Clips:     clips,
			Error:     ev.Error,
		})
	})
}

func convertAceCredentials(in *acev1.AceCredentialsInput) biz.AceCredentialsInput {
	if in == nil {
		return biz.AceCredentialsInput{}
	}
	return biz.AceCredentialsInput{
		RefreshToken: in.GetRefreshToken(),
		AccessToken:  in.GetAccessToken(),
	}
}

func convertAceModels(in []*acev1.AceAccountModel) []biz.AceAccountModel {
	if len(in) == 0 {
		return nil
	}
	out := make([]biz.AceAccountModel, 0, len(in))
	for _, m := range in {
		if m == nil {
			continue
		}
		out = append(out, biz.AceAccountModel{
			ID:        m.GetId(),
			Name:      m.GetName(),
			Free:      m.GetFree(),
			Reads:     m.GetReads(),
			Lossy:     m.GetLossy(),
			IsDefault: m.GetIsDefault(),
		})
	}
	return out
}

func aceModelsToProto(in []biz.AceAccountModel) []*acev1.AceAccountModel {
	if len(in) == 0 {
		return nil
	}
	out := make([]*acev1.AceAccountModel, len(in))
	for i, m := range in {
		out[i] = &acev1.AceAccountModel{
			Id:        m.ID,
			Name:      m.Name,
			Free:      m.Free,
			Reads:     m.Reads,
			Lossy:     m.Lossy,
			IsDefault: m.IsDefault,
		}
	}
	return out
}

func aceBillingToProto(b *biz.AceAccountBilling) *acev1.AceAccountBilling {
	if b == nil {
		return nil
	}
	out := &acev1.AceAccountBilling{
		Credits:         b.Credits,
		RefillCredits:   b.RefillCredits,
		PlanName:        b.PlanName,
		Cycle:           b.Cycle,
		SongCost:        b.SongCost,
		UploadsUsedSec:  b.UploadsUsedSec,
		UploadsLimitSec: b.UploadsLimitSec,
		FetchedAt:       timestamppb.New(b.FetchedAt),
	}
	if b.RefillAt != nil {
		out.RefillAt = timestamppb.New(*b.RefillAt)
	}
	return out
}

func aceAccountToProto(a *biz.AceAccount) *acev1.AceAccount {
	out := &acev1.AceAccount{
		Id:                  a.ID.String(),
		Name:                a.Name,
		Note:                a.Note,
		Status:              a.Status,
		StatusMessage:       a.StatusMessage,
		CooldownReason:      a.CooldownReason,
		Tier:                a.Tier,
		Billing:             aceBillingToProto(a.Billing),
		BillingError:        a.BillingError,
		Priority:            int32(a.Priority),
		Weight:              int32(a.Weight),
		CreatedAt:           timestamppb.New(a.CreatedAt),
		SuccessCount:        a.SuccessCount,
		FailureCount:        a.FailureCount,
		RefreshFailureCount: int32(a.RefreshFailureCount),
		Position:            int32(a.Position),
		Models:              aceModelsToProto(a.Models),
		ModelMapping:        a.ModelMapping,
	}
	if a.GroupID != nil && a.GroupName != "" {
		out.Group = &acev1.AceGroupRef{
			Id:   a.GroupID.String(),
			Name: a.GroupName,
		}
	}
	if a.ProxyID != nil && a.ProxyName != "" {
		out.Proxy = &acev1.AceProxyRef{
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
	return out
}
