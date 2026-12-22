package biz

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	voiceClipVocalMinSeconds     = 1.0
	voiceClipSamplePadTargetSecs = 10.5
)

// EnqueueVoiceFromAudio validates POST /v0/voices/from-audio, locates the
// owning upstream account of audio_id within the API key's group, creates a
// pending suno_tasks record, enqueues TaskSunoVoiceFromAudio, and returns a
// task_id receipt.
func (uc *SunoVoiceUsecase) EnqueueVoiceFromAudio(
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
	if uc.store == nil || uc.tasks == nil || uc.queue == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Async voice storage or queue is not configured"), false
	}

	params := route.VoiceFromAudio
	audioID := strings.TrimSpace(params.AudioID)
	name := strings.TrimSpace(params.Name)
	if audioID == "" || name == "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "audio_id and name are required"), false
	}
	lang := voiceLanguage(params.Language)
	if lang == "" && strings.TrimSpace(params.Language) != "" {
		return VoiceStepErrorResponse(reqID, ErrVoiceInvalidLanguage), false
	}
	if lang == "" {
		lang = defaultVoiceLanguage
	}
	start := params.VocalStartS
	end := params.VocalEndS
	if end <= start {
		start = 0
		end = VoiceVocalMaxSeconds
	}

	ownerAcc, needsMigration, status, code, msg := uc.resolveClipOwnerForVoice(ctx, audioID, key.GroupID)
	if ownerAcc == nil && !needsMigration {
		return v0ErrorResponse(reqID, status, code, msg), false
	}
	var ownerID uuid.UUID
	if ownerAcc != nil {
		ownerID = ownerAcc.ID
	}

	taskID := uuid.New()
	payload := SunoVoiceFromAudioPayload{
		TaskID:      taskID,
		VoiceID:     uuid.New(),
		RequestID:   reqID,
		APIKeyID:    key.ID,
		APIKeyName:  key.Name,
		GroupID:     key.GroupID,
		AccountID:   ownerID,
		AudioID:     audioID,
		Name:        name,
		Description: strings.TrimSpace(params.Description),
		Style:       strings.TrimSpace(params.Style),
		Language:    lang,
		VocalStartS: start,
		VocalEndS:   end,
		StartedAt:   started,
		Attempt:     1,
		DeadlineAt:  started.Add(uc.currentTuning(ctx).SubmitTimeout),
	}
	var created bool
	errJob := withJobTransaction(ctx, uc.queue, func(ctx context.Context) error {
		if err := uc.tasks.Create(ctx, &SunoTask{
			ID:        taskID,
			RequestID: reqID,
			APIKeyID:  key.ID,
			Operation: VoiceOperationFromAudio,
			Status:    ClipUpstreamSubmitted,
		}); err != nil {
			return err
		}
		created = true
		if uc.logs != nil {
			_ = uc.logs.Create(ctx, &SunoUsageLog{
				ID:            reqID,
				TaskID:        taskID.String(),
				At:            started,
				KeyID:         key.ID,
				KeyName:       key.Name,
				Operation:     VoiceOperationEnroll,
				Endpoint:      req.Method + " " + req.Path,
				Status:        UsageStatusRunning,
				RequestParams: extractUsageRequestParams(req.Body),
				DurationMs:    uc.now().Sub(started).Milliseconds(),
				ClientIP:      req.ClientIP,
				UserAgent:     req.UserAgent,
			})
		}

		return uc.queue.EnqueueVoiceFromAudio(ctx, payload, 0)
	})
	if err := errJob; err != nil {
		if !created {
			log.Error("suno voice from audio persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice creation"), false
		}
		stage := ClipErrStageUpstream
		errMsg := "failed to enqueue voice creation"
		_, _, _ = uc.tasks.UpdateStatus(ctx, taskID, SunoTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &errMsg,
		})
		if uc.logs != nil {
			failed := UsageStatusFailed
			errType := UsageErrUpstreamError
			_ = uc.logs.UpdateByRequestID(ctx, reqID, SunoUsageLogUpdate{
				Status:       &failed,
				ErrorType:    &errType,
				ErrorMessage: &errMsg,
			})
		}
		log.Error("suno voice from audio enqueue failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue voice creation"), false
	}

	reply, _ := json.Marshal(map[string]any{
		"task_id":    taskID.String(),
		"status":     ClipUpstreamSubmitted,
		"created_at": started.UTC().Format(time.RFC3339),
	})
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        reply,
		RequestID:   reqID,
	}, true
}

func voiceFromAudioMigrationRoute(audioID string) SunoGatewayRoute {
	return SunoGatewayRoute{
		Operation:        VoiceOperationEnroll,
		Capability:       SunoCapVoiceEnroll,
		AffinityMode:     AffinityRequired,
		AffinityType:     SunoResourceClip,
		AffinityID:       strings.TrimSpace(audioID),
		RequiresPaidPlan: true,
	}
}

