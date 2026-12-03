package data

import (
	"context"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunofile"
)

type sunoFileRepo struct {
	data *Data
}

// NewSunoFileRepo creates the Postgres-backed biz.SunoFileRepo.
func NewSunoFileRepo(d *Data) biz.SunoFileRepo {
	return &sunoFileRepo{data: d}
}

func (r *sunoFileRepo) Create(ctx context.Context, f *biz.SunoFile) error {
	q := r.data.db.SunoFile.Create().
		SetID(f.ID).
		SetCreatedByKeyID(f.CreatedByKeyID).
		SetStatus(f.Status).
		SetSource(f.Source).
		SetFilename(f.Filename).
		SetSize(f.Size).
		SetObjectKey(f.ObjectKey).
		SetSourceHost(f.SourceHost).
		SetNillableUploadExpiresAt(f.UploadExpiresAt)
	if !f.CreatedAt.IsZero() {
		q.SetCreatedAt(f.CreatedAt).SetUpdatedAt(f.CreatedAt)
	}
	row, err := q.Save(ctx)
	if err != nil {
		return err
	}
	f.CreatedAt, f.UpdatedAt = row.CreatedAt, row.UpdatedAt
	return nil
}

func (r *sunoFileRepo) Get(ctx context.Context, id uuid.UUID) (*biz.SunoFile, error) {
	row, err := r.data.db.SunoFile.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, biz.ErrSunoFileNotFound
	}
	if err != nil {
		return nil, err
	}
	return sunoFileToBiz(row), nil
}

func (r *sunoFileRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.data.db.SunoFile.Delete().Where(sunofile.IDEQ(id)).Exec(ctx)
	return err
}

func (r *sunoFileRepo) UpdateStatus(ctx context.Context, id uuid.UUID, from string, upd biz.SunoFileUpdate) (bool, error) {
	q := r.data.db.SunoFile.Update().Where(sunofile.IDEQ(id), sunofile.StatusEQ(from))
	if upd.Status != "" {
		q.SetStatus(upd.Status)
	}
	if upd.Size != nil {
		q.SetSize(*upd.Size)
	}
	if upd.Filename != nil {
		q.SetFilename(*upd.Filename)
	}
	if upd.ErrorCode != nil {
		q.SetErrorCode(*upd.ErrorCode)
	}
	if upd.ErrorMessage != nil {
		q.SetErrorMessage(*upd.ErrorMessage)
	}
	n, err := q.Save(ctx)
	return n == 1, err
}

func (r *sunoFileRepo) TouchUsed(ctx context.Context, id uuid.UUID, at time.Time, minInterval time.Duration) error {
	_, err := r.data.db.SunoFile.Update().
		Where(
			sunofile.IDEQ(id),
			sunofile.Or(sunofile.LastUsedAtIsNil(), sunofile.LastUsedAtLT(at.Add(-minInterval))),
		).
		SetLastUsedAt(at).
		Save(ctx)
	return err
}

func (r *sunoFileRepo) ListPurgeable(ctx context.Context, now, errorBefore time.Time, idleBefore *time.Time, limit int) ([]*biz.SunoFile, error) {
	if limit <= 0 {
		return nil, nil
	}
	preds := []*sql.Predicate{
		sql.And(
			sql.EQ(sunofile.FieldStatus, biz.SunoFileAwaitingUpload),
			sql.LT(sunofile.FieldUploadExpiresAt, now),
		),
		sql.And(
			sql.EQ(sunofile.FieldStatus, biz.SunoFileError),
			sql.LT(sunofile.FieldUpdatedAt, errorBefore),
		),
	}
	if idleBefore != nil {
		before := *idleBefore
		preds = append(preds, sql.And(
			sql.EQ(sunofile.FieldStatus, biz.SunoFileReady),
			sql.P(func(b *sql.Builder) {
				b.WriteString("COALESCE(").Ident(sunofile.FieldLastUsedAt).WriteString(", ").Ident(sunofile.FieldCreatedAt).WriteString(") < ").Arg(before)
			}),
		))
	}
	rows, err := r.data.db.SunoFile.Query().
		Where(func(s *sql.Selector) { s.Where(sql.Or(preds...)) }).
		Order(ent.Asc(sunofile.FieldUpdatedAt), ent.Asc(sunofile.FieldID)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return sunoFilesToBiz(rows), nil
}

func (r *sunoFileRepo) ListExpiredUploads(ctx context.Context, since, now time.Time, limit int) ([]*biz.SunoFile, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := r.data.db.SunoFile.Query().
		Where(
			sunofile.SourceEQ(biz.SunoFileSourcePresigned),
			sunofile.StatusNEQ(biz.SunoFileAwaitingUpload),
			sunofile.UploadExpiresAtGTE(since),
			sunofile.UploadExpiresAtLT(now),
		).
		Order(ent.Asc(sunofile.FieldUploadExpiresAt)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return sunoFilesToBiz(rows), nil
}

func sunoFilesToBiz(rows []*ent.SunoFile) []*biz.SunoFile {
	out := make([]*biz.SunoFile, 0, len(rows))
	for _, row := range rows {
		out = append(out, sunoFileToBiz(row))
	}
	return out
}

func sunoFileToBiz(row *ent.SunoFile) *biz.SunoFile {
	return &biz.SunoFile{
		ID:              row.ID,
		CreatedByKeyID:  row.CreatedByKeyID,
		Status:          row.Status,
		Source:          row.Source,
		Filename:        row.Filename,
		Size:            row.Size,
		ObjectKey:       row.ObjectKey,
		SourceHost:      row.SourceHost,
		ErrorCode:       row.ErrorCode,
		ErrorMessage:    row.ErrorMessage,
		LastUsedAt:      row.LastUsedAt,
		UploadExpiresAt: row.UploadExpiresAt,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
	}
}
