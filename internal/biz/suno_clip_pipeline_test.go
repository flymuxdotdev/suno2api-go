package biz

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeMediaFetcher is a driver that fetches a clip's media itself, as the
// oauth driver does for Suno's encrypted v6 audio. Its reads come from the
// fixture's driver.
type fakeMediaFetcher struct {
	base       *fakeSunoDriver
	audioCalls int
	audio      func(req SunoUpstreamRequest) ([]byte, string, error)
}

func (d *fakeMediaFetcher) AuthType() string               { return d.base.AuthType() }
func (d *fakeMediaFetcher) Supports(c SunoCapability) bool { return d.base.Supports(c) }
func (d *fakeMediaFetcher) Forward(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	return d.base.Forward(ctx, req)
}

func (d *fakeMediaFetcher) FetchClipAudio(_ context.Context, req SunoUpstreamRequest, _, _ string) ([]byte, string, error) {
	d.audioCalls++
	return d.audio(req)
}

func (d *fakeMediaFetcher) FetchMedia(context.Context, SunoUpstreamRequest, string) ([]byte, string, error) {
	return []byte("jpg-bytes"), "image/jpeg", nil
}

// eventRecorder keeps the clip events it is shown, refunds included.
type eventRecorder struct {
	events []ClipEvent
}

func (o *eventRecorder) OnClipEvent(_ context.Context, ev ClipEvent) { o.events = append(o.events, ev) }

// pipelineFixture wires the pipeline on a clock the test moves by hand.
type pipelineFixture struct {
	*gatewayFixture
	clips    *memSunoClipRepo
	tasks    *memSunoTaskRepo
	queue    *memSunoClipQueue
	store    *memObjectStore
	events   *eventRecorder
	pipeline *SunoClipPipelineUsecase
	clock    time.Time
}

// newPipelineFixture wires the pipeline; drv nil means the fixture's own
// driver.
func newPipelineFixture(t *testing.T, drv SunoDriver) *pipelineFixture {
	t.Helper()
	f := newGatewayFixture()
	if drv == nil {
		drv = f.driver
	}
	if fetcher, ok := drv.(*fakeMediaFetcher); ok {
		fetcher.base = f.driver
	}
	p := &pipelineFixture{
		gatewayFixture: f,
		clips:          newMemSunoClipRepo(),
		tasks:          newMemSunoTaskRepo(),
		queue:          &memSunoClipQueue{},
		store:          newMemObjectStore(),
		events:         &eventRecorder{},
		clock:          time.Now().UTC(),
	}
	p.pipeline = NewSunoClipPipelineUsecase(p.clips, p.tasks, p.queue, p.store, f.accRepo, f.tokens, nil, []SunoDriver{drv})
	p.pipeline.AddObserver(p.events)
	p.pipeline.now = func() time.Time { return p.clock }
	p.clips.now = func() time.Time { return p.clock }
	p.tasks.now = func() time.Time { return p.clock }
	return p
}

func (p *pipelineFixture) clip(t *testing.T, c *SunoClip) {
	t.Helper()
	if err := p.clips.UpsertSubmitted(context.Background(), c); err != nil {
		t.Fatalf("clip %s: %v", c.ClipID, err)
	}
}

func (p *pipelineFixture) stored(t *testing.T, id string) *SunoClip {
	t.Helper()
	c, err := p.clips.GetByClipID(context.Background(), id)
	if err != nil {
		t.Fatalf("clip %s: %v", id, err)
	}
	return c
}

