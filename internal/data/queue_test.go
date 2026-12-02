package data

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

// quietLogger keeps asynq's own logging out of the test output; its Fatal
// would end the test binary.
type quietLogger struct{}

func (quietLogger) Debug(...any) {}
func (quietLogger) Info(...any)  {}
func (quietLogger) Warn(...any)  {}
func (quietLogger) Error(...any) {}
func (quietLogger) Fatal(...any) {}

// Rebuilds of one voice in one cycle are told apart by the group and model
// they are limited to, so a move for one model never drops one for another.
func TestVoiceBindTaskIDNamesGroupAndModel(t *testing.T) {
	voice, group := uuid.New(), uuid.New()
	deadline := time.Unix(1_700_000_000, 0)
	plain := voiceBindTaskID(biz.SunoVoiceBindPayload{VoiceID: voice, DeadlineAt: deadline})
	v6 := voiceBindTaskID(biz.SunoVoiceBindPayload{VoiceID: voice, DeadlineAt: deadline, RequiredModel: biz.StudioModelV6, Model: "v6"})
	wild := voiceBindTaskID(biz.SunoVoiceBindPayload{VoiceID: voice, DeadlineAt: deadline, RequiredModel: biz.StudioModelV6Wild, Model: "v6-wild"})
	grouped := voiceBindTaskID(biz.SunoVoiceBindPayload{VoiceID: voice, GroupID: &group, DeadlineAt: deadline, RequiredModel: biz.StudioModelV6, Model: "v6"})
	ids := map[string]bool{plain: true, v6: true, wild: true, grouped: true}
	if len(ids) != 4 {
		t.Fatalf("task IDs collide: %q %q %q %q", plain, v6, wild, grouped)
	}
	if again := voiceBindTaskID(biz.SunoVoiceBindPayload{VoiceID: voice, DeadlineAt: deadline, RequiredModel: biz.StudioModelV6, Model: "v6"}); again != v6 {
		t.Fatalf("the same rebuild got %q, then %q", v6, again)
	}
}

// A poll that waits puts the next attempt of the same clip in the queue
// itself. Against asynq itself: the task of an attempt is delivered once
// however often it is put in, the next attempt is not kept out by the one
// before, and the ID of a finished task is free again.
func TestSunoClipQueueCarriesTheAttemptInTheTaskIDIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	queue := NewSunoClipQueue(d, biz.StaticSunoTuning{Tuning: biz.DefaultSunoTuning()})

	var (
		mu        sync.Mutex
		delivered []int
	)
	mux := asynq.NewServeMux()
	mux.HandleFunc(biz.TaskSunoPollClip, func(ctx context.Context, task *asynq.Task) error {
		var p biz.SunoPollClipPayload
		if err := json.Unmarshal(task.Payload(), &p); err != nil {
			return err
		}
		mu.Lock()
		delivered = append(delivered, p.Attempt)
		mu.Unlock()
		// What PollClip does when the answer may pass: the next attempt
		// under the same deadline.
		if p.Attempt == 1 {
			p.Attempt = 2
			return queue.EnqueuePoll(ctx, p, 0)
		}
		return nil
	})
	mux.HandleFunc(biz.TaskSunoMediaIngest, func(context.Context, *asynq.Task) error { return nil })
	server := asynq.NewServerFromRedisClient(d.rdb, asynq.Config{Concurrency: 1, Logger: quietLogger{}})
	if err := server.Start(mux); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	// Shut down before the test returns, while the test's Redis is still
	// there for it.
	defer server.Shutdown()

	deadline := time.Now().Add(time.Minute)
	clipID := "11111111-1111-4111-8111-111111111111"
	// Put in three times while the first is still waiting: one delivery.
	for range 3 {
		if err := queue.EnqueuePoll(ctx, biz.SunoPollClipPayload{ClipID: clipID, Attempt: 1, DeadlineAt: deadline}, 0); err != nil {
			t.Fatalf("EnqueuePoll: %v", err)
		}
	}
	// asynq looks at the queue every second or so.
	waitFor(t, 20*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 2
	})
	mu.Lock()
	got := append([]int(nil), delivered...)
	mu.Unlock()
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("delivered attempts = %v; want the first once, then the one it put back", got)
	}

	// Both finished, so their IDs are free: the first attempt can be put in
	// again, as a sweep would.
	if err := queue.EnqueuePoll(ctx, biz.SunoPollClipPayload{ClipID: clipID, Attempt: 1, DeadlineAt: deadline}, 0); err != nil {
		t.Fatalf("EnqueuePoll after the task finished: %v", err)
	}
	waitFor(t, 20*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 4
	})
}

