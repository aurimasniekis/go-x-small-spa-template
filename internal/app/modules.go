package app

import (
	"context"
	"errors"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/health"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"

	// example:begin
	"github.com/aurimasniekis/go-x-small-spa-template/internal/example"
	// example:end
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/modules"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/scheduler"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/settings"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/storage"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/terralink"
	"github.com/aurimasniekis/go-x-small-spa-template/migrations"
)

// moduleMigrations are the migration sets of modules that bring their own.
// They run whether the module is on or not, so switching it on later finds
// its tables.
func moduleMigrations() []migrations.Set {
	return []migrations.Set{
		// example:begin
		example.Migrations(),
		// example:end
	}
}

// coreEvents are the events of core.
func coreEvents() []publish.EventType {
	return []publish.EventType{
		{Name: "user.created", Description: "An account was created."},
		{Name: "user.updated", Description: "An account, its roles or its state changed."},
		{Name: "user.deleted", Description: "An account was deleted."},
	}
}

// eventNames are the names of the events of every module, on or off. The
// migrations need them before there is a database for the modules, so a module
// with events has to be here too; a test checks that.
func eventNames() []string {
	var out []string
	for _, events := range [][]publish.EventType{
		coreEvents(),
		// example:begin
		example.Events(),
		// example:end
	} {
		for _, e := range events {
			out = append(out, e.Name)
		}
	}
	return out
}

// switchable is a module and whether the configuration turned it on.
type switchable struct {
	id    string
	on    bool
	build func() modules.Module
}

// optional lists the modules the configuration can turn off. Add a product's
// own feature here, or to core when it is always on. The functions of a module
// run after New has set every service of a. The build functions themselves also
// run before the store is open: they keep what they are given and use none of
// it.
func (a *App) optional() []switchable {
	f := a.cfg.Features
	return []switchable{
		{"users", f.Users, a.usersModule},
		{"api_tokens", f.APITokens, func() modules.Module { return modules.Module{ID: "api_tokens"} }}, // part of go-x auth/webapi, see wire
		{"audit", f.Audit, a.auditModule},
		{"storage", f.Storage, a.storageModule},
		{"jobs", f.Jobs, a.jobsModule},
		{"mcp", f.MCP, a.mcpModule},
		{"pulse", f.Pulse, a.pulseModule},
		{"webhooks", f.Webhooks, a.webhooksModule},
		{"terralink", f.TerraLink, a.terralinkModule},
		{"metrics", f.Metrics, func() modules.Module { return modules.Module{ID: "metrics"} }}, // routes only, see routes
		// example:begin
		{"example", f.Example, func() modules.Module { return example.Module(a.Store, a.log) }},
		// example:end
	}
}

// core is what cannot be turned off, except for its operations, which AddCore
// declares.
func (a *App) core() modules.Module {
	return modules.Module{
		ID: "core",
		Permissions: []identity.Permission{
			{Permission: identity.SettingsRead, Label: "See settings", From: identity.RoleAdmin},
			{Permission: identity.SettingsManage, Label: "Change settings", From: identity.RoleAdmin},
			{Permission: identity.SystemRead, Label: "See health and metrics", From: identity.RoleEditor},
		},
		Operations: func(ops *httpapi.Operations) {
			httpapi.AddSettings(ops, a.Store, settings.General, nil)
			httpapi.AddSettings(ops, a.Store, settings.Retention, nil)
		},
		Settings: []settings.Raw{settings.General, settings.Retention},
		Events:   coreEvents(),
		Kinds:    map[string]rbac.Permission{"settings": identity.SettingsRead},
		Jobs: []scheduler.Job{
			{Name: "housekeeping", Description: "Removes expired sessions, tokens and sign-in state, and old entries of the change feed.", Every: time.Hour, Run: a.housekeeping},
			{Name: "retention", Description: "Deletes history older than the retention settings allow.", Every: 10 * time.Minute, Run: a.retain},
		},
		Storage: []storage.Category{
			a.auditStorage(),
			storage.Backups(a.Store, a.cfg.BackupDir(), "backups", "Backups",
				"Copies made by the backup command. The newest, and the newest that passes its check, are always kept."),
			storage.Files(store.SnapshotDir(a.cfg.DatabasePath()), ".db", "snapshots", "Snapshots", "Copies made before a database migration. The newest is always kept."),
		},
	}
}

