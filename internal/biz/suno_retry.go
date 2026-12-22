package biz

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// candidateResolution holds either the ordered candidate accounts for a route
// or the error describing why no candidate can be scheduled.
type candidateResolution struct {
	Candidates []*SunoAccount
	// PreferredOwnerID is set only when AffinityPreferred resolved to an actual
	// eligible owner account that was placed at Candidates[0].
	PreferredOwnerID *uuid.UUID
	NeedsMigration   bool
	ExcludedOwnerID  uuid.UUID
	StatusCode       int
	Code             string
	ErrType          string
	ErrMsg           string
	Retryable        bool
}

// resolveRouteCandidates unifies resource affinity (Required / Preferred / None),
// owner validation, model/operation capability filtering, and pool ordering for
// both synchronous HTTP requests and asynchronous submit workers.
func (uc *SunoGatewayUsecase) resolveRouteCandidates(
	ctx context.Context,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
	allowQueuedOwner bool,
) candidateResolution {
	var (
		candidates []*SunoAccount
		owner      *SunoAccount
	)

	if route.AffinityMode != AffinityNone && route.AffinityType != "" {
		res, err := uc.resourceOwner(ctx, route.AffinityType, route.AffinityID)
		if err != nil {
			log.Error("suno gateway resource lookup failed", "affinity_type", route.AffinityType, "affinity_id", route.AffinityID, "err", err)
			return candidateResolution{
				StatusCode: http.StatusInternalServerError,
				Code:       "internal_error",
				ErrType:    UsageErrUpstreamError,
				ErrMsg:     err.Error(),
				Retryable:  true,
			}
		}
		if res != nil {
			acc, aerr := uc.accounts.Get(ctx, res.AccountID)
			if aerr != nil && !errors.Is(aerr, ErrSunoAccountNotFound) {
				log.Error("suno gateway account lookup failed", "account_id", res.AccountID, "err", aerr)
				return candidateResolution{
					StatusCode: http.StatusInternalServerError,
					Code:       "internal_error",
					ErrType:    UsageErrUpstreamError,
					ErrMsg:     aerr.Error(),
					Retryable:  true,
				}
			}
			switch {
			case route.AffinityMode != AffinityRequired:
				// Preferred: the owner goes first only if the pool would schedule it.
				if acc != nil && acc.Status == SunoAccountStatusActive {
					owner = acc
				}
			case acc == nil:
				if isMigratableClipRoute(route) && uc.HasPaidMigrationCandidate(ctx, groupID, route, uuid.Nil) {
					return candidateResolution{NeedsMigration: true}
				}
				return candidateResolution{
					StatusCode: http.StatusServiceUnavailable,
					Code:       SunoCodePoolUnavailable,
					ErrType:    UsageErrNoAccount,
					ErrMsg:     "Owning upstream account is unavailable",
					Retryable:  false,
				}
			default:
				// Never steal another group's clip.
				if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
					return candidateResolution{
						StatusCode: http.StatusForbidden,
						Code:       "account_unavailable",
						ErrType:    UsageErrNoAccount,
						ErrMsg:     "The resource belongs to an upstream account outside this API key's group",
						Retryable:  false,
					}
				}
				// Only the owner can serve this route: it is held to the same
				// capability checks as any pool account, and waited for rather
				// than replaced when temporarily unavailable — except for
				// migratable paid clip routes (stems/midi), which transparently
				// migrate to an eligible paid account when the owner is
				// disabled, free, or blocked.
				usable, permanent := uc.ownerState(ctx, acc, groupID, route)
				if !usable && isMigratableClipRoute(route) && uc.HasPaidMigrationCandidate(ctx, groupID, route, acc.ID) {
					return candidateResolution{NeedsMigration: true, ExcludedOwnerID: acc.ID}
				}
				if permanent != "" {
					if strings.HasPrefix(permanent, ownerModelUnsupportedPrefix) {
						return candidateResolution{
							StatusCode: http.StatusBadRequest,
							Code:       SunoCodeModelNotSupported,
							ErrType:    UsageErrBadRequest,
							ErrMsg:     permanent,
							Retryable:  false,
						}
					}
					return candidateResolution{
						StatusCode: http.StatusForbidden,
						Code:       "account_unavailable",
						ErrType:    UsageErrNoAccount,
						ErrMsg:     permanent,
						Retryable:  false,
					}
				}
				if !usable && !allowQueuedOwner {
					return candidateResolution{
						StatusCode: http.StatusServiceUnavailable,
						Code:       SunoCodePoolUnavailable,
						ErrType:    UsageErrNoAccount,
						ErrMsg:     "The owning upstream account cannot be used right now; retry shortly",
						Retryable:  true,
					}
				}
				candidates = []*SunoAccount{acc}
			}
		} else if route.AffinityMode == AffinityRequired {
			return candidateResolution{
				StatusCode: http.StatusNotFound,
				Code:       "not_found",
				ErrType:    UsageErrBadRequest,
				ErrMsg:     "Resource not found",
				Retryable:  false,
			}
		}
	}

	if len(candidates) == 0 || route.AffinityMode == AffinityPreferred {
		all, err := uc.accounts.List(ctx)
		if err != nil {
			log.Error("suno gateway list accounts failed", "err", err)
			return candidateResolution{
				StatusCode: http.StatusInternalServerError,
				Code:       "internal_error",
				ErrType:    UsageErrUpstreamError,
				ErrMsg:     err.Error(),
				Retryable:  true,
			}
		}
		pool := uc.selectCandidates(ctx, all, groupID, route, uc.now())
		if len(candidates) == 0 {
			candidates = ownerFirst(pool, owner)
		} else {
			candidates = append(candidates, pool...)
		}
		if len(candidates) == 0 {
			if (route.Model != "" || route.RequiredModel != "") && !anyAccountAllowsModel(all, groupID, route) {
				modelName := firstNonEmpty(strings.TrimSpace(route.Model), strings.TrimSpace(route.RequiredModel))
				return candidateResolution{
					StatusCode: http.StatusBadRequest,
					Code:       SunoCodeModelNotSupported,
					ErrType:    UsageErrBadRequest,
					ErrMsg:     fmt.Sprintf("Model %q is not supported by any available account", modelName),
					Retryable:  false,
				}
			}
			return candidateResolution{
				StatusCode: http.StatusServiceUnavailable,
				Code:       SunoCodePoolUnavailable,
				ErrType:    UsageErrNoAccount,
				ErrMsg:     "No eligible upstream Suno account available",
				Retryable:  true,
			}
		}
	}

	var preferredOwnerID *uuid.UUID
	if route.AffinityMode == AffinityPreferred && owner != nil && len(candidates) > 0 && candidates[0].ID == owner.ID {
		id := owner.ID
		preferredOwnerID = &id
	}
	return candidateResolution{Candidates: candidates, PreferredOwnerID: preferredOwnerID}
}

