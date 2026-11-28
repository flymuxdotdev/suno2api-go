package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// EnqueueRecording validates and slices an uploaded voice recording (source or
// verification), persists the audio bytes into ObjectStore and a suno_tasks
// record, enqueues TaskSunoVoiceRecording, and returns a task_id receipt.
func (uc *SunoVoiceUsecase) EnqueueRecording(
	ctx context.Context,
	reqID string,
	started time.Time,
	key *SunoAPIKey,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
) (*SunoGatewayResponse, bool) {
	if !uc.Enabled(ctx) {
		return VoiceStepErrorResponse(reqID, ErrVoiceUnavailable), false
	}
	if len(req.Body) > VoiceMaxUploadBytes {
		return VoiceStepErrorResponse(reqID, ErrVoiceSampleTooLarge), false
	}
	if uc.store == nil || uc.tasks == nil || uc.queue == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Async voice recording storage or queue is not configured"), false
	}

	params := route.VoiceRecording
	var (
		uploadBytes []byte
		sampleWAV   []byte
		ext         string
		start, end  float64
		sourceID    string
	)
	if params.Verification {
		sourceID = strings.TrimSpace(params.SourceRecordingID)
		if sourceID == "" {
			return VoiceStepErrorResponse(reqID, ErrVoiceRecordingIDRequired), false
		}
		if _, _, err := uc.recordingAccount(ctx, sourceID, key.GroupID); err != nil {
			return VoiceStepErrorResponse(reqID, err), false
		}
		wav, duration, err := uc.audio.ToWAV(ctx, req.Body, params.Ext, VoiceVocalMaxSeconds)
		if err != nil {
			return VoiceStepErrorResponse(reqID, fmt.Errorf("%w: %v", ErrVoiceSampleUnreadable, err)), false
		}
		uploadBytes = wav
		ext = "wav"
		start, end = 0.0, min(duration, VoiceVocalMaxSeconds)
	} else {
		sliced, err := uc.audio.ToWAVRange(ctx, req.Body, params.Ext, params.VocalStartS, params.VocalEndS, VoiceVocalMaxSeconds)
		if err != nil {
			return VoiceStepErrorResponse(reqID, fmt.Errorf("%w: %v", ErrVoiceSampleUnreadable, err)), false
		}
		if sliced.SliceDuration < VoiceSampleMinSeconds {
			return VoiceStepErrorResponse(reqID, fmt.Errorf("%w (%.1f seconds)", ErrVoiceSampleTooShort, sliced.SliceDuration)), false
		}
		uploadBytes = req.Body
		sampleWAV = sliced.WAV
		ext = firstNonEmpty(
			strings.TrimPrefix(strings.ToLower(strings.TrimSpace(sliced.DetectedExt)), "."),
			strings.TrimPrefix(strings.ToLower(strings.TrimSpace(params.Ext)), "."),
			"wav",
		)
		start, end = sliced.StartSeconds, sliced.EndSeconds
	}

	taskID := uuid.New()
	uploadKey := VoicePendingUploadKey(taskID, ext)
	uploadCT := "application/octet-stream"
	if ext == "wav" {
		uploadCT = "audio/wav"
	}
	if _, err := uc.store.Put(ctx, uploadKey, bytes.NewReader(uploadBytes), int64(len(uploadBytes)), uploadCT); err != nil {
		log.Error("suno voice recording store pending upload failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to store voice recording"), false
	}

	var sampleKey string
	if !params.Verification && len(sampleWAV) > 0 {
		sampleKey = VoicePendingSampleKey(taskID)
		if _, err := uc.store.Put(ctx, sampleKey, bytes.NewReader(sampleWAV), int64(len(sampleWAV)), "audio/wav"); err != nil {
			_ = uc.store.Delete(ctx, uploadKey)
			log.Error("suno voice recording store pending sample failed", "request_id", reqID, "task_id", taskID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to store voice sample"), false
		}
	}

	cleanupPending := func() {
		_ = uc.store.Delete(ctx, uploadKey)
		if sampleKey != "" {
			_ = uc.store.Delete(ctx, sampleKey)
		}
	}

	pendingKeys := []string{uploadKey}
	if sampleKey != "" {
		pendingKeys = append(pendingKeys, sampleKey)
	}
	if err := uc.tasks.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  key.ID,
		Operation: VoiceOperationRecording,
		Status:    ClipUpstreamSubmitted,
		Result:    &SunoTaskResult{PendingObjectKeys: pendingKeys},
	}); err != nil {
		cleanupPending()
		log.Error("suno voice recording persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice recording"), false
	}

	if uc.logs != nil {
		_ = uc.logs.Create(ctx, &SunoUsageLog{
			ID:         reqID,
			TaskID:     taskID.String(),
			At:         started,
			KeyID:      key.ID,
			KeyName:    key.Name,
			Operation:  VoiceOperationEnroll,
			Endpoint:   req.Method + " " + req.Path,
			Status:     UsageStatusRunning,
			DurationMs: uc.now().Sub(started).Milliseconds(),
			ClientIP:   req.ClientIP,
			UserAgent:  req.UserAgent,
		})
	}

	payload := SunoVoiceRecordingPayload{
		TaskID:            taskID,
		RequestID:         reqID,
		APIKeyID:          key.ID,
		APIKeyName:        key.Name,
		GroupID:           key.GroupID,
		Verification:      params.Verification,
		SourceRecordingID: sourceID,
		UploadObjectKey:   uploadKey,
		SampleObjectKey:   sampleKey,
		Extension:         ext,
		VocalStartS:       start,
		VocalEndS:         end,
		StartedAt:         started,
		Attempt:           1,
		DeadlineAt:        started.Add(uc.currentTuning(ctx).SubmitTimeout),
	}
	if err := uc.queue.EnqueueVoiceRecording(ctx, payload, 0); err != nil {
		cleanupPending()
		stage := ClipErrStageUpstream
		msg := "failed to enqueue voice recording"
		_, _, _ = uc.tasks.UpdateStatus(ctx, taskID, SunoTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		if uc.logs != nil {
			failed := UsageStatusFailed
			errType := UsageErrUpstreamError
			_ = uc.logs.UpdateByRequestID(ctx, reqID, SunoUsageLogUpdate{
				Status:       &failed,
				ErrorType:    &errType,
				ErrorMessage: &msg,
			})
		}
		log.Error("suno voice recording enqueue failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice recording"), false
	}

	raw, _ := json.Marshal(map[string]any{
		"task_id":    taskID.String(),
		"status":     ClipUpstreamSubmitted,
		"created_at": started.UTC().Format(time.RFC3339),
	})
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        raw,
		RequestID:   reqID,
	}, true
}

