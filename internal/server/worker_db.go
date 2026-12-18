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

	"github.com/hibiken/asynq"
	"github.com/robfig/cron/v3"
)

const jobLease = time.Minute

type dbWorker struct {
	jobs               biz.BackgroundQueue
	handler            asynq.Handler
	finalize           func(context.Context, *asynq.Task, error)
	tuning             biz.SunoTuningSource
	pools              map[string]int
	cron               *cron.Cron
	entries            map[scheduledTask]cron.EntryID
	stopPolling, abort context.CancelFunc
	polling, work      context.Context
	wg                 sync.WaitGroup
}

func newDBWorker(c *conf.Server, jobs biz.BackgroundQueue, tasks *service.TaskService, tuning biz.SunoTuningSource, n int, timeout time.Duration) (*Worker, error) {
	if jobs == nil {
		return nil, errors.New("worker: missing database queue")
	}
	files := int(c.GetWorker().GetFileConcurrency())
	if files <= 0 {
		files = defaultFileWorkerConcurrency
	}
	mux := asynq.NewServeMux()
	tasks.Register(mux)
	w := &dbWorker{
		jobs: jobs, handler: mux, finalize: tasks.FinalizeExhausted, tuning: tuning,
		pools:   map[string]int{"default": n, biz.SunoFileQueueName: files},
		cron:    cron.New(cron.WithLocation(time.UTC)),
		entries: make(map[scheduledTask]cron.EntryID),
	}
	return &Worker{local: w, mux: mux, shutdownTimeout: timeout}, nil
}

// Keep unchanged @every entries so a tuning refresh never postpones them.
func (w *dbWorker) syncSchedules() error {
	ctx, cancel := context.WithTimeout(w.polling, workerScheduleSyncTimeout)
	defer cancel()
	tuning := biz.DefaultSunoTuning()
	if w.tuning != nil {
		tuning = w.tuning.Current(ctx)
	}
	desired := map[scheduledTask]bool{}
	for _, s := range allSchedules(tuning) {
		desired[s] = true
		if _, ok := w.entries[s]; ok {
			continue
		}
		id, err := w.cron.AddFunc(s.cron, func() {
			ctx, cancel := context.WithTimeout(w.polling, workerScheduleSyncTimeout)
			defer cancel()
			if err := w.jobs.Schedule(ctx, s.task, s.unique); err != nil && w.polling.Err() == nil {
				slog.Error("schedule job", "type", s.task, "err", err)
			}
		})
		if err != nil {
			return err
		}
		w.entries[s] = id
	}
	for s, id := range w.entries {
		if !desired[s] {
			w.cron.Remove(id)
			delete(w.entries, s)
		}
	}
	return nil
}

func (w *dbWorker) start() error {
	w.polling, w.stopPolling = context.WithCancel(context.Background())
	w.work, w.abort = context.WithCancel(context.Background())
	if err := w.syncSchedules(); err != nil {
		w.stopPolling()
		w.abort()
		return err
	}
	w.cron.Start()
	w.wg.Go(func() {
		syncTick := time.NewTicker(workerScheduleSyncEvery)
		defer syncTick.Stop()
		recovery := time.NewTicker(jobLease / 4)
		defer recovery.Stop()
		for {
			if err := w.jobs.Recover(w.polling); err != nil && w.polling.Err() == nil {
				slog.Error("job recovery", "err", err)
			}
			select {
			case <-w.polling.Done():
				return
			case <-syncTick.C:
				if err := w.syncSchedules(); err != nil {
					slog.Error("sync schedules", "err", err)
				}
			case <-recovery.C:
			}
		}
	})
	for queue, n := range w.pools {
		for range n {
			w.wg.Go(func() { w.poll(queue) })
		}
	}
	return nil
}

func (w *dbWorker) stop(timeout time.Duration) error {
	w.stopPolling()
	defer w.abort()
	stopped := w.cron.Stop()
	done := make(chan struct{})
	go func() { <-stopped.Done(); w.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("database worker drain exceeded %s", timeout)
	}
}

func (w *dbWorker) poll(queue string) {
	delay := 100 * time.Millisecond
	for w.polling.Err() == nil {
		job, err := w.jobs.Claim(w.polling, queue, jobLease)
		if err == nil && job != nil {
			if err = w.execute(job); err != nil {
				slog.Warn("job settlement failed", "job", job.ID, "err", err)
			}
			delay = 100 * time.Millisecond
			continue
		}
		if err != nil && w.polling.Err() == nil {
			slog.Error("claim job", "err", err)
		}
		select {
		case <-w.polling.Done():
			return
		case <-w.jobs.Wake(queue):
			delay = 100 * time.Millisecond
		case <-time.After(delay + rand.N(delay/4)):
			delay = min(delay*2, 1600*time.Millisecond)
		}
	}
}

func (w *dbWorker) heartbeat(ctx context.Context, j *biz.BackgroundJob, cancel context.CancelFunc) {
	tick := time.NewTicker(jobLease / 4)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			rctx, stop := context.WithTimeout(ctx, jobLease/4)
			ok, err := w.jobs.Renew(rctx, j, jobLease)
			stop()
			if err != nil || !ok {
				cancel()
				return
			}
		}
	}
}

// Persist only bounded categories. Handler errors can contain signed URLs,
// credentials and arbitrary upstream response bodies.
func jobFailure(err error) string {
	switch {
	case errors.Is(err, asynq.SkipRetry):
		return "skip retry"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "handler failed"
	}
}

func (w *dbWorker) execute(j *biz.BackgroundJob) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("job panicked, leaving lease for recovery")
		}
	}()
	ctx, cancel := context.WithCancel(w.work)
	defer cancel()
	remove, err := w.jobs.Track(ctx, j, cancel)
	if err != nil {
		return err
	}
	defer remove()
	done := make(chan struct{})
	go func(ctx context.Context) { defer close(done); w.heartbeat(ctx, j, cancel) }(ctx)
	defer func() { cancel(); <-done }()
	ctx = service.WithTaskRetries(biz.WithDeliveryLease(ctx, j), j.Attempts-1, j.MaxRetries)
	t := asynq.NewTask(j.Type, j.Payload)
	cause := errors.New("worker lease expired")
	if !j.Finalizing {
		deadline := time.Now().Add(j.Timeout)
		if !j.Deadline.IsZero() && j.Deadline.Before(deadline) {
			deadline = j.Deadline
		}
		hctx, stop := context.WithDeadline(ctx, deadline)
		defer stop()
		cause = hctx.Err()
		if cause == nil {
			cause = w.handler.ProcessTask(hctx, t)
		}
		stop()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cause == nil {
			return w.jobs.Complete(ctx, j)
		}
		if !errors.Is(cause, asynq.SkipRetry) && j.Attempts <= j.MaxRetries && (j.Deadline.IsZero() || time.Now().Before(j.Deadline)) {
			return w.jobs.Retry(ctx, j, retryDelay(j.Attempts-1, cause, t), jobFailure(cause))
		}
		ok, err := w.jobs.Finalize(ctx, j, jobFailure(cause))
		if err != nil || !ok {
			return err
		}
		j.Finalizing = true
	}
	fctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	if j.MaxRetries > 0 || errors.Is(cause, asynq.SkipRetry) {
		w.finalize(fctx, t, cause)
	}
	if fctx.Err() != nil {
		return fctx.Err()
	}
	return w.jobs.Complete(ctx, j)
}
