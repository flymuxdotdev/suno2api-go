package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

type driverStageObserverKey struct{}

// DriverStageFunc receives real-time stage updates from upstream drivers
// (e.g. "captcha", "submitting") during interactive SSE account tests.
type DriverStageFunc func(stage, message string)

// WithDriverStageObserver attaches a stage callback to ctx.
func WithDriverStageObserver(ctx context.Context, fn DriverStageFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, driverStageObserverKey{}, fn)
}

// NotifyDriverStage invokes the stage callback attached to ctx, if any.
func NotifyDriverStage(ctx context.Context, stage, message string) {
	if fn, ok := ctx.Value(driverStageObserverKey{}).(DriverStageFunc); ok && fn != nil {
		fn(stage, message)
	}
}

// SunoAccountTestEvent is one real-time SSE frame streamed by StreamAccountTestGenerate.
type SunoAccountTestEvent struct {
	Stage     string
	Message   string
	ElapsedMs int64
	RequestID string
	Clips     []SunoAccountTestClipResult
	Error     string
}

// enqueueAsyncGeneration persists a suno_tasks record + a running usage log,
// enqueues TaskSunoSubmitClip, and immediately returns 200 OK (< 50ms) with
// the task_id. Real Suno clip IDs are recorded once the worker submits to Suno.
func (uc *SunoGatewayUsecase) enqueueAsyncGeneration(
	ctx context.Context,
	reqID string,
	started time.Time,
	key *SunoAPIKey,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
	reservedCredits int64,
) (*SunoGatewayResponse, bool) {
	// Auto-set is_infill=true when joining an infill candidate with full-song.
	if route.Operation == "full_song" && uc.pipeline != nil && uc.pipeline.clips != nil && strings.TrimSpace(route.AffinityID) != "" {
		if src, err := uc.pipeline.clips.GetByClipID(ctx, route.AffinityID); err == nil && src != nil && src.Operation == "infill" {
			m := map[string]any{}
			if len(req.Body) > 0 {
				_ = json.Unmarshal(req.Body, &m)
			}
			if _, exists := m["is_infill"]; !exists {
				m["is_infill"] = true
				if b, merr := json.Marshal(m); merr == nil {
					req.Body = b
				}
			}
		}
	}

	taskID := uuid.New()
	if err := uc.pipeline.CreateTask(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  key.ID,
		Operation: route.Operation,
		Model:     route.Model,
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		log.Error("suno gateway persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue generation"), false
	}

	uc.recordLog(ctx, &SunoUsageLog{
		ID:            reqID,
		TaskID:        taskID.String(),
		At:            started,
		KeyID:         key.ID,
		KeyName:       key.Name,
		Operation:     route.Operation,
		Model:         route.Model,
		Endpoint:      req.Method + " " + req.Path,
		Status:        UsageStatusRunning,
		RequestParams: extractUsageRequestParams(req.Body),
		DurationMs:    uc.now().Sub(started).Milliseconds(),
		ClientIP:      req.ClientIP,
		UserAgent:     req.UserAgent,
	})

	payload := SunoSubmitClipPayload{
		RequestID:       reqID,
		TaskID:          taskID,
		APIKeyID:        key.ID,
		APIKeyName:      key.Name,
		GroupID:         key.GroupID,
		Route:           route,
		Method:          req.Method,
		Path:            req.Path,
		RawQuery:        req.RawQuery,
		ContentType:     req.ContentType,
		Body:            req.Body,
		StartedAt:       started,
		Attempt:         1,
		DeadlineAt:      started.Add(uc.tuning.SubmitTimeout),
		ReservedCredits: reservedCredits,
		BillingMode:     key.BillingMode,
		QuotaReserved:   true,
	}
	if err := uc.pipeline.EnqueueSubmit(ctx, payload, 0); err != nil {
		log.Error("suno gateway enqueue submit failed", "request_id", reqID, "task_id", taskID, "err", err)
		uc.pipeline.MarkTaskFailed(ctx, taskID, ClipErrStageUpstream, "failed to enqueue submission")
		failed := UsageStatusFailed
		errType := UsageErrUpstreamError
		errMsg := "failed to enqueue submission"
		_ = uc.logs.UpdateByRequestID(ctx, reqID, SunoUsageLogUpdate{
			Status:       &failed,
			ErrorType:    &errType,
			ErrorMessage: &errMsg,
		})
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue generation"), false
	}

	reply := map[string]any{
		"task_id":    taskID.String(),
		"status":     ClipUpstreamSubmitted,
		"created_at": started.UTC().Format(time.RFC3339),
	}
	raw, _ := json.Marshal(reply)
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        raw,
		RequestID:   reqID,
		CreditsUsed: 0,
	}, true
}

