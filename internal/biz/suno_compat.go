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

// SubmitCompatLyrics submits a Suno-API compat lyrics task. When the async
// worker queue is available, it persists a pending SunoTask + initial usage
// log, enqueues TaskSunoCompatLyrics, and returns the task ID immediately so
// POST /suno/submit/LYRICS never blocks waiting on upstream lyrics polling.
// When no async queue is configured (e.g. unit tests), it falls back to
// synchronous generation and stores the completed lyrics task directly.
func (uc *SunoGatewayUsecase) SubmitCompatLyrics(ctx context.Context, req SunoGatewayRequest) (string, *SunoGatewayResponse) {
	started := uc.now()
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
	if uc.pipeline == nil {
		return "", v0ErrorResponse(reqID, http.StatusServiceUnavailable, "service_unavailable", "Task pipeline unavailable")
	}

	if uc.pipeline.CanSubmitAsync() {
		route := SunoGatewayRoute{
			Operation:    "lyrics",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityNone,
			FreeCredits:  true,
		}
		if req.Route != nil {
			route = *req.Route
		}
		res := uc.resolveRouteCandidates(ctx, key.GroupID, route, false)
		if len(res.Candidates) == 0 {
			if res.Code == SunoCodePoolUnavailable {
				uc.recordLog(ctx, &SunoUsageLog{
					ID:            reqID,
					At:            started,
					KeyID:         key.ID,
					KeyName:       key.Name,
					Operation:     "lyrics",
					Endpoint:      req.logEndpoint(),
					Status:        UsageStatusFailed,
					ErrorType:     UsageErrNoAccount,
					ErrorMessage:  res.ErrMsg,
					RequestParams: extractUsageRequestParams(req.Body),
					DurationMs:    uc.now().Sub(started).Milliseconds(),
					ClientIP:      req.ClientIP,
					UserAgent:     req.UserAgent,
				})
			}
			uc.recordKeyUsage(ctx, key.ID, false, 0)
			msg := res.ErrMsg
			if res.StatusCode == http.StatusInternalServerError {
				msg = "Internal server error"
			}
			return "", v0ErrorResponse(reqID, res.StatusCode, res.Code, msg)
		}

		taskID := uuid.New()
		payload := SunoCompatLyricsPayload{
			RequestID:  reqID,
			TaskID:     taskID,
			APIKeyID:   key.ID,
			APIKeyName: key.Name,
			GroupID:    key.GroupID,
			Body:       append([]byte(nil), req.Body...),
			ClientIP:   req.ClientIP,
			UserAgent:  req.UserAgent,
			StartedAt:  started,
		}
		var created bool
		errJob := withJobTransaction(ctx, uc.pipeline.queue, func(ctx context.Context) error {
			if err := uc.pipeline.CreateTask(ctx, &SunoTask{
				ID:        taskID,
				RequestID: reqID,
				APIKeyID:  key.ID,
				Operation: "lyrics",
				Status:    ClipUpstreamSubmitted,
			}); err != nil {
				return err
			}
			created = true
			uc.recordLog(ctx, &SunoUsageLog{
				ID:            reqID,
				TaskID:        taskID.String(),
				At:            started,
				KeyID:         key.ID,
				KeyName:       key.Name,
				Operation:     "lyrics",
				Endpoint:      req.logEndpoint(),
				Status:        UsageStatusRunning,
				RequestParams: extractUsageRequestParams(req.Body),
				DurationMs:    uc.now().Sub(started).Milliseconds(),
				ClientIP:      req.ClientIP,
				UserAgent:     req.UserAgent,
			})

			return uc.pipeline.EnqueueCompatLyrics(ctx, payload)
		})
		if err := errJob; err != nil {
			if !created {
				log.Error("suno compat persist pending lyrics task failed", "request_id", reqID, "task_id", taskID, "err", err)
				uc.recordKeyUsage(ctx, key.ID, false, 0)
				return "", v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue lyrics generation")
			}
			log.Error("suno compat enqueue lyrics task failed", "request_id", reqID, "task_id", taskID, "err", err)
			_, _ = uc.pipeline.MarkTaskFailed(ctx, taskID, ClipErrStageUpstream, "Failed to enqueue lyrics generation")
			uc.closeUsageLogFailed(ctx, reqID, started, nil, nil, UsageErrUpstreamError, "Failed to enqueue lyrics generation")
			uc.recordKeyUsage(ctx, key.ID, false, 0)
			return "", v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue lyrics generation")
		}
		return taskID.String(), nil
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
	taskID, err := uc.pipeline.CreateCompletedLyricsTask(ctx, reqID, key.ID, parsed.Title, parsed.Text)
	if err != nil {
		log.Error("suno compat persist lyrics task failed", "request_id", reqID, "err", err)
		return "", v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	return taskID, nil
}

// ProcessCompatLyrics runs TaskSunoCompatLyrics in the background worker:
// calls upstream lyrics generation with pool failover, stores the result on
// SunoTask, and settles the usage log.
func (uc *SunoGatewayUsecase) ProcessCompatLyrics(ctx context.Context, p SunoCompatLyricsPayload) error {
	if uc == nil || uc.pipeline == nil || p.TaskID == uuid.Nil {
		return nil
	}
	task, err := uc.pipeline.GetTask(ctx, p.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		return nil
	}

	// Move task to IN_PROGRESS while upstream generates lyrics.
	_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, p.TaskID, SunoTaskUpdate{
		Status: ClipUpstreamStreaming,
	})

	route := SunoGatewayRoute{
		Operation:    "lyrics",
		Capability:   SunoCapAudio,
		AffinityMode: AffinityNone,
		FreeCredits:  true,
	}
	res := uc.resolveRouteCandidates(ctx, p.GroupID, route, false)
	if len(res.Candidates) == 0 {
		msg := res.ErrMsg
		if strings.TrimSpace(msg) == "" {
			msg = "No eligible upstream account available"
		}
		if res.StatusCode != http.StatusInternalServerError {
			// Every account cooling down or busy is a moment, not an answer:
			// asynq tries again, and once it gives up AbandonCompatLyrics
			// fails the task.
			return &asyncTaskRetryError{ErrType: UsageErrNoAccount, Message: msg}
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		return uc.failCompatLyricsTask(sctx, p, nil, nil, UsageErrUpstreamError, msg)
	}

	req := SunoGatewayRequest{
		RequestID:   p.RequestID,
		Method:      http.MethodPost,
		Path:        "/v0/lyrics",
		ClientPath:  "/suno/submit/LYRICS",
		ContentType: "application/json",
		Body:        p.Body,
		ClientIP:    p.ClientIP,
		UserAgent:   p.UserAgent,
		Route:       &route,
	}
	run := runWithFailover(ctx, uc, res.Candidates, route, nil, nil, func(ctx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		drv := uc.drivers[acc.AuthType]
		return uc.executeAttempt(ctx, drv, acc, req)
	})

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()

	if run.Succeeded && run.Value != nil {
		var parsed struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		}
		if err := json.Unmarshal(run.Value.Body, &parsed); err != nil {
			log.Error("suno compat worker decode lyrics response failed", "request_id", p.RequestID, "task_id", p.TaskID, "err", err)
			return uc.failCompatLyricsTask(sctx, p, run.Account, run.Attempts, UsageErrUpstreamError, "Invalid lyrics response from upstream")
		}
		acc := run.Account
		accID := acc.ID
		accName := acc.Name
		uc.recordSuccess(sctx, accID)
		_, applied, err := uc.pipeline.UpdateTaskStatus(sctx, p.TaskID, SunoTaskUpdate{
			Status:    ClipUpstreamComplete,
			AccountID: &accID,
			Result: &SunoTaskResult{
				Lyrics: &SunoTaskLyricsResult{
					ID:     p.TaskID.String(),
					Status: "complete",
					Title:  parsed.Title,
					Text:   parsed.Text,
				},
			},
		})
		if err != nil {
			return err
		}
		if !applied {
			// The task was settled meanwhile (the sweep gave it up): its
			// usage was recorded then, as a failure.
			return nil
		}
		uc.recordKeyUsage(sctx, p.APIKeyID, true, 0)
		if uc.logs != nil {
			st := UsageStatusSuccess
			durMs := uc.now().Sub(p.StartedAt).Milliseconds()
			_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, SunoUsageLogUpdate{
				Status:      &st,
				AccountID:   &accID,
				AccountName: &accName,
				Attempts:    run.Attempts,
				HasAttempts: true,
				DurationMs:  &durMs,
			})
		}
		return nil
	}

	errType := UsageErrUpstreamError
	errMsg := "Lyrics generation failed"
	if run.LastErr != nil {
		if run.LastErr.ErrType != "" {
			errType = run.LastErr.ErrType
		}
		if strings.TrimSpace(run.LastErr.Message) != "" {
			errMsg = run.LastErr.Message
		}
	}
	if ctx.Err() != nil || (run.LastErr != nil && (run.LastErr.RetryableLater || run.LastErr.Action == ActionRequeue)) {
		// Rate limits, 5xx, a worker stopping or the attempt running out:
		// another attempt may pass. AbandonCompatLyrics fails the task once
		// asynq runs out of them.
		if uc.logs != nil {
			_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, SunoUsageLogUpdate{Attempts: run.Attempts, HasAttempts: true})
		}
		return &asyncTaskRetryError{ErrType: errType, Message: errMsg}
	}
	return uc.failCompatLyricsTask(sctx, p, run.Account, run.Attempts, errType, errMsg, failoverTaskErrorCode(run))
}

