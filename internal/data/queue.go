package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// Mail delivery: retried with asynq's exponential backoff, up to about a
// day in total, each attempt bounded by mailAttemptTimeout.
const (
	mailMaxRetry       = 10
	mailAttemptTimeout = time.Minute

	// Asynq's own retries, spent on what a delivery cannot get past: a
	// storage fault. What may pass is waited out by the task itself.
	sunoSubmitMaxRetry          = 3
	sunoPollMaxRetry            = 3
	sunoIngestMaxRetry          = 5
	sunoMIDIMaxRetry            = 3
	sunoExportWAVMaxRetry       = 8
	sunoExportWAVAttemptTime    = 90 * time.Second
	sunoExportMP3MaxRetry       = 6
	sunoExportMP3AttemptTime    = 90 * time.Second
	sunoTaskReclaimLockTTL      = 10 * time.Second
	sunoCompatLyricsMaxRetry    = 4
	sunoCompatLyricsAttemptTime = 90 * time.Second
	sunoVoiceBindMaxRetry       = 4
	sunoVoiceBindAttemptTime    = 6 * time.Minute
	// A look at an account's voices reads Postgres, and asks Suno once per
	// persona only after the account's session was replaced.
	sunoVoiceAccountCheckMaxRetry    = 5
	sunoVoiceAccountCheckAttemptTime = 2 * time.Minute
	sunoVoiceRecordingMaxRetry       = 3
)

type mailQueue struct {
	client taskClient
	box    *secure.Box
}

// NewMailQueue creates a biz.MailQueue using the configured queue.
// Messages are sealed with box (biz.NewMailBox) while they wait.
func NewMailQueue(data *Data, box *secure.Box) biz.MailQueue {
	return &mailQueue{client: data.taskClient(), box: box}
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
	client    taskClient
	inspector *asynq.Inspector
	rdb       redis.UniversalClient
	tuning    biz.SunoTuningSource
}

func (q *sunoClipQueue) currentTuning(ctx context.Context) biz.SunoTuning {
	if snapshot, ok := ctx.Value(tuningSnapshot{}).(biz.SunoTuning); ok {
		return snapshot
	}
	if q.tuning != nil {
		return q.tuning.Current(ctx)
	}
	return biz.DefaultSunoTuning()
}

