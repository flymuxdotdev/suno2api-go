package biz

import (
	"fmt"
	"time"

	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/go-kratos/kratos/v3/log"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	// sunoCooldownMax is as long as a cooldown may be set.
	sunoCooldownMax = 24 * time.Hour
	// sunoOAuthRefreshBudget is all the time one refresh of a session may
	// take. The right to refresh outlives it.
	sunoOAuthRefreshBudget = 30 * time.Second
	// sunoMinMaintenanceInterval is as often as a maintenance job may be
	// run. The scheduler keeps each run unique for a little less than its
	// period.
	sunoMinMaintenanceInterval = time.Minute
)

// SunoTuning is what an operator may change about the account pool and the
// clip pipeline without a new build. Every value has a default, which is
// what the code did before any of it could be set.
type SunoTuning struct {
	// Cooldowns say how long an account is held back, by what went wrong
	// with it.
	CooldownRateLimited  time.Duration
	CooldownOutOfCredits time.Duration
	CooldownUpstream     time.Duration
	CooldownTokenRefresh time.Duration
	CooldownProxyInvalid time.Duration
	// TokenRefusalThreshold refusals of its token within
	// TokenRefusalWindow put an account in error.
	TokenRefusalThreshold int
	TokenRefusalWindow    time.Duration
	// RefreshLockTTL is how long one replica holds the right to refresh
	// an account's session. RefreshLockWait is how long the others wait
	// for it before returning a retryable timeout error.
	RefreshLockTTL  time.Duration
	RefreshLockWait time.Duration
	// A clip's deadlines, each from where it starts.
	SubmitTimeout time.Duration
	PollTimeout   time.Duration
	IngestTimeout time.Duration
	// What one attempt at each of the three may take.
	SubmitAttemptTimeout time.Duration
	PollAttemptTimeout   time.Duration
	IngestAttemptTimeout time.Duration
	// SubmitRetryInterval is how often a submission that no account could
	// take is tried again until SubmitTimeout.
	SubmitRetryInterval time.Duration
	// StaleAfter: a clip still being made that nothing has been written to
	// for this long has lost what was waiting for it.
	StaleAfter time.Duration
	// How often the account pool is brought up to date with what Suno
	// says about it, and how often clips still being made are looked at.
	AccountPoolInterval time.Duration
	ClipSweepInterval   time.Duration
	// FailoverAttempts is how many accounts one request may be tried on.
	FailoverAttempts int
}

// DefaultSunoTuning is the tuning of a deployment that says nothing about it.
func DefaultSunoTuning() SunoTuning {
	return SunoTuning{
		CooldownRateLimited:   2 * time.Minute,
		CooldownOutOfCredits:  15 * time.Minute,
		CooldownUpstream:      time.Minute,
		CooldownTokenRefresh:  2 * time.Minute,
		CooldownProxyInvalid:  10 * time.Minute,
		TokenRefusalThreshold: 3,
		TokenRefusalWindow:    24 * time.Hour,
		RefreshLockTTL:        45 * time.Second,
		RefreshLockWait:       15 * time.Second,
		SubmitTimeout:         5 * time.Minute,
		PollTimeout:           10 * time.Minute,
		IngestTimeout:         15 * time.Minute,
		SubmitAttemptTimeout:  3 * time.Minute,
		PollAttemptTimeout:    30 * time.Second,
		IngestAttemptTimeout:  3 * time.Minute,
		SubmitRetryInterval:   15 * time.Second,
		StaleAfter:            5 * time.Minute,
		AccountPoolInterval:   5 * time.Minute,
		ClipSweepInterval:     time.Minute,
		FailoverAttempts:      3,
	}
}

