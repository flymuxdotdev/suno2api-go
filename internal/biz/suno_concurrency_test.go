package biz

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func newConcurrencyTestHarness(t *testing.T) (
	f *gatewayFixture,
	replica2 *SunoGatewayUsecase,
	clipRepo *memSunoClipRepo,
	taskRepo *memSunoTaskRepo,
	queue *memSunoClipQueue,
	pipeline *SunoClipPipelineUsecase,
) {
	t.Helper()
	f = newGatewayFixture()
	clipRepo = newMemSunoClipRepo()
	taskRepo = newMemSunoTaskRepo()
	queue = &memSunoClipQueue{}
	pipeline = NewSunoClipPipelineUsecase(
		clipRepo, taskRepo, queue, newMemObjectStore(),
		f.accRepo, f.tokens, nil, []SunoDriver{f.driver},
	)
	pipeline.UseState(f.stateRepo)
	pipeline.AddObserver(NewAccountSlotReleaseObserver(clipRepo, taskRepo, f.stateRepo))
	f.uc.pipeline = pipeline

	replica2 = NewSunoGatewayUsecase(
		f.keyUC, f.keyRepo, f.accRepo, f.stateRepo, f.resRepo, f.logRepo,
		f.tokens, nil, nil, []SunoDriver{f.driver},
	)
	replica2.pipeline = pipeline
	return f, replica2, clipRepo, taskRepo, queue, pipeline
}

func makeGenerateRoute() *SunoGatewayRoute {
	return &SunoGatewayRoute{
		Operation:       "generate",
		Capability:      SunoCapAudio,
		AffinityMode:    AffinityNone,
		EmitsType:       SunoResourceClip,
		TracksAsyncClip: true,
	}
}

func TestConcurrencyCapAcrossReplicasQueuesWithoutCooldownAndReleasesOnClipCompletion(t *testing.T) {
	f, replica2, clipRepo, taskRepo, queue, pipeline := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-cap-2", 0, "tok1")
	maxConc := 2
	if _, err := f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight, MaxConcurrency: &maxConc,
	}); err != nil {
		t.Fatalf("update max_concurrency: %v", err)
	}
	rawKey, _ := f.addKey(t, "k1")

	var clipSeq atomic.Int32
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		n := clipSeq.Add(1)
		c1 := fmt.Sprintf("up-%d-a", n)
		c2 := fmt.Sprintf("up-%d-b", n)
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(fmt.Sprintf(`{"id":%q,"status":"submitted","clip_ids":[%q,%q]}`, c1, c1, c2)),
		}, nil
	}

	// Enqueue 4 async generation tasks.
	for i := 0; i < 4; i++ {
		resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"ambient synth"}`),
			BearerToken: rawKey,
			Route:       makeGenerateRoute(),
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("handle #%d: status=%d body=%s", i, resp.StatusCode, resp.Body)
		}
	}
	if len(queue.submits) != 4 {
		t.Fatalf("expected 4 submit payloads, got %d", len(queue.submits))
	}

	// Submit all 4 across two replicas sharing stateRepo: first 2 succeed, next 2 queue.
	submits := append([]SunoSubmitClipPayload(nil), queue.submits...)
	for i, p := range submits {
		uc := f.uc
		if i%2 == 1 {
			uc = replica2
		}
		if err := uc.SubmitClip(context.Background(), p); err != nil {
			t.Fatalf("SubmitClip #%d: %v", i, err)
		}
	}

	// First 2 should have submitted (4 clips created); 2 should have been requeued with 3..5s delay.
	if got := clipSeq.Load(); got != 2 {
		t.Fatalf("upstream submissions = %d, want 2", got)
	}
	if len(queue.submits) != 6 {
		t.Fatalf("expected 2 requeued submit tasks (total 6), got %d", len(queue.submits))
	}
	for idx := 4; idx < 6; idx++ {
		requeued := queue.submits[idx]
		if requeued.AccountFailures != 0 {
			t.Fatalf("requeued[%d] burned AccountFailures=%d, want 0", idx, requeued.AccountFailures)
		}
		if requeued.WaitAccountID != nil {
			t.Fatalf("requeued[%d] unexpectedly set WaitAccountID=%v for unassigned pool wait", idx, requeued.WaitAccountID)
		}
	}
	for _, d := range queue.submitDelays[4:6] {
		if d < 3*time.Second || d > 5*time.Second {
			t.Fatalf("requeue delay = %v, want in [3s, 5s]", d)
		}
	}

	// Account must NOT be cooled down.
	gotAcc, err := f.accRepo.Get(context.Background(), acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotAcc.CooldownUntil != nil || gotAcc.Status != SunoAccountStatusActive {
		t.Fatalf("account unexpectedly cooled/degraded: status=%s cooldown=%v", gotAcc.Status, gotAcc.CooldownUntil)
	}

	// Active slots = 2, account waiting = 0, pool waiting (default) = 2.
	slotCounts, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slotCounts[acc.ID] != 2 {
		t.Fatalf("active slots = %d, want 2", slotCounts[acc.ID])
	}
	accWaits, _ := f.stateRepo.GetAccountWaitCounts(context.Background(), []uuid.UUID{acc.ID})
	if accWaits[acc.ID] != 0 {
		t.Fatalf("account waits = %d, want 0", accWaits[acc.ID])
	}
	poolWaits, _ := f.stateRepo.GetPoolWaitCounts(context.Background(), []string{PoolWaitKeyDefault})
	if poolWaits[PoolWaitKeyDefault] != 2 {
		t.Fatalf("pool waits = %d, want 2", poolWaits[PoolWaitKeyDefault])
	}

	// Finish only 1 of 2 clips of task 0 -> slot must still be held!
	task0Clips, _ := clipRepo.ListByTaskID(context.Background(), submits[0].TaskID)
	if len(task0Clips) != 2 {
		t.Fatalf("task0 clips = %d, want 2", len(task0Clips))
	}
	c0, _, err := clipRepo.UpdateUpstream(context.Background(), task0Clips[0].ClipID, SunoClipUpstreamUpdate{UpstreamStatus: ClipUpstreamComplete})
	if err != nil {
		t.Fatal(err)
	}
	pipeline.emit(context.Background(), ClipEventUpstreamCompleted, c0)
	slotCounts, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slotCounts[acc.ID] != 2 {
		t.Fatalf("slot released too early while sibling clip still running: slots=%d", slotCounts[acc.ID])
	}

	// Finish 2nd clip of task 0 -> slot must now be released!
	c1, _, err := clipRepo.UpdateUpstream(context.Background(), task0Clips[1].ClipID, SunoClipUpstreamUpdate{UpstreamStatus: ClipUpstreamError})
	if err != nil {
		t.Fatal(err)
	}
	pipeline.emit(context.Background(), ClipEventUpstreamFailed, c1)
	slotCounts, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slotCounts[acc.ID] != 1 {
		t.Fatalf("slot not released after all clips terminal: slots=%d want 1", slotCounts[acc.ID])
	}

	// Re-run one of the queued submits -> should acquire the freed slot and leave pool wait.
	if err := replica2.SubmitClip(context.Background(), queue.submits[4]); err != nil {
		t.Fatalf("requeued SubmitClip: %v", err)
	}
	if got := clipSeq.Load(); got != 3 {
		t.Fatalf("upstream submissions after retry = %d, want 3", got)
	}
	poolWaits, _ = f.stateRepo.GetPoolWaitCounts(context.Background(), []string{PoolWaitKeyDefault})
	if poolWaits[PoolWaitKeyDefault] != 1 {
		t.Fatalf("pool waits after one task acquired = %d, want 1", poolWaits[PoolWaitKeyDefault])
	}

	// Sweep give-up on task 1 should also release its slot.
	obs := NewAccountSlotReleaseObserver(clipRepo, taskRepo, f.stateRepo).(taskGivenUpObserver)
	obs.onTaskGivenUp(context.Background(), &SunoTask{
		ID:        submits[1].TaskID,
		AccountID: &acc.ID,
	}, "poll_timeout", "timed out")
	slotCounts, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slotCounts[acc.ID] != 1 {
		t.Fatalf("slot not released on OnTaskGivenUp: slots=%d want 1", slotCounts[acc.ID])
	}
}

func TestConcurrencyParallelGoroutineRaceAndTaskSubmitClaimFencing(t *testing.T) {
	f, replica2, _, _, queue, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-race", 0, "tok1")
	capTwo := 2
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capTwo,
	})
	rawKey, _ := f.addKey(t, "k1")

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var totalSubmitted atomic.Int32
	gate := make(chan struct{})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		<-gate
		inFlight.Add(-1)
		n := totalSubmitted.Add(1)
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(fmt.Sprintf(`{"id":"race-%d","status":"submitted","clip_ids":["race-%d"]}`, n, n)),
		}, nil
	}

	// Create 5 distinct tasks.
	for i := 0; i < 5; i++ {
		resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"edm"}`),
			BearerToken: rawKey, Route: makeGenerateRoute(),
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("handle #%d: %+v", i, resp)
		}
	}
	submits := append([]SunoSubmitClipPayload(nil), queue.submits...)

	// Launch all 5 tasks in parallel across 2 replicas + 1 duplicate overlapping delivery of submits[0]!
	var wg sync.WaitGroup
	for i, p := range submits {
		wg.Add(1)
		go func(idx int, payload SunoSubmitClipPayload) {
			defer wg.Done()
			uc := f.uc
			if idx%2 == 1 {
				uc = replica2
			}
			_ = uc.SubmitClip(context.Background(), payload)
		}(i, p)
	}
	// Duplicate concurrent delivery of submits[0] on replica2.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = replica2.SubmitClip(context.Background(), submits[0])
	}()

	// Wait until 2 workers are actively inside driver.fn.
	deadline := time.Now().Add(2 * time.Second)
	for inFlight.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()

	if maxInFlight.Load() > 2 {
		t.Fatalf("max simultaneous in-flight = %d, exceeded cap 2", maxInFlight.Load())
	}
	if totalSubmitted.Load() != 2 {
		t.Fatalf("totalSubmitted = %d, want 2 (cap=2, duplicate fenced)", totalSubmitted.Load())
	}
}

