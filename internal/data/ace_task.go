package data

import (
	"context"
	"fmt"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/acetask"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/schema"

	"github.com/google/uuid"
)

type aceTaskRepo struct {
	data *Data
}

// NewAceTaskRepo constructs the Postgres-backed AceTaskRepo.
func NewAceTaskRepo(d *Data) biz.AceTaskRepo {
	return &aceTaskRepo{data: d}
}

func (r *aceTaskRepo) Create(ctx context.Context, t *biz.AceTask) error {
	if t == nil {
		return nil
	}
	id := t.ID
	if id == uuid.Nil {
		id = uuid.New()
		t.ID = id
	}
	status := t.Status
	if status == "" {
		status = biz.ClipUpstreamSubmitted
	}
	row, err := r.data.db.AceTask.Create().
		SetID(id).
		SetRequestID(t.RequestID).
		SetAPIKeyID(t.APIKeyID).
		SetNillableAccountID(t.AccountID).
		SetOperation(t.Operation).
		SetModel(t.Model).
		SetStatus(status).
		SetErrorStage(t.ErrorStage).
		SetErrorMessage(t.ErrorMessage).
		SetCreditsUsed(t.CreditsUsed).
		SetResult(newAceTaskResultPO(t.Result)).
		SetNillableSubmitDeadlineAt(t.SubmitDeadlineAt).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("create ace task: %w", err)
	}
	t.CreatedAt = row.CreatedAt
	t.UpdatedAt = row.UpdatedAt
	return nil
}

func (r *aceTaskRepo) Get(ctx context.Context, id uuid.UUID) (*biz.AceTask, error) {
	return getAceTask(ctx, r.data.db, id)
}

func getAceTask(ctx context.Context, c *ent.Client, id uuid.UUID) (*biz.AceTask, error) {
	row, err := c.AceTask.Query().Where(acetask.IDEQ(id)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrAceTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	return aceTaskToBiz(row), nil
}

func (r *aceTaskRepo) MarkSubmitted(ctx context.Context, id, accountID uuid.UUID, creditsUsed int) (*biz.AceTask, bool, error) {
	var task *biz.AceTask
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		n, err := c.AceTask.Update().
			Where(
				acetask.IDEQ(id),
				acetask.StatusEQ(biz.ClipUpstreamSubmitted),
				acetask.AccountIDIsNil(),
			).
			SetAccountID(accountID).
			SetStatus(biz.ClipUpstreamQueued).
			SetCreditsUsed(creditsUsed).
			Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		task, err = getAceTask(ctx, c, id)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return task, applied, nil
}

func (r *aceTaskRepo) UpdateStatus(ctx context.Context, id uuid.UUID, upd biz.AceTaskUpdate) (*biz.AceTask, bool, error) {
	var task *biz.AceTask
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		q := c.AceTask.Update().
			Where(
				acetask.IDEQ(id),
				acetask.StatusNotIn(biz.ClipUpstreamComplete, biz.ClipUpstreamError, biz.ClipUpstreamUnknown),
			).
			SetStatus(upd.Status)
		if upd.AccountID != nil {
			q.SetAccountID(*upd.AccountID)
		}
		if upd.ErrorStage != nil {
			q.SetErrorStage(*upd.ErrorStage)
		}
		if upd.ErrorMessage != nil {
			q.SetErrorMessage(*upd.ErrorMessage)
		}
		if upd.CreditsUsed != nil {
			q.SetCreditsUsed(*upd.CreditsUsed)
		}
		if upd.Result != nil {
			q.SetResult(newAceTaskResultPO(upd.Result))
		}
		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		task, err = getAceTask(ctx, c, id)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return task, applied, nil
}

func (r *aceTaskRepo) ListStaleSubmitted(ctx context.Context, now time.Time, limit int) ([]*biz.AceTask, error) {
	rows, err := r.data.db.AceTask.Query().
		Where(
			acetask.StatusEQ(biz.ClipUpstreamSubmitted),
			acetask.SubmitDeadlineAtNotNil(),
			acetask.SubmitDeadlineAtLT(now),
		).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.AceTask, len(rows))
	for i, row := range rows {
		out[i] = aceTaskToBiz(row)
	}
	return out, nil
}

