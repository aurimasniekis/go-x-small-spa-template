# Architecture

```text
browser ── HTTPS ──▶ one Go process ──▶ one SQLite file (WAL)
                     ├─ /            interface, embedded, strict CSP with a nonce
                     ├─ /api/v1      JSON API, described by api/openapi.yaml
                     ├─ /mcp         the same operations as tools (optional)
                     ├─ /terralink   the same resources for Terraform (optional)
                     └─ workers      jobs, webhooks, Pulse
```

## Who owns what

| Layer | Owner | Example |
| ----- | ----- | ------- |
| Generic server code | go-x | sessions, audit chain, migrations, SSE |
| Generic interface code | ts-x-ui | shell, tables, forms, settings pages |
| Composition | this repository | which modules exist, names, permissions |
| The product | `internal/<domain>`, `web/src/<domain>` | the example module |

Something generic that is missing goes to its library, not into this
repository.

## Decisions

- **A module is a value.** `modules.Module` holds the permissions, operations,
  events, settings, jobs and storage of one part. What is off is not in the
  list, so its endpoints do not exist, its jobs do not run and its permissions
  cannot be granted. Hiding a page is only for convenience.
- **One transaction per change.** `store.Record` writes the change feed, the
  audit entry and the outgoing events with the data. Nothing is announced that
  was rolled back.
- **The API is declared once.** An operation has a rule (public, signed in, or
  a permission); the server refuses to start without one. The OpenAPI file, the
  MCP tools and the TypeScript types come from it.
- **Optimistic versions.** Things that are edited have an ETag. A change based
  on an old version answers 412 and the form keeps what was typed.
- **Secrets are never returned.** The API says that one is stored. Leaving it
  out keeps it; removing it is explicit. They are sealed with the master key.
- **Live updates name, they do not carry.** The stream says "user 42 changed"
  and the interface fetches what it shows, which checks permissions as any
  request does. The stream names a change only to who may see it by the current
  roles, so a new role counts while the stream is open. Answers are kept per
  stream until the roles are loaded anew; while that is pending or failing,
  streams wait and lose nothing. A stream ends with the session or token that
  opened it.
- **SQLite with one writer.** Enough for one server and simple to back up. An
  application that needs several servers needs another store.

## A request

`httpserver` → security headers, request ID, log, metrics → session or token →
CSRF check for sessions → rule of the operation → handler → `store` transaction
→ JSON, or a problem document. Unknown addresses below `/api` answer 404 as a
problem; everything else is the interface.
