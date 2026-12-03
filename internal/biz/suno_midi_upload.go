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

// TaskSunoMIDIUpload uploads a file to Suno as a MIDI score
// (POST /v0/midi/uploads).
const TaskSunoMIDIUpload = "suno:midi_upload"

// SunoMIDIUploadPayload is the asynq payload of TaskSunoMIDIUpload.
type SunoMIDIUploadPayload struct {
	RequestID  string           `json:"request_id"`
	TaskID     uuid.UUID        `json:"task_id"`
	APIKeyID   uuid.UUID        `json:"api_key_id"`
	APIKeyName string           `json:"api_key_name"`
	GroupID    *uuid.UUID       `json:"group_id,omitempty"`
	FileID     uuid.UUID        `json:"file_id"`
	Route      SunoGatewayRoute `json:"route"`
	ClientIP   string           `json:"client_ip,omitempty"`
	UserAgent  string           `json:"user_agent,omitempty"`
	StartedAt  time.Time        `json:"started_at"`
}

// SunoTaskMIDIUploadResult is the outcome of a midi_upload task.
type SunoTaskMIDIUploadResult struct {
	MIDIUploadID string `json:"midi_upload_id"`
}

// asyncTaskRetryError is a background attempt that failed for the moment:
// the task stays open for asynq's next attempt, and its Abandon handler
// fails it with this once asynq gives up.
type asyncTaskRetryError struct {
	ErrType string
	Message string
}

func (e *asyncTaskRetryError) Error() string {
	return "will be retried: " + e.Message
}

// enqueueMIDIUpload records a midi_upload task for a ready file and queues
// it.
func (uc *SunoGatewayUsecase) enqueueMIDIUpload(ctx context.Context, reqID string, started time.Time, key *SunoAPIKey, route SunoGatewayRoute, file *SunoFile) (*SunoGatewayResponse, bool) {
	taskID := uuid.New()
	if err := uc.pipeline.CreateTask(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  key.ID,
		Operation: SunoOperationMIDIUpload,
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		log.Error("suno gateway persist pending midi upload failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue the MIDI upload"), false
	}
	uc.recordLog(ctx, &SunoUsageLog{
		ID:             reqID,
		TaskID:         taskID.String(),
		At:             started,
		KeyID:          key.ID,
		KeyName:        key.Name,
		Operation:      SunoOperationMIDIUpload,
		RequestedModel: route.RequestedModel,
		Endpoint:       "POST /v0/midi/uploads",
		Status:         UsageStatusRunning,
		DurationMs:     uc.now().Sub(started).Milliseconds(),
	})
	payload := SunoMIDIUploadPayload{
		RequestID:  reqID,
		TaskID:     taskID,
		APIKeyID:   key.ID,
		APIKeyName: key.Name,
		GroupID:    key.GroupID,
		FileID:     file.ID,
		Route:      route,
		StartedAt:  started,
	}
	if err := uc.pipeline.EnqueueMIDIUpload(ctx, payload); err != nil {
		log.Error("suno gateway enqueue midi upload failed", "request_id", reqID, "task_id", taskID, "err", err)
		_, _ = uc.pipeline.MarkTaskFailed(ctx, taskID, ClipErrStageUpstream, "Failed to enqueue the MIDI upload")
		uc.closeUsageLogFailed(ctx, reqID, started, nil, nil, UsageErrUpstreamError, "Failed to enqueue the MIDI upload")
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue the MIDI upload"), false
	}
	raw, _ := json.Marshal(map[string]any{
		"task_id":    taskID.String(),
		"status":     ClipUpstreamSubmitted,
		"created_at": started.UTC().Format(time.RFC3339),
	})
	return &SunoGatewayResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: raw, RequestID: reqID}, true
}