// A clip can only be read from the account that made it: Suno answers any
// other with 404, which says nothing about the generation. While that
// account cannot be used the clip is waited for, and at the deadline it is
// given up as unknown, not as a failure.
func TestPollAsksOnlyTheAccountThatMadeTheClip(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	other := p.addAccount(t, "other", 2, "tok-other")
	ctx := context.Background()
	p.clip(t, &SunoClip{
		ClipID: "c-1", AccountID: owner.ID, APIKeyID: uuid.New(), Operation: "generate",
		UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending, CreditsUsed: 5,
	})
	var asked []uuid.UUID
	p.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		asked = append(asked, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusNotFound, Body: []byte(`{}`)}, nil
	}
	if err := p.accRepo.SetStatus(ctx, owner.ID, SunoAccountStatusError, "session revoked"); err != nil {
		t.Fatal(err)
	}
	deadline := p.clock.Add(p.pipeline.tuning.PollTimeout)

	if err := p.pipeline.PollClip(ctx, SunoPollClipPayload{ClipID: "c-1", Attempt: 4, DeadlineAt: deadline}); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	if len(asked) != 0 {
		t.Fatalf("accounts asked: %v; no account stands in for the one that made the clip", asked)
	}
	if len(p.queue.polls) != 1 || p.queue.polls[0].Attempt != 5 || !p.queue.polls[0].DeadlineAt.Equal(deadline) {
		t.Fatalf("polls = %+v; want one more check under the same deadline", p.queue.polls)
	}
	if c := p.stored(t, "c-1"); c.UpstreamStatus != ClipUpstreamQueued {
		t.Fatalf("clip = %s; it should have been left as it was", c.UpstreamStatus)
	}
	if c := p.stored(t, "c-1"); !strings.Contains(c.ErrorMessage, "account that owns the clip cannot be used: the account is error") {
		t.Fatalf("waiting for %q; want what it is waiting for kept with it", c.ErrorMessage)
	}
	if o := accountOf(t, p.gatewayFixture, other.ID); o.CooldownUntil != nil || o.FailureCount != 0 {
		t.Fatalf("the other account: cooldown %v, failures %d; it was never asked", o.CooldownUntil, o.FailureCount)
	}

	// The owner comes back and is asked, but the answer may pass too.
	if err := p.accRepo.SetStatus(ctx, owner.ID, SunoAccountStatusActive, ""); err != nil {
		t.Fatal(err)
	}
	p.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		asked = append(asked, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusServiceUnavailable, Body: []byte(`{}`)}, nil
	}
	if err := p.pipeline.PollClip(ctx, p.queue.polls[0]); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	if len(asked) != 1 || asked[0] != owner.ID {
		t.Fatalf("accounts asked: %v; the owner is the one to ask once it can be", asked)
	}

	// The deadline passes with the clip still unanswered: unknown, which is
	// neither a failure nor a success.
	p.clock = deadline.Add(time.Second)
	if err := p.pipeline.PollClip(ctx, p.queue.polls[1]); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	c := p.stored(t, "c-1")
	if c.UpstreamStatus != ClipUpstreamUnknown || c.ErrorStage != ClipErrStagePollTimeout ||
		!strings.Contains(c.ErrorMessage, "exceeded max retry duration") || !strings.Contains(c.ErrorMessage, "suno poll status 503") {
		t.Fatalf("clip = %s/%s %q; want it given up as unknown, saying what the last try met", c.UpstreamStatus, c.ErrorStage, c.ErrorMessage)
	}
	if c.CreditsUsed != 5 {
		t.Fatalf("credits = %d; an outcome that is not known refunds nothing", c.CreditsUsed)
	}
}

// An answer that may pass is waited out under the clip's own deadline,
// instead of being handed to the worker's few retries, which gave up on the
// clip after about a minute of a ten-minute allowance.
func TestPollWaitsOutAnswersThatMayPass(t *testing.T) {
	cases := []struct {
		name   string
		answer func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error)
	}{
		{"a 5xx", refuse(http.StatusServiceUnavailable, `{"error":"upstream error"}`)},
		{"a 429", refuse(http.StatusTooManyRequests, `{"error":"too many requests"}`)},
		{"a 401", refuse(http.StatusUnauthorized, `{"error":"token expired"}`)},
		{"a network fault", func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			return nil, errors.New("connection reset by peer")
		}},
		{"a 2xx that is not a clip", refuse(http.StatusOK, `<html>checking your browser</html>`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPipelineFixture(t, nil)
			owner := p.addAccount(t, "owner", 1, "tok-owner")
			ctx := context.Background()
			p.clip(t, &SunoClip{
				ClipID: "c-1", AccountID: owner.ID, APIKeyID: uuid.New(),
				UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending, CreditsUsed: 5,
			})
			p.driver.fn = tc.answer
			deadline := p.clock.Add(p.pipeline.tuning.PollTimeout)

			if err := p.pipeline.PollClip(ctx, SunoPollClipPayload{ClipID: "c-1", Attempt: 2, DeadlineAt: deadline}); err != nil {
				t.Fatalf("PollClip: %v; an answer that may pass is waited out here", err)
			}
			if c := p.stored(t, "c-1"); c.UpstreamStatus != ClipUpstreamQueued {
				t.Fatalf("clip = %+v; it should neither have failed nor been given up", c)
			}
			if len(p.queue.polls) != 1 {
				t.Fatalf("polls = %+v; want exactly one more check", p.queue.polls)
			}
			next, delay := p.queue.polls[0], p.queue.delays[len(p.queue.delays)-1]
			if next.Attempt != 3 || !next.DeadlineAt.Equal(deadline) {
				t.Fatalf("next poll = %+v; want it as attempt 3 under the same deadline", next)
			}
			if delay < 4*time.Second || delay > 10*time.Second {
				t.Fatalf("delay = %v; want the usual step for a third check", delay)
			}
			if a := accountOf(t, p.gatewayFixture, owner.ID); a.CooldownUntil != nil {
				t.Fatalf("cooldown %v; a poll costs the account nothing, whatever it answers", a.CooldownUntil)
			}
		})
	}
}