func TestConcurrencyEmptyClipIDsAndPartialClipPersistenceKeepSlot(t *testing.T) {
	f, _, clipRepo, _, queue, pipeline := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-partial", 0, "tok1")
	capTwo := 2
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capTwo,
	})
	rawKey, _ := f.addKey(t, "k1")

	// 1. 2xx with empty clip_ids -> submit_unknown must KEEP the slot held!
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"status":"submitted","clip_ids":[]}`),
		}, nil
	}
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"a"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle empty clips: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("submit empty clips: %v", err)
	}
	counts, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if counts[acc.ID] != 1 {
		t.Fatalf("empty clip_ids 2xx released slot early; slots=%d want 1", counts[acc.ID])
	}

	// 2. Partial clip persistence (2 clip IDs returned, first fails all bind attempts, second persists):
	// finishing only the persisted clip must NOT release the slot early!
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"p-1","status":"submitted","clip_ids":["p-1","p-2"]}`),
		}, nil
	}
	clipRepo.bindErrs = sunoBindAttempts // exhaust retries for p-1 only; p-2 persists
	resp = f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"b"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle partial: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[1]); err != nil {
		t.Fatalf("submit partial: %v", err)
	}
	counts, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if counts[acc.ID] != 2 {
		t.Fatalf("partial task slots = %d, want 2", counts[acc.ID])
	}
	// Mark the only persisted clip (p-2) complete -> observer must keep slot because task has submit_unknown!
	p2, _, err := clipRepo.UpdateUpstream(context.Background(), "p-2", SunoClipUpstreamUpdate{UpstreamStatus: ClipUpstreamComplete})
	if err != nil {
		t.Fatal(err)
	}
	pipeline.emit(context.Background(), ClipEventUpstreamCompleted, p2)
	counts, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if counts[acc.ID] != 2 {
		t.Fatalf("partial-persistence task released slot prematurely; slots=%d want 2", counts[acc.ID])
	}
}

