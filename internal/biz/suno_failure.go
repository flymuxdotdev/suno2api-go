package biz

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-kratos/kratos/v3/log"
)

// How a failed attempt is judged, and what the judgement does to the account
// that made it.
//
// A cooldown and an error are different things. A cooldown is a time after
// which the account is tried again; an error stays until someone or
// something proves the account works. Only a refusal that says the session
// itself is dead may set an error. Everything else, however badly it went,
// cools the account down or leaves it alone.

// failurePenalty is what a failed attempt does to the account.
type failurePenalty int

const (
	// penaltyNone: the fault is not the account's, or is already on record.
	penaltyNone failurePenalty = iota
	// penaltyCooldown: leave the account alone for a while.
	penaltyCooldown
	// penaltyAuthStrike: Studio refused a freshly signed token. The refusals
	// are counted, and only the third in a row is an error: one can be a
	// hiccup. The account is not cooled down in between, which would space
	// the three out by the cooldown, and every request already moves on to
	// another account. The count is SunoTuning's to set.
	penaltyAuthStrike
	// penaltyMarkError: the account cannot work until its credentials are
	// fixed.
	penaltyMarkError
	// penaltyOpUnsupported: the account's plan does not offer an operation.
	// It is remembered, so the operation is not sent there again.
	penaltyOpUnsupported
)

// failureVerdict is the judgement of one failed attempt.
type failureVerdict struct {
	// errType and msg go to the usage log and, when nothing else can be
	// tried, to the client.
	errType string
	msg     string
	// failover says another account may do better.
	failover bool
	// retryable says the fault is the gateway's own and may pass: the work
	// is tried again later instead of being given up.
	retryable bool
	penalty   failurePenalty
	// reason is what a cooldown is written beside on the account. How long
	// that cooldown lasts is the tuning's to say.
	reason string
}

// What is written beside a cooldown.
const (
	cooldownRateLimited  = "rate_limited"
	cooldownOutOfCredits = "out_of_credits"
	cooldownUpstream     = "upstream_error"
	cooldownNetwork      = "network"
	cooldownTokenRefresh = "auth_refresh_failed"
	cooldownProxyInvalid = "proxy_invalid"
)

// gatewayErrorCodes are the codes the driver answers with itself, when the
// request never became Suno's problem.
var gatewayErrorCodes = map[string]bool{
	"captcha_required":     true,
	"captcha_solve_failed": true,
	"storage_unavailable":  true,
	"storage_error":        true,
	"not_implemented":      true,
}

// voiceSlotsFullCode is the code a driver answers with when the account
// cannot hold another voice persona.
const voiceSlotsFullCode = "voice_slots_full"

// SunoCodePreviewUnresolved is the code a driver answers with when Suno
// answered a generation with more clips than were asked for and its samples
// could not be told apart. Nothing of the answer is recorded or charged.
const SunoCodePreviewUnresolved = "preview_unresolved"

// SunoCodeWAFChallenge is the code a driver answers with when Cloudflare WAF
// challenges a Studio request instead of forwarding it to Suno.
const SunoCodeWAFChallenge = "waf_challenge"

// planLacksFeature and sourceIsPreview are Studio's own words for two
// refusals that are about what an account or a clip is, not about its
// health. Both were answered on 2026-11-26.
const (
	planLacksFeature = "isn't available on your current plan"
	sourceIsPreview  = "preview clip"
)

// creditPhrases say an account has no credits left. Matched whole, so that
// "insufficient permissions" is not taken for it.
var creditPhrases = []string{"insufficient credit", "out of credits", "enough credits", "credit balance"}

