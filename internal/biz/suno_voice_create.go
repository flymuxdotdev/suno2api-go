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
	"golang.org/x/sync/errgroup"
)

// EnqueueVoiceCreate validates POST /v0/voices (phrase_id ownership + group
// isolation, audio decoding/slicing for both source and verification files),
// stores the pending audio objects in ObjectStore, creates a suno_tasks record,
// immediately enqueues TaskSunoVoiceCreate (delay 0 to preserve the ~1 minute
// Suno phrase TTL), and returns a task_id receipt.
func (uc *SunoVoiceUsecase) EnqueueVoiceCreate(
	ctx context.Context,
	reqID string,
	started time.Time,
	key *SunoAPIKey,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
	sourceBytes []byte,
	verificationBytes []byte,
) (*SunoGatewayResponse, bool) {
	if !uc.Enabled(ctx) {
		return VoiceStepErrorResponse(reqID, ErrVoiceUnavailable), false
	}
	if len(sourceBytes) > VoiceMaxUploadBytes || len(verificationBytes) > VoiceMaxUploadBytes {
		return VoiceStepErrorResponse(reqID, ErrVoiceSampleTooLarge), false
	}
	if uc.store == nil || uc.tasks == nil || uc.queue == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Async voice storage or queue is not configured"), false
	}

	params := route.VoiceCreate
	phraseID := strings.TrimSpace(params.PhraseID)
	name := strings.TrimSpace(params.Name)
	if phraseID == "" || name == "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "phrase_id and name are required"), false
	}

	if _, _, err := uc.phraseAccount(ctx, phraseID, key.GroupID); err != nil {
		return VoiceStepErrorResponse(reqID, err), false
	}

	sliced, err := uc.audio.ToWAVRange(ctx, sourceBytes, "", params.VocalStartS, params.VocalEndS, VoiceVocalMaxSeconds)
	if err != nil {
		return VoiceStepErrorResponse(reqID, fmt.Errorf("%w: %v", ErrVoiceSampleUnreadable, err)), false
	}
	if sliced.SliceDuration < VoiceSampleMinSeconds {
		return VoiceStepErrorResponse(reqID, fmt.Errorf("%w (%.1f seconds)", ErrVoiceSampleTooShort, sliced.SliceDuration)), false
	}
	verWAV, _, err := uc.audio.ToWAV(ctx, verificationBytes, "", VoiceVocalMaxSeconds)
	if err != nil {
		return VoiceStepErrorResponse(reqID, fmt.Errorf("%w: %v", ErrVoiceSampleUnreadable, err)), false
	}

	srcExt := firstNonEmpty(
		strings.TrimPrefix(strings.ToLower(strings.TrimSpace(sliced.DetectedExt)), "."),
		"wav",
	)
	srcCT := "application/octet-stream"
	if srcExt == "wav" {
		srcCT = "audio/wav"
	}

	taskID := uuid.New()
	srcUploadKey := VoicePendingUploadKey(taskID, srcExt)
	sampleKey := VoicePendingSampleKey(taskID)
	verKey := VoicePendingVerificationKey(taskID)

	cleanupPending := func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = uc.store.Delete(dctx, srcUploadKey)
		_ = uc.store.Delete(dctx, sampleKey)
		_ = uc.store.Delete(dctx, verKey)
	}

	if _, err := uc.store.Put(ctx, srcUploadKey, bytes.NewReader(sourceBytes), int64(len(sourceBytes)), srcCT); err != nil {
		log.Error("suno voice create store pending source failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to store voice recording"), false
	}
	if _, err := uc.store.Put(ctx, sampleKey, bytes.NewReader(sliced.WAV), int64(len(sliced.WAV)), "audio/wav"); err != nil {
		cleanupPending()
		log.Error("suno voice create store pending sample failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to store voice sample"), false
	}
	if _, err := uc.store.Put(ctx, verKey, bytes.NewReader(verWAV), int64(len(verWAV)), "audio/wav"); err != nil {
		cleanupPending()
		log.Error("suno voice create store pending verification failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to store verification recording"), false
	}

	pendingKeys := []string{srcUploadKey, sampleKey, verKey}
	if err := uc.tasks.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  key.ID,
		Operation: VoiceOperationCreate,
		Status:    ClipUpstreamSubmitted,
		Result:    &SunoTaskResult{PendingObjectKeys: pendingKeys},
	}); err != nil {
		cleanupPending()
		log.Error("suno voice create persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice creation"), false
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

	payload := SunoVoiceCreatePayload{
		TaskID:                taskID,
		RequestID:             reqID,
		APIKeyID:              key.ID,
		APIKeyName:            key.Name,
		GroupID:               key.GroupID,
		PhraseID:              phraseID,
		Name:                  name,
		Description:           strings.TrimSpace(params.Description),
		UserInputStyles:       strings.TrimSpace(params.UserInputStyles),
		SingerSkillLevel:      strings.TrimSpace(params.SingerSkillLevel),
		SourceUploadObjectKey: srcUploadKey,
		SourceExtension:       srcExt,
		SampleObjectKey:       sampleKey,
		VerificationObjectKey: verKey,
		VocalStartS:           sliced.StartSeconds,
		VocalEndS:             sliced.EndSeconds,
		StartedAt:             started,
		Attempt:               1,
		DeadlineAt:            started.Add(uc.currentTuning(ctx).SubmitTimeout),
	}
	if err := uc.queue.EnqueueVoiceCreate(ctx, payload, 0); err != nil {
		cleanupPending()
		stage := ClipErrStageUpstream
		msg := "failed to enqueue voice creation"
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
		log.Error("suno voice create enqueue failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice creation"), false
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

// ProcessVoiceCreate executes TaskSunoVoiceCreate in the background Asynq
// worker: on the phrase's owning upstream account, it uploads both the source
// sample and verification reading in parallel, runs Suno's speaker match,
// archives the WAV sample, creates the voice persona, persists the gateway
// voice, and cleans up temporary objects.
func (uc *SunoVoiceUsecase) ProcessVoiceCreate(ctx context.Context, p SunoVoiceCreatePayload) error {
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
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamUnknown, ClipErrStageSubmitTimeout, UsageErrUpstreamError, "voice creation timed out before processing completed")
		return nil
	}

	if uc.store == nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "object storage is not configured")
		return nil
	}

	sourceBytes, err := uc.readPendingObject(ctx, p.SourceUploadObjectKey)
	if errors.Is(err, ErrObjectNotFound) {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrUpstreamError, "pending source voice audio was not found")
		return nil
	}
	if err != nil {
		return err
	}
	sampleWAV, err := uc.readPendingObject(ctx, p.SampleObjectKey)
	if errors.Is(err, ErrObjectNotFound) {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrUpstreamError, "pending voice sample was not found")
		return nil
	}
	if err != nil {
		return err
	}
	verBytes, err := uc.readPendingObject(ctx, p.VerificationObjectKey)
	if errors.Is(err, ErrObjectNotFound) {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrUpstreamError, "pending verification audio was not found")
		return nil
	}
	if err != nil {
		return err
	}

	phrase, acc, perr := uc.phraseAccount(ctx, p.PhraseID, p.GroupID)
	if perr != nil {
		errType := UsageErrNoAccount
		if errors.Is(perr, ErrVoicePhraseNotFound) {
			errType = UsageErrBadRequest
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageUpstream, errType, perr.Error())
		return nil
	}
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) && !isCreditsOnlyCooldown(acc) {
		if uc.requeueVoiceCreate(ctx, p, attempts, acc) {
			return nil
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, "the phrase's upstream account is temporarily in cooldown")
		return nil
	}

	client := uc.voiceClient(acc)
	if client == nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, ErrVoiceDriverUnsupported.Error())
		return nil
	}

	// Verify the account still has a voice slot before uploading audio.
	started := uc.now()
	room, rerr := uc.hasRoomForVoice(ctx, acc)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if rerr != nil {
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), rerr))
		uc.applyAccountFailure(ctx, acc, VoiceOperationEnroll, rerr)
		if voiceCreateRetryable(rerr) && uc.requeueVoiceCreate(ctx, p, attempts, acc) {
			return nil
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, voiceBindOutcome(rerr), rerr.Error())
		return nil
	}
	if !room {
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, ErrVoiceSlotsFull.Error())
		return nil
	}

	// 1. Upload both source and verification recordings to the same account in
	// parallel so wall-clock time stays within Suno's ~1 minute phrase TTL.
	var (
		srcClip *SunoProcessedVoice
		verClip *SunoProcessedVoice
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		c, uerr := uc.uploadVoiceAudioOnAccount(gctx, acc, client, sourceBytes, p.SourceExtension, p.VocalStartS, p.VocalEndS, false)
		if uerr != nil {
			return uerr
		}
		srcClip = c
		return nil
	})
	g.Go(func() error {
		c, uerr := uc.uploadVoiceAudioOnAccount(gctx, acc, client, verBytes, "wav", 0, VoiceVocalMaxSeconds, true)
		if uerr != nil {
			return uerr
		}
		verClip = c
		return nil
	})
	if uerr := g.Wait(); uerr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), uerr))
		uc.applyAccountFailure(ctx, acc, VoiceOperationEnroll, uerr)
		if voiceCreateRetryable(uerr) && uc.requeueVoiceCreate(ctx, p, attempts, acc) {
			return nil
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, voiceBindOutcome(uerr), uerr.Error())
		return nil
	}

	srcRecID := strings.TrimSpace(srcClip.VoiceRecordingID)
	verRecID := strings.TrimSpace(verClip.VoiceRecordingID)

	// 2. Submit speaker verification and wait for Suno's verdict.
	var match *SunoVoiceVerificationResult
	verr := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		var cerr error
		match, cerr = client.SubmitVoiceVerification(ctx, in, SunoVoiceVerificationRequest{
			VoiceRecordingID:        srcRecID,
			VerificationRecordingID: verRecID,
			PhraseID:                p.PhraseID,
			WaitForResult:           voiceVerifyWait,
			RefreshToken:            uc.tokenRefresher(acc.ID),
		})
		return cerr
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if verr != nil {
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), verr))
		// 422 means the verification phrase expired or was invalid: fail fast
		// without penalizing the account or retrying the expired phrase_id.
		if SunoUpstreamStatus(verr) == http.StatusUnprocessableEntity {
			_ = uc.enrolments.ConsumeVoicePhrase(ctx, p.PhraseID)
			msg := firstNonEmpty(SunoUpstreamMessage(verr), ErrVoicePhraseExpired.Error())
			uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrBadRequest, msg)
			return nil
		}
		uc.applyAccountFailure(ctx, acc, VoiceOperationEnroll, verr)
		if voiceCreateRetryable(verr) && uc.requeueVoiceCreate(ctx, p, attempts, acc) {
			return nil
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, voiceBindOutcome(verr), verr.Error())
		return nil
	}
	if match == nil || !match.Approved() {
		reason := "speaker verification was rejected"
		if match != nil && strings.TrimSpace(match.RejectionReason) != "" {
			reason = strings.TrimSpace(match.RejectionReason)
		} else if match != nil && !match.Rejected() {
			reason = "speaker verification timed out while pending"
		}
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), errors.New(reason)))
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrBadRequest, reason)
		return nil
	}

	// 3. Create the Suno voice persona.
	vocalStart, vocalEnd := srcClip.VocalStartS, srcClip.VocalEndS
	if vocalEnd <= vocalStart {
		vocalStart, vocalEnd = p.VocalStartS, p.VocalEndS
	}
	var persona *SunoPersona
	cerr := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		var perr error
		persona, perr = client.CreateVoicePersona(ctx, in, SunoCreatePersonaRequest{
			Name:             p.Name,
			Description:      p.Description,
			IsPublic:         false,
			PersonaType:      "vox",
			VoxAudioID:       strings.TrimSpace(srcClip.ID),
			VocalStartS:      vocalStart,
			VocalEndS:        vocalEnd,
			UserInputStyles:  p.UserInputStyles,
			Source:           "random_song",
			SingerSkillLevel: p.SingerSkillLevel,
			IsVoiceRecording: true,
			VoiceRecordingID: srcRecID,
			VerificationID:   strings.TrimSpace(match.ID),
		})
		return perr
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if cerr != nil {
		attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), cerr))
		uc.applyAccountFailure(ctx, acc, VoiceOperationEnroll, cerr)
		if voiceCreateRetryable(cerr) && uc.requeueVoiceCreate(ctx, p, attempts, acc) {
			return nil
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, voiceBindOutcome(cerr), cerr.Error())
		return nil
	}
	if persona == nil || strings.TrimSpace(persona.ID) == "" {
		uc.finishVoiceCreateFailure(ctx, p, attempts, acc, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "persona response is incomplete")
		return nil
	}

	attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, started, uc.now(), nil))
	return uc.finishVoiceCreateSuccess(ctx, p, attempts, acc, phrase, srcClip, verRecID, match, persona, sampleWAV, vocalStart, vocalEnd)
}

