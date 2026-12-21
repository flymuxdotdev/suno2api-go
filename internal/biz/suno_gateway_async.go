package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// maxSubmitGatewayFailures caps consecutive gateway-local requeues
// (storage_error, storage_unavailable, captcha_solve_failed, transient file
// lookup errors) so persistent misconfigurations fail fast with the real cause
// instead of looping until SubmitTimeout.
const maxSubmitGatewayFailures = 3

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

	// A generation with a voice may wait for one of its copies to come back
	// or be rebuilt, longer than a submission otherwise waits for an account.
	t := uc.currentTuning(ctx)
	submitWait := t.SubmitTimeout
	if route.AffinityType == SunoResourceVoice && t.VoiceWaitTimeout > submitWait {
		submitWait = t.VoiceWaitTimeout
	}
	submitDeadline := started.Add(submitWait)

	taskID := uuid.New()
	if err := uc.pipeline.CreateTask(ctx, &SunoTask{
		ID:               taskID,
		SubmitDeadlineAt: &submitDeadline,
		RequestID:        reqID,
		APIKeyID:         key.ID,
		Operation:        route.Operation,
		Model:            route.Model,
		Status:           ClipUpstreamSubmitted,
	}); err != nil {
		log.Error("suno gateway persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue generation"), false
	}

	uc.recordLog(ctx, &SunoUsageLog{
		ID:             reqID,
		TaskID:         taskID.String(),
		At:             started,
		KeyID:          key.ID,
		KeyName:        key.Name,
		Operation:      route.Operation,
		Model:          route.Model,
		RequestedModel: route.RequestedModel,
		Endpoint:       req.logEndpoint(),
		Status:         UsageStatusRunning,
		RequestParams:  extractUsageRequestParams(req.Body),
		DurationMs:     uc.now().Sub(started).Milliseconds(),
		ClientIP:       req.ClientIP,
		UserAgent:      req.UserAgent,
	})

	payload := SunoSubmitClipPayload{
		RequestID:   reqID,
		TaskID:      taskID,
		APIKeyID:    key.ID,
		APIKeyName:  key.Name,
		GroupID:     key.GroupID,
		Route:       route,
		Method:      req.Method,
		Path:        req.Path,
		RawQuery:    req.RawQuery,
		ContentType: req.ContentType,
		Body:        req.Body,
		StartedAt:   started,
		Attempt:     1,
		DeadlineAt:  submitDeadline,
	}
	if err := uc.pipeline.EnqueueSubmit(ctx, payload, 0); err != nil {
		log.Error("suno gateway enqueue submit failed", "request_id", reqID, "task_id", taskID, "err", err)
		_, _ = uc.pipeline.MarkTaskFailed(ctx, taskID, ClipErrStageUpstream, "failed to enqueue submission")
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
	}, true
}

// sunoSubmittedOrphanGrace is how long a task that was marked submitted
// (account_id set) may legitimately have zero persisted clips while the
// winning worker finishes persisting them before a redelivery treats it as
// crashed and finalizes it as submit_unknown.
const sunoSubmittedOrphanGrace = 30 * time.Second

