package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

// voiceFileRequeueDelay is the short requeue delay used while a voice
// recording file_url is still downloading in the files queue.
const voiceFileRequeueDelay = 2 * time.Second

func (uc *SunoVoiceUsecase) taskFileWaitWindow() time.Duration {
	if uc.fileWaitWindow > 0 {
		return uc.fileWaitWindow
	}
	return defaultTaskFileWaitWindow
}

// resolveReadyVoiceFile checks an existing file_id is ready and within
// VoiceMaxUploadBytes without side effects.
func (uc *SunoVoiceUsecase) resolveReadyVoiceFile(ctx context.Context, reqID, fileID string) (*SunoFile, *SunoGatewayResponse) {
	f, err := uc.files.Resolve(ctx, fileID)
	if err != nil {
		return nil, fileErrorResponse(reqID, err)
	}
	if f.Size > VoiceMaxUploadBytes {
		return nil, VoiceStepErrorResponse(reqID, ErrVoiceSampleTooLarge)
	}
	return f, nil
}

// EnqueueVoiceCreate validates POST /v0/voices (feature enabled, phrase_id
// ownership + group isolation, and *_id / *_url resolution), creates a
// suno_tasks record, immediately enqueues TaskSunoVoiceCreate (delay 0 to
// preserve the ~1 minute Suno phrase TTL), and returns a task_id receipt
// without waiting for downloads or audio decoding.
func (uc *SunoVoiceUsecase) EnqueueVoiceCreate(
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
	if uc.files == nil || uc.store == nil || uc.tasks == nil || uc.queue == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Async voice storage or queue is not configured"), false
	}

	params := route.VoiceCreate
	phraseID := strings.TrimSpace(params.PhraseID)
	name := strings.TrimSpace(params.Name)
	if phraseID == "" || name == "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "phrase_id and name are required"), false
	}

	srcID, srcURL, msg := ValidateSunoFileRef("file_id", "file_url", params.FileID, params.FileURL)
	if msg != "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", msg), false
	}
	verID, verURL, msg := ValidateSunoFileRef("verification_file_id", "verification_file_url", params.VerificationFileID, params.VerificationFileURL)
	if msg != "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", msg), false
	}

	// Validate phrase ownership and group isolation before resolving or
	// triggering any remote file_url downloads.
	if _, _, err := uc.phraseAccount(ctx, phraseID, key.GroupID); err != nil {
		return VoiceStepErrorResponse(reqID, err), false
	}

	// Resolve read-only *_id inputs before creating any *_url fetch tasks so a
	// missing or unready file_id never triggers a wasted external download.
	var (
		srcFile, verFile *SunoFile
		errResp          *SunoGatewayResponse
	)
	if srcID != "" {
		srcFile, errResp = uc.resolveReadyVoiceFile(ctx, reqID, srcID)
		if errResp != nil {
			return errResp, false
		}
	}
	if verID != "" {
		verFile, errResp = uc.resolveReadyVoiceFile(ctx, reqID, verID)
		if errResp != nil {
			return errResp, false
		}
	}

	var createdFiles []*SunoFile
	cleanupCreated := func() {
		for _, f := range createdFiles {
			uc.files.DiscardNew(ctx, f)
		}
	}
	if srcURL != "" {
		f, err := uc.files.CreateFromURLForKey(ctx, key.ID, srcURL, VoiceMaxUploadBytes)
		if err != nil {
			return fileErrorResponse(reqID, err), false
		}
		srcFile = f
		createdFiles = append(createdFiles, f)
	}
	if verURL != "" {
		f, err := uc.files.CreateFromURLForKey(ctx, key.ID, verURL, VoiceMaxUploadBytes)
		if err != nil {
			cleanupCreated()
			return fileErrorResponse(reqID, err), false
		}
		verFile = f
		createdFiles = append(createdFiles, f)
	}

	taskID := uuid.New()
	deadline := started.Add(uc.currentTuning(ctx).SubmitTimeout)
	payload := SunoVoiceCreatePayload{
		TaskID:             taskID,
		RequestID:          reqID,
		APIKeyID:           key.ID,
		APIKeyName:         key.Name,
		GroupID:            key.GroupID,
		PhraseID:           phraseID,
		Name:               name,
		Description:        strings.TrimSpace(params.Description),
		UserInputStyles:    strings.TrimSpace(params.UserInputStyles),
		SingerSkillLevel:   strings.TrimSpace(params.SingerSkillLevel),
		SourceFileID:       srcFile.ID,
		VerificationFileID: verFile.ID,
		VocalStartS:        params.VocalStartS,
		VocalEndS:          params.VocalEndS,
		StartedAt:          started,
		Attempt:            1,
		DeadlineAt:         deadline,
	}
	var created bool
	errJob := withJobTransaction(ctx, uc.queue, func(ctx context.Context) error {
		if err := uc.tasks.Create(ctx, &SunoTask{
			ID:               taskID,
			SubmitDeadlineAt: &deadline,
			RequestID:        reqID,
			APIKeyID:         key.ID,
			Operation:        VoiceOperationCreate,
			Status:           ClipUpstreamSubmitted,
		}); err != nil {
			return err
		}
		created = true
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

		return uc.queue.EnqueueVoiceCreate(ctx, payload, 0)
	})
	if err := errJob; err != nil {
		if !created {
			cleanupCreated()
			log.Error("suno voice create persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice creation"), false
		}
		cleanupCreated()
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
// worker: waits for any file_url downloads to land in ObjectStore, decodes
// both recordings, uploads them to the phrase's owning upstream account in
// parallel, runs Suno's speaker match, archives the WAV sample, creates the
// voice persona, and persists the gateway voice.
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

	if uc.store == nil || uc.files == nil || uc.audio == nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "object storage is not configured")
		return nil
	}

	sourceBytes, verRawBytes, handled, retryErr := uc.loadVoiceCreateFiles(ctx, p, attempts)
	if handled {
		return nil
	}
	if retryErr != nil {
		return retryErr
	}

	sliced, err := uc.audio.ToWAVRange(ctx, sourceBytes, "", p.VocalStartS, p.VocalEndS, VoiceVocalMaxSeconds)
	if err != nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, fmt.Sprintf("%v: %v", ErrVoiceSampleUnreadable, err))
		return nil
	}
	if sliced.SliceDuration < VoiceSampleMinSeconds {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, fmt.Sprintf("%v (%.1f seconds)", ErrVoiceSampleTooShort, sliced.SliceDuration))
		return nil
	}
	verBytes, _, err := uc.audio.ToWAV(ctx, verRawBytes, "", VoiceVocalMaxSeconds)
	if err != nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, fmt.Sprintf("%v: %v", ErrVoiceSampleUnreadable, err))
		return nil
	}
	srcExt := firstNonEmpty(
		strings.TrimPrefix(strings.ToLower(strings.TrimSpace(sliced.DetectedExt)), "."),
		"wav",
	)
	sampleWAV := sliced.WAV
	vocalStartS := sliced.StartSeconds
	vocalEndS := sliced.EndSeconds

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
		c, uerr := uc.uploadVoiceAudioOnAccount(gctx, acc, client, sourceBytes, srcExt, vocalStartS, vocalEndS, false)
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
		vocalStart, vocalEnd = vocalStartS, vocalEndS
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
}

