package service

import (
	"context"
	"strings"

	v1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SunoUsageService serves admin usage logs, filter facets and dashboard stats.
type SunoUsageService struct {
	v1.UnimplementedSunoUsageServiceServer

	uc *biz.SunoUsageUsecase
}

// NewSunoUsageService creates a SunoUsageService.
func NewSunoUsageService(uc *biz.SunoUsageUsecase) *SunoUsageService {
	return &SunoUsageService{uc: uc}
}

func (s *SunoUsageService) ListSunoUsageLogs(ctx context.Context, req *v1.ListSunoUsageLogsRequest) (*v1.ListSunoUsageLogsReply, error) {
	filter := biz.SunoUsageFilter{
		Range:        req.GetRange(),
		Query:        req.GetQ(),
		Status:       req.GetStatus(),
		Operation:    req.GetOperation(),
		Model:        req.GetModel(),
		FailoverOnly: req.GetFailoverOnly(),
		Limit:        int(req.GetLimit()),
		Offset:       int(req.GetOffset()),
	}
	if raw := strings.TrimSpace(req.GetKeyId()); raw != "" && raw != "all" {
		id, err := parseID("key_id", raw)
		if err != nil {
			return nil, err
		}
		filter.KeyID = &id
	}
	if raw := strings.TrimSpace(req.GetAccountId()); raw != "" && raw != "all" {
		id, err := parseID("account_id", raw)
		if err != nil {
			return nil, err
		}
		filter.AccountID = &id
	}

	logs, total, err := s.uc.ListLogs(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]*v1.SunoUsageLog, 0, len(logs))
	for _, entry := range logs {
		out = append(out, toSunoUsageLogProto(entry))
	}
	return &v1.ListSunoUsageLogsReply{
		Logs:  out,
		Total: total,
	}, nil
}

func (s *SunoUsageService) GetSunoUsageFacets(ctx context.Context, _ *emptypb.Empty) (*v1.GetSunoUsageFacetsReply, error) {
	facets, err := s.uc.GetFacets(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]*v1.SunoUsageFacetRef, 0, len(facets.Keys))
	for _, k := range facets.Keys {
		keys = append(keys, &v1.SunoUsageFacetRef{Id: k.ID, Name: k.Name})
	}
	accounts := make([]*v1.SunoUsageFacetRef, 0, len(facets.Accounts))
	for _, a := range facets.Accounts {
		accounts = append(accounts, &v1.SunoUsageFacetRef{Id: a.ID, Name: a.Name})
	}
	return &v1.GetSunoUsageFacetsReply{
		Models:   facets.Models,
		Keys:     keys,
		Accounts: accounts,
	}, nil
}

func (s *SunoUsageService) GetSunoDashboardStats(ctx context.Context, req *v1.GetSunoDashboardStatsRequest) (*v1.SunoDashboardStats, error) {
	stats, err := s.uc.GetDashboard(ctx, req.GetRange())
	if err != nil {
		return nil, err
	}

	trend := make([]*v1.SunoTrendPoint, 0, len(stats.Trend))
	for _, p := range stats.Trend {
		trend = append(trend, &v1.SunoTrendPoint{
			Ts:        timestamppb.New(p.TS),
			Succeeded: p.Succeeded,
			Failed:    p.Failed,
			Credits:   p.Credits,
		})
	}
	models := make([]*v1.SunoModelUsage, 0, len(stats.Models))
	for _, m := range stats.Models {
		models = append(models, &v1.SunoModelUsage{
			Model:   m.Model,
			Tasks:   m.Tasks,
			Failed:  m.Failed,
			Songs:   m.Songs,
			Credits: m.Credits,
		})
	}
	ops := make([]*v1.SunoOperationUsage, 0, len(stats.Operations))
	for _, o := range stats.Operations {
		ops = append(ops, &v1.SunoOperationUsage{
			Operation: o.Operation,
			Tasks:     o.Tasks,
			Failed:    o.Failed,
		})
	}
	topKeys := make([]*v1.SunoClientKeyUsage, 0, len(stats.Keys.Top))
	for _, k := range stats.Keys.Top {
		topKeys = append(topKeys, &v1.SunoClientKeyUsage{
			Id:      k.ID,
			Name:    k.Name,
			Tasks:   k.Tasks,
			Failed:  k.Failed,
			Songs:   k.Songs,
			Credits: k.Credits,
		})
	}
	var others *v1.SunoClientKeyOthers
	if stats.Keys.Others != nil {
		others = &v1.SunoClientKeyOthers{
			Count:   stats.Keys.Others.Count,
			Tasks:   stats.Keys.Others.Tasks,
			Failed:  stats.Keys.Others.Failed,
			Songs:   stats.Keys.Others.Songs,
			Credits: stats.Keys.Others.Credits,
		}
	}

	return &v1.SunoDashboardStats{
		Range: stats.Range,
		Summary: &v1.SunoDashboardSummary{
			Tasks:       stats.Summary.Tasks,
			Failed:      stats.Summary.Failed,
			Songs:       stats.Summary.Songs,
			SongSeconds: stats.Summary.SongSeconds,
			Credits:     stats.Summary.Credits,
			P50Seconds:  stats.Summary.P50Seconds,
			ActiveKeys:  stats.Summary.ActiveKeys,
		},
		Trend:      trend,
		Models:     models,
		Operations: ops,
		Pool: &v1.SunoAccountPoolStats{
			Total:       stats.Pool.Total,
			Active:      stats.Pool.Active,
			CoolingDown: stats.Pool.CoolingDown,
			Unavailable: stats.Pool.Unavailable,
			CreditsLeft: stats.Pool.CreditsLeft,
		},
		Keys: &v1.SunoKeyRanking{
			Top:    topKeys,
			Others: others,
		},
	}, nil
}

