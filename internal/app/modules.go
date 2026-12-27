package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/health"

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

// switchable is a module and whether the configuration turned it on.
type switchable struct {
	id    string
	on    bool
	build func() modules.Module
}

// optional lists the modules the configuration can turn off. Add a product's
// own feature here, or to core when it is always on. The functions of a module
// run after New has set every service of a.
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
		Events: []publish.EventType{
			{Name: "user.created", Description: "An account was created."},
			{Name: "user.updated", Description: "An account, its roles or its state changed."},
			{Name: "user.deleted", Description: "An account was deleted."},
		},
		Kinds: map[string]rbac.Permission{"settings": identity.SettingsRead},
		Jobs: []scheduler.Job{
			{Name: "housekeeping", Description: "Removes expired sessions, tokens and sign-in state, and old entries of the change feed.", Every: time.Hour, Run: a.housekeeping},
			{Name: "retention", Description: "Deletes history older than the retention settings allow.", Every: 10 * time.Minute, Run: a.retain},
		},
		Storage: []storage.Category{
			a.auditStorage(),
			storage.Files(a.cfg.BackupDir(), ".db", "backups", "Backups", "Copies made by the backup command. The newest is always kept."),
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

// auditColumns are the columns of an audit event in auditchain v0.6.0 (the
// list in its row.go). Update it when auditchain changes its columns.
const auditColumns = "seq, id, at, action, outcome, reason, actor_kind, actor_id, actor_name, actor_via, actor_run, actor_channel, " +
	"target_kind, target_id, target_name, request_id, correlation_id, ip, user_agent, via, details, sealed, prev_hash, hash"

// auditBytes is the size of an event as auditchain's PrunePreview (prune.go)
// measures it: the length of each column, summed. The category's total and its
// cleanup preview use it too, so a preview is never larger than the total, and
// the total minus a preview is the size of what stays. The size is an estimate:
// it leaves out indexes and free space in the database file.
func auditBytes() string {
	return "octet_length(" + strings.ReplaceAll(auditColumns, ", ", ") + octet_length(") + ")"
}

// auditStorage measures the audit log. Cleaning it cuts the oldest part off
// the chain; what remains still verifies.
func (a *App) auditStorage() storage.Category {
	c := storage.Table{Name: "audit_events", Time: "at", Bytes: auditBytes()}.Category(a.Store, "audit", "Audit log",
		"What people and the server did. The newest event is always kept.")
	// The chain decides what Prune removes, so it also measures that.
	c.Due = func(ctx context.Context, before time.Time) (storage.Amount, error) {
		events, bytes, err := a.Store.Chain.PrunePreview(ctx, before)
		return storage.Amount{Count: events, Bytes: bytes}, err
	}
	c.Clean = func(ctx context.Context, before time.Time) (storage.Amount, error) {
		due, err := c.Due(ctx, before)
		if err != nil {
			return due, err
		}
		all := due.Count
		due.Count, err = a.Store.Chain.Prune(ctx, before)
		if err != nil {
			// Stopped between two batches: the size is that of what went. Prune
			// cuts from the oldest, so what was due and stayed comes first now.
			var stayed int64
			serr := a.Store.Read().QueryRowContext(context.WithoutCancel(ctx), "SELECT coalesce(sum(size), 0) FROM (SELECT "+
				auditBytes()+" AS size FROM audit_events ORDER BY seq LIMIT ?)", all-due.Count).Scan(&stayed)
			if due.Bytes -= stayed; serr != nil {
				due.Bytes = 0 // unknown, so claim nothing
			}
			err = errors.Join(err, serr)
		}
		return due, err
	}
	return c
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
		Kinds: map[string]rbac.Permission{"job": identity.JobsRead},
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
		Workers:  []func(context.Context){func(ctx context.Context) { _ = a.relay.Run(ctx) }},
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
			httpapi.AddSettings(ops, a.Store, settings.Webhooks, a.Webhooks.Wake)
		},
		Settings: []settings.Raw{settings.Webhooks},
		Kinds:    map[string]rbac.Permission{"webhook": identity.WebhooksRead},
		Workers:  []func(context.Context){func(ctx context.Context) { a.Webhooks.Run(ctx) }},
		Storage: []storage.Category{storage.Table{Name: "webhook_deliveries", Time: "created_at", Bytes: "length(payload) + length(last_error) + 100",
			Keep: "status IN ('pending', 'failed')"}.
			Category(a.Store, "webhook_deliveries", "Webhook deliveries", "Events sent to webhooks. A cleanup leaves those still to be sent.")},
		TerraLink: func(l *link.Link) error { return terralink.Webhooks(a.Webhooks, a.log)(l) },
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
