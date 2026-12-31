package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

const (
	defaultWorkerConcurrency = 10
	// defaultFileWorkerConcurrency is how many file tasks (link downloads)
	// run at once, on workers of their own.
	defaultFileWorkerConcurrency = 4
	// defaultWorkerShutdownTimeout lets the longest submit attempt finish,
	// with a margin for writing what Suno answered.
	defaultWorkerShutdownTimeout = biz.MaxSunoSubmitAttemptTimeout + 20*time.Second
	workerScheduleSyncTimeout    = 5 * time.Second
	workerScheduleSyncEvery      = 30 * time.Second
)

// sunoTasks are retried on the short, capped backoff below: their work is
// waiting on them.
var sunoTasks = map[string]bool{
	biz.TaskSunoSubmitClip:        true,
	biz.TaskSunoPollClip:          true,
	biz.TaskSunoMediaIngest:       true,
	biz.TaskSunoMIDI:              true,
	biz.TaskSunoExportWAV:         true,
	biz.TaskSunoExportMP3:         true,
	biz.TaskSunoCompatLyrics:      true,
	biz.TaskSunoMIDIUpload:        true,
	biz.TaskSunoVoiceCreate:       true,
	biz.TaskSunoVoiceFromAudio:    true,
	biz.TaskSunoVoiceBind:         true,
	biz.TaskSunoVoiceAccountCheck: true,
	biz.TaskSunoVoiceDormantSweep: true,
	biz.TaskSunoSweepClips:        true,
	biz.TaskAceSubmitClip:         true,
	biz.TaskAcePollClip:           true,
	biz.TaskAceMediaIngest:        true,
	biz.TaskAceSweepClips:         true,
	biz.TaskAceKeepaliveAccounts:  true,
	biz.TaskAcePollUpload:         true,
	biz.TaskAcePollStems:          true,
	biz.TaskAcePollTranscribe:     true,
	biz.TaskAceExportMIDI:         true,
}

var wavExportRetryBackoff = []time.Duration{
	4 * time.Second,
	6 * time.Second,
	8 * time.Second,
	10 * time.Second,
	15 * time.Second,
	20 * time.Second,
}

// scheduledTask is one task the scheduler enqueues on its own. Unique keeps
// one enqueue per period even when several instances run a scheduler; the
// TTL is a bit under the period.
type scheduledTask struct {
	cron   string
	task   string
	unique time.Duration
}

// schedule are the tasks run at times of their own, the same wherever.
var schedule = []scheduledTask{
	{"17 3 * * *", biz.TaskPruneSessionIndexes, 23 * time.Hour},
	{"* * * * *", biz.TaskSweepExpiredProxies, 50 * time.Second},
	{"41 3 * * *", biz.TaskSunoPruneVoiceRecordings, 23 * time.Hour},
	{"*/10 * * * *", biz.TaskSunoFilePurge, 10*time.Minute - scheduleUniqueSlack},
	{"*/5 * * * *", biz.TaskAceSweepClips, 5*time.Minute - scheduleUniqueSlack},
	{"23 4 * * *", biz.TaskAceKeepaliveAccounts, 23 * time.Hour},
}

// fileTasks run on biz.SunoFileQueueName and retry within seconds: a link
// may expire soon, and a download gives up at its own deadline.
var fileTasks = map[string]bool{
	biz.TaskSunoFileFetch: true,
}

// fileRetryDelay is 5s, 10s, 20s, then 30s.
func fileRetryDelay(n int) time.Duration {
	d := 5 * time.Second << min(max(n-1, 0), 3)
	return min(d, 30*time.Second)
}

// scheduleUniqueSlack is how much shorter than a period a run is kept
// unique for, so that the next period's run is not taken for a repeat.
const scheduleUniqueSlack = 10 * time.Second

// sunoSchedules is the local stale-clip sweep job, at the period the tuning
// gives it. It only touches local storage and never polls Suno upstream.
func sunoSchedules(t biz.SunoTuning) []scheduledTask {
	d := biz.DefaultSunoTuning()
	if t.ClipSweepInterval <= 0 {
		t.ClipSweepInterval = d.ClipSweepInterval
	}
	out := []scheduledTask{
		{"@every " + t.ClipSweepInterval.String(), biz.TaskSunoSweepClips, t.ClipSweepInterval - scheduleUniqueSlack},
	}
	// The dormant voice sweep is off unless an operator sets its period;
	// voice slots are otherwise freed only when an account runs short.
	if t.VoiceDormantSweepInterval > 0 {
		out = append(out, scheduledTask{"@every " + t.VoiceDormantSweepInterval.String(), biz.TaskSunoVoiceDormantSweep, t.VoiceDormantSweepInterval - scheduleUniqueSlack})
	}
	return out
}

