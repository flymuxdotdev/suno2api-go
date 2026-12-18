package main

import (
	"context"
	"database/sql"
	"maps"
	"os"
	"path/filepath"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/migrate"
	_ "modernc.org/sqlite"
)

func sqliteDiff(ctx context.Context, name string, opts []schema.MigrateOption) error {
	tables, err := schema.CopyTables(migrate.Tables)
	if err != nil {
		return err
	}
	for _, t := range tables {
		if t.Name == migrate.RolesTable.Name {
			// CopyTables copies the annotation but shares its Checks map.
			t.Annotation.Checks = maps.Clone(t.Annotation.Checks)
			t.Annotation.Checks["role_code_format"] = "instr(code,char(0))=0 AND length(code) BETWEEN 2 AND 64 AND substr(code,1,1) GLOB '[a-z]' AND code NOT GLOB '*[^a-z0-9_]*'"
		}
	}
	dir, err := os.MkdirTemp("", "sqlite-diff-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, "scratch.db")+"?_pragma=foreign_keys(ON)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	m, err := schema.NewMigrate(entsql.OpenDB(dialect.SQLite, db), append(opts, schema.WithDialect(dialect.SQLite))...)
	if err != nil {
		return err
	}
	return m.NamedDiff(ctx, name, tables...)
}