// SubmitClip executes TaskSunoSubmitClip in the background Asynq worker:
// selects accounts, solves CAPTCHA, submits to Suno, records every failover
// attempt into suno_usage_logs, persists the real Suno clip IDs under the
// task, and enqueues TaskSunoPollClip for each clip.
func (uc *SunoGatewayUsecase) SubmitClip(ctx context.Context, payload SunoSubmitClipPayload) error {
	if uc.pipeline == nil || payload.TaskID == uuid.Nil {
		return nil
	}

	// Idempotency guard: if the task is missing or already terminal, skip.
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
	existingClips, cerr := uc.pipeline.ListClipsByTaskID(ctx, payload.TaskID)
	if cerr != nil {
		return cerr
	}
	now := uc.now()
	if task.IsSubmitted() {
		if len(existingClips) > 0 {
			return nil
		}
		// Task was marked submitted (account_id set) but has zero persisted clips.
		// After the grace window (or past deadline), treat it as a crash between
		// MarkTaskSubmitted and PersistSubmitted and finalize as submit_unknown.
		pastGrace := !task.UpdatedAt.IsZero() && now.Sub(task.UpdatedAt) >= sunoSubmittedOrphanGrace
		pastDeadline := !payload.DeadlineAt.IsZero() && now.After(payload.DeadlineAt)
		if pastGrace || pastDeadline {
			sctx, cancel := settleCtx(ctx)
			defer cancel()
			msg := "Suno accepted the generation, but no clips were recorded"
			applied, merr := uc.pipeline.MarkTaskSubmitUnknown(sctx, payload.TaskID, ClipErrStageSubmitUnknown, msg)
			if merr != nil {
				return merr
			}
			if applied {
				uc.recordKeyUsage(sctx, payload.APIKeyID, false, 0)
				uc.closeUsageLogFailed(sctx, payload.RequestID, payload.StartedAt, nil, nil, UsageErrUpstreamError, ClipErrStageSubmitUnknown+": "+msg)
			}
		}
		return nil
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

	if !payload.DeadlineAt.IsZero() && now.After(payload.DeadlineAt) {
		msg := "submission timed out before upstream accepted the task"
		if payload.Route.AffinityType == SunoResourceVoice && uc.voices != nil {
			// Say what the voice was waiting for.
			req := SunoGatewayRequest{Body: payload.Body, Route: &payload.Route}
			if _, _, why, waiting := uc.voices.SubmitCandidates(ctx, payload.GroupID, payload.Route.AffinityID, &req); waiting && why != "" {
				msg = "submission timed out waiting for the voice: " + why
			}
		}
		uc.failSubmittedTask(ctx, payload, nil, nil, UsageErrUpstreamError, msg, ClipErrStageSubmitTimeout)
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
		Route:       &route,
	}

	// An upload reads its file from storage: a file deleted since the
	// request ends the task, the client's doing, before any account. A
	// transient DB/storage error during lookup is retried rather than
	// permanently failing the task.
	if route.Operation == SunoOperationUpload {
		handled, waiting, retryErr := uc.prepareUpload(ctx, payload, &req, attempts)
		if handled {
			return nil
		}
		if waiting {
			requeued, rerr := uc.waitForUploadFile(ctx, payload)
			if rerr != nil {
				return rerr
			}
			if requeued {
				return nil
			}
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, RemoteFetchTimeout+": the link could not be downloaded in time", ClipErrStageFile)
			return nil
		}
		if retryErr != nil {
			payload.GatewayFailures++
			if payload.GatewayFailures >= maxSubmitGatewayFailures {
				uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrUpstreamError, retryErr.Error(), ClipErrStageFile)
				return nil
			}
			return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit could not resolve upload file: %w", retryErr))
		}
	}

	// A voice_id names a gateway voice, not an upstream resource: the
	// voice usecase knows which account implements it now, and starts a
	// rebuild when that account can no longer be used.
	var (
		candidates      []*SunoAccount
		needsMigration  bool
		excludedOwnerID uuid.UUID
		errType, errMsg string
		retryable       bool
	)
	// The key's group may have been told to refuse the model since the
	// request was queued: that is final, and not a wait for an account.
	if gerr := uc.checkGroupModel(ctx, payload.GroupID, route); gerr != nil {
		if errors.Is(gerr, errModelNotAllowed) {
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest,
				"The API key's group does not allow model "+route.RequiredModel, ClipErrStageUpstream)
			return nil
		}
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit could not read the key's group: %w", gerr))
	}
	if uc.voices != nil && route.AffinityType == SunoResourceVoice {
		candidates, errType, errMsg, retryable = uc.voices.SubmitCandidates(ctx, payload.GroupID, route.AffinityID, &req)
	} else {
		res := uc.resolveRouteCandidates(ctx, payload.GroupID, route, false)
		candidates, errType, errMsg, retryable = res.Candidates, res.ErrType, res.ErrMsg, res.Retryable
		needsMigration = res.NeedsMigration
		excludedOwnerID = res.ExcludedOwnerID
	}
	if !needsMigration && len(candidates) == 0 {
		if retryable {
			return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for eligible account: %s", errMsg))
		}
		uc.failSubmittedTask(ctx, payload, attempts, nil, errType, errMsg, ClipErrStageUpstream)
		return nil
	}

	onAttempt := func(acc *SunoAccount, curAttempts []SunoUsageAttempt) {
		if uc.logs != nil {
			accID := acc.ID
			accName := acc.Name
			totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
			_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, SunoUsageLogUpdate{
				AccountID:   &accID,
				AccountName: &accName,
				Attempts:    curAttempts,
				HasAttempts: true,
				DurationMs:  &totalMs,
			})
		}
	}

	var run failoverResult[*SunoUpstreamResponse]
	if needsMigration {
		run = uc.executeMigratedRequest(ctx, payload.APIKeyID, payload.GroupID, route, req, excludedOwnerID, attempts, onAttempt)
	} else {
		run = runWithFailover(ctx, uc, candidates, route, attempts, onAttempt, func(ctx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
			drv := uc.drivers[acc.AuthType]
			return uc.executeAttempt(ctx, drv, acc, req)
		})
		// If an owner-bound migratable route (stems) hit 403 planLacksFeature on
		// the original owner, transparently migrate to an eligible paid account.
		if !run.Succeeded && isMigratableClipRoute(route) && run.LastErr != nil && run.LastErr.Effect == EffectBlockOperation {
			excludeID := uuid.Nil
			if run.Account != nil {
				excludeID = run.Account.ID
			}
			if uc.HasPaidMigrationCandidate(ctx, payload.GroupID, route, excludeID) {
				run = uc.executeMigratedRequest(ctx, payload.APIKeyID, payload.GroupID, route, req, excludeID, run.Attempts, onAttempt)
			}
		}
	}
	attempts = run.Attempts

	// Check acceptance BEFORE ctx.Err() so an already-accepted Suno
	// generation is never discarded if the worker context expires right
	// as Forward returns.
	if run.Succeeded && run.Value != nil {
		acc := run.Account
		resp := run.Value
		sctx, cancel := settleCtx(ctx)
		defer cancel()

		_, upstreamClips := extractV0ResourcesAndClips(route, resp.Body)
		if len(upstreamClips) == 0 {
			log.Error("suno submit returned empty clip list", "request_id", payload.RequestID, "task_id", payload.TaskID)
			uc.finishSubmitUnknown(sctx, payload, acc, attempts, "Suno accepted the generation, but returned no clip IDs")
			return nil
		}
		credits := estimateCredits(route, resp.Body, len(upstreamClips))
		baseCredits := credits / len(upstreamClips)
		remCredits := credits % len(upstreamClips)

		// Mark the task submitted BEFORE persisting individual clips so that
		// once MarkSubmitted succeeds, any crash or duplicate delivery
		// immediately sees applied=false or task.IsSubmitted() and never
		// writes duplicate clips, key stats, or usage logs.
		var markApplied bool
		markErr := retryTimes(sctx, sunoBindAttempts, func() error {
			applied, err := uc.pipeline.MarkTaskSubmitted(sctx, payload.TaskID, acc.ID, credits)
			if err != nil {
				return err
			}
			markApplied = applied
			return nil
		})
		if markErr == nil && !markApplied {
			log.Warn("suno submit duplicate delivery skipped; task already submitted or terminal",
				"request_id", payload.RequestID, "task_id", payload.TaskID)
			return nil
		}
		if markErr != nil {
			log.Warn("suno submit mark task submitted failed; continuing to persist clips", "task_id", payload.TaskID, "err", markErr)
		}
		if route.AffinityType == SunoResourceVoice && uc.voices != nil {
			uc.voices.TouchVoice(sctx, route.AffinityID)
		}

		uc.recordSuccess(sctx, acc.ID)

		effectiveModel := EffectiveAccountDisplayModel(acc, route.Model, route.RequiredModel)
		clipOperation := route.Operation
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
			// Persist clips first (without yet enqueueing polls) so we can
			// write the initial clips list into suno_usage_logs before any
			// poll worker can progress them.
			if terr := retryTimes(sctx, sunoBindAttempts, func() error {
				return uc.pipeline.PersistSubmitted(sctx, &SunoClip{
					ClipID:         upID,
					TaskID:         &taskID,
					AccountID:      acc.ID,
					APIKeyID:       payload.APIKeyID,
					RequestID:      payload.RequestID,
					Operation:      clipOperation,
					UpstreamStatus: ClipUpstreamSubmitted,
					MediaStatus:    ClipMediaPending,
					Title:          upClip.Title,
					Model:          effectiveModel,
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
			clientMsg := "Suno accepted the generation, but the gateway could not record its clips"
			adminMsg := clientMsg
			if lastTrackErr != nil {
				adminMsg += ": " + lastTrackErr.Error()
			}
			log.Error("suno submit could not record any clips", "request_id", payload.RequestID, "task_id", payload.TaskID, "err", lastTrackErr)
			applied, merr := uc.pipeline.MarkTaskSubmitUnknown(sctx, payload.TaskID, ClipErrStageSubmitUnknown, clientMsg)
			if merr != nil {
				return merr
			}
			if applied {
				uc.recordKeyUsage(sctx, payload.APIKeyID, false, 0)
				uc.closeUsageLogFailed(sctx, payload.RequestID, payload.StartedAt, acc, attempts, UsageErrUpstreamError, ClipErrStageSubmitUnknown+": "+adminMsg)
			}
			return nil
		}
		if markErr == nil && (trackedCredits != credits || (effectiveModel != "" && effectiveModel != route.Model)) {
			taskUpd := SunoTaskUpdate{}
			if trackedCredits != credits {
				tc := trackedCredits
				taskUpd.CreditsUsed = &tc
			}
			if effectiveModel != "" && effectiveModel != route.Model {
				em := effectiveModel
				taskUpd.Model = &em
			}
			_, _, _ = uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, taskUpd)
		}
		if stemsRes := extractV0StemsResult(route, resp.Body); stemsRes != nil {
			_, _, _ = uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, SunoTaskUpdate{
				Result: &SunoTaskResult{Stems: stemsRes},
			})
		}
		if len(resources) > 0 && uc.resources != nil {
			_ = uc.resources.UpsertMany(sctx, resources)
		}
		uc.recordKeyUsage(sctx, payload.APIKeyID, true, int64(trackedCount))

		// Keep suno_usage_logs.Status as UsageStatusRunning here so
		// UsageStatusOnceEveryClipEnded settles it truthfully once all
		// clips reach their final state. Write initial clips BEFORE
		// enqueueing polls so no poll update can be overwritten.
		if uc.logs != nil {
			accID := acc.ID
			accName := acc.Name
			totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
			tc := trackedCredits
			logUpd := SunoUsageLogUpdate{
				AccountID:   &accID,
				AccountName: &accName,
				Attempts:    attempts,
				HasAttempts: true,
				Clips:       finalClips,
				HasClips:    true,
				Credits:     &tc,
				DurationMs:  &totalMs,
			}
			if effectiveModel != "" && effectiveModel != route.Model {
				em := effectiveModel
				logUpd.Model = &em
			}
			_ = uc.logs.UpdateByRequestID(sctx, payload.RequestID, logUpd)
		}
		for _, fc := range finalClips {
			if perr := uc.pipeline.EnqueueInitialPoll(sctx, fc.ID); perr != nil {
				log.Warn("suno submit enqueue initial poll failed; sweep will recover", "task_id", payload.TaskID, "clip_id", fc.ID, "err", perr)
			}
		}
		if markErr != nil {
			// Return the error so Asynq redelivers; the entry guard finds
			// the persisted clips and repairs MarkTaskSubmitted without
			// re-calling Suno or counting the call twice.
			return markErr
		}
		return nil
	}

	// A cancelled task that was NOT accepted is tried again when redelivered.
	// One that Suno already charged for in this round is settled now, even
	// cancelled: a redelivery would submit (and charge) it again.
	if ctx.Err() != nil && !run.SawChargedFailure {
		return ctx.Err()
	}

	var lastErrType, lastErrMsg string
	if run.LastErr != nil {
		lastErrType = run.LastErr.ErrType
		lastErrMsg = run.LastErr.Message
	}
	if run.SawSubmitUnknown {
		// Suno took this request on some account without an answer the
		// gateway could track. Whatever later attempts said, a song may
		// still be on its way: the truthful end is unknown, not failed.
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		uc.finishSubmitUnknown(sctx, payload, run.Account, attempts,
			"Suno accepted the generation, but its answer could not be used")
		return nil
	}
	if run.LastErr != nil && run.LastErr.Action == ActionRequeue && !run.SawChargedFailure {
		payload.GatewayFailures++
		if payload.GatewayFailures >= maxSubmitGatewayFailures {
			uc.failSubmittedTask(ctx, payload, attempts, run.Account, lastErrType, lastErrMsg, ClipErrStageUpstream)
			return nil
		}
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for the gateway to recover (%s): %s", lastErrType, trimErr(lastErrMsg)))
	}
	payload.GatewayFailures = 0
	// Suno refused the model on the voice's account, which is now blocked
	// for it: the next try resolves the voice again and moves it to an
	// account that serves the model.
	if route.AffinityType == SunoResourceVoice && run.LastErr != nil && run.LastErr.Effect == EffectBlockModel &&
		!run.SawChargedFailure && !payload.DeadlineAt.IsZero() {
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for the voice to move (%s): %s", lastErrType, trimErr(lastErrMsg)))
	}
	payload.AccountFailures += run.AccountFailures
	failoverLimit := uc.currentTuning(ctx).FailoverAttempts
	if failoverLimit <= 0 {
		failoverLimit = DefaultSunoTuning().FailoverAttempts
	}
	if run.AnyRetryable && !run.SawChargedFailure && !payload.DeadlineAt.IsZero() && payload.AccountFailures < failoverLimit {
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit transient failure (%s): %s", lastErrType, trimErr(lastErrMsg)))
	}
	errStage := ClipErrStageUpstream
	if run.LastErr != nil && run.LastErr.UpstreamCode == "file_not_found" {
		errStage = ClipErrStageFile
	}
	uc.failSubmittedTask(ctx, payload, attempts, run.Account, lastErrType, lastErrMsg, errStage)
	return nil
}

