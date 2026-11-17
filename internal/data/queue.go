package data

import (
	"context"
	"encoding/json"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/hibiken/asynq"
)

// Mail delivery: retried with asynq's exponential backoff, up to about a
// day in total, each attempt bounded by mailAttemptTimeout.
const (
	mailMaxRetry       = 10
	mailAttemptTimeout = time.Minute
)

type mailQueue struct {
	client *asynq.Client
}

// NewMailQueue creates a biz.MailQueue on the shared Redis client (any mode).
func NewMailQueue(data *Data) biz.MailQueue {
	return &mailQueue{client: asynq.NewClientFromRedisClient(data.rdb)}
}

func (q *mailQueue) EnqueueEmail(ctx context.Context, e *biz.Email) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSendEmail, payload),
		asynq.MaxRetry(mailMaxRetry),
		asynq.Timeout(mailAttemptTimeout),
	)
	return err
}
