package biz

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/go-kratos/kratos/v3/log"
)

// ErrSunoMediaInvalid marks malformed, unreadable, rejected-URL, oversized, or
// undecryptable media payloads returned by upstream/CDN. A bad clip or payload
// is never an upstream account's fault and must neither cool down the account
// nor fail over across healthy accounts.
var ErrSunoMediaInvalid = errors.New("suno media invalid")

// ErrSunoTransport marks a delivery failure the driver recognised as the
// network's (for example an HTTP/2 stream reset or a TLS record error while
// reading a response body) but whose own type the gateway cannot see. It is
// classified as a transport failure like any net.Error.
var ErrSunoTransport = errors.New("suno transport failure")

// Unified failure classification for Suno upstream, token, proxy, transport,
// and local gateway errors. Every retry/failover path (sync gateway, async
// submit worker, and voice enrolment/rebuild) consumes *SunoFailoverError as
// its single source of truth instead of branching on raw status codes.

// FailureStage identifies where a failed attempt stopped.
type FailureStage string

const (
	StageToken     FailureStage = "token"
	StageTransport FailureStage = "transport"
	StageUpstream  FailureStage = "upstream"
	StageGateway   FailureStage = "gateway"
)

// FailureScope identifies who owns the fault: the request itself, the account's
// health, a mismatch between the account's capabilities/capacity and this route,
// or a gateway-local component or shared infrastructure (such as the media
// CDN), which is never an account's fault.
type FailureScope string

const (
	ScopeRequest           FailureScope = "request"
	ScopeAccount           FailureScope = "account"
	ScopeAccountCapability FailureScope = "account_capability"
	ScopeGateway           FailureScope = "gateway"
)

// FailoverAction tells the retry executor what to do next.
type FailoverAction string

const (
	ActionStop     FailoverAction = "stop"
	ActionFailover FailoverAction = "failover"
	ActionRequeue  FailoverAction = "requeue"
)

// AccountEffect describes what state mutation (if any) to record for the
// account that failed.
type AccountEffect string

const (
	EffectNone           AccountEffect = "none"
	EffectCooldown       AccountEffect = "cooldown"
	EffectAuthStrike     AccountEffect = "auth_strike"
	EffectMarkError      AccountEffect = "mark_error"
	EffectBlockOperation AccountEffect = "block_operation"
	EffectBlockModel     AccountEffect = "block_model"
)

// SunoFailoverError is the canonical typed failure produced for any failed
// attempt against Suno.
type SunoFailoverError struct {
	Stage          FailureStage
	Scope          FailureScope
	Action         FailoverAction
	Effect         AccountEffect
	CooldownReason string
	ErrType        string
	StatusCode     int
	UpstreamCode   string
	Message        string
	Response       *SunoUpstreamResponse
	// RetryableLater reports whether an async task should wait and retry after
	// all current candidates are exhausted (e.g. transient 429/5xx/WAF/gateway
	// fault) rather than failing immediately (e.g. every account in the pool
	// deterministically lacks the requested model or feature).
	RetryableLater bool
	// RetryAfter carries the rate-limit backoff duration advertised by upstream
	// (Retry-After / RateLimit-Reset headers) when present.
	RetryAfter time.Duration
	// UnchargedBeforeSubmit is true when the failure happened during a free
	// preparatory step (e.g. MIDI WAV render or 0-credit audio upload) before
	// any paid generation request was ever sent to Suno. A leased worker
	// transport failure with this flag is safely retryable/failover-eligible
	// instead of being treated as a paid submit_unknown.
	UnchargedBeforeSubmit bool
	// BlockOperations, when non-empty, overrides the outer route's
	// PlanBlockKeys() when Effect == EffectBlockOperation (e.g. blocking
	// "upload" or "cover" instead of "generate" when a MIDI cover sub-step
	// hits 403 planLacksFeature).
	BlockOperations []string
	// SharedFailure is true on follower copies of a singleflight-coalesced
	// upstream failure whose account health/effect accounting was already
	// claimed by another waiter, preventing N waiters from multiplying a
	// single upstream failure into N strikes/penalties.
	SharedFailure bool
	Cause         error
}

const (
	rateLimitRetryAfterMin   = 5 * time.Second
	rateLimitJitterBaseFloor = 2 * time.Second
	rateLimitJitterMinSpan   = 6 * time.Second
	rateLimitJitterRatio     = 0.30
)