// From its own account, a 404 is an answer: the clip is gone, and the
// generation is a failure that is refunded.
func TestPollTreatsTheOwnersNotFoundAsAFailure(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	ctx := context.Background()
	p.clip(t, &SunoClip{
		ClipID: "c-1", AccountID: owner.ID, APIKeyID: uuid.New(), RequestID: "req-1",
		UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending, CreditsUsed: 5,
	})
	p.driver.fn = refuse(http.StatusNotFound, `{"error":"not found","code":"not_found"}`)

	if err := p.pipeline.PollClip(ctx, SunoPollClipPayload{ClipID: "c-1", Attempt: 2, DeadlineAt: p.clock.Add(p.pipeline.tuning.PollTimeout)}); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	c := p.stored(t, "c-1")
	if c.UpstreamStatus != ClipUpstreamError || c.ErrorStage != ClipErrStageUpstream || c.CreditsUsed != 0 {
		t.Fatalf("clip = %s/%s with %d credits; want a refunded failure", c.UpstreamStatus, c.ErrorStage, c.CreditsUsed)
	}
	if len(p.queue.polls) != 0 {
		t.Fatalf("polls = %+v; a finished clip is not asked about again", p.queue.polls)
	}
	refunded := 0
	for _, ev := range p.events.events {
		if ev.Type == ClipEventUpstreamFailed {
			refunded = ev.RefundCredits
		}
	}
	if refunded != 5 {
		t.Fatalf("refund = %d; want the 5 credits the clip had cost", refunded)
	}
}

// When the next check cannot be put in the queue, this delivery is tried
// again rather than the clip being left with nothing waiting for it.
func TestPollHandsBackWhatItCannotSchedule(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	p.clip(t, &SunoClip{ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending})
	p.driver.fn = refuse(http.StatusServiceUnavailable, `{}`)
	p.queue.pollErr = errors.New("queue is down")

	err := p.pipeline.PollClip(context.Background(), SunoPollClipPayload{ClipID: "c-1", Attempt: 2, DeadlineAt: p.clock.Add(p.pipeline.tuning.PollTimeout)})
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("PollClip = %v; want what Suno answered handed back", err)
	}
	if c := p.stored(t, "c-1"); c.UpstreamStatus != ClipUpstreamQueued {
		t.Fatalf("clip = %s; it should have been left as it was", c.UpstreamStatus)
	}
}

// A poll that came without a deadline is given the usual one: none runs
// forever.
func TestAPollWithoutADeadlineIsGivenOne(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	p.clip(t, &SunoClip{ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending})
	p.driver.fn = refuse(http.StatusOK, `{"id":"c-1","status":"streaming"}`)

	if err := p.pipeline.PollClip(context.Background(), SunoPollClipPayload{ClipID: "c-1", Attempt: 1}); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	if len(p.queue.polls) != 1 || !p.queue.polls[0].DeadlineAt.Equal(p.clock.Add(p.pipeline.tuning.PollTimeout)) {
		t.Fatalf("polls = %+v; want the next check under the usual deadline", p.queue.polls)
	}
}