// ProcessVoiceRecording executes TaskSunoVoiceRecording in the background
// Asynq worker: reads the pending recording from ObjectStore, uploads it to
// Suno, waits for vocal extraction, persists the source recording + sample (for
// source uploads), updates suno_tasks.result, and removes the temporary objects.
func (uc *SunoVoiceUsecase) ProcessVoiceRecording(ctx context.Context, p SunoVoiceRecordingPayload) error {
	if uc == nil || uc.tasks == nil || p.TaskID == uuid.Nil {
		return nil
	}

	task, err := uc.tasks.Get(ctx, p.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		return nil
	}

	var attempts []SunoUsageAttempt
	if uc.logs != nil && p.RequestID != "" {
		if existing, lerr := uc.logs.GetByRequestID(ctx, p.RequestID); lerr == nil && existing != nil {
			attempts = append(attempts, existing.Attempts...)
		}
	}

	if !p.DeadlineAt.IsZero() && uc.now().After(p.DeadlineAt) {
		uc.finishVoiceRecordingFailure(ctx, p, attempts, nil, ClipUpstreamUnknown, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "voice recording timed out before processing completed")
		return nil
	}

	if uc.store == nil {
		uc.finishVoiceRecordingFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "object storage is not configured")
		return nil
	}
	uploadBytes, err := uc.readPendingObject(ctx, p.UploadObjectKey)
	if errors.Is(err, ErrObjectNotFound) {
		uc.finishVoiceRecordingFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "pending voice recording audio was not found")
		return nil
	}
	if err != nil {
		return err
	}

	if p.Verification {
		_, acc, rerr := uc.recordingAccount(ctx, p.SourceRecordingID, p.GroupID)
		if rerr != nil {
			uc.finishVoiceRecordingFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, rerr.Error())
			return nil
		}
		started := uc.now()
		clip, uerr := uc.uploadVoiceOnAccount(ctx, acc, uploadBytes, p)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), uerr))
		if uerr != nil {
			if voiceRecordingRetryable(uerr) && uc.requeueVoiceRecording(ctx, p, attempts, acc) {
				return nil
			}
			uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, uerr.Error())
			return nil
		}
		return uc.finishVoiceRecordingSuccess(ctx, p, attempts, acc, clip)
	}

	// Source recording: pick eligible accounts with open voice slots, failing
	// over across up to voiceBindMaxAccounts accounts.
	var (
		exclude   []uuid.UUID
		lastAcc   *SunoAccount
		lastErr   error
		retryable bool
	)
	for range voiceBindMaxAccounts {
		acc := uc.pickAccount(ctx, p.GroupID, exclude)
		if acc == nil {
			if lastErr == nil {
				lastErr = ErrVoiceNoAccount
				retryable = true
			}
			break
		}
		exclude = append(exclude, acc.ID)
		lastAcc = acc

		started := uc.now()
		room, rerr := uc.hasRoomForVoice(ctx, acc)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if rerr == nil && !room {
			lastErr = ErrVoiceSlotsFull
			retryable = true
			attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), ErrVoiceSlotsFull))
			continue
		}

		clip, uerr := uc.uploadVoiceOnAccount(ctx, acc, uploadBytes, p)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), uerr))
		if uerr == nil {
			return uc.finishVoiceRecordingSuccess(ctx, p, attempts, acc, clip)
		}
		lastErr = uerr
		if voiceRecordingSwitchAccount(uerr) {
			retryable = true
			continue
		}
		if voiceRecordingRetryable(uerr) {
			retryable = true
			continue
		}
		// Permanent 4xx / rejected audio: stop immediately.
		uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrBadRequest, uerr.Error())
		return nil
	}

	if retryable && uc.requeueVoiceRecording(ctx, p, attempts, lastAcc) {
		return nil
	}
	errType := UsageErrUpstreamError
	if errors.Is(lastErr, ErrVoiceNoAccount) || errors.Is(lastErr, ErrVoiceSlotsFull) {
		errType = UsageErrNoAccount
	}
	msg := "no eligible upstream account for voice recording"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	uc.finishVoiceRecordingFailure(ctx, p, attempts, lastAcc, ClipUpstreamError, ClipErrStageUpstream, errType, msg)
	return nil
}