func (uc *SunoVoiceUsecase) loadVoiceCreateFiles(
	ctx context.Context,
	p SunoVoiceCreatePayload,
	attempts []SunoUsageAttempt,
) (srcBytes, verBytes []byte, handled bool, retryErr error) {
	if p.SourceFileID == uuid.Nil || p.VerificationFileID == uuid.Nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
		return nil, nil, true, nil
	}

	// Phase 1: wait for both files to be ready before reading any bytes, so a
	// requeue while one file is still downloading never reads and discards up
	// to 10 MB of the already-ready file. Short-circuit the sibling wait as
	// soon as either file fails permanently.
	waitWindow := clampFileWaitWindow(uc.taskFileWaitWindow(), uc.now(), p.DeadlineAt)
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	isPermanentWaitErr := func(err error) bool {
		if err == nil {
			return false
		}
		var failed *SunoFileFailedError
		return errors.As(err, &failed) || isUploadFileUnavailable(err)
	}
	var (
		srcFile, verFile *SunoFile
		srcErr, verErr   error
		wg               sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcFile, srcErr = uc.files.WaitForReady(waitCtx, p.SourceFileID.String(), waitWindow)
		if isPermanentWaitErr(srcErr) {
			cancelWait()
		}
	}()
	go func() {
		defer wg.Done()
		verFile, verErr = uc.files.WaitForReady(waitCtx, p.VerificationFileID.String(), waitWindow)
		if isPermanentWaitErr(verErr) {
			cancelWait()
		}
	}()
	wg.Wait()

	// Check permanent client/file failures first so a failed download does not
	// wait behind the other file still processing.
	for _, err := range []error{srcErr, verErr} {
		if err == nil {
			continue
		}
		var failed *SunoFileFailedError
		if errors.As(err, &failed) {
			uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, failed.Error())
			return nil, nil, true, nil
		}
		if isUploadFileUnavailable(err) {
			uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
			return nil, nil, true, nil
		}
	}
	if errors.Is(srcErr, ErrSunoFileStillProcessing) || errors.Is(verErr, ErrSunoFileStillProcessing) {
		waitStep := voiceFileRequeueDelay
		if retry := uc.currentTuning(ctx).SubmitRetryInterval; retry > 0 && retry < waitStep {
			waitStep = retry
		}
		requeued, rerr := uc.requeueVoiceCreateWithDelay(ctx, p, attempts, nil, waitStep)
		if rerr != nil {
			return nil, nil, false, rerr
		}
		if requeued {
			return nil, nil, true, nil
		}
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, RemoteFetchTimeout+": the link could not be downloaded in time")
		return nil, nil, true, nil
	}
	if srcErr != nil {
		return nil, nil, false, srcErr
	}
	if verErr != nil {
		return nil, nil, false, verErr
	}
	if srcFile == nil || verFile == nil {
		uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
		return nil, nil, true, nil
	}

	// Phase 2: both files are ready; read their bytes in parallel.
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcBytes, srcErr = uc.files.ReadFile(ctx, srcFile, VoiceMaxUploadBytes)
	}()
	go func() {
		defer wg.Done()
		verBytes, verErr = uc.files.ReadFile(ctx, verFile, VoiceMaxUploadBytes)
	}()
	wg.Wait()

	for _, err := range []error{srcErr, verErr} {
		if err == nil {
			continue
		}
		if errors.Is(err, ErrSunoFileTooLarge) {
			uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, ErrVoiceSampleTooLarge.Error())
			return nil, nil, true, nil
		}
		if isUploadFileUnavailable(err) {
			uc.finishVoiceCreateFailure(ctx, p, attempts, nil, ClipUpstreamError, ClipErrStageFile, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready")
			return nil, nil, true, nil
		}
	}
	if srcErr != nil {
		return nil, nil, false, srcErr
	}
	if verErr != nil {
		return nil, nil, false, verErr
	}
	return srcBytes, verBytes, false, nil
}

func (uc *SunoVoiceUsecase) requeueVoiceCreate(ctx context.Context, p SunoVoiceCreatePayload, attempts []SunoUsageAttempt, lastAcc *SunoAccount) bool {
	ok, _ := uc.requeueVoiceCreateWithDelay(ctx, p, attempts, lastAcc, uc.currentTuning(ctx).SubmitRetryInterval)
	return ok
}

func (uc *SunoVoiceUsecase) requeueVoiceCreateWithDelay(ctx context.Context, p SunoVoiceCreatePayload, attempts []SunoUsageAttempt, lastAcc *SunoAccount, waitStep time.Duration) (bool, error) {
	if uc.queue == nil || p.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(p.DeadlineAt) {
		return false, nil
	}
	next := p
	next.Attempt++
	if err := uc.queue.EnqueueVoiceCreate(ctx, next, waitStep); err != nil {
		return false, err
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
	return true, nil
}

func voiceCreateRetryable(err error) bool {
	if err == nil || errors.Is(err, ErrVoiceRecordingFailed) || errors.Is(err, ErrVoiceDriverUnsupported) {
		return false
	}
	fe := classifySunoError(err)
	return fe != nil && (fe.RetryableLater || fe.Action == ActionRequeue)
}