// SubmitClip executes TaskSunoSubmitClip in the background Asynq worker:
// selects accounts, solves CAPTCHA, submits to Suno, records every failover
// attempt into suno_usage_logs, persists the real Suno clip IDs under the
// task, and enqueues TaskSunoPollClip for each clip.
func (uc *SunoGatewayUsecase) SubmitClip(ctx context.Context, payload SunoSubmitClipPayload) error {
	if uc.pipeline == nil || payload.TaskID == uuid.Nil {
		return nil
	}

	// Idempotency guard: if the task is missing, already terminal, or already
	// accepted by Suno, skip duplicate deliveries.
	task, err := uc.pipeline.GetTask(ctx, payload.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() || task.IsSubmitted() {
		return nil
	}
	existingClips, cerr := uc.pipeline.ListClipsByTaskID(ctx, payload.TaskID)
	if cerr != nil {
		return cerr
	}
	if len(existingClips) > 0 {
		// Suno already accepted this task and persisted clips (for example,
		// a previous delivery failed while marking the task submitted).
		// Repair task state and never submit to Suno a second time.
		sumCredits := 0
		for _, c := range existingClips {
			if c != nil {
				sumCredits += c.CreditsUsed
			}
		}
		if _, merr := uc.pipeline.MarkTaskSubmitted(ctx, payload.TaskID, existingClips[0].AccountID, sumCredits); merr != nil {
			return merr
		}
		return nil
	}

	now := uc.now()
	if !payload.DeadlineAt.IsZero() && now.After(payload.DeadlineAt) {
		uc.failSubmittedTask(ctx, payload, nil, nil, UsageErrUpstreamError, "submission timed out before upstream accepted the task", ClipErrStageSubmitTimeout)
		return nil
	}

	// Load existing attempts so cross-retry failover history is preserved.
	var attempts []SunoUsageAttempt
	if uc.logs != nil {
		if existing, lerr := uc.logs.GetByRequestID(ctx, payload.RequestID); lerr == nil && existing != nil {
			attempts = append(attempts, existing.Attempts...)
		}
	}

	route := payload.Route
	req := SunoGatewayRequest{
		Method:      payload.Method,
		Path:        payload.Path,
		RawQuery:    payload.RawQuery,
		ContentType: payload.ContentType,
		Body:        payload.Body,
	}

	// A voice_id names a gateway voice, not an upstream resource: the
	// voice usecase knows which account implements it now, and starts a
	// rebuild when that account can no longer be used.
	var (
		candidates      []*SunoAccount
		errType, errMsg string
		retryable       bool
	)
	if uc.voices != nil && route.AffinityType == SunoResourceVoice {
		candidates, errType, errMsg, retryable = uc.voices.SubmitCandidates(ctx, payload.GroupID, route.AffinityID, &req)
	} else {
		candidates, errType, errMsg, retryable = uc.resolveSubmitCandidates(ctx, payload.GroupID, route)
	}
	if len(candidates) == 0 {
		if retryable {
			return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for eligible account: %s", errMsg))
		}
		uc.failSubmittedTask(ctx, payload, attempts, nil, errType, errMsg, ClipErrStageUpstream)
		return nil
	}

	var (
		lastErrType string
		lastErrMsg  string
		lastAcc     *SunoAccount
		canRetry    bool
	)

	for _, acc := range candidates {
		lastAcc = acc
		attemptStart := uc.now()
		drv := uc.drivers[acc.AuthType]

		resp, statusCode, verdict := uc.executeAttempt(ctx, drv, acc, req)
		et, em, failover := verdict.errType, verdict.msg, verdict.failover
		// A cancelled task is tried again when it is redelivered; it is not
		// a failure of anything.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		durMs := uc.now().Sub(attemptStart).Milliseconds()

		var httpStatusPtr *int
		if statusCode > 0 {
			sc := statusCode
			httpStatusPtr = &sc
		}
		outcome := UsageStatusSuccess
		if et != "" {
			outcome = et
		}
		attempts = append(attempts, SunoUsageAttempt{
			N:           len(attempts) + 1,
			AccountID:   acc.ID.String(),
			AccountName: acc.Name,
			Outcome:     outcome,
			HTTPStatus:  httpStatusPtr,
			DurationMs:  durMs,
			Error:       trimErr(em),
		})

		if et == "" && resp != nil {
			uc.recordSuccess(ctx, acc.ID)
			_, upstreamClips := extractV0ResourcesAndClips(route, resp.Body)
			if len(upstreamClips) == 0 {
				msg := "Suno accepted the generation, but returned no clip IDs"
				log.Error("suno submit returned empty clip list", "request_id", payload.RequestID, "task_id", payload.TaskID)
				uc.pipeline.MarkTaskSubmitUnknown(ctx, payload.TaskID, ClipErrStageSubmitUnknown, msg)
				return nil
			}
			credits := estimateCredits(route, resp.Body, len(upstreamClips))
			baseCredits := credits / len(upstreamClips)
			remCredits := credits % len(upstreamClips)

			// Mark the task submitted BEFORE persisting individual clips so that
			// once MarkSubmitted succeeds, any crash or redelivery immediately
			// trips task.IsSubmitted() and never submits to Suno twice.
			markErr := retryTimes(ctx, sunoBindAttempts, func() error {
				_, err := uc.pipeline.MarkTaskSubmitted(ctx, payload.TaskID, acc.ID, credits)
				return err
			})
			if markErr != nil {
				log.Warn("suno submit mark task submitted failed; continuing to persist clips", "task_id", payload.TaskID, "err", markErr)
			}

			taskID := payload.TaskID
			resources := make([]SunoResource, 0, len(upstreamClips))
			finalClips := make([]SunoUsageClip, 0, len(upstreamClips))
			trackedCount := 0
			trackedCredits := 0
			var lastTrackErr error
			for idx, upClip := range upstreamClips {
				upID := strings.TrimSpace(upClip.ID)
				if upID == "" {
					continue
				}
				clipCredits := baseCredits
				if idx < remCredits {
					clipCredits++
				}
				// Suno has answered. What is left is the gateway's own
				// bookkeeping, and it is tried again before the task is
				// given up as unknown.
				if terr := retryTimes(ctx, sunoBindAttempts, func() error {
					return uc.pipeline.TrackSubmitted(ctx, &SunoClip{
						ClipID:         upID,
						TaskID:         &taskID,
						AccountID:      acc.ID,
						APIKeyID:       payload.APIKeyID,
						RequestID:      payload.RequestID,
						Operation:      route.Operation,
						UpstreamStatus: ClipUpstreamSubmitted,
						MediaStatus:    ClipMediaPending,
						Title:          upClip.Title,
						Model:          route.Model,
						CreditsUsed:    clipCredits,
					})
				}); terr != nil {
					log.Warn("suno submit record upstream clip failed", "task_id", payload.TaskID, "clip_id", upID, "err", terr)
					lastTrackErr = terr
					continue
				}
				trackedCount++
				trackedCredits += clipCredits
				resources = append(resources, SunoResource{
					ResourceType: SunoResourceClip,
					ResourceID:   upID,
					AccountID:    acc.ID,
					APIKeyID:     payload.APIKeyID,
				})
				finalClips = append(finalClips, SunoUsageClip{
					ID:     upID,
					Title:  upClip.Title,
					Status: ClipUpstreamSubmitted,
				})
			}
			if trackedCount == 0 {
				msg := "Suno accepted the generation, but the gateway could not record its clips"
				if lastTrackErr != nil {
					msg += ": " + lastTrackErr.Error()
				}
				uc.pipeline.MarkTaskSubmitUnknown(ctx, payload.TaskID, ClipErrStageSubmitUnknown, msg)
				return nil
			}
			if markErr == nil && trackedCredits != credits {
				tc := trackedCredits
				_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, payload.TaskID, SunoTaskUpdate{
					CreditsUsed: &tc,
				})
			}
			if stemsRes := extractV0StemsResult(route, resp.Body); stemsRes != nil {
				_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, payload.TaskID, SunoTaskUpdate{
					Result: &SunoTaskResult{Stems: stemsRes},
				})
			}
			if len(resources) > 0 && uc.resources != nil {
				_ = uc.resources.UpsertMany(ctx, resources)
			}
			if uc.keyRepo != nil {
				if payload.QuotaReserved {
					uc.settleReservedQuota(ctx, payload.APIKeyID, payload.BillingMode, payload.ReservedCredits, int64(trackedCount), int64(trackedCredits))
				} else {
					_ = uc.keyRepo.RecordUsage(ctx, payload.APIKeyID, true, int64(trackedCount), int64(trackedCredits), uc.now())
				}
			}

			if uc.logs != nil {
				status := UsageStatusSuccess
				accID := acc.ID
				accName := acc.Name
				totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
				tc := trackedCredits
				_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, SunoUsageLogUpdate{
					Status:      &status,
					AccountID:   &accID,
					AccountName: &accName,
					Attempts:    attempts,
					HasAttempts: true,
					Clips:       finalClips,
					HasClips:    true,
					Credits:     &tc,
					DurationMs:  &totalMs,
				})
			}
			if markErr != nil {
				// Return the error so Asynq redelivers; the entry guard finds
				// the persisted clips and repairs MarkTaskSubmitted without
				// re-calling Suno or double-settling quota.
				return markErr
			}
			return nil
		}

		// Record failure and persist attempt trace immediately so failover history is visible.
		lastErrType = et
		lastErrMsg = em
		if failover {
			canRetry = true
			_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
			uc.applyFailure(ctx, acc.ID, route.Operation, verdict)
		}
		if uc.logs != nil {
			accID := acc.ID
			accName := acc.Name
			totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
			_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, SunoUsageLogUpdate{
				AccountID:   &accID,
				AccountName: &accName,
				Attempts:    attempts,
				HasAttempts: true,
				DurationMs:  &totalMs,
			})
		}
		if !failover {
			// A fault of the gateway's own may pass, and nothing has
			// reached Suno: the work is tried again instead of being
			// given up.
			if verdict.retryable {
				return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for the gateway to recover (%s): %s", et, trimErr(em)))
			}
			// Client / moderation 4xx: terminal, never retry or switch accounts.
			uc.failSubmittedTask(ctx, payload, attempts, acc, et, em, ClipErrStageUpstream)
			return nil
		}
	}

	if canRetry && !payload.DeadlineAt.IsZero() && uc.now().Add(10*time.Second).Before(payload.DeadlineAt) {
		return fmt.Errorf("suno submit transient failure (%s): %s", lastErrType, trimErr(lastErrMsg))
	}
	uc.failSubmittedTask(ctx, payload, attempts, lastAcc, lastErrType, lastErrMsg, ClipErrStageUpstream)
	return nil
}

