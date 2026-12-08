package data

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/go-kratos/kratos/v3/log"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
)

// RedisClient exposes the shared Redis client to the background worker,
// which needs it to build its asynq server. Repos use Data directly.
func RedisClient(d *Data) redis.UniversalClient { return d.rdb }

// Data holds the long-lived storage clients shared by repos.
type Data struct {
	db    *ent.Client
	sqlDB *stdsql.DB
	rdb   redis.UniversalClient
}

// NewData opens the database and Redis clients and returns them with a
// cleanup function. Both are pinged so a misconfigured deployment fails at
// startup rather than on the first request.
func NewData(c *conf.Data) (*Data, func(), error) {
	ctx := context.Background()
	sqlDB, err := OpenDB(c.GetDatabase())
	if err != nil {
		return nil, nil, err
	}
	if c.GetDatabase().GetAutoMigrate() {
		if err := Migrate(ctx, sqlDB); err != nil {
			sqlDB.Close()
			return nil, nil, err
		}
	}
	db := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, sqlDB)))
	if c.GetDatabase().GetDebug() {
		db = db.Debug()
	}
	if err := ensureIAM(ctx, db); err != nil {
		db.Close()
		return nil, nil, fmt.Errorf("data: built-in roles: %w", err)
	}

	rdb, err := newRedis(ctx, c.GetRedis())
	if err != nil {
		db.Close()
		return nil, nil, err
	}

	cleanup := func() {
		log.Info("closing the data resources")
		if err := db.Close(); err != nil {
			log.Error("failed closing the database", "err", err)
		}
		if err := rdb.Close(); err != nil {
			log.Error("failed closing redis", "err", err)
		}
	}
	return &Data{db: db, sqlDB: sqlDB, rdb: rdb}, cleanup, nil
}

// OpenDB opens and pings the Postgres database. It is exported for the
// `migrate` command, which needs the database without the rest of Data.
func OpenDB(c *conf.Data_Database) (*stdsql.DB, error) {
	if driver := c.GetDriver(); driver != "" && driver != dialect.Postgres {
		return nil, fmt.Errorf("data: unsupported database driver %q, want %q", driver, dialect.Postgres)
	}
	db, err := stdsql.Open("pgx", c.GetSource())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(50)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
	pingCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("data: connect to postgres: %w", err)
	}
	return db, nil
}
