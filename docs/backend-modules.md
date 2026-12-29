# Backend modules

| Package | What it does |
| ------- | ------------ |
| `cmd/starter` | commands: serve, create-admin, backup, config, openapi, version |
| `cmd/demo` | the server with demo data, for `make demo` |
| `internal/app` | puts everything together; `modules.go` is the list of modules |
| `internal/config` | configuration and names of the application |
| `internal/store` | database, transactions with `Record`, backup |
| `internal/identity` | accounts (go-x `auth/sqlusers`), API tokens, preferences, roles and permissions |
| `internal/setup` | the first administrator |
| `internal/httpapi` | operations of the built-in modules |
| `internal/settings` | typed settings with sealed secrets |
| `internal/scheduler` | background jobs |
| `internal/storage` | usage and cleanup |
| `internal/publish` | webhooks and Pulse |
| `internal/mcpapi`, `internal/terralink` | the API for assistants and for Terraform |
| `internal/webui` | the embedded interface |
| `internal/apptest` | a whole server for tests |

## Turning modules on and off

`features.*` in the configuration. `mcp`, `pulse` and `webhooks` are off by
default because they talk to other systems. `GET /features` tells the interface.

## Adding a module

<!-- example:begin -->
`internal/example` is a complete one to copy.
<!-- example:end -->

1. Make `internal/<name>` with the types and a service. Change data inside
   `store` transactions and call `Record` with the kind, id and action. Name
   the transaction after the action, such as `resource.create`: a refused
   caller is audited under it. Pass on the context of the request; in
   TerraLink handlers, the one `terralink.Allow` returns. The context of a job
   or worker already says that the server writes. A worker that acts for a
   person must check that person's access itself: that mark does not. Other
   work of the server's own marks its context with `store.System` or
   `store.Unconfirmed`. Never write for a request with `st.DB.Tx` or
   `st.Write()`: they do not confirm the caller. Rows that only some users may
   see are filtered in the `WHERE`, before `LIMIT` and any count.
2. Put its tables into `migrations`. Released migrations are never edited. If
   it has events, add them to `eventNames` in `internal/app/modules.go`: the
   migration of stored webhooks needs the names before the modules exist.
   Your tables may refer to `users (id)`. Do not add columns to the account
   tables: go-x checks them at every start and accepts only its own.
3. Declare the operations with `httpapi.Add`, never with `huma.Register`. Each has
   a rule: `httpapi.Public()`, `httpapi.SignedIn()` or
   `httpapi.Can(permission)`. The object of a permission has no colon. The
   server does not start when a rule is missing.

   Each operation is also an MCP tool, named after its ID in snake_case:
   `list-things` is `list_things`. A `Public` one is left out. To leave out
   another, set `Extensions: map[string]any{mcpserver.ExtClass:
   mcpserver.ClassExcluded}`. The same key takes another class (`GET` is
   `read`, `DELETE` is `destructive`, the rest is `write`), and
   `mcpserver.ExtTool` another name. The tool of a `Can` operation needs the
   rule's permission. A `SignedIn` or `Public` one may ask for one of its own
   with `mcpserver.ExtPermission`.
4. Return a `modules.Module` and add it in `internal/app/modules.go`, with a
   switch in `internal/config` if it should have one. Building it must not use
   the store: `New` also builds the modules before the database is open, to
   learn their permissions.
5. Give the new permissions to roles in `internal/identity`.
6. Test it through HTTP with `apptest`: without a permission, with an old
   version, and with the module off.
7. Add some of its data to `cmd/demo/data.go`.
8. `make gen`, then [the interface](frontend-modules.md).

Fields of `modules.Module` you can leave empty: `Events`, `Kinds`, `Settings`,
`Jobs`, `Workers`, `Storage`, `Checks`, `TerraLink`.