func (s *SunoUsageService) GetSunoUsageClipMedia(ctx context.Context, req *v1.GetSunoUsageClipMediaRequest) (*v1.SunoUsageClipMedia, error) {
	media, err := s.uc.GetClipMedia(ctx, req.GetClipId())
	if err != nil {
		return nil, err
	}
	out := &v1.SunoUsageClipMedia{
		ClipId:         media.ClipID,
		Title:          media.Title,
		Status:         media.Status,
		UpstreamStatus: media.UpstreamStatus,
		MediaStatus:    media.MediaStatus,
		ErrorStage:     media.ErrorStage,
		ErrorMessage:   media.ErrorMessage,
		AudioUrl:       media.AudioURL,
		CoverUrl:       media.CoverURL,
	}
	if media.DurationSec != nil {
		out.HasDurationSec = true
		out.DurationSec = int32(*media.DurationSec)
	}
	return out, nil
}

func toSunoUsageLogProto(e *biz.SunoUsageLog) *v1.SunoUsageLog {
	attempts := make([]*v1.SunoUsageAttempt, 0, len(e.Attempts))
	for _, a := range e.Attempts {
		item := &v1.SunoUsageAttempt{
			N:           int32(a.N),
			AccountId:   a.AccountID,
			AccountName: a.AccountName,
			Outcome:     a.Outcome,
			DurationMs:  a.DurationMs,
			Error:       a.Error,
		}
		if a.HTTPStatus != nil {
			item.HasHttpStatus = true
			item.HttpStatus = int32(*a.HTTPStatus)
		}
		attempts = append(attempts, item)
	}
	clips := make([]*v1.SunoUsageClip, 0, len(e.Clips))
	for _, c := range e.Clips {
		item := &v1.SunoUsageClip{
			Id:           c.ID,
			Title:        c.Title,
			Status:       c.Status,
			ErrorStage:   c.ErrorStage,
			ErrorMessage: c.ErrorMessage,
		}
		if c.DurationSec != nil {
			item.HasDurationSec = true
			item.DurationSec = int32(*c.DurationSec)
		}
		clips = append(clips, item)
	}
	var accID string
	if e.AccountID != nil && *e.AccountID != uuid.Nil {
		accID = e.AccountID.String()
	}
	var reqParams *v1.SunoUsageRequestParams
	if e.RequestParams != nil {
		p := e.RequestParams
		reqParams = &v1.SunoUsageRequestParams{
			Title:          p.Title,
			Description:    p.Description,
			Style:          p.Style,
			NegativeStyle:  p.NegativeStyle,
			Lyrics:         p.Lyrics,
			Instrumental:   p.Instrumental,
			VocalGender:    p.VocalGender,
			Weirdness:      p.Weirdness,
			StyleInfluence: p.StyleInfluence,
			AudioInfluence: p.AudioInfluence,
			VoiceId:        p.VoiceID,
			MaxMode:        p.MaxMode,
		}
		if p.Variety != nil {
			v := int32(*p.Variety)
			reqParams.Variety = &v
		}
		if p.Duration != nil {
			d := int32(*p.Duration)
			reqParams.Duration = &d
		}
	}
	return &v1.SunoUsageLog{
		Id:             e.ID,
		TaskId:         e.TaskID,
		At:             timestamppb.New(e.At),
		KeyId:          e.KeyID.String(),
		KeyName:        e.KeyName,
		Operation:      e.Operation,
		Model:          e.Model,
		RequestedModel: e.RequestedModel,
		Endpoint:       e.Endpoint,
		Status:         e.Status,
		ErrorType:      e.ErrorType,
		ErrorMessage:   e.ErrorMessage,
		AccountId:      accID,
		AccountName:    e.AccountName,
		Attempts:       attempts,
		Clips:          clips,
		Credits:        int32(e.Credits),
		DurationMs:     e.DurationMs,
		ClientIp:       e.ClientIP,
		UserAgent:      e.UserAgent,
		RequestParams:  reqParams,
	}
}
