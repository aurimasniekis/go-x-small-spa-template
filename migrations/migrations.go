// Package migrations embeds the database schema.
//
// Two sets live here, each with its own history table, so their version
// numbers never collide:
//
//   - core holds the template's own tables (users, settings, webhooks, ...)
//     and is recorded in schema_migrations. Leave it to the template: a
//     later version of it adds files here.
//   - app holds the product's tables and is recorded in app_migrations. Start
//     at 0001 and add a file per change; it may refer to core tables.
//
// The core set runs first, then the go-x modules install their tables, then the
// other sets run. A removable module may bring a set of its own, as the example
// does, so that taking the module out leaves no gap in these.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"

	"github.com/aurimasniekis/go-x/sqlmigrate"
)

//go:embed core/*.sql
var core embed.FS

// app also holds a README, so the embed works while there is no migration.
//
//go:embed all:app
var app embed.FS

// Set is a series of <version>_<name>.sql files with its history table.
type Set struct {
	// Table records what was applied.
	Table string
	Files fs.FS
	// Go are migrations of the same series that SQL alone cannot make. No file
	// may have the version of one.
	Go []sqlmigrate.Migration
	// Check, if set, runs before the first of them. An error stops the start.
	Check func(ctx context.Context, db *sql.DB) error
}

// Sets returns the core and the application set, in the order they run. events
// are the names of the events that every module publishes, also those that are
// off: version 3 of the core set, in webhooks.go, needs them.
func Sets(events []string, log *slog.Logger) []Set {
	return []Set{
		{Table: "schema_migrations", Files: sub(core, "core"), Go: []sqlmigrate.Migration{moveWebhooks(events, log), webhookCreators(), moveAccounts(log)}, Check: checkAccounts},
		{Table: "app_migrations", Files: sub(app, "app")},
	}
}

func sub(f fs.FS, dir string) fs.FS {
	s, err := fs.Sub(f, dir)
	if err != nil {
		panic(err) // only an invalid path name fails
	}
	return s
}
