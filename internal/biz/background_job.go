package biz

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// BackgroundJob is a leased delivery. Attempts includes the current delivery.
type BackgroundJob struct {
	ID                   uuid.UUID
	Type, Token          string
	Payload              []byte
	Attempts, MaxRetries int
	Timeout              time.Duration
	Deadline             time.Time
	Finalizing           bool
}

type deliveryKey struct{}
type deliveryLease struct {
	id    uuid.UUID
	token string
}

// WithDeliveryLease lets a submission check its delivery and task fences
// together immediately before an upstream attempt.
func WithDeliveryLease(ctx context.Context, job *BackgroundJob) context.Context {
	return context.WithValue(ctx, deliveryKey{}, deliveryLease{job.ID, job.Token})
}

func DeliveryLease(ctx context.Context) (uuid.UUID, string, bool) {
	lease, ok := ctx.Value(deliveryKey{}).(deliveryLease)
	return lease.id, lease.token, ok
}

type BackgroundQueue interface {
	Schedule(context.Context, string, time.Duration) error
	Wake(string) <-chan struct{}
	Claim(context.Context, string, time.Duration) (*BackgroundJob, error)
	Renew(context.Context, *BackgroundJob, time.Duration) (bool, error)
	Retry(context.Context, *BackgroundJob, time.Duration, string) error
	Finalize(context.Context, *BackgroundJob, string) (bool, error)
	Complete(context.Context, *BackgroundJob) error
	Recover(context.Context) error
	Cancel(context.Context, uuid.UUID) error
	Track(context.Context, *BackgroundJob, context.CancelFunc) (func(), error)
}

// JobTransaction binds local writes and the first enqueue to one commit.
// Callers must only use transaction-aware repositories inside fn.
type JobTransaction interface {
	WithJobTransaction(context.Context, func(context.Context) error) error
}

func withJobTransaction(ctx context.Context, queue any, fn func(context.Context) error) error {
	if q, ok := queue.(JobTransaction); ok {
		return q.WithJobTransaction(ctx, fn)
	}
	return fn(ctx)
}