// anyAccountAllowsModel reports whether at least one account in groupID (or
// the whole pool when groupID is nil) can serve route's model according to
// ResolveAccountModel. For an empty pool, preset models return true so callers
// receive 503 pool_unavailable rather than 400 model_not_supported, whereas
// unknown models return false so they fail fast without retrying/requeuing.
func anyAccountAllowsModel(all []*SunoAccount, groupID *uuid.UUID, route SunoGatewayRoute) bool {
	if route.Model == "" && route.RequiredModel == "" {
		return true
	}
	inGroup := 0
	for _, a := range all {
		if a == nil {
			continue
		}
		if groupID != nil && (a.GroupID == nil || *a.GroupID != *groupID) {
			continue
		}
		inGroup++
		if _, allowed := ResolveAccountModel(a, route.Model, route.RequiredModel); allowed {
			return true
		}
	}
	if inGroup == 0 {
		return isPresetModelOrMV(route.Model) && (route.RequiredModel == "" || isPresetStudioMV(route.RequiredModel))
	}
	return false
}

// failoverResult summarizes the outcome of runWithFailover across candidates.
type failoverResult[T any] struct {
	Value           T
	Account         *SunoAccount
	Attempts        []SunoUsageAttempt
	LastErr         *SunoFailoverError
	AccountFailures int
	AnyRetryable    bool
	// SawChargedFailure: an attempt of this round already cost Suno credits
	// (preview_unresolved or submit_unknown). The task is never queued again.
	SawChargedFailure bool
	// SawSubmitUnknown: an attempt of this round was taken by Suno without
	// an answer the gateway could track, so a song may still be on its way.
	SawSubmitUnknown bool
	// ConcurrencySkipped counts candidates skipped in this round solely because
	// their per-account generation concurrency slots were full.
	ConcurrencySkipped int
	// UnavailableSkipped counts candidates skipped after slot acquisition
	// because a live DB recheck showed the account had become ineligible.
	UnavailableSkipped int
	// ClaimLost is true when RefreshTaskSubmitClaim reported that this worker
	// no longer owned the task's submit claim before an upstream attempt.
	FenceError error
	ClaimLost  bool
	Succeeded  bool
}