func (uc *SunoGatewayUsecase) resolveSubmitCandidates(
	ctx context.Context,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
) (candidates []*SunoAccount, errType string, errMsg string, retryable bool) {
	// For a route that only prefers it, the owner of what the request works
	// from is held back until the pool has said who may be scheduled.
	var owner *SunoAccount
	if route.AffinityMode != AffinityNone && route.AffinityType != "" {
		res, err := uc.resources.Get(ctx, route.AffinityType, route.AffinityID)
		if err != nil {
			return nil, UsageErrUpstreamError, err.Error(), true
		}
		if res != nil {
			acc, aerr := uc.accounts.Get(ctx, res.AccountID)
			if aerr != nil && !errors.Is(aerr, ErrSunoAccountNotFound) {
				return nil, UsageErrUpstreamError, aerr.Error(), true
			}
			if acc != nil && acc.Status == SunoAccountStatusActive {
				drv := uc.drivers[acc.AuthType]
				if drv != nil && drv.Supports(route.Capability) {
					if route.AffinityMode == AffinityRequired {
						candidates = []*SunoAccount{acc}
					} else {
						owner = acc
					}
				} else if route.AffinityMode == AffinityRequired {
					return nil, UsageErrNoAccount, "No upstream driver supports this operation", false
				}
			} else if route.AffinityMode == AffinityRequired {
				return nil, UsageErrNoAccount, "Owning upstream account is unavailable", false
			}
		} else if route.AffinityMode == AffinityRequired {
			return nil, UsageErrBadRequest, "Resource not found", false
		}
	}

	if len(candidates) == 0 || route.AffinityMode == AffinityPreferred {
		all, err := uc.accounts.List(ctx)
		if err != nil {
			return nil, UsageErrUpstreamError, err.Error(), true
		}
		pool := uc.selectCandidates(ctx, all, groupID, route, uc.now())
		if len(candidates) == 0 {
			candidates = ownerFirst(pool, owner)
		} else {
			candidates = append(candidates, pool...)
		}
		if len(candidates) == 0 {
			return nil, UsageErrNoAccount, "No eligible upstream Suno account available", true
		}
		if len(candidates) > uc.tuning.FailoverAttempts {
			candidates = candidates[:uc.tuning.FailoverAttempts]
		}
	}
	return candidates, "", "", false
}

