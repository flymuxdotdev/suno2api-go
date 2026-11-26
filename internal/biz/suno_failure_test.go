package biz

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

// The bodies are the ones Studio answered with on 2026-11-26.
func TestClassifyUpstreamFailure(t *testing.T) {
	ok := func(v failureVerdict, wantType string, wantFailover bool, wantPenalty failurePenalty) {
		t.Helper()
		if v.errType != wantType || v.failover != wantFailover || v.penalty != wantPenalty {
			t.Errorf("verdict = %+v; want type %s, failover %v, penalty %d", v, wantType, wantFailover, wantPenalty)
		}
		if v.msg == "" {
			t.Errorf("verdict carries no message")
		}
	}

	t.Run("the gateway's own answers", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"Upstream requires CAPTCHA but captcha solver is disabled","code":"captcha_required"}`))
		ok(v, UsageErrCaptcha, false, penaltyNone)
		if v.retryable {
			t.Errorf("a solver that is off will not come back by itself: %+v", v)
		}
		v = classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"Failed to solve upstream CAPTCHA","code":"captcha_solve_failed"}`))
		ok(v, UsageErrCaptcha, false, penaltyNone)
		if !v.retryable {
			t.Errorf("a solver that failed just now may work in a minute: %+v", v)
		}
		v = classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"object store unavailable","code":"storage_unavailable"}`))
		ok(v, UsageErrUpstreamError, false, penaltyNone)
		if !v.retryable {
			t.Errorf("a store that failed just now may work in a minute: %+v", v)
		}
		v = classifyUpstreamFailure(http.StatusNotImplemented, []byte(`{"error":"not written","code":"not_implemented"}`))
		ok(v, UsageErrUpstreamError, false, penaltyNone)
		if v.retryable {
			t.Errorf("an operation that was never written will not appear: %+v", v)
		}
	})

	t.Run("401 is counted against the account", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusUnauthorized, []byte(`{"error":"expired","code":"unauthorized"}`))
		ok(v, UsageErrAuthFailed, true, penaltyAuthStrike)
	})

	t.Run("a plan without the feature is remembered, not punished", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusForbidden, []byte(`{"error":"This feature isn't available on your current plan. (User does not have access to this feature.)","code":"forbidden"}`))
		ok(v, UsageErrNoAccount, true, penaltyOpUnsupported)
	})

	t.Run("a preview clip is refused for everyone", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusForbidden, []byte(`{"error":"You don't have permission to use this song. (Cannot create remixes from preview clips)","code":"forbidden"}`))
		ok(v, UsageErrBadRequest, false, penaltyNone)
	})

	t.Run("another 403 is the client's", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusForbidden, []byte(`{"error":"Not allowed.","code":"forbidden"}`))
		ok(v, UsageErrBadRequest, false, penaltyNone)
	})

	t.Run("429 cools for two minutes", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusTooManyRequests, []byte(`{"error":"slow down","code":"rate_limited"}`))
		ok(v, UsageErrRateLimited, true, penaltyCooldown)
		if v.cooldown != sunoCooldownRateLimit || v.reason != cooldownRateLimited {
			t.Errorf("cooldown = %s %q; want %s %q", v.cooldown, v.reason, sunoCooldownRateLimit, cooldownRateLimited)
		}
	})

	t.Run("out of credits", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{"402", http.StatusPaymentRequired, `{"detail":"Payment required"}`},
			{"403 in so many words", http.StatusForbidden, `{"detail":"You have run out of credits"}`},
			{"500 in so many words", http.StatusInternalServerError, `{"detail":"Insufficient credits"}`},
			{"400 in so many words", http.StatusBadRequest, `{"detail":"not enough credits for this"}`},
		} {
			v := classifyUpstreamFailure(tc.status, []byte(tc.body))
			ok(v, UsageErrOutOfCredits, true, penaltyCooldown)
			if v.cooldown != sunoCooldownCredits || v.reason != cooldownOutOfCredits {
				t.Errorf("%s: cooldown = %s %q; want %s %q", tc.name, v.cooldown, v.reason, sunoCooldownCredits, cooldownOutOfCredits)
			}
		}
	})

	t.Run("credits are only read where Suno says them", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			body   string
			want   string
		}{
			{"insufficient permissions", http.StatusForbidden, `{"error":"insufficient permissions"}`, UsageErrBadRequest},
			{"a 404 that mentions credits", http.StatusNotFound, `{"error":"no credits route here"}`, UsageErrBadRequest},
			{"a 429 that mentions credits", http.StatusTooManyRequests, `{"error":"credit rate limited"}`, UsageErrRateLimited},
			{"a 422 that mentions credits", http.StatusUnprocessableEntity, `{"detail":"credits"}`, UsageErrContentRejected},
		} {
			v := classifyUpstreamFailure(tc.status, []byte(tc.body))
			// A 429 is still a 429: it cools for the rate limit, never for
			// the credits its words happen to mention.
			wantPenalty := penaltyNone
			if tc.status == http.StatusTooManyRequests {
				wantPenalty = penaltyCooldown
			}
			if v.errType != tc.want || v.penalty != wantPenalty {
				t.Errorf("%s: verdict = %+v; want %s with penalty %d", tc.name, v, tc.want, wantPenalty)
			}
		}
	})

	t.Run("other 5xx cools for a minute", func(t *testing.T) {
		v := classifyUpstreamFailure(http.StatusBadGateway, []byte(`{"detail":"Something about your request isn't quite right."}`))
		ok(v, UsageErrUpstreamError, true, penaltyCooldown)
		if v.cooldown != sunoCooldownUpstream || v.reason != cooldownUpstream {
			t.Errorf("cooldown = %s %q; want %s %q", v.cooldown, v.reason, sunoCooldownUpstream, cooldownUpstream)
		}
	})

	t.Run("the client's own faults", func(t *testing.T) {
		ok(classifyUpstreamFailure(http.StatusUnprocessableEntity, []byte(`{"detail":[{"loc":["body","params","task"],"msg":"Input should be 'extend'"}]}`)), UsageErrContentRejected, false, penaltyNone)
		ok(classifyUpstreamFailure(http.StatusBadRequest, []byte(`{"error":"flagged by moderation"}`)), UsageErrContentRejected, false, penaltyNone)
		ok(classifyUpstreamFailure(http.StatusBadRequest, []byte(`{"error":"end_s must be greater than start_s"}`)), UsageErrBadRequest, false, penaltyNone)
		ok(classifyUpstreamFailure(http.StatusNotFound, []byte(`{"error":"Audio clip not found","code":"not_found"}`)), UsageErrBadRequest, false, penaltyNone)
	})

	t.Run("a voice that has no room moves on", func(t *testing.T) {
		ok(classifyUpstreamFailure(http.StatusConflict, []byte(`{"error":"voice slots full","code":"voice_slots_full"}`)), UsageErrNoAccount, true, penaltyNone)
	})
}

func TestClassifyTokenFailure(t *testing.T) {
	revoked := fmt.Errorf("%w: %w: %w", ErrSunoTokenRevoked, ErrSunoTokenRefreshFailed, errors.New("session revoked"))
	// A Kratos error equals another with its code and reason: the two must
	// be told apart, or a hiccup would end an account.
	if !errors.Is(revoked, ErrSunoTokenRevoked) || !errors.Is(revoked, ErrSunoTokenRefreshFailed) {
		t.Fatalf("a revoked session should be both revoked and a refresh failure")
	}
	v := classifyTokenFailure(revoked)
	if !v.failover || v.penalty != penaltyNone {
		t.Errorf("a revoked session: %+v; want failover and no penalty, the token provider set the error", v)
	}

	failed := fmt.Errorf("%w: %w", ErrSunoTokenRefreshFailed, errors.New("clerk 503"))
	if errors.Is(failed, ErrSunoTokenRevoked) {
		t.Fatalf("a failed refresh was taken for a revoked session")
	}
	v = classifyTokenFailure(failed)
	if !v.failover || v.penalty != penaltyCooldown || v.cooldown != sunoCooldownTokenRefresh || v.reason != cooldownTokenRefresh {
		t.Errorf("a failed refresh: %+v; want a %s cooldown %q", v, sunoCooldownTokenRefresh, cooldownTokenRefresh)
	}

	v = classifyTokenFailure(ErrSunoProxyInvalid)
	if v.errType != UsageErrNetwork || !v.failover || v.penalty != penaltyCooldown || v.cooldown != sunoCooldownProxy || v.reason != cooldownProxyInvalid {
		t.Errorf("a broken proxy: %+v; want network and a %s cooldown %q", v, sunoCooldownProxy, cooldownProxyInvalid)
	}

	v = classifyTokenFailure(ErrSunoInvalidCredentials)
	if v.penalty != penaltyMarkError {
		t.Errorf("credentials that cannot be read: %+v; want the account set to error", v)
	}

	v = classifyTokenFailure(errors.New("pq: connection reset"))
	if !v.failover || v.penalty != penaltyNone {
		t.Errorf("a database error: %+v; want failover and nothing held against the account", v)
	}

	v = classifyTransportFailure(errors.New("unexpected EOF"))
	if v.errType != UsageErrNetwork || !v.failover || v.penalty != penaltyCooldown || v.cooldown != sunoCooldownUpstream {
		t.Errorf("a transport error: %+v; want network and a %s cooldown", v, sunoCooldownUpstream)
	}
}
