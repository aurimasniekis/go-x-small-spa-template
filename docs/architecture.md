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
- **The sign-in API is described by go-x,** which serves it.
  `internal/httpapi/document.go` adds that description to the published OpenAPI
  document, never to the registered operations, so no sign-in operation is an
  MCP tool. Two different things of one name, or one operation ID used twice,
  stop the start.
- **Optimistic versions.** Things that are edited have an ETag. A change based
  on an old version answers 412 and the form keeps what was typed. A form
  takes the values and the ETag together, when it opens: a later ETag with
  earlier values would overwrite the change in between.
- **Secrets are never returned.** The API says that one is stored. Leaving it
  out keeps it; removing it is explicit. They are sealed with the master key.
- **Live updates name, they do not carry.** The stream says "user 42 changed"
  and the interface fetches what it shows, which checks permissions as any
  request does. A stream ends with the session or token that opened it.
- **Streams follow the caller's roles.** A stream remembers the roles it read
  from the database. Whatever changes the roles or the state of an account
  writes a `user` entry to the change feed in the same transaction, so the
  stream reads them again when it reaches one of its caller's own account,
  before it decides about that entry and those after it. New code that changes
  roles must record the change too. Entries have no gaps between their numbers
  until old ones are cleaned up; after a gap the stream also reads again. The
  numbers count all changes, also those a reader may not see.
  - A stream that is behind may still name changes made before a role was
    removed, but none made after it that the caller may not see.
  - If the roles cannot be read, the stream ends before the change it could not
    decide about. The client reconnects after the last change it was sent.
  - What a role may do is part of the program. A new version starts with new
    streams. An application that changes it while running is followed from the
    next change on, if `App.rolePermissions` answers with the new definition.
- **A change is stored only while its caller may make it.** For a request
  with a caller, `store.Tx` first confirms in the transaction of the write that
  the session or API token is still valid, the account enabled and the
  operation's permission held. A refused change stores nothing, answers 401
  when the session or token has ended (a disabled account too) and 403 when
  only the permission is gone, and is audited as `denied` under the name of the
  change.
  - The permission comes from the operation's rule; Terraform handlers get it
    from the context `terralink.Allow` returns. A request whose caller cannot
    be confirmed, or for which nothing was required, cannot write.
  - The server's own work says so: `store.System` (setup, the command line,
    start-up, jobs, also those someone started) or `store.Unconfirmed`. Then `store.Tx` is a
    plain transaction. A context with neither a caller nor one of these cannot
    write, so a fresh context in a handler is refused. `store.System` does not
    take a request's caller out of the confirmation.
  - `store.Unconfirmed` is for what the server records about work already done,
    such as a delivery attempt or a tool call, and for writes with their own
    check, which includes single sign-on.
  - The database's own `DB.Tx` and `Write()`, which `store.Store` embeds, ask
    nothing. They are for start-up and background work only.
  - go-x removes old audit events in batches, each in a transaction of its
    own, and the caller is confirmed in every one (`store.Confirmation`). A
    cleanup that is refused between two batches stops: what it removed stays
    removed, and the answer and the audit entry state how much that was. The
    chain measures each batch as it deletes it, so cleanups that run at the
    same time each state what they removed. A cleanup of webhook deliveries
    works the same way, 500 at a time.
- **Accounts are go-x `auth/sqlusers`.** `identity.Store` is what signing in
  and a user's own account use. `identity.Users` is how accounts are managed,
  with the module's rules: the last administrator stays, nobody changes their
  own roles, and only an administrator changes or makes one.
  - These writes use the module's transactions, not `store.Tx`. The caller is
    confirmed there with `store.Confirmation`, the version of the form is
    compared with the account that transaction reads, and `identity.Store`
    records the change in it.
  - go-x takes a change only with the current version, so in `identity.Users`
    saving and deleting an account take turns. Never call `Update` or `Delete` inside a
    write transaction.
  - The account tables belong to the module, which checks them at every start.
    Write accounts through these two types, never with SQL.
- **Account changes confirm the session.** The sign-in API puts a check in
  the context of each account change a signed-in user asks for, and when they
  create or revoke an API token of their own. The account store and the token
  store call it in the transaction that writes, so the session must be live and
  the account unchanged at that moment. A refused change stores nothing,
  answers 401 (linking an identity redirects with `sso_error=failed`) and is
  audited with the reason `account_changed`. The account store is go-x
  `auth/sqlusers`; the token store in `internal/identity` does this in
  `Tokens.change`. A wrapper around either store has to pass the context on.
  Sessions and accounts share one database.
- **A change of an account and its audit entry are one.** The server runs
  go-x's `webapi.WithStrictAudit`. For what stays (password, second factor,
  recovery codes, linked identities, the account of a first single sign-on, a
  revoked API token) the sign-in API puts a record function in the context of
  the write, and the store calls it last in its transaction, only when
  something changed. When the entry cannot be stored, nothing is changed and
  the request fails; single sign-on redirects with `sso_error=failed`. A new
  write of this kind does the same: check it with
  `webapitest.RunChangeRecord`.
  - A sign-in, second-factor step, reauthentication or new API token is
    recorded before the client gets the session or token, and fails without
    the entry. When the entry of a second-factor step or of confirming it is
    you cannot be stored, the person has to sign in again, and a recovery code
    used in that step stays used.
  - How many sessions a password change or an unlink ended is known only
    afterwards. It is in a second entry, `password.change_sessions`
    (`sessions_revoked`) or `identity.unlink_sessions` (`sessions_ended`).
    Failing to store that one is only logged.
  - Signing out and ending sessions never wait for the audit log, so a broken
    log cannot stop someone from ending access. Such an entry can be lost.
- **SQLite with one writer.** Enough for one server and simple to back up. An
  application that needs several servers needs another store.

## A request

`httpserver` → security headers, request ID, log, metrics → session or token →
CSRF check for sessions → rule of the operation → handler → `store` transaction,
which confirms the caller again
→ JSON, or a problem document. Unknown addresses below `/api` answer 404 as a
problem; everything else is the interface.