func (uc *SunoGatewayUsecase) failSubmittedTask(
	ctx context.Context,
	payload SunoSubmitClipPayload,
	attempts []SunoUsageAttempt,
	lastAcc *SunoAccount,
	errType, errMsg, errStage string,
) {
	if errType == "" {
		errType = UsageErrUpstreamError
	}
	msg := trimErr(errMsg)
	if msg == "" {
		msg = "upstream generation failed"
	}
	if errStage == ClipErrStageSubmitTimeout {
		uc.pipeline.MarkTaskSubmitUnknown(ctx, payload.TaskID, errStage, msg)
	} else {
		uc.pipeline.MarkTaskFailed(ctx, payload.TaskID, errStage, msg)
	}
	if uc.keyRepo != nil {
		if payload.QuotaReserved {
			uc.releaseReservedQuota(ctx, payload.APIKeyID, payload.BillingMode, payload.ReservedCredits)
		} else {
			_ = uc.keyRepo.RecordUsage(ctx, payload.APIKeyID, false, 0, 0, uc.now())
		}
	}
	if uc.logs != nil {
		status := UsageStatusFailed
		zero := 0
		totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
		upd := SunoUsageLogUpdate{
			Status:       &status,
			ErrorType:    &errType,
			ErrorMessage: &msg,
			Attempts:     attempts,
			HasAttempts:  true,
			Credits:      &zero,
			DurationMs:   &totalMs,
		}
		if lastAcc != nil {
			id := lastAcc.ID
			name := lastAcc.Name
			upd.AccountID = &id
			upd.AccountName = &name
		}
		_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, upd)
	}
}

// extractV0StemsResult parses structured stem entries returned by the driver's
// handleCreateStems so GET /v0/tasks/{id} can render V0StemGroupResponse.
func extractV0StemsResult(route SunoGatewayRoute, body []byte) *SunoTaskStemsResult {
	if !strings.EqualFold(strings.TrimSpace(route.Operation), "stems") || len(body) == 0 {
		return nil
	}
	var parsed struct {
		SourceAudioID string `json:"source_audio_id"`
		Mode          string `json:"mode"`
		Stems         []struct {
			Name    string `json:"name"`
			AudioID string `json:"audio_id"`
			Take    int    `json:"take"`
		} `json:"stems"`
	}
	if json.Unmarshal(body, &parsed) != nil || len(parsed.Stems) == 0 {
		return nil
	}
	res := &SunoTaskStemsResult{
		SourceAudioID: firstNonEmpty(strings.TrimSpace(parsed.SourceAudioID), strings.TrimSpace(route.AffinityID)),
		Mode:          firstNonEmpty(strings.TrimSpace(parsed.Mode), strings.TrimSpace(route.StemMode), "two"),
		StemName:      strings.TrimSpace(route.StemName),
		Entries:       make([]SunoTaskStemEntry, 0, len(parsed.Stems)),
	}
	for _, s := range parsed.Stems {
		id := strings.TrimSpace(s.AudioID)
		if id == "" {
			continue
		}
		take := s.Take
		if take <= 0 {
			take = 1
		}
		res.Entries = append(res.Entries, SunoTaskStemEntry{
			AudioID: id,
			Name:    firstNonEmpty(strings.TrimSpace(s.Name), "stem"),
			Take:    take,
		})
	}
	if len(res.Entries) == 0 {
		return nil
	}
	return res
}

// enqueueAsyncMIDI persists a suno_tasks record + running usage log, enqueues
// TaskSunoMIDI pinned to the source clip's owning account, and returns a
// task_id receipt immediately (< 50ms).
func (uc *SunoGatewayUsecase) enqueueAsyncMIDI(
	ctx context.Context,
	reqID string,
	started time.Time,
	key *SunoAPIKey,
	acc *SunoAccount,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
	reservedCredits int64,
) (*SunoGatewayResponse, bool) {
	taskID := uuid.New()
	accID := acc.ID
	if err := uc.pipeline.CreateTask(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  key.ID,
		AccountID: &accID,
		Operation: "midi",
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		log.Error("suno gateway persist pending midi task failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue MIDI transcription"), false
	}

	uc.recordLog(ctx, &SunoUsageLog{
		ID:          reqID,
		TaskID:      taskID.String(),
		At:          started,
		KeyID:       key.ID,
		KeyName:     key.Name,
		AccountID:   &accID,
		AccountName: acc.Name,
		Operation:   "midi",
		Endpoint:    req.Method + " " + req.Path,
		Status:      UsageStatusRunning,
		DurationMs:  uc.now().Sub(started).Milliseconds(),
		ClientIP:    req.ClientIP,
		UserAgent:   req.UserAgent,
	})

	payload := SunoMIDIPayload{
		RequestID:       reqID,
		TaskID:          taskID,
		ClipID:          strings.TrimSpace(route.AffinityID),
		AccountID:       acc.ID,
		APIKeyID:        key.ID,
		APIKeyName:      key.Name,
		StartedAt:       started,
		Attempt:         1,
		DeadlineAt:      started.Add(uc.tuning.SubmitTimeout),
		ReservedCredits: reservedCredits,
		BillingMode:     key.BillingMode,
		QuotaReserved:   true,
	}
	if err := uc.pipeline.EnqueueMIDI(ctx, payload, 0); err != nil {
		log.Error("suno gateway enqueue midi failed", "request_id", reqID, "task_id", taskID, "err", err)
		uc.pipeline.MarkTaskFailed(ctx, taskID, ClipErrStageUpstream, "failed to enqueue MIDI transcription")
		failed := UsageStatusFailed
		errType := UsageErrUpstreamError
		errMsg := "failed to enqueue MIDI transcription"
		_ = uc.logs.UpdateByRequestID(ctx, reqID, SunoUsageLogUpdate{
			Status:       &failed,
			ErrorType:    &errType,
			ErrorMessage: &errMsg,
		})
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue MIDI transcription"), false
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
		CreditsUsed: 0,
	}, true
}

