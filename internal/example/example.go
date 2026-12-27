// Package example is a complete feature to copy from and then remove: one
// resource with its table, service, API, permissions, audit events, live
// changes, published events, MCP tools and TerraLink resource.
//
// It is registered in internal/app/modules.go and has a switch in
// internal/config/config.go, both between example:begin and example:end
// comments. "make init EXAMPLE=0" removes the package and those blocks.
package example

import (
	"embed"
	"io/fs"
	"log/slog"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/modules"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/migrations"
)

//go:embed migrations/*.sql
var files embed.FS

// Migrations is the module's own migration set. A product's feature needs
// none: its tables go to migrations/app.
func Migrations() migrations.Set {
	sub, err := fs.Sub(files, "migrations")
	if err != nil {
		panic(err) // only an invalid path name fails
	}
	return migrations.Set{Table: "example_migrations", Files: sub}
}

// Permissions of the module.
//
//nolint:gochecknoglobals // read-only definitions
var (
	Read  = rbac.Permission{Object: "resources", Action: "read"}
	Write = rbac.Permission{Object: "resources", Action: "write"}
)

// Events are the changes that are published.
func Events() []publish.EventType {
	return []publish.EventType{
		{Name: "resource.created", Description: "A resource was created."},
		{Name: "resource.updated", Description: "A resource was changed."},
		{Name: "resource.deleted", Description: "A resource was deleted."},
	}
}

// Module returns the feature. Its tables must exist: pass Migrations to
// store.Open.
func Module(st *store.Store, log *slog.Logger) modules.Module {
	svc := New(st)
	return modules.Module{
		ID: "example",
		Permissions: []identity.Permission{
			{Permission: Read, Label: "See resources", From: identity.RoleViewer},
			{Permission: Write, Label: "Create, change and delete resources", From: identity.RoleEditor},
		},
		Operations: svc.operations,
		Kinds:      map[string]rbac.Permission{kind: Read},
		Events:     Events(),
		TerraLink:  svc.terralink(log),
	}
}
