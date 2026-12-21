package data

import (
	"context"
	"slices"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoaccount"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoapikey"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunogroup"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type sunoGroupRepo struct {
	data *Data
}

// NewSunoGroupRepo creates a biz.SunoGroupRepo backed by PostgreSQL (ent).
func NewSunoGroupRepo(d *Data) biz.SunoGroupRepo {
	return &sunoGroupRepo{data: d}
}

func (r *sunoGroupRepo) List(ctx context.Context) ([]*biz.SunoGroup, error) {
	rows, err := r.data.db.SunoGroup.Query().
		Order(sunogroup.ByCreatedAt(sql.OrderAsc()), sunogroup.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, err
	}

	counts, err := r.accountCounts(ctx)
	if err != nil {
		return nil, err
	}
	keyCounts, err := r.keyCounts(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]*biz.SunoGroup, len(rows))
	for i, row := range rows {
		g := sunoGroupToBiz(row)
		g.AccountCount = counts[row.ID]
		g.KeyCount = keyCounts[row.ID]
		out[i] = g
	}
	return out, nil
}

func (r *sunoGroupRepo) Get(ctx context.Context, id uuid.UUID) (*biz.SunoGroup, error) {
	row, err := r.data.db.SunoGroup.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoGroupNotFound
		}
		return nil, err
	}
	return sunoGroupToBiz(row), nil
}

func (r *sunoGroupRepo) Create(ctx context.Context, in biz.SunoGroupInput) (*biz.SunoGroup, error) {
	row, err := r.data.db.SunoGroup.Create().
		SetName(in.Name).
		SetDescription(in.Description).
		SetDispatch(in.Dispatch).
		SetPriorityOrder(in.PriorityOrder).
		SetModels(slices.Clone(in.Models)).
		SetAllowedTiers(slices.Clone(in.AllowedTiers)).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, biz.ErrSunoGroupNameTaken
		}
		return nil, err
	}
	return sunoGroupToBiz(row), nil
}

func (r *sunoGroupRepo) Update(ctx context.Context, id uuid.UUID, in biz.SunoGroupInput) (*biz.SunoGroup, error) {
	row, err := r.data.db.SunoGroup.UpdateOneID(id).
		SetName(in.Name).
		SetDescription(in.Description).
		SetDispatch(in.Dispatch).
		SetPriorityOrder(in.PriorityOrder).
		SetModels(slices.Clone(in.Models)).
		SetAllowedTiers(slices.Clone(in.AllowedTiers)).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoGroupNotFound
		}
		if ent.IsConstraintError(err) {
			return nil, biz.ErrSunoGroupNameTaken
		}
		return nil, err
	}
	g := sunoGroupToBiz(row)
	if count, cerr := r.data.db.SunoAccount.Query().Where(sunoaccount.GroupIDEQ(id)).Count(ctx); cerr == nil {
		g.AccountCount = count
	}
	if count, cerr := r.data.db.SunoAPIKey.Query().Where(sunoapikey.GroupIDEQ(id)).Count(ctx); cerr == nil {
		g.KeyCount = count
	}
	return g, nil
}

func (r *sunoGroupRepo) Delete(ctx context.Context, ids []uuid.UUID) (int, error) {
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// Unbind accounts and API keys referencing any deleted group.
	if err := tx.SunoAccount.Update().
		Where(sunoaccount.GroupIDIn(ids...)).
		ClearGroupID().
		Exec(ctx); err != nil {
		return 0, err
	}
	if err := tx.SunoAPIKey.Update().
		Where(sunoapikey.GroupIDIn(ids...)).
		ClearGroupID().
		Exec(ctx); err != nil {
		return 0, err
	}

	deleted, err := tx.SunoGroup.Delete().
		Where(sunogroup.IDIn(ids...)).
		Exec(ctx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (r *sunoGroupRepo) accountCounts(ctx context.Context) (map[uuid.UUID]int, error) {
	var rows []struct {
		GroupID *uuid.UUID `json:"group_id"`
		Count   int        `json:"count"`
	}
	err := r.data.db.SunoAccount.Query().
		Where(sunoaccount.GroupIDNotNil()).
		GroupBy(sunoaccount.FieldGroupID).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]int, len(rows))
	for _, row := range rows {
		if row.GroupID != nil {
			out[*row.GroupID] = row.Count
		}
	}
	return out, nil
}

func (r *sunoGroupRepo) keyCounts(ctx context.Context) (map[uuid.UUID]int, error) {
	var rows []struct {
		GroupID *uuid.UUID `json:"group_id"`
		Count   int        `json:"count"`
	}
	err := r.data.db.SunoAPIKey.Query().
		Where(sunoapikey.GroupIDNotNil()).
		GroupBy(sunoapikey.FieldGroupID).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]int, len(rows))
	for _, row := range rows {
		if row.GroupID != nil {
			out[*row.GroupID] = row.Count
		}
	}
	return out, nil
}

func sunoGroupToBiz(row *ent.SunoGroup) *biz.SunoGroup {
	models := row.Models
	if models == nil {
		models = []string{}
	}
	allowedTiers := row.AllowedTiers
	if allowedTiers == nil {
		allowedTiers = []string{}
	}
	return &biz.SunoGroup{
		ID:            row.ID,
		Name:          row.Name,
		Description:   row.Description,
		Dispatch:      row.Dispatch,
		PriorityOrder: row.PriorityOrder,
		Models:        slices.Clone(models),
		AllowedTiers:  slices.Clone(allowedTiers),
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}
}