// allSchedules are the tasks this worker runs on its own.
func allSchedules(t biz.SunoTuning) []scheduledTask {
	all := make([]scheduledTask, 0, len(schedule)+2)
	all = append(all, schedule...)
	return append(all, sunoSchedules(t)...)
}

type tuningScheduleProvider struct {
	tuning biz.SunoTuningSource
}

func (p tuningScheduleProvider) GetConfigs() ([]*asynq.PeriodicTaskConfig, error) {
	ctx, cancel := context.WithTimeout(context.Background(), workerScheduleSyncTimeout)
	defer cancel()
	t := biz.DefaultSunoTuning()
	if p.tuning != nil {
		t = p.tuning.Current(ctx)
	}
	schedules := allSchedules(t)
	configs := make([]*asynq.PeriodicTaskConfig, 0, len(schedules))
	for _, s := range schedules {
		configs = append(configs, &asynq.PeriodicTaskConfig{
			Cronspec: s.cron,
			Task:     asynq.NewTask(s.task, nil),
			Opts:     []asynq.Option{asynq.Unique(s.unique), asynq.MaxRetry(0)},
		})
	}
	return configs, nil
}

type asynqRunner interface {
	Start(asynq.Handler) error
	Stop()
	Shutdown()
}

type asynqScheduler interface {
	Start() error
	Shutdown()
}

// Worker runs background tasks and the periodic task manager that enqueues
// scheduled jobs. It is a Kratos server, so the app starts and stops it with
// the rest.
type Worker struct {
	local  *dbWorker
	server asynqRunner
	// fileServer serves biz.SunoFileQueueName alone, so file tasks never
	// wait for a free worker behind long Suno submissions.
	fileServer      asynqRunner
	scheduler       asynqScheduler
	mux             *asynq.ServeMux
	shutdownTimeout time.Duration
}

// ShutdownTimeout is how long Stop lets in-flight tasks finish.
func (w *Worker) ShutdownTimeout() time.Duration {
	return w.shutdownTimeout
}

// workerShutdownTimeout reads server.worker.shutdown_timeout. A worker that
// stopped sooner than a submit attempt may take would put the submission
// back in the queue while Suno is still making it, and another replica
// would submit (and charge) it again.
func workerShutdownTimeout(c *conf.Server) (time.Duration, error) {
	d := defaultWorkerShutdownTimeout
	if v := c.GetWorker().GetShutdownTimeout(); v != nil {
		d = v.AsDuration()
	}
	if d < defaultWorkerShutdownTimeout {
		return 0, fmt.Errorf("server.worker.shutdown_timeout: %s is shorter than the %s a submission may need to finish", d, defaultWorkerShutdownTimeout)
	}
	return d, nil
}

// NewWorker returns nil when server.worker.enabled is false.
func NewWorker(c *conf.Server, rdb redis.UniversalClient, jobs biz.BackgroundQueue, tasks *service.TaskService, tuning biz.SunoTuningSource) (*Worker, error) {
	if !c.GetWorker().GetEnabled() {
		if jobs != nil {
			log.Warn("Database worker disabled. Jobs will be stored until a worker starts.")
		}
		return nil, nil
	}
	shutdownTimeout, err := workerShutdownTimeout(c)
	if err != nil {
		return nil, err
	}
	concurrency := int(c.GetWorker().GetConcurrency())
	if concurrency <= 0 {
		concurrency = defaultWorkerConcurrency
	}
	if rdb == nil {
		return newDBWorker(c, jobs, tasks, tuning, concurrency, shutdownTimeout)
	}
	logger := asynqLogger{}
	mgr, err := asynq.NewPeriodicTaskManager(asynq.PeriodicTaskManagerOpts{
		RedisUniversalClient:       rdb,
		PeriodicTaskConfigProvider: tuningScheduleProvider{tuning: tuning},
		SchedulerOpts:              &asynq.SchedulerOpts{Logger: logger, Location: time.UTC},
		SyncInterval:               workerScheduleSyncEvery,
	})
	if err != nil {
		return nil, fmt.Errorf("worker scheduler: %w", err)
	}
	errorHandler := newWorkerErrorHandler(tasks.FinalizeExhausted)
	fileConcurrency := int(c.GetWorker().GetFileConcurrency())
	if fileConcurrency <= 0 {
		fileConcurrency = defaultFileWorkerConcurrency
	}
	w := &Worker{
		server: asynq.NewServerFromRedisClient(rdb, asynq.Config{
			Concurrency:     concurrency,
			Logger:          logger,
			ShutdownTimeout: shutdownTimeout,
			RetryDelayFunc:  retryDelay,
			ErrorHandler:    errorHandler,
		}),
		fileServer: asynq.NewServerFromRedisClient(rdb, asynq.Config{
			Concurrency:     fileConcurrency,
			Queues:          map[string]int{biz.SunoFileQueueName: 1},
			Logger:          logger,
			ShutdownTimeout: shutdownTimeout,
			RetryDelayFunc:  retryDelay,
			ErrorHandler:    errorHandler,
		}),
		scheduler:       mgr,
		mux:             asynq.NewServeMux(),
		shutdownTimeout: shutdownTimeout,
	}
	tasks.Register(w.mux)
	return w, nil
}

