package data

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/go-kratos/kratos/v3/log"
)

func TestResolveDialect(t *testing.T) {
	for _, tc := range []struct{ driver, source, want string }{
		{"", "postgres://user:secret@host/db", dialect.Postgres},
		{"", "postgresql://host/db", dialect.Postgres},
		{"", "POSTGRES://host/db", dialect.Postgres},
		{"postgres", "PostgreSQL://host/db", dialect.Postgres},
		{"", "FILE:Case.db", dialect.SQLite},
		{"sqlite", "SQLITE:///tmp/Case.db", dialect.SQLite},
		{"sqlite", "POSTGRESQL://host/db", ""},
		{"postgres", "FiLe:Case.db", ""},
		{"", "host = localhost password='secret'", dialect.Postgres},
		{"postgres", "", dialect.Postgres},
		{"", "db.sqlite", dialect.SQLite},
		{"", `C:\dir\db`, dialect.SQLite},
		{"", "D:/dir/db", dialect.SQLite},
		{"", "file:db", dialect.SQLite},
		{"", "sqlite:///tmp/test", dialect.SQLite},
		{"sqlite", ":memory:", dialect.SQLite},
		{"", "", ""},
		{"sqlite", "", ""},
		{"mysql", "file:db", ""},
		{"", "mysql://host/db", ""},
		{"sqlite", "postgres://user:secret@host/db", ""},
		{"sqlite", "password=secret host=host", ""},
		{"postgres", "file:db", ""},
		{"postgres", "db.sqlite", ""},
	} {
		got, err := resolveDialect(&conf.Data_Database{Driver: tc.driver, Source: tc.source})
		if got != tc.want || (err != nil) != (tc.want == "") || err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%+v: %q %v", tc, got, err)
		}
	}
}

func TestSQLiteLogOmitsSource(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetDefault(log.Default())
	log.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	sqlitePool(t, ":memory:?password=secret")
	if !strings.Contains(buf.String(), "SQLite") || strings.Contains(buf.String(), "secret") {
		t.Fatal(buf.String())
	}
}

func TestNormalizeScheme(t *testing.T) {
	const drive = `C:\Data\Mixed.db`
	if normalizeScheme(drive) != drive {
		t.Fatal("scheme normalization changed a Windows path")
	}
	if got := normalizeScheme("POSTGRES://User:Secret@Host/MyDB?application_name=App"); got != "postgres://User:Secret@Host/MyDB?application_name=App" {
		t.Fatal("scheme normalization changed URI contents")
	}
}
