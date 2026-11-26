package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/hibiken/asynq"
)

// Mail delivery: retried with asynq's exponential backoff, up to about a
// day in total, each attempt bounded by mailAttemptTimeout.
const (
	mailMaxRetry       = 10
	mailAttemptTimeout = time.Minute

	sunoSubmitMaxRetry       = 3
	sunoSubmitAttemptTimeout = 3 * time.Minute
	sunoPollMaxRetry         = 3
	sunoPollAttemptTimeout   = 30 * time.Second
	sunoIngestMaxRetry       = 5
	sunoIngestAttemptTimeout = 3 * time.Minute
	sunoVoiceBindMaxRetry    = 4
	sunoVoiceBindAttemptTime = 6 * time.Minute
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

type sunoClipQueue struct {
	client *asynq.Client
}

// NewSunoClipQueue creates a biz.SunoClipQueue on the shared Redis client.
func NewSunoClipQueue(data *Data) biz.SunoClipQueue {
	return &sunoClipQueue{client: asynq.NewClientFromRedisClient(data.rdb)}
}

func (q *sunoClipQueue) EnqueueSubmit(ctx context.Context, p biz.SunoSubmitClipPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	taskID := fmt.Sprintf("suno:submit:%s:%d", p.RequestID, p.Attempt)
	opts := []asynq.Option{
		asynq.TaskID(taskID),
		asynq.MaxRetry(sunoSubmitMaxRetry),
		asynq.Timeout(sunoSubmitAttemptTimeout),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoSubmitClip, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *sunoClipQueue) EnqueuePoll(ctx context.Context, p biz.SunoPollClipPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	taskID := fmt.Sprintf("suno:poll:%s:%d", p.ClipID, p.Attempt)
	opts := []asynq.Option{
		asynq.TaskID(taskID),
		asynq.MaxRetry(sunoPollMaxRetry),
		asynq.Timeout(sunoPollAttemptTimeout),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoPollClip, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// EnqueueMediaIngest schedules a try at ingesting a clip's media. The try is
// part of the task ID: asynq keeps the ID of a task that failed its last
// retry, so one without it would keep the clip from being ingested again.
func (q *sunoClipQueue) EnqueueMediaIngest(ctx context.Context, p biz.SunoMediaIngestPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:ingest:%s:%d", p.ClipID, p.Attempt)),
		asynq.MaxRetry(sunoIngestMaxRetry),
		asynq.Timeout(sunoIngestAttemptTimeout),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoMediaIngest, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// NewSunoVoiceQueue creates a biz.SunoVoiceQueue on the shared Redis client.
func NewSunoVoiceQueue(data *Data) biz.SunoVoiceQueue {
	return &sunoClipQueue{client: asynq.NewClientFromRedisClient(data.rdb)}
}

// EnqueueVoiceBind queues the rebuild of a voice. A rebuild of the same
// voice in the same cycle that is already queued or running makes it a
// no-op.
//
// The cycle is part of the task ID on purpose. asynq keeps the ID of a task
// that failed its last retry, so an ID without the cycle would keep the
// voice from being rebuilt again for days.
func (q *sunoClipQueue) EnqueueVoiceBind(ctx context.Context, p biz.SunoVoiceBindPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:voice_bind:%s:%d", p.VoiceID, p.DeadlineAt.Unix())),
		asynq.MaxRetry(sunoVoiceBindMaxRetry),
		asynq.Timeout(sunoVoiceBindAttemptTime),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}