func (uc *SunoVoiceUsecase) ownerCanExtractVoice(ctx context.Context, acc *SunoAccount, groupID *uuid.UUID) bool {
	if acc == nil || acc.Status != SunoAccountStatusActive || uc.voiceClient(acc) == nil {
		return false
	}
	grp := loadGroup(ctx, uc.groups, groupID)
	if !accountMatchesPlanAndGroup(acc, grp, true) {
		return false
	}
	if uc.state != nil {
		if ops, err := uc.state.UnsupportedOperations(ctx, acc.ID); err == nil && hasAnyUnsupportedFeature(ops, []string{VoiceOperationEnroll}) {
			return false
		}
	}
	return true
}

func (uc *SunoVoiceUsecase) resolveClipOwnerForVoice(ctx context.Context, clipID string, groupID *uuid.UUID) (*SunoAccount, bool, int, string, string) {
	var ownerID uuid.UUID
	if uc.resources != nil {
		res, err := uc.resources.Get(ctx, SunoResourceClip, clipID)
		if err != nil {
			return nil, false, http.StatusInternalServerError, "internal_error", "Internal server error"
		}
		if res != nil {
			ownerID = res.AccountID
		}
	}
	if ownerID == uuid.Nil && uc.clips != nil {
		clip, err := uc.clips.GetByClipID(ctx, clipID)
		if err != nil && !errors.Is(err, ErrSunoClipNotFound) {
			return nil, false, http.StatusInternalServerError, "internal_error", "Internal server error"
		}
		if clip != nil {
			ownerID = clip.AccountID
		}
	}
	if ownerID == uuid.Nil {
		return nil, false, http.StatusNotFound, "not_found", "Source audio clip not found on this gateway"
	}
	acc, err := uc.accounts.Get(ctx, ownerID)
	if err != nil {
		if errors.Is(err, ErrSunoAccountNotFound) {
			if uc.migrator != nil && uc.migrator.HasPaidMigrationCandidate(ctx, groupID, voiceFromAudioMigrationRoute(clipID), uuid.Nil) {
				return nil, true, 0, "", ""
			}
			return nil, false, http.StatusServiceUnavailable, SunoCodePoolUnavailable, "The clip's upstream account is no longer available"
		}
		return nil, false, http.StatusInternalServerError, "internal_error", "Internal server error"
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return nil, false, http.StatusForbidden, "forbidden", "The source clip belongs to an upstream account outside this API key's group"
	}
	if !uc.ownerCanExtractVoice(ctx, acc, groupID) {
		if uc.migrator != nil && uc.migrator.HasPaidMigrationCandidate(ctx, groupID, voiceFromAudioMigrationRoute(clipID), acc.ID) {
			return nil, true, 0, "", ""
		}
		return nil, false, http.StatusServiceUnavailable, SunoCodePoolUnavailable, "The clip's upstream account is unavailable"
	}
	return acc, false, 0, "", ""
}