func TestConcurrencyWaitClearedOnAdmissionAndRolledBackOnEnqueueError(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-wait", 0, "tok1")
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})
	rawKey, _ := f.addKey(t, "k1")

	// Pre-occupy slot so submit enters waitForSlot.
	_, _ = f.stateRepo.AcquireAccountSlot(context.Background(), acc.ID, 1, "blocker", time.Hour)
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"w"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}

	// 1. Enqueue failure rolls back the newly inserted pool wait marker.
	queue.submitErr = errors.New("asynq down")
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err == nil {
		t.Fatal("expected enqueue error")
	}
	poolWaits, _ := f.stateRepo.GetPoolWaitCounts(context.Background(), []string{PoolWaitKeyDefault})
	if poolWaits[PoolWaitKeyDefault] != 0 {
		t.Fatalf("pool wait leaked after enqueue error: got %d want 0", poolWaits[PoolWaitKeyDefault])
	}

	// 2. Normal wait -> then free slot -> verify pool wait is 0 DURING driver.fn (cleared on admission!).
	queue.submitErr = nil
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("wait submit: %v", err)
	}
	poolWaits, _ = f.stateRepo.GetPoolWaitCounts(context.Background(), []string{PoolWaitKeyDefault})
	if poolWaits[PoolWaitKeyDefault] != 1 {
		t.Fatalf("pool wait while queued = %d, want 1", poolWaits[PoolWaitKeyDefault])
	}
	_ = f.stateRepo.ReleaseAccountSlot(context.Background(), acc.ID, "blocker")
	waitDuringSubmit := -1
	f.driver.fn = func(ctx context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		pw, _ := f.stateRepo.GetPoolWaitCounts(ctx, []string{PoolWaitKeyDefault})
		waitDuringSubmit = pw[PoolWaitKeyDefault]
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"ok-1","status":"submitted","clip_ids":["ok-1"]}`),
		}, nil
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[1]); err != nil {
		t.Fatalf("admitted submit: %v", err)
	}
	if waitDuringSubmit != 0 {
		t.Fatalf("pool wait was still %d during upstream submit; want 0 (cleared on admission)", waitDuringSubmit)
	}
}

func TestConcurrencyMixedSaturationAndRealFailuresBudgetAnd429Order(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	accFull := f.addAccount(t, "acc-full", 0, "tok1")
	accErr := f.addAccount(t, "acc-err", 0, "tok2")
	capOne := 1
	for _, a := range []*SunoAccount{accFull, accErr} {
		_, _ = f.accRepo.Update(context.Background(), a.ID, SunoAccountUpdateInput{
			Name: a.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
		})
	}
	_, _ = f.stateRepo.AcquireAccountSlot(context.Background(), accFull.ID, 1, "busy", time.Hour)
	rawKey, _ := f.addKey(t, "k1")

	// 1. Mixed full account + gateway-local ActionRequeue (captcha_solve_failed):
	// must increment GatewayFailures and NOT enter 3-5s slot wait with GatewayFailures=0.
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusServiceUnavailable,
			ContentType: "application/json",
			Body:        []byte(`{"code":"captcha_solve_failed","error":"captcha down"}`),
		}, nil
	}
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"g"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("submit mixed gateway err: %v", err)
	}
	if len(queue.submits) != 2 || queue.submits[1].GatewayFailures != 1 {
		t.Fatalf("expected GatewayFailures=1 on requeue, got submits=%d gw=%d", len(queue.submits), queue.submits[len(queue.submits)-1].GatewayFailures)
	}

	// 2. Mixed full account + 429 on accErr:
	// AccountFailures must increment by 1 (not 2!), and accErr must be cooled down BEFORE slot release.
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusTooManyRequests,
			ContentType: "application/json",
			Body:        []byte(`{"error":"rate limited"}`),
			RetryAfter:  25 * time.Second,
		}, nil
	}
	resp = f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"r"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle 429: %+v", resp)
	}
	lastBefore := len(queue.submits)
	if err := f.uc.SubmitClip(context.Background(), queue.submits[lastBefore-1]); err != nil {
		t.Fatalf("submit mixed 429: %v", err)
	}
	requeued := queue.submits[len(queue.submits)-1]
	if requeued.AccountFailures != 1 {
		t.Fatalf("mixed 429 double-counted AccountFailures=%d, want 1", requeued.AccountFailures)
	}
	gotErrAcc, _ := f.accRepo.Get(context.Background(), accErr.ID)
	if gotErrAcc.CooldownUntil == nil || gotErrAcc.CooldownReason != cooldownRateLimited {
		t.Fatalf("accErr not cooled down after 429: %+v", gotErrAcc)
	}
	slots, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{accErr.ID})
	if slots[accErr.ID] != 0 {
		t.Fatalf("accErr slot not released after 429 cooldown: slots=%d", slots[accErr.ID])
	}
}

func TestConcurrencyPollRedeliveryAndSweepReconcileOrphanedSlot(t *testing.T) {
	f, _, clipRepo, taskRepo, queue, pipeline := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-sweep", 0, "tok1")
	rawKey, _ := f.addKey(t, "k1")

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"sw-1","status":"submitted","clip_ids":["sw-1"]}`),
		}, nil
	}
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"sw"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("submit: %v", err)
	}
	// Mark clip terminal directly in repo WITHOUT emitting observer (simulating crash after DB write).
	_, _, err := clipRepo.UpdateUpstream(context.Background(), "sw-1", SunoClipUpstreamUpdate{UpstreamStatus: ClipUpstreamComplete})
	if err != nil {
		t.Fatal(err)
	}
	// 1. PollClip terminal redelivery releases the orphaned slot idempotently.
	if err := pipeline.PollClip(context.Background(), SunoPollClipPayload{ClipID: "sw-1", Attempt: 2}); err != nil {
		t.Fatalf("PollClip redelivery: %v", err)
	}
	slots, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slots[acc.ID] != 0 {
		t.Fatalf("PollClip terminal redelivery did not release orphaned slot: slots=%d", slots[acc.ID])
	}

	// 2. SweepStaleClips reconciles orphaned slots (terminal task + missing task), while keeping submit_unknown slots.
	_, _ = f.stateRepo.AcquireAccountSlot(context.Background(), acc.ID, 5, queue.submits[0].TaskID.String(), time.Hour)
	missingTaskID := uuid.New()
	_, _ = f.stateRepo.AcquireAccountSlot(context.Background(), acc.ID, 5, missingTaskID.String(), time.Hour)
	unknownTaskID := uuid.New()
	_ = taskRepo.Create(context.Background(), &SunoTask{
		ID: unknownTaskID, Status: ClipUpstreamUnknown, ErrorStage: ClipErrStageSubmitUnknown, AccountID: &acc.ID,
	})
	_, _ = f.stateRepo.AcquireAccountSlot(context.Background(), acc.ID, 5, unknownTaskID.String(), time.Hour)

	if _, err := pipeline.SweepStale(context.Background()); err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	members, _ := f.stateRepo.ListAccountSlotMembers(context.Background(), []uuid.UUID{acc.ID}, 10)
	if len(members[acc.ID]) != 1 || members[acc.ID][0] != unknownTaskID.String() {
		t.Fatalf("after sweep reconcile, remaining slots = %v; want only [%s]", members[acc.ID], unknownTaskID)
	}
}

