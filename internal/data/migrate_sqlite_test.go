package data

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/migrate"
	"github.com/flymuxdotdev/suno2api-go/internal/data/migrations_sqlite"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/filelock"

	"entgo.io/ent/dialect/sql"
	"github.com/pressly/goose/v3"
)

func sqlitePool(t *testing.T, source string) *Database {
	t.Helper()
	db, err := OpenDB(&conf.Data_Database{Source: source})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func sqliteData(t *testing.T, source string) *Data {
	t.Helper()
	pool := sqlitePool(t, source)
	if err := Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return &Data{db: ent.NewClient(ent.Driver(sql.OpenDB(pool.dialect, pool.DB))), sqlDB: pool.DB, dialect: pool.dialect}
}

func TestSQLiteConcurrentMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.db")
	a, b := sqlitePool(t, path), sqlitePool(t, "file:"+filepath.ToSlash(path))
	ctx := t.Context()
	lock, err := filelock.Acquire(ctx, a.path+".migrate.lock")
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	err = Migrate(short, b)
	lock.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for migration lock: %v", err)
	}
	results := make(chan error, 2)
	for _, pool := range []*Database{a, b} {
		go func() { results <- Migrate(ctx, pool) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, a); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := b.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name!='goose_db_version'").Scan(&count); err != nil || count != len(migrate.Tables) {
		t.Fatalf("tables=%d err=%v", count, err)
	}
	files, err := fs.Glob(migrationssqlite.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.QueryRow("SELECT count(*) FROM goose_db_version WHERE version_id>0").Scan(&count); err != nil || count != len(files) {
		t.Fatalf("applied=%d err=%v", count, err)
	}
}

func TestSQLiteConcurrentProcessStartup(t *testing.T) {
	const key = "SUNO_TEST_SQLITE_MIGRATION_FILE"
	if path := os.Getenv(key); path != "" {
		sqliteData(t, path)
		return
	}
	path := filepath.Join(t.TempDir(), "migration.db")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for range 2 {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSQLiteConcurrentProcessStartup$")
		cmd.Env = append(os.Environ(), key+"="+path)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		go func() { results <- cmd.Run() }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	checkSQLiteIntegrity(t, sqliteData(t, path))
}

func TestSQLiteDropGroupModelsMigrationUpDownUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "up_down_up.db")
	pool := sqlitePool(t, path)
	ctx := t.Context()

	provider, err := goose.NewProvider(goose.DialectSQLite3, pool.DB, migrationssqlite.FS)
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up after Down: %v", err)
	}
}
