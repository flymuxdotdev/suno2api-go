package data

import (
	"context"
	"fmt"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/aceupload"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type aceUploadRepo struct {
	data *Data
}

// NewAceUploadRepo constructs the Postgres-backed AceUploadRepo.
func NewAceUploadRepo(d *Data) biz.AceUploadRepo {
	return &aceUploadRepo{data: d}
}

func (r *aceUploadRepo) Create(ctx context.Context, u *biz.AceUpload) error {
	if u == nil {
		return nil
	}
	id := u.ID
	if id == uuid.Nil {
		id = uuid.New()
		u.ID = id
	}
	status := u.Status
	if status == "" {
		status = biz.AceUploadStatusProcessing
	}
	kind := u.Kind
	if kind == "" {
		kind = biz.AceUploadKindAudio
	}
	row, err := r.data.db.AceUpload.Create().
		SetID(id).
		SetAPIKeyID(u.APIKeyID).
		SetAccountID(u.AccountID).
		SetKind(kind).
		SetStatus(status).
		SetFilename(u.Filename).
		SetTitle(u.Title).
		SetContentType(u.ContentType).
		SetSize(u.Size).
		SetUpstreamID(u.UpstreamID).
		SetUpstreamURL(u.UpstreamURL).
		SetObjectKey(u.ObjectKey).
		SetNillableDuration(u.Duration).
		SetLyrics(u.Lyrics).
		SetAbc(u.ABC).
		SetErrorMessage(u.ErrorMessage).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("create ace upload: %w", err)
	}
	u.CreatedAt = row.CreatedAt
	u.UpdatedAt = row.UpdatedAt
	return nil
}

func (r *aceUploadRepo) Get(ctx context.Context, id uuid.UUID) (*biz.AceUpload, error) {
	row, err := r.data.db.AceUpload.Query().Where(aceupload.IDEQ(id)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrAceUploadNotFound
	}
	if err != nil {
		return nil, err
	}
	return aceUploadToBiz(row), nil
}

func (r *aceUploadRepo) GetByUpstreamID(ctx context.Context, upstreamID string) (*biz.AceUpload, error) {
	row, err := r.data.db.AceUpload.Query().
		Where(aceupload.UpstreamIDEQ(upstreamID)).
		Order(aceupload.ByCreatedAt(sql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrAceUploadNotFound
	}
	if err != nil {
		return nil, err
	}
	return aceUploadToBiz(row), nil
}

func (r *aceUploadRepo) Update(ctx context.Context, id uuid.UUID, upd biz.AceUploadUpdate) (*biz.AceUpload, error) {
	q := r.data.db.AceUpload.UpdateOneID(id)
	if upd.Status != "" {
		q.SetStatus(upd.Status)
	}
	if upd.UpstreamID != nil {
		q.SetUpstreamID(*upd.UpstreamID)
	}
	if upd.UpstreamURL != nil {
		q.SetUpstreamURL(*upd.UpstreamURL)
	}
	if upd.ObjectKey != nil {
		q.SetObjectKey(*upd.ObjectKey)
	}
	if upd.Title != nil {
		q.SetTitle(*upd.Title)
	}
	if upd.Duration != nil {
		q.SetDuration(*upd.Duration)
	}
	if upd.Lyrics != nil {
		q.SetLyrics(*upd.Lyrics)
	}
	if upd.ABC != nil {
		q.SetAbc(*upd.ABC)
	}
	if upd.ErrorMessage != nil {
		q.SetErrorMessage(*upd.ErrorMessage)
	}
	row, err := q.Save(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrAceUploadNotFound
	}
	if err != nil {
		return nil, err
	}
	return aceUploadToBiz(row), nil
}

func aceUploadToBiz(row *ent.AceUpload) *biz.AceUpload {
	return &biz.AceUpload{
		ID:           row.ID,
		APIKeyID:     row.APIKeyID,
		AccountID:    row.AccountID,
		Kind:         row.Kind,
		Status:       row.Status,
		Filename:     row.Filename,
		Title:        row.Title,
		ContentType:  row.ContentType,
		Size:         row.Size,
		UpstreamID:   row.UpstreamID,
		UpstreamURL:  row.UpstreamURL,
		ObjectKey:    row.ObjectKey,
		Duration:     row.Duration,
		Lyrics:       row.Lyrics,
		ABC:          row.Abc,
		ErrorMessage: row.ErrorMessage,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}
