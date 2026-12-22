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
	media      func(mediaURL string) ([]byte, string, error)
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

func (d *fakeMediaFetcher) FetchMedia(_ context.Context, _ SunoUpstreamRequest, mediaURL string) ([]byte, string, error) {
	if d.media != nil {
		return d.media(mediaURL)
	}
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
	p.tasks.clips = p.clips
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
	p.clip(t, &SunoClip{
		ClipID: "c-1", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/a.mp3", CreditsUsed: 5,
	})
	deadline := p.clock.Add(p.pipeline.tuning.IngestTimeout)
	ctx := context.Background()

	if err := p.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{ClipID: "c-1", Attempt: 1, DeadlineAt: deadline}); err != nil {
		t.Fatalf("IngestMedia: %v; a try that may get through is waited for here", err)
	}
	if drv.audioCalls != 1 {
		t.Fatalf("driver = %d; only the driver may fetch encrypted audio", drv.audioCalls)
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
	if c := p.stored(t, "c-1"); strings.Contains(c.ErrorMessage, "no token") || c.ErrorMessage == "" {
		t.Fatalf("waiting for %q; want sanitized client-safe message without internal token details", c.ErrorMessage)
	}

	// The deadline passes with the token still missing.
	p.clock = deadline.Add(time.Second)
	if err := p.pipeline.IngestMedia(ctx, p.queue.ingests[0]); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	c := p.stored(t, "c-1")
	if c.UpstreamStatus != ClipUpstreamComplete || c.MediaStatus != ClipMediaFailed ||
		c.ErrorStage != ClipErrStageMediaIngest || strings.Contains(c.ErrorMessage, "no token") ||
		!strings.Contains(c.ErrorMessage, "exceeded max retry duration") {
		t.Fatalf("clip = %s/%s %q; want the media given up with sanitized message, the generation not", c.UpstreamStatus, c.MediaStatus, c.ErrorMessage)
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
// the clips say why, the key counts a failed call, and the request's log
// does not stay running.
func TestAbandonedSubmissionIsClosed(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")
	f.addAccount(t, "acc1", 1, "tok1")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	f.uc.pipeline.AddObserver(NewUsageLogClipObserver(f.logRepo))
	ctx := context.Background()

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]
	k, _ := f.keyRepo.Get(ctx, key.ID)
	if k.TotalCalls != 0 {
		t.Fatalf("calls = %d; a queued call is counted by its worker", k.TotalCalls)
	}

	f.uc.AbandonSubmission(ctx, payload, errors.New("storage is down"))
	task, err := taskRepo.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitTimeout || strings.Contains(task.ErrorMessage, "storage is down") || task.ErrorMessage == "" {
		t.Fatalf("task %s = %+v, %v; want it closed with submit_timeout and sanitized client message", payload.TaskID, task, err)
	}
	if k, _ = f.keyRepo.Get(ctx, key.ID); k.TotalCalls != 1 || k.SuccessfulCalls != 0 {
		t.Fatalf("key = %+v; want one failed call counted", k)
	}
	entry, err := f.logRepo.GetByRequestID(ctx, payload.RequestID)
	if err != nil || entry.Status != UsageStatusFailed || entry.Credits != 0 || !strings.Contains(entry.ErrorMessage, "storage is down") {
		t.Fatalf("log = %+v, %v; want it closed as failed with raw admin error", entry, err)
	}

	// Told again, it counts nothing twice.
	f.uc.AbandonSubmission(ctx, payload, errors.New("told again"))
	if k, _ = f.keyRepo.Get(ctx, key.ID); k.TotalCalls != 1 {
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

// settleSpy notes the context each count on the key is given.
type settleSpy struct {
	SunoAPIKeyRepo
	ctxErrs []error
}

func (s *settleSpy) RecordUsage(ctx context.Context, id uuid.UUID, success bool, songs int64, at time.Time) error {
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	return s.SunoAPIKeyRepo.RecordUsage(ctx, id, success, songs, at)
}

// A caller that hangs up cancels its request. The call is counted and what
// happened is written all the same, and no account is held against its
// going away.
func TestCallIsCountedAfterTheClientHangsUp(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1")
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
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d; the call that was cut short fails", resp.StatusCode)
	}
	if len(spy.ctxErrs) == 0 {
		t.Fatal("the call was never counted")
	}
	for _, err := range spy.ctxErrs {
		if err != nil {
			t.Fatalf("the count was given the caller's context: %v", err)
		}
	}
	if k, _ := f.keyRepo.Get(context.Background(), key.ID); k.TotalCalls != 1 || k.SuccessfulCalls != 0 {
		t.Fatalf("key = %+v; the cut-short call should be counted as failed", k)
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
	wantIngestDeadline := made.Add(p.pipeline.tuning.SubmitTimeout + p.pipeline.tuning.PollTimeout + p.pipeline.tuning.IngestTimeout)
	if len(p.queue.ingests) != 1 || p.queue.ingests[0].ClipID != "ingesting" || !p.queue.ingests[0].DeadlineAt.Equal(wantIngestDeadline) {
		t.Fatalf("ingests = %+v; want the lost try put back under the clip's anchored deadline %v", p.queue.ingests, wantIngestDeadline)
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

// A task whose clips have all ended is closed by the sweep even when the
// event that should have closed it was lost.
func TestSweepSettlesATaskThatMissedItsClipsEnd(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok-owner")
	ctx := context.Background()
	taskID := uuid.New()
	if err := p.tasks.Create(ctx, &SunoTask{
		ID: taskID, APIKeyID: uuid.New(), RequestID: "req-lost",
		Operation: "generate", Status: ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.tasks.MarkSubmitted(ctx, taskID, owner.ID, 10); err != nil {
		t.Fatal(err)
	}
	p.clip(t, &SunoClip{ClipID: "a", TaskID: &taskID, AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady, CreditsUsed: 5})
	p.clip(t, &SunoClip{ClipID: "b", TaskID: &taskID, AccountID: owner.ID, UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending})
	p.clock = p.clock.Add(time.Hour)
	res, err := p.pipeline.SweepStale(ctx)
	if err != nil || res.Settled != 1 {
		t.Fatalf("sweep = %+v, %v; want the task settled", res, err)
	}
	if task, _ := p.tasks.Get(ctx, taskID); task.Status != ClipUpstreamComplete {
		t.Fatalf("task = %s; want complete", task.Status)
	}
	if res, _ = p.pipeline.SweepStale(ctx); res.Settled != 0 {
		t.Fatalf("a settled task was settled again: %+v", res)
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
	obs := NewUsageLogClipObserver(logs)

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
	// It is: the request is over, and succeeded (partial success matches
	// taskSyncClipObserver: completeCount > 0 => success).
	obs.OnClipEvent(ctx, ClipEvent{Type: ClipEventMediaReady, Clip: &SunoClip{
		ClipID: "clip-2", RequestID: "req-1", UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
	}})
	if got, _ := logs.GetByRequestID(ctx, "req-1"); got.Status != UsageStatusSuccess {
		t.Fatalf("status = %s; want the request closed as success when at least one clip completed", got.Status)
	}

	// When EVERY clip fails, the request closes as failed.
	_ = logs.Create(ctx, &SunoUsageLog{
		ID: "req-2", Operation: "generate", Status: UsageStatusRunning,
		Clips: []SunoUsageClip{{ID: "clip-a", Status: ClipUpstreamSubmitted}, {ID: "clip-b", Status: ClipUpstreamSubmitted}},
	})
	obs.OnClipEvent(ctx, ClipEvent{Type: ClipEventUpstreamFailed, Clip: &SunoClip{
		ClipID: "clip-a", RequestID: "req-2", UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending,
	}})
	if got, _ := logs.GetByRequestID(ctx, "req-2"); got.Status != UsageStatusRunning {
		t.Fatalf("status = %s; second clip still running", got.Status)
	}
	obs.OnClipEvent(ctx, ClipEvent{Type: ClipEventUpstreamFailed, Clip: &SunoClip{
		ClipID: "clip-b", RequestID: "req-2", UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending,
	}})
	if got, _ := logs.GetByRequestID(ctx, "req-2"); got.Status != UsageStatusFailed {
		t.Fatalf("status = %s; want the request closed as failed when every clip failed", got.Status)
	}
}

func TestTaskSyncClipObserverAggregatesByUpstreamStatus(t *testing.T) {
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok")
	ctx := context.Background()

	taskID := uuid.New()
	_ = p.tasks.Create(ctx, &SunoTask{
		ID: taskID, RequestID: "req-sync", APIKeyID: uuid.New(), AccountID: &owner.ID,
		Operation: "generate", Status: ClipUpstreamQueued,
	})
	p.clip(t, &SunoClip{
		ClipID: "c-media-fail", TaskID: &taskID, AccountID: owner.ID, APIKeyID: uuid.New(),
		Operation: "generate", UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		CreditsUsed: 5,
	})

	// Media ingest fails: suno_tasks must NOT be locked into terminal error.
	p.pipeline.MarkMediaIngestFailed(ctx, "c-media-fail", "minio dial tcp 10.0.0.1:9000: connection refused")
	clip := p.stored(t, "c-media-fail")
	if clip.MediaStatus != ClipMediaFailed || strings.Contains(clip.ErrorMessage, "10.0.0.1") {
		t.Fatalf("clip = %+v; want failed with sanitized client error", clip)
	}
	task, _ := p.tasks.Get(ctx, taskID)
	if task.Status == ClipUpstreamError {
		t.Fatalf("task status = %s; media_status=failed must not lock task into terminal error", task.Status)
	}

	// Stale UpdateMedia without AllowFromFailed must NOT clobber failed.
	processing := ClipMediaProcessing
	if _, applied, err := p.clips.UpdateMedia(ctx, "c-media-fail", SunoClipMediaUpdate{MediaStatus: &processing}); err != nil || applied {
		t.Fatalf("UpdateMedia on failed without AllowFromFailed = applied=%v err=%v; want false", applied, err)
	}

	// Explicit re-ingest (AllowFromFailed / Reingest: true) succeeds and task becomes complete.
	ready := ClipMediaReady
	key := "clips/c-media-fail/audio.m4a"
	updated, applied, err := p.clips.UpdateMedia(ctx, "c-media-fail", SunoClipMediaUpdate{
		MediaStatus:     &ready,
		AudioObjectKey:  &key,
		AllowFromFailed: true,
	})
	if err != nil || !applied {
		t.Fatalf("explicit re-ingest UpdateMedia = applied=%v err=%v", applied, err)
	}
	p.pipeline.emit(ctx, ClipEventMediaReady, updated)

	task, _ = p.tasks.Get(ctx, taskID)
	if task.Status != ClipUpstreamComplete || task.CreditsUsed != 5 {
		t.Fatalf("task = %+v; want complete with 5 credits", task)
	}
	resp, err := p.pipeline.BuildClientTaskResponse(ctx, task, []*SunoClip{updated})
	if err != nil || resp.Status != ClipUpstreamComplete || resp.Clips[0].AudioURL == nil || !strings.Contains(*resp.Clips[0].AudioURL, ".m4a") {
		t.Fatalf("BuildClientTaskResponse = %+v err=%v; want complete with .m4a filename derived from AudioObjectKey", resp, err)
	}
}

func TestSweepStaleQueuedZeroClipMIDITasksAndAnchoredFinalAttempt(t *testing.T) {
	p := newPipelineFixture(t, nil)
	logs := &memSunoUsageLogRepo{}
	p.pipeline.AddObserver(NewUsageLogClipObserver(logs))
	owner := p.addAccount(t, "owner", 1, "tok")
	ctx := context.Background()

	// 1. Stale queued generation task with 0 clips (crash after MarkSubmitted).
	orphanTaskID := uuid.New()
	_ = p.tasks.Create(ctx, &SunoTask{
		ID: orphanTaskID, RequestID: "req-orphan-q", APIKeyID: uuid.New(), AccountID: &owner.ID,
		Operation: "generate", Status: ClipUpstreamQueued,
	})
	_ = logs.Create(ctx, &SunoUsageLog{ID: "req-orphan-q", Status: UsageStatusRunning})

	// 2. Stale non-terminal MIDI task (non-nil AccountID).
	midiTaskID := uuid.New()
	_ = p.tasks.Create(ctx, &SunoTask{
		ID: midiTaskID, RequestID: "req-stale-midi", APIKeyID: uuid.New(), AccountID: &owner.ID,
		Operation: "midi", Status: ClipUpstreamQueued,
	})
	_ = logs.Create(ctx, &SunoUsageLog{ID: "req-stale-midi", Status: UsageStatusRunning})

	// 2b. Stale compat lyrics task stuck in streaming (nil AccountID).
	lyricsTaskID := uuid.New()
	_ = p.tasks.Create(ctx, &SunoTask{
		ID: lyricsTaskID, RequestID: "req-stale-lyrics", APIKeyID: uuid.New(),
		Operation: "lyrics", Status: ClipUpstreamStreaming,
	})
	_ = logs.Create(ctx, &SunoUsageLog{ID: "req-stale-lyrics", Status: UsageStatusRunning})

	// 3. Healthy queued generation task WITH a clip -> must NOT be given up!
	healthyTaskID := uuid.New()
	_ = p.tasks.Create(ctx, &SunoTask{
		ID: healthyTaskID, RequestID: "req-healthy-q", APIKeyID: uuid.New(), AccountID: &owner.ID,
		Operation: "generate", Status: ClipUpstreamQueued,
	})
	p.clip(t, &SunoClip{
		ClipID: "c-healthy", TaskID: &healthyTaskID, AccountID: owner.ID,
		UpstreamStatus: ClipUpstreamStreaming, MediaStatus: ClipMediaPending,
	})

	// 4. Clip well past anchored ingest deadline -> SweepStale sets FinalAttempt=true
	// so it gets one last check and converges instead of sliding forever.
	p.clip(t, &SunoClip{
		ClipID: "c-past-ingest", AccountID: owner.ID,
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaProcessing,
		UpstreamAudioURL: "https://cdn.suno.ai/x.mp3",
	})

	made := p.clock
	p.clock = made.Add(60 * time.Minute)
	res, err := p.pipeline.SweepStale(ctx)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if res.GivenUp != 3 {
		t.Fatalf("res.GivenUp = %d; want 3 (orphan queued + stale midi + stale lyrics)", res.GivenUp)
	}
	if t1, _ := p.tasks.Get(ctx, orphanTaskID); t1.Status != ClipUpstreamUnknown || t1.ErrorStage != ClipErrStageSubmitUnknown {
		t.Fatalf("orphan queued task = %+v; want unknown/submit_unknown", t1)
	}
	if t2, _ := p.tasks.Get(ctx, midiTaskID); t2.Status != ClipUpstreamUnknown || t2.ErrorStage != ClipErrStagePollTimeout {
		t.Fatalf("stale midi task = %+v; want unknown/poll_timeout", t2)
	}
	if t2b, _ := p.tasks.Get(ctx, lyricsTaskID); t2b.Status != ClipUpstreamUnknown || t2b.ErrorStage != ClipErrStagePollTimeout {
		t.Fatalf("stale lyrics task = %+v; want unknown/poll_timeout", t2b)
	}
	if l2b, _ := logs.GetByRequestID(ctx, "req-stale-lyrics"); l2b.Status != UsageStatusFailed {
		t.Fatalf("stale lyrics usage log = %+v; want closed as failed", l2b)
	}
	// Second sweep must find zero stuck lyrics tasks left behind.
	if res2, err := p.pipeline.SweepStale(ctx); err != nil || res2.GivenUp != 0 {
		t.Fatalf("second SweepStale = %+v, %v; want GivenUp=0", res2, err)
	}
	if t3, _ := p.tasks.Get(ctx, healthyTaskID); t3.Status != ClipUpstreamQueued {
		t.Fatalf("healthy queued task with clips = %+v; must not be given up", t3)
	}
	if l1, _ := logs.GetByRequestID(ctx, "req-orphan-q"); l1.Status != UsageStatusFailed {
		t.Fatalf("orphan usage log = %+v; want closed as failed", l1)
	}
	if l2, _ := logs.GetByRequestID(ctx, "req-stale-midi"); l2.Status != UsageStatusFailed {
		t.Fatalf("stale midi usage log = %+v; want closed as failed", l2)
	}

	// Verify c-past-ingest got FinalAttempt=true and anchored (non-sliding) deadline.
	wantIngestDeadline := made.Add(p.pipeline.tuning.SubmitTimeout + p.pipeline.tuning.PollTimeout + p.pipeline.tuning.IngestTimeout)
	if len(p.queue.ingests) != 1 || !p.queue.ingests[0].FinalAttempt || !p.queue.ingests[0].DeadlineAt.Equal(wantIngestDeadline) {
		t.Fatalf("ingests = %+v; want FinalAttempt=true and anchored deadline %v", p.queue.ingests, wantIngestDeadline)
	}
	// Running that FinalAttempt when driver cannot fetch converges clip to media_status=failed in 1 try.
	if err := p.pipeline.IngestMedia(ctx, p.queue.ingests[0]); err != nil {
		t.Fatalf("IngestMedia FinalAttempt: %v", err)
	}
	if c := p.stored(t, "c-past-ingest"); c.MediaStatus != ClipMediaFailed {
		t.Fatalf("c-past-ingest = %+v; want converged to failed after FinalAttempt", c)
	}
}

func TestPipelineHygieneFixes(t *testing.T) {
	// 1. EstimateClipCredits includes infill, add_vocals, and add_instrumental.
	for _, op := range []string{"infill", "add_vocals", "add_instrumental"} {
		if got := EstimateClipCredits(op, "v6"); got != 5 {
			t.Fatalf("EstimateClipCredits(%s) = %d; want 5", op, got)
		}
	}

	// 2. PollClip preserves 0-credit trailing stem clip instead of overwriting with 10.
	p := newPipelineFixture(t, nil)
	owner := p.addAccount(t, "owner", 1, "tok")
	ctx := context.Background()
	p.clip(t, &SunoClip{
		ClipID: "stem-trailing", AccountID: owner.ID, Operation: "stems",
		UpstreamStatus: ClipUpstreamQueued, MediaStatus: ClipMediaPending, CreditsUsed: 0,
	})
	p.driver.fn = refuse(http.StatusOK, `{"id":"stem-trailing","status":"complete","audio_url":"https://cdn.suno.ai/s.mp3"}`)
	if err := p.pipeline.PollClip(ctx, SunoPollClipPayload{ClipID: "stem-trailing", Attempt: 1, DeadlineAt: p.clock.Add(time.Minute)}); err != nil {
		t.Fatalf("PollClip stem: %v", err)
	}
	if c := p.stored(t, "stem-trailing"); c.CreditsUsed != 0 {
		t.Fatalf("trailing stem CreditsUsed = %d; want 0 preserved", c.CreditsUsed)
	}

	// 3. IngestMedia with uc.store == nil returns retryable error instead of marking ready.
	pNoStore := newPipelineFixture(t, nil)
	pNoStore.pipeline.store = nil
	pNoStore.clip(t, &SunoClip{
		ClipID: "c-nostore", AccountID: owner.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/a.mp3",
	})
	if err := pNoStore.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{ClipID: "c-nostore", Attempt: 1}); err == nil {
		t.Fatal("IngestMedia with nil store must return error, not mark ready")
	}
	if c := pNoStore.stored(t, "c-nostore"); c.MediaStatus == ClipMediaReady {
		t.Fatalf("c-nostore marked ready with empty AudioObjectKey: %+v", c)
	}

	// 4. downloadMedia returns retryable error when owning account is disabled (no raw net/http fallback).
	_ = p.accRepo.SetStatus(ctx, owner.ID, SunoAccountStatusDisabled, "disabled")
	if _, _, err := p.pipeline.downloadMedia(ctx, &SunoClip{ClipID: "c-1", AccountID: owner.ID}, "http://127.0.0.1:1/cover.jpg"); err == nil {
		t.Fatal("downloadMedia must fail when owning account is disabled instead of falling back to raw net/http")
	}

	// 5. fetchUpstreamClip does not nil out req.Account when ForceRefreshAccessToken returns nil account.
	_ = p.accRepo.SetStatus(ctx, owner.ID, SunoAccountStatusActive, "")
	p.tokens.refresh[owner.ID] = "fresh-tok"
	calls := 0
	p.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		if req.Account == nil {
			t.Fatal("req.Account became nil after ForceRefreshAccessToken")
		}
		if calls == 1 {
			return &SunoUpstreamResponse{StatusCode: http.StatusUnauthorized}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"c-1","status":"queued"}`)}, nil
	}
	if resp, err := p.pipeline.fetchUpstreamClip(ctx, p.driver, owner, "c-1"); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("fetchUpstreamClip = %+v, %v", resp, err)
	}

	// 6. BuildLocalDownloadResponse derives extension from AudioObjectKey and rejects wav.
	clipM4A := &SunoClip{ClipID: "c-m4a", Title: "Song", AudioObjectKey: "clips/c-m4a/audio.m4a"}
	dl, ok, err := p.pipeline.BuildLocalDownloadResponse(ctx, clipM4A, "")
	if err != nil || !ok || dl.Format != "m4a" || dl.URL == nil || !strings.Contains(*dl.URL, "Song.m4a") {
		t.Fatalf("BuildLocalDownloadResponse m4a = %+v, ok=%v, err=%v", dl, ok, err)
	}
	if _, _, err := p.pipeline.BuildLocalDownloadResponse(ctx, clipM4A, "wav"); !errors.Is(err, ErrSunoUnsupportedFormat) {
		t.Fatalf("BuildLocalDownloadResponse wav err = %v; want ErrSunoUnsupportedFormat", err)
	}
}

func TestSunoClipSettleTaskReplaysMediaReadyForStuckUsageLog(t *testing.T) {
	ctx := context.Background()
	p := newPipelineFixture(t, nil)
	logs := &memSunoUsageLogRepo{}
	p.pipeline.AddObserver(NewUsageLogClipObserver(logs))

	taskID := uuid.New()
	reqID := "req-stuck-media-log"
	acc := p.addAccount(t, "acc-1", 1, "tok-1")
	_, key := p.addKey(t, "k-1")

	if err := p.tasks.Create(ctx, &SunoTask{
		ID: taskID, RequestID: reqID, APIKeyID: key.ID, AccountID: &acc.ID,
		Operation: "generate", Status: ClipUpstreamComplete,
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.clips.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-ready-1", TaskID: &taskID, RequestID: reqID, AccountID: acc.ID, APIKeyID: key.ID,
		Title: "Done Song", UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady,
	}); err != nil {
		t.Fatal(err)
	}
	if err := logs.Create(ctx, &SunoUsageLog{
		ID: reqID, TaskID: taskID.String(), KeyID: key.ID, KeyName: key.Name,
		Operation: "generate", Endpoint: "POST /v0/audio", Status: UsageStatusRunning,
	}); err != nil {
		t.Fatal(err)
	}

	task, err := p.tasks.Get(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if !p.pipeline.settleTask(ctx, task) {
		t.Fatal("settleTask returned false; want true")
	}
	entry, err := logs.GetByRequestID(ctx, reqID)
	if err != nil || entry == nil {
		t.Fatalf("usage log missing: err=%v", err)
	}
	if entry.Status != UsageStatusSuccess {
		t.Fatalf("usage log status = %q; want %q after settleTask replays ClipEventMediaReady", entry.Status, UsageStatusSuccess)
	}
}

func TestIngestMediaRetriesCoverFailureAndDegradesAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()

	// Case 1: cover fails on attempt 1 (CDN lag), succeeds on attempt 2 without re-downloading audio.
	audioFetches, coverFetches := 0, 0
	fetcher := &fakeMediaFetcher{
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			audioFetches++
			return []byte("ID3-fake-mp3"), "audio/mpeg", nil
		},
		media: func(mediaURL string) ([]byte, string, error) {
			coverFetches++
			if coverFetches == 1 {
				return nil, "", errors.New("upstream cover 502")
			}
			return []byte("\xff\xd8\xff-jpg-" + mediaURL), "image/jpeg", nil
		},
	}
	p := newPipelineFixture(t, fetcher)
	owner := p.addAccount(t, "owner", 1, "tok")
	p.clip(t, &SunoClip{
		ClipID:           "c-cover-retry",
		AccountID:        owner.ID,
		UpstreamStatus:   ClipUpstreamComplete,
		MediaStatus:      ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/c-cover-retry.mp3",
		UpstreamCoverURL: "https://cdn.suno.ai/c-cover-retry.jpg",
	})
	deadline := p.clock.Add(10 * time.Minute)
	if err := p.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{ClipID: "c-cover-retry", Attempt: 1, DeadlineAt: deadline}); err != nil {
		t.Fatalf("IngestMedia attempt 1: %v", err)
	}
	c1 := p.stored(t, "c-cover-retry")
	if c1.MediaStatus == ClipMediaReady || c1.AudioObjectKey == "" || c1.CoverObjectKey != "" {
		t.Fatalf("after cover failure on attempt 1: status=%s audio=%q cover=%q; want processing with audio only", c1.MediaStatus, c1.AudioObjectKey, c1.CoverObjectKey)
	}
	if len(p.queue.ingests) != 1 || p.queue.ingests[0].Attempt != 2 {
		t.Fatalf("expected retry attempt 2 enqueued, got %+v", p.queue.ingests)
	}

	if err := p.pipeline.IngestMedia(ctx, p.queue.ingests[0]); err != nil {
		t.Fatalf("IngestMedia attempt 2: %v", err)
	}
	c2 := p.stored(t, "c-cover-retry")
	if c2.MediaStatus != ClipMediaReady || c2.CoverObjectKey == "" {
		t.Fatalf("after attempt 2: status=%s cover=%q; want ready with cover", c2.MediaStatus, c2.CoverObjectKey)
	}
	if audioFetches != 1 || coverFetches != 2 {
		t.Fatalf("fetches audio=%d cover=%d; want audio=1 (not re-downloaded) cover=2", audioFetches, coverFetches)
	}

	// Case 2: cover permanently fails -> tried coverIngestMaxAttempts times, then degrades to ready with audio.
	// The ingest starts at attempt 5, as if the audio had taken several tries: those
	// tries must not use up the cover's.
	p2 := newPipelineFixture(t, &fakeMediaFetcher{
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			return []byte("ID3-fake-mp3"), "audio/mpeg", nil
		},
		media: func(_ string) ([]byte, string, error) {
			return nil, "", errors.New("cover 404 forever")
		},
	})
	owner2 := p2.addAccount(t, "owner2", 1, "tok")
	p2.clip(t, &SunoClip{
		ClipID:           "c-cover-degrade",
		AccountID:        owner2.ID,
		UpstreamStatus:   ClipUpstreamComplete,
		MediaStatus:      ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/c-cover-degrade.mp3",
		UpstreamCoverURL: "https://cdn.suno.ai/c-cover-degrade.jpg",
	})
	d2 := p2.clock.Add(10 * time.Minute)
	cur := SunoMediaIngestPayload{ClipID: "c-cover-degrade", Attempt: 5, DeadlineAt: d2}
	for try := 0; try < coverIngestMaxAttempts; try++ {
		if err := p2.pipeline.IngestMedia(ctx, cur); err != nil {
			t.Fatalf("IngestMedia degrade try %d: %v", try, err)
		}
		stored := p2.stored(t, "c-cover-degrade")
		if try < coverIngestMaxAttempts-1 {
			if stored.MediaStatus == ClipMediaReady {
				t.Fatalf("try %d marked ready prematurely before cover retry limit", try)
			}
			next := p2.queue.ingests[len(p2.queue.ingests)-1]
			if next.CoverAttempt != try+1 || next.Attempt != cur.Attempt+1 {
				t.Fatalf("try %d enqueued %+v; want cover_attempt=%d attempt=%d", try, next, try+1, cur.Attempt+1)
			}
			cur = next
		} else {
			if stored.MediaStatus != ClipMediaReady || stored.AudioObjectKey == "" {
				t.Fatalf("final try %d = status=%s audio=%q; want degraded ready with audio", try, stored.MediaStatus, stored.AudioObjectKey)
			}
		}
	}
}

func TestIngestMediaBackfillsTitleAndSyncsUsageLogAndTaskRead(t *testing.T) {
	ctx := context.Background()
	forwardCalls := 0
	p := newPipelineFixture(t, &fakeMediaFetcher{
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			return []byte("ID3-fake-mp3"), "audio/mpeg", nil
		},
	})
	p.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		forwardCalls++
		if req.Method != http.MethodGet || req.Path != "/v0/audio/c-backfill" {
			t.Fatalf("unexpected backfill request: %s %s", req.Method, req.Path)
		}
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"id":"c-backfill","title":"Sunset Horizon","status":"complete"}`),
		}, nil
	}
	p.pipeline.AddObserver(NewUsageLogClipObserver(p.logRepo))

	owner := p.addAccount(t, "owner-backfill", 1, "tok")
	taskID := uuid.New()
	reqID := "req-backfill-title"
	if err := p.tasks.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: reqID,
		APIKeyID:  uuid.New(),
		Operation: "generate",
		Status:    ClipUpstreamComplete,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	if err := p.logRepo.Create(ctx, &SunoUsageLog{
		ID:     reqID,
		TaskID: taskID.String(),
		Status: UsageStatusRunning,
		Clips: []SunoUsageClip{{
			ID:     "c-backfill",
			Title:  "",
			Status: ClipUpstreamSubmitted,
		}},
	}); err != nil {
		t.Fatalf("create usage log: %v", err)
	}
	p.clip(t, &SunoClip{
		ClipID:           "c-backfill",
		TaskID:           &taskID,
		AccountID:        owner.ID,
		RequestID:        reqID,
		Operation:        "generate",
		UpstreamStatus:   ClipUpstreamComplete,
		MediaStatus:      ClipMediaPending,
		Title:            "",
		UpstreamAudioURL: "https://cdn.suno.ai/c-backfill.mp3",
	})

	if err := p.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{
		ClipID:     "c-backfill",
		Attempt:    1,
		DeadlineAt: p.clock.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	if forwardCalls != 1 {
		t.Fatalf("backfill forwardCalls = %d; want 1", forwardCalls)
	}

	stored := p.stored(t, "c-backfill")
	if stored.MediaStatus != ClipMediaReady || stored.Title != "Sunset Horizon" {
		t.Fatalf("stored clip = status=%s title=%q; want ready + Sunset Horizon", stored.MediaStatus, stored.Title)
	}

	// Verify usage log was synced via ClipEventMediaReady.
	logEntry, err := p.logRepo.GetByRequestID(ctx, reqID)
	if err != nil || logEntry == nil || len(logEntry.Clips) != 1 || logEntry.Clips[0].Title != "Sunset Horizon" {
		t.Fatalf("usage log entry = %+v err=%v; want clip title Sunset Horizon", logEntry, err)
	}

	// Verify GET /v0/tasks/{id} and /suno/fetch builders return the backfilled title.
	task, clips, err := p.pipeline.GetTaskWithClips(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTaskWithClips: %v", err)
	}
	v0Task, err := p.pipeline.BuildClientTaskResponse(ctx, task, clips)
	if err != nil || len(v0Task.Clips) != 1 || v0Task.Clips[0].Title != "Sunset Horizon" {
		t.Fatalf("BuildClientTaskResponse = %+v err=%v; want clip title Sunset Horizon", v0Task, err)
	}
	compatTask := buildSunoCompatTask(ctx, p.pipeline, task, clips)
	if len(compatTask.Clips) != 1 || compatTask.Clips[0].Title != "Sunset Horizon" {
		t.Fatalf("buildSunoCompatTask = %+v; want clip title Sunset Horizon", compatTask)
	}
}

func TestIngestMediaTitleBackfillSafety(t *testing.T) {
	ctx := context.Background()

	// Case 1: Backfill fetch fails -> IngestMedia still completes cleanly.
	p1 := newPipelineFixture(t, &fakeMediaFetcher{
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			return []byte("ID3-fake-mp3"), "audio/mpeg", nil
		},
	})
	p1.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return nil, errors.New("upstream feed timeout")
	}
	owner1 := p1.addAccount(t, "owner-fail", 1, "tok")
	p1.clip(t, &SunoClip{
		ClipID:           "c-bf-fail",
		AccountID:        owner1.ID,
		UpstreamStatus:   ClipUpstreamComplete,
		MediaStatus:      ClipMediaPending,
		Title:            "",
		UpstreamAudioURL: "https://cdn.suno.ai/c-bf-fail.mp3",
	})
	if err := p1.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{
		ClipID:     "c-bf-fail",
		Attempt:    1,
		DeadlineAt: p1.clock.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("IngestMedia should not fail when title backfill fails: %v", err)
	}
	if got := p1.stored(t, "c-bf-fail"); got.MediaStatus != ClipMediaReady || got.Title != "" {
		t.Fatalf("clip = status=%s title=%q; want ready and empty title", got.MediaStatus, got.Title)
	}

	// Case 2: Existing non-empty title -> backfill lookup is skipped and title is preserved.
	p2 := newPipelineFixture(t, &fakeMediaFetcher{
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			return []byte("ID3-fake-mp3"), "audio/mpeg", nil
		},
	})
	calls := 0
	p2.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"c-keep","title":"Other","status":"complete"}`)}, nil
	}
	owner2 := p2.addAccount(t, "owner-keep", 1, "tok")
	p2.clip(t, &SunoClip{
		ClipID:           "c-keep",
		AccountID:        owner2.ID,
		UpstreamStatus:   ClipUpstreamComplete,
		MediaStatus:      ClipMediaPending,
		Title:            "Keep Me",
		UpstreamAudioURL: "https://cdn.suno.ai/c-keep.mp3",
	})
	if err := p2.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{
		ClipID:     "c-keep",
		Attempt:    1,
		DeadlineAt: p2.clock.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	if calls != 0 {
		t.Fatalf("backfill called %d times for clip with existing title; want 0", calls)
	}
	if got := p2.stored(t, "c-keep"); got.Title != "Keep Me" || got.MediaStatus != ClipMediaReady {
		t.Fatalf("clip = status=%s title=%q; want ready and Keep Me", got.MediaStatus, got.Title)
	}
}

func TestIngestMediaTitleBackfillRespectsShortTimeout(t *testing.T) {
	origTimeout := sunoTitleBackfillTimeout
	sunoTitleBackfillTimeout = 30 * time.Millisecond
	t.Cleanup(func() { sunoTitleBackfillTimeout = origTimeout })

	ctx := context.Background()
	p := newPipelineFixture(t, &fakeMediaFetcher{
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			return []byte("ID3-fake-mp3"), "audio/mpeg", nil
		},
	})
	timedOut := false
	p.driver.fn = func(reqCtx context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		<-reqCtx.Done()
		timedOut = errors.Is(reqCtx.Err(), context.DeadlineExceeded)
		return nil, reqCtx.Err()
	}
	owner := p.addAccount(t, "owner-timeout", 1, "tok")
	p.clip(t, &SunoClip{
		ClipID:           "c-bf-timeout",
		AccountID:        owner.ID,
		UpstreamStatus:   ClipUpstreamComplete,
		MediaStatus:      ClipMediaPending,
		Title:            "",
		UpstreamAudioURL: "https://cdn.suno.ai/c-bf-timeout.mp3",
	})

	start := time.Now()
	if err := p.pipeline.IngestMedia(ctx, SunoMediaIngestPayload{
		ClipID:     "c-bf-timeout",
		Attempt:    1,
		DeadlineAt: p.clock.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("IngestMedia should complete after backfill timeout: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("IngestMedia took %v; want bounded by short backfill timeout", elapsed)
	}
	if !timedOut {
		t.Fatal("expected backfill context to hit DeadlineExceeded")
	}
	if got := p.stored(t, "c-bf-timeout"); got.MediaStatus != ClipMediaReady || got.Title != "" {
		t.Fatalf("clip = status=%s title=%q; want ready and empty title", got.MediaStatus, got.Title)
	}
}
