// Package migrations holds the versioned SQL migrations, in goose format.
//
// Files are generated from the ent schema by `make migration name=<name>`
// (cmd/migration) and reviewed before they are committed; never edit an
// applied file, add a new one instead. atlas.sum guards the directory's
// integrity: regenerate it with `make migration-hash` after a hand edit.
package migrations

import "embed"

// FS is the migration directory, applied by data.Migrate.
//
//go:embed *.sql
var FS embed.FS