// Repro #1: delayed duplicate delivery must recheck task/clips INSIDE the
// submit claim and must never close a task near deadline while the claim winner
// is actively submitting.
func TestConcurrencyDelayedDuplicateAndNearDeadlineClaimLoser(t *testing.T) {
	f, replica2, _, taskRepo, queue, _ := newConcurrencyTestHarness(t)
	_ = f.addAccount(t, "acc-1", 0, "tok1")
	_ = f.addAccount(t, "acc-2", 0, "tok2")
	rawKey, _ := f.addKey(t, "k1")

	var upstreamCalls atomic.Int32
	inUpstream := make(chan struct{})
	releaseUpstream := make(chan struct{})
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		n := upstreamCalls.Add(1)
		if n == 1 {
			close(inUpstream)
			<-releaseUpstream
		}
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(fmt.Sprintf(`{"id":"dup-%d","status":"submitted","clip_ids":["dup-%d"]}`, n, n)),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"dup"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}
	payload := queue.submits[0]

	// Start worker A; once inside driver.fn, fire a near-deadline duplicate on replica2.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
			t.Errorf("worker A SubmitClip: %v", err)
		}
	}()
	<-inUpstream

	nearDeadline := payload
	nearDeadline.DeadlineAt = time.Now().Add(500 * time.Millisecond) // too short for 3-5s requeue!
	if err := replica2.SubmitClip(context.Background(), nearDeadline); err != nil {
		t.Fatalf("worker B near-deadline SubmitClip: %v", err)
	}
	// Task must still be unsubmitted (NOT closed as failed/unknown by claim loser).
	taskDuring, _ := taskRepo.Get(context.Background(), payload.TaskID)
	if taskDuring.IsTerminal() {
		t.Fatalf("claim loser prematurely closed active task: status=%s stage=%s", taskDuring.Status, taskDuring.ErrorStage)
	}

	// Let worker A finish and release its claim, then run another delayed duplicate on replica2.
	close(releaseUpstream)
	wg.Wait()

	if err := replica2.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("delayed duplicate SubmitClip: %v", err)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("upstreamCalls = %d, want 1 (no duplicate submission)", upstreamCalls.Load())
	}
}

