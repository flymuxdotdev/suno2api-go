package data

import (
	"context"
	"fmt"

	"github.com/flymuxdotdev/suno2api-go/internal/data/migrations"
	"github.com/flymuxdotdev/suno2api-go/internal/data/migrations_sqlite"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/filelock"

	"entgo.io/ent/dialect"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Migrate serializes version checks and upgrades across processes.
func Migrate(ctx context.Context, db *Database) error {
	var provider *goose.Provider
	var err error
	if db.dialect == dialect.SQLite {
		if db.path != "" {
			f, err := filelock.Acquire(ctx, db.path+".migrate.lock")
			if err != nil {
				return fmt.Errorf("data: lock SQLite migrations: %w", err)
			}
			defer f.Close()
		}
		provider, err = goose.NewProvider(goose.DialectSQLite3, db.DB, migrationssqlite.FS)
	} else {
		locker, e := lock.NewPostgresSessionLocker()
		if e != nil {
			return e
		}
		provider, err = goose.NewProvider(goose.DialectPostgres, db.DB, migrations.FS, goose.WithSessionLocker(locker))
	}
	if err != nil {
		return fmt.Errorf("data: load migrations: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("data: apply migrations: %w", err)
	}
	for _, r := range results {
		log.Info("applied migration", "version", r.Source.Version, "file", r.Source.Path, "duration", r.Duration)
	}
	return nil
}