// SunoTuningFromConfig reads the tuning from its section of the config.
// What is left out, or set to 0, is the default. What is not allowed is an
// error that names the key, so that the server stops before it has
// anything to undo.
func SunoTuningFromConfig(c *conf.Suno) (SunoTuning, error) {
	t := SunoTuning{}
	if c != nil {
		for _, d := range []struct {
			key string
			dst *time.Duration
			v   *durationpb.Duration
		}{
			{"cooldown.rate_limited", &t.CooldownRateLimited, c.GetCooldown().GetRateLimited()},
			{"cooldown.out_of_credits", &t.CooldownOutOfCredits, c.GetCooldown().GetOutOfCredits()},
			{"cooldown.upstream_error", &t.CooldownUpstream, c.GetCooldown().GetUpstreamError()},
			{"cooldown.token_refresh", &t.CooldownTokenRefresh, c.GetCooldown().GetTokenRefresh()},
			{"cooldown.proxy_invalid", &t.CooldownProxyInvalid, c.GetCooldown().GetProxyInvalid()},
			{"token_refusal.window", &t.TokenRefusalWindow, c.GetTokenRefusal().GetWindow()},
			{"refresh_lock.ttl", &t.RefreshLockTTL, c.GetRefreshLock().GetTtl()},
			{"refresh_lock.wait", &t.RefreshLockWait, c.GetRefreshLock().GetWait()},
			{"clip.submit_timeout", &t.SubmitTimeout, c.GetClip().GetSubmitTimeout()},
			{"clip.submit_retry_interval", &t.SubmitRetryInterval, c.GetClip().GetSubmitRetryInterval()},
			{"clip.poll_timeout", &t.PollTimeout, c.GetClip().GetPollTimeout()},
			{"clip.ingest_timeout", &t.IngestTimeout, c.GetClip().GetIngestTimeout()},
			{"clip.submit_attempt_timeout", &t.SubmitAttemptTimeout, c.GetClip().GetSubmitAttemptTimeout()},
			{"clip.poll_attempt_timeout", &t.PollAttemptTimeout, c.GetClip().GetPollAttemptTimeout()},
			{"clip.ingest_attempt_timeout", &t.IngestAttemptTimeout, c.GetClip().GetIngestAttemptTimeout()},
			{"clip.stale_after", &t.StaleAfter, c.GetClip().GetStaleAfter()},
			{"maintenance.account_pool_interval", &t.AccountPoolInterval, c.GetMaintenance().GetAccountPoolInterval()},
			{"maintenance.clip_sweep_interval", &t.ClipSweepInterval, c.GetMaintenance().GetClipSweepInterval()},
		} {
			if d.v == nil {
				continue
			}
			v := d.v.AsDuration()
			if v < 0 {
				return SunoTuning{}, fmt.Errorf("suno.%s: must not be negative, got %s", d.key, v)
			}
			*d.dst = v
		}
		for _, n := range []struct {
			key string
			dst *int
			v   int32
		}{
			{"token_refusal.threshold", &t.TokenRefusalThreshold, c.GetTokenRefusal().GetThreshold()},
			{"failover_attempts", &t.FailoverAttempts, c.GetFailoverAttempts()},
		} {
			if n.v < 0 {
				return SunoTuning{}, fmt.Errorf("suno.%s: must not be negative, got %d", n.key, n.v)
			}
			*n.dst = int(n.v)
		}
	}
	return t.withDefaults()
}