// finishSubmitUnknown ends a task Suno accepted without an answer the gateway
// could track as unknown/submit_unknown. It never hands an error back to
// Asynq: the task is still unsubmitted, so a redelivery would submit (and
// charge) it again. When the write keeps failing, the sweep's
// giveUpUnrecordedTask ends the task after the submission deadline.
func (uc *SunoGatewayUsecase) finishSubmitUnknown(sctx context.Context, payload SunoSubmitClipPayload, acc *SunoAccount, attempts []SunoUsageAttempt, msg string) {
	var applied bool
	err := retryTimes(sctx, sunoBindAttempts, func() error {
		ok, merr := uc.pipeline.MarkUnsubmittedTaskUnknown(sctx, payload.TaskID, ClipErrStageSubmitUnknown, msg)
		applied = ok
		return merr
	})
	if err != nil {
		log.Error("suno submit could not record submit_unknown; the sweep will end the task",
			"request_id", payload.RequestID, "task_id", payload.TaskID, "err", err)
		return
	}
	if !applied {
		return
	}
	uc.recordKeyUsage(sctx, payload.APIKeyID, false, 0)
	uc.closeUsageLogFailed(sctx, payload.RequestID, payload.StartedAt, acc, attempts, UsageErrUpstreamError, ClipErrStageSubmitUnknown+": "+msg)
}

