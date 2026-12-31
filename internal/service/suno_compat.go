package service

import (
	"context"
	stdhttp "net/http"
	"strings"

	sunoapi "github.com/flymuxdotdev/suno2api-go/api/suno/sunoapi"
	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/transport"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
)

// SunoAPICompatService exposes the Suno-API (/suno/*) compatible data-plane
// protocol backed by the gateway's /v0/ generation and task pipeline.
type SunoAPICompatService struct {
	sunoapi.UnimplementedSunoAPICompatServiceServer

	v0  *SunoGatewayService
	uc  *biz.SunoGatewayUsecase
	ips *clientip.Resolver
}

// NewSunoAPICompatService creates a SunoAPICompatService.
func NewSunoAPICompatService(v0 *SunoGatewayService, uc *biz.SunoGatewayUsecase, ips *clientip.Resolver) *SunoAPICompatService {
	return &SunoAPICompatService{v0: v0, uc: uc, ips: ips}
}

func (s *SunoAPICompatService) Submit(ctx context.Context, req *sunoapi.SunoAPISubmitRequest) (*sunoapi.SunoAPISubmitResponse, error) {
	action := strings.ToUpper(strings.TrimSpace(req.GetAction()))
	switch action {
	case "MUSIC":
		var (
			sub *sunov0.V0SubmissionResponse
			err error
		)
		musicCtx := withGatewayClientPath(ctx, "/suno/submit/MUSIC")
		if clipID := strings.TrimSpace(req.GetContinueClipId()); clipID != "" {
			sub, err = s.v0.V0CreateExtension(musicCtx, &sunov0.V0ExtendAudioRequest{
				Id:            clipID,
				ContinueAt:    req.ContinueAt,
				Style:         req.GetTags(),
				NegativeStyle: req.GetNegativeTags(),
				Lyrics:        req.GetPrompt(),
				Title:         req.GetTitle(),
				Model:         req.GetMv(),
				Instrumental:  req.GetMakeInstrumental(),
			})
		} else {
			sub, err = s.v0.V0CreateAudio(musicCtx, &sunov0.V0CreateAudioRequest{
				Description:   req.GetGptDescriptionPrompt(),
				Style:         req.GetTags(),
				NegativeStyle: req.GetNegativeTags(),
				Lyrics:        req.GetPrompt(),
				Title:         req.GetTitle(),
				Model:         req.GetMv(),
				Instrumental:  req.GetMakeInstrumental(),
			})
		}
		if err != nil {
			return nil, err
		}
		return &sunoapi.SunoAPISubmitResponse{
			Code:    "success",
			Message: "",
			Data:    sub.GetTaskId(),
		}, nil

	case "LYRICS":
		prompt := strings.TrimSpace(req.GetPrompt())
		if prompt == "" {
			return nil, kerrors.BadRequest("INVALID_REQUEST", "prompt is required")
		}
		body, err := v0UpstreamMarshalOpts.Marshal(&sunov0.V0CreateLyricsRequest{Prompt: prompt})
		if err != nil {
			return nil, kerrors.InternalServer("INTERNAL_ERROR", "failed to encode lyrics request")
		}
		bearer, clientIP, userAgent := s.extractClientMeta(ctx)
		reqID := uuid.NewString()
		taskID, errResp := s.uc.SubmitCompatLyrics(ctx, biz.SunoGatewayRequest{
			RequestID:   reqID,
			Method:      stdhttp.MethodPost,
			Path:        "/v0/lyrics",
			ClientPath:  "/suno/submit/LYRICS",
			ContentType: "application/json",
			Body:        body,
			BearerToken: bearer,
			ClientIP:    clientIP,
			UserAgent:   userAgent,
			Route: &biz.SunoGatewayRoute{
				Operation:    "lyrics",
				Capability:   biz.SunoCapAudio,
				AffinityMode: biz.AffinityNone,
				FreeCredits:  true,
			},
		})
		if errResp != nil {
			return nil, s.compatErrorFromGateway(ctx, errResp)
		}
		s.setCompatHeaders(ctx, reqID)
		return &sunoapi.SunoAPISubmitResponse{
			Code:    "success",
			Message: "",
			Data:    taskID,
		}, nil

	default:
		return nil, kerrors.BadRequest("INVALID_ACTION", "action must be MUSIC or LYRICS")
	}
}

func (s *SunoAPICompatService) FetchBatch(ctx context.Context, req *sunoapi.SunoAPIFetchBatchRequest) (*sunoapi.SunoAPIFetchBatchResponse, error) {
	bearer, _, _ := s.extractClientMeta(ctx)
	tasks, errResp := s.uc.FetchCompatTasks(ctx, bearer, req.GetIds(), false)
	if errResp != nil {
		return nil, s.compatErrorFromGateway(ctx, errResp)
	}
	items := make([]*sunoapi.SunoAPITaskData, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, convertCompatTask(t))
	}
	return &sunoapi.SunoAPIFetchBatchResponse{
		Code:    "success",
		Message: "",
		Data:    items,
	}, nil
}