// rateLimitCooldownJitterBounds computes the [min, max] cooldown duration for
// an upstream-advertised retryAfter so callers never wake up on the exact
// rate-limit reset boundary.
func rateLimitCooldownJitterBounds(retryAfter time.Duration) (minD, maxD time.Duration) {
	base := retryAfter
	if base < rateLimitRetryAfterMin {
		base = rateLimitRetryAfterMin
	}
	if base > sunoCooldownMax {
		base = sunoCooldownMax
	}
	extraSpan := time.Duration(float64(base) * rateLimitJitterRatio)
	if extraSpan < rateLimitJitterMinSpan {
		extraSpan = rateLimitJitterMinSpan
	}
	minD = min(base+rateLimitJitterBaseFloor, sunoCooldownMax)
	maxD = min(base+rateLimitJitterBaseFloor+extraSpan, sunoCooldownMax)
	if maxD < minD {
		maxD = minD
	}
	return minD, maxD
}

// rateLimitCooldownDuration returns the cooldown duration for a rate-limited
// account. When upstream advertised Retry-After / RateLimit-Reset, it adds
// positive random jitter on top of the clamped reset window; otherwise it falls
// back to the configured CooldownRateLimited tuning value.
func rateLimitCooldownDuration(retryAfter, fallback time.Duration) time.Duration {
	if retryAfter <= 0 {
		return fallback
	}
	minD, maxD := rateLimitCooldownJitterBounds(retryAfter)
	if maxD <= minD {
		return minD
	}
	return minD + time.Duration(rand.Int64N(int64(maxD-minD)+1))
}

func (e *SunoFailoverError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("suno upstream status %d", e.StatusCode)
	}
	return string(e.Stage) + " failure"
}

func (e *SunoFailoverError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ShouldFailover reports whether the retry executor should exclude this account
// and try the next eligible candidate.
func (e *SunoFailoverError) ShouldFailover() bool {
	return e != nil && e.Action == ActionFailover
}

// CountsAgainstAccount reports whether this failure reflects account health and
// should increment the account's failure counter and consume FailoverAttempts.
func (e *SunoFailoverError) CountsAgainstAccount() bool {
	return e != nil && e.Scope == ScopeAccount
}

// Cooldown reasons written alongside suno_accounts.cooldown_until.
const (
	cooldownRateLimited  = "rate_limited"
	cooldownOutOfCredits = "out_of_credits"
	cooldownPastDue      = "past_due"
	cooldownUpstream     = "upstream_error"
	cooldownNetwork      = "network"
	cooldownTokenRefresh = "auth_refresh_failed"
	cooldownProxyInvalid = "proxy_invalid"
)

// gatewayErrorCodes are codes emitted by the driver itself when the request
// never became Suno's fault.
var gatewayErrorCodes = map[string]bool{
	"captcha_required":        true,
	"captcha_solve_failed":    true,
	"storage_unavailable":     true,
	"storage_error":           true,
	"not_implemented":         true,
	"submit_budget_exhausted": true,
}

// voiceSlotsFullCode is the code a driver answers with when the account
// cannot hold another voice persona.
const voiceSlotsFullCode = "voice_slots_full"

// SunoCodePersonaMissing marks a generation attempt whose upstream voice
// persona no longer exists on the tried account (404 on paid accounts, or
// 403 plan-gated on free accounts confirmed missing via get-persona).
const SunoCodePersonaMissing = "persona_missing"

// isPersonaNotFoundMessage reports whether an upstream error message says the
// voice persona does not exist on the account (observed 2026-12-03:
// "Internal Server Error Persona not found" on trash-persona 500, and
// "We couldn't find that persona. (Invalid request. vox_persona not found.)"
// on generate/v2 404).
func isPersonaNotFoundMessage(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "persona not found") ||
		strings.Contains(lower, "couldn't find that persona") ||
		strings.Contains(lower, "vox_persona not found")
}

// SunoCodePoolUnavailable is the unified /v0/ and /suno/ error code returned
// with HTTP 503 whenever the gateway's account pool cannot serve a request and
// no paid submission was sent upstream, so a caller may safely fail over to
// another provider without risk of double-charging.
const SunoCodePoolUnavailable = "pool_unavailable"

// SunoCodeModelNotSupported is returned when no account in the pool supports
// the requested (or globally mapped) model (e.g. an unknown model name such as
// v6.2 or a model excluded by every account's whitelist/mapping). It is a
// non-retryable client error (400) so sync requests fail immediately and async
// tasks fail without requeuing until timeout.
const SunoCodeModelNotSupported = "model_not_supported"

