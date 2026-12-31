package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/types/known/durationpb"
)

// The Suno clip sweep job runs at the period the tuning gives it. A
// run is kept unique for a little less than its period, so that the next
// period's run is not taken for a repeat of it.
func TestSunoSchedulesFollowTheTuning(t *testing.T) {
	cases := []struct {
		name string
		t    biz.SunoTuning
		want []scheduledTask
	}{
		{"the defaults", biz.DefaultSunoTuning(), []scheduledTask{
			{"@every 1m0s", biz.TaskSunoSweepClips, 50 * time.Second},
		}},
		{"what an operator sets", biz.SunoTuning{ClipSweepInterval: 2 * time.Minute}, []scheduledTask{
			{"@every 2m0s", biz.TaskSunoSweepClips, 110 * time.Second},
		}},
		// Nothing set is the default, not a job that never runs.
		{"nothing set", biz.SunoTuning{}, []scheduledTask{
			{"@every 1m0s", biz.TaskSunoSweepClips, 50 * time.Second},
		}},
		// The dormant voice sweep runs only when an operator sets its period.
		{"dormant voice sweep on", biz.SunoTuning{VoiceDormantSweepInterval: 6 * time.Hour}, []scheduledTask{
			{"@every 1m0s", biz.TaskSunoSweepClips, 50 * time.Second},
			{"@every 6h0m0s", biz.TaskSunoVoiceDormantSweep, 6*time.Hour - 10*time.Second},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sunoSchedules(tc.t)
			if len(got) != len(tc.want) {
				t.Fatalf("schedules = %+v; want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("schedule = %+v; want %+v", got[i], tc.want[i])
				}
			}
		})
	}
}

// Every scheduled task is told apart, and the two kinds, at fixed times
// and at periods, are all the worker registers.
func TestAllSchedulesHasEveryJobOnce(t *testing.T) {
	all := allSchedules(biz.DefaultSunoTuning())
	seen := map[string]bool{}
	for _, s := range all {
		if seen[s.task] {
			t.Fatalf("%s is scheduled twice", s.task)
		}
		seen[s.task] = true
		if s.cron == "" || s.unique <= 0 {
			t.Fatalf("schedule %+v is not whole", s)
		}
	}
	for _, task := range []string{
		biz.TaskPruneSessionIndexes, biz.TaskSweepExpiredProxies, biz.TaskSunoPruneVoiceRecordings,
		biz.TaskSunoSweepClips,
	} {
		if !seen[task] {
			t.Fatalf("%s is not scheduled", task)
		}
	}
}

// Asynq's scheduler takes every period as it is written. Registering
// needs no Redis: the client here is never connected to.
func TestTheSchedulerTakesEverySchedule(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	defer rdb.Close()
	sched := asynq.NewSchedulerFromRedisClient(rdb, &asynq.SchedulerOpts{})
	for _, s := range allSchedules(biz.SunoTuning{ClipSweepInterval: 37 * time.Second}) {
		if _, err := sched.Register(s.cron, asynq.NewTask(s.task, nil), asynq.Unique(s.unique), asynq.MaxRetry(0)); err != nil {
			t.Fatalf("%s, %q: %v", s.task, s.cron, err)
		}
	}
}

func TestTuningScheduleProviderReflectsLiveChanges(t *testing.T) {
	current := biz.DefaultSunoTuning()
	src := stubTuningSource{fn: func() biz.SunoTuning { return current }}
	prov := tuningScheduleProvider{tuning: src}

	cfgs, err := prov.GetConfigs()
	if err != nil {
		t.Fatalf("GetConfigs: %v", err)
	}
	if len(cfgs) != len(schedule)+1 {
		t.Fatalf("len(cfgs) = %d, want %d", len(cfgs), len(schedule)+1)
	}

	current.ClipSweepInterval = 2 * time.Minute
	cfgs, err = prov.GetConfigs()
	if err != nil {
		t.Fatalf("GetConfigs after update: %v", err)
	}
	got := map[string]string{}
	for _, c := range cfgs {
		got[c.Task.Type()] = c.Cronspec
	}
	if got[biz.TaskSunoSweepClips] != "@every 2m0s" {
		t.Fatalf("updated cronspecs = %+v", got)
	}
}

type stubTuningSource struct {
	fn func() biz.SunoTuning
}

func (s stubTuningSource) Current(context.Context) biz.SunoTuning { return s.fn() }

func TestSunoTasksIncludesMIDIAndVoiceCreate(t *testing.T) {
	for _, task := range []string{biz.TaskSunoMIDI, biz.TaskSunoVoiceCreate, biz.TaskSunoVoiceFromAudio} {
		if !sunoTasks[task] {
			t.Errorf("sunoTasks missing %s", task)
		}
	}
}