// Repro #2: partial clip persistence must NOT release its concurrency slot even
// when the persisted sibling clip fails or times out (with taskSyncClipObserver
// registered ahead of accountSlotReleaseObserver, matching production wiring).
func TestConcurrencyPartialPersistenceFailedSiblingKeepsSlot(t *testing.T) {
	f, _, clipRepo, _, queue, pipeline := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-partial-fail", 0, "tok1")
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})
	rawKey, _ := f.addKey(t, "k1")

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"pf-1","status":"submitted","clip_ids":["pf-1","pf-2"]}`),
		}, nil
	}
	clipRepo.bindErrs = sunoBindAttempts // pf-1 fails to persist; pf-2 persists
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"pf"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("submit: %v", err)
	}

	// Mark the single persisted sibling clip as failed -> taskSyncClipObserver runs FIRST,
	// must preserve ErrorStage=submit_unknown so accountSlotReleaseObserver keeps the slot!
	stage := ClipErrStagePollTimeout
	msg := "timed out"
	pf2, _, err := clipRepo.UpdateUpstream(context.Background(), "pf-2", SunoClipUpstreamUpdate{
		UpstreamStatus: ClipUpstreamUnknown,
		ErrorStage:     &stage,
		ErrorMessage:   &msg,
	})
	if err != nil {
		t.Fatal(err)
	}
	pipeline.emit(context.Background(), ClipEventPollTimedOut, pf2)

	counts, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if counts[acc.ID] != 1 {
		t.Fatalf("partial-persistence failed sibling released slot prematurely: slots=%d want 1", counts[acc.ID])
	}
}

type stubConcurrencyMIDIDriver struct {
	*fakeSunoDriver
	fn func(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error)
}

func (d *stubConcurrencyMIDIDriver) TranscribeMIDI(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
	return d.fn(ctx, in, clipID)
}

// Repro #3: a MIDI redelivery with SlotHeld=false (e.g. after transient error or
// crash before enqueueing next attempt) must resume its own live slot instead of
// blocking on itself.
func TestConcurrencyMIDIRedeliveryResumesOwnLiveSlot(t *testing.T) {
	f, _, _, taskRepo, queue, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-midi", 0, "tok1")
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})
	var calls atomic.Int32
	midiDrv := &stubConcurrencyMIDIDriver{
		fakeSunoDriver: f.driver,
		fn: func(_ context.Context, _ SunoUpstreamRequest, _ string) (*SunoMIDITranscriptionResult, error) {
			if calls.Add(1) == 1 {
				return &SunoMIDITranscriptionResult{Status: "processing"}, nil
			}
			return &SunoMIDITranscriptionResult{Status: "complete", ObjectKey: "clips/m1/transcription.mid"}, nil
		},
	}
	f.uc.drivers[SunoAuthTypeOAuth] = midiDrv

	taskID := uuid.New()
	_ = taskRepo.Create(context.Background(), &SunoTask{
		ID: taskID, Operation: "midi", Status: ClipUpstreamSubmitted, AccountID: &acc.ID,
	})
	origPayload := SunoMIDIPayload{
		TaskID: taskID, ClipID: "m1", AccountID: acc.ID,
		StartedAt: time.Now(), Attempt: 1, DeadlineAt: time.Now().Add(5 * time.Minute),
	}

	// Attempt 1 acquires slot, sees "processing", then EnqueueMIDI fails -> Asynq redelivers origPayload (SlotHeld=false).
	queue.midiErr = errors.New("asynq hiccup")
	if err := f.uc.ProcessMIDI(context.Background(), origPayload); err == nil {
		t.Fatal("expected EnqueueMIDI error")
	}
	slots, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slots[acc.ID] != 1 {
		t.Fatalf("slot after MIDI processing = %d, want 1", slots[acc.ID])
	}

	// Redeliver EXACT origPayload (SlotHeld=false) -> must resume own slot, complete, and release!
	queue.midiErr = nil
	if err := f.uc.ProcessMIDI(context.Background(), origPayload); err != nil {
		t.Fatalf("redelivered ProcessMIDI: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("MIDI calls = %d, want 2 (redelivery must not block on its own slot)", calls.Load())
	}
	slots, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slots[acc.ID] != 0 {
		t.Fatalf("MIDI slot not released after completion: slots=%d", slots[acc.ID])
	}
}

// Repro #4: admin StreamAccountTestGenerate disconnecting mid-poll must KEEP its
// accepted concurrency slot until TTL instead of releasing while Suno generates.
func TestConcurrencyAdminTestDisconnectKeepsAcceptedSlot(t *testing.T) {
	f, _, _, _, _, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-test-sse", 0, "tok1")
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"tclip-1","status":"submitted","clip_ids":["tclip-1"]}`),
		}, nil
	}
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Email: "admin@example.com"},
		Access: &Access{IsSuper: true},
	})
	err := f.uc.StreamAccountTestGenerate(ctx, acc.ID, SunoAccountTestGenerateInput{
		Description: "synth",
	}, "127.0.0.1", "TestUA", func(ev SunoAccountTestEvent) error {
		if ev.Stage == "polling" {
			return errors.New("client disconnected")
		}
		return nil
	})
	if err == nil {
		t.Fatal("expected disconnect error")
	}
	slots, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slots[acc.ID] != 1 {
		t.Fatalf("admin test disconnect released accepted slot early: slots=%d want 1", slots[acc.ID])
	}
}

// Repro #5: required owner under out_of_credits cooldown still passes post-admission
// recheck, while a concurrent cooldown on a non-required account triggers retry
// (not terminal failure).
func TestConcurrencyPostAdmissionRecheckAndRequiredOwnerCreditsException(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	owner := f.addAccount(t, "owner-credits", 0, "tok1")
	_ = f.accRepo.SetCooldown(context.Background(), owner.ID, time.Now().Add(time.Minute), cooldownOutOfCredits)
	_ = f.resRepo.UpsertMany(context.Background(), []SunoResource{{
		ResourceType: SunoResourceClip, ResourceID: "clip-ooc", AccountID: owner.ID,
	}})
	rawKey, _ := f.addKey(t, "k1")

	called := false
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"st-1","status":"submitted","clip_ids":["st-1"]}`),
		}, nil
	}
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio/clip-ooc/stems", Body: []byte(`{"mode":"two"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation: "stems", Capability: SunoCapAudio,
			AffinityMode: AffinityRequired, AffinityType: SunoResourceClip, AffinityID: "clip-ooc",
			EmitsType: SunoResourceStemGroup, TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle stems: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip stems: %v", err)
	}
	if !called {
		t.Fatal("required owner with out_of_credits cooldown was rejected by post-admission recheck")
	}
}

// Round-2 Repro: sweep giveUpUnrecordedTask must not close a task under an active
// submit claim, preview_unresolved must retain its slot across SweepStale, and
// AbandonMIDI must not close or release under a live MIDI claim.
func TestConcurrencyRound2SweepClaimAndPreviewUnresolvedAndAbandonMIDI(t *testing.T) {
	f, _, _, taskRepo, queue, pipeline := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-r2", 0, "tok1")
	capTwo := 2
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capTwo,
	})
	rawKey, _ := f.addKey(t, "k1")

	// 1. giveUpUnrecordedTask skips a task while its submit claim is actively held.
	liveTaskID := uuid.New()
	liveTask := &SunoTask{ID: liveTaskID, Operation: "generate", Status: ClipUpstreamQueued}
	_ = taskRepo.Create(context.Background(), liveTask)
	_, _ = f.stateRepo.AcquireTaskSubmitClaim(context.Background(), liveTaskID, "live-worker", time.Minute)
	if gaveUp := pipeline.giveUpUnrecordedTask(context.Background(), liveTask); gaveUp {
		t.Fatal("giveUpUnrecordedTask closed task while live submit claim was held")
	}
	gotLive, _ := taskRepo.Get(context.Background(), liveTaskID)
	if gotLive.IsTerminal() {
		t.Fatalf("live task became terminal: %+v", gotLive)
	}
	_ = f.stateRepo.ReleaseTaskSubmitClaim(context.Background(), liveTaskID, "live-worker")

	// 2. preview_unresolved keeps its slot across SweepStale.
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusBadGateway,
			ContentType: "application/json",
			Body:        []byte(`{"code":"` + SunoCodePreviewUnresolved + `","error":"preview unresolved"}`),
		}, nil
	}
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"pu"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle preview_unresolved: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip preview_unresolved: %v", err)
	}
	if _, err := pipeline.SweepStale(context.Background()); err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	slots, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slots[acc.ID] != 1 {
		t.Fatalf("preview_unresolved slot dropped by SweepStale: slots=%d want 1", slots[acc.ID])
	}

	// 3. AbandonMIDI respects an active MIDI submit claim.
	midiTaskID := uuid.New()
	_ = taskRepo.Create(context.Background(), &SunoTask{
		ID: midiTaskID, Operation: "midi", Status: ClipUpstreamQueued, AccountID: &acc.ID,
	})
	_, _ = f.stateRepo.AcquireTaskSubmitClaim(context.Background(), midiTaskID, "midi-worker", time.Minute)
	_, _ = f.stateRepo.AcquireAccountSlot(context.Background(), acc.ID, 2, midiTaskID.String(), time.Minute)
	f.uc.AbandonMIDI(context.Background(), SunoMIDIPayload{
		TaskID: midiTaskID, AccountID: acc.ID, StartedAt: time.Now(),
	}, errors.New("stale delivery"))
	gotMIDI, _ := taskRepo.Get(context.Background(), midiTaskID)
	if gotMIDI.IsTerminal() {
		t.Fatalf("AbandonMIDI closed task while live MIDI claim was held: %+v", gotMIDI)
	}
	slots, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slots[acc.ID] != 2 {
		t.Fatalf("AbandonMIDI released live MIDI slot: slots=%d want 2", slots[acc.ID])
	}
}

