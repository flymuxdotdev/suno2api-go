// Command migration generates versioned SQL migrations from the ent schema.
//
//	go run ./cmd/migration -name add_users   # write a new migration file
//	go run ./cmd/migration -check            # fail if the schema has unmigrated changes
//	go run ./cmd/migration -hash             # rewrite atlas.sum after a hand edit
//
// SQLite uses a temporary file. For Postgres, the tool creates a throwaway database on
// the server named by -dev-url (default: the docker compose one), replays the
// existing migrations into it, compares the result with the ent schema and
// drops the database again.
package main

import (
	"context"
	"crypto/rand"
	stdsql "database/sql"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/migrate"

	atlasmigrate "ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/sqltool"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const defaultDevURL = "postgres://suno2api:suno2api@127.0.0.1:25432/postgres?sslmode=disable"

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func main() {
	var (
		engine = flag.String("dialect", "postgres", "postgres or sqlite")
		dir    = flag.String("dir", "", "migration directory")
		name   = flag.String("name", "", "name of the new migration, snake_case")
		check  = flag.Bool("check", false, "exit non-zero if the ent schema has changes no migration covers")
		hash   = flag.Bool("hash", false, "rewrite atlas.sum for the current files")
		devURL = flag.String("dev-url", envOr("MIGRATION_DEV_URL", defaultDevURL), "Postgres server used as a scratch database")
	)
	flag.Parse()
	if err := run(*engine, *dir, *name, *check, *hash, *devURL); err != nil {
		fmt.Fprintln(os.Stderr, "migration:", err)
		os.Exit(1)
	}
}

func run(engine, dir, name string, check, hash bool, devURL string) error {
	ctx := context.Background()
	if engine != "postgres" && engine != "sqlite" {
		return errors.New("expected -dialect postgres or sqlite")
	}
	if dir == "" {
		dir = "internal/data/migrations"
		if engine == "sqlite" {
			dir += "_sqlite"
		}
	}
	switch {
	case hash:
		return rehash(dir)
	case check:
		return checkDrift(ctx, engine, dir, devURL)
	case namePattern.MatchString(name):
		files, err := diff(ctx, engine, dir, name, devURL)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			fmt.Println("no schema changes; nothing written")
			return nil
		}
		for _, f := range files {
			fmt.Println("wrote", filepath.Join(dir, f))
		}
		return nil
	default:
		return errors.New("pass -name <snake_case>, -check or -hash")
	}
}

// diff writes a migration for the difference between the replayed directory
// and the ent schema, returning the names of the files it added.
func diff(ctx context.Context, engine, dir, name, devURL string) ([]string, error) {
	before, err := sqlFiles(dir)
	if err != nil {
		return nil, err
	}
	migrationDir, err := sqltool.NewGooseDir(dir)
	if err != nil {
		return nil, err
	}
	opts := []schema.MigrateOption{
		schema.WithDir(migrationDir), schema.WithMigrationMode(schema.ModeReplay),
		// Review destructive changes in the generated SQL before committing.
		schema.WithDropColumn(true), schema.WithDropIndex(true),
	}
	if engine == "sqlite" {
		err = sqliteDiff(ctx, name, opts)
	} else {
		err = withScratchDB(ctx, devURL, func(db *stdsql.DB) error {
			return migrate.NewSchema(entsql.OpenDB(dialect.Postgres, db)).NamedDiff(ctx, name, append(opts, schema.WithDialect(dialect.Postgres))...)
		})
	}
	if err != nil {
		return nil, err
	}
	after, err := sqlFiles(dir)
	if err != nil {
		return nil, err
	}
	var added []string
	for f := range after {
		if !before[f] {
			added = append(added, f)
		}
	}
	return added, nil
}

// checkDrift diffs into a copy of the directory, so the real one is never
// touched, and fails when that produced a file.
func checkDrift(ctx context.Context, engine, dir, devURL string) error {
	tmp, err := os.MkdirTemp("", "migration-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.CopyFS(tmp, os.DirFS(dir)); err != nil {
		return err
	}
	added, err := diff(ctx, engine, tmp, "drift", devURL)
	if err != nil {
		return err
	}
	if len(added) > 0 {
		body, _ := os.ReadFile(filepath.Join(tmp, added[0]))
		target := "migration"
		if engine == "sqlite" {
			target += "-sqlite"
		}
		return fmt.Errorf("the ent schema has changes without a migration; run `make %s name=<name>`:\n%s", target, body)
	}
	fmt.Println("migrations match the ent schema")
	return nil
}

func rehash(dir string) error {
	migrationDir, err := sqltool.NewGooseDir(dir)
	if err != nil {
		return err
	}
	sum, err := migrationDir.Checksum()
	if err != nil {
		return err
	}
	return atlasmigrate.WriteSumFile(migrationDir, sum)
}

// withScratchDB creates an empty database next to devURL's, hands it to fn
// and drops it afterwards.
func withScratchDB(ctx context.Context, devURL string, fn func(*stdsql.DB) error) error {
	admin, err := stdsql.Open("pgx", devURL)
	if err != nil {
		return err
	}
	defer admin.Close()
	if err := admin.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to the dev database (is `make dev-up` running?): %w", err)
	}
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	name := "migration_scratch_" + hex.EncodeToString(raw)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		return err
	}
	defer admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")

	u, err := url.Parse(devURL)
	if err != nil {
		return err
	}
	u.Path = "/" + name
	db, err := stdsql.Open("pgx", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

func sqlFiles(dir string) (map[string]bool, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return nil, err
	}
	files := make(map[string]bool, len(matches))
	for _, m := range matches {
		files[filepath.Base(m)] = true
	}
	return files, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
