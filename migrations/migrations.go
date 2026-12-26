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
// The core set runs first. A removable module may bring a set of its own, as
// the example does, so that taking the module out leaves no gap in these.
package migrations

import (
	"embed"
	"io/fs"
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
}

// Sets returns the core and the application set, in the order they run.
func Sets() []Set {
	return []Set{{"schema_migrations", sub(core, "core")}, {"app_migrations", sub(app, "app")}}
}

func sub(f fs.FS, dir string) fs.FS {
	s, err := fs.Sub(f, dir)
	if err != nil {
		panic(err) // only an invalid path name fails
	}
	return s
}