func TestConcurrencyLoadBalancedAndPriorityOverflow(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	accA := f.addAccount(t, "tier0-a", 0, "tokA")
	accB := f.addAccount(t, "tier0-b", 0, "tokB")
	accFallback := f.addAccount(t, "tier1-fallback", 10, "tokF")
	capOne := 1
	for _, a := range []*SunoAccount{accA, accB, accFallback} {
		if _, err := f.accRepo.Update(context.Background(), a.ID, SunoAccountUpdateInput{
			Name: a.Name, Priority: a.Priority, Weight: 1, MaxConcurrency: &capOne,
		}); err != nil {
			t.Fatal(err)
		}
	}
	rawKey, _ := f.addKey(t, "k1")

	var picked []uuid.UUID
	var seq atomic.Int32
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		picked = append(picked, req.Account.ID)
		n := seq.Add(1)
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(fmt.Sprintf(`{"id":"c-%d","status":"submitted","clip_ids":["c-%d"]}`, n, n)),
		}, nil
	}

	for i := 0; i < 3; i++ {
		resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"pop"}`),
			BearerToken: rawKey,
			Route:       makeGenerateRoute(),
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("handle #%d: %+v", i, resp)
		}
	}
	for i := 0; i < 3; i++ {
		if err := f.uc.SubmitClip(context.Background(), queue.submits[i]); err != nil {
			t.Fatalf("submit #%d: %v", i, err)
		}
	}
	if len(picked) != 3 {
		t.Fatalf("picked = %d, want 3", len(picked))
	}
	// First two should cover tier 0 (both accA and accB, one each), third overflows to tier 1 (accFallback).
	if picked[0] == picked[1] || (picked[0] != accA.ID && picked[0] != accB.ID) || (picked[1] != accA.ID && picked[1] != accB.ID) {
		t.Fatalf("expected tier 0 accounts to split load, picked=%v", picked)
	}
	if picked[2] != accFallback.ID {
		t.Fatalf("expected 3rd task to overflow to tier 1 (%s), got %s", accFallback.ID, picked[2])
	}
}

func TestConcurrencyAffinityTracksAccountWaitNotPoolWait(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "owner-acc", 0, "tok1")
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})
	rawKey, _ := f.addKey(t, "k1")

	// Occupy the single slot on acc.
	ok, err := f.stateRepo.AcquireAccountSlot(context.Background(), acc.ID, 1, "existing-task", time.Hour)
	if err != nil || !ok {
		t.Fatalf("pre-acquire slot: ok=%v err=%v", ok, err)
	}
	// Register an affinity resource owned by acc.
	_ = f.resRepo.UpsertMany(context.Background(), []SunoResource{{
		ResourceType: SunoResourceClip,
		ResourceID:   "src-clip-1",
		AccountID:    acc.ID,
	}})

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/extend",
		Body:        []byte(`{"clip_id":"src-clip-1","continue_at":10}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "extend",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityRequired,
			AffinityType:    SunoResourceClip,
			AffinityID:      "src-clip-1",
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("handle extend: resp=%+v submits=%d", resp, len(queue.submits))
	}

	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.submits) != 2 {
		t.Fatalf("expected affinity task to be requeued, submits=%d", len(queue.submits))
	}
	if queue.submits[1].WaitAccountID == nil || *queue.submits[1].WaitAccountID != acc.ID {
		t.Fatalf("WaitAccountID = %v, want %s", queue.submits[1].WaitAccountID, acc.ID)
	}

	accWaits, _ := f.stateRepo.GetAccountWaitCounts(context.Background(), []uuid.UUID{acc.ID})
	if accWaits[acc.ID] != 1 {
		t.Fatalf("account waiting = %d, want 1", accWaits[acc.ID])
	}
	poolWaits, _ := f.stateRepo.GetPoolWaitCounts(context.Background(), []string{PoolWaitKeyDefault})
	if poolWaits[PoolWaitKeyDefault] != 0 {
		t.Fatalf("pool waiting = %d, want 0", poolWaits[PoolWaitKeyDefault])
	}

	// Free slot and retry -> succeeds and clears account wait.
	_ = f.stateRepo.ReleaseAccountSlot(context.Background(), acc.ID, "existing-task")
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"ext-1","status":"submitted","clip_ids":["ext-1"]}`),
		}, nil
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[1]); err != nil {
		t.Fatalf("retry SubmitClip: %v", err)
	}
	accWaits, _ = f.stateRepo.GetAccountWaitCounts(context.Background(), []uuid.UUID{acc.ID})
	if accWaits[acc.ID] != 0 {
		t.Fatalf("account waiting after acquire = %d, want 0", accWaits[acc.ID])
	}
}

func TestConcurrencyUnlimitedAndFreeCreditsAndFailOpen(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-zero", 0, "tok1")
	zero := 0
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &zero,
	})
	rawKey, _ := f.addKey(t, "k1")

	var calls atomic.Int32
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		n := calls.Add(1)
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(fmt.Sprintf(`{"id":"u-%d","status":"submitted","clip_ids":["u-%d"]}`, n, n)),
		}, nil
	}

	// max_concurrency == 0: unlimited submissions, all tracked in active slots.
	for i := 0; i < 3; i++ {
		resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"jazz"}`),
			BearerToken: rawKey,
			Route:       makeGenerateRoute(),
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("handle #%d: %+v", i, resp)
		}
		if err := f.uc.SubmitClip(context.Background(), queue.submits[len(queue.submits)-1]); err != nil {
			t.Fatalf("submit #%d: %v", i, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("calls=%d want 3", calls.Load())
	}
	slotCounts, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if slotCounts[acc.ID] != 3 {
		t.Fatalf("unlimited mode active slots = %d, want 3", slotCounts[acc.ID])
	}

	// Now cap at 1, already over capacity (3 active), test FreeCredits route bypasses cap.
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/full-song",
		Body:        []byte(`{"clip_id":"u-1"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "full_song",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityNone,
			FreeCredits:     true,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("free_credits handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[len(queue.submits)-1]); err != nil {
		t.Fatalf("free_credits submit: %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("free_credits route should bypass slot cap: calls=%d want 4", calls.Load())
	}

	// Redis AcquireAccountSlot failure fails open so traffic isn't halted.
	f.stateRepo.slotErr = errors.New("redis connection refused")
	resp = f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"rock"}`),
		BearerToken: rawKey,
		Route:       makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fail-open handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[len(queue.submits)-1]); err != nil {
		t.Fatalf("fail-open submit: %v", err)
	}
	if calls.Load() != 5 {
		t.Fatalf("fail-open should proceed with upstream call: calls=%d want 5", calls.Load())
	}
}

