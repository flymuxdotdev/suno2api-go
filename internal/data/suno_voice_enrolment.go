package data

import (
	"context"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoicephrase"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoicerecording"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunovoiceverification"
	"github.com/google/uuid"
)

type sunoVoiceEnrolmentRepo struct {
	data *Data
}

// NewSunoVoiceEnrolmentRepo creates the Postgres-backed
// biz.SunoVoiceEnrolmentRepo.
func NewSunoVoiceEnrolmentRepo(d *Data) biz.SunoVoiceEnrolmentRepo {
	return &sunoVoiceEnrolmentRepo{data: d}
}

func (r *sunoVoiceEnrolmentRepo) CreateVoiceRecording(ctx context.Context, rec *biz.SunoVoiceRecording) error {
	return r.data.db.SunoVoiceRecording.Create().
		SetID(rec.ID).
		SetAccountID(rec.AccountID).
		SetAPIKeyID(rec.APIKeyID).
		SetKind(rec.Kind).
		SetProcessedClipID(rec.ProcessedClipID).
		SetSampleObjectKey(rec.SampleObjectKey).
		SetVocalStartS(rec.VocalStartS).
		SetVocalEndS(rec.VocalEndS).
		SetNillableVoiceID(rec.VoiceID).
		Exec(ctx)
}

func (r *sunoVoiceEnrolmentRepo) GetVoiceRecording(ctx context.Context, id string) (*biz.SunoVoiceRecording, error) {
	row, err := r.data.db.SunoVoiceRecording.Query().Where(sunovoicerecording.IDEQ(id)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrVoiceRecordingNotFound
	}
	if err != nil {
		return nil, err
	}
	return voiceRecordingToBiz(row), nil
}

func (r *sunoVoiceEnrolmentRepo) LatestOpenSourceVoiceRecording(ctx context.Context, apiKeyID uuid.UUID) (*biz.SunoVoiceRecording, error) {
	row, err := r.data.db.SunoVoiceRecording.Query().
		Where(
			sunovoicerecording.APIKeyIDEQ(apiKeyID),
			sunovoicerecording.KindEQ(biz.VoiceRecordingSource),
			sunovoicerecording.VoiceIDIsNil(),
		).
		Order(ent.Desc(sunovoicerecording.FieldCreatedAt)).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrVoiceRecordingNotFound
	}
	if err != nil {
		return nil, err
	}
	return voiceRecordingToBiz(row), nil
}

func (r *sunoVoiceEnrolmentRepo) OrphanVoiceRecordings(ctx context.Context, before time.Time, limit int) ([]*biz.SunoVoiceRecording, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.data.db.SunoVoiceRecording.Query().
		Where(
			sunovoicerecording.KindEQ(biz.VoiceRecordingSource),
			sunovoicerecording.VoiceIDIsNil(),
			sunovoicerecording.CreatedAtLT(before),
		).
		Order(ent.Asc(sunovoicerecording.FieldCreatedAt)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoVoiceRecording, 0, len(rows))
	for _, row := range rows {
		out = append(out, voiceRecordingToBiz(row))
	}
	return out, nil
}

func (r *sunoVoiceEnrolmentRepo) DeleteVoiceRecording(ctx context.Context, id string) error {
	_, err := r.data.db.SunoVoiceRecording.Delete().Where(sunovoicerecording.IDEQ(id)).Exec(ctx)
	return err
}

// CreateVoicePhrase records a phrase Suno issued. A phrase replaces an
// older one with the same ID, which then counts on another account.
func (r *sunoVoiceEnrolmentRepo) CreateVoicePhrase(ctx context.Context, p *biz.SunoVoicePhraseRecord) error {
	return withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		if _, err := tx.SunoVoicePhrase.Delete().Where(sunovoicephrase.IDEQ(p.ID)).Exec(ctx); err != nil {
			return err
		}
		return tx.SunoVoicePhrase.Create().
			SetID(p.ID).
			SetAccountID(p.AccountID).
			SetAPIKeyID(p.APIKeyID).
			SetLanguage(p.Language).
			SetPhraseText(p.PhraseText).
			Exec(ctx)
	})
}

func (r *sunoVoiceEnrolmentRepo) GetVoicePhrase(ctx context.Context, id string) (*biz.SunoVoicePhraseRecord, error) {
	row, err := r.data.db.SunoVoicePhrase.Query().Where(sunovoicephrase.IDEQ(id)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrVoicePhraseNotFound
	}
	if err != nil {
		return nil, err
	}
	return voicePhraseToBiz(row), nil
}

func (r *sunoVoiceEnrolmentRepo) LatestVoicePhrase(ctx context.Context, apiKeyID uuid.UUID) (*biz.SunoVoicePhraseRecord, error) {
	row, err := r.data.db.SunoVoicePhrase.Query().
		Where(sunovoicephrase.APIKeyIDEQ(apiKeyID)).
		Order(ent.Desc(sunovoicephrase.FieldCreatedAt)).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return voicePhraseToBiz(row), nil
}