// ProcessVoiceFromAudio executes TaskSunoVoiceFromAudio in the background
// Asynq worker: extracts dry vocals from the clip, archives the WAV sample in
// ObjectStore for future cross-account rebuilds, and creates a vox voice
// instance (falling back to cross-account rebuild if the clip's owner has full
// voice slots or already has a persona for that clip).
func (uc *SunoVoiceUsecase) ProcessVoiceFromAudio(ctx context.Context, p SunoVoiceFromAudioPayload) error {
	if uc == nil || uc.tasks == nil || uc.store == nil || uc.audio == nil || p.TaskID == uuid.Nil {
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
	if !p.DeadlineAt.IsZero() && uc.now().After(p.DeadlineAt) {
		uc.failVoiceFromAudioTask(ctx, p, nil, nil, UsageErrUpstreamError, ClipErrStageSubmitTimeout, "voice creation timed out before upstream completed")
		return nil
	}

	voiceID := p.VoiceID
	if voiceID == uuid.Nil {
		voiceID = p.TaskID
	}

	var attempts []SunoUsageAttempt
	if uc.logs != nil && p.RequestID != "" {
		if existing, lerr := uc.logs.GetByRequestID(ctx, p.RequestID); lerr == nil && existing != nil {
			attempts = append(attempts, existing.Attempts...)
		}
	}

	// Idempotent resume: if a previous worker attempt already persisted this
	// voice (and archived its S3 sample) before tasks.UpdateStatus or bind
	// failed, reuse that voice instead of creating a duplicate voice/sample.
	if existingVoice, verr := uc.voices.GetVoice(ctx, voiceID); verr != nil && !errors.Is(verr, ErrSunoVoiceNotFound) {
		return verr
	} else if existingVoice != nil {
		readyInst, rerr := uc.firstReadyInstance(ctx, existingVoice.ID)
		if rerr != nil {
			return rerr
		}
		if readyInst != nil {
			var boundAcc *SunoAccount
			if ba, aerr := uc.accounts.Get(ctx, readyInst.AccountID); aerr == nil && ba != nil {
				boundAcc = ba
			}
			return uc.settleVoiceFromAudioSuccess(ctx, p, existingVoice, boundAcc, attempts)
		}
		rebuildable, settingsErr := uc.rebuildableState(ctx)
		if rebuildable {
			boundInst, bindAttempts, busy, bindErr := uc.bindVoiceFromAudioWithLease(ctx, existingVoice, SunoVoiceBindPayload{
				VoiceID:    existingVoice.ID,
				GroupID:    p.GroupID,
				Kind:       VoiceBindNeed,
				DeadlineAt: p.DeadlineAt,
			}, p.AccountID)
			for _, ba := range bindAttempts {
				ba.N = len(attempts) + 1
				attempts = append(attempts, ba)
			}
			if busy {
				if uc.requeueVoiceFromAudio(ctx, p, attempts, nil) {
					return nil
				}
				uc.failVoiceFromAudioTask(ctx, p, attempts, nil, UsageErrUpstreamError, ClipErrStageSubmitTimeout, "voice creation timed out waiting for an active bind")
				return nil
			}
			if bindErr != nil || boundInst == nil {
				if bindErr == nil {
					bindErr = ErrVoiceNoAccount
				}
				sctx, scancel := settleCtx(ctx)
				defer scancel()
				// Only a sample no provider can clone puts the voice in error;
				// anything else leaves it for the next rebuild.
				if voiceBindPermanent(bindErr) {
					_ = uc.voices.SetVoiceError(sctx, existingVoice.ID, sanitizeClientError(trimErr(bindErr.Error()), "the voice could not be rebuilt from its sample"))
				}
				uc.failVoiceFromAudioTask(ctx, p, attempts, nil, voiceBindOutcome(bindErr), ClipErrStageUpstream, voiceFromAudioErrMsg(bindErr, "failed to create voice on another account"))
				return nil
			}
			var boundAcc *SunoAccount
			if ba, aerr := uc.accounts.Get(ctx, boundInst.AccountID); aerr == nil && ba != nil {
				boundAcc = ba
			}
			return uc.settleVoiceFromAudioSuccess(ctx, p, existingVoice, boundAcc, attempts)
		}
		if settingsErr != nil {
			if uc.requeueVoiceFromAudio(ctx, p, attempts, nil) {
				return nil
			}
			uc.failVoiceFromAudioTask(ctx, p, attempts, nil, UsageErrUpstreamError, ClipErrStageSubmitTimeout, "voice rebuilding settings could not be read before timeout")
			return nil
		}
		uc.failVoiceFromAudioTask(ctx, p, attempts, nil, UsageErrNoAccount, ClipErrStageUpstream, "the clip's owning account could not create the voice and cross-account voice rebuilding is not enabled")
		return nil
	}

	var (
		acc         *SunoAccount
		needMigrate bool
		excludeID   uuid.UUID
	)
	if p.AccountID == uuid.Nil {
		needMigrate = true
	} else {
		var aerr error
		acc, aerr = uc.accounts.Get(ctx, p.AccountID)
		if errors.Is(aerr, ErrSunoAccountNotFound) || acc == nil {
			if uc.migrator != nil && uc.migrator.HasPaidMigrationCandidate(ctx, p.GroupID, voiceFromAudioMigrationRoute(p.AudioID), uuid.Nil) {
				needMigrate = true
			} else {
				uc.failVoiceFromAudioTask(ctx, p, nil, nil, UsageErrNoAccount, ClipErrStageUpstream, "the clip's upstream account is no longer available")
				return nil
			}
		} else if aerr != nil {
			return aerr
		} else if !uc.ownerCanExtractVoice(ctx, acc, p.GroupID) {
			if uc.migrator != nil && uc.migrator.HasPaidMigrationCandidate(ctx, p.GroupID, voiceFromAudioMigrationRoute(p.AudioID), acc.ID) {
				needMigrate = true
				excludeID = acc.ID
			} else {
				uc.failVoiceFromAudioTask(ctx, p, nil, acc, UsageErrNoAccount, ClipErrStageUpstream, "the clip's upstream account is unavailable")
				return nil
			}
		}
	}

	rootClipID := p.AudioID
	var (
		client       SunoVoiceClient
		fetcher      SunoClipMediaFetcher
		processed    *SunoProcessedVoice
		ownerStarted = uc.now()
	)
	recordOwnerAttempt := func(attemptErr error) {
		if acc != nil {
			attempts = append(attempts, voiceBindAttempt(len(attempts)+1, acc, ownerStarted, uc.now(), attemptErr))
		}
	}

	extractViaMigration := func(excl uuid.UUID) bool {
		if uc.migrator == nil {
			return false
		}
		var (
			gotAcc       *SunoAccount
			gotClipID    string
			gotProcessed *SunoProcessedVoice
		)
		target, lastFE, lastErr := uc.migrator.RunWithClipMigration(
			ctx,
			p.AudioID,
			p.APIKeyID,
			p.GroupID,
			voiceFromAudioMigrationRoute(p.AudioID),
			excl,
			func(ctx context.Context, candAcc *SunoAccount, candClipID string) (bool, bool, *SunoFailoverError, error) {
				vc := uc.voiceClient(candAcc)
				if vc == nil {
					return false, false, &SunoFailoverError{
						Stage:   StageGateway,
						Scope:   ScopeAccountCapability,
						Action:  ActionFailover,
						ErrType: UsageErrNoAccount,
						Message: "upstream driver does not support voice extraction",
					}, nil
				}
				var proc *SunoProcessedVoice
				aStart := uc.now()
				cerr := uc.voiceCall(ctx, candAcc, func(in SunoUpstreamRequest) error {
					var e error
					proc, e = vc.ExtractClipVocal(ctx, in, SunoClipVocalRequest{
						ClipID:            candClipID,
						VocalStartS:       p.VocalStartS,
						VocalEndS:         p.VocalEndS,
						WaitForProcessing: voiceProcessWait,
						RefreshToken:      uc.tokenRefresher(candAcc.ID),
					})
					return e
				})
				if cerr != nil {
					attempts = append(attempts, voiceBindAttempt(len(attempts)+1, candAcc, aStart, uc.now(), cerr))
					fe := classifySunoError(cerr)
					return false, isUploadedClipRejected(fe, cerr), fe, cerr
				}
				if proc == nil || !proc.Ready() || strings.TrimSpace(proc.VocalAudioURL) == "" {
					e := errors.New("vocal extraction did not complete")
					attempts = append(attempts, voiceBindAttempt(len(attempts)+1, candAcc, aStart, uc.now(), e))
					return false, true, &SunoFailoverError{
						Stage:   StageUpstream,
						Scope:   ScopeRequest,
						Action:  ActionStop,
						ErrType: UsageErrUpstreamError,
						Message: e.Error(),
					}, e
				}
				gotAcc = candAcc
				gotClipID = candClipID
				gotProcessed = proc
				return true, false, nil, nil
			},
		)
		if target != nil && gotAcc != nil && gotProcessed != nil {
			acc = gotAcc
			rootClipID = gotClipID
			processed = gotProcessed
			client = uc.voiceClient(acc)
			fetcher, _ = uc.drivers[acc.AuthType].(SunoClipMediaFetcher)
			ownerStarted = uc.now()
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		errMsg := "failed to extract vocals from migrated clip"
		errType := UsageErrNoAccount
		if lastFE != nil {
			if lastFE.ErrType != "" {
				errType = lastFE.ErrType
			}
			if lastFE.Message != "" {
				errMsg = lastFE.Message
			}
		} else if lastErr != nil {
			errType = voiceBindOutcome(lastErr)
			errMsg = voiceFromAudioErrMsg(lastErr, errMsg)
		}
		uc.failVoiceFromAudioTask(ctx, p, attempts, acc, errType, ClipErrStageUpstream, errMsg)
		return false
	}

	if needMigrate {
		if !extractViaMigration(excludeID) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		if client == nil || fetcher == nil {
			uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageUpstream, "upstream driver cannot fetch extracted vocals")
			return nil
		}
	} else {
		client = uc.voiceClient(acc)
		if acc.Status != SunoAccountStatusActive || client == nil {
			uc.failVoiceFromAudioTask(ctx, p, nil, acc, UsageErrNoAccount, ClipErrStageUpstream, "the clip's upstream account is unavailable")
			return nil
		}
		if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) && !isCreditsOnlyCooldown(acc) {
			if uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
				return nil
			}
			uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrNoAccount, ClipErrStageUpstream, "the clip's upstream account is temporarily in cooldown")
			return nil
		}
		fetcher, _ = uc.drivers[acc.AuthType].(SunoClipMediaFetcher)
		if fetcher == nil {
			uc.failVoiceFromAudioTask(ctx, p, nil, acc, UsageErrUpstreamError, ClipErrStageUpstream, "upstream driver cannot fetch extracted vocals")
			return nil
		}

		// Step 1: Extract dry vocals from the clip on its owning account (0 credits).
		// Record one attempt per account execution (not per internal sub-RPC), so a
		// normal single-account run shows 1 attempt with 0 failovers.
		extractErr := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
			var cerr error
			processed, cerr = client.ExtractClipVocal(ctx, in, SunoClipVocalRequest{
				ClipID:            p.AudioID,
				VocalStartS:       p.VocalStartS,
				VocalEndS:         p.VocalEndS,
				WaitForProcessing: voiceProcessWait,
				RefreshToken:      uc.tokenRefresher(acc.ID),
			})
			return cerr
		})
		if extractErr != nil {
			recordOwnerAttempt(extractErr)
			fe := uc.applyAccountFailure(ctx, acc, VoiceOperationEnroll, extractErr)
			if fe != nil && fe.Effect == EffectBlockOperation && uc.migrator != nil &&
				uc.migrator.HasPaidMigrationCandidate(ctx, p.GroupID, voiceFromAudioMigrationRoute(p.AudioID), acc.ID) {
				if !extractViaMigration(acc.ID) {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return nil
				}
				if client == nil || fetcher == nil {
					uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageUpstream, "upstream driver cannot fetch extracted vocals")
					return nil
				}
			} else {
				if voiceCreateRetryable(extractErr) && uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
					return nil
				}
				uc.failVoiceFromAudioTask(ctx, p, attempts, acc, voiceBindOutcome(extractErr), ClipErrStageUpstream, voiceFromAudioErrMsg(extractErr, "failed to extract vocals from clip"))
				return nil
			}
		} else if processed == nil || !processed.Ready() || strings.TrimSpace(processed.VocalAudioURL) == "" {
			recordOwnerAttempt(errors.New("vocal extraction did not complete"))
			if processed != nil && !processed.Failed() && uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
				return nil
			}
			uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageUpstream, "Suno could not extract vocals from this clip")
			return nil
		}
	}

	// Step 2: Download extracted dry vocals and normalize/archive as 44.1 kHz
	// PCM WAV (>= 10s when padded) in ObjectStore for cross-account rebuilds.
	var vocalBytes []byte
	fetchErr := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		b, _, ferr := fetcher.FetchMedia(ctx, in, processed.VocalAudioURL)
		if ferr != nil {
			return ferr
		}
		vocalBytes = b
		return nil
	})
	if fetchErr != nil {
		recordOwnerAttempt(fetchErr)
		if uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
			return nil
		}
		uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageMediaIngest, "failed to download extracted vocals")
		return nil
	}

	sliced, decErr := uc.audio.ToWAVRange(ctx, vocalBytes, "", 0, 0, VoiceVocalMaxSeconds)
	if decErr != nil {
		recordOwnerAttempt(decErr)
		uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageMediaIngest, "failed to decode extracted vocals")
		return nil
	}
	if sliced.SliceDuration < voiceClipVocalMinSeconds {
		recordOwnerAttempt(ErrVoiceSampleTooShort)
		uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrBadRequest, ClipErrStageMediaIngest, "extracted vocals are too short; ensure the clip contains vocals")
		return nil
	}
	sampleWAV := sliced.WAV
	sampleDur := sliced.SliceDuration
	if sampleDur < VoiceSampleMinSeconds {
		if padded, paddedDur, ok := padPCM16WAVToMinDuration(sampleWAV, voiceClipSamplePadTargetSecs); ok {
			sampleWAV = padded
			sampleDur = paddedDur
		}
	}

	sampleKey := VoiceClipSampleKey(voiceID, uuid.New())
	if _, serr := uc.store.Put(ctx, sampleKey, bytes.NewReader(sampleWAV), int64(len(sampleWAV)), "audio/wav"); serr != nil {
		recordOwnerAttempt(serr)
		if uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
			return nil
		}
		uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageMediaIngest, "failed to archive extracted vocal sample")
		return nil
	}
	cleanupSample := func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = uc.store.Delete(dctx, sampleKey)
	}

	// Step 3: Create the first vox persona instance on the clip's owner when it
	// has voice slot headroom; if the owner is full or the clip already has a
	// persona on that account, fall back to cross-account rebuild on another
	// healthy account using the freshly archived dry-vocal sample.
	var (
		persona       *SunoPersona
		createErr     error
		needCrossBind bool
	)
	hasRoom, roomErr := uc.hasRoomForVoice(ctx, acc)
	if roomErr == nil && !hasRoom {
		needCrossBind = true
		createErr = ErrVoiceSlotsFull
	} else {
		vocalStart := processed.VocalStartS
		vocalEnd := processed.VocalEndS
		if vocalEnd <= vocalStart {
			vocalStart, vocalEnd = p.VocalStartS, p.VocalEndS
		}
		createErr = uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
			var cerr error
			persona, cerr = client.CreateClipVoicePersona(ctx, in, SunoCreateClipVoiceRequest{
				RootClipID:      rootClipID,
				VoxAudioID:      processed.ID,
				Name:            p.Name,
				Description:     p.Description,
				UserInputStyles: p.Style,
				VocalStartS:     vocalStart,
				VocalEndS:       vocalEnd,
			})
			return cerr
		})
		if createErr != nil && shouldFallbackToCrossAccountBind(createErr) {
			needCrossBind = true
		}
	}

	voice := &SunoVoice{
		ID:              voiceID,
		APIKeyID:        p.APIKeyID,
		Source:          VoiceSourceGeneratedClip,
		RootClipID:      p.AudioID,
		SampleObjectKey: sampleKey,
		SampleDurationS: sampleDur,
		Name:            p.Name,
		Description:     p.Description,
		Language:        p.Language,
		State:           VoiceStateReady,
	}

	var boundAcc *SunoAccount
	if !needCrossBind && createErr == nil && persona != nil && strings.TrimSpace(persona.ID) != "" {
		voice.ImageURL = strings.TrimSpace(persona.ImageURL)
		if strings.TrimSpace(persona.Name) != "" {
			voice.Name = strings.TrimSpace(persona.Name)
		}
		if strings.TrimSpace(persona.Description) != "" {
			voice.Description = strings.TrimSpace(persona.Description)
		}
		inst := &SunoVoiceInstance{
			ID:              uuid.New(),
			VoiceID:         voiceID,
			AccountID:       acc.ID,
			NativePersonaID: strings.TrimSpace(persona.ID),
			Status:          VoiceInstanceReady,
			Generation:      1,
		}
		sctx, scancel := settleCtx(ctx)
		defer scancel()
		if eerr := uc.voices.EnrolClipVoice(sctx, voice, inst); eerr != nil {
			cleanupSample()
			if existing, gerr := uc.voices.GetVoice(sctx, voiceID); gerr == nil && existing != nil {
				if readyInst, rerr := uc.firstReadyInstance(sctx, existing.ID); rerr == nil && readyInst != nil {
					var existingAcc *SunoAccount
					if ba, aerr := uc.accounts.Get(sctx, readyInst.AccountID); aerr == nil && ba != nil {
						existingAcc = ba
					}
					return uc.settleVoiceFromAudioSuccess(ctx, p, existing, existingAcc, attempts)
				}
				return nil
			}
			return eerr
		}
		recordOwnerAttempt(nil)
		boundAcc = acc
	} else if needCrossBind {
		rebuildable, settingsErr := uc.rebuildableState(ctx)
		if !rebuildable {
			cleanupSample()
			recordOwnerAttempt(createErr)
			if settingsErr != nil {
				if uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
					return nil
				}
				uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageSubmitTimeout, "voice rebuilding settings could not be read before timeout")
				return nil
			}
			uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrNoAccount, ClipErrStageUpstream, "the clip's owning account could not create the voice and cross-account voice rebuilding is not enabled")
			return nil
		}
		recordOwnerAttempt(createErr)
		sctx, scancel := settleCtx(ctx)
		defer scancel()
		if eerr := uc.voices.EnrolClipVoice(sctx, voice, nil); eerr != nil {
			cleanupSample()
			if existing, gerr := uc.voices.GetVoice(sctx, voiceID); gerr == nil && existing != nil {
				if readyInst, rerr := uc.firstReadyInstance(sctx, existing.ID); rerr == nil && readyInst != nil {
					var existingAcc *SunoAccount
					if ba, aerr := uc.accounts.Get(sctx, readyInst.AccountID); aerr == nil && ba != nil {
						existingAcc = ba
					}
					return uc.settleVoiceFromAudioSuccess(ctx, p, existing, existingAcc, attempts)
				}
				return nil
			}
			return eerr
		}
		boundInst, bindAttempts, busy, bindErr := uc.bindVoiceFromAudioWithLease(ctx, voice, SunoVoiceBindPayload{
			VoiceID:    voice.ID,
			GroupID:    p.GroupID,
			Kind:       VoiceBindNeed,
			DeadlineAt: p.DeadlineAt,
		}, acc.ID)
		for _, ba := range bindAttempts {
			ba.N = len(attempts) + 1
			attempts = append(attempts, ba)
		}
		if busy {
			if uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
				return nil
			}
			uc.failVoiceFromAudioTask(ctx, p, attempts, acc, UsageErrUpstreamError, ClipErrStageSubmitTimeout, "voice creation timed out waiting for an active bind")
			return nil
		}
		if bindErr != nil || boundInst == nil {
			if bindErr == nil {
				bindErr = ErrVoiceNoAccount
			}
			if voiceBindPermanent(bindErr) {
				_ = uc.voices.SetVoiceError(sctx, voice.ID, sanitizeClientError(trimErr(bindErr.Error()), "the voice could not be rebuilt from its sample"))
			}
			uc.failVoiceFromAudioTask(ctx, p, attempts, acc, voiceBindOutcome(bindErr), ClipErrStageUpstream, voiceFromAudioErrMsg(bindErr, "failed to create voice on another account"))
			return nil
		}
		if ba, aerr := uc.accounts.Get(sctx, boundInst.AccountID); aerr == nil && ba != nil {
			boundAcc = ba
		}
	} else {
		cleanupSample()
		if createErr == nil {
			createErr = errors.New("upstream persona creation returned an empty response")
		}
		recordOwnerAttempt(createErr)
		uc.applyAccountFailure(ctx, acc, VoiceOperationEnroll, createErr)
		if voiceCreateRetryable(createErr) && uc.requeueVoiceFromAudio(ctx, p, attempts, acc) {
			return nil
		}
		uc.failVoiceFromAudioTask(ctx, p, attempts, acc, voiceBindOutcome(createErr), ClipErrStageUpstream, voiceFromAudioErrMsg(createErr, "failed to create voice from clip"))
		return nil
	}

	// Step 4: Settle task, usage log, and API key counters.
	return uc.settleVoiceFromAudioSuccess(ctx, p, voice, boundAcc, attempts)
}