// AbandonCompatLyrics marks an exhausted TaskSunoCompatLyrics task as failed so
// callers polling /suno/fetch never hang forever.
func (uc *SunoGatewayUsecase) AbandonCompatLyrics(ctx context.Context, p SunoCompatLyricsPayload, err error) {
	if uc == nil || uc.pipeline == nil || p.TaskID == uuid.Nil {
		return
	}
	msg := "Lyrics generation failed"
	errType := UsageErrUpstreamError
	var retry *asyncTaskRetryError
	if errors.As(err, &retry) {
		errType, msg = retry.ErrType, retry.Message
	} else if err != nil && strings.TrimSpace(err.Error()) != "" {
		msg = err.Error()
	}
	if ferr := uc.failCompatLyricsTask(ctx, p, nil, nil, errType, msg, SunoCodePoolUnavailable); ferr != nil {
		log.Warn("suno compat abandon lyrics failed", "request_id", p.RequestID, "task_id", p.TaskID, "err", ferr)
	}
}

func (uc *SunoGatewayUsecase) failCompatLyricsTask(
	ctx context.Context,
	p SunoCompatLyricsPayload,
	acc *SunoAccount,
	attempts []SunoUsageAttempt,
	errType, errMsg string,
	errorCode ...string,
) error {
	stage := ClipErrStageUpstream
	safeMsg := sanitizeClientError(errMsg, "Lyrics generation failed")
	upd := SunoTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &stage,
		ErrorMessage: &safeMsg,
	}
	if len(errorCode) > 0 && strings.TrimSpace(errorCode[0]) != "" {
		upd.Result = &SunoTaskResult{ErrorCode: strings.TrimSpace(errorCode[0])}
	}
	_, applied, err := uc.pipeline.UpdateTaskStatus(ctx, p.TaskID, upd)
	if err != nil {
		log.Warn("suno compat mark lyrics task failed error", "request_id", p.RequestID, "task_id", p.TaskID, "err", err)
		return err
	}
	if applied {
		uc.recordKeyUsage(ctx, p.APIKeyID, false, 0)
		uc.closeUsageLogFailed(ctx, p.RequestID, p.StartedAt, acc, attempts, errType, errMsg)
	}
	return nil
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
