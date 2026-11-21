package data

import (
	"context"
	stdsql "database/sql"
	"fmt"

	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/data/ent"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/wire"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
)

// ProviderSet is data providers.
var ProviderSet = wire.NewSet(NewData, NewTodoRepo, NewMailer, NewObjectStore,
	NewUserRepo, NewRoleRepo, NewSettingRepo, NewAuthStateRepo, NewHealthRepo,
	NewMailQueue, NewOIDCProvider, NewCaptchaProvider, NewObjectStorageTester,
	NewSunoAccountRepo, NewSunoAccountStateRepo,
	NewSunoOAuthClient, NewSunoMCPClient, NewSunoGroupRepo, NewSunoProxyRepo, NewSunoProxyProber, NewSunoAPIKeyRepo,
	NewSunoResourceRepo, NewSunoUsageLogRepo, NewSunoClipRepo, NewSunoClipQueue, NewSunoDrivers, RedisClient)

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
	if err := db.PingContext(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("data: connect to postgres: %w", err)
	}
	return db, nil
}
