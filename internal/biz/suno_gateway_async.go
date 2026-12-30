package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	// sunoSlotWaitMinDelay / sunoSlotWaitMaxDelay bound the short jittered
	// requeue interval when all eligible accounts are at max concurrency.
	sunoSlotWaitMinDelay = 3 * time.Second
	sunoSlotWaitMaxDelay = 5 * time.Second
	// sunoSlotWaitEntryBuffer keeps the Redis wait-queue ZSET entry alive across
	// consecutive requeues while ensuring crashed tasks expire promptly.
	sunoSlotWaitEntryBuffer = 35 * time.Second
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
	var created bool
	errJob := withJobTransaction(ctx, uc.pipeline.queue, func(ctx context.Context) error {
		if err := uc.pipeline.CreateTask(ctx, &SunoTask{
			ID:               taskID,
			SubmitDeadlineAt: &submitDeadline,
			RequestID:        reqID,
			APIKeyID:         key.ID,
			Operation:        route.Operation,
			Model:            route.Model,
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

		return uc.pipeline.EnqueueSubmit(ctx, payload, 0)
	})
	if err := errJob; err != nil {
		if !created {
			log.Error("suno gateway persist pending task failed", "request_id", reqID, "task_id", taskID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue generation"), false
		}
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

	// Fence overlapping deliveries of the same taskID across workers/replicas
	// BEFORE reading durable task state or checking deadlines so a delayed
	// duplicate cannot act on a stale unsubmitted snapshot or close a task
	// that the legitimate owner is still submitting.
	claimHeld := false
	claimToken := uuid.NewString()
	claimTTL := max(uc.currentTuning(ctx).SubmitAttemptTimeout+60*time.Second, 3*time.Minute)
	claimed, clErr := uc.state.AcquireTaskSubmitClaim(ctx, payload.TaskID, claimToken, claimTTL)
	if clErr != nil {
		log.Warn("suno acquire task submit claim failed; proceeding fail-open", "task_id", payload.TaskID, "err", clErr)
	} else if !claimed {
		// Another worker is actively submitting this task right now.
		// Requeue shortly if deadline allows; if not, simply return nil
		// so the live owner (or sweep recovery) settles the task cleanly.
		_, rerr := uc.requeueBusySubmitClaim(ctx, payload)
		return rerr
	} else {
		claimHeld = true
		defer func() {
			if !claimHeld {
				return
			}
			claimHeld = false
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if rerr := uc.state.ReleaseTaskSubmitClaim(rctx, payload.TaskID, claimToken); rerr != nil {
				log.Warn("suno release task submit claim failed", "task_id", payload.TaskID, "err", rerr)
			}
		}()
	}

	// Idempotency guard (checked INSIDE the submit claim): if the task is
	// missing, terminal, or already submitted/persisted, skip immediately.
	task, err := uc.pipeline.GetTask(ctx, payload.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		uc.leaveSubmitWaitQueues(ctx, payload)
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		uc.leaveSubmitWaitQueues(ctx, payload)
		return nil
	}
	existingClips, cerr := uc.pipeline.ListClipsByTaskID(ctx, payload.TaskID)
	if cerr != nil {
		return cerr
	}
	now := uc.now()
	if task.IsSubmitted() {
		uc.leaveSubmitWaitQueues(ctx, payload)
		if len(existingClips) > 0 || strings.TrimSpace(task.UpstreamTaskID) != "" {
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
		uc.leaveSubmitWaitQueues(ctx, payload)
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
		uc.failSubmittedTask(ctx, payload, nil, nil, UsageErrUpstreamError, msg, ClipErrStageSubmitTimeout, SunoCodePoolUnavailable)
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
		Method:         payload.Method,
		Path:           payload.Path,
		RawQuery:       payload.RawQuery,
		ContentType:    payload.ContentType,
		Body:           payload.Body,
		Route:          &route,
		IdempotencyKey: payload.TaskID.String(),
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
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, RemoteFetchTimeout+": the link could not be downloaded in time", ClipErrStageFile, RemoteFetchTimeout)
			return nil
		}
		if retryErr != nil {
			payload.GatewayFailures++
			if payload.GatewayFailures >= maxSubmitGatewayFailures {
				uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrUpstreamError, retryErr.Error(), ClipErrStageFile, "storage_unavailable")
				return nil
			}
			return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit could not resolve upload file: %w", retryErr))
		}
	}

	// A voice_id names a gateway voice, not an upstream resource: the
	// voice usecase knows which account implements it now, and starts a
	// rebuild when that account can no longer be used.
	var (
		candidates       []*SunoAccount
		preferredOwnerID *uuid.UUID
		needsMigration   bool
		excludedOwnerID  uuid.UUID
		errType, errMsg  string
		errCode          string
		retryable        bool
	)
	if route.Operation == "generate" && route.AffinityType != SunoResourceMIDIUpload {
		if mid := extractMIDIUploadID(req.Body); mid != "" {
			if _, status, code, msg := uc.authorizeMIDIUploadAccess(ctx, payload.GroupID, mid); status != 0 {
				if status == http.StatusInternalServerError {
					return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit could not verify midi_upload_id access"))
				}
				errType := UsageErrBadRequest
				if status == http.StatusForbidden {
					errType = UsageErrNoAccount
				}
				uc.failSubmittedTask(ctx, payload, attempts, nil, errType, msg, ClipErrStageUpstream, code)
				return nil
			}
		}
	}
	if uc.voices != nil && route.AffinityType == SunoResourceVoice {
		candidates, errType, errMsg, retryable = uc.voices.SubmitCandidates(ctx, payload.GroupID, route.AffinityID, &req)
		if !retryable && len(candidates) == 0 {
			errCode = "voice_unavailable"
			if errType == UsageErrBadRequest && strings.Contains(errMsg, "is not supported by any available account") {
				errCode = SunoCodeModelNotSupported
			} else if strings.Contains(strings.ToLower(errMsg), "not found") {
				errCode = "not_found"
			}
		}
	} else {
		res := uc.resolveRouteCandidates(ctx, payload.GroupID, route, false)
		candidates, preferredOwnerID, errType, errMsg, retryable = res.Candidates, res.PreferredOwnerID, res.ErrType, res.ErrMsg, res.Retryable
		errCode = res.Code
		needsMigration = res.NeedsMigration
		excludedOwnerID = res.ExcludedOwnerID
	}
	if !needsMigration && len(candidates) == 0 {
		if retryable {
			return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for eligible account: %s", errMsg))
		}
		uc.failSubmittedTask(ctx, payload, attempts, nil, errType, errMsg, ClipErrStageUpstream, errCode)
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

	preSkippedFull := 0
	var run failoverResult[*SunoUpstreamResponse]
	if needsMigration {
		run = uc.executeMigratedRequest(ctx, payload.APIKeyID, payload.GroupID, route, req, excludedOwnerID, attempts, onAttempt)
	} else {
		usesSlot := !route.FreeCredits
		slotTTL := AccountSlotTTL(uc.currentTuning(ctx))
		runCandidates := candidates
		if usesSlot {
			runCandidates, preSkippedFull = uc.filterAndOrderCandidatesByLoad(ctx, payload.GroupID, preferredOwnerID, candidates)
			if len(runCandidates) == 0 && preSkippedFull > 0 {
				requeued, werr := uc.waitForSlot(ctx, payload, route, candidates)
				if werr != nil {
					return werr
				}
				if requeued {
					return nil
				}
				uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrNoAccount,
					"submission timed out waiting for an available account concurrency slot", ClipErrStageSubmitTimeout, SunoCodePoolUnavailable)
				return nil
			}
		}

		deps := uc.failoverDeps()
		if claimHeld {
			deps.checkClaim = func(cctx context.Context) bool {
				ok, rerr := uc.state.RefreshTaskSubmitClaim(cctx, payload.TaskID, claimToken, claimTTL)
				if rerr != nil {
					// Fail open on transient Redis error; only abort when ownership was definitively lost.
					log.Warn("suno refresh task submit claim failed", "task_id", payload.TaskID, "err", rerr)
					return true
				}
				if !ok {
					log.Warn("suno submit lost task claim ownership; aborting duplicate attempt", "task_id", payload.TaskID)
					claimHeld = false
					return false
				}
				return true
			}
		}
		if usesSlot {
			slotID := payload.TaskID.String()
			deps.acquireSlot = func(actx context.Context, acc *SunoAccount) (slotAcquireStatus, func()) {
				// Re-read live account state & cap BEFORE acquiring the slot so a
				// just-lowered max_concurrency, concurrent 429 cooldown, group move,
				// model restriction, or disable is enforced immediately while
				// preserving required-owner out-of-credits exceptions.
				maxConc := acc.MaxConcurrency
				if uc.accounts != nil {
					fresh, ferr := uc.accounts.Get(actx, acc.ID)
					if ferr != nil || fresh == nil {
						return slotUnavailable, nil
					}
					if route.AffinityMode == AffinityRequired {
						usable, permanent := uc.ownerState(actx, fresh, payload.GroupID, route)
						if !usable || permanent != "" {
							return slotUnavailable, nil
						}
					} else {
						if fresh.Status != SunoAccountStatusActive ||
							(payload.GroupID != nil && (fresh.GroupID == nil || *fresh.GroupID != *payload.GroupID)) ||
							(fresh.CooldownUntil != nil && fresh.CooldownUntil.After(uc.now()) &&
								(!route.FreeCredits || !isCreditsOnlyCooldown(fresh))) {
							return slotUnavailable, nil
						}
						if _, allowed := ResolveAccountModel(fresh, route.Model, route.RequiredModel); !allowed {
							return slotUnavailable, nil
						}
					}
					maxConc = fresh.MaxConcurrency
				}
				acquired, aerr := uc.state.AcquireAccountSlot(actx, acc.ID, maxConc, slotID, slotTTL)
				if aerr != nil {
					// Fail open on transient Redis error so generations are not blocked.
					log.Warn("suno acquire account slot failed; proceeding fail-open", "account_id", acc.ID, "task_id", payload.TaskID, "err", aerr)
					uc.leaveSubmitWaitQueues(actx, payload)
					return slotAcquired, func() {}
				}
				if !acquired {
					return slotFull, nil
				}
				releaseFn := func() {
					rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					if rerr := uc.state.ReleaseAccountSlot(rctx, acc.ID, slotID); rerr != nil {
						log.Warn("suno release account slot failed", "account_id", acc.ID, "task_id", payload.TaskID, "err", rerr)
					}
				}
				// Clear wait markers immediately upon admission so the task is never
				// counted as both active and queued while submitting upstream.
				uc.leaveSubmitWaitQueues(actx, payload)
				return slotAcquired, releaseFn
			}
		}

		run = executeFailover(ctx, deps, runCandidates, route, attempts, onAttempt, func(ctx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
			drv := uc.drivers[acc.AuthType]
			return uc.executeAttempt(ctx, drv, acc, req)
		})
		if run.FenceError != nil {
			return run.FenceError
		}
		// If an owner-bound migratable route (stems) hit 403 planLacksFeature on
		// the original owner, transparently migrate to an eligible paid account.
		if !run.Succeeded && !run.ClaimLost && isMigratableClipRoute(route) && run.LastErr != nil && run.LastErr.Effect == EffectBlockOperation {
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

	if run.ClaimLost && !run.Succeeded {
		return nil
	}

	// Check acceptance BEFORE ctx.Err() so an already-accepted Suno
	// generation is never discarded if the worker context expires right
	// as Forward returns.
	if run.Succeeded && run.Value != nil {
		acc := run.Account
		resp := run.Value
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		uc.leaveSubmitWaitQueues(sctx, payload)

		_, upstreamClips := extractV0ResourcesAndClips(route, resp.Body)
		if len(upstreamClips) == 0 && acc.AuthType == SunoAuthTypeV0 {
			if upstreamTaskID := extractV0TaskID(resp.Body); upstreamTaskID != "" {
				remoteMeta := &SunoTaskRemotePollMeta{
					StemMode:      route.StemMode,
					StemName:      route.StemName,
					SourceAudioID: route.AffinityID,
					MaxMode:       route.MaxMode,
					FreeCredits:   route.FreeCredits,
				}
				var markApplied bool
				markErr := retryTimes(sctx, sunoBindAttempts, func() error {
					applied, err := uc.pipeline.MarkTaskSubmittedRemote(sctx, payload.TaskID, acc.ID, upstreamTaskID, 0, remoteMeta)
					if err != nil {
						return err
					}
					markApplied = applied
					return nil
				})
				if markErr == nil && !markApplied {
					log.Warn("suno v0 submit duplicate delivery skipped; task already submitted or terminal",
						"request_id", payload.RequestID, "task_id", payload.TaskID)
					return nil
				}
				if markErr != nil {
					log.Error("suno v0 submit mark remote task failed", "request_id", payload.RequestID, "task_id", payload.TaskID, "upstream_task_id", upstreamTaskID, "err", markErr)
					return markErr
				}
				if route.AffinityType == SunoResourceVoice && uc.voices != nil {
					uc.voices.TouchVoice(sctx, route.AffinityID)
				}
				uc.recordSuccess(sctx, acc.ID)
				effectiveModel := EffectiveAccountDisplayModel(acc, route.Model, route.RequiredModel)
				if effectiveModel != "" && effectiveModel != route.Model {
					em := effectiveModel
					_, _, _ = uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, SunoTaskUpdate{Model: &em})
				}
				if uc.logs != nil {
					accID := acc.ID
					accName := acc.Name
					totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
					logUpd := SunoUsageLogUpdate{
						AccountID:   &accID,
						AccountName: &accName,
						Attempts:    attempts,
						HasAttempts: true,
						DurationMs:  &totalMs,
					}
					if effectiveModel != "" && effectiveModel != route.Model {
						em := effectiveModel
						logUpd.Model = &em
					}
					_ = uc.logs.UpdateByRequestID(sctx, payload.RequestID, logUpd)
				}
				remotePayload := SunoPollRemoteTaskPayload{
					TaskID:         payload.TaskID,
					AccountID:      acc.ID,
					UpstreamTaskID: upstreamTaskID,
					RequestID:      payload.RequestID,
					APIKeyID:       payload.APIKeyID,
					Operation:      route.Operation,
					Model:          effectiveModel,
					StemMode:       route.StemMode,
					StemName:       route.StemName,
					SourceAudioID:  route.AffinityID,
					MaxMode:        route.MaxMode,
					FreeCredits:    route.FreeCredits,
					StartedAt:      payload.StartedAt,
					Attempt:        1,
					DeadlineAt:     uc.now().Add(uc.currentTuning(sctx).PollTimeout),
				}
				if perr := uc.pipeline.EnqueuePollRemoteTask(sctx, remotePayload, sunoPollInitialDelay); perr != nil {
					log.Warn("suno v0 submit enqueue remote task poll failed; sweep will recover",
						"task_id", payload.TaskID, "upstream_task_id", upstreamTaskID, "err", perr)
				}
				return nil
			}
		}
		if len(upstreamClips) == 0 {
			log.Error("suno submit returned empty clip list", "request_id", payload.RequestID, "task_id", payload.TaskID)
			// Keep the concurrency slot held until TTL: Suno returned 2xx and
			// may still be generating even though no clip IDs were returned.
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
		expectedClips := 0
		trackedCredits := 0
		var lastTrackErr error
		for idx, upClip := range upstreamClips {
			upID := strings.TrimSpace(upClip.ID)
			if upID == "" {
				continue
			}
			expectedClips++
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
		if trackedCount < expectedClips || (markErr == nil && (trackedCredits != credits || (effectiveModel != "" && effectiveModel != route.Model))) {
			taskUpd := SunoTaskUpdate{}
			if trackedCredits != credits {
				tc := trackedCredits
				taskUpd.CreditsUsed = &tc
			}
			if effectiveModel != "" && effectiveModel != route.Model {
				em := effectiveModel
				taskUpd.Model = &em
			}
			if trackedCount < expectedClips {
				// Partial clip persistence: durably mark error_stage=submit_unknown
				// BEFORE polling starts (with retries) so observers never release
				// the concurrency lease early when only the persisted subset ends.
				stage := ClipErrStageSubmitUnknown
				taskUpd.ErrorStage = &stage
			}
			_ = retryTimes(sctx, sunoBindAttempts, func() error {
				_, _, uerr := uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, taskUpd)
				return uerr
			})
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
	if ctx.Err() != nil {
		return ctx.Err()
	}

	var lastErrType, lastErrMsg string
	if run.LastErr != nil {
		lastErrType = run.LastErr.ErrType
		lastErrMsg = run.LastErr.Message
	}

	// Gateway-local failures (storage, captcha solver, etc.) ALWAYS consume
	// GatewayFailures and honor maxSubmitGatewayFailures BEFORE considering a
	// 3-5s slot-wait loop so persistent local faults cannot spin until timeout
	// merely because another candidate happened to be full.
	if run.LastErr != nil && run.LastErr.Action == ActionRequeue {
		payload.GatewayFailures++
		if payload.GatewayFailures >= maxSubmitGatewayFailures {
			uc.failSubmittedTask(ctx, payload, attempts, run.Account, lastErrType, lastErrMsg, ClipErrStageUpstream, failoverTaskErrorCode(run))
			return nil
		}
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for the gateway to recover (%s): %s", lastErrType, trimErr(lastErrMsg)))
	}
	payload.GatewayFailures = 0

	// All remaining candidates were full on per-account concurrency slots:
	// queue back into Asynq with a short jittered delay bounded by DeadlineAt.
	if (run.ConcurrencySkipped > 0 || preSkippedFull > 0) &&
		(run.LastErr == nil || run.LastErr.Action != ActionStop) {
		requeued, werr := uc.waitForSlot(ctx, payload, route, candidates)
		if werr != nil {
			return werr
		}
		if requeued {
			return nil
		}
		uc.failSubmittedTask(ctx, payload, attempts, run.Account, UsageErrNoAccount,
			"submission timed out waiting for an available account concurrency slot", ClipErrStageSubmitTimeout, SunoCodePoolUnavailable)
		return nil
	}

	// All candidates became ineligible between initial selection and slot
	// acquisition (e.g. a concurrent 429 cooldown or transient DB error):
	// retry normally rather than permanently failing the task.
	if run.LastErr == nil && run.UnavailableSkipped > 0 {
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for eligible account after live recheck"))
	}

	// Suno refused the model on the voice's account, which is now blocked
	// for it: the next try resolves the voice again and moves it to an
	// account that serves the model.
	if route.AffinityType == SunoResourceVoice && run.LastErr != nil && run.LastErr.Effect == EffectBlockModel &&
		!payload.DeadlineAt.IsZero() {
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit waiting for the voice to move (%s): %s", lastErrType, trimErr(lastErrMsg)))
	}
	if run.AnyRetryable && !payload.DeadlineAt.IsZero() {
		return uc.waitForSubmit(ctx, payload, fmt.Errorf("suno submit transient failure (%s): %s", lastErrType, trimErr(lastErrMsg)))
	}
	errStage := ClipErrStageUpstream
	if run.SawChargedFailure {
		// Preserve ambiguity marker (e.g. preview_unresolved) so sweep slot
		// reconciliation keeps the lease until TTL instead of dropping it.
		errStage = SunoCodePreviewUnresolved
	} else if run.LastErr != nil && run.LastErr.UpstreamCode == "file_not_found" {
		errStage = ClipErrStageFile
	}
	uc.failSubmittedTask(ctx, payload, attempts, run.Account, lastErrType, lastErrMsg, errStage, failoverTaskErrorCode(run))
	return nil
}

// finishSubmitUnknown ends a task Suno accepted without an answer the gateway
// could track as unknown/submit_unknown. It never hands an error back to
// Asynq: the task is still unsubmitted, so a redelivery would submit (and
// charge) it again. When the write keeps failing, the sweep's
// giveUpUnrecordedTask ends the task after the submission deadline.
func (uc *SunoGatewayUsecase) finishSubmitUnknown(sctx context.Context, payload SunoSubmitClipPayload, acc *SunoAccount, attempts []SunoUsageAttempt, msg string) {
	uc.leaveSubmitWaitQueues(sctx, payload)
	var applied bool
	err := retryTimes(sctx, sunoBindAttempts, func() error {
		ok, merr := uc.pipeline.MarkUnsubmittedTaskUnknown(sctx, payload.TaskID, ClipErrStageSubmitUnknown, msg, SunoCodeSubmitUnknown)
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
	errType, errMsg, errStage, errCode string,
) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	uc.leaveSubmitWaitQueues(sctx, payload)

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
		applied, err = uc.pipeline.MarkUnsubmittedTaskUnknown(sctx, payload.TaskID, errStage, rawMsg, errCode)
	} else {
		applied, err = uc.pipeline.MarkTaskFailed(sctx, payload.TaskID, errStage, rawMsg, errCode)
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
	var created bool
	errJob := withJobTransaction(ctx, uc.pipeline.queue, func(ctx context.Context) error {
		if err := uc.pipeline.CreateTask(ctx, &SunoTask{
			ID:        taskID,
			RequestID: reqID,
			APIKeyID:  key.ID,
			AccountID: accIDPtr,
			Operation: "midi",
			Status:    ClipUpstreamSubmitted,
		}); err != nil {
			return err
		}
		created = true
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

		return uc.pipeline.EnqueueMIDI(ctx, payload, 0)
	})
	if err := errJob; err != nil {
		if !created {
			log.Error("suno gateway persist pending midi task failed", "request_id", reqID, "task_id", taskID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue MIDI transcription"), false
		}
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

	// Fence concurrent deliveries of the same MIDI task so a resumed poll
	// safely reuses its own account slot without racing another worker.
	claimToken := uuid.NewString()
	claimTTL := max(uc.currentTuning(ctx).SubmitAttemptTimeout+60*time.Second, 3*time.Minute)
	claimed, clErr := uc.state.AcquireTaskSubmitClaim(ctx, payload.TaskID, claimToken, claimTTL)
	if clErr != nil {
		log.Warn("suno midi acquire task claim failed; proceeding fail-open", "task_id", payload.TaskID, "err", clErr)
	} else if !claimed {
		_, qerr := uc.requeueMIDI(ctx, payload, sunoSlotWaitMinDelay)
		return qerr
	} else {
		defer func() {
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = uc.state.ReleaseTaskSubmitClaim(rctx, payload.TaskID, claimToken)
		}()
	}

	task, err := uc.pipeline.GetTask(ctx, payload.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		if payload.AccountID != uuid.Nil {
			_ = uc.state.LeaveAccountWait(ctx, payload.AccountID, payload.TaskID.String())
			_ = uc.state.ReleaseAccountSlot(ctx, payload.AccountID, payload.TaskID.String())
		}
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		if payload.AccountID != uuid.Nil {
			_ = uc.state.LeaveAccountWait(ctx, payload.AccountID, payload.TaskID.String())
			_ = uc.state.ReleaseAccountSlot(ctx, payload.AccountID, payload.TaskID.String())
		}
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

	// DB state is the single source of truth for an accepted remote MIDI task.
	// Once upstream_task_id is recorded, ONLY same-account GET polling is
	// permitted — never migrate or re-POST to another account.
	upstreamTaskID := firstNonEmpty(strings.TrimSpace(task.UpstreamTaskID), strings.TrimSpace(payload.UpstreamTaskID))
	pinnedAccountID := payload.AccountID
	if task.AccountID != nil && *task.AccountID != uuid.Nil {
		pinnedAccountID = *task.AccountID
	}
	payload.AccountID = pinnedAccountID
	payload.UpstreamTaskID = upstreamTaskID

	// Check whether the pinned account needs cross-account migration (deleted,
	// disabled, free, or blocked for MIDI) before calling TranscribeMIDI.
	var (
		acc         *SunoAccount
		needMigrate bool
		excludeID   uuid.UUID
	)
	if upstreamTaskID != "" {
		if pinnedAccountID == uuid.Nil {
			uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, "Owning upstream account is unavailable")
			return nil
		}
		var aerr error
		acc, aerr = uc.accounts.Get(ctx, pinnedAccountID)
		if errors.Is(aerr, ErrSunoAccountNotFound) || acc == nil {
			uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount, "Owning upstream account is no longer available")
			return nil
		}
		if aerr != nil {
			return aerr
		}
		if payload.GroupID != nil && (acc.GroupID == nil || *acc.GroupID != *payload.GroupID) {
			uc.failMIDITask(ctx, payload, ClipUpstreamError, ClipErrStageUpstream, UsageErrNoAccount,
				"The resource belongs to an upstream account outside this API key's group")
			return nil
		}
		if acc.Status != SunoAccountStatusActive {
			if again, qerr := uc.requeueMIDI(ctx, payload, uc.currentTuning(ctx).SubmitRetryInterval); again {
				return nil
			} else if qerr != nil {
				return qerr
			}
			uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrNoAccount, "Owning upstream account remained unavailable")
			return nil
		}
	} else if pinnedAccountID == uuid.Nil {
		needMigrate = true
	} else {
		var aerr error
		acc, aerr = uc.accounts.Get(ctx, pinnedAccountID)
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
				_ = uc.state.LeaveAccountWait(ctx, acc.ID, payload.TaskID.String())
				if uc.HasPaidMigrationCandidate(ctx, payload.GroupID, midiRoute, acc.ID) {
					needMigrate = true
					excludeID = acc.ID
				} else if acc.Status != SunoAccountStatusActive ||
					(!payload.SlotHeld && acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) && acc.CooldownReason == cooldownRateLimited) {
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

	// Paid async MIDI transcription shares the owning account's concurrency cap.
	// AcquireOrResumeAccountSlot (guarded by the task claim above) lets a
	// redelivered attempt seamlessly resume its own live lease instead of
	// deadlocking on itself.
	slotID := payload.TaskID.String()
	acquired, aerr := uc.state.AcquireOrResumeAccountSlot(ctx, acc.ID, acc.MaxConcurrency, slotID, AccountSlotTTL(uc.currentTuning(ctx)))
	if aerr != nil {
		log.Warn("suno midi acquire account slot failed; proceeding fail-open", "account_id", acc.ID, "task_id", payload.TaskID, "err", aerr)
	} else if !acquired {
		span := sunoSlotWaitMaxDelay - sunoSlotWaitMinDelay
		delay := sunoSlotWaitMinDelay
		if span > 0 {
			delay += time.Duration(rand.Int64N(int64(span) + 1))
		}
		waitTTL := delay + sunoSlotWaitEntryBuffer
		if !payload.DeadlineAt.IsZero() {
			if rem := payload.DeadlineAt.Sub(uc.now()); rem > 0 && waitTTL > rem {
				waitTTL = rem
			}
		}
		enteredWait := uc.state.EnterAccountWait(ctx, acc.ID, slotID, waitTTL) == nil
		again, qerr := uc.requeueMIDI(ctx, payload, delay)
		if qerr != nil {
			if enteredWait {
				rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = uc.state.LeaveAccountWait(rctx, acc.ID, slotID)
				rcancel()
			}
			return qerr
		}
		if again {
			return nil
		}
		uc.failMIDITask(ctx, payload, ClipUpstreamUnknown, ClipErrStagePollTimeout, UsageErrNoAccount, "MIDI transcription timed out waiting for an available account concurrency slot")
		return nil
	} else {
		payload.SlotHeld = true
	}
	_ = uc.state.LeaveAccountWait(ctx, acc.ID, slotID)

	targetClipID := firstNonEmpty(strings.TrimSpace(payload.TargetClip), strings.TrimSpace(payload.ClipID))
	res, merr := uc.transcribeMIDIOnce(ctx, acc, targetClipID, upstreamTaskID, payload.TaskID.String())
	if merr == nil && res != nil {
		return uc.settleMIDIResult(ctx, task, payload, acc, targetClipID, res)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if merr != nil {
		fe := classifySunoError(merr)
		if fe != nil {
			if fe.StatusCode == http.StatusUnauthorized && acc.AuthType == SunoAuthTypeOAuth {
				_, _, _ = uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
			}
			if fe.ShouldFailover() {
				if fe.CountsAgainstAccount() && uc.accounts != nil {
					_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
				}
				uc.applyAccountEffect(ctx, acc, midiRoute, fe)
			}
			// Transparently migrate on 403 planLacksFeature for the original clip owner,
			// strictly before any remote upstream_task_id has been accepted.
			if upstreamTaskID == "" && fe.Effect == EffectBlockOperation && strings.TrimSpace(payload.TargetClip) == "" &&
				uc.HasPaidMigrationCandidate(ctx, payload.GroupID, midiRoute, acc.ID) {
				return uc.processMIDIWithMigration(ctx, task, payload, midiRoute, acc.ID)
			}
			if fe.RetryableLater || fe.Action == ActionRequeue || fe.StatusCode == http.StatusUnauthorized {
				// Release slot AFTER applying account effects when MIDI was not yet
				// accepted into upstream processing, so a 429 cooldown does not pin a slot.
				if payload.SlotHeld && (task.Status == ClipUpstreamSubmitted || upstreamTaskID == "") {
					rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = uc.state.ReleaseAccountSlot(rctx, acc.ID, payload.TaskID.String())
					rcancel()
					payload.SlotHeld = false
				}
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

func (uc *SunoGatewayUsecase) transcribeMIDIOnce(ctx context.Context, acc *SunoAccount, clipID, upstreamTaskID, idempotencyKey string) (*SunoMIDITranscriptionResult, error) {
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
		Account:        acc,
		AccessToken:    token,
		ProxyChain:     proxyChain,
		UpstreamTaskID: strings.TrimSpace(upstreamTaskID),
		IdempotencyKey: strings.TrimSpace(idempotencyKey),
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
		_ = uc.state.LeaveAccountWait(sctx, acc.ID, payload.TaskID.String())
		_ = uc.state.ReleaseAccountSlot(sctx, acc.ID, payload.TaskID.String())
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
		// Still processing: pin payload to the migrated account, clip, and any
		// remote v0 upstream_task_id for subsequent polls.
		nextPayload := payload
		nextPayload.AccountID = acc.ID
		if targetClipID != "" && targetClipID != payload.ClipID {
			nextPayload.TargetClip = targetClipID
		}
		if rtID := strings.TrimSpace(res.UpstreamTaskID); rtID != "" {
			nextPayload.UpstreamTaskID = rtID
		}
		if task.Status == ClipUpstreamSubmitted || (nextPayload.UpstreamTaskID != "" && task.UpstreamTaskID != nextPayload.UpstreamTaskID) {
			sctx, cancel := settleCtx(ctx)
			defer cancel()
			accID := acc.ID
			upd := SunoTaskUpdate{
				AccountID: &accID,
			}
			if task.Status == ClipUpstreamSubmitted {
				upd.Status = ClipUpstreamQueued
			}
			if nextPayload.UpstreamTaskID != "" && task.UpstreamTaskID != nextPayload.UpstreamTaskID {
				rt := nextPayload.UpstreamTaskID
				upd.UpstreamTaskID = &rt
				cp := &SunoTaskResult{}
				if task.Result != nil {
					*cp = *task.Result
				}
				rm := &SunoTaskRemotePollMeta{}
				if cp.RemotePoll != nil {
					*rm = *cp.RemotePoll
				}
				if rm.SourceAudioID == "" {
					rm.SourceAudioID = strings.TrimSpace(payload.ClipID)
				}
				cp.RemotePoll = rm
				upd.Result = cp
			}
			if uerr := retryTimes(sctx, sunoBindAttempts, func() error {
				_, _, err := uc.pipeline.UpdateTaskStatus(sctx, payload.TaskID, upd)
				return err
			}); uerr != nil {
				log.Error("suno midi persist upstream_task_id failed; returning error for queue retry", "task_id", payload.TaskID, "upstream_task_id", nextPayload.UpstreamTaskID, "err", uerr)
				return uerr
			}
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
			res, merr := uc.transcribeMIDIOnce(ctx, candAcc, candClipID, "", payload.TaskID.String())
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
	claimToken := uuid.NewString()
	claimed, clErr := uc.state.AcquireTaskSubmitClaim(ctx, payload.TaskID, claimToken, 30*time.Second)
	if clErr == nil && !claimed {
		// A live MIDI worker currently owns this task; do not close it out from under it.
		return
	}
	if clErr == nil && claimed {
		defer func() {
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = uc.state.ReleaseTaskSubmitClaim(rctx, payload.TaskID, claimToken)
		}()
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
	if payload.AccountID != uuid.Nil {
		_ = uc.state.LeaveAccountWait(sctx, payload.AccountID, payload.TaskID.String())
	}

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
	// Release the concurrency slot AFTER winning the terminal write, and ONLY
	// for confirmed non-ambiguous failures (keep timeout/unknown on TTL).
	if payload.AccountID != uuid.Nil && taskStatus != ClipUpstreamUnknown {
		_ = uc.state.ReleaseAccountSlot(sctx, payload.AccountID, payload.TaskID.String())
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
	// Leaving slot-saturation waiting state: clear any stale slot-wait markers.
	uc.leaveSubmitWaitQueues(ctx, payload)
	waitStep := uc.currentTuning(ctx).SubmitRetryInterval
	if payload.DeadlineAt.IsZero() || uc.now().Add(waitStep).After(payload.DeadlineAt) {
		return cause
	}
	next := payload
	next.WaitAccountID = nil
	next.Attempt++
	if err := uc.pipeline.EnqueueSubmit(ctx, next, waitStep); err != nil {
		return cause
	}
	return nil
}

func (uc *SunoGatewayUsecase) requeueBusySubmitClaim(ctx context.Context, payload SunoSubmitClipPayload) (bool, error) {
	span := sunoSlotWaitMaxDelay - sunoSlotWaitMinDelay
	delay := sunoSlotWaitMinDelay
	if span > 0 {
		delay += time.Duration(rand.Int64N(int64(span) + 1))
	}
	if !payload.DeadlineAt.IsZero() {
		remaining := payload.DeadlineAt.Sub(uc.now())
		if remaining <= 0 || delay >= remaining {
			return false, nil
		}
	}
	next := payload
	next.Attempt++
	if err := uc.pipeline.EnqueueSubmit(ctx, next, delay); err != nil {
		return false, err
	}
	return true, nil
}

// filterAndOrderCandidatesByLoad reads active generation slot counts for
// candidates, filters out accounts already at max_concurrency, and orders
// remaining candidates by lowest load ratio while preserving group dispatch
// policy (priority tiers or balanced) and AffinityPreferred owner-first order.
func (uc *SunoGatewayUsecase) filterAndOrderCandidatesByLoad(
	ctx context.Context,
	groupID *uuid.UUID,
	preferredOwnerID *uuid.UUID,
	candidates []*SunoAccount,
) ([]*SunoAccount, int) {
	if len(candidates) == 0 {
		return candidates, 0
	}
	ids := make([]uuid.UUID, len(candidates))
	for i, a := range candidates {
		ids[i] = a.ID
	}
	counts, err := uc.state.GetAccountSlotCounts(ctx, ids)
	if err != nil {
		log.Warn("suno load-aware scheduling read slot counts failed; using default order", "err", err)
		return candidates, 0
	}

	available := make([]*SunoAccount, 0, len(candidates))
	skipped := 0
	for _, a := range candidates {
		if a.MaxConcurrency > 0 && counts[a.ID] >= a.MaxConcurrency {
			skipped++
			continue
		}
		available = append(available, a)
	}
	if len(available) <= 1 {
		return available, skipped
	}

	loadRatio := func(a *SunoAccount) float64 {
		if a.MaxConcurrency <= 0 {
			return 0
		}
		return float64(counts[a.ID]) / float64(a.MaxConcurrency)
	}
	cmpLoad := func(a, b *SunoAccount) int {
		ra, rb := loadRatio(a), loadRatio(b)
		if ra < rb {
			return -1
		}
		if ra > rb {
			return 1
		}
		// Break ties among equal ratios (including unlimited accounts) by fewer active tasks.
		if counts[a.ID] != counts[b.ID] {
			return counts[a.ID] - counts[b.ID]
		}
		return 0
	}

	startIdx := 0
	// Keep an actually eligible AffinityPreferred owner first whenever it still has capacity.
	if preferredOwnerID != nil && len(available) > 0 && available[0].ID == *preferredOwnerID {
		startIdx = 1
	}
	rest := available[startIdx:]
	if len(rest) <= 1 {
		return available, skipped
	}

	dispatch, _ := groupDispatchPolicy(ctx, uc.groups, groupID)
	if dispatch == SunoGroupDispatchBalanced {
		slices.SortStableFunc(rest, cmpLoad)
		return available, skipped
	}
	// Priority mode: keep priority tiers in order and balance by lowest load within each tier.
	for i := 0; i < len(rest); {
		j := i + 1
		for j < len(rest) && rest[j].Priority == rest[i].Priority {
			j++
		}
		if j-i > 1 {
			slices.SortStableFunc(rest[i:j], cmpLoad)
		}
		i = j
	}
	return available, skipped
}

func isSingleAffinityWait(route SunoGatewayRoute, candidates []*SunoAccount) (uuid.UUID, bool) {
	if len(candidates) != 1 || candidates[0] == nil {
		return uuid.Nil, false
	}
	if route.AffinityMode == AffinityRequired || route.AffinityType == SunoResourceVoice {
		return candidates[0].ID, true
	}
	return uuid.Nil, false
}

// waitForSlot parks a concurrency-saturated submission in Redis wait tracking
// and re-enqueues it in Asynq after a short jittered delay (3~5s). Returns
// (false, nil) when the submission deadline cannot fit another wait cycle.
func (uc *SunoGatewayUsecase) waitForSlot(
	ctx context.Context,
	payload SunoSubmitClipPayload,
	route SunoGatewayRoute,
	candidates []*SunoAccount,
) (bool, error) {
	span := sunoSlotWaitMaxDelay - sunoSlotWaitMinDelay
	delay := sunoSlotWaitMinDelay
	if span > 0 {
		delay += time.Duration(rand.Int64N(int64(span) + 1))
	}
	waitTTL := delay + sunoSlotWaitEntryBuffer
	if !payload.DeadlineAt.IsZero() {
		remaining := payload.DeadlineAt.Sub(uc.now())
		if remaining <= 0 || delay >= remaining {
			return false, nil
		}
		if waitTTL > remaining {
			waitTTL = remaining
		}
	}

	next := payload
	next.Attempt++
	taskID := payload.TaskID.String()

	var (
		enteredAccID   uuid.UUID
		enteredPoolKey string
	)
	if accID, ok := isSingleAffinityWait(route, candidates); ok {
		if payload.WaitAccountID != nil && *payload.WaitAccountID != accID {
			_ = uc.state.LeaveAccountWait(ctx, *payload.WaitAccountID, taskID)
		}
		_ = uc.state.LeavePoolWait(ctx, PoolWaitKey(payload.GroupID), taskID)
		if err := uc.state.EnterAccountWait(ctx, accID, taskID, waitTTL); err != nil {
			log.Warn("suno enter account wait failed", "account_id", accID, "task_id", payload.TaskID, "err", err)
		} else {
			enteredAccID = accID
		}
		idCopy := accID
		next.WaitAccountID = &idCopy
	} else {
		if payload.WaitAccountID != nil {
			_ = uc.state.LeaveAccountWait(ctx, *payload.WaitAccountID, taskID)
			next.WaitAccountID = nil
		}
		poolKey := PoolWaitKey(payload.GroupID)
		if err := uc.state.EnterPoolWait(ctx, poolKey, taskID, waitTTL); err != nil {
			log.Warn("suno enter pool wait failed", "group_key", poolKey, "task_id", payload.TaskID, "err", err)
		} else {
			enteredPoolKey = poolKey
		}
	}

	if err := uc.pipeline.EnqueueSubmit(ctx, next, delay); err != nil {
		// Roll back the exact wait marker we just inserted so failed enqueues never leak.
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if enteredAccID != uuid.Nil {
			_ = uc.state.LeaveAccountWait(rctx, enteredAccID, taskID)
		}
		if enteredPoolKey != "" {
			_ = uc.state.LeavePoolWait(rctx, enteredPoolKey, taskID)
		}
		return false, err
	}
	return true, nil
}

func (uc *SunoGatewayUsecase) leaveSubmitWaitQueues(ctx context.Context, payload SunoSubmitClipPayload) {
	if uc == nil || payload.TaskID == uuid.Nil {
		return
	}
	taskID := payload.TaskID.String()
	_ = uc.state.LeavePoolWait(ctx, PoolWaitKey(payload.GroupID), taskID)
	if payload.WaitAccountID != nil && *payload.WaitAccountID != uuid.Nil {
		_ = uc.state.LeaveAccountWait(ctx, *payload.WaitAccountID, taskID)
	}
}

// AbandonSubmission closes a submission whose task the worker has given up
// retrying: the task is marked failed/unknown, the key counts a failed call
// and the request's log is closed.
func (uc *SunoGatewayUsecase) AbandonSubmission(ctx context.Context, payload SunoSubmitClipPayload, cause error) {
	if uc == nil || uc.pipeline == nil || payload.TaskID == uuid.Nil {
		return
	}
	claimToken := uuid.NewString()
	claimed, clErr := uc.state.AcquireTaskSubmitClaim(ctx, payload.TaskID, claimToken, 30*time.Second)
	if clErr == nil && !claimed {
		// A live worker still owns this task's submission; do not close it
		// out from under the active submitter.
		return
	}
	if clErr == nil && claimed {
		defer func() {
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = uc.state.ReleaseTaskSubmitClaim(rctx, payload.TaskID, claimToken)
		}()
	}
	uc.leaveSubmitWaitQueues(ctx, payload)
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
	uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrUpstreamError, msg, ClipErrStageSubmitTimeout, SunoCodePoolUnavailable)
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

	authMsg := "Refreshing session & resolving proxy"
	if acc.AuthType == SunoAuthTypeV0 {
		authMsg = "Validating API key & resolving proxy"
	}
	if err := send(SunoAccountTestEvent{
		Stage:   "auth",
		Message: authMsg,
	}); err != nil {
		finalErrType = UsageErrNetwork
		finalErrMsg = "client disconnected"
		return err
	}

	obsCtx := WithDriverStageObserver(ctx, func(stage, message string) {
		_ = send(SunoAccountTestEvent{Stage: stage, Message: message})
	})

	// Respect active rate-limit cooldowns so manual admin tests never hammer
	// an account that Suno just rate-limited.
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) && acc.CooldownReason == cooldownRateLimited {
		msg := "Account is currently in rate-limit cooldown; wait until cooldown expires"
		finalErrType = UsageErrRateLimited
		finalErrMsg = msg
		_ = send(SunoAccountTestEvent{
			Stage:   "error",
			Message: msg,
			Error:   msg,
		})
		return nil
	}

	keepSlot := false
	slotID := "test:" + reqID
	acquired, aerr := uc.state.AcquireAccountSlot(ctx, acc.ID, acc.MaxConcurrency, slotID, AccountSlotTTL(uc.currentTuning(ctx)))
	if aerr != nil {
		log.Warn("suno account test acquire slot failed; proceeding fail-open", "account_id", acc.ID, "err", aerr)
	} else if !acquired {
		msg := "Account concurrency limit reached; wait for an in-flight task to finish"
		finalErrType = UsageErrNoAccount
		finalErrMsg = msg
		_ = send(SunoAccountTestEvent{
			Stage:   "error",
			Message: msg,
			Error:   msg,
		})
		return nil
	} else {
		defer func() {
			if keepSlot {
				return
			}
			rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer rcancel()
			_ = uc.state.ReleaseAccountSlot(rctx, acc.ID, slotID)
		}()
	}

	attemptStart := uc.now()
	testModel := strings.TrimSpace(in.Model)
	testRoute := SunoGatewayRoute{
		Operation:     "test_generate",
		Capability:    SunoCapAudio,
		Model:         testModel,
		RequiredModel: StudioModelFor(testModel),
	}
	resp, statusCode, fe := uc.executeAttempt(obsCtx, drv, acc, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		Body:        rawBody,
		Route:       &testRoute,
	})
	if fe != nil {
		// Apply definitive account effects (e.g. 429 jittered cooldown) BEFORE
		// releasing the slot, and keep the slot until TTL if upstream may have
		// accepted the generation (submit_unknown / preview_unresolved).
		if fe.ShouldFailover() || (fe.StatusCode == http.StatusTooManyRequests && fe.Effect == EffectCooldown) {
			sctx, scancel := settleCtx(ctx)
			uc.applyAccountEffect(sctx, acc, testRoute, fe)
			scancel()
		}
		if chargedFailureCode(fe.UpstreamCode) {
			keepSlot = true
		}
	} else if resp != nil {
		// Upstream accepted the generation: keep the slot held until every
		// returned clip is confirmed terminal (disconnects / timeouts / missing
		// IDs retain the lease until TTL so capacity is never over-admitted).
		keepSlot = true
	}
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
	if err := json.Unmarshal(resp.Body, &parsed); err != nil {
		finalErrType = UsageErrUpstreamError
		finalErrMsg = "invalid submission response from upstream"
		_ = send(SunoAccountTestEvent{
			Stage:   "error",
			Message: finalErrMsg,
			Error:   finalErrMsg,
		})
		return nil
	}

	// v0 upstreams return {"task_id": "..."} asynchronously instead of immediate
	// clip IDs: poll GET /v0/tasks/{task_id} on the same account until completion.
	if acc.AuthType == SunoAuthTypeV0 && parsed.ID == "" && len(parsed.ClipIDs) == 0 {
		remoteTaskID := extractV0TaskID(resp.Body)
		if remoteTaskID == "" {
			finalErrType = UsageErrUpstreamError
			finalErrMsg = "invalid submission response from upstream"
			_ = send(SunoAccountTestEvent{
				Stage:   "error",
				Message: finalErrMsg,
				Error:   finalErrMsg,
			})
			return nil
		}
		if err := send(SunoAccountTestEvent{
			Stage:   "polling",
			Message: "Submitted task to /v0 upstream, waiting for audio",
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
				finalErrMsg = "test timed out waiting for remote task completion"
				_ = send(SunoAccountTestEvent{
					Stage:   "error",
					Message: finalErrMsg,
					Error:   finalErrMsg,
				})
				return nil
			}
			pollResp, _, pollFE := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
				Method: http.MethodGet,
				Path:   "/v0/tasks/" + remoteTaskID,
			})
			if pollFE != nil || pollResp == nil {
				if ctx.Err() != nil {
					finalErrType = UsageErrNetwork
					finalErrMsg = "cancelled by operator"
					return nil
				}
				continue
			}
			var remoteTask V0TaskResponse
			if json.Unmarshal(pollResp.Body, &remoteTask) != nil {
				continue
			}
			testClips := make([]SunoAccountTestClipResult, 0, len(remoteTask.Clips))
			usageClips := make([]SunoUsageClip, 0, len(remoteTask.Clips))
			completedCount := 0
			for _, rc := range remoteTask.Clips {
				if rc == nil {
					continue
				}
				tc := SunoAccountTestClipResult{
					ID:        rc.ID,
					Title:     rc.Title,
					Status:    normalizePolledStatus(rc.Status),
					CreatedAt: rc.CreatedAt,
				}
				if rc.AudioURL != nil {
					tc.UpstreamAudioURL = *rc.AudioURL
					tc.AudioURL = *rc.AudioURL
				}
				if rc.CoverImageURL != nil {
					tc.CoverImageURL = *rc.CoverImageURL
				}
				if rc.Error != nil {
					tc.Error = *rc.Error
				}
				if rc.Metadata != nil {
					if rc.Metadata.Model != nil {
						tc.Model = *rc.Metadata.Model
					}
					if rc.Metadata.Style != nil {
						tc.Style = *rc.Metadata.Style
					}
					if rc.Metadata.Lyrics != nil {
						tc.Lyrics = *rc.Metadata.Lyrics
					}
					tc.Duration = rc.Metadata.Duration
				}
				if tc.Status == ClipUpstreamComplete {
					completedCount++
					if uc.pipeline != nil && tc.UpstreamAudioURL != "" {
						if localURL, ierr := uc.pipeline.IngestTestAudio(ctx, accountID, tc.ID, tc.UpstreamAudioURL); ierr == nil && localURL != "" {
							tc.AudioURL = localURL
						}
					}
				}
				testClips = append(testClips, tc)
				var durSec *int
				if tc.Duration != nil {
					d := int(*tc.Duration)
					durSec = &d
				}
				usageClips = append(usageClips, SunoUsageClip{
					ID:          tc.ID,
					Title:       tc.Title,
					DurationSec: durSec,
					Status:      tc.Status,
				})
			}
			finalClips = usageClips
			switch normalizePolledStatus(remoteTask.Status) {
			case ClipUpstreamComplete:
				keepSlot = false
				finalStatus = UsageStatusSuccess
				finalCredits = completedCount * 5
				_ = send(SunoAccountTestEvent{
					Stage:   "complete",
					Message: fmt.Sprintf("Completed %d/%d clip(s)", completedCount, len(testClips)),
					Clips:   testClips,
				})
				return nil
			case ClipUpstreamError:
				keepSlot = false
				msg := "upstream generation failed"
				if remoteTask.Error != nil && strings.TrimSpace(*remoteTask.Error) != "" {
					msg = strings.TrimSpace(*remoteTask.Error)
				}
				finalErrType = UsageErrGenerationFailed
				finalErrMsg = msg
				_ = send(SunoAccountTestEvent{
					Stage:   "error",
					Message: msg,
					Clips:   testClips,
					Error:   msg,
				})
				return nil
			default:
				if err := send(SunoAccountTestEvent{
					Stage:   "polling",
					Message: fmt.Sprintf("Generating (%d/%d ready)", completedCount, len(testClips)),
					Clips:   testClips,
				}); err != nil {
					finalErrType = UsageErrNetwork
					finalErrMsg = "client disconnected"
					return err
				}
			}
		}
	}

	if parsed.ID == "" && len(parsed.ClipIDs) == 0 {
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
			keepSlot = false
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

func extractV0TaskID(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var parsed struct {
		TaskID string `json:"task_id"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.TaskID)
}