// failoverDeps supplies the shared dependencies needed by executeFailover so
// gateway routes, external audio fetches, voice rebuilds, and voice recordings
// all share one failover loop, retry budget, and account-health policy.
type slotAcquireStatus int

const (
	slotAcquired slotAcquireStatus = iota
	slotFull
	slotUnavailable
)

type failoverDeps struct {
	accounts      SunoAccountRepo
	now           func() time.Time
	currentTuning func(ctx context.Context) SunoTuning
	applyEffect   func(ctx context.Context, acc *SunoAccount, route SunoGatewayRoute, fe *SunoFailoverError)
	// acquireSlot, when set, reserves a per-account generation slot before
	// calling attemptFn and rechecks live account eligibility. Returning
	// slotFull skips the candidate and increments ConcurrencySkipped;
	// slotUnavailable skips the candidate without counting saturation.
	// On non-submit_unknown failures release is invoked AFTER applyEffect so
	// cooldowns are visible before the slot reopens.
	acquireSlot func(ctx context.Context, acc *SunoAccount) (slotAcquireStatus, func())
	// checkClaim, when set, verifies and refreshes the worker's task-level
	// submit claim before each upstream attempt; returning false stops the loop
	// so a worker that lost ownership never posts a duplicate submission.
	checkClaim           func(ctx context.Context) bool
	beginSubmission      func(context.Context) (bool, error)
	releaseSubmission    func(context.Context) error
	deferBeginSubmission bool
}

type attemptSubmissionFenceKey struct{}

type attemptSubmissionFence struct {
	begin   func(context.Context) (bool, error)
	release func(context.Context) error
	begun   bool
	lost    bool
	err     error
}

func withAttemptSubmissionFence(ctx context.Context, f *attemptSubmissionFence) context.Context {
	return context.WithValue(ctx, attemptSubmissionFenceKey{}, f)
}

func withoutAttemptSubmissionFence(ctx context.Context) context.Context {
	return context.WithValue(ctx, attemptSubmissionFenceKey{}, (*attemptSubmissionFence)(nil))
}

func attemptSubmissionFenceFrom(ctx context.Context) *attemptSubmissionFence {
	f, _ := ctx.Value(attemptSubmissionFenceKey{}).(*attemptSubmissionFence)
	return f
}

func beginAttemptSubmissionFence(ctx context.Context) bool {
	f := attemptSubmissionFenceFrom(ctx)
	if f == nil || f.begin == nil || f.begun {
		return true
	}
	ok, err := f.begin(ctx)
	if err != nil || !ok {
		f.err = err
		f.lost = !ok
		return false
	}
	f.begun = true
	return true
}

func releaseAttemptSubmissionFence(ctx context.Context) bool {
	f := attemptSubmissionFenceFrom(ctx)
	if f == nil || f.release == nil || !f.begun {
		return true
	}
	if err := f.release(ctx); err != nil {
		f.err = err
		return false
	}
	f.begun = false
	return true
}

func (uc *SunoGatewayUsecase) failoverDeps() failoverDeps {
	return failoverDeps{
		accounts:      uc.accounts,
		now:           uc.now,
		currentTuning: uc.currentTuning,
		applyEffect:   uc.applyAccountEffect,
	}
}

