package data

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	j "github.com/flymuxdotdev/suno2api-go/internal/data/ent/backgroundjob"
	u "github.com/flymuxdotdev/suno2api-go/internal/data/ent/backgroundjobunique"

	"entgo.io/ent/dialect"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

type taskClient interface {
	EnqueueContext(context.Context, *asynq.Task, ...asynq.Option) (*asynq.TaskInfo, error)
}

type runningJob struct {
	token  string
	cancel context.CancelFunc
}

// DBQueue shares the Asynq task descriptions with the Redis transport.
// Only wakeups and cancellation callbacks are local to this process.
type DBQueue struct {
	data    *Data
	wake    map[string]chan struct{}
	mu      sync.Mutex
	running map[uuid.UUID]runningJob
}

func newDBQueue(d *Data) *DBQueue {
	return &DBQueue{
		data: d,
		wake: map[string]chan struct{}{
			"default":             make(chan struct{}, 128),
			biz.SunoFileQueueName: make(chan struct{}, 128),
		},
		running: make(map[uuid.UUID]runningJob),
	}
}

func (d *Data) Jobs() biz.BackgroundQueue {
	if d.jobs == nil {
		return nil
	}
	return d.jobs
}

func (d *Data) taskClient() taskClient {
	if d.rdb == nil {
		return d.jobs
	}
	return asynq.NewClientFromRedisClient(d.rdb)
}

