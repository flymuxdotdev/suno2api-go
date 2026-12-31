package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	"github.com/go-kratos/kratos/v3/log"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// modernc executes raw _pragma values as SQL. Accept single, simple tuning
// assignments only, without schema prefixes, comments or statement separators.
var tuningPragma = regexp.MustCompile(`(?i)^\s*(cache_size|mmap_size|temp_store|wal_autocheckpoint|journal_size_limit|auto_vacuum|page_size)\s*(?:=\s*[-\w]+|\(\s*[-\w]+\s*\))\s*$`)

func sqliteDSN(source string) (dsn, path string, err error) {
	bad := errors.New("data: invalid SQLite database.source")
	raw, query, _ := strings.Cut(normalizeScheme(strings.TrimSpace(source)), "?")
	if strings.HasPrefix(raw, "file:") || strings.HasPrefix(raw, "sqlite:") {
		raw = raw[strings.IndexByte(raw, ':')+1:]
		if strings.HasPrefix(raw, "//") {
			u, e := url.Parse("file:" + raw)
			if e != nil || u.User != nil || u.Host != "" && u.Host != "localhost" || u.Fragment != "" {
				return "", "", bad
			}
			raw = u.Path
		} else {
			raw, err = url.PathUnescape(raw)
			if err != nil {
				return "", "", bad
			}
		}
	}
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", "", bad
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return "", "", bad
	}
	for key, values := range q {
		switch strings.ToLower(key) {
		case "_pragma":
			for _, v := range values {
				if !tuningPragma.MatchString(v) {
					return "", "", errors.New("data: unsupported SQLite PRAGMA")
				}
			}
		case "_query_only", "_timeout", "_busy_timeout", "_foreign_keys", "_fk", "_journal_mode", "_journal", "_synchronous", "_sync", "_txlock", "_timezone", "_time_format", "_time_integer_format", "_texttotime", "_inttotime", "nolock", "immutable", "vfs":
			return "", "", errors.New("data: reserved SQLite connection option")
		case "mode":
			if len(values) != 1 || (values[0] != "rw" && values[0] != "rwc") {
				return "", "", bad
			}
		}
	}
	for _, p := range []string{"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	q.Set("_timezone", "UTC")
	q.Set("_time_format", "sqlite")
	if raw == ":memory:" {
		return raw + "?" + q.Encode(), "", nil
	}
	if filepath.Separator == '\\' && strings.HasPrefix(raw, "/") && windowsDrive.MatchString(raw[1:]) {
		raw = raw[1:]
	}
	path, err = filepath.Abs(raw)
	if err != nil {
		return "", "", bad
	}
	file := filepath.ToSlash(path)
	if windowsDrive.MatchString(file) {
		file = "/" + file
	}
	u := url.URL{Scheme: "file", Path: file, RawQuery: q.Encode()}
	return u.String(), path, nil
}

func openSQLite(source string) (*Database, error) {
	dsn, path, err := sqliteDSN(source)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, fmt.Errorf("data: create SQLite directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := checkSQLite(ctx, db, path == ""); err != nil {
		db.Close()
		return nil, err
	}
	if path != "" {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	log.Warn("SQLite is for a single host. Do not share WAL over a network or share Redis workers across independent databases.")
	return &Database{DB: db, dialect: dialect.SQLite, path: path}, nil
}

// Simultaneous journal_mode transitions can return SQLITE_BUSY immediately,
// even with busy_timeout. Retry only this initial probe, within its deadline.
func checkSQLite(ctx context.Context, db *sql.DB, memory bool) error {
	for {
		var mode string
		var fk, busy int
		err := db.QueryRowContext(ctx, "SELECT * FROM pragma_journal_mode, pragma_foreign_keys, pragma_busy_timeout").Scan(&mode, &fk, &busy)
		if err == nil {
			if (!memory && mode != "wal") || fk != 1 || busy != 10000 {
				return errors.New("data: SQLite requires WAL, foreign_keys and 10000ms busy_timeout")
			}
			return nil
		}
		var se *sqlite.Error
		if !errors.As(err, &se) || se.Code()&0xff != sqlite3.SQLITE_BUSY {
			return fmt.Errorf("data: check SQLite connection: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