// bindVoiceFromAudioWithLease acquires the voice's bind lease before calling
// bind so concurrent Rebuild tasks or task redeliveries never duplicate paid
// cloning provider calls or Suno personas for the same voice.
func (uc *SunoVoiceUsecase) bindVoiceFromAudioWithLease(
	ctx context.Context,
	voice *SunoVoice,
	p SunoVoiceBindPayload,
	exclude ...uuid.UUID,
) (inst *SunoVoiceInstance, attempts []SunoUsageAttempt, busy bool, err error) {
	now := uc.now()
	leaseUntil := now.Add(voiceBindLease)
	ok, lerr := uc.voices.AcquireBindLease(ctx, voice.ID, now, leaseUntil)
	if lerr != nil {
		return nil, nil, false, lerr
	}
	if !ok {
		return nil, nil, true, nil
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = uc.voices.ReleaseBindLease(rctx, voice.ID, leaseUntil)
	}()

	// Re-check under the lease in case another worker finished binding while
	// this delivery waited.
	if readyInst, rerr := uc.firstReadyInstance(ctx, voice.ID); rerr != nil {
		return nil, nil, false, rerr
	} else if readyInst != nil {
		return readyInst, nil, false, nil
	}
	inst, attempts, err = uc.bind(ctx, voice, p, exclude...)
	return inst, attempts, false, err
}

