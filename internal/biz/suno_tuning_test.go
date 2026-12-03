package biz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A deployment that says nothing about the tuning gets the defaults.
func TestSunoTuningDefaults(t *testing.T) {
	got, err := ValidateSunoTuning(SunoTuning{})
	if err != nil {
		t.Fatalf("ValidateSunoTuning: %v", err)
	}
	if got != DefaultSunoTuning() {
		t.Fatalf("tuning = %+v; want the defaults %+v", got, DefaultSunoTuning())
	}
}

// Every field survives save/load through SettingUsecase and SunoTuningStore,
// and what is left out stays at its default.
func TestSunoTuningSettingsStoreAndCacheInvalidation(t *testing.T) {
	repo := newMemSettingRepo()
	store := NewSunoTuningStore(repo)
	now := time.Unix(1_700_000_000, 0)
	store.now = func() time.Time { return now }
	uc := NewSettingUsecase(repo, nil, nil, nil, nil, nil, nil, nil, store)

	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingRead, PermSettingUpdate}},
	})

	// Unsaved returns defaults.
	if got := store.Current(ctx); got != DefaultSunoTuning() {
		t.Fatalf("unsaved store.Current = %+v, want defaults", got)
	}

	want := SunoTuning{
		FailoverAttempts:      7,
		CooldownRateLimited:   101 * time.Second,
		CooldownOutOfCredits:  102 * time.Second,
		CooldownUpstream:      103 * time.Second,
		CooldownTokenRefresh:  104 * time.Second,
		CooldownProxyInvalid:  105 * time.Second,
		TokenRefusalThreshold: 9,
		TokenRefusalWindow:    7200 * time.Second,
		RefreshLockTTL:        60 * time.Second,
		RefreshLockWait:       10 * time.Second,
		SubmitTimeout:         600 * time.Second,
		SubmitRetryInterval:   20 * time.Second,
		PollTimeout:           700 * time.Second,
		IngestTimeout:         800 * time.Second,
		SubmitAttemptTimeout:  170 * time.Second,
		PollAttemptTimeout:    40 * time.Second,
		IngestAttemptTimeout:  210 * time.Second,
		StaleAfter:            400 * time.Second,
		ClipSweepInterval:     120 * time.Second,

		VoiceInstancesPerGroup:    4,
		VoiceIdleAfter:            3 * 24 * time.Hour,
		VoiceDormantAfter:         10 * 24 * time.Hour,
		VoiceSlotReleaseThreshold: 75,
		VoiceDormantSweepInterval: 6 * time.Hour,
		VoiceWaitTimeout:          20 * time.Minute,
	}
	saved, err := uc.SaveSunoTuning(ctx, want)
	if err != nil {
		t.Fatalf("SaveSunoTuning: %v", err)
	}
	if saved != want {
		t.Fatalf("saved = %+v\nwant %+v", saved, want)
	}
	// Cache was invalidated on save, so store.Current immediately sees the new tuning.
	if got := store.Current(ctx); got != want {
		t.Fatalf("store.Current after save = %+v\nwant %+v", got, want)
	}
	readBack, err := uc.SunoTuning(ctx)
	if err != nil || readBack != want {
		t.Fatalf("uc.SunoTuning = %+v, %v; want %+v", readBack, err, want)
	}

	// Only one key set: it is read, and the rest are the defaults.
	partial, err := ValidateSunoTuning(SunoTuning{PollTimeout: 1234 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if partial.PollTimeout != 1234*time.Second {
		t.Fatalf("poll timeout = %s; want the 1234s set", partial.PollTimeout)
	}
	partial.PollTimeout = DefaultSunoTuning().PollTimeout
	if partial != DefaultSunoTuning() {
		t.Fatalf("a tuning with one key set changed others: %+v", partial)
	}
}

// What breaks a rule is refused, naming the key.
func TestValidateSunoTuningRefusesWhatBreaksItsRules(t *testing.T) {
	cases := []struct {
		name  string
		set   func(c *SunoTuning)
		wants string
	}{
		{"a negative duration", func(c *SunoTuning) { c.CooldownRateLimited = -5 * time.Second },
			"suno.cooldown.rate_limited: must not be negative, got -5s"},
		{"a negative count", func(c *SunoTuning) { c.FailoverAttempts = -1 },
			"suno.failover_attempts: must not be negative, got -1"},
		{"a cooldown longer than a day", func(c *SunoTuning) { c.CooldownUpstream = 86401 * time.Second },
			"suno.cooldown.upstream_error: 24h0m1s is longer than a cooldown may be set"},
		{"a window shorter than a second", func(c *SunoTuning) { c.TokenRefusalWindow = 500 * time.Millisecond },
			"suno.token_refusal.window: 500ms is less than the 1s it is counted in"},
		{"a right to refresh shorter than a refresh", func(c *SunoTuning) { c.RefreshLockTTL = 20 * time.Second },
			"suno.refresh_lock.ttl: 20s is shorter than the 30s a refresh may take"},
		{"a wait as long as the right lasts", func(c *SunoTuning) { c.RefreshLockTTL = 40 * time.Second; c.RefreshLockWait = 40 * time.Second },
			"suno.refresh_lock.wait: 40s is not shorter than suno.refresh_lock.ttl: 40s"},
		{"a submit attempt longer than the submission", func(c *SunoTuning) { c.SubmitAttemptTimeout = 301 * time.Second },
			"suno.clip.submit_attempt_timeout: 5m1s is longer than suno.clip.submit_timeout: 5m0s"},
		{"a submit attempt longer than a stopping worker waits", func(c *SunoTuning) { c.SubmitAttemptTimeout = 181 * time.Second },
			"suno.clip.submit_attempt_timeout: 3m1s is longer than the 3m0s a stopping worker waits for a submission"},
		{"a poll attempt longer than the polling", func(c *SunoTuning) { c.PollAttemptTimeout = 601 * time.Second },
			"suno.clip.poll_attempt_timeout: 10m1s is longer than suno.clip.poll_timeout: 10m0s"},
		{"an ingest attempt longer than the ingesting", func(c *SunoTuning) { c.IngestAttemptTimeout = 901 * time.Second },
			"suno.clip.ingest_attempt_timeout: 15m1s is longer than suno.clip.ingest_timeout: 15m0s"},
		{"a retry interval longer than the submission", func(c *SunoTuning) { c.SubmitRetryInterval = 301 * time.Second },
			"suno.clip.submit_retry_interval: 5m1s is longer than suno.clip.submit_timeout: 5m0s"},
		{"a clip called stale while an attempt is still busy", func(c *SunoTuning) { c.StaleAfter = 180 * time.Second },
			"suno.clip.stale_after: 3m0s does not exceed the longest attempt timeout, 3m0s"},
		{"the clips swept too often", func(c *SunoTuning) { c.ClipSweepInterval = 30 * time.Second },
			"suno.maintenance.clip_sweep_interval: 30s is shorter than the 1m0s a maintenance job may be run at"},
		{"a negative count of voice copies", func(c *SunoTuning) { c.VoiceInstancesPerGroup = -1 },
			"suno.voice.instances_per_group: must not be negative, got -1"},
		{"too many voice copies", func(c *SunoTuning) { c.VoiceInstancesPerGroup = 11 },
			"suno.voice.instances_per_group: 11 is outside 1..10"},
		{"a voice idle in less than a day", func(c *SunoTuning) { c.VoiceIdleAfter = 23 * time.Hour },
			"suno.voice.idle_after: 23h0m0s is shorter than 24h0m0s"},
		{"a negative idle time", func(c *SunoTuning) { c.VoiceIdleAfter = -time.Hour },
			"suno.voice.idle_after: must not be negative, got -1h0m0s"},
		{"a voice dormant as soon as it is idle", func(c *SunoTuning) { c.VoiceIdleAfter = 48 * time.Hour; c.VoiceDormantAfter = 48 * time.Hour },
			"suno.voice.dormant_after: 48h0m0s is not longer than suno.voice.idle_after: 48h0m0s"},
		{"a voice dormant before it is idle", func(c *SunoTuning) { c.VoiceDormantAfter = 3 * 24 * time.Hour },
			"suno.voice.dormant_after: 72h0m0s is not longer than suno.voice.idle_after: 168h0m0s"},
		{"a slot threshold under half", func(c *SunoTuning) { c.VoiceSlotReleaseThreshold = 49 },
			"suno.voice.slot_release_threshold: 49% is outside 50..100%"},
		{"a slot threshold over full", func(c *SunoTuning) { c.VoiceSlotReleaseThreshold = 101 },
			"suno.voice.slot_release_threshold: 101% is outside 50..100%"},
		{"a negative slot threshold", func(c *SunoTuning) { c.VoiceSlotReleaseThreshold = -5 },
			"suno.voice.slot_release_threshold: must not be negative, got -5"},
		{"a negative dormant sweep", func(c *SunoTuning) { c.VoiceDormantSweepInterval = -time.Hour },
			"suno.voice.dormant_sweep_interval: must not be negative, got -1h0m0s"},
		{"dormant voices swept too often", func(c *SunoTuning) { c.VoiceDormantSweepInterval = 59 * time.Minute },
			"suno.voice.dormant_sweep_interval: 59m0s is shorter than 1h0m0s (0 turns the sweep off)"},
		{"a voice waited for less than a submission", func(c *SunoTuning) {
			c.SubmitTimeout, c.VoiceWaitTimeout = 20*time.Minute, 15*time.Minute
		},
			"suno.voice.wait_timeout: 15m0s is shorter than suno.clip.submit_timeout: 20m0s"},
		{"a voice waited for more than an hour", func(c *SunoTuning) { c.VoiceWaitTimeout = 61 * time.Minute },
			"suno.voice.wait_timeout: 1h1m0s is longer than 1h0m0s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var c SunoTuning
			tc.set(&c)
			_, err := ValidateSunoTuning(c)
			if err == nil || !strings.Contains(err.Error(), tc.wants) {
				t.Fatalf("error = %v; want one that says %q", err, tc.wants)
			}
		})
	}

	// Right at the edge of the rules is allowed.
	edge, err := ValidateSunoTuning(SunoTuning{
		CooldownRateLimited:   86400 * time.Second,
		TokenRefusalThreshold: 1,
		TokenRefusalWindow:    time.Second,
		RefreshLockTTL:        30 * time.Second,
		RefreshLockWait:       29 * time.Second,
		SubmitAttemptTimeout:  MaxSunoSubmitAttemptTimeout,
		PollAttemptTimeout:    600 * time.Second,
		StaleAfter:            601 * time.Second,
		ClipSweepInterval:     60 * time.Second,

		VoiceInstancesPerGroup:    10,
		VoiceIdleAfter:            24 * time.Hour,
		VoiceDormantAfter:         24*time.Hour + time.Second,
		VoiceSlotReleaseThreshold: 100,
		VoiceDormantSweepInterval: time.Hour,
		VoiceWaitTimeout:          time.Hour,
	})
	if err != nil {
		t.Fatalf("a tuning at the edge of the rules was refused: %v", err)
	}
	for _, voice := range []SunoTuning{
		{VoiceInstancesPerGroup: 1, VoiceSlotReleaseThreshold: 50},
		{SubmitTimeout: 10 * time.Minute, VoiceWaitTimeout: 10 * time.Minute},
	} {
		if _, err := ValidateSunoTuning(voice); err != nil {
			t.Fatalf("a voice tuning at the edge of the rules was refused: %v", err)
		}
	}
	if edge.PollAttemptTimeout != edge.PollTimeout {
		t.Fatalf("poll attempt = %s, polling = %s; an attempt may take as long as the whole", edge.PollAttemptTimeout, edge.PollTimeout)
	}
}

