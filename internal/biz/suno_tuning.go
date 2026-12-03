package biz

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingSunoTuning = "suno_tuning"

	// sunoCooldownMax is as long as a cooldown may be set.
	sunoCooldownMax = 24 * time.Hour
	// sunoOAuthRefreshBudget is all the time one refresh of a session may
	// take. The right to refresh outlives it.
	sunoOAuthRefreshBudget = 30 * time.Second
	// sunoMinMaintenanceInterval is as often as a maintenance job may be
	// run. The scheduler keeps each run unique for a little less than its
	// period.
	sunoMinMaintenanceInterval = time.Minute

	sunoTuningCacheTTL = 5 * time.Second

	// Bounds of the voice tuning.
	sunoVoiceInstancesPerGroupMax  = 10
	sunoVoiceIdleAfterMin          = 24 * time.Hour
	sunoVoiceSlotReleaseMinPercent = 50
	sunoVoiceSlotReleaseMaxPercent = 100
	sunoVoiceDormantSweepMin       = time.Hour
	sunoVoiceWaitTimeoutMax        = time.Hour

	// Bounds of file.idle_retention when it is on (0 keeps files forever).
	sunoFileIdleRetentionMin = 24 * time.Hour
	sunoFileIdleRetentionMax = 3650 * 24 * time.Hour
)

// MaxSunoSubmitAttemptTimeout bounds clip.submit_attempt_timeout. A stopping
// worker waits this long, and a little more, for a submission to finish
// (server.worker.shutdown_timeout): one cut short is put back in the queue
// and submitted, and charged, again by another replica.
const MaxSunoSubmitAttemptTimeout = 3 * time.Minute

// SunoTuning is what an operator may change about the account pool and the
// clip pipeline without a new build or restart. Every value has a default,
// which is what the code uses when no tuning has been saved.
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
	// How often clips still being made are looked at.
	ClipSweepInterval time.Duration
	// FailoverAttempts caps how many account-health failures (auth, rate limit,
	// quota, upstream 5xx, transport) one request may fail over across, counted
	// together with attempts Suno charged for without a usable answer
	// (preview_unresolved, submit_unknown). Account capability mismatches (missing plan feature, excluded model, full voice
	// slots) do not burn this budget and are bounded separately by
	// max(2*FailoverAttempts, 10).
	FailoverAttempts int
	// VoiceInstancesPerGroup is how many upstream accounts in each key
	// group keep a ready copy (persona) of a gateway voice, so that a
	// generation can fail over between them; rebuilds are queued when
	// fewer are usable. 1 keeps a single copy.
	VoiceInstancesPerGroup int
	// VoiceIdleAfter: a voice unused for this long is idle, and its copies
	// are no longer refilled.
	VoiceIdleAfter time.Duration
	// VoiceDormantAfter: a voice unused for this long is dormant, and its
	// Suno personas may be moved to the Suno trash to free voice slots.
	// They are restored on its next use.
	VoiceDormantAfter time.Duration
	// VoiceSlotReleaseThreshold is a percentage: when an account's voice
	// persona slots are fuller than this, the gateway frees slots on it
	// from its least recently used idle and dormant voices.
	VoiceSlotReleaseThreshold int
	// VoiceDormantSweepInterval is how often dormant voices' personas are
	// moved to the trash before anything asks for their slots. 0 turns the
	// sweep off: slots are then freed only on demand.
	VoiceDormantSweepInterval time.Duration
	// VoiceWaitTimeout is how long a generation that uses a voice may wait
	// for the voice to become usable (rebuilt or restored) before it ends
	// as submit_timeout. It is at least SubmitTimeout.
	VoiceWaitTimeout time.Duration

	// FileIdleRetention deletes a ready file (POST /v0/files) that no
	// operation has used for this long. 0, the default, keeps files until
	// they are deleted.
	FileIdleRetention time.Duration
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
		ClipSweepInterval:     time.Minute,
		FailoverAttempts:      3,

		VoiceInstancesPerGroup:    2,
		VoiceIdleAfter:            7 * 24 * time.Hour,
		VoiceDormantAfter:         30 * 24 * time.Hour,
		VoiceSlotReleaseThreshold: 90,
		VoiceDormantSweepInterval: 0,
		VoiceWaitTimeout:          15 * time.Minute,
	}
}