// SunoCodePreviewUnresolved is the code a driver answers with when Suno
// answered a generation with more clips than were asked for and its samples
// could not be told apart. Nothing of the answer is recorded or charged.
const SunoCodePreviewUnresolved = "preview_unresolved"

// SunoCodeSubmitUnknown is the code a driver answers with when Suno took a
// generation (and its credits) but the answer gave the gateway nothing to
// track: a 2xx whose body could not be read or decoded, or one without clips.
// Another account is tried, within FailoverAttempts, and this one is not held
// to it; once a round has seen it, the task ends as submit_unknown, since a
// song may still be on its way.
const SunoCodeSubmitUnknown = "submit_unknown"

// chargedFailureCode says whether a failed attempt produced ambiguous preview
// samples that should share the failover budget without requeuing.
func chargedFailureCode(code string) bool {
	return code == SunoCodePreviewUnresolved
}

// SunoCodeWAFChallenge is the code a driver answers with when Cloudflare WAF
// challenges a Studio request instead of forwarding it to Suno.
const SunoCodeWAFChallenge = "waf_challenge"

// SunoCodeWAVExportRejected is the code a driver answers with when Studio
// refused a lossless WAV download for a reason the driver does not know.
// It may be a passing state (such as a busy service): the export is tried
// again, and neither the account nor its generations are held to it.
const SunoCodeWAVExportRejected = "wav_export_rejected"

// SunoCodeMediaDownloadFailed is the code a driver answers with when the
// media CDN refused a download. The CDN is shared by every account, so a
// refusal from it is never an account's fault, and another account would
// meet the same answer.
const SunoCodeMediaDownloadFailed = "media_download_failed"

// Studio refusal phrases observed live on 2026-11-26 / 2026-11-28.
const (
	planLacksFeature = "isn't available on your current plan"
	planLacksModel   = "don't have access to this model"
	sourceIsPreview  = "preview clip"
)

// creditPhrases say an account has no credits left. Matched whole, so that
// "insufficient permissions" is not taken for it.
var creditPhrases = []string{"insufficient credit", "out of credits", "enough credits", "credit balance"}

// classifyUpstreamFailure judges a refused driver response by code first, then
// HTTP status, and message phrases only where status alone cannot tell.
func classifyUpstreamFailure(status int, body []byte) *SunoFailoverError {
	code := upstreamErrorCode(body)
	msg := extractUpstreamMessage(status, body)
	return classifyUpstreamParts(status, code, msg)
}