func (q *DBQueue) Wake(queue string) <-chan struct{} { return q.wake[queue] }
func (q *DBQueue) Schedule(ctx context.Context, kind string, ttl time.Duration) error {
	_, err := q.EnqueueContext(ctx, asynq.NewTask(kind, nil), asynq.Unique(ttl), asynq.MaxRetry(0))
	if errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

type tuningSnapshot struct{}

func (q *sunoClipQueue) WithJobTransaction(ctx context.Context, fn func(context.Context) error) error {
	if db, ok := q.client.(*DBQueue); ok {
		ctx = context.WithValue(ctx, tuningSnapshot{}, q.currentTuning(ctx))
		return db.WithJobTransaction(ctx, fn)
	}
	return fn(ctx)
}

func (q *sunoFileQueue) WithJobTransaction(ctx context.Context, fn func(context.Context) error) error {
	if db, ok := q.client.(*DBQueue); ok {
		return db.WithJobTransaction(ctx, fn)
	}
	return fn(ctx)
}

func (q *DBQueue) WithJobTransaction(ctx context.Context, fn func(context.Context) error) error {
	if ent.TxFromContext(ctx) != nil {
		return fn(ctx)
	}
	return withTx(ctx, q.data.db, func(tx *ent.Tx) error { return fn(ent.NewTxContext(ctx, tx)) })
}

func (d *Data) jobClient(ctx context.Context) *ent.Client {
	if tx := ent.TxFromContext(ctx); tx != nil {
		return tx.Client()
	}
	return d.db
}

// Both transports consume the same typed options, including live tuning.
func (q *DBQueue) EnqueueContext(ctx context.Context, t *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error) {
	now := time.Now()
	id := uuid.Must(uuid.NewV7())
	queue, key := "default", ""
	run := now
	timeout := 30 * time.Minute
	retries := 25
	var unique time.Duration
	var deadline *int64
	for _, o := range opts {
		switch o.Type() {
		case asynq.QueueOpt:
			queue = o.Value().(string)
		case asynq.TaskIDOpt:
			key = o.Value().(string)
		case asynq.MaxRetryOpt:
			retries = o.Value().(int)
		case asynq.TimeoutOpt:
			timeout = o.Value().(time.Duration)
		case asynq.ProcessInOpt:
			run = now.Add(o.Value().(time.Duration))
		case asynq.ProcessAtOpt:
			run = o.Value().(time.Time)
		case asynq.UniqueOpt:
			unique = o.Value().(time.Duration)
		case asynq.DeadlineOpt:
			v := o.Value().(time.Time).UnixMilli()
			deadline = &v
		default:
			return nil, fmt.Errorf("unsupported job option %v", o.Type())
		}
	}
	if q.wake[queue] == nil {
		return nil, fmt.Errorf("unknown job queue %q", queue)
	}
	payload := t.Payload()
	if payload == nil {
		payload = []byte{}
	}
	firstDelivery := ent.TxFromContext(ctx) != nil
	err := q.WithJobTransaction(ctx, func(ctx context.Context) error {
		tx := ent.TxFromContext(ctx)
		b := tx.BackgroundJob.Create().
			SetID(id).
			SetType(t.Type()).
			SetQueue(queue).
			SetStatus(j.StatusPending).
			SetPayload(payload).
			SetRunAt(run.UnixMilli()).
			SetTimeoutMs(timeout.Milliseconds()).
			SetMaxRetries(retries).
			SetNillableDeadlineAt(deadline).
			SetCreatedAt(now.UnixMilli()).
			SetUpdatedAt(now.UnixMilli())
		if key != "" {
			b.SetTaskKey(key)
		}
		if unique > 0 {
			k := fmt.Sprintf("%s:%s:%x", queue, t.Type(), sha256.Sum256(payload))
			until := now.Add(unique).UnixMilli()
			if _, err := tx.BackgroundJobUnique.Delete().Where(u.ID(k), u.UntilMsLTE(now.UnixMilli())).Exec(ctx); err != nil {
				return err
			}
			err := tx.BackgroundJobUnique.Create().SetID(k).SetOwnerJobID(id).SetUntilMs(until).Exec(ctx)
			if ent.IsConstraintError(err) {
				return asynq.ErrDuplicateTask
			}
			if err != nil {
				return err
			}
			b.SetUniqueKey(k).SetUniqueUntil(until)
		}
		if err := b.Exec(ctx); err != nil {
			// A first delivery is part of a larger transaction. Propagate a
			// collision so its newly created business row cannot be orphaned.
			if key != "" && ent.IsConstraintError(err) && !firstDelivery {
				return asynq.ErrTaskIDConflict
			}
			return err
		}
		tx.OnCommit(func(next ent.Committer) ent.Committer {
			return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
				if err := next.Commit(ctx, tx); err != nil {
					return err
				}
				select {
				case q.wake[queue] <- struct{}{}:
				default:
				}
				return nil
			})
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &asynq.TaskInfo{ID: id.String(), Queue: queue, Type: t.Type()}, nil
}

// Claim one item per free execution slot. Empty polls avoid SQLite write locks.
// QueryRow.Scan closes each cursor before the next statement.
func (q *DBQueue) Claim(ctx context.Context, queue string, lease time.Duration) (*biz.BackgroundJob, error) {
	now := time.Now()
	const pick = `SELECT id FROM background_jobs
 WHERE queue=$1 AND status IN ('pending','retry','finalizing')
 AND run_at<=$2 AND lease_until=0 AND cancel_requested=false
 ORDER BY run_at,id LIMIT 1`
	var id uuid.UUID
	query := pick
	if q.data.dialect == dialect.Postgres {
		query += " FOR UPDATE SKIP LOCKED"
	} else {
		err := q.data.sqlDB.QueryRowContext(ctx, pick, queue, now.UnixMilli()).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	tx, err := q.data.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, query, queue, now.UnixMilli()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now = time.Now()
	job := &biz.BackgroundJob{ID: id, Token: uuid.NewString()}
	var status string
	var timeout int64
	var deadline sql.NullInt64
	err = tx.QueryRowContext(ctx, `UPDATE background_jobs SET lease_token=$1,lease_until=$2,updated_at=$3,
 attempts=attempts+CASE WHEN status='finalizing' THEN 0 ELSE 1 END,
 status=CASE WHEN status='finalizing' THEN status ELSE 'running' END
 WHERE id=$4 AND lease_until=0 AND status IN ('pending','retry','finalizing') AND cancel_requested=false
 RETURNING type,payload,attempts,max_retries,timeout_ms,deadline_at,status`, job.Token, now.Add(lease).UnixMilli(), now.UnixMilli(), id).Scan(&job.Type, &job.Payload, &job.Attempts, &job.MaxRetries, &timeout, &deadline, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job.Finalizing = status == "finalizing"
	job.Timeout = time.Duration(timeout) * time.Millisecond
	if deadline.Valid {
		job.Deadline = time.UnixMilli(deadline.Int64)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

func (q *DBQueue) owned(job *biz.BackgroundJob) *ent.BackgroundJobUpdate {
	return q.data.db.BackgroundJob.Update().Where(j.ID(job.ID), j.LeaseToken(job.Token), j.StatusIn(j.StatusRunning, j.StatusFinalizing), j.LeaseUntilGT(time.Now().UnixMilli())).
		SetUpdatedAt(time.Now().UnixMilli())
}

func (q *DBQueue) Renew(ctx context.Context, job *biz.BackgroundJob, ttl time.Duration) (bool, error) {
	n, err := q.owned(job).SetLeaseUntil(time.Now().Add(ttl).UnixMilli()).Save(ctx)
	return n == 1, err
}

func (q *DBQueue) Retry(ctx context.Context, job *biz.BackgroundJob, delay time.Duration, reason string) error {
	return q.owned(job).Where(j.StatusEQ(j.StatusRunning)).
		SetStatus(j.StatusRetry).
		SetLastError(reason).
		SetRunAt(time.Now().Add(delay).UnixMilli()).
		SetLeaseUntil(0).
		SetLeaseToken("").Exec(ctx)
}

func (q *DBQueue) Finalize(ctx context.Context, job *biz.BackgroundJob, reason string) (bool, error) {
	n, err := q.owned(job).Where(j.StatusEQ(j.StatusRunning)).SetLastError(reason).SetStatus(j.StatusFinalizing).Save(ctx)
	return n == 1, err
}

func (q *DBQueue) Complete(ctx context.Context, job *biz.BackgroundJob) error {
	if job.Finalizing {
		update := q.owned(job).Where(j.StatusEQ(j.StatusFinalizing)).
			SetStatus(j.StatusArchived).
			SetPayload([]byte{}).
			SetLeaseUntil(0).
			SetLeaseToken("")
		if job.Type == biz.TaskSunoExportWAV || job.Type == biz.TaskSunoExportMP3 {
			update.ClearTaskKey()
		}
		return update.Exec(ctx)
	}
	_, err := q.data.db.BackgroundJob.Delete().Where(j.ID(job.ID), j.LeaseToken(job.Token), j.StatusEQ(j.StatusRunning), j.LeaseUntilGT(time.Now().UnixMilli())).Exec(ctx)
	return err
}

func (q *DBQueue) Recover(ctx context.Context) error {
	now := time.Now()
	_, err := q.data.sqlDB.ExecContext(ctx, `UPDATE background_jobs SET
 status=CASE WHEN status='finalizing' OR attempts>max_retries THEN 'finalizing' ELSE 'retry' END,
 run_at=$1,updated_at=$1,lease_token='',lease_until=0,last_error='lease expired'
 WHERE status IN ('running','finalizing') AND lease_until>0 AND lease_until<=$1`, now.UnixMilli())
	if err != nil {
		return err
	}
	_, err = q.data.db.BackgroundJobUnique.Delete().Where(u.UntilMsLTE(now.UnixMilli())).Exec(ctx)
	if err != nil {
		return err
	}
	_, err = q.data.db.BackgroundJob.Delete().Where(j.StatusIn(j.StatusArchived, j.StatusCancelled), j.UpdatedAtLT(now.Add(-90*24*time.Hour).UnixMilli())).Exec(ctx)
	return err
}

func (q *DBQueue) Track(ctx context.Context, job *biz.BackgroundJob, cancel context.CancelFunc) (func(), error) {
	q.mu.Lock()
	q.running[job.ID] = runningJob{job.Token, cancel}
	q.mu.Unlock()
	remove := func() {
		q.mu.Lock()
		if q.running[job.ID].token == job.Token {
			delete(q.running, job.ID)
		}
		q.mu.Unlock()
	}
	ok, err := q.data.db.BackgroundJob.Query().Where(j.ID(job.ID), j.LeaseToken(job.Token), j.CancelRequested(false), j.LeaseUntilGT(time.Now().UnixMilli())).Exist(ctx)
	if err != nil || !ok {
		remove()
		cancel()
		if err == nil {
			err = context.Canceled
		}
		return nil, err
	}
	return remove, nil
}

func (q *DBQueue) Cancel(ctx context.Context, id uuid.UUID) error {
	n, err := q.data.db.BackgroundJob.Update().Where(j.ID(id), j.StatusIn(j.StatusRunning, j.StatusPending, j.StatusRetry)).
		SetStatus(j.StatusCancelled).
		SetCancelRequested(true).
		SetPayload([]byte{}).
		ClearTaskKey().
		SetLeaseUntil(0).
		SetLeaseToken("").
		SetUpdatedAt(time.Now().UnixMilli()).Save(ctx)
	if err != nil || n == 0 {
		return err
	}
	q.mu.Lock()
	run := q.running[id]
	q.mu.Unlock()
	if run.cancel != nil {
		run.cancel()
	}
	return nil
}