// The voice tuning is stored under its own keys; a stored tuning that says
// nothing about voices gets their defaults, and the dormant sweep stays off.
func TestSunoTuningVoiceStoredKeys(t *testing.T) {
	want := DefaultSunoTuning()
	want.VoiceInstancesPerGroup = 3
	want.VoiceIdleAfter = 2 * 24 * time.Hour
	want.VoiceDormantAfter = 5 * 24 * time.Hour
	want.VoiceSlotReleaseThreshold = 80
	want.VoiceDormantSweepInterval = 2 * time.Hour
	want.VoiceWaitTimeout = 30 * time.Minute

	raw, err := json.Marshal(sunoTuningToStored(want))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	for key, v := range map[string]float64{
		"voice_instances_per_group":            3,
		"voice_idle_after_seconds":             172800,
		"voice_dormant_after_seconds":          432000,
		"voice_slot_release_threshold_percent": 80,
		"voice_dormant_sweep_interval_seconds": 7200,
		"voice_wait_timeout_seconds":           1800,
	} {
		if keys[key] != v {
			t.Errorf("stored %s = %v; want %v", key, keys[key], v)
		}
	}
	var stored storedSunoTuning
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	got, err := sunoTuningFromStored(stored)
	if err != nil || got != want {
		t.Fatalf("round trip = %+v, %v; want %+v", got, err, want)
	}

	// Saved before there were voice keys.
	var old storedSunoTuning
	if err := json.Unmarshal([]byte(`{"failover_attempts":5}`), &old); err != nil {
		t.Fatal(err)
	}
	got, err = sunoTuningFromStored(old)
	if err != nil {
		t.Fatalf("a tuning without voice keys was refused: %v", err)
	}
	d := DefaultSunoTuning()
	if got.VoiceInstancesPerGroup != 2 || got.VoiceIdleAfter != 7*24*time.Hour ||
		got.VoiceDormantAfter != 30*24*time.Hour || got.VoiceSlotReleaseThreshold != 90 ||
		got.VoiceDormantSweepInterval != 0 || got.VoiceWaitTimeout != 15*time.Minute {
		t.Fatalf("voice tuning = %+v; want the defaults %+v", got, d)
	}
	if d.VoiceDormantSweepInterval != 0 {
		t.Fatalf("default dormant sweep = %s; want off", d.VoiceDormantSweepInterval)
	}

	// Saved with a submit timeout above the voice wait's default: the
	// wait follows it, and the rest of what was saved still applies.
	var long storedSunoTuning
	if err := json.Unmarshal([]byte(`{"failover_attempts":7,"clip_submit_timeout_seconds":1200}`), &long); err != nil {
		t.Fatal(err)
	}
	got, err = sunoTuningFromStored(long)
	if err != nil {
		t.Fatalf("a tuning with a 20m submit timeout and no voice keys was refused: %v", err)
	}
	if got.SubmitTimeout != 20*time.Minute || got.FailoverAttempts != 7 || got.VoiceWaitTimeout != 20*time.Minute {
		t.Fatalf("tuning = submit %s, failover %d, voice wait %s; want 20m, 7, 20m", got.SubmitTimeout, got.FailoverAttempts, got.VoiceWaitTimeout)
	}

	// 0 keeps the dormant sweep off rather than filling in a period.
	off, err := ValidateSunoTuning(SunoTuning{VoiceDormantSweepInterval: 0, VoiceIdleAfter: 48 * time.Hour})
	if err != nil || off.VoiceDormantSweepInterval != 0 {
		t.Fatalf("dormant sweep = %s, %v; want 0 (off)", off.VoiceDormantSweepInterval, err)
	}
	// A negative one is refused by a usecase told it too, not taken as off.
	if _, ok := (SunoTuning{VoiceDormantSweepInterval: -time.Hour}).applied(); ok {
		t.Fatal("a negative dormant sweep was applied")
	}
}