func (uc *SunoVoiceUsecase) uploadVoiceOnAccount(ctx context.Context, acc *SunoAccount, audio []byte, p SunoVoiceRecordingPayload) (*SunoProcessedVoice, error) {
	client := uc.voiceClient(acc)
	if client == nil {
		return nil, ErrVoiceDriverUnsupported
	}
	prefix := "persona-preview"
	if p.Verification {
		prefix = "verification"
	}
	ext := firstNonEmpty(p.Extension, "wav")
	var clip *SunoProcessedVoice
	err := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		var uerr error
		clip, uerr = client.UploadVoiceRecording(ctx, in, SunoVoiceRecordingUpload{
			Audio:             audio,
			Extension:         ext,
			Filename:          fmt.Sprintf("%s-%d.%s", prefix, uc.now().UnixMilli(), ext),
			VocalStartS:       p.VocalStartS,
			VocalEndS:         p.VocalEndS,
			Verification:      p.Verification,
			WaitForProcessing: voiceProcessWait,
			RefreshToken:      uc.tokenRefresher(acc.ID),
		})
		return uerr
	})
	if err != nil {
		return nil, err
	}
	if clip == nil || clip.Failed() {
		return nil, ErrVoiceRecordingFailed
	}
	if !clip.Ready() || strings.TrimSpace(clip.VoiceRecordingID) == "" {
		return nil, ErrVoiceRecordingNotReady
	}
	return clip, nil
}