// Suno's v6 audio is encrypted, and only the driver that knows the clip's
// account can decrypt it. A bare download is never settled for: the clip
// waits for what it needs, and at the deadline its media is given up, with
// the generation still on record as complete.
func TestIngestNeverSettlesForABareDownloadOfEncryptedAudio(t *testing.T) {
	drv := &fakeMediaFetcher{audio: func(req SunoUpstreamRequest) ([]byte, string, error) {
		if req.AccessToken == "" {
			return nil, "", errors.New("suno oauth fetch audio: no token")
		}
		return []byte("mp3-bytes"), "audio/mpeg", nil
	}}
	p := newPipelineFixture(t, drv)
	owner := p.addAccount(t, "owner", 1, "")
	bare := 0
	p.pipeline.httpGet = func(_ context.Context, _ string) ([]byte, string, error) {
		bare++
		return []byte("ciphertext"), "application/octet-stream", nil
	}
	p.clip(t, &SunoClip{
		ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/a.mp3", CreditsUsed: 5,
	})
	deadline := p.clock.Add(p.pipeline.tuning.IngestTimeout)
	ctx := context.Background()

	if err := p.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{ClipID: "c-1", Attempt: 1, DeadlineAt: deadline}); err != nil {
		t.Fatalf("IngestMedia: %v; a try that may get through is waited for here", err)
	}
	if bare != 0 || drv.audioCalls != 1 {
		t.Fatalf("bare downloads = %d, driver = %d; only the driver may fetch encrypted audio", bare, drv.audioCalls)
	}
	if c := p.stored(t, "c-1"); c.MediaStatus != ClipMediaProcessing || c.AudioObjectKey != "" {
		t.Fatalf("clip = %s with audio %q; nothing should have been stored", c.MediaStatus, c.AudioObjectKey)
	}
	if len(p.store.objects) != 0 {
		t.Fatalf("stored objects = %d; ciphertext is not a song", len(p.store.objects))
	}
	if len(p.queue.ingests) != 1 || p.queue.ingests[0].Attempt != 2 || !p.queue.ingests[0].DeadlineAt.Equal(deadline) {
		t.Fatalf("ingests = %+v; want one more try under the same deadline", p.queue.ingests)
	}
	if delay := p.queue.delays[len(p.queue.delays)-1]; delay != ComputeIngestBackoff(2) {
		t.Fatalf("delay = %v; want the usual step before a second try", delay)
	}
	if c := p.stored(t, "c-1"); !strings.Contains(c.ErrorMessage, "no token") {
		t.Fatalf("waiting for %q; want what it is waiting for kept with it", c.ErrorMessage)
	}

	// The deadline passes with the token still missing.
	p.clock = deadline.Add(time.Second)
	if err := p.pipeline.IngestMedia(ctx, p.queue.ingests[0]); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	c := p.stored(t, "c-1")
	if c.UpstreamStatus != ClipUpstreamComplete || c.MediaStatus != ClipMediaFailed ||
		c.ErrorStage != ClipErrStageMediaIngest || !strings.Contains(c.ErrorMessage, "no token") ||
		!strings.Contains(c.ErrorMessage, "exceeded max retry duration") {
		t.Fatalf("clip = %s/%s %q; want the media given up, the generation not", c.UpstreamStatus, c.MediaStatus, c.ErrorMessage)
	}
	if c.CreditsUsed != 5 {
		t.Fatalf("credits = %d; the song was made and paid for", c.CreditsUsed)
	}
}

// A clip said to be complete that has no audio would have been marked
// ready, and its download would have answered "processing" for good.
func TestIngestFailsACompleteClipThatHasNoAudio(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	p.clip(t, &SunoClip{ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending, CreditsUsed: 5})

	if err := p.pipeline.IngestMedia(context.Background(), SunoMediaIngestPayload{
		ClipID: "c-1", Attempt: 1, DeadlineAt: p.clock.Add(p.pipeline.tuning.IngestTimeout),
	}); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	c := p.stored(t, "c-1")
	if c.MediaStatus != ClipMediaFailed || !strings.Contains(c.ErrorMessage, "without an audio file") {
		t.Fatalf("clip = %s %q; want the media given up with the reason", c.MediaStatus, c.ErrorMessage)
	}
	if len(p.queue.ingests) != 0 || len(p.store.objects) != 0 {
		t.Fatalf("ingests = %d, objects = %d; waiting cannot bring an audio file out", len(p.queue.ingests), len(p.store.objects))
	}
}