// SunoTuningSource returns the live SunoTuning for callers that support
// runtime hot-reload across replicas.
type SunoTuningSource interface {
	Current(ctx context.Context) SunoTuning
}

// StaticSunoTuning wraps a fixed SunoTuning as a SunoTuningSource.
type StaticSunoTuning struct {
	Tuning SunoTuning
}

func (s StaticSunoTuning) Current(context.Context) SunoTuning {
	if tuned, ok := s.Tuning.applied(); ok {
		return tuned
	}
	return DefaultSunoTuning()
}

// SunoTuningStore reads SunoTuning from SettingRepo with a short in-process
// cache so hot paths do not query Postgres on every call while changes made on
// any replica propagate within seconds.
type SunoTuningStore struct {
	repo SettingRepo
	ttl  time.Duration
	now  func() time.Time

	mu        sync.RWMutex
	cached    SunoTuning
	hasCached bool
	expiresAt time.Time
}

const sunoTuningErrorBackoff = 5 * time.Second

// NewSunoTuningStore creates a live SunoTuningStore backed by repo.
func NewSunoTuningStore(repo SettingRepo) *SunoTuningStore {
	return &SunoTuningStore{
		repo: repo,
		ttl:  sunoTuningCacheTTL,
		now:  time.Now,
	}
}

// Current returns the currently active SunoTuning, falling back to defaults if
// nothing has been saved or if loading fails.
func (s *SunoTuningStore) Current(ctx context.Context) SunoTuning {
	if s == nil || s.repo == nil {
		return DefaultSunoTuning()
	}
	now := s.now()
	s.mu.RLock()
	if !s.expiresAt.IsZero() && now.Before(s.expiresAt) {
		val := s.cached
		s.mu.RUnlock()
		return val
	}
	s.mu.RUnlock()

	loaded, err := loadSunoTuning(ctx, s.repo)
	if err != nil {
		log.Warn("load suno tuning failed; using defaults", "err", err)
		backoff := min(s.ttl, sunoTuningErrorBackoff)
		s.mu.Lock()
		val := DefaultSunoTuning()
		if s.hasCached {
			val = s.cached
		} else {
			s.cached = val
			s.hasCached = true
		}
		s.expiresAt = now.Add(backoff)
		s.mu.Unlock()
		return val
	}

	s.mu.Lock()
	s.cached = loaded
	s.hasCached = true
	s.expiresAt = now.Add(s.ttl)
	s.mu.Unlock()
	return loaded
}

// Invalidate drops the local cache so the next read loads fresh settings.
func (s *SunoTuningStore) Invalidate() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.expiresAt = time.Time{}
	s.mu.Unlock()
}