// classifyUpstreamFailure judges a refused request by what the driver
// answered: the code first, then the status, and the words only where the
// status alone cannot tell.
func classifyUpstreamFailure(status int, body []byte) failureVerdict {
	msg := extractUpstreamMessage(status, body)
	lower := strings.ToLower(msg)
	v := failureVerdict{errType: UsageErrBadRequest, msg: msg}

	code := upstreamErrorCode(body)
	switch {
	case gatewayErrorCodes[code]:
		return classifyGatewayError(code, msg)
	case status == http.StatusConflict && code == voiceSlotsFullCode:
		// The account is healthy, it only has no room for another voice:
		// try the next one without holding this against it.
		v.errType, v.failover = UsageErrNoAccount, true
	case code == SunoCodePreviewUnresolved:
		// Suno made the clips; the gateway could not sort them. Another
		// account may be answered plainly, and this one did nothing wrong.
		v.errType, v.failover = UsageErrUpstreamError, true
	case code == SunoCodeWAFChallenge:
		// Cloudflare WAF challenged this account/proxy IP: fail over to
		// another account, mark retryable, and cool this one down briefly.
		v.errType, v.failover, v.retryable, v.penalty = UsageErrUpstreamError, true, true, penaltyCooldown
		v.reason = cooldownUpstream
	case status == http.StatusUnauthorized:
		v.errType, v.failover, v.penalty = UsageErrAuthFailed, true, penaltyAuthStrike
	case status == http.StatusForbidden && strings.Contains(lower, planLacksFeature):
		v.errType, v.failover, v.penalty = UsageErrNoAccount, true, penaltyOpUnsupported
	case status == http.StatusForbidden && strings.Contains(lower, sourceIsPreview):
		// The clip is a preview, which nobody may work from: another
		// account would be told the same.
	case status == http.StatusTooManyRequests:
		v.errType, v.failover, v.penalty = UsageErrRateLimited, true, penaltyCooldown
		v.reason = cooldownRateLimited
	case status == http.StatusPaymentRequired || mentionsCredits(status, lower):
		v.errType, v.failover, v.penalty = UsageErrOutOfCredits, true, penaltyCooldown
		v.reason = cooldownOutOfCredits
	case status >= 500:
		v.errType, v.failover, v.penalty = UsageErrUpstreamError, true, penaltyCooldown
		v.reason = cooldownUpstream
	case status == http.StatusUnprocessableEntity || strings.Contains(lower, "moderation") ||
		strings.Contains(lower, "flagged") || strings.Contains(lower, "artist"):
		v.errType = UsageErrContentRejected
	}
	return v
}

// mentionsCredits says whether Suno's words mean the account ran out of
// credits. They are only read where that is a thing Suno says: a 404 or a
// 429 that happens to mention credits is still a 404 or a 429.
func mentionsCredits(status int, lower string) bool {
	if status != http.StatusBadRequest && status != http.StatusForbidden &&
		status != http.StatusConflict && status != http.StatusUnprocessableEntity && status < 500 {
		return false
	}
	for _, phrase := range creditPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// classifyGatewayError judges an answer the driver made itself. Nothing in
// it is the account's fault, so no other account is tried: it would be told
// the same.
func classifyGatewayError(code, msg string) failureVerdict {
	v := failureVerdict{errType: UsageErrUpstreamError, msg: msg}
	switch code {
	case "captcha_required", "captcha_solve_failed":
		v.errType = UsageErrCaptcha
	}
	// A solver or a store that failed just now may work in a minute. A
	// solver that is off, or an operation that was never written, will not.
	v.retryable = code == "captcha_solve_failed" || code == "storage_unavailable" || code == "storage_error"
	return v
}

// classifyTokenFailure judges a request that failed before it was sent
// because the account's token could not be had. It keeps the account's
// health apart from the health of everything around it: Clerk, the proxy
// and the database.
func classifyTokenFailure(err error) failureVerdict {
	v := failureVerdict{errType: UsageErrAuthFailed, msg: err.Error(), failover: true}
	switch {
	case errors.Is(err, ErrSunoCredentialUnsealFailed):
		// Decryption failed with this replica's auth.secret_key. This is a
		// local replica misconfiguration, never an account fault: do not
		// failover-poison or mark shared DB accounts as error.
		log.Error("suno credentials failed to unseal on this replica; refusing to penalize shared account", "err", err)
		v.failover = false
		// A queued submission waits: the next try may run on a replica
		// that has the right key.
		v.retryable = true
		v.penalty = penaltyNone
	case errors.Is(err, ErrSunoTokenRevoked):
		// The token provider already set the account to error.
	case errors.Is(err, ErrSunoInvalidCredentials):
		v.penalty, v.reason = penaltyMarkError, "credentials could not be read"
	case errors.Is(err, ErrSunoProxyInvalid):
		v.errType, v.penalty, v.reason = UsageErrNetwork, penaltyCooldown, cooldownProxyInvalid
	case errors.Is(err, ErrSunoRefreshLockTimeout):
		// Another replica still holds the refresh lock: try another account
		// and allow retry without penalizing this one.
		v.retryable = true
	case errors.Is(err, ErrSunoTokenRefreshFailed):
		v.penalty, v.reason = penaltyCooldown, cooldownTokenRefresh
	}
	return v
}

// classifyTransportFailure judges a request that could not be delivered.
// The cause is not known to be the account's, so it is left alone only
// briefly.
func classifyTransportFailure(err error) failureVerdict {
	return failureVerdict{
		errType: UsageErrNetwork, msg: err.Error(), failover: true,
		penalty: penaltyCooldown, reason: cooldownNetwork,
	}
}

// upstreamErrorCode returns the code of a driver's error body.
func upstreamErrorCode(body []byte) string {
	var parsed struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Code)
}

func extractUpstreamMessage(status int, body []byte) string {
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		for _, s := range []string{parsed.Message, parsed.Detail, parsed.Error} {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	if len(body) > 0 {
		return trimErr(string(body))
	}
	return fmt.Sprintf("upstream HTTP %d", status)
}