// A download that fails just now is tried again later, and the try that
// gets through makes the clip ready.
func TestIngestSucceedsOnALaterTry(t *testing.T) {
	calls := 0
	drv := &fakeMediaFetcher{audio: func(req SunoUpstreamRequest) ([]byte, string, error) {
		calls++
		if calls == 1 {
			return nil, "", errors.New("connection reset by peer")
		}
		return []byte("mp3-bytes"), "audio/mpeg", nil
	}}
	p := newPipelineFixture(t, drv)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	p.clip(t, &SunoClip{
		ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/a.mp3", UpstreamCoverURL: "https://cdn.suno.ai/c.jpg", CreditsUsed: 5,
	})
	deadline := p.clock.Add(p.pipeline.tuning.IngestTimeout)
	ctx := context.Background()

	if err := p.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{ClipID: "c-1", Attempt: 1, DeadlineAt: deadline}); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	if c := p.stored(t, "c-1"); c.MediaStatus != ClipMediaProcessing || len(p.queue.ingests) != 1 {
		t.Fatalf("clip = %s with %d tries queued; want it waiting for another try", c.MediaStatus, len(p.queue.ingests))
	}

	if err := p.pipeline.IngestMedia(ctx, p.queue.ingests[0]); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	c := p.stored(t, "c-1")
	if c.MediaStatus != ClipMediaReady || c.AudioObjectKey != ClipAudioObjectKey("c-1") || string(p.store.objects[c.AudioObjectKey]) != "mp3-bytes" {
		t.Fatalf("clip = %s with audio %q; want the song stored", c.MediaStatus, c.AudioObjectKey)
	}
	last := p.events.events[len(p.events.events)-1]
	if last.Type != ClipEventMediaReady {
		t.Fatalf("last event = %s; want the clip ready once", last.Type)
	}
}

// A submission the worker stopped retrying is closed like one that failed:
// the clips say why, the key's reservation is given back, and the request's
// log does not stay running.
func TestAbandonedSubmissionIsClosed(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCredits, nil)
	f.addAccount(t, "acc1", 1, "tok1")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	f.uc.pipeline.AddObserver(NewUsageLogClipObserver(f.logRepo, f.keyRepo))
	ctx := context.Background()

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]
	k, _ := f.keyRepo.Get(ctx, key.ID)
	if k.Credits != 10 {
		t.Fatalf("credits = %d; want ten held for the two clips", k.Credits)
	}

	f.uc.AbandonSubmission(ctx, payload, errors.New("storage is down"))
	task, err := taskRepo.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitTimeout || task.ErrorMessage != "storage is down" {
		t.Fatalf("task %s = %+v, %v; want it closed with submit_timeout", payload.TaskID, task, err)
	}
	if k, _ = f.keyRepo.Get(ctx, key.ID); k.Credits != 0 {
		t.Fatalf("credits = %d; the reservation should have been given back", k.Credits)
	}
	entry, err := f.logRepo.GetByRequestID(ctx, payload.RequestID)
	if err != nil || entry.Status != UsageStatusFailed || entry.Credits != 0 {
		t.Fatalf("log = %+v, %v; want it closed as failed", entry, err)
	}

	// Told again, it gives nothing back twice.
	f.uc.AbandonSubmission(ctx, payload, errors.New("told again"))
	if k, _ = f.keyRepo.Get(ctx, key.ID); k.Credits != 0 || k.TotalCalls != 1 {
		t.Fatalf("key = %+v; a closed submission should have been left alone", k)
	}
}

