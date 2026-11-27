package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/hibiken/asynq"
)

// Mail delivery: retried with asynq's exponential backoff, up to about a
// day in total, each attempt bounded by mailAttemptTimeout.
const (
	mailMaxRetry       = 10
	mailAttemptTimeout = time.Minute

	// Asynq's own retries, spent on what a delivery cannot get past: a
	// storage fault. What may pass is waited out by the task itself.
	sunoSubmitMaxRetry         = 3
	sunoPollMaxRetry           = 3
	sunoIngestMaxRetry         = 5
	sunoMIDIMaxRetry           = 3
	sunoVoiceBindMaxRetry      = 4
	sunoVoiceBindAttemptTime   = 6 * time.Minute
	sunoVoiceRecordingMaxRetry = 3
)

type mailQueue struct {
	client *asynq.Client
	box    *secure.Box
}

// NewMailQueue creates a biz.MailQueue on the shared Redis client (any mode).
// Messages are sealed with box (biz.NewMailBox) while they wait.
func NewMailQueue(data *Data, box *secure.Box) biz.MailQueue {
	return &mailQueue{client: asynq.NewClientFromRedisClient(data.rdb), box: box}
}

func (q *mailQueue) EnqueueEmail(ctx context.Context, e *biz.Email) error {
	payload, err := biz.SealEmail(q.box, e)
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
	// What one attempt at each kind of task may take.
	attemptTimeout struct {
		submit time.Duration
		poll   time.Duration
		ingest time.Duration
	}
}

// NewSunoClipQueue creates a biz.SunoClipQueue on the shared Redis client.
// One attempt at a task may take what the tuning says.
func NewSunoClipQueue(data *Data, tuning biz.SunoTuning) biz.SunoClipQueue {
	q := &sunoClipQueue{client: asynq.NewClientFromRedisClient(data.rdb)}
	q.attemptTimeout.submit = tuning.SubmitAttemptTimeout
	q.attemptTimeout.poll = tuning.PollAttemptTimeout
	q.attemptTimeout.ingest = tuning.IngestAttemptTimeout
	return q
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
		asynq.Timeout(q.attemptTimeout.submit),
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
		asynq.Timeout(q.attemptTimeout.poll),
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
		asynq.Timeout(q.attemptTimeout.ingest),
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

// EnqueueMIDI schedules an asynchronous MIDI transcription polling attempt.
func (q *sunoClipQueue) EnqueueMIDI(ctx context.Context, p biz.SunoMIDIPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:midi:%s:%d", p.TaskID, p.Attempt)),
		asynq.MaxRetry(sunoMIDIMaxRetry),
		asynq.Timeout(q.attemptTimeout.poll),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoMIDI, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// NewSunoVoiceQueue creates a biz.SunoVoiceQueue on the shared Redis client.
func NewSunoVoiceQueue(data *Data, tuning biz.SunoTuning) biz.SunoVoiceQueue {
	q := &sunoClipQueue{client: asynq.NewClientFromRedisClient(data.rdb)}
	q.attemptTimeout.submit = tuning.SubmitAttemptTimeout
	q.attemptTimeout.poll = tuning.PollAttemptTimeout
	q.attemptTimeout.ingest = tuning.IngestAttemptTimeout
	return q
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

// EnqueueVoiceRecording schedules an asynchronous voice recording upload and
// vocal-extraction attempt. The attempt number is part of the task ID so
// delayed retries are not blocked by asynq's task-ID retention.
func (q *sunoClipQueue) EnqueueVoiceRecording(ctx context.Context, p biz.SunoVoiceRecordingPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:voice_rec:%s:%d", p.TaskID, p.Attempt)),
		asynq.MaxRetry(sunoVoiceRecordingMaxRetry),
		asynq.Timeout(q.attemptTimeout.submit),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoVoiceRecording, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}