func classifyUpstreamParts(status int, code, msg string) *SunoFailoverError {
	lower := strings.ToLower(msg)
	fe := &SunoFailoverError{
		Stage:        StageUpstream,
		Scope:        ScopeRequest,
		Action:       ActionStop,
		Effect:       EffectNone,
		ErrType:      UsageErrBadRequest,
		StatusCode:   status,
		UpstreamCode: code,
		Message:      msg,
	}

	switch {
	case gatewayErrorCodes[code]:
		return classifyGatewayError(status, code, msg)
	case status == http.StatusConflict && code == voiceSlotsFullCode:
		// Account is healthy; it simply has no free voice persona slot.
		fe.Scope, fe.Action, fe.ErrType = ScopeAccountCapability, ActionFailover, UsageErrNoAccount
	case code == "upstream_timeout", code == SunoCodeSubmitUnknown:
		// Availability-first failover: cool down the timed-out / unreadable
		// upstream account and fail over to healthy candidates or retry later.
		fe.Scope, fe.Action, fe.Effect = ScopeAccount, ActionFailover, EffectCooldown
		fe.CooldownReason, fe.ErrType, fe.RetryableLater = cooldownUpstream, UsageErrUpstreamError, true
	case code == SunoCodePreviewUnresolved:
		// Suno took the generation but returned indistinguishable preview
		// samples. Another account may be tried within FailoverAttempts without
		// holding this one to it; never queued again, as every attempt was charged.
		fe.Scope, fe.Action, fe.ErrType = ScopeAccountCapability, ActionFailover, UsageErrUpstreamError
	case code == SunoCodeWAFChallenge:
		fe.Scope, fe.Action, fe.Effect = ScopeAccount, ActionFailover, EffectCooldown
		fe.CooldownReason, fe.ErrType, fe.RetryableLater = cooldownUpstream, UsageErrUpstreamError, true
	case code == SunoCodeWAVExportRejected:
		// Owner-only export: try again later on the same account, without
		// cooling it down for generation.
		fe.Scope, fe.Action, fe.ErrType, fe.RetryableLater = ScopeGateway, ActionRequeue, UsageErrUpstreamError, true
	case code == SunoCodeMediaDownloadFailed:
		fe.ErrType = UsageErrUpstreamError
		if status == http.StatusTooManyRequests || status >= 500 {
			// A CDN fault. The CDN is the same for every account, so the
			// download is tried again later rather than through the rest of
			// the pool, and no account is penalised.
			fe.Scope, fe.Action, fe.RetryableLater = ScopeGateway, ActionRequeue, true
		}
		// Any other refusal (gone, signed URL refused, bad range) would be
		// the same on every account and on every try: stop.
	case status == http.StatusUnauthorized:
		fe.Scope, fe.Action, fe.Effect, fe.ErrType = ScopeAccount, ActionFailover, EffectAuthStrike, UsageErrAuthFailed
	case status == http.StatusForbidden && strings.Contains(lower, planLacksFeature):
		fe.Scope, fe.Action, fe.Effect, fe.ErrType = ScopeAccountCapability, ActionFailover, EffectBlockOperation, UsageErrNoAccount
	case isModelAccessDenied(status, lower):
		fe.Scope, fe.Action, fe.Effect, fe.ErrType = ScopeAccountCapability, ActionFailover, EffectBlockModel, UsageErrNoAccount
	case status == http.StatusForbidden && strings.Contains(lower, sourceIsPreview):
		// Preview clips cannot be remixed on any account.
	case status == http.StatusTooManyRequests:
		fe.Scope, fe.Action, fe.Effect = ScopeAccount, ActionFailover, EffectCooldown
		fe.CooldownReason, fe.ErrType, fe.RetryableLater = cooldownRateLimited, UsageErrRateLimited, true
	case status == http.StatusPaymentRequired || mentionsCredits(status, lower):
		fe.Scope, fe.Action, fe.Effect = ScopeAccount, ActionFailover, EffectCooldown
		fe.CooldownReason, fe.ErrType, fe.RetryableLater = cooldownOutOfCredits, UsageErrOutOfCredits, true
	case status >= 500:
		fe.Scope, fe.Action, fe.Effect = ScopeAccount, ActionFailover, EffectCooldown
		fe.CooldownReason, fe.ErrType, fe.RetryableLater = cooldownUpstream, UsageErrUpstreamError, true
	case status == http.StatusUnprocessableEntity || strings.Contains(lower, "moderation") ||
		strings.Contains(lower, "flagged") || strings.Contains(lower, "artist"):
		fe.ErrType = UsageErrContentRejected
	}
	return fe
}

func isModelAccessDenied(status int, lower string) bool {
	if status != http.StatusForbidden && status != http.StatusPaymentRequired && status != http.StatusBadRequest {
		return false
	}
	return strings.Contains(lower, planLacksModel)
}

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

func classifyGatewayError(status int, code, msg string) *SunoFailoverError {
	fe := &SunoFailoverError{
		Stage:        StageGateway,
		Scope:        ScopeGateway,
		Action:       ActionStop,
		Effect:       EffectNone,
		ErrType:      UsageErrUpstreamError,
		StatusCode:   status,
		UpstreamCode: code,
		Message:      msg,
	}
	switch code {
	case "captcha_required", "captcha_solve_failed":
		fe.ErrType = UsageErrCaptcha
	}
	if code == "captcha_solve_failed" || code == "storage_unavailable" || code == "storage_error" || code == "submit_budget_exhausted" {
		fe.Action = ActionRequeue
		fe.RetryableLater = true
	}
	return fe
}

