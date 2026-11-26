package server

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

const defaultWorkerConcurrency = 10

// sunoTasks are retried on the short, capped backoff below: their work is
// waiting on them.
var sunoTasks = map[string]bool{
	biz.TaskSunoSubmitClip:   true,
	biz.TaskSunoPollClip:     true,
	biz.TaskSunoMediaIngest:  true,
	biz.TaskSunoVoiceBind:    true,
	biz.TaskSunoSweepClips:   true,
	biz.TaskSunoMaintainPool: true,
}

// Scheduled tasks. Unique keeps one enqueue per period even when several
// instances run a scheduler; the TTL is a bit under the period.
var schedule = []struct {
	cron   string
	task   string
	unique time.Duration
}{
	{"17 3 * * *", biz.TaskPruneSessionIndexes, 23 * time.Hour},
	{"* * * * *", biz.TaskSweepExpiredProxies, 50 * time.Second},
	{"41 3 * * *", biz.TaskSunoPruneVoiceRecordings, 23 * time.Hour},
	{"*/5 * * * *", biz.TaskSunoMaintainPool, 4*time.Minute + 50*time.Second},
	{"* * * * *", biz.TaskSunoSweepClips, 50 * time.Second},
}

// Worker runs background tasks and the scheduler that enqueues periodic
// ones. It is a Kratos server, so the app starts and stops it with the rest.
type Worker struct {
	server    *asynq.Server
	scheduler *asynq.Scheduler
	mux       *asynq.ServeMux
}

// NewWorker returns nil when server.worker.enabled is false.
func NewWorker(c *conf.Server, rdb redis.UniversalClient, tasks *service.TaskService) (*Worker, error) {
	if !c.GetWorker().GetEnabled() {
		return nil, nil
	}
	concurrency := int(c.GetWorker().GetConcurrency())
	if concurrency <= 0 {
		concurrency = defaultWorkerConcurrency
	}
	logger := asynqLogger{}
	w := &Worker{
		server: asynq.NewServerFromRedisClient(rdb, asynq.Config{
			Concurrency:     concurrency,
			Logger:          logger,
			ShutdownTimeout: 10 * time.Second,
			RetryDelayFunc: func(n int, err error, t *asynq.Task) time.Duration {
				if t != nil && sunoTasks[t.Type()] {
					base := time.Duration(1<<min(n, 5)) * 5 * time.Second
					if base > 2*time.Minute {
						base = 2 * time.Minute
					}
					jitter := time.Duration((rand.Float64()*0.3 - 0.15) * float64(base))
					return base + jitter
				}
				return asynq.DefaultRetryDelayFunc(n, err, t)
			},
			ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, t *asynq.Task, err error) {
				retried, _ := asynq.GetRetryCount(ctx)
				maxRetry, _ := asynq.GetMaxRetry(ctx)
				log.Warn("background task failed", "type", t.Type(), "retried", retried, "max_retry", maxRetry, "err", err)
				if maxRetry > 0 && retried >= maxRetry {
					tasks.FinalizeExhausted(ctx, t, err)
				}
			}),
		}),
		scheduler: asynq.NewSchedulerFromRedisClient(rdb, &asynq.SchedulerOpts{Logger: logger, Location: time.Local}),
		mux:       asynq.NewServeMux(),
	}
	tasks.Register(w.mux)
	for _, s := range schedule {
		if _, err := w.scheduler.Register(s.cron, asynq.NewTask(s.task, nil), asynq.Unique(s.unique)); err != nil {
			return nil, fmt.Errorf("worker: schedule %s: %w", s.task, err)
		}
	}
	return w, nil
}

// Start implements transport.Server.
func (w *Worker) Start(context.Context) error {
	if err := w.server.Start(w.mux); err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	if err := w.scheduler.Start(); err != nil {
		w.server.Shutdown()
		return fmt.Errorf("worker scheduler: %w", err)
	}
	log.Info("[worker] started")
	return nil
}

// Stop implements transport.Server: in-flight tasks get the shutdown
// timeout to finish; unfinished ones go back to the queue.
func (w *Worker) Stop(context.Context) error {
	w.scheduler.Shutdown()
	w.server.Shutdown()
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