// runWithFailover executes attemptFn across ordered candidates using unified
// failure classification, account effect application, and retry budgets:
//   - FailoverAttempts caps health failures (ScopeAccount) together with
//     attempts Suno already charged for but whose answer could not be used
//     (preview_unresolved, submit_unknown).
//   - Capability mismatches (ScopeAccountCapability, e.g. missing model/op or
//     full voice slots) do not burn health failover budget or increment the
//     account's failure counter, bounded by maxTotalAttempts for safety.
//   - Request/moderation errors (ActionStop) terminate immediately.
func runWithFailover[T any](
	ctx context.Context,
	uc *SunoGatewayUsecase,
	candidates []*SunoAccount,
	route SunoGatewayRoute,
	priorAttempts []SunoUsageAttempt,
	onAttempt func(acc *SunoAccount, attempts []SunoUsageAttempt),
	attemptFn func(ctx context.Context, acc *SunoAccount) (T, int, *SunoFailoverError),
) failoverResult[T] {
	return executeFailover(ctx, uc.failoverDeps(), candidates, route, priorAttempts, onAttempt, attemptFn)
}

func executeFailover[T any](
	ctx context.Context,
	deps failoverDeps,
	candidates []*SunoAccount,
	route SunoGatewayRoute,
	priorAttempts []SunoUsageAttempt,
	onAttempt func(acc *SunoAccount, attempts []SunoUsageAttempt),
	attemptFn func(ctx context.Context, acc *SunoAccount) (T, int, *SunoFailoverError),
) failoverResult[T] {
	nowFn := deps.now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	failoverLimit := DefaultSunoTuning().FailoverAttempts
	if deps.currentTuning != nil {
		if n := deps.currentTuning(ctx).FailoverAttempts; n > 0 {
			failoverLimit = n
		}
	}
	maxTotalAttempts := max(failoverLimit*2, 10)

	attempts := make([]SunoUsageAttempt, len(priorAttempts), len(priorAttempts)+min(len(candidates), failoverLimit))
	copy(attempts, priorAttempts)
	res := failoverResult[T]{
		Attempts: attempts,
	}
	accountFailures := 0
	// Attempts Suno charged for without an answer the gateway could use.
	// Not the account's fault, but each one costs credits, so they share
	// the FailoverAttempts budget with health failures.
	spentAttempts := 0
	roundAttempts := 0

	for _, acc := range candidates {
		if ctx.Err() != nil {
			return res
		}
		if deps.checkClaim != nil && !deps.checkClaim(ctx) {
			res.ClaimLost = true
			return res
		}
		var releaseSlot func()
		if deps.acquireSlot != nil {
			st, rel := deps.acquireSlot(ctx, acc)
			switch st {
			case slotFull:
				res.ConcurrencySkipped++
				continue
			case slotUnavailable:
				res.UnavailableSkipped++
				continue
			}
			releaseSlot = rel
		}
		releaseOnFail := func(fe *SunoFailoverError) {
			if releaseSlot != nil && (fe == nil || !chargedFailureCode(fe.UpstreamCode)) {
				releaseSlot()
				releaseSlot = nil
			}
		}
		res.Account = acc
		attemptStart := nowFn()
		roundAttempts++

		// A charged failure keeps the fence across the rest of this live
		// failover round. A later delivery cannot start a second round.
		// When deferBeginSubmission is enabled, the fence is carried in ctx so
		// free pre-submit steps (such as MIDI WAV render / 0-credit upload) do
		// not arm SubmittingAttempt until right before the paid upstream call.
		attemptCtx := ctx
		var fence *attemptSubmissionFence
		if deps.beginSubmission != nil && !res.SawChargedFailure {
			if deps.deferBeginSubmission {
				fence = &attemptSubmissionFence{
					begin:   deps.beginSubmission,
					release: deps.releaseSubmission,
				}
				attemptCtx = withAttemptSubmissionFence(ctx, fence)
			} else {
				ok, err := deps.beginSubmission(ctx)
				if err != nil || !ok {
					releaseOnFail(nil)
					res.FenceError = err
					res.ClaimLost = !ok
					return res
				}
			}
		}
		val, statusCode, fe := attemptFn(attemptCtx, acc)
		if fence != nil && (fence.err != nil || fence.lost) {
			releaseOnFail(nil)
			res.FenceError = fence.err
			res.ClaimLost = fence.lost
			return res
		}
		fenceArmed := deps.beginSubmission != nil && (fence == nil || fence.begun)
		// A lost response on a leased delivery cannot prove the POST failed.
		// End it conservatively instead of replaying it on another account,
		// unless the failure happened in an uncharged pre-submit step (such as
		// a 0-credit MIDI cover upload) before any paid request was sent.
		if _, _, leased := DeliveryLease(ctx); leased && fenceArmed && fe != nil && !fe.UnchargedBeforeSubmit && (fe.Stage == StageTransport || chargedFailureCode(fe.UpstreamCode)) {
			stopped := *fe
			stopped.Action = ActionStop
			if stopped.Stage == StageTransport {
				stopped.UpstreamCode = SunoCodeSubmitUnknown
			}
			fe = &stopped
		}
		if fe != nil && deps.releaseSubmission != nil && (fence == nil || fence.begun) && !res.SawChargedFailure && !chargedFailureCode(fe.UpstreamCode) {
			if err := deps.releaseSubmission(ctx); err != nil {
				releaseOnFail(fe)
				res.FenceError = err
				return res
			}
			if fence != nil {
				fence.begun = false
			}
		}
		durMs := nowFn().Sub(attemptStart).Milliseconds()

		var httpStatusPtr *int
		if statusCode > 0 {
			sc := statusCode
			httpStatusPtr = &sc
		}

		outcome := UsageStatusSuccess
		errMsg := ""
		if fe != nil {
			outcome = fe.ErrType
			if outcome == "" {
				outcome = UsageErrUpstreamError
			}
			errMsg = fe.Message
		}
		res.Attempts = append(res.Attempts, SunoUsageAttempt{
			N:           len(res.Attempts) + 1,
			AccountID:   acc.ID.String(),
			AccountName: acc.Name,
			Outcome:     outcome,
			HTTPStatus:  httpStatusPtr,
			DurationMs:  durMs,
			Error:       trimErr(errMsg),
		})

		if fe == nil {
			res.Value = val
			res.Succeeded = true
			return res
		}

		res.LastErr = fe
		if chargedFailureCode(fe.UpstreamCode) {
			res.SawChargedFailure = true
			spentAttempts++
		}
		if fe.UpstreamCode == SunoCodeSubmitUnknown {
			res.SawSubmitUnknown = true
		}
		if res.SawChargedFailure {
			// At least one attempt already submitted and spent real credits
			// upstream; never allow another delayed requeue round.
			res.AnyRetryable = false
		}

		// A cancelled context is never the account's fault, EXCEPT when a
		// definitive upstream 429 arrived right as the worker deadline expired:
		// record its cooldown before releasing the slot so another replica does
		// not immediately hammer the rate-limited account.
		if ctx.Err() != nil {
			if !fe.SharedFailure && fe.StatusCode == http.StatusTooManyRequests && fe.Effect == EffectCooldown && deps.applyEffect != nil {
				sctx, cancel := settleCtx(ctx)
				deps.applyEffect(sctx, acc, route, fe)
				cancel()
			}
			releaseOnFail(fe)
			return res
		}

		if fe.RetryableLater {
			res.AnyRetryable = true
		}
		if fe.Action == ActionStop {
			// A definitive stop (e.g. 422 moderation rejection or invalid request)
			// supersedes any earlier transient failure on a previous account so
			// async workers never loop retrying a rejected payload until timeout.
			res.AnyRetryable = false
		}
		if res.SawChargedFailure {
			res.AnyRetryable = false
		}

		if fe.ShouldFailover() {
			if fe.CountsAgainstAccount() {
				if !fe.SharedFailure && deps.accounts != nil {
					_ = deps.accounts.RecordCallResult(ctx, acc.ID, false, nowFn())
				}
				accountFailures++
				res.AccountFailures = accountFailures
			}
			if !fe.SharedFailure && deps.applyEffect != nil {
				deps.applyEffect(ctx, acc, route, fe)
			}
		}
		// Release slot AFTER applying account cooldown/effects so another
		// worker cannot immediately acquire a slot on a just-cooled account.
		releaseOnFail(fe)

		if onAttempt != nil {
			onAttempt(acc, res.Attempts)
		}

		if !fe.ShouldFailover() {
			return res
		}
		if accountFailures+spentAttempts >= failoverLimit || roundAttempts >= maxTotalAttempts {
			return res
		}
	}

	return res
}

