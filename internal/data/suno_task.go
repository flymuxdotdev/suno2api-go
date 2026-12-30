package data

import (
	"context"
	"fmt"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/backgroundjob"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/predicate"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/schema"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoclip"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunotask"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunousagelog"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type sunoTaskRepo struct {
	data *Data
}

// NewSunoTaskRepo constructs the Postgres-backed SunoTaskRepo.
func NewSunoTaskRepo(d *Data) biz.SunoTaskRepo {
	return &sunoTaskRepo{data: d}
}

func (r *sunoTaskRepo) Create(ctx context.Context, t *biz.SunoTask) error {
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
	q := r.data.jobClient(ctx).SunoTask.Create().
		SetID(id).
		SetRequestID(t.RequestID).
		SetAPIKeyID(t.APIKeyID).
		SetNillableAccountID(t.AccountID).
		SetUpstreamTaskID(t.UpstreamTaskID).
		SetOperation(t.Operation).
		SetModel(t.Model).
		SetStatus(status).
		SetErrorStage(t.ErrorStage).
		SetErrorMessage(t.ErrorMessage).
		SetCreditsUsed(t.CreditsUsed).
		SetNillableSubmitDeadlineAt(t.SubmitDeadlineAt)
	if res := toSchemaTaskResult(t.Result); res != nil {
		q.SetResult(res)
	}
	row, err := q.Save(ctx)
	if err != nil {
		return fmt.Errorf("create suno task: %w", err)
	}
	t.CreatedAt = row.CreatedAt
	t.UpdatedAt = row.UpdatedAt
	return nil
}

func (r *sunoTaskRepo) Get(ctx context.Context, id uuid.UUID) (*biz.SunoTask, error) {
	return getSunoTask(ctx, r.data.db, id)
}

func getSunoTask(ctx context.Context, c *ent.Client, id uuid.UUID) (*biz.SunoTask, error) {
	row, err := c.SunoTask.Query().
		Where(sunotask.IDEQ(id)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrSunoTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	return sunoTaskToBiz(row), nil
}

func (r *sunoTaskRepo) BeginSubmission(ctx context.Context, id uuid.UUID, attempt int) (bool, error) {
	update := r.data.db.SunoTask.Update().Where(sunotask.ID(id), sunotask.AccountIDIsNil(), sunotask.StatusEQ(biz.ClipUpstreamSubmitted), sunotask.SubmittingAttemptIsNil())
	if jobID, token, ok := biz.DeliveryLease(ctx); ok {
		update.Where(func(s *sql.Selector) {
			jobs := sql.Table(backgroundjob.Table)
			active := sql.Select(jobs.C(backgroundjob.FieldID)).From(jobs).Where(sql.And(
				sql.EQ(jobs.C(backgroundjob.FieldID), jobID),
				sql.EQ(jobs.C(backgroundjob.FieldLeaseToken), token),
				sql.EQ(jobs.C(backgroundjob.FieldStatus), string(backgroundjob.StatusRunning)),
				sql.GT(jobs.C(backgroundjob.FieldLeaseUntil), time.Now().UnixMilli())))
			s.Where(sql.Exists(active))
		})
	}
	n, err := update.SetSubmittingAttempt(attempt).Save(ctx)
	return n == 1, err
}
func (r *sunoTaskRepo) ReleaseSubmission(ctx context.Context, id uuid.UUID, attempt int) error {
	n, err := r.data.db.SunoTask.Update().Where(sunotask.ID(id), sunotask.SubmittingAttemptEQ(attempt), sunotask.AccountIDIsNil(), sunotask.StatusEQ(biz.ClipUpstreamSubmitted)).ClearSubmittingAttempt().Save(ctx)
	if err == nil && n == 0 {
		return fmt.Errorf("submission fence lost for %s", id)
	}
	return err
}

func (r *sunoTaskRepo) MarkSubmitted(ctx context.Context, id, accountID uuid.UUID, creditsUsed int) (*biz.SunoTask, bool, error) {
	return r.MarkSubmittedRemote(ctx, id, accountID, "", creditsUsed, nil)
}

func (r *sunoTaskRepo) MarkSubmittedRemote(ctx context.Context, id, accountID uuid.UUID, upstreamTaskID string, creditsUsed int, remoteMeta *biz.SunoTaskRemotePollMeta) (*biz.SunoTask, bool, error) {
	// The update and the read that reports it share a transaction: a read
	// that fails rolls the update back, so the caller's retry finds it still
	// to do instead of taking its own write for a duplicate delivery and
	// dropping a generation Suno accepted.
	var task *biz.SunoTask
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		q := c.SunoTask.Update().
			Where(
				sunotask.IDEQ(id),
				sunotask.StatusEQ(biz.ClipUpstreamSubmitted),
				sunotask.AccountIDIsNil(),
			).
			ClearSubmittingAttempt().SetAccountID(accountID).
			SetStatus(biz.ClipUpstreamQueued).
			SetCreditsUsed(creditsUsed)
		if upstreamTaskID != "" {
			q.SetUpstreamTaskID(upstreamTaskID)
		}
		if remoteMeta != nil {
			q.SetResult(toSchemaTaskResult(&biz.SunoTaskResult{RemotePoll: remoteMeta}))
		}
		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		task, err = getSunoTask(ctx, c, id)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return task, applied, nil
}

func (r *sunoTaskRepo) UpdateStatus(ctx context.Context, id uuid.UUID, upd biz.SunoTaskUpdate) (*biz.SunoTask, bool, error) {
	var task *biz.SunoTask
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		var cur *biz.SunoTask
		if upd.Result != nil || upd.RecordRemoteKeyUsage != nil {
			row, gerr := lockRows(r.data.dialect, c.SunoTask.Query().Where(sunotask.IDEQ(id))).Only(ctx)
			if ent.IsNotFound(gerr) {
				return biz.ErrSunoTaskNotFound
			}
			if gerr != nil {
				return gerr
			}
			cur = sunoTaskToBiz(row)
			if cur.IsTerminal() {
				task = cur
				applied = false
				return nil
			}
		}

		// Copy upd.Result so monotonic RemotePoll flags from DB (UsageRecorded,
		// ClipsSynced) are never clobbered back to false by a stale snapshot.
		var resultToWrite *biz.SunoTaskResult
		if upd.Result != nil {
			cp := *upd.Result
			if upd.Result.RemotePoll != nil {
				mp := *upd.Result.RemotePoll
				cp.RemotePoll = &mp
			}
			resultToWrite = &cp
		}
		if cur != nil && cur.Result != nil && cur.Result.RemotePoll != nil && resultToWrite != nil {
			if cur.Result.RemotePoll.UsageRecorded {
				if resultToWrite.RemotePoll == nil {
					resultToWrite.RemotePoll = &biz.SunoTaskRemotePollMeta{}
				}
				resultToWrite.RemotePoll.UsageRecorded = true
			}
			if cur.Result.RemotePoll.ClipsSynced {
				if resultToWrite.RemotePoll == nil {
					resultToWrite.RemotePoll = &biz.SunoTaskRemotePollMeta{}
				}
				resultToWrite.RemotePoll.ClipsSynced = true
			}
		}

		shouldRecordKeyUsage := false
		if upd.RecordRemoteKeyUsage != nil && upd.RecordRemoteKeyUsage.APIKeyID != uuid.Nil {
			alreadyRecorded := cur != nil && cur.Result != nil && cur.Result.RemotePoll != nil && cur.Result.RemotePoll.UsageRecorded
			if !alreadyRecorded {
				shouldRecordKeyUsage = true
				if resultToWrite == nil {
					if cur != nil && cur.Result != nil {
						cp := *cur.Result
						if cur.Result.RemotePoll != nil {
							mp := *cur.Result.RemotePoll
							cp.RemotePoll = &mp
						}
						resultToWrite = &cp
					} else {
						resultToWrite = &biz.SunoTaskResult{}
					}
				}
				if resultToWrite.RemotePoll == nil {
					resultToWrite.RemotePoll = &biz.SunoTaskRemotePollMeta{}
				}
				resultToWrite.RemotePoll.UsageRecorded = true
			}
		}

		preds := []predicate.SunoTask{
			sunotask.IDEQ(id),
			sunotask.StatusNotIn(
				biz.ClipUpstreamComplete,
				biz.ClipUpstreamError,
				biz.ClipUpstreamUnknown,
			),
		}
		if upd.OnlyUnsubmitted {
			preds = append(preds,
				sunotask.StatusEQ(biz.ClipUpstreamSubmitted),
				sunotask.AccountIDIsNil(),
			)
		}
		q := c.SunoTask.Update().Where(preds...)
		if upd.Status != "" {
			q.SetStatus(upd.Status)
			if upd.Status != biz.ClipUpstreamSubmitted {
				q.ClearSubmittingAttempt()
			}
		}
		if upd.AccountID != nil {
			q.SetAccountID(*upd.AccountID)
		}
		if upd.UpstreamTaskID != nil {
			q.SetUpstreamTaskID(*upd.UpstreamTaskID)
		}
		if upd.Model != nil {
			q.SetModel(*upd.Model)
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
		if resultToWrite != nil {
			if res := toSchemaTaskResult(resultToWrite); res != nil {
				q.SetResult(res)
			}
		}
		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		if applied && shouldRecordKeyUsage {
			u := upd.RecordRemoteKeyUsage
			kb := c.SunoAPIKey.UpdateOneID(u.APIKeyID).
				AddTotalCalls(1).
				SetLastUsedAt(u.At)
			if u.Success {
				kb.AddSuccessfulCalls(1)
			}
			if u.Songs > 0 {
				kb.AddSongs(u.Songs)
			}
			if kerr := kb.Exec(ctx); kerr != nil && !ent.IsNotFound(kerr) {
				return kerr
			}
		}
		task, err = getSunoTask(ctx, c, id)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return task, applied, nil
}

func (r *sunoTaskRepo) ListStaleSubmitted(ctx context.Context, before, deadlineBefore time.Time, limit int) ([]*biz.SunoTask, error) {
	if limit <= 0 {
		return nil, nil
	}
	noClips := predicate.SunoTask(func(s *sql.Selector) {
		clipsTable := sql.Table(sunoclip.Table)
		sub := sql.Select("*").
			From(clipsTable).
			Where(sql.ColumnsEQ(clipsTable.C(sunoclip.FieldTaskID), s.C(sunotask.FieldID)))
		s.Where(sql.Not(sql.Exists(sub)))
	})
	rows, err := r.data.db.SunoTask.Query().
		Where(
			sunotask.Or(
				// An unsubmitted task is stale once its own submission
				// deadline has passed by the grace, or, without one, once
				// nothing was written to it for the clip submit timeout.
				sunotask.And(
					sunotask.StatusEQ(biz.ClipUpstreamSubmitted),
					sunotask.AccountIDIsNil(),
					sunotask.Or(
						sunotask.SubmitDeadlineAtLT(deadlineBefore),
						sunotask.And(sunotask.SubmitDeadlineAtIsNil(), sunotask.UpdatedAtLT(before)),
					),
				),
				sunotask.And(
					sunotask.UpdatedAtLT(before),
					sunotask.OperationIn("midi", "lyrics"),
					sunotask.UpstreamTaskIDEQ(""),
					sunotask.StatusNotIn(
						biz.ClipUpstreamComplete,
						biz.ClipUpstreamError,
						biz.ClipUpstreamUnknown,
					),
				),
				sunotask.And(
					sunotask.OperationEQ(biz.SunoOperationMIDIUpload),
					sunotask.StatusNotIn(
						biz.ClipUpstreamComplete,
						biz.ClipUpstreamError,
						biz.ClipUpstreamUnknown,
					),
					sunotask.Or(
						sunotask.SubmitDeadlineAtLT(deadlineBefore),
						sunotask.And(sunotask.SubmitDeadlineAtIsNil(), sunotask.UpdatedAtLT(before)),
					),
				),
				sunotask.And(
					sunotask.UpdatedAtLT(before),
					sunotask.StatusEQ(biz.ClipUpstreamQueued),
					sunotask.UpstreamTaskIDEQ(""),
					noClips,
				),
			),
		).
		Order(sunotask.ByUpdatedAt(sql.OrderAsc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoTask, len(rows))
	for i, row := range rows {
		out[i] = sunoTaskToBiz(row)
	}
	return out, nil
}

func (r *sunoTaskRepo) ListStaleRemoteTasks(ctx context.Context, before time.Time, limit int) ([]*biz.SunoTask, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := r.data.db.SunoTask.Query().
		Where(
			sunotask.UpdatedAtLT(before),
			sunotask.AccountIDNotNil(),
			sunotask.UpstreamTaskIDNEQ(""),
			sunotask.StatusNotIn(
				biz.ClipUpstreamComplete,
				biz.ClipUpstreamError,
				biz.ClipUpstreamUnknown,
			),
		).
		Order(sunotask.ByUpdatedAt(sql.OrderAsc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoTask, len(rows))
	for i, row := range rows {
		out[i] = sunoTaskToBiz(row)
	}
	return out, nil
}

func sunoTaskToBiz(row *ent.SunoTask) *biz.SunoTask {
	if row == nil {
		return nil
	}
	return &biz.SunoTask{
		SubmittingAttempt: row.SubmittingAttempt,
		ID:                row.ID,
		RequestID:         row.RequestID,
		APIKeyID:          row.APIKeyID,
		AccountID:         row.AccountID,
		UpstreamTaskID:    row.UpstreamTaskID,
		Operation:         row.Operation,
		Model:             row.Model,
		Status:            row.Status,
		ErrorStage:        row.ErrorStage,
		ErrorMessage:      row.ErrorMessage,
		CreditsUsed:       row.CreditsUsed,
		Result:            fromSchemaTaskResult(row.Result),
		SubmitDeadlineAt:  row.SubmitDeadlineAt,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

func toSchemaTaskResult(r *biz.SunoTaskResult) *schema.SunoTaskResult {
	if r == nil {
		return nil
	}
	out := &schema.SunoTaskResult{}
	if r.Voice != nil {
		out.Voice = &schema.SunoTaskVoiceResult{
			ID:          r.Voice.ID,
			Name:        r.Voice.Name,
			Description: r.Voice.Description,
			Source:      r.Voice.Source,
			ImageURL:    r.Voice.ImageURL,
			RootClipID:  r.Voice.RootClipID,
			Status:      r.Voice.Status,
			Language:    r.Voice.Language,
		}
	}
	if r.Stems != nil {
		entries := make([]schema.SunoTaskStemEntry, len(r.Stems.Entries))
		for i, e := range r.Stems.Entries {
			entries[i] = schema.SunoTaskStemEntry{
				AudioID: e.AudioID,
				Name:    e.Name,
				Take:    e.Take,
			}
		}
		out.Stems = &schema.SunoTaskStemsResult{
			SourceAudioID: r.Stems.SourceAudioID,
			Mode:          r.Stems.Mode,
			StemName:      r.Stems.StemName,
			Entries:       entries,
		}
	}
	if r.MIDI != nil {
		insts := make([]schema.SunoTaskMIDIInstrument, len(r.MIDI.Instruments))
		for i, inst := range r.MIDI.Instruments {
			insts[i] = schema.SunoTaskMIDIInstrument{
				Name:      inst.Name,
				Program:   inst.Program,
				IsDrum:    inst.IsDrum,
				NoteCount: inst.NoteCount,
			}
		}
		out.MIDI = &schema.SunoTaskMIDIResult{
			ClipID:         r.MIDI.ClipID,
			ObjectKey:      r.MIDI.ObjectKey,
			NotesObjectKey: r.MIDI.NotesObjectKey,
			Instruments:    insts,
		}
	}
	if r.Lyrics != nil {
		out.Lyrics = &schema.SunoTaskLyricsResult{
			ID:     r.Lyrics.ID,
			Status: r.Lyrics.Status,
			Title:  r.Lyrics.Title,
			Text:   r.Lyrics.Text,
		}
	}
	if r.MIDIUpload != nil {
		out.MIDIUpload = &schema.SunoTaskMIDIUploadResult{MIDIUploadID: r.MIDIUpload.MIDIUploadID}
	}
	if r.RemotePoll != nil {
		out.RemotePoll = &schema.SunoTaskRemotePollMeta{
			StemMode:      r.RemotePoll.StemMode,
			StemName:      r.RemotePoll.StemName,
			SourceAudioID: r.RemotePoll.SourceAudioID,
			MaxMode:       r.RemotePoll.MaxMode,
			FreeCredits:   r.RemotePoll.FreeCredits,
			ClipsSynced:   r.RemotePoll.ClipsSynced,
			UsageRecorded: r.RemotePoll.UsageRecorded,
		}
	}
	out.ErrorCode = r.ErrorCode
	return out
}

func fromSchemaTaskResult(r *schema.SunoTaskResult) *biz.SunoTaskResult {
	if r == nil {
		return nil
	}
	out := &biz.SunoTaskResult{}
	if r.Voice != nil {
		out.Voice = &biz.SunoTaskVoiceResult{
			ID:          r.Voice.ID,
			Name:        r.Voice.Name,
			Description: r.Voice.Description,
			Source:      r.Voice.Source,
			ImageURL:    r.Voice.ImageURL,
			RootClipID:  r.Voice.RootClipID,
			Status:      r.Voice.Status,
			Language:    r.Voice.Language,
		}
	}
	if r.Stems != nil {
		entries := make([]biz.SunoTaskStemEntry, len(r.Stems.Entries))
		for i, e := range r.Stems.Entries {
			entries[i] = biz.SunoTaskStemEntry{
				AudioID: e.AudioID,
				Name:    e.Name,
				Take:    e.Take,
			}
		}
		out.Stems = &biz.SunoTaskStemsResult{
			SourceAudioID: r.Stems.SourceAudioID,
			Mode:          r.Stems.Mode,
			StemName:      r.Stems.StemName,
			Entries:       entries,
		}
	}
	if r.MIDI != nil {
		insts := make([]biz.SunoMIDIInstrument, len(r.MIDI.Instruments))
		for i, inst := range r.MIDI.Instruments {
			insts[i] = biz.SunoMIDIInstrument{
				Name:      inst.Name,
				Program:   inst.Program,
				IsDrum:    inst.IsDrum,
				NoteCount: inst.NoteCount,
			}
		}
		out.MIDI = &biz.SunoTaskMIDIResult{
			ClipID:         r.MIDI.ClipID,
			ObjectKey:      r.MIDI.ObjectKey,
			NotesObjectKey: r.MIDI.NotesObjectKey,
			Instruments:    insts,
		}
	}
	if r.Lyrics != nil {
		out.Lyrics = &biz.SunoTaskLyricsResult{
			ID:     r.Lyrics.ID,
			Status: r.Lyrics.Status,
			Title:  r.Lyrics.Title,
			Text:   r.Lyrics.Text,
		}
	}
	if r.MIDIUpload != nil {
		out.MIDIUpload = &biz.SunoTaskMIDIUploadResult{MIDIUploadID: r.MIDIUpload.MIDIUploadID}
	}
	if r.RemotePoll != nil {
		out.RemotePoll = &biz.SunoTaskRemotePollMeta{
			StemMode:      r.RemotePoll.StemMode,
			StemName:      r.RemotePoll.StemName,
			SourceAudioID: r.RemotePoll.SourceAudioID,
			MaxMode:       r.RemotePoll.MaxMode,
			FreeCredits:   r.RemotePoll.FreeCredits,
			ClipsSynced:   r.RemotePoll.ClipsSynced,
			UsageRecorded: r.RemotePoll.UsageRecorded,
		}
	}
	out.ErrorCode = r.ErrorCode
	return out
}

func (r *sunoTaskRepo) ListUnsettled(ctx context.Context, before time.Time, limit int) ([]*biz.SunoTask, error) {
	if limit <= 0 {
		return nil, nil
	}
	hasClips := predicate.SunoTask(func(s *sql.Selector) {
		t := sql.Table(sunoclip.Table)
		s.Where(sql.Exists(sql.Select("*").From(t).
			Where(sql.ColumnsEQ(t.C(sunoclip.FieldTaskID), s.C(sunotask.FieldID)))))
	})
	noOpenClips := predicate.SunoTask(func(s *sql.Selector) {
		t := sql.Table(sunoclip.Table)
		s.Where(sql.Not(sql.Exists(sql.Select("*").From(t).
			Where(sql.And(
				sql.ColumnsEQ(t.C(sunoclip.FieldTaskID), s.C(sunotask.FieldID)),
				sql.NotIn(t.C(sunoclip.FieldUpstreamStatus),
					biz.ClipUpstreamComplete, biz.ClipUpstreamError, biz.ClipUpstreamUnknown),
			)))))
	})
	noOpenMediaClips := predicate.SunoTask(func(s *sql.Selector) {
		t := sql.Table(sunoclip.Table)
		s.Where(sql.Not(sql.Exists(sql.Select("*").From(t).
			Where(sql.And(
				sql.ColumnsEQ(t.C(sunoclip.FieldTaskID), s.C(sunotask.FieldID)),
				sql.EQ(t.C(sunoclip.FieldUpstreamStatus), biz.ClipUpstreamComplete),
				sql.NotIn(t.C(sunoclip.FieldMediaStatus),
					biz.ClipMediaReady, biz.ClipMediaFailed),
			)))))
	})
	hasRunningUsageLog := predicate.SunoTask(func(s *sql.Selector) {
		l := sql.Table(sunousagelog.Table)
		s.Where(sql.Exists(sql.Select("*").From(l).
			Where(sql.And(
				sql.ColumnsEQ(l.C(sunousagelog.FieldRequestID), s.C(sunotask.FieldRequestID)),
				sql.EQ(l.C(sunousagelog.FieldStatus), biz.UsageStatusRunning),
			))))
	})
	rows, err := r.data.db.SunoTask.Query().
		Where(
			sunotask.UpdatedAtLT(before),
			sunotask.AccountIDNotNil(),
			sunotask.OperationNEQ("midi"),
			hasClips,
			noOpenClips,
			sunotask.Or(
				sunotask.StatusNotIn(biz.ClipUpstreamComplete, biz.ClipUpstreamError, biz.ClipUpstreamUnknown),
				sunotask.And(hasRunningUsageLog, noOpenMediaClips),
			),
		).
		Order(sunotask.ByUpdatedAt(sql.OrderAsc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoTask, len(rows))
	for i, row := range rows {
		out[i] = sunoTaskToBiz(row)
	}
	return out, nil
}
