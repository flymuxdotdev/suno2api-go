package data

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"strings"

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
	NewUserRepo, NewRoleRepo, NewSettingRepo, NewAuthStateRepo)

// Data holds the long-lived storage clients shared by repos.
type Data struct {
	db  *ent.Client
	rdb *redis.Client
	// keyPrefix namespaces every Redis key; build keys with redisKey.
	keyPrefix string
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
	return &Data{db: db, rdb: rdb, keyPrefix: c.GetRedis().GetKeyPrefix()}, cleanup, nil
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

func newRedis(ctx context.Context, c *conf.Data_Redis) (*redis.Client, error) {
	opts := &redis.Options{
		Network:  c.GetNetwork(),
		Addr:     c.GetAddr(),
		Password: c.GetPassword(),
		DB:       int(c.GetDb()),
	}
	if c.GetReadTimeout() != nil {
		opts.ReadTimeout = c.GetReadTimeout().AsDuration()
	}
	if c.GetWriteTimeout() != nil {
		opts.WriteTimeout = c.GetWriteTimeout().AsDuration()
	}
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(ctx).Err(); err != nil {
		rdb.Close()
		return nil, fmt.Errorf("data: connect to redis: %w", err)
	}
	return rdb, nil
}

// redisKey joins parts under the configured prefix, e.g.
// redisKey("session", hash) → "suno2api:session:<hash>". Every Redis key goes
// through here so prefixes never collide.
func (d *Data) redisKey(parts ...string) string {
	if d.keyPrefix == "" {
		return strings.Join(parts, ":")
	}
	return d.keyPrefix + ":" + strings.Join(parts, ":")
}