func (a *App) usersModule() modules.Module {
	return modules.Module{
		ID:          "users",
		Permissions: []identity.Permission{{Permission: identity.UsersManage, Label: "Manage users", From: identity.RoleAdmin}},
		Operations:  func(ops *httpapi.Operations) { httpapi.AddUsers(ops, a.Users) },
		Kinds:       map[string]rbac.Permission{"user": identity.UsersManage},
	}
}

func (a *App) auditModule() modules.Module {
	return modules.Module{
		ID:          "audit",
		Permissions: []identity.Permission{{Permission: identity.AuditRead, Label: "Read the audit log", From: identity.RoleAdmin}},
		Operations:  func(ops *httpapi.Operations) { httpapi.AddAudit(ops, a.Store.Chain) },
	}
}

// auditStorage measures the audit log. The chain measures all of it: the total,
// what a cleanup would remove, and what stays. The size is an estimate, which
// leaves out indexes and free space in the database file. Cleaning cuts the
// oldest part off the chain; what remains still verifies.
func (a *App) auditStorage() storage.Category {
	due := func(ctx context.Context, before time.Time) (storage.Amount, error) {
		// A cleanup writes its start first, so the event that is the newest now
		// goes too when it is old enough: then everything does.
		var newest int64
		err := a.Store.Read().QueryRowContext(ctx, "SELECT coalesce((SELECT at FROM audit_events ORDER BY seq DESC LIMIT 1), 0)").Scan(&newest)
		if err != nil {
			return storage.Amount{}, err
		}
		measure := func(ctx context.Context) (int64, int64, error) { return a.Store.Chain.PrunePreview(ctx, before) }
		if newest < before.UnixMilli() {
			measure = a.Store.Chain.Size
		}
		events, bytes, err := measure(ctx)
		return storage.Amount{Count: events, Bytes: bytes}, err
	}
	return storage.Category{
		ID: "audit", Label: "Audit log", Description: "What people and the server did. The newest event is always kept.",
		Usage: func(ctx context.Context) (u storage.Usage, err error) {
			if u.Count, u.Bytes, err = a.Store.Chain.Size(ctx); err != nil {
				return u, err
			}
			var oldest int64
			err = a.Store.Read().QueryRowContext(ctx, "SELECT coalesce(min(at), 0) FROM audit_events").Scan(&oldest)
			if oldest > 0 {
				u.OldestAt = sqlitedb.FromMillis(oldest)
			}
			return u, err
		},
		Due:   due,
		Clean: a.cleanAudit,
	}
}

// cleanAudit removes old audit events. The chain does that in batches, each in
// a transaction of its own, so the caller is confirmed in every one.
func (a *App) cleanAudit(ctx context.Context, before time.Time) (storage.Amount, error) {
	check, err := a.Store.Confirmation(ctx, "storage.cleanup")
	if err != nil {
		return storage.Amount{}, err
	}
	// The chain measures in the transaction that deletes, so another cleanup
	// cannot change the numbers. On an error they are what went before it.
	res, err := a.Store.Chain.PruneMeasured(ctx, before, check)
	if res.Events == 0 {
		// Nothing went, so there is no cleanup to record, only a refusal.
		a.Store.Refused(context.WithoutCancel(ctx), "storage.cleanup", err)
	}
	return storage.Amount{Count: res.Events, Bytes: res.Bytes}, err
}

func (a *App) storageModule() modules.Module {
	return modules.Module{
		ID: "storage",
		Permissions: []identity.Permission{
			{Permission: identity.StorageRead, Label: "See what takes up space", From: identity.RoleAdmin},
			{Permission: identity.StorageManage, Label: "Clean up old data", From: identity.RoleAdmin},
		},
		Operations: func(ops *httpapi.Operations) { httpapi.AddStorage(ops, a.storage) },
		Kinds:      map[string]rbac.Permission{"storage": identity.StorageRead},
	}
}

func (a *App) jobsModule() modules.Module {
	return modules.Module{
		ID: "jobs",
		Permissions: []identity.Permission{
			{Permission: identity.JobsRead, Label: "See background jobs", From: identity.RoleAdmin},
			{Permission: identity.JobsRun, Label: "Start background jobs", From: identity.RoleAdmin},
		},
		Operations: func(ops *httpapi.Operations) {
			httpapi.AddJobs(ops, func() *scheduler.Scheduler { return a.Jobs })
		},
	}
}

