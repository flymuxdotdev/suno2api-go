package biz

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

func secs(s int) *durationpb.Duration {
	return durationpb.New(time.Duration(s) * time.Second)
}

// A deployment that says nothing about the tuning gets what the code did
// before any of it could be set.
func TestSunoTuningDefaults(t *testing.T) {
	for name, c := range map[string]*conf.Suno{"no section": nil, "empty section": {}} {
		got, err := SunoTuningFromConfig(c)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != DefaultSunoTuning() {
			t.Fatalf("%s: tuning = %+v; want the defaults %+v", name, got, DefaultSunoTuning())
		}
	}
}

// Every key of the section reaches its own field, and what is left out
// stays at its default.
func TestSunoTuningFromConfigReadsEveryKey(t *testing.T) {
	c := &conf.Suno{
		FailoverAttempts: 7,
		Cooldown: &conf.Suno_Cooldown{
			RateLimited:   secs(101),
			OutOfCredits:  secs(102),
			UpstreamError: secs(103),
			TokenRefresh:  secs(104),
			ProxyInvalid:  secs(105),
		},
		TokenRefusal: &conf.Suno_TokenRefusal{Threshold: 9, Window: secs(7200)},
		RefreshLock:  &conf.Suno_RefreshLock{Ttl: secs(60), Wait: secs(10)},
		Clip: &conf.Suno_Clip{
			SubmitTimeout:        secs(600),
			SubmitRetryInterval:  secs(20),
			PollTimeout:          secs(700),
			IngestTimeout:        secs(800),
			SubmitAttemptTimeout: secs(200),
			PollAttemptTimeout:   secs(40),
			IngestAttemptTimeout: secs(210),
			StaleAfter:           secs(400),
		},
		Maintenance: &conf.Suno_Maintenance{AccountPoolInterval: secs(600), ClipSweepInterval: secs(120)},
	}
	got, err := SunoTuningFromConfig(c)
	if err != nil {
		t.Fatal(err)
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
		SubmitAttemptTimeout:  200 * time.Second,
		PollAttemptTimeout:    40 * time.Second,
		IngestAttemptTimeout:  210 * time.Second,
		StaleAfter:            400 * time.Second,
		AccountPoolInterval:   600 * time.Second,
		ClipSweepInterval:     120 * time.Second,
	}
	if got != want {
		t.Fatalf("tuning = %+v\nwant %+v", got, want)
	}

	// Only one key set: it is read, and the rest are the defaults.
	partial, err := SunoTuningFromConfig(&conf.Suno{Clip: &conf.Suno_Clip{PollTimeout: secs(1234)}})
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

// What breaks a rule is refused, naming the key, so that the server stops
// before it has anything to undo.
func TestSunoTuningFromConfigRefusesWhatBreaksItsRules(t *testing.T) {
	cases := []struct {
		name  string
		set   func(c *conf.Suno)
		wants string
	}{
		{"a negative duration", func(c *conf.Suno) { c.Cooldown = &conf.Suno_Cooldown{RateLimited: secs(-5)} },
			"suno.cooldown.rate_limited: must not be negative, got -5s"},
		{"a negative count", func(c *conf.Suno) { c.FailoverAttempts = -1 },
			"suno.failover_attempts: must not be negative, got -1"},
		{"a cooldown longer than a day", func(c *conf.Suno) { c.Cooldown = &conf.Suno_Cooldown{UpstreamError: secs(86401)} },
			"suno.cooldown.upstream_error: 24h0m1s is longer than a cooldown may be set"},
		{"a window shorter than a second", func(c *conf.Suno) {
			c.TokenRefusal = &conf.Suno_TokenRefusal{Window: durationpb.New(500 * time.Millisecond)}
		},
			"suno.token_refusal.window: 500ms is less than the 1s it is counted in"},
		{"a right to refresh shorter than a refresh", func(c *conf.Suno) { c.RefreshLock = &conf.Suno_RefreshLock{Ttl: secs(20)} },
			"suno.refresh_lock.ttl: 20s is shorter than the 30s a refresh may take"},
		{"a wait as long as the right lasts", func(c *conf.Suno) { c.RefreshLock = &conf.Suno_RefreshLock{Ttl: secs(40), Wait: secs(40)} },
			"suno.refresh_lock.wait: 40s is not shorter than suno.refresh_lock.ttl: 40s"},
		{"a submit attempt longer than the submission", func(c *conf.Suno) { c.Clip = &conf.Suno_Clip{SubmitAttemptTimeout: secs(301)} },
			"suno.clip.submit_attempt_timeout: 5m1s is longer than suno.clip.submit_timeout: 5m0s"},
		{"a poll attempt longer than the polling", func(c *conf.Suno) { c.Clip = &conf.Suno_Clip{PollAttemptTimeout: secs(601)} },
			"suno.clip.poll_attempt_timeout: 10m1s is longer than suno.clip.poll_timeout: 10m0s"},
		{"an ingest attempt longer than the ingesting", func(c *conf.Suno) { c.Clip = &conf.Suno_Clip{IngestAttemptTimeout: secs(901)} },
			"suno.clip.ingest_attempt_timeout: 15m1s is longer than suno.clip.ingest_timeout: 15m0s"},
		{"a retry interval longer than the submission", func(c *conf.Suno) { c.Clip = &conf.Suno_Clip{SubmitRetryInterval: secs(301)} },
			"suno.clip.submit_retry_interval: 5m1s is longer than suno.clip.submit_timeout: 5m0s"},
		{"a clip called stale while an attempt is still busy", func(c *conf.Suno) { c.Clip = &conf.Suno_Clip{StaleAfter: secs(180)} },
			"suno.clip.stale_after: 3m0s does not exceed the longest attempt timeout, 3m0s"},
		{"the pool maintained too often", func(c *conf.Suno) { c.Maintenance = &conf.Suno_Maintenance{AccountPoolInterval: secs(59)} },
			"suno.maintenance.account_pool_interval: 59s is shorter than the 1m0s a maintenance job may be run at"},
		{"the clips swept too often", func(c *conf.Suno) { c.Maintenance = &conf.Suno_Maintenance{ClipSweepInterval: secs(30)} },
			"suno.maintenance.clip_sweep_interval: 30s is shorter than the 1m0s a maintenance job may be run at"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &conf.Suno{}
			tc.set(c)
			_, err := SunoTuningFromConfig(c)
			if err == nil || !strings.Contains(err.Error(), tc.wants) {
				t.Fatalf("error = %v; want one that says %q", err, tc.wants)
			}
		})
	}

	// Right at the edge of the rules is allowed.
	edge, err := SunoTuningFromConfig(&conf.Suno{
		Cooldown:     &conf.Suno_Cooldown{RateLimited: secs(86400)},
		TokenRefusal: &conf.Suno_TokenRefusal{Threshold: 1, Window: secs(1)},
		RefreshLock:  &conf.Suno_RefreshLock{Ttl: secs(30), Wait: secs(29)},
		Clip:         &conf.Suno_Clip{PollAttemptTimeout: secs(600), StaleAfter: secs(601)},
		Maintenance:  &conf.Suno_Maintenance{ClipSweepInterval: secs(60)},
	})
	if err != nil {
		t.Fatalf("a tuning at the edge of the rules was refused: %v", err)
	}
	if edge.PollAttemptTimeout != edge.PollTimeout {
		t.Fatalf("poll attempt = %s, polling = %s; an attempt may take as long as the whole", edge.PollAttemptTimeout, edge.PollTimeout)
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
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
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
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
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

// The pool maintenance leaves an account without credits alone for as long
// as the tuning says.
func TestMaintainPoolCoolsForAsLongAsTheTuningSays(t *testing.T) {
	f := newPoolFixture(t)
	ctx := context.Background()
	broke := f.add(t, "broke", SunoAccountStatusActive)
	f.credits["broke"] = 0
	tuning := DefaultSunoTuning()
	tuning.CooldownOutOfCredits = time.Hour
	f.uc.UseTuning(tuning)

	if _, err := f.uc.MaintainPool(ctx); err != nil {
		t.Fatalf("MaintainPool: %v", err)
	}
	if left := time.Until(*f.account(t, broke.ID).CooldownUntil); left < 59*time.Minute {
		t.Fatalf("cooldown lasts %s; want about the hour the tuning says", left)
	}
}