// A submission that went through is left alone by the worker's giving up.
func TestAbandoningLeavesASubmissionThatWentThroughAlone(t *testing.T) {
	f, rawKey, _, clipRepo, taskRepo, queue := asyncFixture(t)
	f.driver.fn = refuse(http.StatusOK, `{"id":"up-1","status":"submitted"}`)
	ctx := context.Background()

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	f.uc.AbandonSubmission(ctx, payload, errors.New("told again"))
	if task, _ := taskRepo.Get(ctx, payload.TaskID); !task.IsSubmitted() || task.Status == ClipUpstreamError {
		t.Fatalf("task = %+v; it was submitted, and should have been left as it is", task)
	}
	if c, err := clipRepo.GetByClipID(ctx, "up-1"); err != nil || c.UpstreamStatus == ClipUpstreamError {
		t.Fatalf("clip = %+v, %v; it was made, and should have been left as it is", c, err)
	}
}

// settleSpy notes the context each settlement is given.
type settleSpy struct {
	SunoAPIKeyRepo
	ctxErrs []error
}

func (s *settleSpy) AdjustUsage(ctx context.Context, id uuid.UUID, deltaTotalCalls, deltaSuccessCalls, deltaSongs, deltaCredits int64, at time.Time) error {
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	return s.SunoAPIKeyRepo.AdjustUsage(ctx, id, deltaTotalCalls, deltaSuccessCalls, deltaSongs, deltaCredits, at)
}

// A caller that hangs up cancels its request. What it owes and what happened
// are written all the same, and no account is held against its going away.
func TestQuotaIsSettledAfterTheClientHangsUp(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCredits, nil)
	acc := f.addAccount(t, "acc1", 1, "tok1")
	spy := &settleSpy{SunoAPIKeyRepo: f.keyRepo}
	f.uc.keyRepo = spy
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		// The client went away while Suno was thinking.
		cancel()
		return nil, errors.New("context canceled")
	}

	resp := f.uc.Handle(ctx, syncAudio(rawKey))
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d; the call that was cut short fails", resp.StatusCode)
	}
	if len(spy.ctxErrs) == 0 {
		t.Fatal("the reservation was never settled")
	}
	for _, err := range spy.ctxErrs {
		if err != nil {
			t.Fatalf("a settlement was given the caller's context: %v", err)
		}
	}
	if k, _ := f.keyRepo.Get(context.Background(), key.ID); k.Credits != 0 {
		t.Fatalf("credits = %d; the reservation should have been given back", k.Credits)
	}
	if entry, err := f.logRepo.GetByRequestID(context.Background(), resp.RequestID); err != nil || entry.Status != UsageStatusFailed {
		t.Fatalf("log = %+v, %v; what happened should be on record", entry, err)
	}
	if a := accountOf(t, f, acc.ID); a.CooldownUntil != nil || a.FailureCount != 0 {
		t.Fatalf("account: cooldown %v, failures %d; the client's going away is not its fault", a.CooldownUntil, a.FailureCount)
	}
}