// classifyTokenFailure judges a request that failed before contacting Suno
// while obtaining credentials, a Clerk JWT, or a proxy URL.
func classifyTokenFailure(err error) *SunoFailoverError {
	fe := &SunoFailoverError{
		Stage:   StageToken,
		Scope:   ScopeAccount,
		Action:  ActionFailover,
		Effect:  EffectNone,
		ErrType: UsageErrAuthFailed,
		Message: err.Error(),
		Cause:   err,
	}
	switch {
	case errors.Is(err, ErrSunoCredentialUnsealFailed):
		// Decryption failed with this replica's auth.secret_key: local
		// misconfiguration, never an account fault.
		log.Error("suno credentials failed to unseal on this replica; refusing to penalize shared account", "err", err)
		fe.Scope = ScopeGateway
		fe.Action = ActionRequeue
		fe.RetryableLater = true
	case errors.Is(err, ErrSunoTokenRevoked):
		// Token provider already marked the account as error.
	case errors.Is(err, ErrSunoInvalidCredentials):
		fe.Effect = EffectMarkError
		fe.CooldownReason = "credentials could not be read"
	case errors.Is(err, ErrSunoProxyInvalid):
		fe.ErrType = UsageErrNetwork
		fe.Effect = EffectCooldown
		fe.CooldownReason = cooldownProxyInvalid
	case errors.Is(err, ErrSunoRefreshLockTimeout):
		// Another replica holds the refresh lock: try another account without
		// penalizing this one, and allow async requeue if all are busy.
		fe.Scope = ScopeGateway
		fe.Action = ActionFailover
		fe.RetryableLater = true
	case errors.Is(err, ErrSunoTokenRefreshFailed):
		fe.Effect = EffectCooldown
		fe.CooldownReason = cooldownTokenRefresh
		fe.RetryableLater = true
	}
	return fe
}

// classifyTransportFailure judges a network/TLS/proxy delivery error.
func classifyTransportFailure(err error) *SunoFailoverError {
	return &SunoFailoverError{
		Stage:          StageTransport,
		Scope:          ScopeAccount,
		Action:         ActionFailover,
		Effect:         EffectCooldown,
		CooldownReason: cooldownNetwork,
		ErrType:        UsageErrNetwork,
		Message:        err.Error(),
		RetryableLater: true,
		Cause:          err,
	}
}

// classifySunoError classifies an arbitrary error from typed Suno client calls
// (such as voice enrolment/rebuild) through the same rules as gateway Forward.
func classifySunoError(err error) *SunoFailoverError {
	if err == nil {
		return nil
	}
	var existing *SunoFailoverError
	if errors.As(err, &existing) {
		return existing
	}
	switch {
	case errors.Is(err, ErrVoiceSlotsFull), errors.Is(err, ErrVoiceCopyEvicting):
		return &SunoFailoverError{
			Stage:          StageUpstream,
			Scope:          ScopeAccountCapability,
			Action:         ActionFailover,
			Effect:         EffectNone,
			ErrType:        UsageErrNoAccount,
			Message:        err.Error(),
			RetryableLater: true,
			Cause:          err,
		}
	case errors.Is(err, ErrVoiceVerificationRejected):
		return &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeAccountCapability,
			Action:  ActionFailover,
			Effect:  EffectNone,
			ErrType: UsageErrContentRejected,
			Message: err.Error(),
			Cause:   err,
		}
	case errors.Is(err, ErrVoiceDriverUnsupported):
		return &SunoFailoverError{
			Stage:   StageGateway,
			Scope:   ScopeAccountCapability,
			Action:  ActionFailover,
			Effect:  EffectNone,
			ErrType: UsageErrNoAccount,
			Message: err.Error(),
			Cause:   err,
		}
	case errors.Is(err, ErrVoiceClonerUnsupported):
		// The voice provider cannot take the voice: no account can, so
		// nothing is tried further, and no account is to blame.
		return &SunoFailoverError{
			Stage:   StageGateway,
			Scope:   ScopeRequest,
			Action:  ActionStop,
			Effect:  EffectNone,
			ErrType: UsageErrBadRequest,
			Message: err.Error(),
			Cause:   err,
		}
	case errors.Is(err, ErrVoiceRecordingFailed),
		errors.Is(err, ErrVoiceClonerRejected),
		errors.Is(err, ErrVoiceSampleMissing),
		errors.Is(err, ErrVoiceSampleTooShort):
		return &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeRequest,
			Action:  ActionStop,
			Effect:  EffectNone,
			ErrType: UsageErrBadRequest,
			Message: err.Error(),
			Cause:   err,
		}
	case errors.Is(err, ErrVoiceNoAccount):
		return &SunoFailoverError{
			Stage:          StageGateway,
			Scope:          ScopeGateway,
			Action:         ActionRequeue,
			Effect:         EffectNone,
			ErrType:        UsageErrNoAccount,
			Message:        err.Error(),
			RetryableLater: true,
			Cause:          err,
		}
	case errors.Is(err, ErrVoiceRecordingNotReady):
		return &SunoFailoverError{
			Stage:          StageUpstream,
			Scope:          ScopeGateway,
			Action:         ActionRequeue,
			Effect:         EffectNone,
			ErrType:        UsageErrUpstreamError,
			Message:        err.Error(),
			RetryableLater: true,
			Cause:          err,
		}
	case errors.Is(err, ErrSunoMediaInvalid):
		return &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeRequest,
			Action:  ActionStop,
			Effect:  EffectNone,
			ErrType: UsageErrUpstreamError,
			Message: err.Error(),
			Cause:   err,
		}
	}
	var up *SunoUpstreamError
	if errors.As(err, &up) {
		fe := classifyUpstreamParts(up.StatusCode, strings.TrimSpace(up.Code), strings.TrimSpace(up.Message))
		fe.RetryAfter = up.RetryAfter
		fe.Cause = err
		return fe
	}
	if errors.Is(err, ErrSunoCredentialUnsealFailed) ||
		errors.Is(err, ErrSunoTokenRevoked) ||
		errors.Is(err, ErrSunoInvalidCredentials) ||
		errors.Is(err, ErrSunoProxyInvalid) ||
		errors.Is(err, ErrSunoRefreshLockTimeout) ||
		errors.Is(err, ErrSunoTokenRefreshFailed) {
		return classifyTokenFailure(err)
	}
	if isTransportError(err) {
		return classifyTransportFailure(err)
	}
	// An error nobody recognised is never blamed on an upstream account, and
	// is not taken for a final answer either: it may be a network fault whose
	// type got lost on the way. The caller tries again later, within its own
	// deadline, and no healthy account is cooled down.
	return &SunoFailoverError{
		Stage:          StageGateway,
		Scope:          ScopeGateway,
		Action:         ActionRequeue,
		Effect:         EffectNone,
		ErrType:        UsageErrUpstreamError,
		Message:        err.Error(),
		RetryableLater: true,
		Cause:          err,
	}
}