func (uc *SunoGatewayUsecase) failSubmittedTask(
	ctx context.Context,
	payload SunoSubmitClipPayload,
	attempts []SunoUsageAttempt,
	lastAcc *SunoAccount,
	errType, errMsg, errStage string,
) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()

	if errType == "" {
		errType = UsageErrUpstreamError
	}
	rawMsg := trimErr(errMsg)
	if rawMsg == "" {
		rawMsg = "upstream generation failed"
	}
	var (
		applied bool
		err     error
	)
	if errStage == ClipErrStageSubmitTimeout {
		applied, err = uc.pipeline.MarkUnsubmittedTaskUnknown(sctx, payload.TaskID, errStage, rawMsg)
	} else {
		applied, err = uc.pipeline.MarkTaskFailed(sctx, payload.TaskID, errStage, rawMsg)
	}
	if err != nil {
		log.Warn("suno submit mark task failed error", "task_id", payload.TaskID, "request_id", payload.RequestID, "err", err)
		return
	}
	if !applied {
		return
	}
	uc.recordKeyUsage(sctx, payload.APIKeyID, false, 0)
	uc.closeUsageLogFailed(sctx, payload.RequestID, payload.StartedAt, lastAcc, attempts, errType, rawMsg)
}

func (uc *SunoGatewayUsecase) closeUsageLogFailed(
	ctx context.Context,
	requestID string,
	startedAt time.Time,
	lastAcc *SunoAccount,
	attempts []SunoUsageAttempt,
	errType, errMsg string,
) {
	if uc.logs == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	status := UsageStatusFailed
	msg := trimErr(errMsg)
	zero := 0
	totalMs := uc.now().Sub(startedAt).Milliseconds()
	upd := SunoUsageLogUpdate{
		Status:       &status,
		ErrorType:    &errType,
		ErrorMessage: &msg,
		Credits:      &zero,
		DurationMs:   &totalMs,
	}
	if attempts != nil {
		upd.Attempts = attempts
		upd.HasAttempts = true
	}
	if lastAcc != nil {
		id := lastAcc.ID
		name := lastAcc.Name
		upd.AccountID = &id
		upd.AccountName = &name
	}
	_ = uc.logs.UpdateByRequestID(ctx, requestID, upd)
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
) (*SunoGatewayResponse, bool) {
	taskID := uuid.New()
	var (
		accIDPtr *uuid.UUID
		accID    uuid.UUID
		accName  string
	)
	if acc != nil {
		id := acc.ID
		accIDPtr = &id
		accID = acc.ID
		accName = acc.Name
	}
	if err := uc.pipeline.CreateTask(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  key.ID,
		AccountID: accIDPtr,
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
		AccountID:   accIDPtr,
		AccountName: accName,
		Operation:   "midi",
		Endpoint:    req.logEndpoint(),
		Status:      UsageStatusRunning,
		DurationMs:  uc.now().Sub(started).Milliseconds(),
		ClientIP:    req.ClientIP,
		UserAgent:   req.UserAgent,
	})

	payload := SunoMIDIPayload{
		RequestID:  reqID,
		TaskID:     taskID,
		ClipID:     strings.TrimSpace(route.AffinityID),
		AccountID:  accID,
		GroupID:    key.GroupID,
		APIKeyID:   key.ID,
		APIKeyName: key.Name,
		StartedAt:  started,
		Attempt:    1,
		DeadlineAt: started.Add(uc.currentTuning(ctx).SubmitTimeout),
	}
	if err := uc.pipeline.EnqueueMIDI(ctx, payload, 0); err != nil {
		log.Error("suno gateway enqueue midi failed", "request_id", reqID, "task_id", taskID, "err", err)
		stage := ClipErrStageUpstream
		errMsg := "failed to enqueue MIDI transcription"
		zero := 0
		_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, taskID, SunoTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &errMsg,
			CreditsUsed:  &zero,
		})
		failed := UsageStatusFailed
		errType := UsageErrUpstreamError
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

	midiRoute := SunoGatewayRoute{
		Operation:        "midi",
		Capability:       SunoCapAudio,
		AffinityMode:     AffinityRequired,
		AffinityType:     SunoResourceClip,
		AffinityID:       payload.ClipID,
		RequiresPaidPlan: true,
	}

	// Check whether the pinned account needs cross-account migration (deleted,
	// disabled, free, or blocked for MIDI) before calling TranscribeMIDI.
	var (
		acc         *SunoAccount
		needMigrate bool
		excludeID   uuid.UUID
	)
	if payload.AccountID == uuid.Nil {
		needMigrate = true
	} else {
		var aerr error
		acc, aerr = uc.accounts.Get(ctx, payload.AccountID)
		if errors.Is(aerr, ErrSunoAccountNotFound) || acc == nil {
			needMigrate = true
		} else if aerr != nil {
			return aerr
		} else {
			// Enforce group isolation: if the clip's owner moved to another
			// group, refuse permanently rather than migrating across groups.
			if payload.GroupID != nil && (acc.GroupID == nil || *acc.GroupID != *payload.GroupID) {
				uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount,
					"The resource belongs to an upstream account outside this API key's group")
				return nil
			}
			usable, _ := uc.ownerState(ctx, acc, payload.GroupID, midiRoute)
			if !usable {
				if uc.HasPaidMigrationCandidate(ctx, payload.GroupID, midiRoute, acc.ID) {
					needMigrate = true
					excludeID = acc.ID
				} else if acc.Status != SunoAccountStatusActive {
					if again, qerr := uc.requeueMIDI(ctx, payload, uc.currentTuning(ctx).SubmitRetryInterval); again {
						return nil
					} else if qerr != nil {
						return qerr
					}
					uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrNoAccount, "Owning upstream account remained unavailable")
					return nil
				} else {
					uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, "Owning upstream account cannot run MIDI transcription")
					return nil
				}
			}
		}
	}

	if needMigrate {
		return uc.processMIDIWithMigration(ctx, task, payload, midiRoute, excludeID)
	}

	targetClipID := firstNonEmpty(strings.TrimSpace(payload.TargetClip), strings.TrimSpace(payload.ClipID))
	res, merr := uc.transcribeMIDIOnce(ctx, acc, targetClipID)
	if merr == nil && res != nil {
		return uc.settleMIDIResult(ctx, task, payload, acc, targetClipID, res)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if merr != nil {
		fe := classifySunoError(merr)
		if fe != nil {
			if fe.StatusCode == http.StatusUnauthorized {
				_, _, _ = uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
			}
			if fe.ShouldFailover() {
				if fe.CountsAgainstAccount() && uc.accounts != nil {
					_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
				}
				uc.applyAccountEffect(ctx, acc, midiRoute, fe)
			}
			// Transparently migrate on 403 planLacksFeature for the original clip owner.
			if fe.Effect == EffectBlockOperation && strings.TrimSpace(payload.TargetClip) == "" &&
				uc.HasPaidMigrationCandidate(ctx, payload.GroupID, midiRoute, acc.ID) {
				return uc.processMIDIWithMigration(ctx, task, payload, midiRoute, acc.ID)
			}
			if fe.RetryableLater || fe.Action == ActionRequeue || fe.StatusCode == http.StatusUnauthorized {
				if again, qerr := uc.requeueMIDI(ctx, payload, midiPollDelay(payload.Attempt)); again {
					return nil
				} else if qerr != nil {
					return qerr
				}
				errType := fe.ErrType
				if errType == "" {
					errType = UsageErrUpstreamError
				}
				uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, errType, merr.Error())
				return nil
			}
			errType := fe.ErrType
			if errType == "" {
				errType = UsageErrBadRequest
			}
			uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, errType, merr.Error())
			return nil
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrBadRequest, merr.Error())
		return nil
	}
	uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, "MIDI transcription returned empty response")
	return nil
}