func TestSubmitFailureReleasesSlotExceptSubmitUnknown(t *testing.T) {
	f, _, _, _, queue, _ := newConcurrencyTestHarness(t)
	acc := f.addAccount(t, "acc-1", 0, "tok1")
	capOne := 1
	_, _ = f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name: acc.Name, Priority: 0, Weight: 1, MaxConcurrency: &capOne,
	})
	rawKey, _ := f.addKey(t, "k1")

	// 1. Client 400 error -> slot released immediately.
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusBadRequest,
			ContentType: "application/json",
			Body:        []byte(`{"error":"bad prompt"}`),
		}, nil
	}
	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"x"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("submit 400: %v", err)
	}
	counts, _ := f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if counts[acc.ID] != 0 {
		t.Fatalf("slot not released on 400 failure: counts=%d", counts[acc.ID])
	}

	// 2. submit_unknown (timeout after write) -> slot kept held!
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusBadGateway,
			ContentType: "application/json",
			Body:        []byte(`{"error":"eof after write","code":"` + SunoCodeSubmitUnknown + `"}`),
		}, nil
	}
	resp = f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method: http.MethodPost, Path: "/v0/audio", Body: []byte(`{"description":"y"}`),
		BearerToken: rawKey, Route: makeGenerateRoute(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handle: %+v", resp)
	}
	if err := f.uc.SubmitClip(context.Background(), queue.submits[1]); err != nil {
		t.Fatalf("submit_unknown: %v", err)
	}
	counts, _ = f.stateRepo.GetAccountSlotCounts(context.Background(), []uuid.UUID{acc.ID})
	if counts[acc.ID] != 1 {
		t.Fatalf("slot should stay held on submit_unknown: counts=%d", counts[acc.ID])
	}
}

func TestListAccountsAndGroupsWithQueueVisibilityIncludingEmptyGroup(t *testing.T) {
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Email: "admin@example.com"},
		Access: &Access{IsSuper: true},
	})
	accRepo := newMemSunoAccountRepo()
	state := newMemSunoStateRepo()
	accUC := NewSunoAccountUsecaseWithBox(accRepo, state, &fakeSunoOAuthClient{}, nil, nil)

	grpID := uuid.New()
	emptyGrpID := uuid.New()
	grpRepo := &stubQueueGroupRepo{groups: []*SunoGroup{
		{ID: grpID, Name: "vip"},
		{ID: emptyGrpID, Name: "empty-group"},
	}}
	accUC.UseGroups(grpRepo)

	a1, _ := accRepo.Create(ctx, &SunoAccount{
		Name: "a1", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		GroupID: &grpID, MaxConcurrency: 5,
	})
	a2, _ := accRepo.Create(ctx, &SunoAccount{
		Name: "a2", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		MaxConcurrency: 0,
	})

	_, _ = state.AcquireAccountSlot(ctx, a1.ID, 5, "t1", time.Minute)
	_, _ = state.AcquireAccountSlot(ctx, a1.ID, 5, "t2", time.Minute)
	_ = state.EnterAccountWait(ctx, a1.ID, "w-aff", time.Minute)
	_ = state.EnterPoolWait(ctx, PoolWaitKey(&grpID), "w-g1", time.Minute)
	_ = state.EnterPoolWait(ctx, PoolWaitKey(&grpID), "w-g2", time.Minute)
	_ = state.EnterPoolWait(ctx, PoolWaitKey(&emptyGrpID), "w-empty", time.Minute)
	_ = state.EnterPoolWait(ctx, PoolWaitKeyDefault, "w-def", time.Minute)

	accRes, err := accUC.ListAccountsWithQueue(ctx)
	if err != nil {
		t.Fatalf("ListAccountsWithQueue: %v", err)
	}
	if accRes.PoolWaitingTasks != 4 {
		t.Fatalf("PoolWaitingTasks = %d, want 4 (including empty-group)", accRes.PoolWaitingTasks)
	}
	if accRes.GroupWaitingTasks[grpID.String()] != 2 || accRes.GroupWaitingTasks[emptyGrpID.String()] != 1 || accRes.GroupWaitingTasks[PoolWaitKeyDefault] != 1 {
		t.Fatalf("GroupWaitingTasks = %+v, want grp=2 empty=1 default=1", accRes.GroupWaitingTasks)
	}
	byID := map[uuid.UUID]*SunoAccount{}
	for _, a := range accRes.Accounts {
		byID[a.ID] = a
	}
	if byID[a1.ID].ActiveTasks != 2 || byID[a1.ID].WaitingTasks != 1 || byID[a1.ID].MaxConcurrency != 5 {
		t.Fatalf("a1 concurrency = %+v", byID[a1.ID])
	}
	if byID[a2.ID].ActiveTasks != 0 || byID[a2.ID].WaitingTasks != 0 || byID[a2.ID].MaxConcurrency != 0 {
		t.Fatalf("a2 concurrency = %+v", byID[a2.ID])
	}

	// Group usecase live waiting counts.
	grpUC := NewSunoGroupUsecase(grpRepo)
	grpUC.UseState(state)
	grpRes, err := grpUC.ListWithQueue(ctx)
	if err != nil {
		t.Fatalf("ListWithQueue: %v", err)
	}
	if grpRes.UngroupedWaitingTasks != 1 {
		t.Fatalf("UngroupedWaitingTasks = %d, want 1", grpRes.UngroupedWaitingTasks)
	}
	if len(grpRes.Groups) != 2 || grpRes.Groups[0].WaitingTasks != 2 || grpRes.Groups[1].WaitingTasks != 1 {
		t.Fatalf("Groups = %+v, want vip=2 empty=1", grpRes.Groups)
	}
}