// ProcessMIDI executes TaskSunoMIDI in the background worker: polls Suno's MIDI
// transcription endpoint on the source clip's owning account with stepped
// backoff until complete, failed, or past DeadlineAt.
func (uc *SunoGatewayUsecase) ProcessMIDI(ctx context.Context, payload SunoMIDIPayload) error {
	if uc == nil || uc.pipeline == nil || payload.TaskID == uuid.Nil {
		return nil
	}
	task, err := uc.pipeline.GetTask(ctx, payload.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		return nil
	}

	if !payload.DeadlineAt.IsZero() && uc.now().After(payload.DeadlineAt) {
		uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrUpstreamError, "MIDI transcription timed out")
		return nil
	}

	acc, err := uc.accounts.Get(ctx, payload.AccountID)
	if errors.Is(err, ErrSunoAccountNotFound) || acc == nil {
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, "Owning upstream account no longer exists")
		return nil
	}
	if err != nil {
		return err
	}
	if acc.Status != SunoAccountStatusActive {
		if uc.requeueMIDI(ctx, payload, uc.tuning.SubmitRetryInterval) {
			return nil
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrNoAccount, "Owning upstream account remained unavailable")
		return nil
	}

	drv := uc.drivers[acc.AuthType]
	midiDrv, ok := drv.(SunoMIDIDriver)
	if !ok {
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, "Upstream driver does not support MIDI transcription")
		return nil
	}

	token, refreshedAcc, terr := uc.tokens.AccessToken(ctx, acc.ID)
	if terr != nil {
		if uc.requeueMIDI(ctx, payload, midiPollDelay(payload.Attempt)) {
			return nil
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrNetwork, terr.Error())
		return nil
	}
	if refreshedAcc != nil {
		acc = refreshedAcc
	}
	var proxyURL *url.URL
	if uc.proxies != nil {
		p, perr := uc.proxies.ResolveProxyURL(ctx, acc.ProxyID)
		if perr != nil {
			if uc.requeueMIDI(ctx, payload, midiPollDelay(payload.Attempt)) {
				return nil
			}
			uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrNetwork, perr.Error())
			return nil
		}
		proxyURL = p
	}

	res, merr := midiDrv.TranscribeMIDI(ctx, SunoUpstreamRequest{
		Account:     acc,
		AccessToken: token,
		ProxyURL:    proxyURL,
	}, payload.ClipID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if merr != nil {
		st := SunoUpstreamStatus(merr)
		if st == 0 || st == http.StatusTooManyRequests || st >= 500 || st == http.StatusUnauthorized {
			if st == http.StatusUnauthorized {
				_, _, _ = uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
			}
			if uc.requeueMIDI(ctx, payload, midiPollDelay(payload.Attempt)) {
				return nil
			}
			uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrUpstreamError, merr.Error())
			return nil
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrBadRequest, merr.Error())
		return nil
	}
	if res == nil {
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "MIDI transcription returned empty response")
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(res.Status)) {
	case "ok", "complete":
		credits := EstimateClipCredits("midi", "")
		accID := acc.ID
		if _, _, uerr := uc.pipeline.UpdateTaskStatus(ctx, payload.TaskID, SunoTaskUpdate{
			Status:      ClipUpstreamComplete,
			AccountID:   &accID,
			CreditsUsed: &credits,
			Result: &SunoTaskResult{
				MIDI: &SunoTaskMIDIResult{
					ClipID:      payload.ClipID,
					ObjectKey:   res.ObjectKey,
					Instruments: res.Instruments,
				},
			},
		}); uerr != nil {
			return uerr
		}
		uc.recordSuccess(ctx, acc.ID)
		if uc.keyRepo != nil {
			if payload.QuotaReserved {
				uc.settleReservedQuota(ctx, payload.APIKeyID, payload.BillingMode, payload.ReservedCredits, 0, int64(credits))
			} else {
				_ = uc.keyRepo.RecordUsage(ctx, payload.APIKeyID, true, 0, int64(credits), uc.now())
			}
		}
		if uc.logs != nil && payload.RequestID != "" {
			status := UsageStatusSuccess
			durMs := uc.now().Sub(payload.StartedAt).Milliseconds()
			_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, SunoUsageLogUpdate{
				Status:     &status,
				Credits:    &credits,
				DurationMs: &durMs,
			})
		}
		return nil
	case "failed", "error":
		msg := firstNonEmpty(strings.TrimSpace(res.Message), "MIDI transcription failed")
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, msg)
		return nil
	default:
		// Still processing: move task from submitted -> queued and schedule next poll.
		if task.Status == ClipUpstreamSubmitted {
			_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, payload.TaskID, SunoTaskUpdate{Status: ClipUpstreamQueued})
		}
		if uc.requeueMIDI(ctx, payload, midiPollDelay(payload.Attempt)) {
			return nil
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrUpstreamError, "MIDI transcription timed out")
		return nil
	}
}