// NewSunoClipQueue creates a biz.SunoClipQueue using the configured queue.
// One attempt at a task may take what the live tuning says.
func NewSunoClipQueue(data *Data, tuning biz.SunoTuningSource) biz.SunoClipQueue {
	if data.rdb == nil {
		return &sunoClipQueue{client: data.jobs, tuning: tuning}
	}
	return &sunoClipQueue{
		client:    data.taskClient(),
		inspector: asynq.NewInspectorFromRedisClient(data.rdb),
		rdb:       data.rdb,
		tuning:    tuning,
	}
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
		asynq.Timeout(q.currentTuning(ctx).SubmitAttemptTimeout),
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
		asynq.Timeout(q.currentTuning(ctx).PollAttemptTimeout),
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

func (q *sunoClipQueue) EnqueuePollRemoteTask(ctx context.Context, p biz.SunoPollRemoteTaskPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	taskID := fmt.Sprintf("suno:poll_remote:%s:%d", p.TaskID, p.Attempt)
	opts := []asynq.Option{
		asynq.TaskID(taskID),
		asynq.MaxRetry(sunoPollMaxRetry),
		asynq.Timeout(q.currentTuning(ctx).PollAttemptTimeout),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoPollRemoteTask, raw), opts...)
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
		asynq.Timeout(q.currentTuning(ctx).IngestAttemptTimeout),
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
	tuning := q.currentTuning(ctx)
	timeout := max(tuning.PollAttemptTimeout, tuning.SubmitAttemptTimeout)
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:midi:%s:%d", p.TaskID, p.Attempt)),
		asynq.MaxRetry(sunoMIDIMaxRetry),
		asynq.Timeout(timeout),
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

// enqueueUniqueExportTask schedules a deduplicated export task (WAV or MP3).
// When an earlier run was forcibly archived or completed, reclaiming its stale
// TaskID is serialized across replicas by a single-key Redis lease so two
// replicas never observe Archived concurrently and delete each other's freshly
// re-enqueued Pending/Retry task.
func (q *sunoClipQueue) enqueueUniqueExportTask(
	ctx context.Context,
	taskType, taskID string,
	raw []byte,
	maxRetry int,
	timeout time.Duration,
) error {
	opts := []asynq.Option{
		asynq.TaskID(taskID),
		asynq.MaxRetry(maxRetry),
		asynq.Timeout(timeout),
	}
	_, err := q.client.EnqueueContext(ctx, asynq.NewTask(taskType, raw), opts...)
	if err == nil || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	if !errors.Is(err, asynq.ErrTaskIDConflict) {
		return err
	}
	if q.inspector == nil {
		return nil
	}

	if q.rdb != nil {
		lockKey := redisKey("suno_task_reclaim_lock", taskID)
		token := uuid.NewString()
		acquired, lerr := q.rdb.SetNX(ctx, lockKey, token, sunoTaskReclaimLockTTL).Result()
		if lerr != nil {
			return lerr
		}
		if !acquired {
			// Another replica is reclaiming and re-enqueuing this exact taskID.
			return nil
		}
		defer func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = releaseLockScript.Run(rctx, q.rdb, []string{lockKey}, token).Err()
		}()
	}

	info, ierr := q.inspector.GetTaskInfo("default", taskID)
	if ierr != nil {
		if errors.Is(ierr, asynq.ErrTaskNotFound) {
			_, err = q.client.EnqueueContext(ctx, asynq.NewTask(taskType, raw), opts...)
			if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
				return nil
			}
			return err
		}
		return nil
	}
	if info.State != asynq.TaskStateArchived && info.State != asynq.TaskStateCompleted {
		return nil
	}
	if derr := q.inspector.DeleteTask("default", taskID); derr != nil && !errors.Is(derr, asynq.ErrTaskNotFound) {
		return derr
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(taskType, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// EnqueueExportWAV schedules an asynchronous WAV export task deduplicated
// across all replicas by deterministic TaskID.
func (q *sunoClipQueue) EnqueueExportWAV(ctx context.Context, p biz.SunoExportWAVPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	taskID := "suno:wav:" + p.ClipID
	if p.GroupID != nil {
		taskID += ":" + p.GroupID.String()
	}
	return q.enqueueUniqueExportTask(ctx, biz.TaskSunoExportWAV, taskID, raw, sunoExportWAVMaxRetry, sunoExportWAVAttemptTime)
}

// EnqueueExportMP3 schedules an asynchronous MP3 transcode task deduplicated
// across all replicas by deterministic TaskID.
func (q *sunoClipQueue) EnqueueExportMP3(ctx context.Context, p biz.SunoExportMP3Payload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	taskID := "suno:mp3:" + p.ClipID
	if p.GroupID != nil {
		taskID += ":" + p.GroupID.String()
	}
	return q.enqueueUniqueExportTask(ctx, biz.TaskSunoExportMP3, taskID, raw, sunoExportMP3MaxRetry, sunoExportMP3AttemptTime)
}

// NewSunoVoiceQueue creates a biz.SunoVoiceQueue using the configured queue.
func NewSunoVoiceQueue(data *Data, tuning biz.SunoTuningSource) biz.SunoVoiceQueue {
	return &sunoClipQueue{
		client: data.taskClient(),
		tuning: tuning,
	}
}

// voiceBindTaskID names a rebuild by its voice, the group, what it is for
// and the model it is limited to, the step of a fill, and its cycle: one
// asked for another group, purpose or model in the same cycle is a rebuild
// of its own, not a duplicate to drop.
func voiceBindTaskID(p biz.SunoVoiceBindPayload) string {
	group := "-"
	if p.GroupID != nil {
		group = p.GroupID.String()
	}
	return fmt.Sprintf("suno:voice_bind:%s:%s:%s:%d:%s:%s:%d", p.VoiceID, group, p.Kind, p.Step, p.RequiredModel, p.Model, p.DeadlineAt.Unix())
}

// voiceAccountCheckTaskID names a look at an account's voices by account,
// what happened to it and the period.
func voiceAccountCheckTaskID(p biz.SunoVoiceAccountCheckPayload) string {
	return fmt.Sprintf("suno:voice_account_check:%s:%s:%d", p.AccountID, p.Kind, p.Bucket)
}

// EnqueueVoiceAccountCheck queues a look at an account's voices. One of the
// same account, kind and period already queued makes it a no-op.
func (q *sunoClipQueue) EnqueueVoiceAccountCheck(ctx context.Context, p biz.SunoVoiceAccountCheckPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoVoiceAccountCheck, raw),
		asynq.TaskID(voiceAccountCheckTaskID(p)),
		asynq.MaxRetry(sunoVoiceAccountCheckMaxRetry),
		asynq.Timeout(sunoVoiceAccountCheckAttemptTime),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// EnqueueVoiceBind queues the rebuild of a voice. A rebuild of the same
// voice, group, purpose, model and step in the same cycle that is already
// queued or running makes it a no-op.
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
		asynq.TaskID(voiceBindTaskID(p)),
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

// EnqueueVoiceCreate schedules an asynchronous two-recording upload,
// verification, and voice persona creation attempt. The attempt number is part
// of the task ID so delayed retries are not blocked by asynq's task-ID retention.
func (q *sunoClipQueue) EnqueueVoiceCreate(ctx context.Context, p biz.SunoVoiceCreatePayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:voice_create:%s:%d", p.TaskID, p.Attempt)),
		asynq.MaxRetry(sunoVoiceRecordingMaxRetry),
		asynq.Timeout(sunoVoiceBindAttemptTime),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoVoiceCreate, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// EnqueueVoiceFromAudio schedules an asynchronous clip vocal-extraction and
// voice-creation attempt.
func (q *sunoClipQueue) EnqueueVoiceFromAudio(ctx context.Context, p biz.SunoVoiceFromAudioPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:voice_clip:%s:%d", p.TaskID, p.Attempt)),
		asynq.MaxRetry(sunoVoiceRecordingMaxRetry),
		asynq.Timeout(sunoVoiceBindAttemptTime),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoVoiceFromAudio, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// EnqueueCompatLyrics schedules an asynchronous Suno-API compat lyrics task.
func (q *sunoClipQueue) EnqueueCompatLyrics(ctx context.Context, p biz.SunoCompatLyricsPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID("suno:compat_lyrics:" + p.TaskID.String()),
		asynq.MaxRetry(sunoCompatLyricsMaxRetry),
		asynq.Timeout(sunoCompatLyricsAttemptTime),
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoCompatLyrics, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

// File tasks run on their own queue (biz.SunoFileQueueName), served by
// workers of their own, so a link is fetched at once and never waits behind
// long Suno submissions.
const (
	// A download fails the file itself once biz.SunoFileFetchDeadline has
	// passed; retries back off to at most 30s (see the worker), so this
	// many always outlast the deadline and an exhausted task, whose payload
	// asynq would archive with its possibly signed link, does not happen.
	sunoFileFetchMaxRetry    = 30
	sunoFileFetchAttemptTime = 4 * time.Minute
)

type sunoFileQueue struct {
	client taskClient
}

// NewSunoFileQueue creates a biz.SunoFileQueue using the configured queue.
func NewSunoFileQueue(data *Data) biz.SunoFileQueue {
	return &sunoFileQueue{client: data.taskClient()}
}

func (q *sunoFileQueue) EnqueueFileFetch(ctx context.Context, p biz.SunoFileFetchPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoFileFetch, raw),
		asynq.Queue(biz.SunoFileQueueName),
		asynq.TaskID("file:fetch:"+p.FileID.String()),
		asynq.MaxRetry(sunoFileFetchMaxRetry),
		asynq.Timeout(sunoFileFetchAttemptTime),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

const (
	sunoMIDIUploadMaxRetry    = 4
	sunoMIDIUploadAttemptTime = 3 * time.Minute
)

// EnqueueMIDIUpload schedules a midi_upload task. The attempt number is part
// of the task ID so delayed retries while waiting for a file_url download are
// not blocked by asynq's task-ID retention.
func (q *sunoClipQueue) EnqueueMIDIUpload(ctx context.Context, p biz.SunoMIDIUploadPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	attempt := p.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("suno:midi_upload:%s:%d", p.TaskID, attempt)),
		asynq.MaxRetry(sunoMIDIUploadMaxRetry),
		asynq.Timeout(sunoMIDIUploadAttemptTime),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskSunoMIDIUpload, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}