func TestWorkerErrorHandlerDetachesCancelledContextAndHandlesSkipRetry(t *testing.T) {
	// SkipRetry triggers FinalizeExhausted with a live (non-cancelled) timeout context
	// even when the incoming task context is already cancelled.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	var (
		called      bool
		ctxErr      error
		hasDeadline bool
	)
	handler := newWorkerErrorHandler(func(ctx context.Context, _ *asynq.Task, _ error) {
		called = true
		ctxErr = ctx.Err()
		_, hasDeadline = ctx.Deadline()
	})
	handler.HandleError(cancelledCtx, asynq.NewTask(biz.TaskSunoMIDI, nil), fmt.Errorf("fatal: %w", asynq.SkipRetry))
	if !called {
		t.Fatal("FinalizeExhausted was not called on asynq.SkipRetry")
	}
	if ctxErr != nil {
		t.Fatalf("FinalizeExhausted received cancelled context: %v", ctxErr)
	}
	if !hasDeadline {
		t.Fatal("FinalizeExhausted context lacks a timeout deadline")
	}

	// Non-SkipRetry with zero retry metadata (retried=0, maxRetry=0) does not finalize.
	called = false
	handler.HandleError(context.Background(), asynq.NewTask(biz.TaskSunoMIDI, nil), errors.New("transient"))
	if called {
		t.Fatal("FinalizeExhausted called unexpectedly on non-exhausted transient error")
	}
}

// A stopping worker lets the longest submit attempt finish: one cut short
// would be put back in the queue and submitted, and charged, again.
func TestWorkerShutdownTimeoutOutlastsASubmission(t *testing.T) {
	cases := []struct {
		name    string
		set     *durationpb.Duration
		want    time.Duration
		wantErr bool
	}{
		{"left out", nil, biz.MaxSunoSubmitAttemptTimeout + 20*time.Second, false},
		{"longer", durationpb.New(300 * time.Second), 300 * time.Second, false},
		{"the old ten seconds", durationpb.New(10 * time.Second), 0, true},
		{"just short of a submission", durationpb.New(biz.MaxSunoSubmitAttemptTimeout), 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := workerShutdownTimeout(&conf.Server{Worker: &conf.Server_Worker{Enabled: true, ShutdownTimeout: tc.set}})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("shutdown timeout %v accepted; want it refused", tc.set.AsDuration())
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("workerShutdownTimeout = %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

type fakeAsynqRunner struct {
	name          string
	drainDelay    time.Duration
	stopped       atomic.Bool
	shutdownStart chan struct{}
	record        func(string)
}

func (f *fakeAsynqRunner) Start(asynq.Handler) error { return nil }

func (f *fakeAsynqRunner) Stop() {
	f.stopped.Store(true)
	f.record(f.name + ":stop")
}

func (f *fakeAsynqRunner) Shutdown() {
	f.record(f.name + ":shutdown")
	close(f.shutdownStart)
	time.Sleep(f.drainDelay)
}

type fakeAsynqScheduler struct {
	record func(string)
}

func (f *fakeAsynqScheduler) Start() error { return nil }
func (f *fakeAsynqScheduler) Shutdown()    { f.record("scheduler:shutdown") }

func TestWorkerStopStopsBothBeforeParallelShutdown(t *testing.T) {
	var (
		mu     sync.Mutex
		events []string
	)
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	drain := 120 * time.Millisecond
	fileSrv := &fakeAsynqRunner{name: "file", drainDelay: drain, shutdownStart: make(chan struct{}), record: record}
	mainSrv := &fakeAsynqRunner{name: "main", drainDelay: drain, shutdownStart: make(chan struct{}), record: record}
	w := &Worker{
		server:     mainSrv,
		fileServer: fileSrv,
		scheduler:  &fakeAsynqScheduler{record: record},
	}

	start := time.Now()
	if err := w.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	elapsed := time.Since(start)

	if !fileSrv.stopped.Load() || !mainSrv.stopped.Load() {
		t.Fatal("both servers must be stopped before draining")
	}
	// First 3 events must be scheduler shutdown followed by both non-blocking Stop() calls
	// before either Shutdown() runs.
	if len(events) != 5 {
		t.Fatalf("events = %v; want 5 events", events)
	}
	if events[0] != "scheduler:shutdown" || events[1] != "file:stop" || events[2] != "main:stop" {
		t.Fatalf("stop order = %v; want scheduler:shutdown, file:stop, main:stop before Shutdown()", events)
	}
	if elapsed >= 2*drain-20*time.Millisecond {
		t.Fatalf("Stop took %v; want parallel Shutdown (~%v) instead of serial (~%v)", elapsed, drain, 2*drain)
	}
}