// applySunoAccountEffect mutates account health or runtime capability blocks
// based on a classified *SunoFailoverError. Shared across gateway failover,
// voice rebuild/recording, async MIDI, and external audio fetch.
func applySunoAccountEffect(
	ctx context.Context,
	accounts SunoAccountRepo,
	state SunoAccountStateRepo,
	now time.Time,
	t SunoTuning,
	acc *SunoAccount,
	operations []string,
	actualMV string,
	fe *SunoFailoverError,
	coolCreditsFn func(ctx context.Context, accID uuid.UUID, fallback time.Duration),
	markErrFn func(ctx context.Context, accID uuid.UUID, message string),
	planHealFn func(ctx context.Context, acc *SunoAccount),
) {
	if fe == nil || acc == nil || accounts == nil {
		return
	}
	accID := acc.ID
	switch fe.Effect {
	case EffectCooldown:
		if fe.CooldownReason == cooldownOutOfCredits && coolCreditsFn != nil {
			coolCreditsFn(ctx, accID, t.CooldownOutOfCredits)
		} else {
			cd := t.cooldownFor(fe.CooldownReason)
			if fe.CooldownReason == cooldownRateLimited && fe.RetryAfter > 0 {
				cd = rateLimitCooldownDuration(fe.RetryAfter, cd)
			}
			_ = accounts.SetCooldown(ctx, accID, now.Add(cd), fe.CooldownReason)
		}
	case EffectAuthStrike:
		if state != nil {
			if n, err := state.CountAuthFailure(ctx, accID, t.TokenRefusalWindow); err == nil && n >= t.TokenRefusalThreshold {
				msg := fmt.Sprintf("Studio rejected %d freshly signed tokens in a row", n)
				if markErrFn != nil {
					markErrFn(ctx, accID, msg)
				} else {
					_ = accounts.SetStatus(ctx, accID, SunoAccountStatusError, msg)
				}
			}
		}
	case EffectMarkError:
		if markErrFn != nil {
			markErrFn(ctx, accID, fe.Message)
		} else {
			_ = accounts.SetStatus(ctx, accID, SunoAccountStatusError, fe.Message)
		}
	case EffectBlockOperation:
		if state != nil {
			for _, op := range operations {
				if op = strings.TrimSpace(op); op != "" {
					_ = state.MarkOperationUnsupported(ctx, accID, op)
				}
			}
		}
		if planHealFn != nil {
			planHealFn(ctx, acc)
		}
	case EffectBlockModel:
		if state != nil && actualMV != "" {
			_ = state.MarkModelUnsupported(ctx, accID, actualMV)
		}
	}
}

