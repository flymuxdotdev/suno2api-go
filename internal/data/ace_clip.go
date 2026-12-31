package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/aceclip"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

type aceClipRepo struct {
	data *Data
}

// NewAceClipRepo constructs the Postgres-backed AceClipRepo.
func NewAceClipRepo(d *Data) biz.AceClipRepo {
	return &aceClipRepo{data: d}
}

func (r *aceClipRepo) UpsertSubmitted(ctx context.Context, c *biz.AceClip) error {
	if c == nil || c.ClipID == "" {
		return nil
	}
	err := r.data.db.AceClip.Create().
		SetClipID(c.ClipID).
		SetNillableTaskID(c.TaskID).
		SetAccountID(c.AccountID).
		SetAPIKeyID(c.APIKeyID).
		SetRequestID(c.RequestID).
		SetOperation(c.Operation).
		SetUpstreamStatus(c.UpstreamStatus).
		SetMediaStatus(c.MediaStatus).
		SetTitle(c.Title).
		SetModel(c.Model).
		SetStyle(c.Style).
		SetLyrics(c.Lyrics).
		SetDescription(c.Description).
		SetNillableDuration(c.Duration).
		SetSongURL(c.SongURL).
		SetUpstreamCreatedAt(c.UpstreamCreatedAt).
		SetUpstreamAudioURL(c.UpstreamAudioURL).
		SetUpstreamCoverURL(c.UpstreamCoverURL).
		SetCreditsUsed(c.CreditsUsed).
		OnConflictColumns(aceclip.FieldClipID).
		Ignore().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("upsert ace clip: %w", err)
	}
	return nil
}

func (r *aceClipRepo) GetByClipID(ctx context.Context, clipID string) (*biz.AceClip, error) {
	return getAceClip(ctx, r.data.db, clipID)
}