// AbandonMIDI closes a MIDI task when Asynq exhausts all retries on an
// unexpected error so the task never stays stuck and reserved quota is returned.
func (uc *SunoGatewayUsecase) AbandonMIDI(ctx context.Context, payload SunoMIDIPayload, cause error) {
	if uc == nil || uc.pipeline == nil || payload.TaskID == uuid.Nil {
		return
	}
	msg := "MIDI transcription failed after retries"
	if cause != nil && strings.TrimSpace(cause.Error()) != "" {
		msg = cause.Error()
	}
	uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrUpstreamError, msg)
}

func (uc *SunoGatewayUsecase) requeueMIDI(ctx context.Context, payload SunoMIDIPayload, delay time.Duration) bool {
	if uc.pipeline == nil || payload.DeadlineAt.IsZero() || uc.now().Add(delay).After(payload.DeadlineAt) {
		return false
	}
	next := payload
	next.Attempt++
	return uc.pipeline.EnqueueMIDI(ctx, next, delay) == nil
}

func (uc *SunoGatewayUsecase) failMIDITask(ctx context.Context, payload SunoMIDIPayload, taskStatus, errStage, errType, errMsg string) {
	msg := trimErr(errMsg)
	if msg == "" {
		msg = "MIDI transcription failed"
	}
	zero := 0
	_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, payload.TaskID, SunoTaskUpdate{
		Status:       taskStatus,
		ErrorStage:   &errStage,
		ErrorMessage: &msg,
		CreditsUsed:  &zero,
	})
	if uc.keyRepo != nil {
		if payload.QuotaReserved {
			uc.releaseReservedQuota(ctx, payload.APIKeyID, payload.BillingMode, payload.ReservedCredits)
		} else {
			_ = uc.keyRepo.RecordUsage(ctx, payload.APIKeyID, false, 0, 0, uc.now())
		}
	}
	if uc.logs != nil && payload.RequestID != "" {
		status := UsageStatusFailed
		durMs := uc.now().Sub(payload.StartedAt).Milliseconds()
		_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, SunoUsageLogUpdate{
			Status:       &status,
			ErrorType:    &errType,
			ErrorMessage: &msg,
			Credits:      &zero,
			DurationMs:   &durMs,
		})
	}
}

func midiPollDelay(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 3 * time.Second
	case attempt == 2:
		return 5 * time.Second
	case attempt == 3:
		return 8 * time.Second
	default:
		return 10 * time.Second
	}
}

const (
	sunoTestPollInterval    = 3 * time.Second
	sunoTestStreamMaxWindow = 5 * time.Minute
)

// sunoBindAttempts is how often the bookkeeping that follows an accepted
// generation is tried before its clip is given up as unknown.
const sunoBindAttempts = 3

// retryTimes calls op until it answers or attempts are spent, waiting a
// little longer before each one.
func retryTimes(ctx context.Context, attempts int, op func() error) error {
	var err error
	for i := 0; i < attempts; i++ {
		if err = op(); err == nil {
			return nil
		}
		if i == attempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(i+1) * 500 * time.Millisecond):
		}
	}
	return err
}

// waitForSubmit puts a submission back that has not reached Suno, because no
// account could take it or because the gateway's own captcha solver or
// storage was down, and has it tried again until the deadline. Past the
// deadline the error is left to Asynq's retries, and the delivery that
// follows closes the submission as timed out.
func (uc *SunoGatewayUsecase) waitForSubmit(ctx context.Context, payload SunoSubmitClipPayload, cause error) error {
	if payload.DeadlineAt.IsZero() || uc.now().Add(uc.tuning.SubmitRetryInterval).After(payload.DeadlineAt) {
		return cause
	}
	next := payload
	next.Attempt++
	if err := uc.pipeline.EnqueueSubmit(ctx, next, uc.tuning.SubmitRetryInterval); err != nil {
		return cause
	}
	return nil
}

// AbandonSubmission closes a submission whose task the worker has given up
// retrying: the task is marked failed/unknown, the key's reservation is given
// back and the request's log is closed.
func (uc *SunoGatewayUsecase) AbandonSubmission(ctx context.Context, payload SunoSubmitClipPayload, cause error) {
	if uc == nil || uc.pipeline == nil || payload.TaskID == uuid.Nil {
		return
	}
	// The submission went through after all: a task accepted by Suno, or
	// already closed, is left as it is.
	if task, err := uc.pipeline.GetTask(ctx, payload.TaskID); err == nil &&
		(task.IsTerminal() || task.IsSubmitted()) {
		return
	}
	if existingClips, err := uc.pipeline.ListClipsByTaskID(ctx, payload.TaskID); err == nil && len(existingClips) > 0 {
		sumCredits := 0
		for _, c := range existingClips {
			if c != nil {
				sumCredits += c.CreditsUsed
			}
		}
		_, _ = uc.pipeline.MarkTaskSubmitted(ctx, payload.TaskID, existingClips[0].AccountID, sumCredits)
		return
	}
	var attempts []SunoUsageAttempt
	if uc.logs != nil {
		if existing, lerr := uc.logs.GetByRequestID(ctx, payload.RequestID); lerr == nil && existing != nil {
			attempts = append(attempts, existing.Attempts...)
		}
	}
	msg := "the worker stopped retrying the submission"
	if cause != nil && strings.TrimSpace(cause.Error()) != "" {
		msg = cause.Error()
	}
	uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrUpstreamError, msg, ClipErrStageSubmitTimeout)
}

