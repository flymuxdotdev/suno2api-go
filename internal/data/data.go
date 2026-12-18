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
	local   *memoryState
	jobs    *DBQueue
	dialect string
	db      *ent.Client
	sqlDB   *stdsql.DB
	rdb     redis.UniversalClient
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
	db := ent.NewClient(ent.Driver(entsql.OpenDB(sqlDB.dialect, sqlDB.DB)))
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

	d := &Data{db: db, sqlDB: sqlDB.DB, dialect: sqlDB.dialect, rdb: rdb}
	var stop func()
	if rdb == nil {
		log.Warn("Redis disabled, using database jobs and sessions. Rate limits, caches and account slots apply only to this process. Use a single instance.")
		d.local = newMemoryState(time.Now)
		stop = d.local.start()
		d.jobs = newDBQueue(d)
	}
	cleanup := func() {
		if stop != nil {
			stop()
		}
		log.Info("closing the data resources")
		if err := db.Close(); err != nil {
			log.Error("failed closing the database", "err", err)
		}
		if rdb == nil {
			return
		}
		if err := rdb.Close(); err != nil {
			log.Error("failed closing redis", "err", err)
		}
	}
	return d, cleanup, nil
}

// Database keeps migration metadata with the pool opened from the same source.
type Database struct {
	*stdsql.DB
	dialect string
	path    string // canonical SQLite file path, empty for memory and Postgres
}

// OpenDB is shared by NewData and the standalone migrate command.
func OpenDB(c *conf.Data_Database) (*Database, error) {
	name, err := resolveDialect(c)
	if err != nil {
		return nil, err
	}
	if name == dialect.SQLite {
		return openSQLite(c.GetSource())
	}
	db, err := stdsql.Open("pgx", normalizeScheme(c.GetSource()))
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
	return &Database{DB: db, dialect: name}, nil
}
