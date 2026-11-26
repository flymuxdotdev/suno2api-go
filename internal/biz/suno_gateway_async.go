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

// expectedClipCount is how many local IDs are allocated for a generation
// before Suno answers it. Max Mode does not change it: every Max request
// measured on 2026-11-26 was answered with two, speech included. Joining a
// song back together is answered with one.
func expectedClipCount(operation string) int {
	if strings.EqualFold(strings.TrimSpace(operation), "full_song") {
		return 1
	}
	return 2
}

// rewriteClipAffinityPath translates a local gateway clip_id in req.Path to its
// upstream Suno clip_id when the clip was created via async submission.
// Returns (rewrittenPath, notReady).
func (uc *SunoGatewayUsecase) rewriteClipAffinityPath(ctx context.Context, route SunoGatewayRoute, path string) (string, bool) {
	if uc.pipeline == nil || route.AffinityType != SunoResourceClip || strings.TrimSpace(route.AffinityID) == "" {
		return path, false
	}
	clip, err := uc.pipeline.GetClip(ctx, route.AffinityID)
	if err != nil || clip == nil {
		return path, false
	}
	if clip.UpstreamClipID == "" && !clip.IsUpstreamTerminal() && clip.AccountID == uuid.Nil {
		return path, true
	}
	upID := clip.EffectiveUpstreamClipID()
	if upID != "" && upID != route.AffinityID {
		return strings.Replace(path, route.AffinityID, upID, 1), false
	}
	return path, false
}

