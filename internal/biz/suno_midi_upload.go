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
	Attempt    int              `json:"attempt,omitempty"`
	DeadlineAt time.Time        `json:"deadline_at"`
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
	submitDeadline := started.Add(uc.currentTuning(ctx).SubmitTimeout)
	taskID := uuid.New()
	payload := SunoMIDIUploadPayload{
		RequestID:  reqID,
		TaskID:     taskID,
		APIKeyID:   key.ID,
		APIKeyName: key.Name,
		GroupID:    key.GroupID,
		FileID:     file.ID,
		Route:      route,
		StartedAt:  started,
		Attempt:    1,
		DeadlineAt: submitDeadline,
	}
	var created bool
	errJob := withJobTransaction(ctx, uc.pipeline.queue, func(ctx context.Context) error {
		if err := uc.pipeline.CreateTask(ctx, &SunoTask{
			ID:               taskID,
			SubmitDeadlineAt: &submitDeadline,
			RequestID:        reqID,
			APIKeyID:         key.ID,
			Operation:        SunoOperationMIDIUpload,
			Status:           ClipUpstreamSubmitted,
		}); err != nil {
			return err
		}
		created = true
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

		return uc.pipeline.EnqueueMIDIUpload(ctx, payload, 0)
	})
	if err := errJob; err != nil {
		if !created {
			log.Error("suno gateway persist pending midi upload failed", "request_id", reqID, "task_id", taskID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue the MIDI upload"), false
		}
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
	if !p.DeadlineAt.IsZero() && uc.now().After(p.DeadlineAt) {
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "MIDI upload timed out before processing completed")
	}

	if uc.files == nil {
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
	}
	waitWindow := clampFileWaitWindow(uc.taskFileWaitWindow(), uc.now(), p.DeadlineAt)
	file, ferr := uc.files.WaitForReady(ctx, p.FileID.String(), waitWindow)
	if ferr != nil {
		if errors.Is(ferr, ErrSunoFileStillProcessing) {
			requeued, rerr := uc.requeueMIDIUploadForFile(ctx, p)
			if rerr != nil {
				return rerr
			}
			if requeued {
				return nil
			}
			return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageFile, UsageErrBadRequest, RemoteFetchTimeout+": the link could not be downloaded in time")
		}
		var failed *SunoFileFailedError
		if errors.As(ferr, &failed) {
			return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageFile, UsageErrBadRequest, failed.Error())
		}
		if isUploadFileUnavailable(ferr) {
			return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
		}
		return ferr
	}
	if !p.DeadlineAt.IsZero() && uc.now().After(p.DeadlineAt) {
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "MIDI upload timed out before processing completed")
	}
	if file == nil {
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
	}
	if file.Size > SunoMIDIUploadMaxBytes {
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageFile, UsageErrBadRequest, "file_too_large: The file is larger than this operation takes")
	}
	_, applied, uerr := uc.pipeline.UpdateTaskStatus(ctx, p.TaskID, SunoTaskUpdate{Status: ClipUpstreamStreaming})
	if uerr != nil {
		return uerr
	}
	if !applied {
		// Task was already closed (e.g. swept or canceled) before streaming began.
		return nil
	}

	route := p.Route
	execCtx := ctx
	var execCancel context.CancelFunc
	if !p.DeadlineAt.IsZero() {
		rem := p.DeadlineAt.Sub(uc.now())
		if rem <= 0 {
			return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "MIDI upload timed out before processing completed")
		}
		execCtx, execCancel = context.WithTimeout(ctx, rem)
		defer execCancel()
	}

	res := uc.resolveRouteCandidates(execCtx, p.GroupID, route, false)
	if !p.DeadlineAt.IsZero() && uc.now().After(p.DeadlineAt) {
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "MIDI upload timed out before processing completed")
	}
	if len(res.Candidates) == 0 {
		msg := firstNonEmpty(res.ErrMsg, "No eligible upstream account available")
		if res.StatusCode != http.StatusInternalServerError {
			return &asyncTaskRetryError{ErrType: UsageErrNoAccount, Message: msg}
		}
		return uc.failMIDIUpload(ctx, p, nil, nil, ClipErrStageUpstream, UsageErrUpstreamError, msg)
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
	run := runWithFailover(execCtx, uc, res.Candidates, route, nil, nil, func(actx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		if !p.DeadlineAt.IsZero() {
			rem := p.DeadlineAt.Sub(uc.now())
			if rem <= 0 {
				return nil, 0, &SunoFailoverError{ErrType: UsageErrUpstreamError, Message: "MIDI upload timed out before processing completed", RetryableLater: false}
			}
			tctx, tcancel := context.WithTimeout(actx, rem)
			defer tcancel()
			actx = tctx
		}
		return uc.executeAttempt(actx, uc.drivers[acc.AuthType], acc, req)
	})

	if run.Succeeded && run.Value != nil {
		var parsed struct {
			MIDIUploadID string `json:"midi_upload_id"`
		}
		if json.Unmarshal(run.Value.Body, &parsed) != nil || strings.TrimSpace(parsed.MIDIUploadID) == "" {
			return uc.failMIDIUpload(ctx, p, run.Account, run.Attempts, ClipErrStageUpstream, UsageErrUpstreamError, "Invalid MIDI upload response from upstream")
		}
		// Create a fresh settlement context AFTER waiting for the file and
		// calling Suno so persistence never inherits an already-expired deadline.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		acc := run.Account
		accID := acc.ID
		// Keep a canonical copy of the uploaded .mid bytes keyed by midi_upload_id
		// so non-wild POST /v0/audio requests can render it to WAV and flatten
		// into a 0-credit audio upload + Cover on any eligible account.
		if perr := uc.persistMIDIUploadSource(sctx, parsed.MIDIUploadID, file.ObjectKey); perr != nil {
			log.Warn("suno midi upload persist source copy failed", "request_id", p.RequestID, "task_id", p.TaskID, "midi_upload_id", parsed.MIDIUploadID, "err", perr)
			switch {
			case errors.Is(perr, ErrObjectNotFound):
				return uc.failMIDIUpload(ctx, p, acc, run.Attempts, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
			case errors.Is(perr, ErrSunoFileEmpty):
				return uc.failMIDIUpload(ctx, p, acc, run.Attempts, ClipErrStageFile, UsageErrBadRequest, "invalid_request: the uploaded MIDI file is empty")
			case errors.Is(perr, ErrMIDIFileTooLarge):
				return uc.failMIDIUpload(ctx, p, acc, run.Attempts, ClipErrStageFile, UsageErrBadRequest, "file_too_large: The file is larger than this operation takes")
			default:
				return &asyncTaskRetryError{ErrType: UsageErrUpstreamError, Message: "Failed to persist uploaded MIDI source copy"}
			}
		}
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
	if !p.DeadlineAt.IsZero() && uc.now().After(p.DeadlineAt) {
		return uc.failMIDIUpload(ctx, p, run.Account, run.Attempts, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "MIDI upload timed out before processing completed")
	}
	if ctx.Err() != nil || (run.LastErr != nil && (run.LastErr.RetryableLater || run.LastErr.Action == ActionRequeue)) {
		if uc.logs != nil {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, SunoUsageLogUpdate{Attempts: run.Attempts, HasAttempts: true})
			cancel()
		}
		return &asyncTaskRetryError{ErrType: errType, Message: errMsg}
	}
	stage := ClipErrStageUpstream
	if errType == UsageErrBadRequest {
		stage = ClipErrStageFile
	}
	return uc.failMIDIUpload(ctx, p, run.Account, run.Attempts, stage, errType, errMsg, failoverTaskErrorCode(run))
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
	stage := ClipErrStageUpstream
	errCode := SunoCodePoolUnavailable
	if errType == UsageErrBadRequest {
		stage = ClipErrStageFile
		errCode = extractFileErrorCode(msg)
	}
	if ferr := uc.failMIDIUpload(ctx, p, nil, nil, stage, errType, msg, errCode); ferr != nil {
		log.Warn("suno midi upload abandon failed", "request_id", p.RequestID, "task_id", p.TaskID, "err", ferr)
	}
}

func (uc *SunoGatewayUsecase) failMIDIUpload(ctx context.Context, p SunoMIDIUploadPayload, acc *SunoAccount, attempts []SunoUsageAttempt, stage, errType, errMsg string, errorCode ...string) error {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	safeMsg := sanitizeClientError(errMsg, "MIDI upload failed")
	upd := SunoTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &stage,
		ErrorMessage: &safeMsg,
	}
	if len(errorCode) > 0 && strings.TrimSpace(errorCode[0]) != "" {
		upd.Result = &SunoTaskResult{ErrorCode: strings.TrimSpace(errorCode[0])}
	}
	_, applied, err := uc.pipeline.UpdateTaskStatus(sctx, p.TaskID, upd)
	if err != nil {
		log.Warn("suno midi upload could not be marked failed", "request_id", p.RequestID, "task_id", p.TaskID, "err", err)
		return err
	}
	if applied {
		uc.recordKeyUsage(sctx, p.APIKeyID, false, 0)
		uc.closeUsageLogFailed(sctx, p.RequestID, p.StartedAt, acc, attempts, errType, errMsg)
	}
	return nil
}

func (uc *SunoGatewayUsecase) requeueMIDIUploadForFile(ctx context.Context, p SunoMIDIUploadPayload) (bool, error) {
	waitStep := midiFileRequeueDelay
	if retry := uc.currentTuning(ctx).SubmitRetryInterval; retry > 0 && retry < waitStep {
		waitStep = retry
	}
	if p.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(p.DeadlineAt) {
		return false, nil
	}
	next := p
	if next.Attempt <= 0 {
		next.Attempt = 1
	}
	next.Attempt++
	if err := uc.pipeline.EnqueueMIDIUpload(ctx, next, waitStep); err != nil {
		return false, err
	}
	return true, nil
}