func (uc *SunoVoiceUsecase) finishVoiceRecordingSuccess(
	ctx context.Context,
	p SunoVoiceRecordingPayload,
	attempts []SunoUsageAttempt,
	acc *SunoAccount,
	clip *SunoProcessedVoice,
) error {
	recID := strings.TrimSpace(clip.VoiceRecordingID)
	vocalStart, vocalEnd := clip.VocalStartS, clip.VocalEndS
	if vocalEnd <= vocalStart {
		vocalStart, vocalEnd = p.VocalStartS, p.VocalEndS
	}

	if !p.Verification {
		if strings.TrimSpace(p.SampleObjectKey) == "" {
			uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, "Suno accepted the voice recording, but its pending sample key is missing")
			return nil
		}
		var sampleWAV []byte
		serr := retryTimes(ctx, sunoBindAttempts, func() error {
			b, rerr := uc.readPendingObject(ctx, p.SampleObjectKey)
			if rerr != nil {
				return rerr
			}
			if len(b) == 0 {
				return ErrVoiceSampleMissing
			}
			sampleWAV = b
			return nil
		})
		if serr != nil || len(sampleWAV) == 0 {
			uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno accepted the voice recording, but the gateway could not read its pending sample: %v", serr))
			return nil
		}
		sampleKey := VoiceSampleObjectKey(recID)
		if perr := retryTimes(ctx, sunoBindAttempts, func() error {
			_, err := uc.store.Put(ctx, sampleKey, bytes.NewReader(sampleWAV), int64(len(sampleWAV)), "audio/wav")
			return err
		}); perr != nil {
			uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno accepted the voice recording, but the gateway could not archive its sample: %v", perr))
			return nil
		}

		rec := &SunoVoiceRecording{
			ID:              recID,
			AccountID:       acc.ID,
			APIKeyID:        p.APIKeyID,
			Kind:            VoiceRecordingSource,
			ProcessedClipID: strings.TrimSpace(clip.ID),
			SampleObjectKey: sampleKey,
			VocalStartS:     vocalStart,
			VocalEndS:       vocalEnd,
		}
		if err := retryTimes(ctx, sunoBindAttempts, func() error {
			err := uc.enrolments.CreateVoiceRecording(ctx, rec)
			if err == nil {
				return nil
			}
			if existing, gerr := uc.enrolments.GetVoiceRecording(ctx, rec.ID); gerr == nil && existing != nil {
				return nil
			}
			return err
		}); err != nil {
			if uc.store != nil {
				dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_ = uc.store.Delete(dctx, sampleKey)
				dcancel()
			}
			uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno accepted the voice recording, but the gateway could not persist it: %v", err))
			return nil
		}
	}

	accID := acc.ID
	result := &SunoTaskResult{
		VoiceRecording: &SunoTaskVoiceRecordingResult{
			ID:               strings.TrimSpace(clip.ID),
			Status:           ClipUpstreamComplete,
			SourceClipID:     strings.TrimSpace(clip.SourceClipID),
			VoiceRecordingID: recID,
			VocalStartS:      vocalStart,
			VocalEndS:        vocalEnd,
		},
	}
	var applied bool
	if err := retryTimes(ctx, sunoBindAttempts, func() error {
		var uerr error
		_, applied, uerr = uc.tasks.UpdateStatus(ctx, p.TaskID, SunoTaskUpdate{
			Status:    ClipUpstreamComplete,
			AccountID: &accID,
			Result:    result,
		})
		return uerr
	}); err != nil {
		uc.finishVoiceRecordingFailure(ctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno accepted the voice recording, but the gateway could not update the task: %v", err))
		return nil
	}
	if !applied {
		return nil
	}

	if uc.logs != nil && p.RequestID != "" {
		status := UsageStatusSuccess
		accName := acc.Name
		durMs := uc.now().Sub(p.StartedAt).Milliseconds()
		_ = uc.logs.UpdateByRequestID(ctx, p.RequestID, SunoUsageLogUpdate{
			Status:      &status,
			AccountID:   &accID,
			AccountName: &accName,
			Attempts:    attempts,
			HasAttempts: true,
			DurationMs:  &durMs,
		})
	}
	uc.countOnKey(ctx, p.APIKeyID, true)

	uc.deletePendingRecordingObjects(ctx, p)
	return nil
}

// countOnKey counts a recording on its key once its task has ended, as a
// generation is counted by the worker that ends it: counted when it was
// queued, a recording Suno then failed was a successful call all the same.
func (uc *SunoVoiceUsecase) countOnKey(ctx context.Context, keyID uuid.UUID, success bool) {
	if uc.keys == nil || keyID == uuid.Nil {
		return
	}
	ctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.keys.RecordUsage(ctx, keyID, success, 0, uc.now()); err != nil {
		log.Warn("suno voice recording could not be counted on its key", "api_key_id", keyID, "err", err)
	}
}

// AbandonVoiceRecording marks a voice recording task unknown when asynq
// exhausts all retries on an unexpected error so the task never stays stuck
// and temporary audio objects are cleaned up.
func (uc *SunoVoiceUsecase) AbandonVoiceRecording(ctx context.Context, p SunoVoiceRecordingPayload, cause error) {
	if uc == nil || uc.tasks == nil || p.TaskID == uuid.Nil {
		return
	}
	msg := "voice recording failed after retries"
	if cause != nil && strings.TrimSpace(cause.Error()) != "" {
		msg = cause.Error()
	}
	uc.finishVoiceRecordingFailure(ctx, p, nil, nil, ClipUpstreamUnknown, ClipErrStageSubmitTimeout, UsageErrUpstreamError, msg)
}