func (r *sunoVoiceEnrolmentRepo) ConsumeVoicePhrase(ctx context.Context, id string) error {
	_, err := r.data.db.SunoVoicePhrase.Delete().Where(sunovoicephrase.IDEQ(id)).Exec(ctx)
	return err
}

func (r *sunoVoiceEnrolmentRepo) DeleteVoicePhrasesOlderThan(ctx context.Context, cutOff time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	ids, err := r.data.db.SunoVoicePhrase.Query().
		Where(sunovoicephrase.CreatedAtLT(cutOff)).
		Order(ent.Asc(sunovoicephrase.FieldCreatedAt)).
		Limit(limit).
		IDs(ctx)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	return r.data.db.SunoVoicePhrase.Delete().Where(sunovoicephrase.IDIn(ids...)).Exec(ctx)
}

func (r *sunoVoiceEnrolmentRepo) CreateVoiceVerification(ctx context.Context, v *biz.SunoVoiceVerification) error {
	if v.Status == "" {
		v.Status = biz.VoiceVerificationPending
	}
	return r.data.db.SunoVoiceVerification.Create().
		SetID(v.ID).
		SetAccountID(v.AccountID).
		SetAPIKeyID(v.APIKeyID).
		SetVoiceRecordingID(v.VoiceRecordingID).
		SetVerificationRecordingID(v.VerificationRecordingID).
		SetPhraseID(v.PhraseID).
		SetPhraseText(v.PhraseText).
		SetStatus(v.Status).
		SetRejectionReason(v.RejectionReason).
		SetNillableVoiceID(v.VoiceID).
		Exec(ctx)
}

func (r *sunoVoiceEnrolmentRepo) GetVoiceVerification(ctx context.Context, id string) (*biz.SunoVoiceVerification, error) {
	row, err := r.data.db.SunoVoiceVerification.Query().Where(sunovoiceverification.IDEQ(id)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrVoiceVerificationNotFound
	}
	if err != nil {
		return nil, err
	}
	return voiceVerificationToBiz(row), nil
}

func (r *sunoVoiceEnrolmentRepo) ListVoiceVerifications(ctx context.Context, apiKeyID uuid.UUID, limit int) ([]*biz.SunoVoiceVerification, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.data.db.SunoVoiceVerification.Query().
		Where(sunovoiceverification.APIKeyIDEQ(apiKeyID)).
		Order(ent.Desc(sunovoiceverification.FieldCreatedAt)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoVoiceVerification, 0, len(rows))
	for _, row := range rows {
		out = append(out, voiceVerificationToBiz(row))
	}
	return out, nil
}

func (r *sunoVoiceEnrolmentRepo) RefreshVoiceVerification(ctx context.Context, id, status, rejectionReason string) error {
	_, err := r.data.db.SunoVoiceVerification.Update().
		Where(sunovoiceverification.IDEQ(id)).
		SetStatus(status).
		SetRejectionReason(rejectionReason).
		Save(ctx)
	return err
}

func voiceRecordingToBiz(row *ent.SunoVoiceRecording) *biz.SunoVoiceRecording {
	return &biz.SunoVoiceRecording{
		ID:              row.ID,
		AccountID:       row.AccountID,
		APIKeyID:        row.APIKeyID,
		Kind:            row.Kind,
		ProcessedClipID: row.ProcessedClipID,
		SampleObjectKey: row.SampleObjectKey,
		VocalStartS:     row.VocalStartS,
		VocalEndS:       row.VocalEndS,
		VoiceID:         row.VoiceID,
		CreatedAt:       row.CreatedAt,
	}
}

func voicePhraseToBiz(row *ent.SunoVoicePhrase) *biz.SunoVoicePhraseRecord {
	return &biz.SunoVoicePhraseRecord{
		ID:         row.ID,
		AccountID:  row.AccountID,
		APIKeyID:   row.APIKeyID,
		Language:   row.Language,
		PhraseText: row.PhraseText,
		CreatedAt:  row.CreatedAt,
	}
}

func voiceVerificationToBiz(row *ent.SunoVoiceVerification) *biz.SunoVoiceVerification {
	return &biz.SunoVoiceVerification{
		ID:                      row.ID,
		AccountID:               row.AccountID,
		APIKeyID:                row.APIKeyID,
		VoiceRecordingID:        row.VoiceRecordingID,
		VerificationRecordingID: row.VerificationRecordingID,
		PhraseID:                row.PhraseID,
		PhraseText:              row.PhraseText,
		Status:                  row.Status,
		RejectionReason:         row.RejectionReason,
		VoiceID:                 row.VoiceID,
		CreatedAt:               row.CreatedAt,
	}
}