type storedSunoTuning struct {
	FailoverAttempts                 int32 `json:"failover_attempts"`
	CooldownRateLimitedSeconds       int32 `json:"cooldown_rate_limited_seconds"`
	CooldownOutOfCreditsSeconds      int32 `json:"cooldown_out_of_credits_seconds"`
	CooldownUpstreamErrorSeconds     int32 `json:"cooldown_upstream_error_seconds"`
	CooldownTokenRefreshSeconds      int32 `json:"cooldown_token_refresh_seconds"`
	CooldownProxyInvalidSeconds      int32 `json:"cooldown_proxy_invalid_seconds"`
	TokenRefusalThreshold            int32 `json:"token_refusal_threshold"`
	TokenRefusalWindowSeconds        int32 `json:"token_refusal_window_seconds"`
	RefreshLockTTLSeconds            int32 `json:"refresh_lock_ttl_seconds"`
	RefreshLockWaitSeconds           int32 `json:"refresh_lock_wait_seconds"`
	ClipSubmitTimeoutSeconds         int32 `json:"clip_submit_timeout_seconds"`
	ClipSubmitRetryIntervalSeconds   int32 `json:"clip_submit_retry_interval_seconds"`
	ClipPollTimeoutSeconds           int32 `json:"clip_poll_timeout_seconds"`
	ClipIngestTimeoutSeconds         int32 `json:"clip_ingest_timeout_seconds"`
	ClipSubmitAttemptTimeoutSeconds  int32 `json:"clip_submit_attempt_timeout_seconds"`
	ClipPollAttemptTimeoutSeconds    int32 `json:"clip_poll_attempt_timeout_seconds"`
	ClipIngestAttemptTimeoutSeconds  int32 `json:"clip_ingest_attempt_timeout_seconds"`
	ClipStaleAfterSeconds            int32 `json:"clip_stale_after_seconds"`
	MaintenanceClipSweepIntervalSecs int32 `json:"maintenance_clip_sweep_interval_seconds"`
	VoiceInstancesPerGroup           int32 `json:"voice_instances_per_group"`
	VoiceIdleAfterSeconds            int32 `json:"voice_idle_after_seconds"`
	VoiceDormantAfterSeconds         int32 `json:"voice_dormant_after_seconds"`
	VoiceSlotReleaseThresholdPercent int32 `json:"voice_slot_release_threshold_percent"`
	VoiceDormantSweepIntervalSeconds int32 `json:"voice_dormant_sweep_interval_seconds"`
	VoiceWaitTimeoutSeconds          int32 `json:"voice_wait_timeout_seconds"`
	FileIdleRetentionSeconds         int32 `json:"file_idle_retention_seconds"`
}

func sunoTuningToStored(t SunoTuning) storedSunoTuning {
	sec := func(d time.Duration) int32 { return int32(d / time.Second) }
	return storedSunoTuning{
		FailoverAttempts:                 int32(t.FailoverAttempts),
		CooldownRateLimitedSeconds:       sec(t.CooldownRateLimited),
		CooldownOutOfCreditsSeconds:      sec(t.CooldownOutOfCredits),
		CooldownUpstreamErrorSeconds:     sec(t.CooldownUpstream),
		CooldownTokenRefreshSeconds:      sec(t.CooldownTokenRefresh),
		CooldownProxyInvalidSeconds:      sec(t.CooldownProxyInvalid),
		TokenRefusalThreshold:            int32(t.TokenRefusalThreshold),
		TokenRefusalWindowSeconds:        sec(t.TokenRefusalWindow),
		RefreshLockTTLSeconds:            sec(t.RefreshLockTTL),
		RefreshLockWaitSeconds:           sec(t.RefreshLockWait),
		ClipSubmitTimeoutSeconds:         sec(t.SubmitTimeout),
		ClipSubmitRetryIntervalSeconds:   sec(t.SubmitRetryInterval),
		ClipPollTimeoutSeconds:           sec(t.PollTimeout),
		ClipIngestTimeoutSeconds:         sec(t.IngestTimeout),
		ClipSubmitAttemptTimeoutSeconds:  sec(t.SubmitAttemptTimeout),
		ClipPollAttemptTimeoutSeconds:    sec(t.PollAttemptTimeout),
		ClipIngestAttemptTimeoutSeconds:  sec(t.IngestAttemptTimeout),
		ClipStaleAfterSeconds:            sec(t.StaleAfter),
		MaintenanceClipSweepIntervalSecs: sec(t.ClipSweepInterval),
		VoiceInstancesPerGroup:           int32(t.VoiceInstancesPerGroup),
		VoiceIdleAfterSeconds:            sec(t.VoiceIdleAfter),
		VoiceDormantAfterSeconds:         sec(t.VoiceDormantAfter),
		VoiceSlotReleaseThresholdPercent: int32(t.VoiceSlotReleaseThreshold),
		VoiceDormantSweepIntervalSeconds: sec(t.VoiceDormantSweepInterval),
		VoiceWaitTimeoutSeconds:          sec(t.VoiceWaitTimeout),
		FileIdleRetentionSeconds:         sec(t.FileIdleRetention),
	}
}