// applyAccountEffect mutates account health or runtime capability blocks based
// on the classified failure. It never overwrites the admin's configured
// suno_accounts.models or model_mapping in Postgres.
func (uc *SunoGatewayUsecase) applyAccountEffect(ctx context.Context, acc *SunoAccount, route SunoGatewayRoute, fe *SunoFailoverError) {
	if fe == nil || acc == nil {
		return
	}
	actualMV := ""
	if fe.Effect == EffectBlockModel {
		actualMV, _ = ResolveAccountModel(acc, route.Model, route.RequiredModel)
		if actualMV == "" {
			actualMV = strings.TrimSpace(route.RequiredModel)
		}
	}
	ops := route.PlanBlockKeys()
	if len(fe.BlockOperations) > 0 {
		ops = fe.BlockOperations
	}
	applySunoAccountEffect(
		ctx,
		uc.accounts,
		uc.state,
		uc.now(),
		uc.currentTuning(ctx),
		acc,
		ops,
		actualMV,
		fe,
		uc.coolOutOfCredits,
		uc.markError,
		uc.triggerPlanBillingHeal,
	)
}

// modelBlockedAtRuntime reports whether Suno has refused the Studio model on
// the account within the block window (suno_unsupported_model:{accountID}).
func modelBlockedAtRuntime(ctx context.Context, state SunoAccountStateRepo, accID uuid.UUID, studioModel string) bool {
	if state == nil || strings.TrimSpace(studioModel) == "" {
		return false
	}
	blocked, err := state.UnsupportedModels(ctx, accID)
	if err != nil || len(blocked) == 0 {
		return false
	}
	return slices.ContainsFunc(blocked, func(m string) bool {
		return strings.EqualFold(strings.TrimSpace(m), strings.TrimSpace(studioModel))
	})
}