func (uc *SunoVoiceUsecase) settleVoiceFromAudioSuccess(
	ctx context.Context,
	p SunoVoiceFromAudioPayload,
	voice *SunoVoice,
	boundAcc *SunoAccount,
	attempts []SunoUsageAttempt,
) error {
	sctx, scancel := settleCtx(ctx)
	defer scancel()
	var accIDPtr *uuid.UUID
	if boundAcc != nil {
		id := boundAcc.ID
		accIDPtr = &id
	}
	res := &SunoTaskResult{
		Voice: &SunoTaskVoiceResult{
			ID:          voice.ID.String(),
			Name:        voice.Name,
			Description: voice.Description,
			Source:      VoiceSourceGeneratedClip,
			ImageURL:    voice.ImageURL,
			RootClipID:  voice.RootClipID,
			Status:      VoiceStateReady,
			Language:    voice.Language,
		},
	}
	_, applied, uerr := uc.tasks.UpdateStatus(sctx, p.TaskID, SunoTaskUpdate{
		Status:    ClipUpstreamComplete,
		AccountID: accIDPtr,
		Result:    res,
	})
	if uerr != nil {
		return uerr
	}
	if !applied {
		return nil
	}
	// A new voice is active: copy it to the other accounts of the group.
	if stored, gerr := uc.voices.GetVoice(sctx, voice.ID); gerr == nil {
		uc.topUp(sctx, stored, p.GroupID, 1)
	}
	uc.countOnKey(sctx, p.APIKeyID, true)
	if uc.logs != nil && p.RequestID != "" {
		status := UsageStatusSuccess
		durMs := uc.now().Sub(p.StartedAt).Milliseconds()
		upd := SunoUsageLogUpdate{
			Status:      &status,
			Attempts:    attempts,
			HasAttempts: len(attempts) > 0,
			DurationMs:  &durMs,
		}
		if boundAcc != nil {
			id := boundAcc.ID
			name := boundAcc.Name
			upd.AccountID = &id
			upd.AccountName = &name
		}
		_ = uc.logs.UpdateByRequestID(sctx, p.RequestID, upd)
	}
	return nil
}