// A usecase told a tuning that breaks a rule keeps the one it had.
func TestUseTuningIgnoresWhatBreaksTheRules(t *testing.T) {
	f := newGatewayFixture()
	f.uc.UseTuning(SunoTuning{PollTimeout: time.Minute, PollAttemptTimeout: time.Hour})
	if f.uc.tuning.PollTimeout != DefaultSunoTuning().PollTimeout {
		t.Fatalf("poll timeout = %s; a broken tuning should not have been set", f.uc.tuning.PollTimeout)
	}
	// What is left out is filled in.
	f.uc.UseTuning(SunoTuning{PollTimeout: time.Minute})
	if f.uc.tuning.PollTimeout != time.Minute || f.uc.tuning.IngestTimeout != DefaultSunoTuning().IngestTimeout {
		t.Fatalf("tuning = %+v; want the poll timeout set and the rest filled in", f.uc.tuning)
	}
}

// How long a cooldown lasts follows from why it was set.
func TestCooldownFor(t *testing.T) {
	tuning := SunoTuning{
		CooldownRateLimited:  1 * time.Second,
		CooldownOutOfCredits: 2 * time.Second,
		CooldownUpstream:     3 * time.Second,
		CooldownTokenRefresh: 4 * time.Second,
		CooldownProxyInvalid: 5 * time.Second,
	}
	for reason, want := range map[string]time.Duration{
		cooldownRateLimited:  1 * time.Second,
		cooldownOutOfCredits: 2 * time.Second,
		cooldownUpstream:     3 * time.Second,
		// A connection that failed is held against Suno as well.
		cooldownNetwork:      3 * time.Second,
		cooldownTokenRefresh: 4 * time.Second,
		cooldownProxyInvalid: 5 * time.Second,
	} {
		if got := tuning.cooldownFor(reason); got != want {
			t.Errorf("cooldown for %q = %s; want %s", reason, got, want)
		}
	}
}

