package data

import (
	"context"
	"errors"
	"sort"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/predicate"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoaccount"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoice"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoiceinstance"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoicephrase"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoicerecording"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoiceverification"
	"github.com/google/uuid"
)

type sunoVoiceRepo struct {
	data *Data
}

// NewSunoVoiceRepo creates the Postgres-backed biz.SunoVoiceRepo.
func NewSunoVoiceRepo(d *Data) biz.SunoVoiceRepo {
	return &sunoVoiceRepo{data: d}
}

func (r *sunoVoiceRepo) EnrolVoice(ctx context.Context, v *biz.SunoVoice, inst *biz.SunoVoiceInstance, verificationID string) error {
	if v == nil || v.ID == uuid.Nil {
		return errors.New("voice id is required")
	}
	if inst == nil {
		return errors.New("the first instance is required")
	}
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.SunoVoice.Create().
		SetID(v.ID).
		SetAPIKeyID(v.APIKeyID).
		SetSource(biz.VoiceSourceRecording).
		SetSourceRecordingID(v.SourceRecordingID).
		SetName(v.Name).
		SetDescription(v.Description).
		SetLanguage(v.Language).
		SetState(biz.VoiceStateReady).
		SetLastUsedAt(time.Now()).
		Exec(ctx); err != nil {
		return err
	}
	if err := tx.SunoVoiceInstance.Create().
		SetID(inst.ID).
		SetVoiceID(v.ID).
		SetAccountID(inst.AccountID).
		SetNativePersonaID(inst.NativePersonaID).
		SetSourceRecordingID(inst.SourceRecordingID).
		SetStatus(biz.VoiceInstanceReady).
		SetGeneration(1).
		SetLastCheckedAt(time.Now()).
		Exec(ctx); err != nil {
		return err
	}

	// The enrolment is over. Its recording no longer waits for a voice, so
	// it is kept for as long as the voice is, and not pruned.
	// The recording must still be there and waiting: the prune of
	// abandoned enrolments deletes a recording that has no voice, and one
	// that went before this would leave a voice with no sample to rebuild
	// from, put in error at its first rebuild.
	n, err := tx.SunoVoiceRecording.Update().
		Where(
			sunovoicerecording.IDEQ(v.SourceRecordingID),
			sunovoicerecording.VoiceIDIsNil(),
		).
		SetVoiceID(v.ID).
		Save(ctx)
	if err != nil {
		return err
	}
	if n != 1 {
		return biz.ErrVoiceRecordingNotFound
	}
	if verificationID == "" {
		return tx.Commit()
	}
	verification, err := tx.SunoVoiceVerification.Query().
		Where(sunovoiceverification.IDEQ(verificationID)).
		Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if verification == nil {
		return tx.Commit()
	}
	if _, err := tx.SunoVoiceVerification.Update().
		Where(sunovoiceverification.IDEQ(verificationID)).
		SetVoiceID(v.ID).
		Save(ctx); err != nil {
		return err
	}
	// The phrase did its part; it must not pin the key's next enrolment.
	if verification.PhraseID != "" {
		if _, err := tx.SunoVoicePhrase.Delete().Where(sunovoicephrase.IDEQ(verification.PhraseID)).Exec(ctx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *sunoVoiceRepo) EnrolClipVoice(ctx context.Context, v *biz.SunoVoice, inst *biz.SunoVoiceInstance) error {
	if v == nil || v.ID == uuid.Nil {
		return errors.New("voice id is required")
	}
	source := v.Source
	if source == "" {
		source = biz.VoiceSourceGeneratedClip
	}
	state := v.State
	if state == "" {
		state = biz.VoiceStateReady
	}
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.SunoVoice.Create().
		SetID(v.ID).
		SetAPIKeyID(v.APIKeyID).
		SetSource(source).
		SetRootClipID(v.RootClipID).
		SetSourceRecordingID(v.SourceRecordingID).
		SetSampleObjectKey(v.SampleObjectKey).
		SetSampleDurationS(v.SampleDurationS).
		SetImageURL(v.ImageURL).
		SetName(v.Name).
		SetDescription(v.Description).
		SetLanguage(v.Language).
		SetState(state).
		SetLastUsedAt(time.Now()).
		Exec(ctx); err != nil {
		return err
	}
	if inst != nil {
		instID := inst.ID
		if instID == uuid.Nil {
			instID = uuid.New()
		}
		if err := tx.SunoVoiceInstance.Create().
			SetID(instID).
			SetVoiceID(v.ID).
			SetAccountID(inst.AccountID).
			SetNativePersonaID(inst.NativePersonaID).
			SetSourceRecordingID(inst.SourceRecordingID).
			SetStatus(biz.VoiceInstanceReady).
			SetGeneration(1).
			SetLastCheckedAt(time.Now()).
			Exec(ctx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *sunoVoiceRepo) GetVoice(ctx context.Context, id uuid.UUID) (*biz.SunoVoice, error) {
	row, err := r.data.db.SunoVoice.Query().Where(sunovoice.IDEQ(id)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrSunoVoiceNotFound
	}
	if err != nil {
		return nil, err
	}
	return sunoVoiceToBiz(row), nil
}

func (r *sunoVoiceRepo) SetVoiceError(ctx context.Context, id uuid.UUID, message string) error {
	_, err := r.data.db.SunoVoice.Update().
		Where(sunovoice.IDEQ(id)).
		SetState(biz.VoiceStateError).
		SetErrorMessage(message).
		ClearBindLeaseUntil().
		Save(ctx)
	return err
}

func (r *sunoVoiceRepo) AcquireBindLease(ctx context.Context, id uuid.UUID, now, until time.Time) (bool, error) {
	// One conditional update is the whole lock: whichever replica changes
	// the row first holds the lease.
	n, err := r.data.db.SunoVoice.Update().
		Where(
			sunovoice.IDEQ(id),
			sunovoice.Or(sunovoice.BindLeaseUntilIsNil(), sunovoice.BindLeaseUntilLT(now)),
		).
		SetBindLeaseUntil(until).
		Save(ctx)
	return n == 1, err
}

func (r *sunoVoiceRepo) ReleaseBindLease(ctx context.Context, id uuid.UUID, until time.Time) error {
	_, err := r.data.db.SunoVoice.Update().
		Where(
			sunovoice.IDEQ(id),
			sunovoice.BindLeaseUntilEQ(until),
		).
		ClearBindLeaseUntil().
		Save(ctx)
	return err
}

func (r *sunoVoiceRepo) DeferBindLease(ctx context.Context, id uuid.UUID, held, retryAt time.Time) (bool, error) {
	n, err := r.data.db.SunoVoice.Update().
		Where(
			sunovoice.IDEQ(id),
			sunovoice.BindLeaseUntilEQ(held),
		).
		SetBindLeaseUntil(retryAt).
		AddBindFailureCount(1).
		Save(ctx)
	return n == 1, err
}

func (r *sunoVoiceRepo) HoldBindLease(ctx context.Context, id uuid.UUID, held, until time.Time) (bool, error) {
	n, err := r.data.db.SunoVoice.Update().
		Where(
			sunovoice.IDEQ(id),
			sunovoice.BindLeaseUntilEQ(held),
		).
		SetBindLeaseUntil(until).
		Save(ctx)
	return n == 1, err
}

func (r *sunoVoiceRepo) ResetBindFailures(ctx context.Context, id uuid.UUID) error {
	_, err := r.data.db.SunoVoice.Update().
		Where(
			sunovoice.IDEQ(id),
			sunovoice.BindFailureCountGT(0),
		).
		SetBindFailureCount(0).
		Save(ctx)
	return err
}

func (r *sunoVoiceRepo) ReadyVoiceInstances(ctx context.Context, voiceID uuid.UUID) ([]*biz.SunoVoiceInstance, error) {
	rows, err := r.data.db.SunoVoiceInstance.Query().
		Where(
			sunovoiceinstance.VoiceIDEQ(voiceID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
		).
		Order(ent.Asc(sunovoiceinstance.FieldCreatedAt), ent.Asc(sunovoiceinstance.FieldID)).
		All(ctx)
	return sunoVoiceInstancesToBiz(rows), err
}

func (r *sunoVoiceRepo) ReadyVoiceInstancesOnAccount(ctx context.Context, accountID uuid.UUID) ([]*biz.SunoVoiceInstance, error) {
	rows, err := r.data.db.SunoVoiceInstance.Query().
		Where(
			sunovoiceinstance.AccountIDEQ(accountID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
		).
		Order(ent.Asc(sunovoiceinstance.FieldCreatedAt), ent.Asc(sunovoiceinstance.FieldID)).
		All(ctx)
	return sunoVoiceInstancesToBiz(rows), err
}

func (r *sunoVoiceRepo) VoiceInstances(ctx context.Context, voiceID uuid.UUID) ([]*biz.SunoVoiceInstance, error) {
	rows, err := r.data.db.SunoVoiceInstance.Query().
		Where(sunovoiceinstance.VoiceIDEQ(voiceID)).
		Order(ent.Desc(sunovoiceinstance.FieldGeneration), ent.Desc(sunovoiceinstance.FieldUpdatedAt)).
		All(ctx)
	return sunoVoiceInstancesToBiz(rows), err
}

func (r *sunoVoiceRepo) VoiceInstanceOnAccount(ctx context.Context, voiceID, accountID uuid.UUID) (*biz.SunoVoiceInstance, error) {
	row, err := r.data.db.SunoVoiceInstance.Query().
		Where(
			sunovoiceinstance.VoiceIDEQ(voiceID),
			sunovoiceinstance.AccountIDEQ(accountID),
		).
		Order(ent.Desc(sunovoiceinstance.FieldGeneration)).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sunoVoiceInstanceToBiz(row), nil
}

func (r *sunoVoiceRepo) MarkVoiceInstanceUnavailable(ctx context.Context, instanceID uuid.UUID, reason string, at time.Time) (bool, error) {
	n, err := r.data.db.SunoVoiceInstance.Update().
		Where(
			sunovoiceinstance.IDEQ(instanceID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
		).
		SetStatus(biz.VoiceInstanceUnavailable).
		SetUnavailableReason(reason).
		SetLastCheckedAt(at).
		Save(ctx)
	return n == 1, err
}

func (r *sunoVoiceRepo) RestoreVoiceInstance(ctx context.Context, instanceID uuid.UUID, from string, at time.Time) (*biz.SunoVoiceInstance, error) {
	unavailable := []predicate.SunoVoiceInstance{
		sunovoiceinstance.IDEQ(instanceID),
		sunovoiceinstance.StatusEQ(biz.VoiceInstanceUnavailable),
		sunovoiceinstance.UnavailableReasonEQ(from),
	}
	// An instance never changes voice or account: they are read unlocked,
	// so that the voice row is locked before the instance, as a publish
	// does, and the two never wait on each other.
	row, err := r.data.db.SunoVoiceInstance.Query().Where(unavailable...).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out *biz.SunoVoiceInstance
	err = withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		// Lock the voice row: publishes of one voice go one at a time.
		if _, err := lockRows(r.data.dialect, tx.SunoVoice.Query().Where(sunovoice.IDEQ(row.VoiceID))).Only(ctx); err != nil {
			if ent.IsNotFound(err) {
				return nil
			}
			return err
		}
		taken, err := tx.SunoVoiceInstance.Query().
			Where(
				sunovoiceinstance.VoiceIDEQ(row.VoiceID),
				sunovoiceinstance.AccountIDEQ(row.AccountID),
				sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
			).
			Exist(ctx)
		if err != nil || taken {
			return err
		}
		n, err := tx.SunoVoiceInstance.Update().
			Where(unavailable...).
			SetStatus(biz.VoiceInstanceReady).
			SetUnavailableReason("").
			SetLastCheckedAt(at).
			Save(ctx)
		if err != nil || n == 0 {
			return err
		}
		if _, err := tx.SunoVoice.UpdateOneID(row.VoiceID).SetState(biz.VoiceStateReady).Save(ctx); err != nil {
			return err
		}
		restored, err := tx.SunoVoiceInstance.Get(ctx, instanceID)
		if err != nil {
			return err
		}
		out = sunoVoiceInstanceToBiz(restored)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoVoiceRepo) RetagVoiceInstance(ctx context.Context, instanceID uuid.UUID, from, to string, at time.Time) (bool, error) {
	n, err := r.data.db.SunoVoiceInstance.Update().
		Where(
			sunovoiceinstance.IDEQ(instanceID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceUnavailable),
			sunovoiceinstance.UnavailableReasonEQ(from),
		).
		SetUnavailableReason(to).
		SetLastCheckedAt(at).
		Save(ctx)
	return n == 1, err
}

func (r *sunoVoiceRepo) ClaimStaleEviction(ctx context.Context, instanceID uuid.UUID, before, at time.Time) (bool, error) {
	n, err := r.data.db.SunoVoiceInstance.Update().
		Where(
			sunovoiceinstance.IDEQ(instanceID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceUnavailable),
			sunovoiceinstance.UnavailableReasonEQ(biz.VoiceInstanceEvicting),
			sunovoiceinstance.LastCheckedAtLT(before),
		).
		SetUnavailableReason(biz.VoiceInstanceEvicted).
		SetLastCheckedAt(at).
		Save(ctx)
	return n == 1, err
}

func (r *sunoVoiceRepo) TouchVoiceUsed(ctx context.Context, voiceID uuid.UUID, at time.Time, minInterval time.Duration) error {
	_, err := r.data.db.SunoVoice.Update().
		Where(
			sunovoice.IDEQ(voiceID),
			sunovoice.Or(sunovoice.LastUsedAtIsNil(), sunovoice.LastUsedAtLT(at.Add(-minInterval))),
		).
		SetLastUsedAt(at).
		Save(ctx)
	return err
}

// readyOn matches voices with a ready instance (on the account, when one is
// named; on an account usable at usableAt, when that is set).
func readyOn(accountID *uuid.UUID, usableAt *time.Time) predicate.SunoVoice {
	return predicate.SunoVoice(func(s *sql.Selector) {
		t := sql.Table(sunovoiceinstance.Table)
		sub := sql.Select(t.C(sunovoiceinstance.FieldID)).From(t).Where(sql.And(
			sql.ColumnsEQ(t.C(sunovoiceinstance.FieldVoiceID), s.C(sunovoice.FieldID)),
			sql.EQ(t.C(sunovoiceinstance.FieldStatus), biz.VoiceInstanceReady),
		))
		if accountID != nil {
			sub.Where(sql.EQ(t.C(sunovoiceinstance.FieldAccountID), *accountID))
		}
		if usableAt != nil {
			sub.Where(onUsableAccount(t.C(sunovoiceinstance.FieldAccountID), *usableAt))
		}
		s.Where(sql.Exists(sub))
	})
}

// onUsableAccount matches rows whose account (in column accountCol) is
// active and not cooling down at at: the only accounts a voice copy can be
// evicted on. Copies on other accounts must never fill a sweep batch, or the
// sweep would skip the same ones on every run.
func onUsableAccount(accountCol string, at time.Time) *sql.Predicate {
	a := sql.Table(sunoaccount.Table)
	return sql.Exists(sql.Select(a.C(sunoaccount.FieldID)).From(a).Where(sql.And(
		sql.ColumnsEQ(a.C(sunoaccount.FieldID), accountCol),
		sql.EQ(a.C(sunoaccount.FieldStatus), biz.SunoAccountStatusActive),
		sql.Or(sql.IsNull(a.C(sunoaccount.FieldCooldownUntil)), sql.LTE(a.C(sunoaccount.FieldCooldownUntil), at)),
	)))
}

// leastRecentlyUsed returns up to limit voices whose last activity
// (last_used_at, or created_at when never recorded) is before before and
// that have a ready instance, least recently used first.
func (r *sunoVoiceRepo) leastRecentlyUsed(ctx context.Context, before time.Time, accountID *uuid.UUID, usableAt *time.Time, limit int) ([]uuid.UUID, error) {
	return r.data.db.SunoVoice.Query().
		Where(
			sunovoice.Or(
				sunovoice.LastUsedAtLT(before),
				sunovoice.And(sunovoice.LastUsedAtIsNil(), sunovoice.CreatedAtLT(before)),
			),
			readyOn(accountID, usableAt),
		).
		Order(
			func(s *sql.Selector) {
				s.OrderExpr(sql.ExprFunc(func(b *sql.Builder) {
					b.WriteString("COALESCE(").Ident(s.C(sunovoice.FieldLastUsedAt)).WriteString(", ").Ident(s.C(sunovoice.FieldCreatedAt)).WriteString(") ASC")
				}))
			},
			sunovoice.ByID(),
		).
		Limit(limit).
		IDs(ctx)
}

// readyInstancesOf returns the ready instances of the voices (on the
// account, when one is named) in the voices' order.
func (r *sunoVoiceRepo) readyInstancesOf(ctx context.Context, voiceIDs []uuid.UUID, accountID *uuid.UUID, usableAt *time.Time, limit int) ([]*biz.SunoVoiceInstance, error) {
	if len(voiceIDs) == 0 {
		return nil, nil
	}
	q := r.data.db.SunoVoiceInstance.Query().Where(
		sunovoiceinstance.VoiceIDIn(voiceIDs...),
		sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
	)
	if accountID != nil {
		q = q.Where(sunovoiceinstance.AccountIDEQ(*accountID))
	}
	if usableAt != nil {
		at := *usableAt
		q = q.Where(func(s *sql.Selector) {
			s.Where(onUsableAccount(s.C(sunovoiceinstance.FieldAccountID), at))
		})
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	rank := make(map[uuid.UUID]int, len(voiceIDs))
	for i, id := range voiceIDs {
		rank[id] = i
	}
	sort.SliceStable(rows, func(i, j int) bool { return rank[rows[i].VoiceID] < rank[rows[j].VoiceID] })
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return sunoVoiceInstancesToBiz(rows), nil
}

func (r *sunoVoiceRepo) EvictionCandidatesOnAccount(ctx context.Context, accountID uuid.UUID, idleBefore time.Time, limit int) ([]*biz.SunoVoiceInstance, error) {
	if limit <= 0 {
		return nil, nil
	}
	ids, err := r.leastRecentlyUsed(ctx, idleBefore, &accountID, nil, limit)
	if err != nil {
		return nil, err
	}
	return r.readyInstancesOf(ctx, ids, &accountID, nil, limit)
}

func (r *sunoVoiceRepo) DormantVoiceInstances(ctx context.Context, dormantBefore, now time.Time, limit int) ([]*biz.SunoVoiceInstance, error) {
	if limit <= 0 {
		return nil, nil
	}
	ids, err := r.leastRecentlyUsed(ctx, dormantBefore, nil, &now, limit)
	if err != nil {
		return nil, err
	}
	return r.readyInstancesOf(ctx, ids, nil, &now, limit)
}

func (r *sunoVoiceRepo) PublishVoiceInstance(ctx context.Context, voiceID, accountID uuid.UUID, nativePersonaID, sourceRecordingID string, at time.Time) (*biz.SunoVoiceInstance, error) {
	var out *biz.SunoVoiceInstance
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		// Locking the voice row serialises publishes for one voice.
		if _, err := tx.SunoVoice.Update().
			Where(sunovoice.IDEQ(voiceID)).
			SetState(biz.VoiceStateReady).
			SetErrorMessage("").
			Save(ctx); err != nil {
			return err
		}
		// The voice keeps its copies on other accounts; one on this account
		// gives way to the new persona.
		if _, err := tx.SunoVoiceInstance.Update().
			Where(
				sunovoiceinstance.VoiceIDEQ(voiceID),
				sunovoiceinstance.AccountIDEQ(accountID),
				sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
				sunovoiceinstance.NativePersonaIDNEQ(nativePersonaID),
			).
			SetStatus(biz.VoiceInstanceUnavailable).
			SetUnavailableReason(biz.VoiceInstanceSuperseded).
			Save(ctx); err != nil {
			return err
		}
		generation := 1
		if last, err := tx.SunoVoiceInstance.Query().
			Where(sunovoiceinstance.VoiceIDEQ(voiceID)).
			Order(ent.Desc(sunovoiceinstance.FieldGeneration)).
			First(ctx); err == nil {
			generation = last.Generation + 1
		} else if !ent.IsNotFound(err) {
			return err
		}

		// The persona may already be on record, when the voice was rebuilt
		// on an account it used before. One on record for another voice is
		// left alone: the unique index then fails the publish.
		row, err := tx.SunoVoiceInstance.Query().
			Where(
				sunovoiceinstance.AccountIDEQ(accountID),
				sunovoiceinstance.NativePersonaIDEQ(nativePersonaID),
				sunovoiceinstance.VoiceIDEQ(voiceID),
			).
			Only(ctx)
		switch {
		case err == nil:
			row, err = tx.SunoVoiceInstance.UpdateOne(row).
				SetVoiceID(voiceID).
				SetSourceRecordingID(sourceRecordingID).
				SetStatus(biz.VoiceInstanceReady).
				SetUnavailableReason("").
				SetGeneration(generation).
				SetLastCheckedAt(at).
				Save(ctx)
		case ent.IsNotFound(err):
			row, err = tx.SunoVoiceInstance.Create().
				SetVoiceID(voiceID).
				SetAccountID(accountID).
				SetNativePersonaID(nativePersonaID).
				SetSourceRecordingID(sourceRecordingID).
				SetStatus(biz.VoiceInstanceReady).
				SetGeneration(generation).
				SetLastCheckedAt(at).
				Save(ctx)
		}
		if err != nil {
			return err
		}
		out = sunoVoiceInstanceToBiz(row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func sunoVoiceToBiz(row *ent.SunoVoice) *biz.SunoVoice {
	return &biz.SunoVoice{
		ID:                row.ID,
		APIKeyID:          row.APIKeyID,
		Source:            row.Source,
		RootClipID:        row.RootClipID,
		SourceRecordingID: row.SourceRecordingID,
		SampleObjectKey:   row.SampleObjectKey,
		SampleDurationS:   row.SampleDurationS,
		ImageURL:          row.ImageURL,
		Name:              row.Name,
		Description:       row.Description,
		Language:          row.Language,
		State:             row.State,
		ErrorMessage:      row.ErrorMessage,
		BindLeaseUntil:    row.BindLeaseUntil,
		BindFailureCount:  row.BindFailureCount,
		LastUsedAt:        row.LastUsedAt,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

func sunoVoiceInstanceToBiz(row *ent.SunoVoiceInstance) *biz.SunoVoiceInstance {
	return &biz.SunoVoiceInstance{
		ID:                row.ID,
		VoiceID:           row.VoiceID,
		AccountID:         row.AccountID,
		NativePersonaID:   row.NativePersonaID,
		SourceRecordingID: row.SourceRecordingID,
		Status:            row.Status,
		UnavailableReason: row.UnavailableReason,
		Generation:        row.Generation,
		LastCheckedAt:     row.LastCheckedAt,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

func sunoVoiceInstancesToBiz(rows []*ent.SunoVoiceInstance) []*biz.SunoVoiceInstance {
	out := make([]*biz.SunoVoiceInstance, len(rows))
	for i, row := range rows {
		out[i] = sunoVoiceInstanceToBiz(row)
	}
	return out
}
