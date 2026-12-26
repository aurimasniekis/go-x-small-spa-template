<!-- template:file -->
# Requests to go-x

The template implements these itself, because three or more applications needed
the same code and go-x has no package for it. Each request says what would let
the code here be deleted. The API proposals are taken from working code in this
repository; names are open. All are additions: nothing existing has to change,
unless "Compatibility" says so.

Ordered by how much duplicated code they remove.

## 1. `auth/sqlusers`: a SQLite user store and its administration

- **Now:** `auth/sqlstore` keeps sessions, tokens and login state. Users, their
  roles, recovery codes and SSO identities are written by every application.
- **Needed:** the store, and a service with the rules that are easy to get
  wrong: usernames without case, the last administrator cannot be deleted,
  disabled or demoted, nobody changes their own role, disabling ends sessions
  and tokens in the same transaction, two-factor reset, optimistic versions.
- **Use cases:** Foreman, Chronicle and Cirrus `internal/identity`; here
  `internal/identity`.
- **API:** `sqlusers.New(db *sqlitedb.DB, opts...) *Store` implementing what
  `webapi` asks of a user store, `sqlusers.Migrations() fs.FS`,
  `NewService(store, policy) *Service` with `Create`, `Update(ctx, id, input, ifVersion)`,
  `Delete`, `ResetTwoFactor`.
- **Compatibility:** new package. Its migrations need names that do not collide
  with tables applications already have, or a table prefix.
- **Consumer:** `webapi.New(webapi.Config{Users: sqlusers.New(db)})`.
- **Tests:** two concurrent demotions leave one administrator; a disabled
  user's session and token fail at once; the `webapi` conformance suite.

## 2. `webhook`: outgoing webhooks

- **Now:** nothing. `outbox` queues, but signing, retries per receiver, secret
  rotation and delivery history are copied.
- **Needed:** enqueue in the caller's transaction, event patterns, HMAC
  signature with a timestamp, growing pauses with a limit, `netpolicy` on every
  connection including redirects, manual retry, retention.
- **Use cases:** Chronicle and Cirrus `publish/webhooks.go`; here
  `internal/publish`.
- **API:** `webhook.New(db, keyring, policy, opts...)`, `Enqueue(ctx, tx, Event)`,
  `Run(ctx)`, `Sign`, `Verify(secret, header, body, now, tolerance)`.
- **Compatibility:** new package; the header name must be configurable, since
  receivers of the existing applications check theirs.
- **Consumer:** `hooks.Enqueue(ctx, tx, webhook.Event{Type: "user.created", Data: …})`.
- **Tests:** a rolled-back transaction sends nothing; a private address is
  refused after a DNS change; an old signature fails; a restart continues.

## 3. `settings`: typed sections with secrets

- **Now:** nothing; every application stores JSON with its own secret rules.
- **Needed:** one row per section with a version, defaults, validation, and
  secrets sealed with `keyring`. A secret is never returned; leaving it out
  keeps it, a value replaces it, and only an explicit clear removes it.
- **Use cases:** `settings/settings.go` of Foreman, Chronicle, Cirrus; here
  `internal/settings`.
- **API:** `var Mail = settings.Define[MailValues]("mail", defaults, validate, settings.Secrets("password"))`,
  `Mail.Get(ctx, q)`, `Mail.Put(ctx, tx, values, secrets, ifVersion)`,
  `Mail.Secret(ctx, q, "password")`.
- **Compatibility:** new package.
- **Consumer:** `v, etag, err := Mail.Get(ctx, db)`.
- **Tests:** an empty string does not overwrite a stored secret; secrets do not
  appear in values, errors or audit entries; a lost update is refused.

## 4. `jobs`: periodic jobs that can be seen and started

- **Now:** `jobs.Periodic` blocks and tells nobody what it did.
- **Needed:** a list of jobs with interval, last and next run, duration, error,
  runs and failures; start one now; never two runs of one job at a time.
- **Use cases:** `app/app.go` of Foreman, Chronicle, Cirrus; here `internal/scheduler`.
- **API:** `jobs.NewScheduler(log, jobs.Job{Name, Description, Every, Run}...)`,
  `Run(ctx)`, `Status() []Status`, `Start(name) error` (`jobs.ErrRunning`).