func retryDelay(n int, err error, t *asynq.Task) time.Duration {
	if t != nil && fileTasks[t.Type()] {
		return fileRetryDelay(n)
	}
	if t != nil && (t.Type() == biz.TaskSunoExportWAV || t.Type() == biz.TaskSunoExportMP3) {
		idx := n - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(wavExportRetryBackoff) {
			idx = len(wavExportRetryBackoff) - 1
		}
		return wavExportRetryBackoff[idx]
	}
	if t != nil && sunoTasks[t.Type()] {
		base := time.Duration(1<<min(n, 5)) * 5 * time.Second
		if base > 2*time.Minute {
			base = 2 * time.Minute
		}
		jitter := time.Duration((rand.Float64()*0.3 - 0.15) * float64(base))
		return base + jitter
	}
	return asynq.DefaultRetryDelayFunc(n, err, t)
}

func newWorkerErrorHandler(finalize func(context.Context, *asynq.Task, error)) asynq.ErrorHandlerFunc {
	return func(ctx context.Context, t *asynq.Task, err error) {
		retried, maxRetry := service.TaskRetries(ctx)
		log.Warn("background task failed", "type", t.Type(), "retried", retried, "max_retry", maxRetry, "err", err)
		if (maxRetry > 0 && retried >= maxRetry) || errors.Is(err, asynq.SkipRetry) {
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			finalize(fctx, t, err)
		}
	}
}

// Start implements transport.Server.
func (w *Worker) Start(context.Context) error {
	if w.local != nil {
		return w.local.start()
	}
	if err := w.server.Start(w.mux); err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	if err := w.fileServer.Start(w.mux); err != nil {
		w.server.Shutdown()
		return fmt.Errorf("file worker: %w", err)
	}
	if err := w.scheduler.Start(); err != nil {
		w.server.Shutdown()
		w.fileServer.Shutdown()
		return fmt.Errorf("worker scheduler: %w", err)
	}
	log.Info("[worker] started")
	return nil
}

// Stop implements transport.Server: stop pulling new work from both queues
// immediately, then drain in-flight tasks concurrently so total graceful
// shutdown stays bounded by one shutdownTimeout rather than summing both.
func (w *Worker) Stop(context.Context) error {
	if w.local != nil {
		return w.local.stop(w.shutdownTimeout)
	}
	w.scheduler.Shutdown()
	w.fileServer.Stop()
	w.server.Stop()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		w.fileServer.Shutdown()
	}()
	go func() {
		defer wg.Done()
		w.server.Shutdown()
	}()
	wg.Wait()
	log.Info("[worker] stopped")
	return nil
}

// asynqLogger routes asynq's logs to the service logger.
type asynqLogger struct{}

func (asynqLogger) Debug(args ...any) {}
func (asynqLogger) Info(args ...any)  { slog.Info(fmt.Sprint(args...), "component", "asynq") }
func (asynqLogger) Warn(args ...any)  { slog.Warn(fmt.Sprint(args...), "component", "asynq") }
func (asynqLogger) Error(args ...any) { slog.Error(fmt.Sprint(args...), "component", "asynq") }
func (asynqLogger) Fatal(args ...any) { slog.Error(fmt.Sprint(args...), "component", "asynq") }
