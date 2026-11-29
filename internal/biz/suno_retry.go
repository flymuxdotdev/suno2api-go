package biz

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// candidateResolution holds either the ordered candidate accounts for a route
// or the error describing why no candidate can be scheduled.
type candidateResolution struct {
	Candidates []*SunoAccount
	StatusCode int
	Code       string
	ErrType    string
	ErrMsg     string
	Retryable  bool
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
				return candidateResolution{
					StatusCode: http.StatusServiceUnavailable,
					Code:       "account_unavailable",
					ErrType:    UsageErrNoAccount,
					ErrMsg:     "Owning upstream account is unavailable",
					Retryable:  false,
				}
			default:
				// Only the owner can serve this route: it is held to the same
				// capability checks as any pool account, and waited for rather
				// than replaced when temporarily unavailable.
				usable, permanent := uc.ownerState(ctx, acc, groupID, route)
				if permanent != "" {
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
						Code:       "account_unavailable",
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
			return candidateResolution{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "no_eligible_account",
				ErrType:    UsageErrNoAccount,
				ErrMsg:     "No eligible upstream Suno account available",
				Retryable:  true,
			}
		}
	}

	return candidateResolution{Candidates: candidates}
}

// failoverResult summarizes the outcome of runWithFailover across candidates.
type failoverResult[T any] struct {
	Value                T
	Account              *SunoAccount
	Attempts             []SunoUsageAttempt
	LastErr              *SunoFailoverError
	AnyRetryable         bool
	SawPreviewUnresolved bool
	Succeeded            bool
}

// runWithFailover executes attemptFn across ordered candidates using unified
// failure classification, account effect application, and retry budgets:
//   - FailoverAttempts caps health failures (ScopeAccount).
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
	failoverLimit := uc.currentTuning(ctx).FailoverAttempts
	if failoverLimit <= 0 {
		failoverLimit = DefaultSunoTuning().FailoverAttempts
	}
	maxTotalAttempts := max(failoverLimit*2, 10)

	attempts := make([]SunoUsageAttempt, len(priorAttempts), len(priorAttempts)+min(len(candidates), failoverLimit))
	copy(attempts, priorAttempts)
	res := failoverResult[T]{
		Attempts: attempts,
	}
	accountFailures := 0
	roundAttempts := 0

	for _, acc := range candidates {
		res.Account = acc
		attemptStart := uc.now()
		roundAttempts++

		val, statusCode, fe := attemptFn(ctx, acc)
		durMs := uc.now().Sub(attemptStart).Milliseconds()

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

		// A cancelled context is never the account's fault.
		if ctx.Err() != nil {
			res.LastErr = fe
			return res
		}

		res.LastErr = fe
		if fe.UpstreamCode == SunoCodePreviewUnresolved {
			res.SawPreviewUnresolved = true
		}
		if fe.RetryableLater {
			res.AnyRetryable = true
		}
		if res.SawPreviewUnresolved {
			// At least one attempt already submitted and spent real credits
			// upstream; never allow another delayed requeue round.
			res.AnyRetryable = false
		}

		if fe.ShouldFailover() {
			if fe.CountsAgainstAccount() {
				_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
				accountFailures++
			}
			uc.applyAccountEffect(ctx, acc, route, fe)
		}

		if onAttempt != nil {
			onAttempt(acc, res.Attempts)
		}

		if !fe.ShouldFailover() {
			return res
		}
		if accountFailures >= failoverLimit || roundAttempts >= maxTotalAttempts {
			return res
		}
	}

	return res
}

// applyAccountEffect mutates account health or runtime capability blocks based
// on the classified failure. It never overwrites the admin's configured
// suno_accounts.models or model_mapping in Postgres.
func (uc *SunoGatewayUsecase) applyAccountEffect(ctx context.Context, acc *SunoAccount, route SunoGatewayRoute, fe *SunoFailoverError) {
	if fe == nil || acc == nil {
		return
	}
	accID := acc.ID
	t := uc.currentTuning(ctx)
	switch fe.Effect {
	case EffectCooldown:
		if fe.CooldownReason == cooldownOutOfCredits {
			uc.coolOutOfCredits(ctx, accID, t.CooldownOutOfCredits)
		} else {
			_ = uc.accounts.SetCooldown(ctx, accID, uc.now().Add(t.cooldownFor(fe.CooldownReason)), fe.CooldownReason)
		}
	case EffectAuthStrike:
		if uc.state != nil {
			if n, err := uc.state.CountAuthFailure(ctx, accID, t.TokenRefusalWindow); err == nil && n >= t.TokenRefusalThreshold {
				uc.markError(ctx, accID, fmt.Sprintf("Studio rejected %d freshly signed tokens in a row", n))
			}
		}
	case EffectMarkError:
		uc.markError(ctx, accID, fe.Message)
	case EffectBlockOperation:
		if uc.state != nil && route.Operation != "" {
			_ = uc.state.MarkOperationUnsupported(ctx, accID, route.Operation)
		}
	case EffectBlockModel:
		actualMV, _ := ResolveAccountModel(acc, route.Model, route.RequiredModel)
		if actualMV == "" {
			actualMV = strings.TrimSpace(route.RequiredModel)
		}
		if uc.state != nil && actualMV != "" {
			_ = uc.state.MarkModelUnsupported(ctx, accID, actualMV)
		}
	}
}

func (uc *SunoGatewayUsecase) isModelBlockedAtRuntime(ctx context.Context, accID uuid.UUID, studioModel string) bool {
	if uc.state == nil || strings.TrimSpace(studioModel) == "" {
		return false
	}
	blocked, err := uc.state.UnsupportedModels(ctx, accID)
	if err != nil || len(blocked) == 0 {
		return false
	}
	return slices.ContainsFunc(blocked, func(m string) bool {
		return strings.EqualFold(strings.TrimSpace(m), strings.TrimSpace(studioModel))
	})
}
