package data

import (
	"context"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/adminapikey"

	"github.com/google/uuid"
)

type adminAPIKeyRepo struct {
	data *Data
}

// NewAdminAPIKeyRepo returns a Postgres-backed biz.AdminAPIKeyRepo.
func NewAdminAPIKeyRepo(d *Data) biz.AdminAPIKeyRepo {
	return &adminAPIKeyRepo{data: d}
}

func adminAPIKeyToBiz(e *ent.AdminAPIKey) *biz.AdminAPIKey {
	if e == nil {
		return nil
	}
	return &biz.AdminAPIKey{
		ID:         e.ID,
		UserID:     e.UserID,
		Name:       e.Name,
		KeyHash:    e.KeyHash,
		MaskedKey:  e.MaskedKey,
		ExpiresAt:  e.ExpiresAt,
		LastUsedAt: e.LastUsedAt,
		CreatedAt:  e.CreatedAt,
	}
}

func (r *adminAPIKeyRepo) ListByUser(ctx context.Context, userID uuid.UUID) ([]*biz.AdminAPIKey, error) {
	rows, err := r.data.db.AdminAPIKey.Query().
		Where(adminapikey.UserIDEQ(userID)).
		Order(ent.Desc(adminapikey.FieldCreatedAt)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.AdminAPIKey, len(rows))
	for i, row := range rows {
		out[i] = adminAPIKeyToBiz(row)
	}
	return out, nil
}

func (r *adminAPIKeyRepo) GetByHash(ctx context.Context, keyHash string) (*biz.AdminAPIKey, error) {
	row, err := r.data.db.AdminAPIKey.Query().
		Where(adminapikey.KeyHashEQ(keyHash)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrAdminAPIKeyNotFound
	}
	if err != nil {
		return nil, err
	}
	return adminAPIKeyToBiz(row), nil
}

func (r *adminAPIKeyRepo) Create(ctx context.Context, key *biz.AdminAPIKey) (*biz.AdminAPIKey, error) {
	q := r.data.db.AdminAPIKey.Create().
		SetUserID(key.UserID).
		SetName(key.Name).
		SetKeyHash(key.KeyHash).
		SetMaskedKey(key.MaskedKey)
	if key.ExpiresAt != nil {
		q.SetExpiresAt(*key.ExpiresAt)
	}
	row, err := q.Save(ctx)
	if err != nil {
		return nil, err
	}
	return adminAPIKeyToBiz(row), nil
}

func (r *adminAPIKeyRepo) TouchLastUsed(ctx context.Context, id uuid.UUID, at time.Time) error {
	return r.data.db.AdminAPIKey.UpdateOneID(id).SetLastUsedAt(at).Exec(ctx)
}

func (r *adminAPIKeyRepo) DeleteByUser(ctx context.Context, userID, id uuid.UUID) error {
	n, err := r.data.db.AdminAPIKey.Delete().
		Where(adminapikey.IDEQ(id), adminapikey.UserIDEQ(userID)).
		Exec(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return biz.ErrAdminAPIKeyNotFound
	}
	return nil
}

func (r *adminAPIKeyRepo) DeleteAllByUser(ctx context.Context, userID uuid.UUID) error {
	_, err := r.data.db.AdminAPIKey.Delete().
		Where(adminapikey.UserIDEQ(userID)).
		Exec(ctx)
	return err
}