func sunoTuningFromStored(s storedSunoTuning) (SunoTuning, error) {
	dur := func(v int32) time.Duration { return time.Duration(v) * time.Second }
	t := SunoTuning{
		FailoverAttempts:      int(s.FailoverAttempts),
		CooldownRateLimited:   dur(s.CooldownRateLimitedSeconds),
		CooldownOutOfCredits:  dur(s.CooldownOutOfCreditsSeconds),
		CooldownUpstream:      dur(s.CooldownUpstreamErrorSeconds),
		CooldownTokenRefresh:  dur(s.CooldownTokenRefreshSeconds),
		CooldownProxyInvalid:  dur(s.CooldownProxyInvalidSeconds),
		TokenRefusalThreshold: int(s.TokenRefusalThreshold),
		TokenRefusalWindow:    dur(s.TokenRefusalWindowSeconds),
		RefreshLockTTL:        dur(s.RefreshLockTTLSeconds),
		RefreshLockWait:       dur(s.RefreshLockWaitSeconds),
		SubmitTimeout:         dur(s.ClipSubmitTimeoutSeconds),
		SubmitRetryInterval:   dur(s.ClipSubmitRetryIntervalSeconds),
		PollTimeout:           dur(s.ClipPollTimeoutSeconds),
		IngestTimeout:         dur(s.ClipIngestTimeoutSeconds),
		SubmitAttemptTimeout:  dur(s.ClipSubmitAttemptTimeoutSeconds),
		PollAttemptTimeout:    dur(s.ClipPollAttemptTimeoutSeconds),
		IngestAttemptTimeout:  dur(s.ClipIngestAttemptTimeoutSeconds),
		StaleAfter:            dur(s.ClipStaleAfterSeconds),
		ClipSweepInterval:     dur(s.MaintenanceClipSweepIntervalSecs),

		VoiceInstancesPerGroup:    int(s.VoiceInstancesPerGroup),
		VoiceIdleAfter:            dur(s.VoiceIdleAfterSeconds),
		VoiceDormantAfter:         dur(s.VoiceDormantAfterSeconds),
		VoiceSlotReleaseThreshold: int(s.VoiceSlotReleaseThresholdPercent),
		VoiceDormantSweepInterval: dur(s.VoiceDormantSweepIntervalSeconds),
		VoiceWaitTimeout:          dur(s.VoiceWaitTimeoutSeconds),

		FileIdleRetention: dur(s.FileIdleRetentionSeconds),
	}
	return ValidateSunoTuning(t)
}

func loadSunoTuning(ctx context.Context, repo SettingRepo) (SunoTuning, error) {
	if repo == nil {
		return DefaultSunoTuning(), nil
	}
	var s storedSunoTuning
	ok, err := repo.Load(ctx, settingSunoTuning, &s)
	if err != nil {
		return SunoTuning{}, err
	}
	if !ok {
		return DefaultSunoTuning(), nil
	}
	tuned, err := sunoTuningFromStored(s)
	if err != nil {
		log.Warn("stored suno tuning invalid; using defaults", "err", err)
		return DefaultSunoTuning(), nil
	}
	return tuned, nil
}

