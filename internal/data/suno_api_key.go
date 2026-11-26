package data

import (
	"context"
	"slices"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunoapikey"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunogroup"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type sunoAPIKeyRepo struct {
	data *Data
}

// NewSunoAPIKeyRepo creates a biz.SunoAPIKeyRepo backed by PostgreSQL (ent).
func NewSunoAPIKeyRepo(d *Data) biz.SunoAPIKeyRepo {
	return &sunoAPIKeyRepo{data: d}
}

func (r *sunoAPIKeyRepo) List(ctx context.Context) ([]*biz.SunoAPIKey, error) {
	rows, err := r.data.db.SunoAPIKey.Query().
		Order(sunoapikey.ByCreatedAt(sql.OrderDesc()), sunoapikey.ByID(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoAPIKey, len(rows))
	for i, row := range rows {
		out[i] = sunoAPIKeyToBiz(row)
	}
	if err := r.attachGroupNames(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAPIKeyRepo) Get(ctx context.Context, id uuid.UUID) (*biz.SunoAPIKey, error) {
	row, err := r.data.db.SunoAPIKey.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAPIKeyNotFound
		}
		return nil, err
	}
	out := sunoAPIKeyToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAPIKey{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAPIKeyRepo) GetByHash(ctx context.Context, keyHash string) (*biz.SunoAPIKey, error) {
	row, err := r.data.db.SunoAPIKey.Query().
		Where(sunoapikey.KeyHashEQ(keyHash)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAPIKeyNotFound
		}
		return nil, err
	}
	out := sunoAPIKeyToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAPIKey{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAPIKeyRepo) Create(ctx context.Context, in biz.SunoAPIKeyInput, keyHash, maskedKey string) (*biz.SunoAPIKey, error) {
	if in.GroupID != nil {
		exists, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDEQ(*in.GroupID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, biz.ErrSunoGroupNotFound
		}
	}
	row, err := r.data.db.SunoAPIKey.Create().
		SetName(in.Name).
		SetDescription(in.Description).
		SetKeyHash(keyHash).
		SetMaskedKey(maskedKey).
		SetDisabled(false).
		SetNillableGroupID(in.GroupID).
		SetBillingMode(in.BillingMode).
		SetNillableCreditLimit(in.CreditLimit).
		SetNillableCallLimit(in.CallLimit).
		Save(ctx)
	if err != nil {
		return nil, err
	}
	out := sunoAPIKeyToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAPIKey{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAPIKeyRepo) Update(ctx context.Context, id uuid.UUID, in biz.SunoAPIKeyInput) (*biz.SunoAPIKey, error) {
	if in.GroupID != nil {
		exists, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDEQ(*in.GroupID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, biz.ErrSunoGroupNotFound
		}
	}
	b := r.data.db.SunoAPIKey.UpdateOneID(id).
		SetName(in.Name).
		SetDescription(in.Description).
		SetBillingMode(in.BillingMode)

	if in.GroupID != nil {
		b.SetGroupID(*in.GroupID)
	} else {
		b.ClearGroupID()
	}
	if in.CreditLimit != nil {
		b.SetCreditLimit(*in.CreditLimit)
	} else {
		b.ClearCreditLimit()
	}
	if in.CallLimit != nil {
		b.SetCallLimit(*in.CallLimit)
	} else {
		b.ClearCallLimit()
	}

	row, err := b.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAPIKeyNotFound
		}
		return nil, err
	}
	out := sunoAPIKeyToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAPIKey{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAPIKeyRepo) Rotate(ctx context.Context, id uuid.UUID, keyHash, maskedKey string) (*biz.SunoAPIKey, error) {
	row, err := r.data.db.SunoAPIKey.UpdateOneID(id).
		SetKeyHash(keyHash).
		SetMaskedKey(maskedKey).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAPIKeyNotFound
		}
		return nil, err
	}
	return sunoAPIKeyToBiz(row), nil
}

func (r *sunoAPIKeyRepo) SetDisabled(ctx context.Context, ids []uuid.UUID, disabled bool) (int, error) {
	return r.data.db.SunoAPIKey.Update().
		Where(sunoapikey.IDIn(ids...)).
		SetDisabled(disabled).
		Save(ctx)
}

func (r *sunoAPIKeyRepo) ResetStats(ctx context.Context, ids []uuid.UUID) (int, error) {
	return r.data.db.SunoAPIKey.Update().
		Where(sunoapikey.IDIn(ids...)).
		SetTotalCalls(0).
		SetSuccessfulCalls(0).
		SetSongs(0).
		SetCredits(0).
		Save(ctx)
}

