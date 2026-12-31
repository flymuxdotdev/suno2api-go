package data

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/systemsetting"
)

type settingRepo struct {
	data *Data
}

// NewSettingRepo creates a biz.SettingRepo backed by ent.
func NewSettingRepo(data *Data) biz.SettingRepo {
	return &settingRepo{data: data}
}

func (r *settingRepo) Load(ctx context.Context, key string, v any) (bool, error) {
	po, err := r.data.db.SystemSetting.Get(ctx, key)
	if ent.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Fields missing from an older document keep the defaults v holds.
	return true, json.Unmarshal(po.Value, v)
}

func (r *settingRepo) Save(ctx context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.data.db.SystemSetting.Create().
		SetID(key).
		SetValue(raw).
		OnConflictColumns(systemsetting.FieldID).
		UpdateNewValues().
		Exec(ctx)
}

func isNoRows(err error) bool {
	return errors.Is(err, stdsql.ErrNoRows)
}