func (a *App) mcpModule() modules.Module {
	return modules.Module{
		ID:          "mcp",
		Permissions: []identity.Permission{{Permission: identity.MCPRead, Label: "See MCP tools and activity", From: identity.RoleAdmin}},
		Operations: func(ops *httpapi.Operations) {
			httpapi.AddMCP(ops, a.mcp)
			httpapi.AddSettings(ops, a.Store, settings.MCP, nil)
		},
		Settings: []settings.Raw{settings.MCP},
		Kinds:    map[string]rbac.Permission{"mcp_call": identity.MCPRead},
		Storage: []storage.Category{storage.Table{Name: "mcp_calls", Time: "at", Bytes: "length(user_id) + length(username) + length(tool) + length(outcome) + 40"}.
			Category(a.Store, "mcp", "MCP activity", "Tool calls of MCP clients, without arguments and results.")},
	}
}

func (a *App) pulseModule() modules.Module {
	return modules.Module{
		ID: "pulse",
		Operations: func(ops *httpapi.Operations) {
			httpapi.AddPulse(ops, a.Pulse)
			httpapi.AddSettings(ops, a.Store, settings.Pulse, a.Pulse.Reconfigured)
		},
		Settings: []settings.Raw{settings.Pulse},
		Workers:  []func(context.Context){func(ctx context.Context) { a.Pulse.Run(ctx) }},
		Checks: []health.Check{{Name: "pulse", Func: func(ctx context.Context) error {
			// Optional: events wait in the outbox while Pulse is away.
			st, err := a.Pulse.Status(ctx)
			if err == nil && st.State == publish.PulseError {
				err = errors.New(st.Error)
			}
			return err
		}}},
	}
}

func (a *App) webhooksModule() modules.Module {
	return modules.Module{
		ID: "webhooks",
		Permissions: []identity.Permission{
			{Permission: identity.WebhooksRead, Label: "See webhooks and deliveries", From: identity.RoleAdmin},
			{Permission: identity.WebhooksManage, Label: "Manage webhooks", From: identity.RoleAdmin},
		},
		Operations: func(ops *httpapi.Operations) {
			httpapi.AddWebhooks(ops, a.Webhooks)
			httpapi.AddSettings(ops, a.Store, settings.Webhooks, nil)
		},
		Settings:  []settings.Raw{settings.Webhooks},
		Kinds:     map[string]rbac.Permission{"webhook": identity.WebhooksRead},
		Workers:   []func(context.Context){func(ctx context.Context) { a.Webhooks.Run(ctx) }},
		Storage:   []storage.Category{a.deliveryStorage()},
		TerraLink: func(l *link.Link) error { return terralink.Webhooks(a.Webhooks, a.log)(l) },
	}
}

// deliveryStorage measures the deliveries. What is old goes by when a delivery
// ended.
func (a *App) deliveryStorage() storage.Category {
	return storage.Category{
		ID: "webhook_deliveries", Label: "Webhook deliveries",
		Description: "Events sent to webhooks. A cleanup goes by the end of a delivery and leaves those still to be sent.",
		Usage: func(ctx context.Context) (u storage.Usage, err error) {
			u.Count, u.Bytes, u.OldestAt, err = a.Webhooks.Size(ctx)
			return u, err
		},
		Due: func(ctx context.Context, before time.Time) (am storage.Amount, err error) {
			am.Count, am.Bytes, err = a.Webhooks.PurgePreview(ctx, before)
			return am, err
		},
		Clean: func(ctx context.Context, before time.Time) (am storage.Amount, err error) {
			check, err := a.Store.Confirmation(ctx, "storage.cleanup")
			if err != nil {
				return am, err
			}
			am.Count, am.Bytes, err = a.Webhooks.Purge(ctx, before, check)
			if am.Count == 0 {
				// Nothing went, so there is no cleanup to record, only a refusal.
				a.Store.Refused(context.WithoutCancel(ctx), "storage.cleanup", err)
			}
			return am, err
		},
	}
}

func (a *App) terralinkModule() modules.Module {
	return modules.Module{
		ID:          "terralink",
		Permissions: []identity.Permission{{Permission: identity.TerraLinkManage, Label: "Manage the server with Terraform", From: identity.RoleAdmin}},
		Operations: func(ops *httpapi.Operations) {
			httpapi.AddTerraLink(ops, func() httpapi.TerraLinkInfo { return terralink.Describe(a.link, a.URL()) })
		},
	}
}