func getAceClip(ctx context.Context, c *ent.Client, clipID string) (*biz.AceClip, error) {
	row, err := c.AceClip.Query().Where(aceclip.ClipIDEQ(clipID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrAceClipNotFound
	}
	if err != nil {
		return nil, err
	}
	return aceClipToBiz(row), nil
}

func (r *aceClipRepo) ListByTaskID(ctx context.Context, taskID uuid.UUID) ([]*biz.AceClip, error) {
	rows, err := r.data.db.AceClip.Query().
		Where(aceclip.TaskIDEQ(taskID)).
		Order(aceclip.ByCreatedAt(sql.OrderAsc()), aceclip.ByClipID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.AceClip, len(rows))
	for i, row := range rows {
		out[i] = aceClipToBiz(row)
	}
	return out, nil
}

func (r *aceClipRepo) UpdateUpstream(ctx context.Context, clipID string, upd biz.AceClipUpstreamUpdate) (*biz.AceClip, bool, error) {
	var clip *biz.AceClip
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		q := c.AceClip.Update().
			Where(
				aceclip.ClipIDEQ(clipID),
				aceclip.UpstreamStatusNotIn(biz.ClipUpstreamComplete, biz.ClipUpstreamError, biz.ClipUpstreamUnknown),
			).
			SetUpstreamStatus(upd.UpstreamStatus)
		if upd.ErrorStage != nil {
			q.SetErrorStage(*upd.ErrorStage)
		}
		if upd.ErrorMessage != nil {
			q.SetErrorMessage(*upd.ErrorMessage)
		}
		if upd.Title != nil {
			q.SetTitle(*upd.Title)
		}
		if upd.Model != nil {
			q.SetModel(*upd.Model)
		}
		if upd.Style != nil {
			q.SetStyle(*upd.Style)
		}
		if upd.Lyrics != nil {
			q.SetLyrics(*upd.Lyrics)
		}
		if upd.Description != nil {
			q.SetDescription(*upd.Description)
		}
		if upd.Duration != nil {
			q.SetDuration(*upd.Duration)
		}
		if upd.SongURL != nil {
			q.SetSongURL(*upd.SongURL)
		}
		if upd.UpstreamAudioURL != nil {
			q.SetUpstreamAudioURL(*upd.UpstreamAudioURL)
		}
		if upd.UpstreamCoverURL != nil {
			q.SetUpstreamCoverURL(*upd.UpstreamCoverURL)
		}
		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		clip, err = getAceClip(ctx, c, clipID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return clip, applied, nil
}

func (r *aceClipRepo) UpdateMedia(ctx context.Context, clipID string, upd biz.AceClipMediaUpdate) (*biz.AceClip, bool, error) {
	var clip *biz.AceClip
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		q := c.AceClip.Update().
			Where(aceclip.ClipIDEQ(clipID)).
			SetMediaStatus(upd.MediaStatus)
		if upd.ErrorStage != nil {
			q.SetErrorStage(*upd.ErrorStage)
		}
		if upd.ErrorMessage != nil {
			q.SetErrorMessage(*upd.ErrorMessage)
		}
		if upd.AudioObjectKey != nil {
			q.SetAudioObjectKey(*upd.AudioObjectKey)
		}
		if upd.CoverObjectKey != nil {
			q.SetCoverObjectKey(*upd.CoverObjectKey)
		}
		if upd.WAVObjectKey != nil {
			q.SetWavObjectKey(*upd.WAVObjectKey)
		}
		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		clip, err = getAceClip(ctx, c, clipID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return clip, applied, nil
}

func (r *aceClipRepo) ListStalePending(ctx context.Context, olderThan time.Time, limit int) ([]*biz.AceClip, error) {
	rows, err := r.data.db.AceClip.Query().
		Where(
			aceclip.UpstreamStatusNotIn(biz.ClipUpstreamComplete, biz.ClipUpstreamError, biz.ClipUpstreamUnknown),
			aceclip.UpdatedAtLT(olderThan),
		).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.AceClip, len(rows))
	for i, row := range rows {
		out[i] = aceClipToBiz(row)
	}
	return out, nil
}

func aceClipToBiz(row *ent.AceClip) *biz.AceClip {
	return &biz.AceClip{
		ID:                row.ID,
		ClipID:            row.ClipID,
		TaskID:            row.TaskID,
		AccountID:         row.AccountID,
		APIKeyID:          row.APIKeyID,
		RequestID:         row.RequestID,
		Operation:         row.Operation,
		UpstreamStatus:    row.UpstreamStatus,
		MediaStatus:       row.MediaStatus,
		ErrorStage:        row.ErrorStage,
		ErrorMessage:      row.ErrorMessage,
		Title:             row.Title,
		Model:             row.Model,
		Style:             row.Style,
		Lyrics:            row.Lyrics,
		Description:       row.Description,
		Duration:          row.Duration,
		SongURL:           row.SongURL,
		UpstreamCreatedAt: row.UpstreamCreatedAt,
		UpstreamAudioURL:  row.UpstreamAudioURL,
		UpstreamCoverURL:  row.UpstreamCoverURL,
		AudioObjectKey:    row.AudioObjectKey,
		CoverObjectKey:    row.CoverObjectKey,
		WAVObjectKey:      row.WavObjectKey,
		CreditsUsed:       row.CreditsUsed,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

// --- background queue ---

type aceClipQueue struct {
	client taskClient
}

// NewAceClipQueue creates a biz.AceClipQueue using the configured queue (Redis/asynq or DBQueue).
func NewAceClipQueue(d *Data) biz.AceClipQueue {
	return &aceClipQueue{
		client: d.taskClient(),
	}
}

func (q *aceClipQueue) EnqueueSubmit(ctx context.Context, p biz.AceSubmitClipPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAceSubmitClip, raw),
		asynq.TaskID("ace:submit:"+p.RequestID),
		asynq.MaxRetry(3),
		asynq.Timeout(90*time.Second),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *aceClipQueue) EnqueuePoll(ctx context.Context, p biz.AcePollClipPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("ace:poll:%s:%d", p.ClipID, p.Attempt)),
		asynq.MaxRetry(3),
		asynq.Timeout(30 * time.Second),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAcePollClip, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *aceClipQueue) EnqueueMediaIngest(ctx context.Context, p biz.AceMediaIngestPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAceMediaIngest, raw),
		asynq.TaskID("ace:ingest:"+p.ClipID),
		asynq.MaxRetry(5),
		asynq.Timeout(2*time.Minute),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *aceClipQueue) EnqueuePollUpload(ctx context.Context, p biz.AcePollUploadPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("ace:poll_upload:%s:%d", p.UploadID.String(), p.Attempt)),
		asynq.MaxRetry(3),
		asynq.Timeout(30 * time.Second),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAcePollUpload, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *aceClipQueue) EnqueuePollStems(ctx context.Context, p biz.AcePollStemsPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("ace:poll_stems:%s:%d", p.TaskID.String(), p.Attempt)),
		asynq.MaxRetry(3),
		asynq.Timeout(2 * time.Minute),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAcePollStems, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *aceClipQueue) EnqueuePollTranscribe(ctx context.Context, p biz.AcePollTranscribePayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("ace:poll_transcribe:%s:%d", p.TaskID.String(), p.Attempt)),
		asynq.MaxRetry(3),
		asynq.Timeout(45 * time.Second),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAcePollTranscribe, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (q *aceClipQueue) EnqueueExportMIDI(ctx context.Context, p biz.AceExportMIDIPayload, delay time.Duration) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(fmt.Sprintf("ace:export_midi:%s:%d", p.TaskID.String(), p.Attempt)),
		asynq.MaxRetry(3),
		asynq.Timeout(90 * time.Second),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}
	_, err = q.client.EnqueueContext(ctx, asynq.NewTask(biz.TaskAceExportMIDI, raw), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}