- **Compatibility:** `Periodic` stays.
- **Consumer:** `go s.Run(ctx); s.Start("retention")`.
- **Tests:** start during a run answers `ErrRunning`; a panic counts as a
  failure and the job runs again; shutdown waits for a running job.

## 5. `humakit`: one rule per operation, and a registry

- **Now:** `RequireRules` checks that a rule exists. The registry that connects
  an operation with its permission and its MCP class is copied. `Install`
  changes a global of huma, so servers made in parallel (tests) race.
- **Needed:** declare operation, permission and MCP exposure together; read
  them back for the MCP server and the documentation; `Install` safe to repeat.
- **Use cases:** `httpapi/api.go` of Foreman, Chronicle, Cirrus and here.
- **API:** `ops := humakit.NewOperations(api, can)`,
  `humakit.Add(ops, op, rule, handler)`, `ops.List()`.
- **Compatibility:** `Install` keeps its signature.
- **Consumer:** `humakit.Add(ops, op, humakit.Can(UsersManage), h)`.
- **Tests:** an operation without a rule fails at start; 100 parallel
  `Install` calls under the race detector.

## 6. `auth/setup`: the first administrator

- **Now:** passwords in environment variables, or a command.
- **Needed:** while no user exists, a one-time token in the log opens a setup
  page. Throttled, constant time, and only one of two parallel requests wins.
- **Use cases:** here `internal/setup`; Foreman, Chronicle and Cirrus bootstrap
  from the environment only.
- **API:** `setup.New(users, throttle)`, `NewToken() string`, `Required(ctx)`,
  `Complete(ctx, token, input)`.
- **Compatibility:** new package.
- **Consumer:** two operations, `GET` and `POST /setup`.
- **Tests:** a wrong token is throttled; an invalid password does not use the
  token up; the endpoint is gone once a user exists.

## 7. `storage`: what takes up space, and cleaning it up

- **Now:** nothing.
- **Needed:** categories (a table, or files in a directory) with count, bytes
  and oldest entry; a cleanup by age with an exact preview. For the audit log
  this needs `auditchain.PrunePreview(ctx, before)`, since only the chain knows
  what it may remove.
- **Use cases:** here `internal/storage`; disk usage pages of Foreman and Orbit.
- **API:** `storage.Table{…}`, `storage.Files(dir, suffix)`,
  `Cleanup(ctx, id, olderThan, dryRun) (Result, error)`.
- **Compatibility:** new package; one new method on `auditchain.Store`.
- **Consumer:** `storage.New(db, dir, categories)`.
- **Tests:** the preview equals what the cleanup removes; the newest entry of
  the audit chain stays and the chain still verifies.

## 8. Smaller ones

| Package | Needed | Today here | Tests |
| ------- | ------ | ---------- | ----- |
| `httpserver` | a context for streams that ends when draining starts, and closing connections that never sent a request | `internal/drain` | shutdown with an open SSE stream and a silent connection takes less than a second |
| `mcpserver` | end `subscriptions/listen` when draining; `WithPermissionFilter(can)` | `internal/drain`, `internal/mcpapi` | a tool the caller may not use is neither listed nor callable |
| `outbox` or go-pulse | a Pulse publisher that connects again when its settings change, with a status | `internal/publish/pulse.go` | against an embedded NATS server, including a change of credentials |
| `sqlitedb` | **a bug, first of all these:** `DB.attempt` must call `rollback(ctx, conn)` when `BEGIN` returns an error. A context canceled at that moment leaves the transaction open, and every later write fails until a restart | `internal/store/driver.go` | `TestCanceledBegin` in `internal/store` |
| `sqlitedb` | `Backup(ctx, path, dir, keep)`: consistent, keeps the newest n | `internal/store/backup.go` | a backup during writes opens and passes `integrity_check` |
| `auth/webapi` | its OpenAPI description, with exported request types | `internal/httpapi/authdocs.go` | every route is described and every description has a route |
| `auth/webapi` | choose token or session, set the audit actor, end streams when a session ends | `internal/app/app.go` | a signed-out browser's event stream closes |
| `apperr` | `WithRetryAfter(d)` | the field is set by hand | the header is present on 429 |