// StreamAccountTestGenerate executes a live end-to-end generation test against
// one specific account, streaming stage progress over SSE and persisting a full
// audit trail in suno_usage_logs.
func (uc *SunoGatewayUsecase) StreamAccountTestGenerate(
	ctx context.Context,
	accountID uuid.UUID,
	in SunoAccountTestGenerateInput,
	clientIP, userAgent string,
	emit func(SunoAccountTestEvent) error,
) error {
	p, err := Require(ctx, PermAccountUpdate)
	if err != nil {
		return err
	}
	acc, err := uc.accounts.Get(ctx, accountID)
	if err != nil {
		return err
	}
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapAudio) {
		return ErrSunoUnsupportedAuthType
	}

	payload := V0CreateAudioRequest{}
	if s := strings.TrimSpace(in.Description); s != "" {
		payload.Description = &s
	}
	if s := strings.TrimSpace(in.Model); s != "" {
		payload.Model = &s
	}
	if s := strings.TrimSpace(in.Title); s != "" {
		payload.Title = &s
	}
	if s := strings.TrimSpace(in.Style); s != "" {
		payload.Style = &s
	}
	if s := strings.TrimSpace(in.NegativeStyle); s != "" {
		payload.NegativeStyle = &s
	}
	if s := strings.TrimSpace(in.Lyrics); s != "" {
		payload.Lyrics = &s
	}
	if s := strings.TrimSpace(in.VocalGender); s != "" {
		payload.VocalGender = &s
	}
	if in.Weirdness != nil || in.StyleWeight != nil {
		if in.Weirdness != nil && (*in.Weirdness < 0 || *in.Weirdness > 1) {
			return Invalid("weirdness must be between 0 and 1")
		}
		if in.StyleWeight != nil && (*in.StyleWeight < 0 || *in.StyleWeight > 1) {
			return Invalid("style_weight must be between 0 and 1")
		}
		payload.Controls = &V0AudioControls{
			Weirdness:      in.Weirdness,
			StyleInfluence: in.StyleWeight,
		}
	}
	if in.Instrumental {
		t := true
		payload.Instrumental = &t
	}
	if payload.Description == nil && payload.Style == nil && payload.Lyrics == nil {
		return Invalid("description, style, or lyrics is required")
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	reqID := uuid.NewString()
	started := uc.now()
	accID := acc.ID
	keyLabel := "Admin Test"
	if p != nil && p.User != nil && strings.TrimSpace(p.User.Email) != "" {
		keyLabel = "Admin Test (" + p.User.Email + ")"
	}
	uc.recordLog(ctx, &SunoUsageLog{
		ID:            reqID,
		At:            started,
		KeyID:         uuid.Nil,
		KeyName:       keyLabel,
		Operation:     "test_generate",
		Model:         strings.TrimSpace(in.Model),
		Endpoint:      "POST /api/admin/suno/accounts/" + accountID.String() + "/test-generate/stream",
		Status:        UsageStatusRunning,
		AccountID:     &accID,
		AccountName:   acc.Name,
		RequestParams: extractUsageRequestParams(rawBody),
		ClientIP:      clientIP,
		UserAgent:     userAgent,
	})

	finalStatus := UsageStatusFailed
	finalErrType := ""
	finalErrMsg := ""
	var finalClips []SunoUsageClip
	var attempts []SunoUsageAttempt
	finalCredits := 0

	defer func() {
		if uc.logs == nil {
			return
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		totalMs := uc.now().Sub(started).Milliseconds()
		upd := SunoUsageLogUpdate{
			Status:       &finalStatus,
			ErrorType:    &finalErrType,
			ErrorMessage: &finalErrMsg,
			Attempts:     attempts,
			HasAttempts:  true,
			Clips:        finalClips,
			HasClips:     true,
			Credits:      &finalCredits,
			DurationMs:   &totalMs,
		}
		if len(finalClips) > 0 {
			tid := finalClips[0].ID
			upd.TaskID = &tid
		}
		_ = uc.logs.UpdateByRequestID(saveCtx, reqID, upd)
	}()

	send := func(ev SunoAccountTestEvent) error {
		ev.ElapsedMs = uc.now().Sub(started).Milliseconds()
		ev.RequestID = reqID
		return emit(ev)
	}

	if err := send(SunoAccountTestEvent{
		Stage:   "auth",
		Message: "Refreshing session & resolving proxy",
	}); err != nil {
		finalErrType = UsageErrNetwork
		finalErrMsg = "client disconnected"
		return err
	}

	obsCtx := WithDriverStageObserver(ctx, func(stage, message string) {
		_ = send(SunoAccountTestEvent{Stage: stage, Message: message})
	})

	attemptStart := uc.now()
	resp, statusCode, verdict := uc.executeAttempt(obsCtx, drv, acc, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		Body:        rawBody,
	})
	errType, errMsg := verdict.errType, verdict.msg
	durMs := uc.now().Sub(attemptStart).Milliseconds()
	var httpStatusPtr *int
	if statusCode > 0 {
		sc := statusCode
		httpStatusPtr = &sc
	}
	outcome := UsageStatusSuccess
	if errType != "" {
		outcome = errType
	}
	attempts = append(attempts, SunoUsageAttempt{
		N:           1,
		AccountID:   acc.ID.String(),
		AccountName: acc.Name,
		Outcome:     outcome,
		HTTPStatus:  httpStatusPtr,
		DurationMs:  durMs,
		Error:       trimErr(errMsg),
	})

	if errType != "" || resp == nil {
		if ctx.Err() != nil {
			finalErrType = UsageErrNetwork
			finalErrMsg = "cancelled by operator"
			return nil
		}
		msg := trimErr(errMsg)
		if msg == "" {
			msg = "upstream generation failed"
		}
		finalErrType = errType
		finalErrMsg = msg
		_ = send(SunoAccountTestEvent{
			Stage:   "error",
			Message: msg,
			Error:   msg,
		})
		return nil
	}

	var parsed V0SubmissionResponse
	if err := json.Unmarshal(resp.Body, &parsed); err != nil || (parsed.ID == "" && len(parsed.ClipIDs) == 0) {
		finalErrType = UsageErrUpstreamError
		finalErrMsg = "invalid submission response from upstream"
		_ = send(SunoAccountTestEvent{
			Stage:   "error",
			Message: finalErrMsg,
			Error:   finalErrMsg,
		})
		return nil
	}

	clipIDs := parsed.ClipIDs
	if len(clipIDs) == 0 && parsed.ID != "" {
		clipIDs = []string{parsed.ID}
	}
	initStatus := parsed.Status
	if initStatus == "" {
		initStatus = ClipUpstreamSubmitted
	}
	clipStates := make([]SunoAccountTestClipResult, len(clipIDs))
	finalClips = make([]SunoUsageClip, len(clipIDs))
	for i, id := range clipIDs {
		clipStates[i] = SunoAccountTestClipResult{ID: id, Status: initStatus}
		finalClips[i] = SunoUsageClip{ID: id, Status: initStatus}
	}

	cloneClips := func() []SunoAccountTestClipResult {
		out := make([]SunoAccountTestClipResult, len(clipStates))
		copy(out, clipStates)
		return out
	}

	if err := send(SunoAccountTestEvent{
		Stage:   "polling",
		Message: fmt.Sprintf("Submitted %d clip(s) to Suno, waiting for audio", len(clipIDs)),
		Clips:   cloneClips(),
	}); err != nil {
		finalErrType = UsageErrNetwork
		finalErrMsg = "client disconnected"
		return err
	}

	deadline := started.Add(sunoTestStreamMaxWindow)
	ticker := time.NewTicker(sunoTestPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			finalErrType = UsageErrNetwork
			finalErrMsg = "cancelled by operator"
			return nil
		case <-ticker.C:
		}
		if uc.now().After(deadline) {
			finalErrType = UsageErrUpstreamError
			finalErrMsg = "test timed out waiting for clip completion"
			_ = send(SunoAccountTestEvent{
				Stage:   "error",
				Message: finalErrMsg,
				Clips:   cloneClips(),
				Error:   finalErrMsg,
			})
			return nil
		}

		allTerminal := true
		completedCount := 0
		var firstErr string
		for i, id := range clipIDs {
			if clipStates[i].Status == ClipUpstreamComplete {
				completedCount++
				continue
			}
			if clipStates[i].Status == ClipUpstreamError {
				if firstErr == "" && clipStates[i].Error != "" {
					firstErr = clipStates[i].Error
				}
				continue
			}

			clipRes, cerr := uc.GetAccountTestClip(ctx, accountID, id)
			if cerr != nil {
				if ctx.Err() != nil {
					finalErrType = UsageErrNetwork
					finalErrMsg = "cancelled by operator"
					return nil
				}
				allTerminal = false
				continue
			}
			clipStates[i] = *clipRes

			var durSec *int
			if clipRes.Duration != nil {
				d := int(*clipRes.Duration)
				durSec = &d
			}
			finalClips[i] = SunoUsageClip{
				ID:          id,
				Title:       clipRes.Title,
				DurationSec: durSec,
				Status:      clipRes.Status,
			}

			switch clipRes.Status {
			case ClipUpstreamComplete:
				if uc.pipeline != nil && clipRes.UpstreamAudioURL != "" && clipStates[i].AudioURL == "" {
					if audioURL, ierr := uc.pipeline.IngestTestAudio(ctx, accountID, id, clipRes.UpstreamAudioURL); ierr == nil && audioURL != "" {
						clipStates[i].AudioURL = audioURL
					} else if ierr != nil {
						log.Warn("suno test audio ingest failed", "clip_id", id, "err", ierr)
					}
				}
				completedCount++
			case ClipUpstreamError:
				if firstErr == "" {
					firstErr = strings.TrimSpace(clipRes.Error)
				}
			default:
				allTerminal = false
			}
		}

		if allTerminal {
			if completedCount > 0 {
				finalStatus = UsageStatusSuccess
				finalCredits = completedCount * 5
				_ = send(SunoAccountTestEvent{
					Stage:   "complete",
					Message: fmt.Sprintf("Completed %d/%d clip(s)", completedCount, len(clipIDs)),
					Clips:   cloneClips(),
				})
				return nil
			}
			msg := firstErr
			if msg == "" {
				msg = "upstream generation failed"
			}
			finalErrType = UsageErrGenerationFailed
			finalErrMsg = msg
			_ = send(SunoAccountTestEvent{
				Stage:   "error",
				Message: msg,
				Clips:   cloneClips(),
				Error:   msg,
			})
			return nil
		}

		if err := send(SunoAccountTestEvent{
			Stage:   "polling",
			Message: fmt.Sprintf("Generating (%d/%d ready)", completedCount, len(clipIDs)),
			Clips:   cloneClips(),
		}); err != nil {
			finalErrType = UsageErrNetwork
			finalErrMsg = "client disconnected"
			return err
		}
	}
}
