package data

import (
	"errors"
	"regexp"
	"strings"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
)

var (
	windowsDrive = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	scheme       = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	pgOption     = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.]*\s*=`)
)

// pgx matches URI prefixes case-sensitively. Normalize only the scheme,
// preserving credentials, paths and query values exactly.
func normalizeScheme(source string) string {
	if windowsDrive.MatchString(source) {
		return source
	}
	prefix := scheme.FindString(source)
	return strings.ToLower(prefix) + source[len(prefix):]
}

// resolveDialect returns an Ent dialect. Never include a source in diagnostics.
func resolveDialect(c *conf.Data_Database) (string, error) {
	driver := strings.ToLower(strings.TrimSpace(c.GetDriver()))
	s := normalizeScheme(strings.TrimSpace(c.GetSource()))
	if driver != "" && driver != "postgres" && driver != "sqlite" {
		return "", errors.New("data: database.driver must be postgres or sqlite")
	}
	var name string
	switch {
	case s == "":
		// Explicit postgres still supports pgx's environment defaults.
		if driver == "postgres" {
			return dialect.Postgres, nil
		}
		return "", errors.New("data: database.source is required")
	case windowsDrive.MatchString(s):
		name = dialect.SQLite
	case strings.HasPrefix(s, "postgres://"), strings.HasPrefix(s, "postgresql://"), pgOption.MatchString(s):
		name = dialect.Postgres
	case strings.HasPrefix(s, "file:"), strings.HasPrefix(s, "sqlite:"):
		name = dialect.SQLite
	case scheme.MatchString(s):
		return "", errors.New("data: unsupported database.source protocol")
	default:
		name = dialect.SQLite
	}
	if driver == "sqlite" && name != dialect.SQLite || driver == "postgres" && name != dialect.Postgres {
		return "", errors.New("data: database.source conflicts with database.driver")
	}
	return name, nil
}

// SQLite acquires the write lock at BEGIN IMMEDIATE, before reading any rows.
func lockRows[Q interface{ ForUpdate(...sql.LockOption) Q }](dialectName string, q Q) Q {
	if dialectName == dialect.Postgres {
		return q.ForUpdate()
	}
	return q
}