// FailVoiceFromAudioTask marks a voice_from_audio task as failed once asynq
// exhausts retries.
func (uc *SunoVoiceUsecase) FailVoiceFromAudioTask(ctx context.Context, p SunoVoiceFromAudioPayload, cause error) {
	if uc == nil || uc.tasks == nil || p.TaskID == uuid.Nil {
		return
	}
	msg := "voice creation failed"
	if cause != nil {
		msg = sanitizeClientError(cause.Error(), msg)
	}
	uc.failVoiceFromAudioTask(ctx, p, nil, nil, UsageErrUpstreamError, ClipErrStageUpstream, msg)
}

func (uc *SunoVoiceUsecase) failVoiceFromAudioTask(
	ctx context.Context,
	p SunoVoiceFromAudioPayload,
	attempts []SunoUsageAttempt,
	lastAcc *SunoAccount,
	errType, errStage, msg string,
) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	msg = sanitizeClientError(msg, "voice creation failed")
	_, applied, _ := uc.tasks.UpdateStatus(sctx, p.TaskID, SunoTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &errStage,
		ErrorMessage: &msg,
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

func (uc *SunoVoiceUsecase) requeueVoiceFromAudio(ctx context.Context, p SunoVoiceFromAudioPayload, attempts []SunoUsageAttempt, lastAcc *SunoAccount) bool {
	waitStep := uc.currentTuning(ctx).SubmitRetryInterval
	if uc.queue == nil || p.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(p.DeadlineAt) {
		return false
	}
	next := p
	next.Attempt++
	if err := uc.queue.EnqueueVoiceFromAudio(ctx, next, waitStep); err != nil {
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

func shouldFallbackToCrossAccountBind(err error) bool {
	if errors.Is(err, ErrVoiceSlotsFull) {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(SunoUpstreamCode(err)))
	msg := strings.ToLower(strings.TrimSpace(SunoUpstreamMessage(err)))
	return code == "voice_slots_full" ||
		code == "already_exists_for_clip" ||
		strings.Contains(msg, "already exists for this song")
}

func voiceFromAudioErrMsg(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	if msg := strings.TrimSpace(SunoUpstreamMessage(err)); msg != "" {
		return sanitizeClientError(msg, fallback)
	}
	return sanitizeClientError(err.Error(), fallback)
}

// padPCM16WAVToMinDuration repeats the PCM payload of a standard RIFF/WAVE
// (PCM 16-bit) buffer until it reaches targetSeconds, returning a valid WAV
// header and exact duration. Suno's clip/vox-stem trims silence from short
// songs (producing e.g. 6.99s dry vocals), while cross-account voice rebuilds
// upload the sample as a voice_recording requiring >= 10s.
func padPCM16WAVToMinDuration(wav []byte, targetSeconds float64) ([]byte, float64, bool) {
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, 0, false
	}
	var (
		byteRate   uint32
		blockAlign uint16
		dataStart  int
		dataSize   int
	)
	off := 12
	for off+8 <= len(wav) {
		chunkID := string(wav[off : off+4])
		chunkSize := int(binary.LittleEndian.Uint32(wav[off+4 : off+8]))
		bodyStart := off + 8
		if bodyStart+chunkSize > len(wav) {
			break
		}
		switch chunkID {
		case "fmt ":
			if chunkSize >= 16 {
				byteRate = binary.LittleEndian.Uint32(wav[bodyStart+8 : bodyStart+12])
				blockAlign = binary.LittleEndian.Uint16(wav[bodyStart+12 : bodyStart+14])
			}
		case "data":
			dataStart = bodyStart
			dataSize = chunkSize
		}
		off = bodyStart + chunkSize
		if chunkSize%2 == 1 {
			off++
		}
	}
	if byteRate == 0 || blockAlign == 0 || dataStart == 0 || dataSize <= 0 {
		return nil, 0, false
	}
	pcm := wav[dataStart : dataStart+dataSize]
	targetBytes := int(float64(byteRate) * targetSeconds)
	if rem := targetBytes % int(blockAlign); rem != 0 {
		targetBytes += int(blockAlign) - rem
	}
	if targetBytes <= len(pcm) {
		return wav, float64(len(pcm)) / float64(byteRate), true
	}

	header := make([]byte, dataStart)
	copy(header, wav[:dataStart])
	out := make([]byte, dataStart+targetBytes)
	copy(out, header)
	written := 0
	for written < targetBytes {
		n := copy(out[dataStart+written:], pcm)
		written += n
	}
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	binary.LittleEndian.PutUint32(out[dataStart-4:dataStart], uint32(targetBytes))
	return out, float64(targetBytes) / float64(byteRate), true
}