func aceTaskToBiz(row *ent.AceTask) *biz.AceTask {
	return &biz.AceTask{
		ID:               row.ID,
		RequestID:        row.RequestID,
		APIKeyID:         row.APIKeyID,
		AccountID:        row.AccountID,
		Operation:        row.Operation,
		Model:            row.Model,
		Status:           row.Status,
		ErrorStage:       row.ErrorStage,
		ErrorMessage:     row.ErrorMessage,
		CreditsUsed:      row.CreditsUsed,
		Result:           aceTaskResultToBiz(row.Result),
		SubmitDeadlineAt: row.SubmitDeadlineAt,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
}

func newAceTaskResultPO(r *biz.AceTaskResult) *schema.AceTaskResult {
	if r == nil {
		return nil
	}
	out := &schema.AceTaskResult{}
	if r.Stems != nil {
		tracks := make([]schema.AceTaskStemTrack, len(r.Stems.Tracks))
		for i, t := range r.Stems.Tracks {
			tracks[i] = schema.AceTaskStemTrack{
				ID:        t.ID,
				Type:      t.Type,
				ObjectKey: t.ObjectKey,
				Duration:  t.Duration,
				Empty:     t.Empty,
			}
		}
		out.Stems = &schema.AceTaskStemsResult{
			SourceAudioID: r.Stems.SourceAudioID,
			Mode:          r.Stems.Mode,
			Tracks:        tracks,
		}
	}
	if r.Score != nil {
		out.Score = &schema.AceTaskScoreResult{
			SourceAudioID: r.Score.SourceAudioID,
			ABC:           r.Score.ABC,
			BPM:           r.Score.BPM,
			Seconds:       r.Score.Seconds,
			Offset:        r.Score.Offset,
			ScoreJSON:     r.Score.ScoreJSON,
		}
	}
	if r.MIDI != nil {
		out.MIDI = &schema.AceTaskMIDIResult{
			SourceAudioID: r.MIDI.SourceAudioID,
			Format:        r.MIDI.Format,
			ObjectKey:     r.MIDI.ObjectKey,
			Filename:      r.MIDI.Filename,
		}
	}
	return out
}

func aceTaskResultToBiz(r *schema.AceTaskResult) *biz.AceTaskResult {
	if r == nil {
		return nil
	}
	out := &biz.AceTaskResult{}
	if r.Stems != nil {
		tracks := make([]biz.AceTaskStemTrack, len(r.Stems.Tracks))
		for i, t := range r.Stems.Tracks {
			tracks[i] = biz.AceTaskStemTrack{
				ID:        t.ID,
				Type:      t.Type,
				ObjectKey: t.ObjectKey,
				Duration:  t.Duration,
				Empty:     t.Empty,
			}
		}
		out.Stems = &biz.AceTaskStemsResult{
			SourceAudioID: r.Stems.SourceAudioID,
			Mode:          r.Stems.Mode,
			Tracks:        tracks,
		}
	}
	if r.Score != nil {
		out.Score = &biz.AceTaskScoreResult{
			SourceAudioID: r.Score.SourceAudioID,
			ABC:           r.Score.ABC,
			BPM:           r.Score.BPM,
			Seconds:       r.Score.Seconds,
			Offset:        r.Score.Offset,
			ScoreJSON:     r.Score.ScoreJSON,
		}
	}
	if r.MIDI != nil {
		out.MIDI = &biz.AceTaskMIDIResult{
			SourceAudioID: r.MIDI.SourceAudioID,
			Format:        r.MIDI.Format,
			ObjectKey:     r.MIDI.ObjectKey,
			Filename:      r.MIDI.Filename,
		}
	}
	return out
}