func (uc *SunoGatewayUsecase) transcribeMIDIOnce(ctx context.Context, acc *SunoAccount, clipID string) (*SunoMIDITranscriptionResult, error) {
	drv := uc.drivers[acc.AuthType]
	midiDrv, ok := drv.(SunoMIDIDriver)
	if !ok {
		return nil, &SunoUpstreamError{StatusCode: http.StatusServiceUnavailable, Message: "Upstream driver does not support MIDI transcription"}
	}
	token, refreshedAcc, terr := uc.tokens.AccessToken(ctx, acc.ID)
	if terr != nil {
		return nil, terr
	}
	if refreshedAcc != nil {
		acc = refreshedAcc
	}
	var proxyChain ProxyChain
	if uc.proxies != nil {
		p, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			return nil, perr
		}
		proxyChain = p
	}
	return midiDrv.TranscribeMIDI(ctx, SunoUpstreamRequest{
		Account:     acc,
		AccessToken: token,
		ProxyChain:  proxyChain,
	}, clipID)
}

func (uc *SunoGatewayUsecase) settleMIDIResult(
	ctx context.Context,
	task *SunoTask,
	payload SunoMIDIPayload,
	acc *SunoAccount,
	targetClipID string,
	res *SunoMIDITranscriptionResult,
) error {
	statusLower := strings.ToLower(strings.TrimSpace(res.Status))
	switch statusLower {
	case "ok", "complete":
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		credits := EstimateClipCredits("midi", "")
		accID := acc.ID
		_, applied, uerr := uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, SunoTaskUpdate{
			Status:      ClipUpstreamComplete,
			AccountID:   &accID,
			CreditsUsed: &credits,
			Result: &SunoTaskResult{
				MIDI: &SunoTaskMIDIResult{
					ClipID:         payload.ClipID,
					ObjectKey:      res.ObjectKey,
					NotesObjectKey: res.NotesObjectKey,
					Instruments:    res.Instruments,
				},
			},
		})
		if uerr != nil {
			return uerr
		}
		if !applied {
			return nil
		}
		uc.recordSuccess(sctx, acc.ID)
		uc.recordKeyUsage(sctx, payload.APIKeyID, true, 0)
		if uc.logs != nil && payload.RequestID != "" {
			status := UsageStatusSuccess
			durMs := uc.now().Sub(payload.StartedAt).Milliseconds()
			accName := acc.Name
			_ = uc.logs.UpdateByRequestID(sctx, payload.RequestID, SunoUsageLogUpdate{
				AccountID:   &accID,
				AccountName: &accName,
				Status:      &status,
				Credits:     &credits,
				DurationMs:  &durMs,
			})
		}
		return nil
	case "failed", "error":
		msg := firstNonEmpty(strings.TrimSpace(res.Message), "MIDI transcription failed")
		uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrUpstreamError, msg)
		return nil
	default:
		// Still processing: pin payload to the migrated account & clip for subsequent polls.
		nextPayload := payload
		nextPayload.AccountID = acc.ID
		if targetClipID != "" && targetClipID != payload.ClipID {
			nextPayload.TargetClip = targetClipID
		}
		if task.Status == ClipUpstreamSubmitted {
			accID := acc.ID
			_, _, _ = uc.pipeline.UpdateTaskStatus(ctx, payload.TaskID, SunoTaskUpdate{
				Status:    ClipUpstreamQueued,
				AccountID: &accID,
			})
		}
		if again, qerr := uc.requeueMIDI(ctx, nextPayload, midiPollDelay(payload.Attempt)); again {
			return nil
		} else if qerr != nil {
			return qerr
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrUpstreamError, "MIDI transcription timed out")
		return nil
	}
}