type stubQueueGroupRepo struct {
	mu     sync.Mutex
	groups []*SunoGroup
}

func (r *stubQueueGroupRepo) List(_ context.Context) ([]*SunoGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*SunoGroup, len(r.groups))
	for i, g := range r.groups {
		cp := *g
		out[i] = &cp
	}
	return out, nil
}
func (r *stubQueueGroupRepo) Get(_ context.Context, id uuid.UUID) (*SunoGroup, error) {
	for _, g := range r.groups {
		if g.ID == id {
			cp := *g
			return &cp, nil
		}
	}
	return nil, ErrSunoGroupNotFound
}
func (r *stubQueueGroupRepo) Create(_ context.Context, in SunoGroupInput) (*SunoGroup, error) {
	g := &SunoGroup{ID: uuid.New(), Name: in.Name}
	r.groups = append(r.groups, g)
	return g, nil
}
func (r *stubQueueGroupRepo) Update(_ context.Context, id uuid.UUID, in SunoGroupInput) (*SunoGroup, error) {
	return nil, ErrSunoGroupNotFound
}
func (r *stubQueueGroupRepo) Delete(_ context.Context, _ []uuid.UUID) (int, error) { return 0, nil }

func TestRateLimitCooldownDurationJitterAndFallback(t *testing.T) {
	fallback := 2 * time.Minute

	// No Retry-After -> exact fallback.
	if got := rateLimitCooldownDuration(0, fallback); got != fallback {
		t.Fatalf("no Retry-After: got %v, want %v", got, fallback)
	}
	if got := rateLimitCooldownDuration(-5*time.Second, fallback); got != fallback {
		t.Fatalf("negative Retry-After: got %v, want %v", got, fallback)
	}

	// Small Retry-After (1s) -> clamped base=5s, bounds=[7s, 13s].
	lo, hi := rateLimitCooldownJitterBounds(1 * time.Second)
	if lo != 7*time.Second || hi != 13*time.Second {
		t.Fatalf("1s bounds = [%v, %v], want [7s, 13s]", lo, hi)
	}

	// 60s Retry-After -> base=60s, bounds=[62s, 80s] (2s + 30%*60s=18s).
	lo, hi = rateLimitCooldownJitterBounds(60 * time.Second)
	if lo != 62*time.Second || hi != 80*time.Second {
		t.Fatalf("60s bounds = [%v, %v], want [62s, 80s]", lo, hi)
	}
	seen := map[time.Duration]struct{}{}
	for i := 0; i < 32; i++ {
		d := rateLimitCooldownDuration(60*time.Second, fallback)
		if d < lo || d > hi {
			t.Fatalf("sample %d = %v out of [%v, %v]", i, d, lo, hi)
		}
		seen[d] = struct{}{}
	}
	if len(seen) < 3 {
		t.Fatalf("expected randomized jitter samples, got only %d distinct values", len(seen))
	}

	// Very large Retry-After -> capped at 24h.
	if got := rateLimitCooldownDuration(48*time.Hour, fallback); got != 24*time.Hour {
		t.Fatalf("48h cap: got %v, want 24h", got)
	}
}

func TestApplySunoAccountEffectUsesJitteredRetryAfterOn429(t *testing.T) {
	accRepo := newMemSunoAccountRepo()
	state := newMemSunoStateRepo()
	acc, _ := accRepo.Create(context.Background(), &SunoAccount{
		Name: "rl-acc", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
	})

	before := time.Now()
	applySunoAccountEffect(context.Background(), accRepo, state, before, DefaultSunoTuning(), acc, []string{"generate"}, "", &SunoFailoverError{
		StatusCode:     http.StatusTooManyRequests,
		Effect:         EffectCooldown,
		CooldownReason: cooldownRateLimited,
		RetryAfter:     20 * time.Second,
	}, nil, nil, nil)

	updated, err := accRepo.Get(context.Background(), acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CooldownUntil == nil {
		t.Fatalf("expected CooldownUntil to be set")
	}
	// base=20s -> [22s, 28s] (2s + max(6s, 6s) = 8s).
	delta := updated.CooldownUntil.Sub(before)
	if delta < 21*time.Second || delta > 30*time.Second {
		t.Fatalf("cooldown delta = %v, want in [22s, 28s] (not 2m fallback)", delta)
	}
}
