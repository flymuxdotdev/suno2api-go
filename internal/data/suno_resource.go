package data

import (
	"context"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoresource"

	"entgo.io/ent/dialect/sql"
)

type sunoResourceRepo struct {
	data *Data
}

// NewSunoResourceRepo creates a Postgres-backed biz.SunoResourceRepo.
func NewSunoResourceRepo(d *Data) biz.SunoResourceRepo {
	return &sunoResourceRepo{data: d}
}

func (r *sunoResourceRepo) UpsertMany(ctx context.Context, items []biz.SunoResource) error {
	if len(items) == 0 {
		return nil
	}
	builders := make([]*ent.SunoResourceCreate, 0, len(items))
	for _, it := range items {
		builders = append(builders, r.data.db.SunoResource.Create().
			SetResourceType(it.ResourceType).
			SetResourceID(it.ResourceID).
			SetAccountID(it.AccountID).
			SetAPIKeyID(it.APIKeyID))
	}
	return r.data.db.SunoResource.CreateBulk(builders...).
		OnConflict(sql.ConflictColumns(sunoresource.FieldResourceType, sunoresource.FieldResourceID)).
		DoNothing().
		Exec(ctx)
}

func (r *sunoResourceRepo) Get(ctx context.Context, resourceType, resourceID string) (*biz.SunoResource, error) {
	row, err := r.data.db.SunoResource.Query().
		Where(
			sunoresource.ResourceTypeEQ(resourceType),
			sunoresource.ResourceIDEQ(resourceID),
		).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &biz.SunoResource{
		ID:           row.ID,
		ResourceType: row.ResourceType,
		ResourceID:   row.ResourceID,
		AccountID:    row.AccountID,
		APIKeyID:     row.APIKeyID,
		CreatedAt:    row.CreatedAt,
	}, nil
}