// withDefaults fills what is left out from the defaults, and holds the
// result to the rules its parts depend on each other for.
func (t SunoTuning) withDefaults() (SunoTuning, error) {
	d := DefaultSunoTuning()
	for _, f := range []struct {
		dst *time.Duration
		def time.Duration
	}{
		{&t.CooldownRateLimited, d.CooldownRateLimited},
		{&t.CooldownOutOfCredits, d.CooldownOutOfCredits},
		{&t.CooldownUpstream, d.CooldownUpstream},
		{&t.CooldownTokenRefresh, d.CooldownTokenRefresh},
		{&t.CooldownProxyInvalid, d.CooldownProxyInvalid},
		{&t.TokenRefusalWindow, d.TokenRefusalWindow},
		{&t.RefreshLockTTL, d.RefreshLockTTL},
		{&t.RefreshLockWait, d.RefreshLockWait},
		{&t.SubmitTimeout, d.SubmitTimeout},
		{&t.SubmitRetryInterval, d.SubmitRetryInterval},
		{&t.PollTimeout, d.PollTimeout},
		{&t.IngestTimeout, d.IngestTimeout},
		{&t.SubmitAttemptTimeout, d.SubmitAttemptTimeout},
		{&t.PollAttemptTimeout, d.PollAttemptTimeout},
		{&t.IngestAttemptTimeout, d.IngestAttemptTimeout},
		{&t.StaleAfter, d.StaleAfter},
		{&t.AccountPoolInterval, d.AccountPoolInterval},
		{&t.ClipSweepInterval, d.ClipSweepInterval},
	} {
		if *f.dst <= 0 {
			*f.dst = f.def
		}
	}
	if t.TokenRefusalThreshold <= 0 {
		t.TokenRefusalThreshold = d.TokenRefusalThreshold
	}
	if t.FailoverAttempts <= 0 {
		t.FailoverAttempts = d.FailoverAttempts
	}

	for _, c := range []struct {
		key string
		d   time.Duration
	}{
		{"rate_limited", t.CooldownRateLimited},
		{"out_of_credits", t.CooldownOutOfCredits},
		{"upstream_error", t.CooldownUpstream},
		{"token_refresh", t.CooldownTokenRefresh},
		{"proxy_invalid", t.CooldownProxyInvalid},
	} {
		if c.d > sunoCooldownMax {
			return SunoTuning{}, fmt.Errorf("suno.cooldown.%s: %s is longer than a cooldown may be set, %s", c.key, c.d, sunoCooldownMax)
		}
	}
	// The window is kept in Redis by whole seconds.
	if t.TokenRefusalWindow < time.Second {
		return SunoTuning{}, fmt.Errorf("suno.token_refusal.window: %s is less than the 1s it is counted in", t.TokenRefusalWindow)
	}
	// A right to refresh that runs out while the refresh is still under
	// way lets another replica start one too.
	if t.RefreshLockTTL < sunoOAuthRefreshBudget {
		return SunoTuning{}, fmt.Errorf("suno.refresh_lock.ttl: %s is shorter than the %s a refresh may take", t.RefreshLockTTL, sunoOAuthRefreshBudget)
	}
	if t.RefreshLockWait >= t.RefreshLockTTL {
		return SunoTuning{}, fmt.Errorf("suno.refresh_lock.wait: %s is not shorter than suno.refresh_lock.ttl: %s", t.RefreshLockWait, t.RefreshLockTTL)
	}
	for _, a := range []struct {
		attempt, total string
		d, limit       time.Duration
	}{
		{"clip.submit_attempt_timeout", "clip.submit_timeout", t.SubmitAttemptTimeout, t.SubmitTimeout},
		{"clip.poll_attempt_timeout", "clip.poll_timeout", t.PollAttemptTimeout, t.PollTimeout},
		{"clip.ingest_attempt_timeout", "clip.ingest_timeout", t.IngestAttemptTimeout, t.IngestTimeout},
	} {
		if a.d > a.limit {
			return SunoTuning{}, fmt.Errorf("suno.%s: %s is longer than suno.%s: %s", a.attempt, a.d, a.total, a.limit)
		}
	}
	if t.SubmitRetryInterval > t.SubmitTimeout {
		return SunoTuning{}, fmt.Errorf("suno.clip.submit_retry_interval: %s is longer than suno.clip.submit_timeout: %s", t.SubmitRetryInterval, t.SubmitTimeout)
	}
	// A clip is stale once nothing has been written to it for longer than
	// any task of its pipeline can be busy without writing.
	longestAttempt := max(t.SubmitAttemptTimeout, t.PollAttemptTimeout, t.IngestAttemptTimeout)
	if t.StaleAfter <= longestAttempt {
		return SunoTuning{}, fmt.Errorf("suno.clip.stale_after: %s does not exceed the longest attempt timeout, %s", t.StaleAfter, longestAttempt)
	}
	for _, m := range []struct {
		key string
		d   time.Duration
	}{
		{"maintenance.account_pool_interval", t.AccountPoolInterval},
		{"maintenance.clip_sweep_interval", t.ClipSweepInterval},
	} {
		if m.d < sunoMinMaintenanceInterval {
			return SunoTuning{}, fmt.Errorf("suno.%s: %s is shorter than the %s a maintenance job may be run at", m.key, m.d, sunoMinMaintenanceInterval)
		}
	}
	return t, nil
}

// applied is the tuning a usecase takes when told to: what it leaves out
// filled in from the defaults. It is false for one that breaks a rule,
// which is then logged: the usecase keeps the tuning it had.
func (t SunoTuning) applied() (SunoTuning, bool) {
	tuned, err := t.withDefaults()
	if err != nil {
		log.Warn("suno tuning not applied", "err", err)
		return SunoTuning{}, false
	}
	return tuned, true
}

// cooldownFor says how long an account is held back for the reason named,
// which is the reason the cooldown is kept on the account with.
func (t SunoTuning) cooldownFor(reason string) time.Duration {
	switch reason {
	case cooldownRateLimited:
		return t.CooldownRateLimited
	case cooldownOutOfCredits:
		return t.CooldownOutOfCredits
	case cooldownTokenRefresh:
		return t.CooldownTokenRefresh
	case cooldownProxyInvalid:
		return t.CooldownProxyInvalid
	default:
		// upstream_error, and network, which is held against Suno as well.
		return t.CooldownUpstream
	}
}