// The gateway tries as many accounts as the tuning says, and holds each
// back for as long as it says.
func TestSunoGatewayDoesWhatTheTuningSays(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	f.addAccount(t, "acc3", 3, "tok3")
	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"error":"slow down","code":"rate_limited"}`)}, nil
	}
	tuning := DefaultSunoTuning()
	tuning.CooldownRateLimited = 7 * time.Minute
	tuning.FailoverAttempts = 2
	f.uc.UseTuning(tuning)

	before := f.uc.now()
	f.uc.Handle(context.Background(), syncAudio(rawKey))
	if len(tried) != tuning.FailoverAttempts {
		t.Fatalf("accounts tried: %v; want the %d the tuning allows", tried, tuning.FailoverAttempts)
	}
	for _, id := range tried {
		left := accountOf(t, f, id).CooldownUntil.Sub(before)
		if left < 6*time.Minute || left > tuning.CooldownRateLimited+time.Second {
			t.Fatalf("account %s is held back for %s; want about %s", id, left, tuning.CooldownRateLimited)
		}
	}
}

// Refusals end an account at the number the tuning says.
func TestSunoGatewayRetiresAnAccountAfterTheRefusalsTheTuningSays(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	f.tokens.refresh[acc.ID] = "fresh-tok"
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: http.StatusUnauthorized, Body: []byte(`{"error":"invalid token","code":"unauthorized"}`)}, nil
	}
	tuning := DefaultSunoTuning()
	tuning.TokenRefusalThreshold = 2
	f.uc.UseTuning(tuning)
	ctx := context.Background()

	f.uc.Handle(ctx, syncAudio(rawKey))
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusActive {
		t.Fatalf("after one refusal the account is %s; the tuning allows %d", got.Status, tuning.TokenRefusalThreshold)
	}
	f.uc.Handle(ctx, syncAudio(rawKey))
	if got := accountOf(t, f, acc.ID); got.Status != SunoAccountStatusError {
		t.Fatalf("after %d refusals in a row the account is %s; want error", tuning.TokenRefusalThreshold, got.Status)
	}
}

// The pipeline does what the tuning it is given says: when a clip is
// given up, how long its media is tried for, and when a clip is stale.
func TestSunoClipPipelineDoesWhatTheTuningSays(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	ctx := context.Background()
	tuning := DefaultSunoTuning()
	tuning.PollTimeout = 2 * time.Minute
	tuning.IngestTimeout = 3 * time.Minute
	p.pipeline.UseTuning(tuning)

	// The owner cannot be asked, so the clip waits, and is given up two
	// minutes in rather than ten.
	p.clip(t, &SunoClip{ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending})
	if err := p.accRepo.SetStatus(ctx, owner.ID, SunoAccountStatusError, "revoked"); err != nil {
		t.Fatal(err)
	}
	made := p.clock
	if err := p.pipeline.PollClip(ctx, SunoPollClipPayload{ClipID: "c-1", Attempt: 1, DeadlineAt: made.Add(tuning.PollTimeout)}); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	if c := p.stored(t, "c-1"); c.UpstreamStatus != ClipUpstreamQueued {
		t.Fatalf("clip = %s; two minutes were not up", c.UpstreamStatus)
	}
	p.clock = made.Add(tuning.PollTimeout + time.Second)
	if err := p.pipeline.PollClip(ctx, p.queue.polls[0]); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	if c := p.stored(t, "c-1"); c.UpstreamStatus != ClipUpstreamUnknown || c.ErrorStage != ClipErrStagePollTimeout {
		t.Fatalf("clip = %s/%s; want it given up two minutes in", c.UpstreamStatus, c.ErrorStage)
	}

	// A clip that is made has its media tried for as long as said.
	p.clip(t, &SunoClip{
		ClipID: "c-2", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/a.mp3", CreditsUsed: 5,
	})
	p.pipeline.emit(ctx, ClipEventUpstreamCompleted, p.stored(t, "c-2"))
	if len(p.queue.ingests) != 1 || !p.queue.ingests[0].DeadlineAt.Equal(p.clock.Add(tuning.IngestTimeout)) {
		t.Fatalf("ingests = %+v; want the clip's media given %s", p.queue.ingests, tuning.IngestTimeout)
	}

	// A clip nothing has been written to for a minute has lost what was
	// waiting for it: c-3 its poll, c-2 its try at media. No attempt may
	// be busy that long, or a clip would be called stale under it.
	tuning.StaleAfter = time.Minute
	tuning.SubmitAttemptTimeout = 20 * time.Second
	tuning.PollAttemptTimeout = 20 * time.Second
	tuning.IngestAttemptTimeout = 20 * time.Second
	p.pipeline.UseTuning(tuning)
	if p.pipeline.tuning.StaleAfter != time.Minute {
		t.Fatalf("stale after = %s; the tuning should have been set", p.pipeline.tuning.StaleAfter)
	}
	p.clip(t, &SunoClip{ClipID: "c-3", AccountID: owner.ID, UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending})
	p.clock = p.clock.Add(tuning.StaleAfter + time.Second)
	polls, ingests := len(p.queue.polls), len(p.queue.ingests)
	res, err := p.pipeline.SweepStale(ctx)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if res.Repolled != 1 || res.Reingesting != 1 || res.GivenUp != 0 ||
		len(p.queue.polls) != polls+1 || p.queue.polls[polls].ClipID != "c-3" ||
		len(p.queue.ingests) != ingests+1 || p.queue.ingests[ingests].ClipID != "c-2" {
		t.Fatalf("sweep = %+v, polls = %+v, ingests = %+v; want c-3 polled and c-2's media tried again after a minute", res, p.queue.polls, p.queue.ingests)
	}
}

type failingSettingRepo struct {
	loads int
	err   error
}

func (r *failingSettingRepo) Load(context.Context, string, any) (bool, error) {
	r.loads++
	return false, r.err
}

func (r *failingSettingRepo) Save(context.Context, string, any) error {
	return r.err
}

func TestSunoTuningStoreCachesErrorBackoff(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	repo := &failingSettingRepo{err: errors.New("db down")}
	store := NewSunoTuningStore(repo)
	store.now = func() time.Time { return now }

	got1 := store.Current(context.Background())
	got2 := store.Current(context.Background())
	if got1 != DefaultSunoTuning() || got2 != DefaultSunoTuning() {
		t.Fatalf("expected defaults on DB error, got %+v / %+v", got1, got2)
	}
	if repo.loads != 1 {
		t.Fatalf("loads during backoff = %d; want 1", repo.loads)
	}
	// After the backoff window expires, it retries loading.
	now = now.Add(sunoTuningErrorBackoff + time.Second)
	_ = store.Current(context.Background())
	if repo.loads != 2 {
		t.Fatalf("loads after backoff = %d; want 2", repo.loads)
	}
}