func (uc *SunoGatewayUsecase) processMIDIWithMigration(
	ctx context.Context,
	task *SunoTask,
	payload SunoMIDIPayload,
	midiRoute SunoGatewayRoute,
	excludeID uuid.UUID,
) error {
	var (
		gotAcc    *SunoAccount
		gotClipID string
		gotRes    *SunoMIDITranscriptionResult
	)
	target, lastFE, lastErr := uc.RunWithClipMigration(
		ctx,
		payload.ClipID,
		payload.APIKeyID,
		payload.GroupID,
		midiRoute,
		excludeID,
		func(ctx context.Context, candAcc *SunoAccount, candClipID string) (bool, bool, *SunoFailoverError, error) {
			res, merr := uc.transcribeMIDIOnce(ctx, candAcc, candClipID)
			if merr == nil && res != nil {
				st := strings.ToLower(strings.TrimSpace(res.Status))
				if st == "failed" || st == "error" {
					msg := firstNonEmpty(strings.TrimSpace(res.Message), "MIDI transcription failed")
					fe := &SunoFailoverError{
						Stage:      StageUpstream,
						Scope:      ScopeRequest,
						Action:     ActionStop,
						StatusCode: http.StatusUnprocessableEntity,
						ErrType:    UsageErrUpstreamError,
						Message:    msg,
					}
					return false, true, fe, nil
				}
				gotAcc = candAcc
				gotClipID = candClipID
				gotRes = res
				return true, false, nil, nil
			}
			if merr != nil {
				fe := classifySunoError(merr)
				return false, isUploadedClipRejected(fe, merr), fe, merr
			}
			return false, false, nil, errors.New("MIDI transcription returned empty response")
		},
	)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if target != nil && gotAcc != nil && gotRes != nil {
		return uc.settleMIDIResult(ctx, task, payload, gotAcc, gotClipID, gotRes)
	}
	errType := UsageErrNoAccount
	errMsg := "No eligible paid upstream account available for MIDI transcription"
	if lastFE != nil {
		if lastFE.ErrType != "" {
			errType = lastFE.ErrType
		}
		if lastFE.Message != "" {
			errMsg = lastFE.Message
		}
	} else if lastErr != nil {
		errType = UsageErrUpstreamError
		errMsg = lastErr.Error()
	}
	uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, errType, errMsg)
	return nil
}

