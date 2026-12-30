package biz

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"testing"
)

// The bodies are the ones Studio answered with on 2026-11-26 / 2026-11-28.
func TestClassifyUpstreamFailure(t *testing.T) {
	ok := func(fe *SunoFailoverError, wantType string, wantFailover bool, wantEffect AccountEffect) {
		t.Helper()
		if fe.ErrType != wantType || fe.ShouldFailover() != wantFailover || fe.Effect != wantEffect {
			t.Errorf("error = %+v; want type %s, failover %v, effect %s", fe, wantType, wantFailover, wantEffect)
		}
		if fe.Message == "" {
			t.Errorf("error carries no message")
		}
	}

	t.Run("the gateway's own answers", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"Upstream requires CAPTCHA but captcha solver is disabled","code":"captcha_required"}`))
		ok(fe, UsageErrCaptcha, false, EffectNone)
		if fe.RetryableLater || fe.Action == ActionRequeue {
			t.Errorf("a solver that is off will not come back by itself: %+v", fe)
		}
		fe = classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"Failed to solve upstream CAPTCHA","code":"captcha_solve_failed"}`))
		ok(fe, UsageErrCaptcha, false, EffectNone)
		if !fe.RetryableLater || fe.Action != ActionRequeue {
			t.Errorf("a solver that failed just now may work in a minute: %+v", fe)
		}
		fe = classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"object store unavailable","code":"storage_unavailable"}`))
		ok(fe, UsageErrUpstreamError, false, EffectNone)
		if !fe.RetryableLater || fe.Action != ActionRequeue {
			t.Errorf("a store that failed just now may work in a minute: %+v", fe)
		}
		fe = classifyUpstreamFailure(http.StatusNotImplemented, []byte(`{"error":"not written","code":"not_implemented"}`))
		ok(fe, UsageErrUpstreamError, false, EffectNone)
		if fe.RetryableLater || fe.Action == ActionRequeue {
			t.Errorf("an operation that was never written will not appear: %+v", fe)
		}
	})

	t.Run("401 is counted against the account", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusUnauthorized, []byte(`{"error":"expired","code":"unauthorized"}`))
		ok(fe, UsageErrAuthFailed, true, EffectAuthStrike)
	})

	t.Run("a plan without the feature is remembered, not punished", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusForbidden, []byte(`{"error":"This feature isn't available on your current plan. (User does not have access to this feature.)","code":"forbidden"}`))
		ok(fe, UsageErrNoAccount, true, EffectBlockOperation)
		if fe.Scope != ScopeAccountCapability || fe.CountsAgainstAccount() {
			t.Errorf("capability mismatch should not count against account health: %+v", fe)
		}
	})

	t.Run("a plan without the model fails over and blocks (account, model) without health penalty", func(t *testing.T) {
		for _, status := range []int{http.StatusForbidden, http.StatusPaymentRequired, http.StatusBadRequest} {
			fe := classifyUpstreamFailure(status, []byte(`{"error":"You don't have access to this model. Upgrade your plan to use it. (You don't have access to this model.)","code":"forbidden"}`))
			ok(fe, UsageErrNoAccount, true, EffectBlockModel)
			if fe.Scope != ScopeAccountCapability || fe.CountsAgainstAccount() || fe.RetryableLater {
				t.Errorf("status=%d: unexpected model-denied error %+v", status, fe)
			}
		}
	})

	t.Run("a preview clip is refused for everyone", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusForbidden, []byte(`{"error":"You don't have permission to use this song. (Cannot create remixes from preview clips)","code":"forbidden"}`))
		ok(fe, UsageErrBadRequest, false, EffectNone)
	})

	t.Run("preview_unresolved fails over in-round without delayed requeue", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusBadGateway, []byte(`{"error":"could not tell samples apart","code":"`+SunoCodePreviewUnresolved+`"}`))
		ok(fe, UsageErrUpstreamError, true, EffectNone)
		if fe.Scope != ScopeAccountCapability || fe.CountsAgainstAccount() || fe.RetryableLater {
			t.Fatalf("preview_unresolved = %+v; want ScopeAccountCapability, RetryableLater=false", fe)
		}
	})

	t.Run("another 403 is the client's", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusForbidden, []byte(`{"error":"Not allowed.","code":"forbidden"}`))
		ok(fe, UsageErrBadRequest, false, EffectNone)
	})

	t.Run("429 cools the account down", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusTooManyRequests, []byte(`{"error":"slow down","code":"rate_limited"}`))
		ok(fe, UsageErrRateLimited, true, EffectCooldown)
		if fe.CooldownReason != cooldownRateLimited || !fe.RetryableLater {
			t.Errorf("cooldown reason = %q retryable=%v; want %q true", fe.CooldownReason, fe.RetryableLater, cooldownRateLimited)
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
			{"422 in so many words", http.StatusUnprocessableEntity, `{"detail":"Insufficient credits"}`},
			{"500 in so many words", http.StatusInternalServerError, `{"detail":"Insufficient credits"}`},
			{"400 in so many words", http.StatusBadRequest, `{"detail":"not enough credits for this"}`},
		} {
			fe := classifyUpstreamFailure(tc.status, []byte(tc.body))
			ok(fe, UsageErrOutOfCredits, true, EffectCooldown)
			if fe.CooldownReason != cooldownOutOfCredits {
				t.Errorf("%s: cooldown reason = %q; want %q", tc.name, fe.CooldownReason, cooldownOutOfCredits)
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
			fe := classifyUpstreamFailure(tc.status, []byte(tc.body))
			wantEffect := EffectNone
			if tc.status == http.StatusTooManyRequests {
				wantEffect = EffectCooldown
			}
			if fe.ErrType != tc.want || fe.Effect != wantEffect {
				t.Errorf("%s: error = %+v; want %s with effect %s", tc.name, fe, tc.want, wantEffect)
			}
		}
	})

	t.Run("other 5xx cools the account down", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusBadGateway, []byte(`{"detail":"Something about your request isn't quite right."}`))
		ok(fe, UsageErrUpstreamError, true, EffectCooldown)
		if fe.CooldownReason != cooldownUpstream {
			t.Errorf("cooldown reason = %q; want %q", fe.CooldownReason, cooldownUpstream)
		}
	})

	t.Run("the client's own faults", func(t *testing.T) {
		ok(classifyUpstreamFailure(http.StatusUnprocessableEntity, []byte(`{"detail":[{"loc":["body","params","task"],"msg":"Input should be 'extend'"}]}`)), UsageErrContentRejected, false, EffectNone)
		ok(classifyUpstreamFailure(http.StatusBadRequest, []byte(`{"error":"flagged by moderation"}`)), UsageErrContentRejected, false, EffectNone)
		ok(classifyUpstreamFailure(http.StatusBadRequest, []byte(`{"error":"end_s must be greater than start_s"}`)), UsageErrBadRequest, false, EffectNone)
		ok(classifyUpstreamFailure(http.StatusNotFound, []byte(`{"error":"Audio clip not found","code":"not_found"}`)), UsageErrBadRequest, false, EffectNone)
	})

	t.Run("a voice that has no room moves on", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusConflict, []byte(`{"error":"voice slots full","code":"voice_slots_full"}`))
		ok(fe, UsageErrNoAccount, true, EffectNone)
		if fe.CountsAgainstAccount() {
			t.Errorf("voice_slots_full must not count against account health: %+v", fe)
		}
	})

	t.Run("Cloudflare WAF challenge fails over, retries, and cools down", func(t *testing.T) {
		fe := classifyUpstreamFailure(http.StatusServiceUnavailable, []byte(`{"error":"Upstream request was challenged by Cloudflare WAF","code":"waf_challenge"}`))
		ok(fe, UsageErrUpstreamError, true, EffectCooldown)
		if !fe.RetryableLater || fe.CooldownReason != cooldownUpstream {
			t.Errorf("waf challenge error = %+v; want retryable=true and reason=%q", fe, cooldownUpstream)
		}
	})
}

func TestClassifyTokenFailure(t *testing.T) {
	unsealErr := fmt.Errorf("%w: cipher: message authentication failed", ErrSunoCredentialUnsealFailed)
	if errors.Is(unsealErr, ErrSunoInvalidCredentials) {
		t.Fatalf("ErrSunoCredentialUnsealFailed must be distinct from ErrSunoInvalidCredentials")
	}
	fe := classifyTokenFailure(unsealErr)
	if fe.ShouldFailover() || !fe.RetryableLater || fe.Effect != EffectNone || fe.Action != ActionRequeue {
		t.Errorf("credential unseal failure: %+v; want ActionRequeue, RetryableLater=true, EffectNone", fe)
	}
	if fe := classifyTokenFailure(ErrSunoCredentialUnsealFailed.WithCause(errors.New("cipher"))); fe.Effect != EffectNone || fe.ShouldFailover() {
		t.Errorf("proxy password unseal failure: %+v; want no effect and no failover", fe)
	}

	lockTimeoutErr := fmt.Errorf("%w: %w", ErrSunoRefreshLockTimeout, ErrSunoTokenRefreshFailed)
	fe = classifyTokenFailure(lockTimeoutErr)
	if !fe.ShouldFailover() || !fe.RetryableLater || fe.Effect != EffectNone || fe.CountsAgainstAccount() {
		t.Errorf("refresh lock timeout: %+v; want failover=true, retryable=true, EffectNone, ScopeGateway", fe)
	}

	revoked := fmt.Errorf("%w: %w: %w", ErrSunoTokenRevoked, ErrSunoTokenRefreshFailed, errors.New("session revoked"))
	if !errors.Is(revoked, ErrSunoTokenRevoked) || !errors.Is(revoked, ErrSunoTokenRefreshFailed) {
		t.Fatalf("a revoked session should be both revoked and a refresh failure")
	}
	fe = classifyTokenFailure(revoked)
	if !fe.ShouldFailover() || fe.Effect != EffectNone {
		t.Errorf("a revoked session: %+v; want failover and no effect (token provider set error)", fe)
	}

	failed := fmt.Errorf("%w: %w", ErrSunoTokenRefreshFailed, errors.New("clerk 503"))
	if errors.Is(failed, ErrSunoTokenRevoked) {
		t.Fatalf("a failed refresh was taken for a revoked session")
	}
	fe = classifyTokenFailure(failed)
	if !fe.ShouldFailover() || fe.Effect != EffectCooldown || fe.CooldownReason != cooldownTokenRefresh {
		t.Errorf("a failed refresh: %+v; want a cooldown %q", fe, cooldownTokenRefresh)
	}

	fe = classifyTokenFailure(ErrSunoProxyInvalid)
	if fe.ErrType != UsageErrNetwork || !fe.ShouldFailover() || fe.Effect != EffectCooldown || fe.CooldownReason != cooldownProxyInvalid {
		t.Errorf("a broken proxy: %+v; want network and a cooldown %q", fe, cooldownProxyInvalid)
	}

	fe = classifyTokenFailure(ErrSunoInvalidCredentials)
	if fe.Effect != EffectMarkError {
		t.Errorf("credentials that cannot be read: %+v; want EffectMarkError", fe)
	}

	fe = classifyTokenFailure(errors.New("pq: connection reset"))
	if !fe.ShouldFailover() || fe.Effect != EffectNone {
		t.Errorf("a database error: %+v; want failover and no effect", fe)
	}

	fe = classifyTransportFailure(errors.New("unexpected EOF"))
	if fe.ErrType != UsageErrNetwork || !fe.ShouldFailover() || fe.Effect != EffectCooldown || fe.CooldownReason != cooldownNetwork {
		t.Errorf("a transport error: %+v; want network and a cooldown %q", fe, cooldownNetwork)
	}
}

func TestClassifySunoErrorDoesNotTreatUnknownOrMediaInvalidAsTransport(t *testing.T) {
	// 1. ErrSunoMediaInvalid must be ActionStop + EffectNone (never cool down or failover).
	mediaErr := fmt.Errorf("%w: suno decrypt: plaintext is not a recognized audio container", ErrSunoMediaInvalid)
	fe := classifySunoError(mediaErr)
	if fe.Action != ActionStop || fe.Effect != EffectNone || fe.Scope != ScopeRequest || fe.RetryableLater {
		t.Fatalf("ErrSunoMediaInvalid = %+v; want ActionStop/EffectNone/ScopeRequest/RetryableLater=false", fe)
	}

	// 2. Unrecognized errors are never blamed on an account, and never taken
	// for a final answer: they may be a network fault whose type got lost.
	unknown := errors.New("unexpected json decode mismatch")
	fe = classifySunoError(unknown)
	if fe.Action != ActionRequeue || fe.Effect != EffectNone || fe.Scope != ScopeGateway || !fe.RetryableLater || fe.CountsAgainstAccount() {
		t.Fatalf("unknown error = %+v; want ActionRequeue/EffectNone/ScopeGateway/RetryableLater=true", fe)
	}

	// 3. Genuine transport/network errors still classify as transport failure
	// (cooldown + failover), including those the driver marks ErrSunoTransport
	// because their own type (an HTTP/2 stream reset mid-body) is not a net.Error.
	transportCases := []error{
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
		&url.Error{Op: "Get", URL: "https://studio-api.prod.suno.com", Err: errors.New("tls handshake timeout")},
		fmt.Errorf("read body: %w", io.ErrUnexpectedEOF),
		fmt.Errorf("socket: %w", syscall.ECONNRESET),
		fmt.Errorf("%w: read response body: %w", ErrSunoTransport, errors.New("stream error: stream ID 3; INTERNAL_ERROR")),
	}
	for _, err := range transportCases {
		fe := classifySunoError(err)
		if fe.Stage != StageTransport || fe.Scope != ScopeAccount || !fe.ShouldFailover() || fe.Effect != EffectCooldown || fe.CooldownReason != cooldownNetwork {
			t.Errorf("transport err %v = %+v; want StageTransport/ScopeAccount/ActionFailover/EffectCooldown(network)", err, fe)
		}
	}
}

func TestClassifyWAVRejectionAndCDNFailuresAreNotTheAccounts(t *testing.T) {
	// An unexplained WAV refusal is tried again on the same account, which is
	// neither cooled down nor charged a failure, although it comes as a 502.
	fe := classifySunoError(&SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: SunoCodeWAVExportRejected, Message: `suno download/authorize rejected: reason="service_busy"`})
	if fe.Scope != ScopeGateway || fe.Action != ActionRequeue || fe.Effect != EffectNone || fe.CountsAgainstAccount() || !fe.RetryableLater {
		t.Fatalf("wav_export_rejected = %+v; want ScopeGateway/ActionRequeue/EffectNone/RetryableLater", fe)
	}

	// A CDN fault is tried again later, not through the rest of the pool (the
	// CDN is the same for every account), and penalises no account.
	for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable} {
		fe := classifySunoError(&SunoUpstreamError{StatusCode: status, Code: SunoCodeMediaDownloadFailed, Message: "suno media download status"})
		if fe.Scope != ScopeGateway || fe.Action != ActionRequeue || fe.Effect != EffectNone || fe.CountsAgainstAccount() || !fe.RetryableLater {
			t.Errorf("CDN %d = %+v; want ScopeGateway/ActionRequeue/EffectNone/RetryableLater", status, fe)
		}
	}
	// Any other CDN refusal (media gone, signed URL refused, bad range) is the
	// same on every account and every try.
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusRequestedRangeNotSatisfiable} {
		fe := classifySunoError(&SunoUpstreamError{StatusCode: status, Code: SunoCodeMediaDownloadFailed, Message: "suno media download status"})
		if fe.Action != ActionStop || fe.Effect != EffectNone || fe.CountsAgainstAccount() || fe.RetryableLater {
			t.Errorf("CDN %d = %+v; want ActionStop/EffectNone/RetryableLater=false", status, fe)
		}
	}
}

func TestClassifyUpstreamTimeoutFailsOverAndCoolsDown(t *testing.T) {
	fe := classifyUpstreamFailure(http.StatusGatewayTimeout, []byte(`{"error":"Timed out waiting for uploaded audio processing","code":"upstream_timeout"}`))
	if fe.Scope != ScopeAccount || fe.Action != ActionFailover || fe.Effect != EffectCooldown || fe.CooldownReason != cooldownUpstream || !fe.RetryableLater {
		t.Fatalf("upstream_timeout = %+v; want ScopeAccount/ActionFailover/EffectCooldown(upstream_error)/RetryableLater=true", fe)
	}
	if fe.StatusCode != http.StatusGatewayTimeout || fe.UpstreamCode != "upstream_timeout" {
		t.Fatalf("upstream_timeout status/code = (%d, %q); want (504, upstream_timeout)", fe.StatusCode, fe.UpstreamCode)
	}
}