// A task that failed its last retry is archived, and asynq keeps its ID.
// The attempt in the ID is what lets the clip be asked about again.
func TestSunoClipQueueGivesUpAnIDOnlyWhenItsTaskIsGoneIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	queue := NewSunoClipQueue(d, biz.StaticSunoTuning{Tuning: biz.DefaultSunoTuning()})
	insp := asynq.NewInspectorFromRedisClient(d.rdb)
	t.Cleanup(func() { _ = insp.Close() })
	clipID := "22222222-2222-4222-8222-222222222222"

	counts := func(t *testing.T) (pending, scheduled, archived int) {
		t.Helper()
		info, err := insp.GetQueueInfo("default")
		if err != nil {
			t.Fatalf("queue info: %v", err)
		}
		return info.Pending, info.Scheduled, info.Archived
	}

	ingest := func(attempt int) {
		t.Helper()
		if err := queue.EnqueueMediaIngest(ctx, biz.SunoMediaIngestPayload{
			ClipID: clipID, Attempt: attempt, DeadlineAt: time.Now().Add(time.Minute),
		}, 0); err != nil {
			t.Fatalf("EnqueueMediaIngest attempt %d: %v", attempt, err)
		}
	}
	ingest(1)
	ingest(1)
	if p, _, _ := counts(t); p != 1 {
		t.Fatalf("pending = %d; the same try put in twice should be one task", p)
	}
	// What asynq does with a task that failed its last retry.
	if err := insp.ArchiveTask("default", "suno:ingest:"+clipID+":1"); err != nil {
		t.Fatalf("archive: %v", err)
	}
	ingest(1)
	if _, _, a := counts(t); a != 1 {
		t.Fatalf("archived = %d; the archived task should have kept its ID", a)
	}
	ingest(2)
	if p, _, _ := counts(t); p != 1 {
		t.Fatalf("pending = %d; the next try should not be kept out by the one before", p)
	}
}

// A poll put back with a wait is scheduled, not pending, and carries the
// wait it asked for.
func TestSunoClipQueueSchedulesAWaitIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	queue := NewSunoClipQueue(d, biz.StaticSunoTuning{Tuning: biz.DefaultSunoTuning()})
	insp := asynq.NewInspectorFromRedisClient(d.rdb)
	t.Cleanup(func() { _ = insp.Close() })

	before := time.Now()
	if err := queue.EnqueuePoll(ctx, biz.SunoPollClipPayload{
		ClipID: "33333333-3333-4333-8333-333333333333", Attempt: 7, DeadlineAt: before.Add(time.Minute),
	}, 20*time.Second); err != nil {
		t.Fatalf("EnqueuePoll: %v", err)
	}
	info, err := insp.GetTaskInfo("default", "suno:poll:33333333-3333-4333-8333-333333333333:7")
	if err != nil {
		t.Fatalf("task info: %v", err)
	}
	if info.State != asynq.TaskStateScheduled {
		t.Fatalf("state = %v; want it scheduled", info.State)
	}
	if wait := time.Until(info.NextProcessAt); wait < 15*time.Second || wait > 25*time.Second {
		t.Fatalf("it would be processed in %v; want about the 20 s asked for", wait)
	}
}

func TestSunoClipQueueExportWAVTaskIDDedupAndReleaseIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	queue := NewSunoClipQueue(d, biz.StaticSunoTuning{Tuning: biz.DefaultSunoTuning()})

	var (
		mu         sync.Mutex
		deliveries int
	)
	mux := asynq.NewServeMux()
	mux.HandleFunc(biz.TaskSunoExportWAV, func(ctx context.Context, task *asynq.Task) error {
		mu.Lock()
		deliveries++
		n := deliveries
		mu.Unlock()
		if n == 1 {
			// Simulate Suno convert_wav still processing: retry once.
			return context.DeadlineExceeded
		}
		return nil
	})
	server := asynq.NewServerFromRedisClient(d.rdb, asynq.Config{
		Concurrency: 1,
		Logger:      quietLogger{},
		RetryDelayFunc: func(int, error, *asynq.Task) time.Duration {
			return 200 * time.Millisecond
		},
	})
	if err := server.Start(mux); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	defer server.Shutdown()

	clipID := "44444444-4444-4444-8444-444444444444"
	for range 3 {
		if err := queue.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: clipID}); err != nil {
			t.Fatalf("EnqueueExportWAV: %v", err)
		}
	}
	waitFor(t, 15*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return deliveries >= 2
	})
	// After the task finishes cleanly (returns nil), TaskID is immediately freed
	// so a fresh export cycle can be enqueued and delivered.
	waitFor(t, 5*time.Second, func() bool {
		if err := queue.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: clipID}); err != nil {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		return deliveries >= 3
	})
}

func TestSunoClipQueueExportWAVReclaimsArchivedTaskIDIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	queue := NewSunoClipQueue(d, biz.StaticSunoTuning{Tuning: biz.DefaultSunoTuning()})

	var (
		mu         sync.Mutex
		deliveries int
	)
	mux := asynq.NewServeMux()
	mux.HandleFunc(biz.TaskSunoExportWAV, func(ctx context.Context, task *asynq.Task) error {
		mu.Lock()
		deliveries++
		n := deliveries
		mu.Unlock()
		if n == 1 {
			// Force the first run into Asynq's archived queue (simulating panic/SkipRetry/hard timeout).
			return asynq.SkipRetry
		}
		return nil
	})
	server := asynq.NewServerFromRedisClient(d.rdb, asynq.Config{Concurrency: 1, Logger: quietLogger{}})
	if err := server.Start(mux); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	defer server.Shutdown()

	clipID := "55555555-5555-4555-8555-555555555555"
	if err := queue.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: clipID}); err != nil {
		t.Fatalf("EnqueueExportWAV first: %v", err)
	}
	insp := asynq.NewInspectorFromRedisClient(d.rdb)
	t.Cleanup(func() { _ = insp.Close() })
	waitFor(t, 10*time.Second, func() bool {
		info, err := insp.GetTaskInfo("default", "suno:wav:"+clipID)
		return err == nil && info.State == asynq.TaskStateArchived
	})

	// EnqueueExportWAV must reclaim the archived TaskID and run a fresh attempt.
	if err := queue.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: clipID}); err != nil {
		t.Fatalf("EnqueueExportWAV after archive: %v", err)
	}
	waitFor(t, 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return deliveries >= 2
	})
}

func waitFor(t *testing.T, limit time.Duration, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("not done within %v", limit)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
