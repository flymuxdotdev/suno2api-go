package data

import (
	"context"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

type healthRepo struct {
	data *Data
}

// NewHealthRepo creates a biz.HealthRepo over the shared clients.
func NewHealthRepo(data *Data) biz.HealthRepo {
	return &healthRepo{data: data}
}

func (r *healthRepo) PingDatabase(ctx context.Context) error {
	return r.data.sqlDB.PingContext(ctx)
}

func (r *healthRepo) PingRedis(ctx context.Context) error {
	return r.data.rdb.Ping(ctx).Err()
}