// ProcessMIDIUpload is the suno:midi_upload task: it uploads the file on an
// account that serves v6-wild and records which account holds the upload,
// as POST /v0/audio must run there.
func (uc *SunoGatewayUsecase) ProcessMIDIUpload(ctx context.Context, p SunoMIDIUploadPayload) error {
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
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()

	var file *SunoFile
	if uc.files != nil {
		file, _ = uc.files.Resolve(ctx, p.FileID.String())
	}
	if file == nil {
		return uc.failMIDIUpload(sctx, p, nil, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
	}
	_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, p.TaskID, SunoTaskUpdate{Status: ClipUpstreamStreaming})

	route := p.Route
	res := uc.resolveRouteCandidates(ctx, p.GroupID, route, false)
	if len(res.Candidates) == 0 {
		msg := firstNonEmpty(res.ErrMsg, "No eligible upstream account available")
		if res.StatusCode != http.StatusInternalServerError {
			return &asyncTaskRetryError{ErrType: UsageErrNoAccount, Message: msg}
		}
		return uc.failMIDIUpload(sctx, p, nil, nil, UsageErrUpstreamError, msg)
	}
	req := SunoGatewayRequest{
		RequestID:       p.RequestID,
		Method:          http.MethodPost,
		Path:            "/v0/midi/uploads",
		ClientPath:      "/v0/midi/uploads",
		ClientIP:        p.ClientIP,
		UserAgent:       p.UserAgent,
		Route:           &route,
		UploadObjectKey: file.ObjectKey,
	}
	run := runWithFailover(ctx, uc, res.Candidates, route, nil, nil, func(ctx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		return uc.executeAttempt(ctx, uc.drivers[acc.AuthType], acc, req)
	})

	if run.Succeeded && run.Value != nil {
		var parsed struct {
			MIDIUploadID string `json:"midi_upload_id"`
		}
		if json.Unmarshal(run.Value.Body, &parsed) != nil || strings.TrimSpace(parsed.MIDIUploadID) == "" {
			return uc.failMIDIUpload(sctx, p, run.Account, run.Attempts, UsageErrUpstreamError, "Invalid MIDI upload response from upstream")
		}
		acc := run.Account
		accID := acc.ID
		if uc.resources != nil {
			if err := uc.resources.UpsertMany(sctx, []SunoResource{{
				ResourceType: SunoResourceMIDIUpload,
				ResourceID:   parsed.MIDIUploadID,
				AccountID:    accID,
				APIKeyID:     p.APIKeyID,
			}}); err != nil {
				return err
			}
		}
		uc.recordSuccess(sctx, accID)
		_, applied, err := uc.pipeline.UpdateTaskStatus(sctx, p.TaskID, SunoTaskUpdate{
			Status:    ClipUpstreamComplete,
			AccountID: &accID,
			Result:    &SunoTaskResult{MIDIUpload: &SunoTaskMIDIUploadResult{MIDIUploadID: parsed.MIDIUploadID}},
		})
		if err != nil {
			return err
		}
		if !applied {
			return nil
		}
		uc.recordKeyUsage(sctx, p.APIKeyID, true, 0)
		if uc.logs != nil {
			st := UsageStatusSuccess
			durMs := uc.now().Sub(p.StartedAt).Milliseconds()
			accName := acc.Name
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

	errType, errMsg := UsageErrUpstreamError, "MIDI upload failed"
	if run.LastErr != nil {
		errType = firstNonEmpty(run.LastErr.ErrType, errType)
		errMsg = firstNonEmpty(strings.TrimSpace(run.LastErr.Message), errMsg)
	}
	if ctx.Err() != nil || (run.LastErr != nil && (run.LastErr.RetryableLater || run.LastErr.Action == ActionRequeue)) {
		if uc.logs != nil {
			_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, SunoUsageLogUpdate{Attempts: run.Attempts, HasAttempts: true})
		}
		return &asyncTaskRetryError{ErrType: errType, Message: errMsg}
	}
	return uc.failMIDIUpload(sctx, p, run.Account, run.Attempts, errType, errMsg)
}

// AbandonMIDIUpload fails a midi_upload task asynq gave up on.
func (uc *SunoGatewayUsecase) AbandonMIDIUpload(ctx context.Context, p SunoMIDIUploadPayload, err error) {
	errType, msg := UsageErrUpstreamError, "MIDI upload failed"
	var retry *asyncTaskRetryError
	if errors.As(err, &retry) {
		errType, msg = retry.ErrType, retry.Message
	} else if err != nil && strings.TrimSpace(err.Error()) != "" {
		msg = err.Error()
	}
	if ferr := uc.failMIDIUpload(ctx, p, nil, nil, errType, msg); ferr != nil {
		log.Warn("suno midi upload abandon failed", "request_id", p.RequestID, "task_id", p.TaskID, "err", ferr)
	}
}

func (uc *SunoGatewayUsecase) failMIDIUpload(ctx context.Context, p SunoMIDIUploadPayload, acc *SunoAccount, attempts []SunoUsageAttempt, errType, errMsg string) error {
	stage := ClipErrStageUpstream
	if errType == UsageErrBadRequest {
		stage = ClipErrStageFile
	}
	safeMsg := sanitizeClientError(errMsg, "MIDI upload failed")
	_, applied, err := uc.pipeline.UpdateTaskStatus(ctx, p.TaskID, SunoTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &stage,
		ErrorMessage: &safeMsg,
	})
	if err != nil {
		log.Warn("suno midi upload could not be marked failed", "request_id", p.RequestID, "task_id", p.TaskID, "err", err)
		return err
	}
	if applied {
		uc.recordKeyUsage(ctx, p.APIKeyID, false, 0)
		uc.closeUsageLogFailed(ctx, p.RequestID, p.StartedAt, acc, attempts, errType, errMsg)
	}
	return nil
}
