package biz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const maxSunoCompatBatchSize = 50

// SunoCompatTask is the domain view of a task formatted for the Suno-API
// (/suno/fetch) compatibility layer.
type SunoCompatTask struct {
	TaskID     string
	Action     string
	Status     string
	FailReason string
	Progress   string
	SubmitTime int64
	StartTime  int64
	FinishTime int64
	Lyrics     *SunoTaskLyricsResult
	Clips      []*V0AudioClipResponse
}

// CreateCompletedLyricsTask persists a completed lyrics task so Suno-API
// clients can retrieve it via POST /suno/fetch or GET /suno/fetch/{id}.
func (uc *SunoClipPipelineUsecase) CreateCompletedLyricsTask(
	ctx context.Context,
	reqID string,
	apiKeyID uuid.UUID,
	title, text string,
) (string, error) {
	if uc == nil || uc.tasks == nil {
		return "", errors.New("task storage is not configured")
	}
	taskID := uuid.New()
	now := uc.now()
	task := &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  apiKeyID,
		Operation: "lyrics",
		Status:    ClipUpstreamComplete,
		Result: &SunoTaskResult{
			Lyrics: &SunoTaskLyricsResult{
				ID:     taskID.String(),
				Status: "complete",
				Title:  title,
				Text:   text,
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := uc.tasks.Create(ctx, task); err != nil {
		return "", err
	}
	return taskID.String(), nil
}

// SubmitCompatLyrics runs synchronous lyrics generation through the gateway
// and persists the result as a completed SunoTask for /suno/fetch retrieval.
func (uc *SunoGatewayUsecase) SubmitCompatLyrics(ctx context.Context, req SunoGatewayRequest) (string, *SunoGatewayResponse) {
	reqID := req.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
		req.RequestID = reqID
	}
	key, err := uc.keys.AuthenticateKey(ctx, req.BearerToken)
	if err != nil {
		log.Error("suno compat auth lookup failed", "request_id", reqID, "err", err)
		return "", v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if key == nil {
		return "", v0ErrorResponse(reqID, http.StatusUnauthorized, "unauthorized", "Invalid or disabled API key")
	}

	resp := uc.Handle(ctx, req)
	if resp == nil {
		return "", v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", resp
	}

	var parsed struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(resp.Body, &parsed); err != nil {
		log.Error("suno compat decode lyrics response failed", "request_id", reqID, "err", err)
		return "", v0ErrorResponse(reqID, http.StatusBadGateway, "upstream_error", "Invalid lyrics response from upstream")
	}
	if uc.pipeline == nil {
		return "", v0ErrorResponse(reqID, http.StatusServiceUnavailable, "service_unavailable", "Task pipeline unavailable")
	}
	taskID, err := uc.pipeline.CreateCompletedLyricsTask(ctx, reqID, key.ID, parsed.Title, parsed.Text)
	if err != nil {
		log.Error("suno compat persist lyrics task failed", "request_id", reqID, "err", err)
		return "", v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	return taskID, nil
}

// FetchCompatTasks authenticates the caller and returns Suno-API task views
// for the requested task IDs (up to maxSunoCompatBatchSize). Unknown or
// non-UUID IDs are omitted when strictSingle is false; when strictSingle is
// true, a missing ID yields a 404 error response.
func (uc *SunoGatewayUsecase) FetchCompatTasks(
	ctx context.Context,
	bearerToken string,
	ids []string,
	strictSingle bool,
) ([]*SunoCompatTask, *SunoGatewayResponse) {
	reqID := uuid.NewString()
	key, err := uc.keys.AuthenticateKey(ctx, bearerToken)
	if err != nil {
		log.Error("suno compat fetch auth failed", "request_id", reqID, "err", err)
		return nil, v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if key == nil {
		return nil, v0ErrorResponse(reqID, http.StatusUnauthorized, "unauthorized", "Invalid or disabled API key")
	}
	if uc.pipeline == nil {
		if strictSingle {
			return nil, v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Task not found")
		}
		return []*SunoCompatTask{}, nil
	}
	if len(ids) > maxSunoCompatBatchSize {
		return nil, v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "Too many task ids in batch (max 50)")
	}

	out := make([]*SunoCompatTask, 0, len(ids))
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, raw := range ids {
		id, perr := uuid.Parse(strings.TrimSpace(raw))
		if perr != nil {
			if strictSingle {
				return nil, v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Task not found")
			}
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		task, clips, gerr := uc.pipeline.GetTaskWithClips(ctx, id)
		if errors.Is(gerr, ErrSunoTaskNotFound) {
			if strictSingle {
				return nil, v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Task not found")
			}
			continue
		}
		if gerr != nil {
			log.Error("suno compat get task failed", "request_id", reqID, "task_id", id, "err", gerr)
			return nil, v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}

		item := buildSunoCompatTask(ctx, uc.pipeline, task, clips)
		out = append(out, item)
	}
	return out, nil
}

func buildSunoCompatTask(ctx context.Context, pipeline *SunoClipPipelineUsecase, task *SunoTask, clips []*SunoClip) *SunoCompatTask {
	clientStatus := task.ClientVisibleStatus()
	failReason := task.ErrorMessage
	var clientClips []*V0AudioClipResponse
	if len(clips) > 0 && pipeline != nil {
		if view, err := pipeline.BuildClientTaskResponse(ctx, task, clips); err == nil && view != nil {
			clientStatus = view.Status
			clientClips = view.Clips
			if view.Error != nil && *view.Error != "" {
				failReason = *view.Error
			}
		} else {
			clientClips = make([]*V0AudioClipResponse, 0, len(clips))
			for _, c := range clips {
				if c == nil {
					continue
				}
				clientClips = append(clientClips, pipeline.BuildClientClipResponse(ctx, c))
			}
		}
	}

	status, progress := sunoCompatStatusAndProgress(clientStatus)
	action := "MUSIC"
	if strings.EqualFold(task.Operation, "lyrics") {
		action = "LYRICS"
	}
	submitTime := task.CreatedAt.UTC().Unix()
	startTime := submitTime
	var finishTime int64
	if status == "SUCCESS" || status == "FAILURE" {
		if !task.UpdatedAt.IsZero() {
			finishTime = task.UpdatedAt.UTC().Unix()
		} else {
			finishTime = time.Now().UTC().Unix()
		}
	}

	item := &SunoCompatTask{
		TaskID:     task.ID.String(),
		Action:     action,
		Status:     status,
		FailReason: failReason,
		Progress:   progress,
		SubmitTime: submitTime,
		StartTime:  startTime,
		FinishTime: finishTime,
		Clips:      clientClips,
	}
	if task.Result != nil && task.Result.Lyrics != nil {
		cp := *task.Result.Lyrics
		item.Lyrics = &cp
	}
	return item
}

func sunoCompatStatusAndProgress(clientStatus string) (status, progress string) {
	switch clientStatus {
	case ClipUpstreamSubmitted:
		return "SUBMITTED", "0%"
	case ClipUpstreamQueued:
		return "QUEUED", "0%"
	case ClipUpstreamStreaming:
		return "IN_PROGRESS", "50%"
	case ClipUpstreamComplete:
		return "SUCCESS", "100%"
	case ClipUpstreamError, ClipUpstreamUnknown:
		return "FAILURE", ""
	default:
		return "SUBMITTED", "0%"
	}
}