func (uc *SunoVoiceUsecase) finishVoiceRecordingFailure(
	ctx context.Context,
	p SunoVoiceRecordingPayload,
	attempts []SunoUsageAttempt,
	lastAcc *SunoAccount,
	taskStatus, errStage, errType, errMsg string,
) {
	msg := trimErr(errMsg)
	if msg == "" {
		msg = "voice recording failed"
	}
	_, applied, _ := uc.tasks.UpdateStatus(ctx, p.TaskID, SunoTaskUpdate{
		Status:       taskStatus,
		ErrorStage:   &errStage,
		ErrorMessage: &msg,
		Result:       &SunoTaskResult{},
	})
	if !applied {
		return
	}
	uc.countOnKey(ctx, p.APIKeyID, false)
	if uc.logs != nil && p.RequestID != "" {
		status := UsageStatusFailed
		durMs := uc.now().Sub(p.StartedAt).Milliseconds()
		upd := SunoUsageLogUpdate{
			Status:       &status,
			ErrorType:    &errType,
			ErrorMessage: &msg,
			Attempts:     attempts,
			HasAttempts:  len(attempts) > 0,
			DurationMs:   &durMs,
		}
		if lastAcc != nil {
			id := lastAcc.ID
			name := lastAcc.Name
			upd.AccountID = &id
			upd.AccountName = &name
		}
		_ = uc.logs.UpdateByRequestID(ctx, p.RequestID, upd)
	}
	uc.deletePendingRecordingObjects(ctx, p)
}

func (uc *SunoVoiceUsecase) requeueVoiceRecording(ctx context.Context, p SunoVoiceRecordingPayload, attempts []SunoUsageAttempt, lastAcc *SunoAccount) bool {
	waitStep := uc.currentTuning(ctx).SubmitRetryInterval
	if uc.queue == nil || p.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(p.DeadlineAt) {
		return false
	}
	next := p
	next.Attempt++
	if err := uc.queue.EnqueueVoiceRecording(ctx, next, waitStep); err != nil {
		return false
	}
	if uc.logs != nil && p.RequestID != "" && len(attempts) > 0 {
		durMs := uc.now().Sub(p.StartedAt).Milliseconds()
		upd := SunoUsageLogUpdate{
			Attempts:    attempts,
			HasAttempts: true,
			DurationMs:  &durMs,
		}
		if lastAcc != nil {
			id := lastAcc.ID
			name := lastAcc.Name
			upd.AccountID = &id
			upd.AccountName = &name
		}
		_ = uc.logs.UpdateByRequestID(ctx, p.RequestID, upd)
	}
	return true
}

func (uc *SunoVoiceUsecase) readPendingObject(ctx context.Context, key string) ([]byte, error) {
	rc, err := uc.store.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(io.LimitReader(rc, voiceMaxSample))
}

func (uc *SunoVoiceUsecase) deletePendingRecordingObjects(ctx context.Context, p SunoVoiceRecordingPayload) {
	if uc.store == nil {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if p.UploadObjectKey != "" {
		_ = uc.store.Delete(dctx, p.UploadObjectKey)
	}
	if p.SampleObjectKey != "" {
		_ = uc.store.Delete(dctx, p.SampleObjectKey)
	}
}

func voiceRecordingSwitchAccount(err error) bool {
	if errors.Is(err, ErrVoiceSlotsFull) {
		return true
	}
	fe := classifySunoError(err)
	if fe == nil {
		return false
	}
	return fe.Scope == ScopeAccountCapability ||
		(fe.Stage == StageToken && fe.ShouldFailover()) ||
		fe.StatusCode == http.StatusUnauthorized ||
		fe.StatusCode == http.StatusForbidden
}

func voiceRecordingRetryable(err error) bool {
	if errors.Is(err, ErrVoiceRecordingFailed) || errors.Is(err, ErrVoiceDriverUnsupported) {
		return false
	}
	if errors.Is(err, ErrVoiceNoAccount) || errors.Is(err, ErrVoiceRecordingNotReady) {
		return true
	}
	fe := classifySunoError(err)
	return fe != nil && (fe.RetryableLater || fe.Action == ActionRequeue)
}