func (s *SunoAPICompatService) FetchOne(ctx context.Context, req *sunoapi.SunoAPIFetchOneRequest) (*sunoapi.SunoAPIFetchOneResponse, error) {
	bearer, _, _ := s.extractClientMeta(ctx)
	tasks, errResp := s.uc.FetchCompatTasks(ctx, bearer, []string{req.GetId()}, true)
	if errResp != nil {
		return nil, s.compatErrorFromGateway(ctx, errResp)
	}
	if len(tasks) == 0 {
		return nil, kerrors.NotFound("NOT_FOUND", "Task not found")
	}
	return &sunoapi.SunoAPIFetchOneResponse{
		Code:    "success",
		Message: "",
		Data:    convertCompatTask(tasks[0]),
	}, nil
}

func (s *SunoAPICompatService) extractClientMeta(ctx context.Context) (bearer, clientIP, userAgent string) {
	if r, ok := khttp.RequestFromServerContext(ctx); ok && r != nil {
		bearer = extractBearerToken(r.Header.Get("Authorization"))
		userAgent = r.UserAgent()
		if s.ips != nil {
			clientIP = s.ips.IP(r)
		}
	}
	return bearer, clientIP, userAgent
}

func (s *SunoAPICompatService) setCompatHeaders(ctx context.Context, reqID string) {
	if tr, ok := transport.FromServerContext(ctx); ok {
		hdr := tr.ReplyHeader()
		if reqID != "" {
			hdr.Set("X-Request-Id", reqID)
		}
		hdr.Set("Cache-Control", "no-store")
	}
}

func (s *SunoAPICompatService) compatErrorFromGateway(ctx context.Context, resp *biz.SunoGatewayResponse) error {
	s.setCompatHeaders(ctx, resp.RequestID)
	code, msg := parseV0ErrorBody(resp.StatusCode, resp.Body)
	return kerrors.New(resp.StatusCode, strings.ToUpper(code), msg)
}

func convertCompatTask(t *biz.SunoCompatTask) *sunoapi.SunoAPITaskData {
	out := &sunoapi.SunoAPITaskData{
		TaskId:     t.TaskID,
		Action:     t.Action,
		Status:     t.Status,
		FailReason: t.FailReason,
		SubmitTime: float64(t.SubmitTime),
		StartTime:  float64(t.StartTime),
		FinishTime: float64(t.FinishTime),
		Progress:   t.Progress,
	}
	if t.Action == "LYRICS" {
		if t.Lyrics != nil {
			v, err := structpb.NewValue(map[string]any{
				"id":     t.Lyrics.ID,
				"status": t.Lyrics.Status,
				"title":  t.Lyrics.Title,
				"text":   t.Lyrics.Text,
			})
			if err == nil {
				out.Data = v
			}
		} else {
			out.Data = structpb.NewNullValue()
		}
		return out
	}

	songs := make([]any, 0, len(t.Clips))
	for _, clip := range t.Clips {
		songs = append(songs, convertCompatSong(clip))
	}
	if v, err := structpb.NewValue(songs); err == nil {
		out.Data = v
	}
	return out
}

func convertCompatSong(clip *biz.V0AudioClipResponse) map[string]any {
	var (
		tags      string
		lyrics    string
		modelName string
		desc      any
		duration  any
		errMsg    any
	)
	if clip.Metadata != nil {
		if clip.Metadata.Style != nil {
			tags = *clip.Metadata.Style
		}
		if clip.Metadata.Lyrics != nil {
			lyrics = *clip.Metadata.Lyrics
		}
		if clip.Metadata.Model != nil {
			modelName = *clip.Metadata.Model
		}
		if clip.Metadata.Description != nil {
			desc = *clip.Metadata.Description
		}
		if clip.Metadata.Duration != nil {
			duration = *clip.Metadata.Duration
		}
	}
	if clip.Error != nil && *clip.Error != "" {
		errMsg = *clip.Error
	}
	return map[string]any{
		"id":                  clip.ID,
		"video_url":           "",
		"audio_url":           derefStringPtr(clip.AudioURL),
		"image_url":           derefStringPtr(clip.CoverImageURL),
		"image_large_url":     derefStringPtr(clip.CoverImageLargeURL),
		"major_model_version": modelName,
		"model_name":          modelName,
		"status":              clip.Status,
		"title":               clip.Title,
		"text":                lyrics,
		"metadata": map[string]any{
			"tags":                   tags,
			"prompt":                 lyrics,
			"gpt_description_prompt": desc,
			"audio_prompt_id":        nil,
			"duration":               duration,
			"error_type":             nil,
			"error_message":          errMsg,
		},
	}
}

func derefStringPtr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