// isTransportError reports whether err originated from the network/HTTP/TLS
// transport layer rather than local validation, decryption, or business logic.
func isTransportError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrSunoTransport) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	return errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT)
}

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
	return http.StatusText(status)
}

func defaultV0ErrorCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusRequestEntityTooLarge:
		return "file_too_large"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusGatewayTimeout:
		return "upstream_timeout"
	default:
		return "invalid_request"
	}
}

// failoverTaskErrorCode maps a failed failover round to the machine-readable
// error_code exposed on GET /v0/tasks/{id}. Charged / ambiguous outcomes and
// client-owned errors are strictly preserved; confirmed uncharged pool /
// account / upstream / CAPTCHA / transport exhaustions converge to
// SunoCodePoolUnavailable.
func failoverTaskErrorCode[T any](run failoverResult[T]) string {
	if run.SawSubmitUnknown {
		return SunoCodeSubmitUnknown
	}
	if run.SawChargedFailure {
		return SunoCodePreviewUnresolved
	}
	if run.LastErr != nil {
		if run.LastErr.Scope == ScopeRequest {
			return firstNonEmpty(strings.TrimSpace(run.LastErr.UpstreamCode), defaultV0ErrorCodeForStatus(run.LastErr.StatusCode))
		}
		if run.LastErr.UpstreamCode == "upstream_timeout" {
			return "upstream_timeout"
		}
		if run.LastErr.Scope == ScopeGateway && gatewayErrorCodes[run.LastErr.UpstreamCode] {
			if run.LastErr.UpstreamCode == "captcha_required" || run.LastErr.UpstreamCode == "captcha_solve_failed" {
				return SunoCodePoolUnavailable
			}
			return run.LastErr.UpstreamCode
		}
		if run.LastErr.UpstreamCode == voiceSlotsFullCode {
			return voiceSlotsFullCode
		}
	}
	return SunoCodePoolUnavailable
}

// extractFileErrorCode reads a leading snake_case error code prefix from
// file-stage failure messages (e.g. "file_not_found: ...").
func extractFileErrorCode(msg string) string {
	prefix, _, ok := strings.Cut(strings.TrimSpace(msg), ":")
	if !ok {
		return "invalid_request"
	}
	prefix = strings.TrimSpace(prefix)
	switch prefix {
	case "file_not_found", "file_too_large", "file_not_ready", "invalid_request",
		RemoteFetchInvalidURL, RemoteFetchBlockedAddress, RemoteFetchNotFound,
		RemoteFetchForbidden, RemoteFetchRejected, RemoteFetchTooLarge,
		RemoteFetchEmpty, RemoteFetchUnreachable, RemoteFetchTimeout:
		return prefix
	default:
		return "invalid_request"
	}
}