// AbandonMIDI closes a MIDI task when Asynq exhausts all retries on an
// unexpected error so the task never stays stuck.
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

// requeueMIDI puts in the next attempt. again is false when the deadline
// leaves no room for one, which is the caller's to give up on; an attempt
// that could not be queued is an error, for this delivery to be retried,
// never a timeout.
func (uc *SunoGatewayUsecase) requeueMIDI(ctx context.Context, payload SunoMIDIPayload, delay time.Duration) (again bool, err error) {
	if uc.pipeline == nil || payload.DeadlineAt.IsZero() || uc.now().Add(delay).After(payload.DeadlineAt) {
		return false, nil
	}
	next := payload
	next.Attempt++
	if err := uc.pipeline.EnqueueMIDI(ctx, next, delay); err != nil {
		return false, fmt.Errorf("suno midi: queue the next attempt: %w", err)
	}
	return true, nil
}

func (uc *SunoGatewayUsecase) failMIDITask(ctx context.Context, payload SunoMIDIPayload, taskStatus, errStage, errType, errMsg string) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()

	rawMsg := trimErr(errMsg)
	if rawMsg == "" {
		rawMsg = "MIDI transcription failed"
	}
	clientMsg := sanitizeClientError(rawMsg, "MIDI transcription failed")
	zero := 0
	_, applied, err := uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, SunoTaskUpdate{
		Status:       taskStatus,
		ErrorStage:   &errStage,
		ErrorMessage: &clientMsg,
		CreditsUsed:  &zero,
	})
	if err != nil {
		log.Warn("suno midi mark task failed error", "task_id", payload.TaskID, "request_id", payload.RequestID, "err", err)
		return
	}
	if !applied {
		return
	}
	uc.recordKeyUsage(sctx, payload.APIKeyID, false, 0)
	if uc.logs != nil && payload.RequestID != "" {
		status := UsageStatusFailed
		durMs := uc.now().Sub(payload.StartedAt).Milliseconds()
		_ = uc.logs.UpdateByRequestID(sctx, payload.RequestID, SunoUsageLogUpdate{
			Status:       &status,
			ErrorType:    &errType,
			ErrorMessage: &rawMsg,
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
func (uc *SunoGatewayUsecase) waitForUploadFile(ctx context.Context, payload SunoSubmitClipPayload) (bool, error) {
	waitStep := uploadFileRequeueDelay
	if retry := uc.currentTuning(ctx).SubmitRetryInterval; retry > 0 && retry < waitStep {
		waitStep = retry
	}
	if payload.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(payload.DeadlineAt) {
		return false, nil
	}
	next := payload
	next.Attempt++
	if err := uc.pipeline.EnqueueSubmit(ctx, next, waitStep); err != nil {
		return false, err
	}
	return true, nil
}

func (uc *SunoGatewayUsecase) waitForSubmit(ctx context.Context, payload SunoSubmitClipPayload, cause error) error {
	waitStep := uc.currentTuning(ctx).SubmitRetryInterval
	if payload.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(payload.DeadlineAt) {
		return cause
	}
	next := payload
	next.Attempt++
	if err := uc.pipeline.EnqueueSubmit(ctx, next, waitStep); err != nil {
		return cause
	}
	return nil
}

// AbandonSubmission closes a submission whose task the worker has given up
// retrying: the task is marked failed/unknown, the key counts a failed call
// and the request's log is closed.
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
	testModel := strings.TrimSpace(in.Model)
	resp, statusCode, fe := uc.executeAttempt(obsCtx, drv, acc, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		Body:        rawBody,
		Route: &SunoGatewayRoute{
			Operation:     "test_generate",
			Capability:    SunoCapAudio,
			Model:         testModel,
			RequiredModel: StudioModelFor(testModel),
		},
	})
	var errType, errMsg string
	if fe != nil {
		errType, errMsg = fe.ErrType, fe.Message
	}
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