// rewriteClipIDFields does what rewriteClipAffinityPath does for the clips a
// request names in its body, such as the second clip of a mashup. An ID the
// gateway does not know is left as it is: the client has an upstream one.
// Returns (rewrittenBody, notReady).
func (uc *SunoGatewayUsecase) rewriteClipIDFields(ctx context.Context, route SunoGatewayRoute, body []byte) ([]byte, bool) {
	if uc.pipeline == nil || len(route.ClipIDFields) == 0 || len(body) == 0 {
		return body, false
	}
	var fields map[string]any
	if json.Unmarshal(body, &fields) != nil {
		return body, false
	}
	changed := false
	for _, name := range route.ClipIDFields {
		id, _ := fields[name].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		clip, err := uc.pipeline.GetClip(ctx, id)
		if err != nil || clip == nil {
			continue
		}
		if clip.UpstreamClipID == "" && !clip.IsUpstreamTerminal() && clip.AccountID == uuid.Nil {
			return body, true
		}
		if upID := clip.EffectiveUpstreamClipID(); upID != "" && upID != id {
			fields[name] = upID
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	rewritten, err := json.Marshal(fields)
	if err != nil {
		return body, false
	}
	return rewritten, false
}

// enqueueAsyncGeneration persists locally-allocated clip IDs + a running usage
// log, enqueues TaskSunoSubmitClip, and immediately returns 200 OK (< 50ms).
func (uc *SunoGatewayUsecase) enqueueAsyncGeneration(
	ctx context.Context,
	reqID string,
	started time.Time,
	key *SunoAPIKey,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
	reservedCredits int64,
) (*SunoGatewayResponse, bool) {
	rewrittenPath, notReady := uc.rewriteClipAffinityPath(ctx, route, req.Path)
	if notReady {
		return v0ErrorResponse(reqID, http.StatusConflict, "clip_not_ready", "Source clip is still being submitted; please retry shortly"), false
	}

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

	count := expectedClipCount(route.Operation)
	clipIDs := make([]string, count)
	usageClips := make([]SunoUsageClip, count)
	for i := 0; i < count; i++ {
		id := uuid.NewString()
		clipIDs[i] = id
		usageClips[i] = SunoUsageClip{ID: id, Status: ClipUpstreamSubmitted}
		if err := uc.pipeline.CreatePendingSubmit(ctx, &SunoClip{
			ClipID:         id,
			AccountID:      uuid.Nil,
			APIKeyID:       key.ID,
			RequestID:      reqID,
			Operation:      route.Operation,
			UpstreamStatus: ClipUpstreamSubmitted,
			MediaStatus:    ClipMediaPending,
			Model:          route.Model,
		}); err != nil {
			log.Error("suno gateway persist pending clip failed", "request_id", reqID, "clip_id", id, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Failed to enqueue generation"), false
		}
	}

	uc.recordLog(ctx, &SunoUsageLog{
		ID:            reqID,
		TaskID:        clipIDs[0],
		At:            started,
		KeyID:         key.ID,
		KeyName:       key.Name,
		Operation:     route.Operation,
		Model:         route.Model,
		Endpoint:      req.Method + " " + req.Path,
		Status:        UsageStatusRunning,
		Clips:         usageClips,
		RequestParams: extractUsageRequestParams(req.Body),
		DurationMs:    uc.now().Sub(started).Milliseconds(),
		ClientIP:      req.ClientIP,
		UserAgent:     req.UserAgent,
	})

	payload := SunoSubmitClipPayload{
		RequestID:       reqID,
		ClipIDs:         clipIDs,
		APIKeyID:        key.ID,
		APIKeyName:      key.Name,
		GroupID:         key.GroupID,
		Route:           route,
		Method:          req.Method,
		Path:            rewrittenPath,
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
		log.Error("suno gateway enqueue submit failed", "request_id", reqID, "err", err)
		for _, id := range clipIDs {
			uc.pipeline.MarkSubmitFailed(ctx, id, ClipErrStageUpstream, "failed to enqueue submission")
		}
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
		"id":         clipIDs[0],
		"status":     ClipUpstreamSubmitted,
		"created_at": started.UTC().Format(time.RFC3339),
	}
	if len(clipIDs) > 1 {
		reply["clip_ids"] = clipIDs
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
// attempt into suno_usage_logs, binds local clip_ids to upstream_clip_ids,
// and enqueues TaskSunoPollClip.
func (uc *SunoGatewayUsecase) SubmitClip(ctx context.Context, payload SunoSubmitClipPayload) error {
	if uc.pipeline == nil || len(payload.ClipIDs) == 0 {
		return nil
	}

	// Idempotency guard: if the primary clip is missing, already terminal, or
	// already bound to an upstream clip ID, skip duplicate deliveries.
	firstClip, err := uc.pipeline.GetClip(ctx, payload.ClipIDs[0])
	if errors.Is(err, ErrSunoClipNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if firstClip.IsUpstreamTerminal() || strings.TrimSpace(firstClip.UpstreamClipID) != "" {
		return nil
	}

	now := uc.now()
	if !payload.DeadlineAt.IsZero() && now.After(payload.DeadlineAt) {
		uc.failSubmittedBatch(ctx, payload, nil, nil, UsageErrUpstreamError, "submission timed out before upstream accepted the task", ClipErrStageSubmitTimeout)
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
		uc.failSubmittedBatch(ctx, payload, attempts, nil, errType, errMsg, ClipErrStageUpstream)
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
			// Only the clips a local ID was allocated for are kept.
			if len(upstreamClips) > len(payload.ClipIDs) {
				log.Warn("suno upstream returned more clips than were allocated", "request_id", payload.RequestID, "allocated", len(payload.ClipIDs), "returned", len(upstreamClips))
			}
			credits := estimateCredits(route, resp.Body, len(upstreamClips))
			perClipCredits := 0
			if len(upstreamClips) > 0 && credits > 0 {
				perClipCredits = credits / len(upstreamClips)
				if perClipCredits == 0 {
					perClipCredits = credits
				}
			}

			resources := make([]SunoResource, 0, len(payload.ClipIDs))
			finalClips := make([]SunoUsageClip, 0, len(payload.ClipIDs))
			for i, localID := range payload.ClipIDs {
				if i < len(upstreamClips) && strings.TrimSpace(upstreamClips[i].ID) != "" {
					upID := upstreamClips[i].ID
					// Suno has answered. What is left is the gateway's own
					// bookkeeping, and it is tried again before the clip is
					// given up as unknown.
					if berr := retryTimes(ctx, sunoBindAttempts, func() error {
						return uc.pipeline.BindUpstreamAndPoll(ctx, localID, acc.ID, upID, perClipCredits)
					}); berr != nil {
						log.Warn("suno submit bind upstream clip failed", "clip_id", localID, "upstream_clip_id", upID, "err", berr)
						uc.pipeline.MarkSubmitUnknown(ctx, localID, berr)
					}
					resources = append(resources, SunoResource{
						ResourceType: SunoResourceClip,
						ResourceID:   localID,
						AccountID:    acc.ID,
						APIKeyID:     payload.APIKeyID,
					})
					finalClips = append(finalClips, SunoUsageClip{
						ID:     localID,
						Title:  upstreamClips[i].Title,
						Status: ClipUpstreamSubmitted,
					})
				} else {
					uc.pipeline.MarkSubmitFailed(ctx, localID, ClipErrStageUpstream, "upstream returned fewer clips than expected")
					finalClips = append(finalClips, SunoUsageClip{
						ID:     localID,
						Status: ClipUpstreamError,
					})
				}
			}
			if len(resources) > 0 && uc.resources != nil {
				_ = uc.resources.UpsertMany(ctx, resources)
			}
			if uc.keyRepo != nil {
				if payload.QuotaReserved {
					uc.settleReservedQuota(ctx, payload.APIKeyID, payload.BillingMode, payload.ReservedCredits, int64(len(upstreamClips)), int64(credits))
				} else {
					_ = uc.keyRepo.RecordUsage(ctx, payload.APIKeyID, true, int64(len(upstreamClips)), int64(credits), uc.now())
				}
			}

			if uc.logs != nil {
				status := UsageStatusSuccess
				accID := acc.ID
				accName := acc.Name
				totalMs := uc.now().Sub(payload.StartedAt).Milliseconds()
				_ = uc.logs.UpdateByRequestID(ctx, payload.RequestID, SunoUsageLogUpdate{
					Status:      &status,
					AccountID:   &accID,
					AccountName: &accName,
					Attempts:    attempts,
					HasAttempts: true,
					Clips:       finalClips,
					HasClips:    true,
					Credits:     &credits,
					DurationMs:  &totalMs,
				})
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
			uc.failSubmittedBatch(ctx, payload, attempts, acc, et, em, ClipErrStageUpstream)
			return nil
		}
	}

	if canRetry && !payload.DeadlineAt.IsZero() && uc.now().Add(10*time.Second).Before(payload.DeadlineAt) {
		return fmt.Errorf("suno submit transient failure (%s): %s", lastErrType, trimErr(lastErrMsg))
	}
	uc.failSubmittedBatch(ctx, payload, attempts, lastAcc, lastErrType, lastErrMsg, ClipErrStageUpstream)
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
		pool := uc.selectCandidates(ctx, all, groupID, route.Capability, uc.now(), route.Operation)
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

func (uc *SunoGatewayUsecase) failSubmittedBatch(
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
	clips := make([]SunoUsageClip, 0, len(payload.ClipIDs))
	for _, id := range payload.ClipIDs {
		uc.pipeline.MarkSubmitFailed(ctx, id, errStage, msg)
		clips = append(clips, SunoUsageClip{ID: id, Status: ClipUpstreamError})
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
			Clips:        clips,
			HasClips:     true,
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
// retrying: the clips are marked failed, the key's reservation is given back
// and the request's log is closed.
func (uc *SunoGatewayUsecase) AbandonSubmission(ctx context.Context, payload SunoSubmitClipPayload, cause error) {
	if uc == nil || uc.pipeline == nil || len(payload.ClipIDs) == 0 {
		return
	}
	// The submission went through after all: a clip bound to Suno, or already
	// closed, is left as it is.
	if first, err := uc.pipeline.GetClip(ctx, payload.ClipIDs[0]); err == nil &&
		(first.IsUpstreamTerminal() || strings.TrimSpace(first.UpstreamClipID) != "") {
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
	uc.failSubmittedBatch(ctx, payload, attempts, nil, UsageErrUpstreamError, msg, ClipErrStageSubmitTimeout)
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