func (uc *SunoVoiceUsecase) uploadVoiceAudioOnAccount(
	ctx context.Context,
	acc *SunoAccount,
	client SunoVoiceClient,
	audio []byte,
	ext string,
	vocalStart, vocalEnd float64,
	verification bool,
) (*SunoProcessedVoice, error) {
	prefix := "persona-preview"
	if verification {
		prefix = "verification"
	}
	ext = firstNonEmpty(ext, "wav")
	var clip *SunoProcessedVoice
	err := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		var uerr error
		clip, uerr = client.UploadVoiceRecording(ctx, in, SunoVoiceRecordingUpload{
			Audio:             audio,
			Extension:         ext,
			Filename:          fmt.Sprintf("%s-%d.%s", prefix, uc.now().UnixMilli(), ext),
			VocalStartS:       vocalStart,
			VocalEndS:         vocalEnd,
			Verification:      verification,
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

func (uc *SunoVoiceUsecase) finishVoiceCreateSuccess(
	ctx context.Context,
	p SunoVoiceCreatePayload,
	attempts []SunoUsageAttempt,
	acc *SunoAccount,
	phrase *SunoVoicePhraseRecord,
	srcClip *SunoProcessedVoice,
	verRecID string,
	match *SunoVoiceVerificationResult,
	persona *SunoPersona,
	sampleWAV []byte,
	vocalStart, vocalEnd float64,
) error {
	sctx, scancel := settleCtx(ctx)
	defer scancel()

	srcRecID := strings.TrimSpace(srcClip.VoiceRecordingID)
	sampleKey := VoiceSampleObjectKey(srcRecID)
	if perr := retryTimes(sctx, sunoBindAttempts, func() error {
		_, err := uc.store.Put(sctx, sampleKey, bytes.NewReader(sampleWAV), int64(len(sampleWAV)), "audio/wav")
		return err
	}); perr != nil {
		uc.finishVoiceCreateFailure(sctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno created the voice, but the gateway could not archive its sample: %v", perr))
		return nil
	}

	rec := &SunoVoiceRecording{
		ID:              srcRecID,
		AccountID:       acc.ID,
		APIKeyID:        p.APIKeyID,
		Kind:            VoiceRecordingSource,
		ProcessedClipID: strings.TrimSpace(srcClip.ID),
		SampleObjectKey: sampleKey,
		VocalStartS:     vocalStart,
		VocalEndS:       vocalEnd,
	}
	if err := retryTimes(sctx, sunoBindAttempts, func() error {
		err := uc.enrolments.CreateVoiceRecording(sctx, rec)
		if err == nil {
			return nil
		}
		if existing, gerr := uc.enrolments.GetVoiceRecording(sctx, rec.ID); gerr == nil && existing != nil {
			return nil
		}
		return err
	}); err != nil {
		_ = uc.store.Delete(sctx, sampleKey)
		uc.finishVoiceCreateFailure(sctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno created the voice, but the gateway could not record its source sample: %v", err))
		return nil
	}

	verID := strings.TrimSpace(match.ID)
	if verID != "" {
		promptText := firstNonEmpty(match.VerificationPromptText, phrase.PhraseText)
		_ = retryTimes(sctx, sunoBindAttempts, func() error {
			err := uc.enrolments.CreateVoiceVerification(sctx, &SunoVoiceVerification{
				ID:                      verID,
				AccountID:               acc.ID,
				APIKeyID:                p.APIKeyID,
				VoiceRecordingID:        srcRecID,
				VerificationRecordingID: verRecID,
				PhraseID:                p.PhraseID,
				PhraseText:              promptText,
				Status:                  VoiceVerificationApproved,
			})
			if err == nil {
				return nil
			}
			if existing, gerr := uc.enrolments.GetVoiceVerification(sctx, verID); gerr == nil && existing != nil {
				return nil
			}
			return err
		})
	}

	lang := firstNonEmpty(voiceLanguage(phrase.Language), defaultVoiceLanguage)
	voiceID := uuid.New()
	name := firstNonEmpty(strings.TrimSpace(persona.Name), p.Name)
	desc := firstNonEmpty(strings.TrimSpace(persona.Description), p.Description)
	voice := &SunoVoice{
		ID:                voiceID,
		APIKeyID:          p.APIKeyID,
		Source:            VoiceSourceRecording,
		SourceRecordingID: srcRecID,
		SampleObjectKey:   sampleKey,
		ImageURL:          strings.TrimSpace(persona.ImageURL),
		Name:              name,
		Description:       desc,
		Language:          lang,
		State:             VoiceStateReady,
	}
	instance := &SunoVoiceInstance{
		ID:                uuid.New(),
		VoiceID:           voiceID,
		AccountID:         acc.ID,
		NativePersonaID:   strings.TrimSpace(persona.ID),
		SourceRecordingID: srcRecID,
		Status:            VoiceInstanceReady,
		Generation:        1,
	}
	if err := retryTimes(sctx, sunoBindAttempts, func() error {
		return uc.voices.EnrolVoice(sctx, voice, instance, verID)
	}); err != nil {
		uc.finishVoiceCreateFailure(sctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno created the voice, but the gateway could not persist it: %v", err))
		return nil
	}

	accID := acc.ID
	result := &SunoTaskResult{
		Voice: &SunoTaskVoiceResult{
			ID:          voiceID.String(),
			Name:        name,
			Description: desc,
			Source:      VoiceSourceRecording,
			ImageURL:    strings.TrimSpace(persona.ImageURL),
			Status:      VoiceStateReady,
			Language:    lang,
		},
	}
	var applied bool
	if err := retryTimes(sctx, sunoBindAttempts, func() error {
		var uerr error
		_, applied, uerr = uc.tasks.UpdateStatus(sctx, p.TaskID, SunoTaskUpdate{
			Status:    ClipUpstreamComplete,
			AccountID: &accID,
			Result:    result,
		})
		return uerr
	}); err != nil {
		uc.finishVoiceCreateFailure(sctx, p, attempts, acc, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, UsageErrUpstreamError, fmt.Sprintf("Suno created the voice, but the gateway could not update the task: %v", err))
		return nil
	}
	if !applied {
		return nil
	}

	// Copy the new voice to other accounts in the group when configured.
	voice.CreatedAt = uc.now()
	uc.topUp(sctx, voice, p.GroupID, 1)

	if uc.logs != nil && p.RequestID != "" {
		status := UsageStatusSuccess
		accName := acc.Name
		durMs := uc.now().Sub(p.StartedAt).Milliseconds()
		_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, SunoUsageLogUpdate{
			Status:      &status,
			AccountID:   &accID,
			AccountName: &accName,
			Attempts:    attempts,
			HasAttempts: true,
			DurationMs:  &durMs,
		})
	}
	uc.countOnKey(sctx, p.APIKeyID, true)
	uc.deletePendingVoiceCreateObjects(sctx, p)
	return nil
}

// countOnKey counts a voice task on its key once its task has ended.
func (uc *SunoVoiceUsecase) countOnKey(ctx context.Context, keyID uuid.UUID, success bool) {
	if uc.keys == nil || keyID == uuid.Nil {
		return
	}
	ctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.keys.RecordUsage(ctx, keyID, success, 0, uc.now()); err != nil {
		log.Warn("suno voice task could not be counted on its key", "api_key_id", keyID, "err", err)
	}
}

// AbandonVoiceCreate marks a voice_create task unknown when asynq exhausts all
// retries on an unexpected error and cleans up temporary audio objects.
func (uc *SunoVoiceUsecase) AbandonVoiceCreate(ctx context.Context, p SunoVoiceCreatePayload, cause error) {
	if uc == nil || uc.tasks == nil || p.TaskID == uuid.Nil {
		return
	}
	msg := "voice creation failed after retries"
	if cause != nil && strings.TrimSpace(cause.Error()) != "" {
		msg = cause.Error()
	}
	uc.finishVoiceCreateFailure(ctx, p, nil, nil, ClipUpstreamUnknown, ClipErrStageSubmitTimeout, UsageErrUpstreamError, msg)
}

func (uc *SunoVoiceUsecase) finishVoiceCreateFailure(
	ctx context.Context,
	p SunoVoiceCreatePayload,
	attempts []SunoUsageAttempt,
	lastAcc *SunoAccount,
	taskStatus, errStage, errType, errMsg string,
) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	msg := trimErr(errMsg)
	if msg == "" {
		msg = "voice creation failed"
	}
	_, applied, _ := uc.tasks.UpdateStatus(sctx, p.TaskID, SunoTaskUpdate{
		Status:       taskStatus,
		ErrorStage:   &errStage,
		ErrorMessage: &msg,
		Result:       &SunoTaskResult{},
	})
	if !applied {
		return
	}
	uc.countOnKey(sctx, p.APIKeyID, false)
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
		_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, upd)
	}
	uc.deletePendingVoiceCreateObjects(sctx, p)
}

func (uc *SunoVoiceUsecase) requeueVoiceCreate(ctx context.Context, p SunoVoiceCreatePayload, attempts []SunoUsageAttempt, lastAcc *SunoAccount) bool {
	waitStep := uc.currentTuning(ctx).SubmitRetryInterval
	if uc.queue == nil || p.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(p.DeadlineAt) {
		return false
	}
	next := p
	next.Attempt++
	if err := uc.queue.EnqueueVoiceCreate(ctx, next, waitStep); err != nil {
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

func (uc *SunoVoiceUsecase) deletePendingVoiceCreateObjects(ctx context.Context, p SunoVoiceCreatePayload) {
	if uc.store == nil {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, key := range []string{p.SourceUploadObjectKey, p.SampleObjectKey, p.VerificationObjectKey} {
		if key != "" {
			_ = uc.store.Delete(dctx, key)
		}
	}
}

func voiceCreateRetryable(err error) bool {
	if err == nil || errors.Is(err, ErrVoiceRecordingFailed) || errors.Is(err, ErrVoiceDriverUnsupported) {
		return false
	}
	fe := classifySunoError(err)
	return fe != nil && (fe.RetryableLater || fe.Action == ActionRequeue)
}