// ValidateSunoTuning rejects negative values, fills zero fields from defaults,
// and enforces the cross-field invariants that the pool and pipeline rely on.
func ValidateSunoTuning(t SunoTuning) (SunoTuning, error) {
	for _, d := range []struct {
		key string
		v   time.Duration
	}{
		{"cooldown.rate_limited", t.CooldownRateLimited},
		{"cooldown.out_of_credits", t.CooldownOutOfCredits},
		{"cooldown.upstream_error", t.CooldownUpstream},
		{"cooldown.token_refresh", t.CooldownTokenRefresh},
		{"cooldown.proxy_invalid", t.CooldownProxyInvalid},
		{"token_refusal.window", t.TokenRefusalWindow},
		{"refresh_lock.ttl", t.RefreshLockTTL},
		{"refresh_lock.wait", t.RefreshLockWait},
		{"clip.submit_timeout", t.SubmitTimeout},
		{"clip.submit_retry_interval", t.SubmitRetryInterval},
		{"clip.poll_timeout", t.PollTimeout},
		{"clip.ingest_timeout", t.IngestTimeout},
		{"clip.submit_attempt_timeout", t.SubmitAttemptTimeout},
		{"clip.poll_attempt_timeout", t.PollAttemptTimeout},
		{"clip.ingest_attempt_timeout", t.IngestAttemptTimeout},
		{"clip.stale_after", t.StaleAfter},
		{"maintenance.clip_sweep_interval", t.ClipSweepInterval},
		{"voice.idle_after", t.VoiceIdleAfter},
		{"voice.dormant_after", t.VoiceDormantAfter},
		{"voice.dormant_sweep_interval", t.VoiceDormantSweepInterval},
		{"voice.wait_timeout", t.VoiceWaitTimeout},
		{"file.idle_retention", t.FileIdleRetention},
	} {
		if d.v < 0 {
			return SunoTuning{}, fmt.Errorf("suno.%s: must not be negative, got %s", d.key, d.v)
		}
	}
	for _, n := range []struct {
		key string
		v   int
	}{
		{"token_refusal.threshold", t.TokenRefusalThreshold},
		{"failover_attempts", t.FailoverAttempts},
		{"voice.instances_per_group", t.VoiceInstancesPerGroup},
		{"voice.slot_release_threshold", t.VoiceSlotReleaseThreshold},
	} {
		if n.v < 0 {
			return SunoTuning{}, fmt.Errorf("suno.%s: must not be negative, got %d", n.key, n.v)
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
		{&t.ClipSweepInterval, d.ClipSweepInterval},
		{&t.VoiceIdleAfter, d.VoiceIdleAfter},
		{&t.VoiceDormantAfter, d.VoiceDormantAfter},
	} {
		if *f.dst <= 0 {
			*f.dst = f.def
		}
	}
	// A voice may wait at least as long as any submission: left out, it
	// follows a submit_timeout set above its own default.
	if t.VoiceWaitTimeout <= 0 {
		t.VoiceWaitTimeout = max(d.VoiceWaitTimeout, t.SubmitTimeout)
	}
	if t.TokenRefusalThreshold <= 0 {
		t.TokenRefusalThreshold = d.TokenRefusalThreshold
	}
	if t.FailoverAttempts <= 0 {
		t.FailoverAttempts = d.FailoverAttempts
	}
	if t.VoiceInstancesPerGroup <= 0 {
		t.VoiceInstancesPerGroup = d.VoiceInstancesPerGroup
	}
	if t.VoiceSlotReleaseThreshold <= 0 {
		t.VoiceSlotReleaseThreshold = d.VoiceSlotReleaseThreshold
	}
	// VoiceDormantSweepInterval is not filled in: its default, 0, is off.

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
	if t.SubmitAttemptTimeout > MaxSunoSubmitAttemptTimeout {
		return SunoTuning{}, fmt.Errorf("suno.clip.submit_attempt_timeout: %s is longer than the %s a stopping worker waits for a submission", t.SubmitAttemptTimeout, MaxSunoSubmitAttemptTimeout)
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
	if t.ClipSweepInterval < sunoMinMaintenanceInterval {
		return SunoTuning{}, fmt.Errorf("suno.maintenance.clip_sweep_interval: %s is shorter than the %s a maintenance job may be run at", t.ClipSweepInterval, sunoMinMaintenanceInterval)
	}
	if err := t.validateVoice(); err != nil {
		return SunoTuning{}, err
	}
	// FileIdleRetention is not filled in: its default, 0, keeps files.
	if t.FileIdleRetention != 0 && (t.FileIdleRetention < sunoFileIdleRetentionMin || t.FileIdleRetention > sunoFileIdleRetentionMax) {
		return SunoTuning{}, fmt.Errorf("suno.file.idle_retention: %s is outside %s..%s (0 keeps files until deleted)", t.FileIdleRetention, sunoFileIdleRetentionMin, sunoFileIdleRetentionMax)
	}
	return t, nil
}

// validateVoice holds the voice tuning, defaults filled in, to its rules.
func (t SunoTuning) validateVoice() error {
	if t.VoiceInstancesPerGroup < 1 || t.VoiceInstancesPerGroup > sunoVoiceInstancesPerGroupMax {
		return fmt.Errorf("suno.voice.instances_per_group: %d is outside 1..%d", t.VoiceInstancesPerGroup, sunoVoiceInstancesPerGroupMax)
	}
	if t.VoiceIdleAfter < sunoVoiceIdleAfterMin {
		return fmt.Errorf("suno.voice.idle_after: %s is shorter than %s", t.VoiceIdleAfter, sunoVoiceIdleAfterMin)
	}
	if t.VoiceDormantAfter <= t.VoiceIdleAfter {
		return fmt.Errorf("suno.voice.dormant_after: %s is not longer than suno.voice.idle_after: %s", t.VoiceDormantAfter, t.VoiceIdleAfter)
	}
	if t.VoiceSlotReleaseThreshold < sunoVoiceSlotReleaseMinPercent || t.VoiceSlotReleaseThreshold > sunoVoiceSlotReleaseMaxPercent {
		return fmt.Errorf("suno.voice.slot_release_threshold: %d%% is outside %d..%d%%", t.VoiceSlotReleaseThreshold, sunoVoiceSlotReleaseMinPercent, sunoVoiceSlotReleaseMaxPercent)
	}
	// 0 is off; anything else, a negative value included, is a period.
	if t.VoiceDormantSweepInterval != 0 && t.VoiceDormantSweepInterval < sunoVoiceDormantSweepMin {
		return fmt.Errorf("suno.voice.dormant_sweep_interval: %s is shorter than %s (0 turns the sweep off)", t.VoiceDormantSweepInterval, sunoVoiceDormantSweepMin)
	}
	// A generation that waits for its voice is a submission still waiting:
	// it may wait at least as long as any submission does.
	if t.VoiceWaitTimeout < t.SubmitTimeout {
		return fmt.Errorf("suno.voice.wait_timeout: %s is shorter than suno.clip.submit_timeout: %s", t.VoiceWaitTimeout, t.SubmitTimeout)
	}
	if t.VoiceWaitTimeout > sunoVoiceWaitTimeoutMax {
		return fmt.Errorf("suno.voice.wait_timeout: %s is longer than %s", t.VoiceWaitTimeout, sunoVoiceWaitTimeoutMax)
	}
	return nil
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
	case cooldownOutOfCredits, cooldownPastDue:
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

// SunoTuning returns the active Suno pool and pipeline tuning settings.
func (uc *SettingUsecase) SunoTuning(ctx context.Context) (SunoTuning, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return SunoTuning{}, err
	}
	return loadSunoTuning(ctx, uc.settings)
}

// SaveSunoTuning validates and saves the Suno pool and pipeline tuning settings.
func (uc *SettingUsecase) SaveSunoTuning(ctx context.Context, t SunoTuning) (SunoTuning, error) {
	if _, err := Require(ctx, PermSettingUpdate); err != nil {
		return SunoTuning{}, err
	}
	tuned, err := ValidateSunoTuning(t)
	if err != nil {
		return SunoTuning{}, Invalid(err.Error())
	}
	if err := uc.settings.Save(ctx, settingSunoTuning, sunoTuningToStored(tuned)); err != nil {
		return SunoTuning{}, err
	}
	if uc.tuningStore != nil {
		uc.tuningStore.Invalidate()
	}
	return tuned, nil
}