// A task can be lost with its queue, or spend its retries on a storage
// fault. The sweep gives the clips it left behind what they were waiting
// for: a poll, a try at their media, or an end. A clip that is done, or
// already given up, is not touched.
func TestSweepGivesBackWhatLostTasksLeftWaiting(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	ctx := context.Background()
	p.clip(t, &SunoClip{ClipID: "polling", AccountID: owner.ID, UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending, CreditsUsed: 5})
	p.clip(t, &SunoClip{ClipID: "ingesting", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaProcessing, CreditsUsed: 5})
	unrecordedTaskID := uuid.New()
	if err := p.tasks.Create(ctx, &SunoTask{
		ID: unrecordedTaskID, APIKeyID: uuid.New(), RequestID: "req-1",
		Operation: "generate", Status: ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatal(err)
	}
	p.clip(t, &SunoClip{ClipID: "ready", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady})
	p.clip(t, &SunoClip{ClipID: "failed", AccountID: owner.ID, UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending})
	p.clip(t, &SunoClip{ClipID: "media-failed", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaFailed})
	made := p.clock

	// Eight minutes on: nothing has been written to any of them. A
	// submission still has the two minutes of its own it has left.
	p.clock = made.Add(8 * time.Minute)
	res, err := p.pipeline.SweepStale(ctx)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if res.Repolled != 1 || res.Reingesting != 1 || res.GivenUp != 0 {
		t.Fatalf("sweep = %+v; want one clip asked about again and one's media tried again", res)
	}
	if len(p.queue.polls) != 1 || p.queue.polls[0].ClipID != "polling" || !p.queue.polls[0].DeadlineAt.Equal(made.Add(p.pipeline.tuning.SubmitTimeout+p.pipeline.tuning.PollTimeout)) {
		t.Fatalf("polls = %+v; want the lost poll put back under the clip's own deadline", p.queue.polls)
	}
	if len(p.queue.ingests) != 1 || p.queue.ingests[0].ClipID != "ingesting" || !p.queue.ingests[0].DeadlineAt.Equal(made.Add(p.pipeline.tuning.IngestTimeout)) {
		t.Fatalf("ingests = %+v; want the lost try put back under the clip's own deadline", p.queue.ingests)
	}
	if c := p.stored(t, "polling"); c.UpstreamStatus != ClipUpstreamQueued || !strings.Contains(c.ErrorMessage, "asked about again") {
		t.Fatalf("clip = %+v; want it unchanged but for why it is waiting", c)
	}
	if task, _ := p.tasks.Get(ctx, unrecordedTaskID); task.Status != ClipUpstreamSubmitted {
		t.Fatalf("task = %s; its submission's time was not up", task.Status)
	}

	// A minute later nothing is asked for the same clip again: asking was
	// written down, and counts as progress.
	p.clock = made.Add(9 * time.Minute)
	if res, err = p.pipeline.SweepStale(ctx); err != nil || res.Repolled+res.Reingesting != 0 {
		t.Fatalf("sweep = %+v, %v; want nothing asked for again at once", res, err)
	}
	if len(p.queue.polls) != 1 || len(p.queue.ingests) != 1 {
		t.Fatalf("polls = %d, ingests = %d; want one of each", len(p.queue.polls), len(p.queue.ingests))
	}

	// Three minutes more: the submission that was never recorded is given
	// up as unknown, which claims neither success nor failure.
	p.clock = made.Add(12 * time.Minute)
	if res, err = p.pipeline.SweepStale(ctx); err != nil || res.GivenUp != 1 {
		t.Fatalf("sweep = %+v, %v; want the unrecorded submission given up", res, err)
	}
	task, _ := p.tasks.Get(ctx, unrecordedTaskID)
	if task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitTimeout || !strings.Contains(task.ErrorMessage, "whether Suno made the clips is unknown") {
		t.Fatalf("task = %s/%s %q; want it unknown, saying so", task.Status, task.ErrorStage, task.ErrorMessage)
	}
}

// A request does not stay running once every one of its clips has ended,
// whatever became of the task that was to close it.
func TestARequestEndsOnceEveryClipHasEnded(t *testing.T) {
	ctx := context.Background()
	logs := &memSunoUsageLogRepo{}
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "req-1", Operation: "generate", Status: UsageStatusRunning,
		Clips: []SunoUsageClip{{ID: "clip-1", Status: ClipUpstreamSubmitted}, {ID: "clip-2", Status: ClipUpstreamSubmitted}},
	})
	obs := NewUsageLogClipObserver(logs, nil)

	// The first clip fails: the request waits for the second.
	obs.OnClipEvent(ctx, ClipEvent{Type: ClipEventUpstreamFailed, Clip: &SunoClip{
		ClipID: "clip-1", RequestID: "req-1", UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending,
	}})
	if got, _ := logs.GetByRequestID(ctx, "req-1"); got.Status != UsageStatusRunning {
		t.Fatalf("status = %s; a clip is still being made", got.Status)
	}
	// The second is made, but its media is not in yet.
	obs.OnClipEvent(ctx, ClipEvent{Type: ClipEventUpstreamCompleted, Clip: &SunoClip{
		ClipID: "clip-2", RequestID: "req-1", UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
	}})
	if got, _ := logs.GetByRequestID(ctx, "req-1"); got.Status != UsageStatusRunning {
		t.Fatalf("status = %s; the second clip is not done until its media is in", got.Status)
	}
	// It is: the request is over, and failed for the first clip.
	obs.OnClipEvent(ctx, ClipEvent{Type: ClipEventMediaReady, Clip: &SunoClip{
		ClipID: "clip-2", RequestID: "req-1", UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
	}})
	if got, _ := logs.GetByRequestID(ctx, "req-1"); got.Status != UsageStatusFailed {
		t.Fatalf("status = %s; want the request closed as failed", got.Status)
	}
}
