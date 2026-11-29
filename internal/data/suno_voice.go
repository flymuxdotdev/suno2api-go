package data

import (
	"context"
	"errors"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoice"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoiceinstance"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoicephrase"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoicerecording"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoiceverification"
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

func (r *sunoVoiceRepo) ReadyVoiceInstance(ctx context.Context, voiceID uuid.UUID) (*biz.SunoVoiceInstance, error) {
	row, err := r.data.db.SunoVoiceInstance.Query().
		Where(
			sunovoiceinstance.VoiceIDEQ(voiceID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
		).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sunoVoiceInstanceToBiz(row), nil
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

func (r *sunoVoiceRepo) MarkVoiceInstanceUnavailable(ctx context.Context, instanceID uuid.UUID, reason string, at time.Time) error {
	_, err := r.data.db.SunoVoiceInstance.Update().
		Where(
			sunovoiceinstance.IDEQ(instanceID),
			sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
		).
		SetStatus(biz.VoiceInstanceUnavailable).
		SetUnavailableReason(reason).
		SetLastCheckedAt(at).
		Save(ctx)
	return err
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
		if _, err := tx.SunoVoiceInstance.Update().
			Where(
				sunovoiceinstance.VoiceIDEQ(voiceID),
				sunovoiceinstance.StatusEQ(biz.VoiceInstanceReady),
			).
			SetStatus(biz.VoiceInstanceUnavailable).
			SetUnavailableReason("superseded").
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
