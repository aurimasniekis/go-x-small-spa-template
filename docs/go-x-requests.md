<!-- template:file -->
# Requests to go-x

The template implements these itself, because three or more applications needed
the same code and go-x has no package for it. Each request says what would let
the code here be deleted. The API proposals are taken from working code in this
repository; names are open. All are additions: nothing existing has to change,
unless "Compatibility" says so.

Ordered by how much duplicated code they remove.

## 1. `webhook`: outgoing webhooks

**Done in `webhook` v0.2.0**, which this template uses through
`internal/publish`. Two things still differ and stay in the template:

- `Retry` starts the count of attempts again only for a finished delivery. For
  one that waits for its next attempt the template sets the count to 0 itself,
  in the same transaction. An option of `Retry` would replace that write to the
  module's table.
- The size of what `PurgeTx` removes is measured here, with a copy of the
  module's selection, so that a cleanup can say how much went. If `PurgeTx`
  returned the bytes, as `auditchain.PruneMeasured` does, the copy could go.

## 2. `settings`: typed sections with secrets

- **Now:** nothing; every application stores JSON with its own secret rules.
- **Needed:** one row per section with a version, defaults, validation, and
  secrets sealed with `keyring`. A secret is never returned; leaving it out
  keeps it, a value replaces it, and only an explicit clear removes it.
- **Use cases:** several applications; here `internal/settings`.
- **API:** `var Mail = settings.Define[MailValues]("mail", defaults, validate, settings.Secrets("password"))`,
  `Mail.Get(ctx, q)`, `Mail.Put(ctx, tx, values, secrets, ifVersion)`,
  `Mail.Secret(ctx, q, "password")`.
- **Compatibility:** new package.
- **Consumer:** `v, etag, err := Mail.Get(ctx, db)`.
- **Tests:** an empty string does not overwrite a stored secret; secrets do not
  appear in values, errors or audit entries; a lost update is refused.

## 3. `auth/setup`: the first administrator

**Done in `auth/setup` v0.1.0**, which this template uses through `internal/setup`.
The adapter over the user store is about 30 lines. Two things still differ and
stay in the template: the module answers 409 once a user exists, where the
template's API answers 404, and it lets clients with an unknown address share
one throttle limit, so the template refuses them with 503. An option for either
would remove the mapping.

## 4. `storage`: what takes up space, and cleaning it up

- **Now:** nothing.
- **Needed:** categories (a table, or files in a directory) with count, bytes
  and oldest entry; a cleanup by age with an exact preview. For the audit log
  this needs `auditchain.PrunePreview(ctx, before)`, since only the chain knows
  what it may remove. The template uses it, with `Size` for the total and
  `PruneMeasured` to confirm the caller in each batch and to say what went.
- **Use cases:** here `internal/storage`; disk usage pages of other applications.
- **API:** `storage.Table{…}`, `storage.Files(dir, suffix)`,
  `Cleanup(ctx, id, olderThan, dryRun) (Result, error)`.
- **Compatibility:** new package. The `auditchain.Store` method is done.
- **Consumer:** `storage.New(db, dir, categories)`.
- **Tests:** the preview equals what the cleanup removes; the newest entry of
  the audit chain stays and the chain still verifies.

## 5. Smaller ones

| Package | Needed | Today here | Tests |
| ------- | ------ | ---------- | ----- |
| `auth/sqlusers` | the account as signing in sees it, read in a given transaction, for the check of a change that another store writes | a second copy of that query in `internal/identity/tokens.go` | the same account as `UserByID` inside a write; a disabled one is not found |
| `jobs` | a way to know that `Scheduler.Run` takes `Start`, and a step between accepting a `Start` and the run, to record who asked | `Ready` and the lock in `internal/scheduler` | a start right after `Run`; a run whose record fails does not begin |