func (r *sunoAPIKeyRepo) RecordUsage(ctx context.Context, id uuid.UUID, success bool, songs, credits int64, at time.Time) error {
	b := r.data.db.SunoAPIKey.UpdateOneID(id).
		AddTotalCalls(1).
		SetLastUsedAt(at)
	if success {
		b.AddSuccessfulCalls(1)
	}
	if songs > 0 {
		b.AddSongs(songs)
	}
	if credits > 0 {
		b.AddCredits(credits)
	}
	err := b.Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAPIKeyNotFound
	}
	return err
}

func (r *sunoAPIKeyRepo) ReserveQuota(ctx context.Context, id uuid.UUID, credits int64, at time.Time) (bool, error) {
	if credits < 0 {
		credits = 0
	}
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	row, err := tx.SunoAPIKey.Query().
		Where(sunoapikey.IDEQ(id)).
		ForUpdate().
		Only(ctx)
	if ent.IsNotFound(err) {
		return false, biz.ErrSunoAPIKeyNotFound
	}
	if err != nil {
		return false, err
	}
	if row.Disabled {
		return false, nil
	}

	upd := tx.SunoAPIKey.UpdateOneID(id).
		AddTotalCalls(1).
		SetLastUsedAt(at)
	if row.BillingMode == biz.SunoKeyBillingCalls {
		if row.CallLimit != nil && row.SuccessfulCalls+1 > *row.CallLimit {
			return false, nil
		}
		upd.AddSuccessfulCalls(1)
	} else {
		if row.CreditLimit != nil {
			if (credits > 0 && row.Credits+credits > *row.CreditLimit) || (credits == 0 && row.Credits >= *row.CreditLimit) {
				return false, nil
			}
		}
		if credits > 0 {
			upd.AddCredits(credits)
		}
	}
	if err := upd.Exec(ctx); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (r *sunoAPIKeyRepo) AdjustUsage(ctx context.Context, id uuid.UUID, deltaTotalCalls, deltaSuccessCalls, deltaSongs, deltaCredits int64, at time.Time) error {
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	row, err := tx.SunoAPIKey.Query().
		Where(sunoapikey.IDEQ(id)).
		ForUpdate().
		Only(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAPIKeyNotFound
	}
	if err != nil {
		return err
	}

	clampNonNeg := func(cur, delta int64) int64 {
		next := cur + delta
		if next < 0 {
			return 0
		}
		return next
	}
	upd := tx.SunoAPIKey.UpdateOneID(id).
		SetTotalCalls(clampNonNeg(row.TotalCalls, deltaTotalCalls)).
		SetSuccessfulCalls(clampNonNeg(row.SuccessfulCalls, deltaSuccessCalls)).
		SetSongs(clampNonNeg(row.Songs, deltaSongs)).
		SetCredits(clampNonNeg(row.Credits, deltaCredits))
	if !at.IsZero() {
		upd.SetLastUsedAt(at)
	}
	if err := upd.Exec(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *sunoAPIKeyRepo) Delete(ctx context.Context, ids []uuid.UUID) (int, error) {
	return r.data.db.SunoAPIKey.Delete().
		Where(sunoapikey.IDIn(ids...)).
		Exec(ctx)
}

func (r *sunoAPIKeyRepo) attachGroupNames(ctx context.Context, keys []*biz.SunoAPIKey) error {
	ids := make([]uuid.UUID, 0, len(keys))
	for _, k := range keys {
		if k.GroupID != nil && !slices.Contains(ids, *k.GroupID) {
			ids = append(ids, *k.GroupID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	groups, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDIn(ids...)).All(ctx)
	if err != nil {
		return err
	}
	names := make(map[uuid.UUID]string, len(groups))
	for _, g := range groups {
		names[g.ID] = g.Name
	}
	for _, k := range keys {
		if k.GroupID != nil {
			k.GroupName = names[*k.GroupID]
		}
	}
	return nil
}

func sunoAPIKeyToBiz(row *ent.SunoAPIKey) *biz.SunoAPIKey {
	return &biz.SunoAPIKey{
		ID:              row.ID,
		Name:            row.Name,
		Description:     row.Description,
		MaskedKey:       row.MaskedKey,
		Disabled:        row.Disabled,
		GroupID:         row.GroupID,
		BillingMode:     row.BillingMode,
		CreditLimit:     row.CreditLimit,
		CallLimit:       row.CallLimit,
		TotalCalls:      row.TotalCalls,
		SuccessfulCalls: row.SuccessfulCalls,
		Songs:           row.Songs,
		Credits:         row.Credits,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
		LastUsedAt:      row.LastUsedAt,
	}
}
