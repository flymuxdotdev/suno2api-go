package data

import (
	"context"
	stdsql "database/sql"
	"fmt"

	"github.com/flymuxdotdev/suno2api-go/internal/data/migrations"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Migrate applies every pending versioned migration in
// internal/data/migrations. A Postgres advisory lock serialises concurrent
// callers, so several instances starting at once apply each file only once.
func Migrate(ctx context.Context, db *stdsql.DB) error {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS,
		goose.WithSessionLocker(locker),
	)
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
