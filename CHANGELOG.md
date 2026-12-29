# Changelog

This project follows [Semantic Versioning](https://semver.org).

## Unreleased

First version.

- **Accounts move to go-x `auth/sqlusers`.** The three entries below and the
  one for go-x `auth/webapi` v0.10.0 are the steps of one move. Each says what
  differs and what to take over. **The database step has no way back: without a
  backup from before, you cannot return to the version before.** To take all
  steps at once, in this order.

  If your copy is older than these entries, work through the older ones as well,
  from the oldest to the newest. Look for "has to", and for "Applications with
  modules of their own" in the entry about webhooks.

  1. While the old version still runs, do what has to happen before the upgrade:
     choose another `jit_role` if the one you have may manage users, move
     columns of your own out of the account tables, and stop using
     `users.disabled`. The entries say how.
  2. Raise `auth/webapi` to v0.10.0, `auth/sqlstore` to v0.9.4 and
     `auth/sqlusers` to v0.5.0, run `go mod tidy`, and take over the files the
     entries name, as the template has them now. The call of
     `webapi.ReportExisting` asked for below is then part of `auth/sqlusers`.
  3. Try the new version on a copy of your database.
  4. Stop the server, back up with the `backup` command of the old version, and
     keep the copy and the master key somewhere else. If it says
     `invalid uri authority`, set `STARTER_DATA_DIR` to the full path of the data
     directory for this command.
  5. Start the new version. Read the log, sign in, and look at the Users page.

  To take one step at a time, go from the oldest entry to the newest, and take
  the files from the template's commit of that step.
- **Accounts are managed through go-x `auth/sqlusers`.** The database and the
  paths and fields of the API do not change. What differs:
  - **Nobody can change their own roles** (403). Another administrator does it.
    The Users page has said so already, and does not offer it.
  - Only an administrator can change, disable or delete an administrator, reset
    their second factor, or make somebody one. Others who may manage users get
    403. The template has no such role. This matters when a role of yours has
    `users:manage`.
  - A new user name has at least 2 characters. That is for the first
    administrator too. Users with a shorter name keep it, and can be changed. A
    name may now start with a dot, dash or underscore.
  - A name to show has at most 200 characters, however many bytes they take.
  - Saving a user without a change adds no audit entry and no event.
  - An administrator without a password and without a linked identity no longer
    counts as the last administrator.
  - When several fields are wrong, the answer may name only the first one.
  - The reason stored with an ended session is now `account_disabled`,
    `account_enabled`, `account_deleted`, `password_changed` or
    `two_factor_reset`.
  - **An application made from the template has to:**
    - Take over `internal/identity`, `internal/app/app.go` and
      `internal/app/caller.go`. `identity.NewUsers` now also returns an error,
      `identity.RolesTx` is a method of `identity.Users`, and
      `identity.NormalizeUsername` and `identity.ValidUsername` are gone.
      `internal/httpapi/users.go` and the `create-admin` command in `cmd` only
      have new texts: take them too, and run `make gen`.
    - Check operations of its own that call `identity.Users` to change accounts:
      the caller now needs `users:manage` for that, whatever the operation
      requires. With an API token, the token needs it too.
    - Change accounts through `identity.Users` only, never with SQL.
    - Count the roles of groups when it reads roles: use `RolesNow` or
      `RolesTx`.
    - In tests that name a write transaction of accounts, use the new names, such
      as `sqlusers.update` for `user.update`. The names in the audit log stay.
- **Signing in goes through go-x `auth/sqlusers`.** Passwords, two-factor
  sign-in, recovery codes, sessions and API tokens work as before, and the
  database does not change. What differs is single sign-on with
  `provisioning: jit`:
  - The user name of a new account comes from the name the provider prefers: the
    part before `@`, in small letters, spaces as dashes, other characters left
    out, and a number added when the name is taken (`jane-2`). When less than two
    characters are left, it is `user`. Before, a name that did not fit or was
    taken became `sso-…`.
  - A new account stores the e-mail address, when the provider has verified it.
    See the security page. When the provider sends no name, the user name is
    shown.
  - No account is made before the first account exists.
  - Accounts that exist keep their names and get no address.
  - **The server does not start when `auth.oidc.jit_role` is a role that may
    manage users,** such as `admin`. With `provisioning: link` the role is not
    used, and the server starts. `admin` is checked before the database is
    opened, so a start that stops for it changes nothing. A role that gets
    `users:manage` from a module of your own is refused only after the database
    has been changed.
  - **An application made from the template has to:**
    - Choose another `jit_role`, before the upgrade, if the one it has may manage
      users.
    - Take over `internal/identity`, `internal/app/app.go` and
      `internal/app/sso.go`. `identity.NewStore` now takes the role of new single
      sign-on accounts.
    - In tests that name a write transaction of signing in, use the new names,
      such as `sqlusers.create_federated` for `user.create_federated`.
- **The account tables have the form of go-x `auth/sqlusers`.** Accounts,
  passwords, two-factor, recovery codes, linked identities, roles, sessions, API
  tokens, preferences and webhooks stay as they are, and everybody stays signed
  in. The API does not change. Takes go-x `auth/sqlusers` v0.5.0 and
  `auth/sqlstore` v0.9.4. If you run an application already, read this first:
  - **Back up before the upgrade.** Use the `backup` command, and keep the backup
    somewhere else, together with the master key. The first start changes the
    database, and the version before cannot open it any more. Nor can it open a
    new database of this version: it says `unexpected column public_id`.
  - **Have free disk space of about four times the database.**
  - **Going back means restoring that backup.** What was stored since is not in
    it. The server also makes a copy of its own before it changes anything,
    below `snapshots` next to the database, but it replaces old copies with newer
    ones. An older backup can still be restored into this version: the next
    start moves it again.
  - **The move of the accounts is one step.** When it is refused, the database is
    as it was, and the version before can still open it. When the server is
    stopped during this step, nothing of the step is kept. 10,000 accounts take
    about a second.
  - **A later step of the same start can still fail.** The version before cannot
    open the database then either. This can happen when a waiting migration of
    your own uses `users.disabled`, when the disk gets full, or when an
    application that skipped releases is stopped between two migrations. Fix the
    cause and start again, or restore the backup.
  - **The server refuses to start, and names what it found,** when the database has:
    - a column of your own in `users`, `user_roles`, `user_identities` or
      `user_recovery_codes`,
    - a table, view, trigger or index of your own that uses
      `user_recovery_codes`,
    - a view, trigger or index of your own that uses `users.disabled`. Some
      that only name `users` and `disabled`, or `"disabled"` in double quotes,
      are refused too, to be safe,
    - something of your own named `auth_groups`, `auth_group_roles`,
      `auth_group_members` or like one of their indexes, `user_roles_role`,
      `user_recovery_codes_new` or `auth_api_tokens_public_id`,
    - a role, linked identity or recovery code of an account that does not exist,
      or an empty role.
  - A view or trigger of your own that was broken already, or a trigger that
    refuses updates of `users`, can also stop the move. Nothing is changed then.
  - **To remove something first,** do it in a release before this one, or by
    hand with the server stopped. A migration of your own in the same release
    comes too late, because the template's migrations run first.
  - The log has a warning when no enabled administrator has a password or a
    linked identity. `create-admin` adds one.
  - Ending a session that has ended already still succeeds, and adds no
    `session.revoke` entry to the audit log.
  - **An application made from the template has to:**
    - Move columns it added to the four tables above to a table of its own,
      before the upgrade. Tables that refer to `users` stay as they are. Adding a
      column to `users` in a migration of its own does not work on new databases
      either.
    - Replace `users.disabled` in its own SQL by `users.disabled_at`: the time in
      Unix milliseconds, 0 for an enabled account. Remove views, triggers and
      indexes that use the old column before the upgrade, and add them again
      after it.
    - Look for `users.disabled` in its own migrations too. The template's run
      first, so one of yours that uses the column fails on a new database, and
      on an old one that does not have it yet. Before you upgrade, make sure that
      no migration that still waits to run uses the old column. SQLite may
      accept a view or trigger that uses it, and fail only later.
    - To change a migration of its own that has run already, do not edit the SQL
      file: the server then refuses to start (`applied migration was changed`).
      Put a Go migration with the same number in its place, in the `Go` list of
      its set in `migrations.Sets`, and delete the file.
    - A core migration of its own with version 3, 4 or 5 collides with the
      template's. If it has never run anywhere, move it to the application's
      set. If it has run, do not move or renumber it: the template's migration of
      that number would count as done. Do not upgrade before you have a plan for
      it.
    - Raise `github.com/aurimasniekis/go-x/auth/sqlstore` to v0.9.4, add
      `github.com/aurimasniekis/go-x/auth/sqlusers` v0.5.0, and run
      `go mod tidy`. Take over `migrations`, `internal/store/store.go`,
      `internal/storetest` and `internal/identity` in the same step.
    - Try it on a copy of its database first.
- Takes ts-x-ui 0.6.1, which only fixes bugs. A refusal of a field that is not
  on the screen now shows above the form, with the field's name, also on the
  setup page and on the password form. A refused role in the user dialog is
  shown at the Role field. The question for turning off two-factor sign-in says
  that the user is signed out too. Long webhook addresses are cut short in the
  list, and the full address is in the title and in the drawer.
  **An application made from the template has to:**
  - Set `@aurimasniekis/ts-x-ui` to 0.6.1 in `web/package.json` and in
    `minimumReleaseAgeExclude` of `web/pnpm-workspace.yaml`, and install.
  - Take over the two texts of the two-factor question in
    `web/e2e/flow.spec.ts`.
  - In a form of its own with `FormErrors`, remove a message it prints itself
    for a field that is not shown: it now appears twice.
- **Takes go-x `auth/webapi` v0.10.0.** Signing in looks and works the same, and
  the database does not change. What differs:
  - Two first single sign-ons of one person at the same time make one account
    with one `user.signup` audit entry, not two.
  - A single sign-on that cannot reach the provider is in the audit log, as a
    failed `login` or `session.reauth` with the reason `sso_unavailable`.
  - When the database's answer to a password change is lost, the server reads
    the account again. If the new password is stored, the change succeeds. If
    the server cannot tell, it ends the other sessions of the account.
  - An API token asked for with a lifetime out of range gets a clearer message.
  - **An application made from the template has to:**
    - Raise `github.com/aurimasniekis/go-x/auth/webapi` to v0.10.0 and run
      `go mod tidy`.
    - Call `webapi.ReportExisting` in `CreateFederated` of its user store when
      the identity is linked already (`internal/identity/store.go`), or two
      sign-ups are still recorded.
- Takes ts-x-ui 0.6.0. The Users page now says itself what disabling or
  deleting an account, a new password and a two-factor reset end, so the
  template no longer has questions of its own for this. `GET /features` has
  `keeps_api_tokens: false` for it. A refused send moves to the first wrong
  field, and a list that could not be reloaded says so above the rows it keeps.
  **An application made from the template has to:**
  - Set `@aurimasniekis/ts-x-ui` to 0.6.0 in `web/package.json` and in
    `minimumReleaseAgeExclude` of `web/pnpm-workspace.yaml`, and install.
  - Add `"keeps_api_tokens": false` beside `"stops_webhooks": true` in
    `internal/app/app.go`. Without it the page says that API tokens work again
    once the account is enabled.
  - Give both facts to `AuthProvider` in `web/src/main.tsx` too: a constant
    `accountFacts` with `keeps_api_tokens: false` and `stops_webhooks: true`,
    given as `features={accountFacts}`. Without it the page says the wrong
    thing when `GET /features` fails. What is given there wins over the server,
    so change both together.
  - Take over `web/src/routes/_app.settings.users.tsx`, or keep of an own
    version only what the library does not say.
  - Read the changelog of ts-x-ui 0.6.0 for the rest. A message of its own for
    a failed reload of a `DataTable` with `error` is now a second one: remove it.
- **A transaction that is tried again stays right.** A cleanup of files or
  backups reports what it removed, and a webhook test leaves nothing behind. A
  webhook retry no longer waits for attempts of a try that was rolled back.
- **Webhooks of a disabled or deleted account are turned off**, in the same
  change, each with a `webhook.disable` audit entry. Enabling the account again
  leaves them off. A webhook has `created_by` and `disabled_reason`, and
  `GET /features` has `stops_webhooks`. A migration fills in the creators that
  the audit log still has; see webhooks and accounts in
  `docs/integration-contracts.md`. Check the other webhooks by hand, and those of
  accounts that are disabled or deleted already. The webhook list says who added
  a webhook and why it is off. **An application made from the template has to:**
  - If it disables or deletes accounts in code of its own, do it through
    `identity.Users`.
  - Take ts-x-ui 0.6.0 and its questions for disabling and deleting an account;
    see its entry above.
- **An account is not changed without its audit entry.** Takes go-x
  `auth/webapi` v0.9.0 with `WithStrictAudit`. A password change, two-factor
  changes, a used recovery code, linking and unlinking an identity, the account
  of a first single sign-on and revoking an API token are stored together with
  their entry, or not at all. A sign-in or a new token fails when it cannot be
  recorded. Signing out and ending sessions never wait for the audit log. The
  database does not change.
  - How many sessions a password change or an unlink ended moved to new
    entries, `password.change_sessions` and `identity.unlink_sessions`.
  - `POST /auth/logout` answers 500 when the session cannot be ended, instead
    of reporting success. The user stays signed in, and the interface says so.
  - `api/openapi.yaml` changes in some descriptions, and the single sign-on
    callback no longer lists a 401. Generate your clients again.
  - **An application made from the template has to:**
    - Raise `github.com/aurimasniekis/go-x/auth/webapi` to v0.9.0 and run
      `go mod tidy`.
    - Pass `webapi.WithStrictAudit()` to `webapi.New` (`internal/app/app.go`).
    - Take over the changes of `internal/identity/store.go` and `tokens.go`.
      A user store or token store of its own, and every wrapper around one, has
      to call `webapi.ChangeRecordFrom` the same way and pass the context on.
    - Change whatever reads `sessions_revoked` or `sessions_ended` from the
      audit log to read the new entries.
- The audit log has a `storage.cleanup_start` entry before a cleanup removes
  anything, and `webhook.test` and `webhook.retry` before a test or a delivery
  sent again. A cleanup that fails has the outcome `failure`, also when it
  removed nothing. **An application made from the template has to** use
  `store.Change.Stopped` where it set `Refused`; it now records any error
  there, not only a refusal.
- The audit log names only the scheme and host of a webhook's address.
- Takes ts-x-ui 0.5.0 and go-x `changefeed` v0.4.0. A page now asks for the
  changes of the last seconds when it loads, instead of missing them. The
  `position` of such a stream also has `latest`, so the interface knows which
  changes are replayed. A partly filled date or time field is no longer sent as
  an empty one: the form says so at the field. **An application made from the
  template has to:**
  - Set `@aurimasniekis/ts-x-ui` to 0.5.0 in `web/package.json` and in
    `minimumReleaseAgeExclude` of `web/pnpm-workspace.yaml`, and install.
  - Raise `github.com/aurimasniekis/go-x/changefeed` to v0.4.0.
  - In its own code, call `holdIncomplete(form)` before it sends from a form of
    its own with a date, time or number in it. It is for a form that does not use
    `FormRoot` or `SectionForm`. Check `replayed` before a toast or a sound for a
    live change.
  - Read the changelog of ts-x-ui 0.5.0 for the rest. Toasts are drawn into the
    body now, so CSS that reaches them through an element around `<Toaster />`
    no longer matches.
- **Changes of the last seconds.** `GET /changes?live=1&within=S` also sends
  the changes of the last S seconds before the live ones, so a change made
  between a page's data request and its stream is not missed. See live changes
  in `docs/integration-contracts.md`. Takes go-x `changefeed` v0.3.0; the
  database does not change.
- **Give up one event that Pulse refuses.** When the first waiting event is
  refused while Pulse is connected, the Pulse page shows it, and who may manage
  the settings can give it up, so that the ones behind it are sent. Two new
  operations, `POST /pulse/events/{id}/give-up` and `.../send-again`, and
  `refused` in the status; see Pulse events in `docs/integration-contracts.md`.
  A given up event may have been delivered. **An application made from the
  template has to** raise `github.com/aurimasniekis/go-x/outbox` to v0.5.0.
- Stored Pulse addresses are shown more exactly.
- Takes ts-x-ui 0.4.0. Read its changelog from 0.2.0 on for what behaves
  differently. **An application made from the template has to:**
  - **Check its time zone.** With a zone under Settings, General, every time is
    now shown in it, and times typed into date and time fields are read in it.
    Values already stored are not changed. Without a zone nothing differs. See
    Time zone in `docs/getting-started.md`.
  - Set `@aurimasniekis/ts-x-ui` to 0.4.0 in `web/package.json` and in
    `minimumReleaseAgeExclude` of `web/pnpm-workspace.yaml`, and install.
  - In its own code, follow the breaking changes of the library: `timeZones()`
    takes the values you have, date and time inputs have no `defaultValue` and
    count `step` from zero, an `overflow` of its own belongs on `<body>`, and
    there are changes for adapters and guards of its own.
  - A stored table layout can now have `spareWidth`. The preferences of the
    server take it as they are.
  - The server already accepts zones under their current names, also in the
    image. CI now checks the image for it.
  - Signing in again after a session ended leaves no "sign in" error.
<!-- example:begin -->
- A resource of the example has an optional time, `review_at`, to show how a
  typed time is stored. An application that keeps the example and has data gets
  the column at its next start (`internal/example/migrations/0002`). One that
  builds on the example's table copies the migration with it.
<!-- example:end -->
- An open resource form saves with the version it was opened with. Before, on
  the page of a resource, a change made elsewhere in the meantime was
  overwritten without a word. Now the save is refused, the form says so and
  keeps what was typed.
- Operations and their rules are registered with go-x `humakit` 0.4.1. Who may
  call what is the same, and so are the MCP tools, their names, classes and
  permissions, also for operations of your own.
  - `api/openapi.yaml` names the tool of each operation with `x-mcp-tool`.
    Nothing else in it changes.
  - The server does not start when the API has an operation without a rule.
    Before, it started and refused every call of such an operation.
  - The object of a permission has no colon. The server does not start with a
    rule that has one.
  - The server does not start when an operation of your own sets an
    `x-mcp-class` that is no class, or an `x-mcp-tool` or
    `x-mcp-permission` that is not a non-empty string, also while MCP is off.
- The description of the sign-in API in `api/openapi.yaml` comes from go-x
  `auth/webapi`, which serves it. The endpoints are the same. **If you generate
  a client from the document, generate it again:**
  - Operation IDs are go-x's and start with `auth`: `get-me` is now `authMe`,
    `login` is `authLogin`, `issue-token` is `authIssueToken`.
  - Schema names start with `Auth`: `WebapiMe` is now `AuthMe`,
    `HttpapiLoginInput` is `AuthLoginRequest`. The sign-in operations have the
    tag `auth`, the security scheme `AuthSession`, their CSRF header and each
    error status.
  - Errors of these operations are `AuthProblem`, not `ProblemError`, and
    their lists are no longer nullable.
  - The document lists every sign-in endpoint, also while API tokens are off or
    single sign-on is not configured. Such an endpoint answers 404.
- Takes go-x `auth/webapi` 0.8.0:
  - The operations and fields of the sign-in API are described. The token
    lifetimes name the default (30 days) and the longest (365 days) a token may
    have, and single sign-on redirects name the `sso_flow` parameter.
  - A single sign-on callback that fails goes back to the sign-in page with
    `sso_error`, also when the server itself failed. It answered an error
    document.
  - When a single sign-on is refused or fails after the provider's answer was
    verified, the audit log keeps the subject the sign-in provider sent.
- Events are sent to Pulse with go-x `natsoutbox` 0.2.0 and `outbox` 0.4.0, and
  go-pulse `pulseoutbox` 0.1.0. Events that wait at the update are kept, with
  their time, subject and ID. The API has the same paths and fields.
  - The server connects to Pulse on its own, at start and after a change of the
    settings, and keeps trying. Before, it connected only when there was an
    event to send.
  - Events wait without limit while there is no connection. Before, one was
    given up after 50 attempts, a few hours. An event that Pulse refuses while
    connected is given up only when Pulse has refused without a break for 7
    days and the event is 7 days old. A restart or a new connection starts the
    7 days afresh.
  - Removing the stored credentials while Pulse is on disconnects. The status
    says that no credentials are stored, and events wait.
  - New settings that do not work leave the earlier connection in use, and the
    status shows the error. Before, it was dropped at once. Turning Pulse off
    disconnects.
  - An event that Pulse can never take, such as one with a subject outside
    `evt.`, is given up at once and counts as `dead`.
  - **Check your subject prefix.** Saving now refuses one that does not start
    with `evt.` or has other than `a` to `z`, `0` to `9`, `_` and `-` between
    the dots, such as `evt`, `starter` or `evt.MyApp`. One stored earlier is
    named in the status of Pulse: correct it, because events made with it are
    given up.
  - Each address of a list is checked when the settings are saved: it needs its
    scheme, and only `ws` and `wss` take a path.
  - An address stored with a user name is shown and saved without it: check the
    list before you save.
  - After a wrong subject prefix is corrected, the status no longer shows the
    errors of the events made with it.
  - Credentials are removed from error texts.
- Webhooks are sent with go-x `webhook` 0.2.0. If you run an application with
  webhooks already, read this first:
  - **The first start moves the stored data.** Every webhook, signing secret and
    delivery is kept, and what waits is sent once. 40,000 deliveries take a few
    seconds. If the move fails, the database is as it was and the server does not
    start; the message says why. Have free disk space of about four times the
    database before the first start. The database file stays larger afterwards.
  - **Going back means restoring the snapshot** that the server makes before it
    changes the database, below `snapshots` next to it. The version before cannot
    read the new tables. What was stored or sent since the update is not in the
    snapshot.
  - **What waited for a disabled webhook is given up once**, at the move. Such a
    delivery is `dead` with the error `the webhook is disabled`. Enable the
    webhook and send it again if you still want it.
  - **Event filters in other forms are replaced** by the events they match now:
    `*.created` becomes `user.created` and the like, and does not include events
    added later. So are the filters of a webhook with more than 100, or with
    names over 255 bytes. A webhook whose filters match no event is disabled.
    `#fragment` is removed from addresses. The log names each webhook that
    changed.
  - A delivery with a next attempt more than 6 hours ahead, which only a wrong
    clock sets, is sent at once.
  - **Applications with modules of their own:** add the events of each module to
    `eventNames` in `internal/app/modules.go` before the first start. Otherwise
    old filters in other forms, such as `*.created`, lose the events of your
    modules, and a webhook that has no other events is disabled. Columns you
    added to `webhook_deliveries` are not kept, and a core migration of your own
    with version 3 collides with the move. After the start, the log lines that
    begin with `webhooks:` name each webhook that was changed or disabled.
- From now on events that wait for a webhook when it is disabled stay, and are
  sent when it is enabled again. The webhooks page and `waiting` in the API say
  how many wait.
- Other changes of webhooks:
  - "Send test" and "Send again" answer after about the webhook's timeout and 5
    seconds, also when the delivery still waits; it is sent later then. "Send
    again" for a delivery of a disabled webhook waits until that is enabled.
  - The answer 410 ends a delivery at once. A longer `Retry-After` is kept to,
    up to 6 hours.
  - Requests have the header `Starter-Attempt` too, and the `User-Agent`
    `go-x-webhook`. Receivers that check the `User-Agent` have to accept it. The
    signature and the other headers are as before.
  - Errors are short, such as `status 500`, `timeout` or `connection failed`.
  - A receiver whose last answer took 2.5 seconds or more, or timed out, gets
    one request at a time. It holds up the others much less than before.
  - The address of a webhook is checked when it changes or the webhook is
    enabled. One that the settings forbid by now can still be renamed and
    disabled. The API takes addresses of up to 2048 bytes.
  - An event of more than 1 MiB is refused with the change it is about.
  - New webhooks have IDs that start with `whe_`.
  - The retention time and a cleanup on the storage page count from the end of a
    delivery, not from its start. A cleanup confirms its caller before each 500
    deliveries. One that is refused in between stops, and the answer and the
    audit log say how much went.
- The audit log names a change `access_ended` or `permission_removed` only when
  its caller was refused. A 401 or 403 that a change answers for a reason of its
  own no longer gets such an entry.
- Creating or revoking an API token of one's own confirms the session and the
  account in the transaction that writes. A refused request stores nothing,
  answers 401 and is audited with the reason `account_changed`; the entry of a
  token that was not created names no token. Takes go-x `auth/webapi` 0.7.0.
  With it, unlinking an identity ends its sessions, and the first single
  sign-on of a new account puts its role in force, also when the client hangs
  up.
- A change stream that has ended sends no more of the changes it had already
  read. The client gets them when it resumes.
- Backups are made with go-x `sqlbackup` 0.1.1. If you run an application with
  data already, read the three changes first:
  - **New names.** A backup is now `starter-20260102T030405.000Z.db`, with
    milliseconds. It was `starter-20260102T030405Z.db`. A script that looks for
    the old name has to look for the new one.
  - **Two files for each backup.** Next to the copy is
    `starter-20260102T030405.000Z.db.manifest.json`, with its size and
    checksum. A script that moves or syncs backups has to take both.
  - **Old backups are no longer removed automatically.** The command deletes
    only backups that have a manifest, so those made before this update stay,
    beside the new ones that `--keep` counts. Once you have new backups you
    trust, delete the old ones yourself or clean them up on the storage page.
    Also delete `starter-*.partial` files left by an interrupted backup: they
    are not removed any more.
- The backup command checks the integrity of the new copy before it writes the
  manifest, and then verifies the copy against it. A copy that fails is removed,
  the command fails and no older backup is deleted. It also deletes no older
  backup when `--keep` or more of them are dated later than the new one, which
  happens after the clock went back. What an interrupted backup leaves in a
  `.partial-*` directory is removed by a later run after 24 hours. The command
  prints the full path of the copy.
- The backup command works with a relative data directory, such as the default
  `data`. It failed with `invalid uri authority`.
- A cleanup of backups on the storage page removes each copy with its manifest,
  and counts both in the size. It always keeps the newest backup, and the newest
  one that still matches its manifest, even when newer ones are broken. While no
  backup with a manifest does, it also keeps the newest older one that is a
  database of this application and passes the integrity check. Its preview does
  the same. Both read whole backups, so they take longer for a large database.
  When a backup cannot be read, nothing is removed, and the answer says which
  one and why.
- When the folder of the backups cannot be read, the storage page and
  `GET /storage` say why. They answered only `internal error`.
- The documentation says how to restore a backup and how to undo that, also with
  the container image.
- Background jobs run on go-x `jobs` 0.3.0. What behaves differently:
  - After a job is started by hand, its next scheduled run is one full interval
    after that run. Before, the schedule did not move.
  - What a job started by hand writes is recorded in the audit log as the job.
    Who started it is in the `job.run` entry.
  - The change stream no longer names jobs (kind `job`). The jobs page asks
    again while a job runs.
  - A job does not run when its `job.run` entry cannot be stored. When only the
    commit fails, this counts in `runs` and `failures`, but not in the metrics.
  - A failed run is logged as a warning, `jobs: task failed`, not as an error.
    The log attribute with the job's name is `task`; it was `job`.
    A panic is logged as an error with its stack, and `last_error` begins with
    `jobs: panic:`.
  - `last_run_at` and `next_run_at` are in UTC.
- An event filter of a new or changed webhook is an event name (`user.created`),
  the start of names followed by `.*` (`user.*`), `*`, or empty for every event.
  Other patterns, such as `*.created`, are refused with 422, and in Terraform
  with an error on `event_types`.
- A new or changed webhook takes at most 100 filters, with names of at most 255
  bytes. Its URL has at most 2048 bytes and no `#fragment`. More is refused with
  422, and in Terraform with an error.
- A change of a webhook checks its name, URL and filters only after the ID and
  `If-Match`: with an unknown ID, or a missing or old `If-Match`, it answers
  404, 428 or 412 where it answered 422 before.
- The Terraform contract is 1.0.1, because a description changed. A client that
  pins the schema of 1.0.0 gets 409 `incompatible_contract` until its pinned
  schema is updated.
- A save is no longer refused behind a proxy that changes the ETag of a
  compressed answer. The proxy may make the ETag weak (`W/"…"`) or add the
  coding (`"…-gzip"`, `"…-br"`); the server accepts those for the same version.
  An older version still gets 412. A proxy that removes the ETag still gets 428;
  see the reverse proxy notes in the getting started guide. go-x `humakit`
  v0.4.1 does this.
- Disabling an account, and an administrator's reset of its password or
  two-factor sign-in, revoke the account's API tokens for good, also when there
  is no second factor to turn off. Enabling the account again brings none back:
  automation needs a new token. Enabling an account that was disabled
  before this update revokes the tokens it still holds. If a token cannot be revoked, nothing is
  changed and the request fails. The audit entry has `access_ended` and
  `tokens_revoked`. Changes of roles or names revoke nothing, and neither does a
  password that people change themselves. Takes go-x `auth/token` 0.11.0.
- Tests no longer fail on a busy machine because a write transaction waited for
  the disk: test databases do not sync. Slow work inside a transaction still
  fails them.
- `make test-store-limit` is less sensitive to a busy machine: it runs one test
  at a time and, on Linux, keeps the test databases in `/dev/shm`.
- The list of resources is dimmed only while the rows of another search,
  filter, order or page are on their way, not each time a change makes it load
  again.
- A write has to say whose it is. `store.Tx` refuses a context that names
  neither the caller of a request nor, with `store.System` or
  `store.Unconfirmed`, the server's own work. The context of a job or a
  module's worker says so already.
- A storage cleanup is recorded in the audit log also when the caller hangs up,
  and when a removal fails halfway: the entry says what was removed and has
  `incomplete`.
- The first administrator is created with go-x `auth/setup` v0.1.0. Its setup
  token is 43 characters instead of 26. Starting the server stops with an error
  if the token cannot be made.
- A setup request from a client whose address is unknown is refused with 503,
  as before, and the answer is 404 once an account exists.
- A wrong setup token is refused with 403 and the words the server had before.
  Two small differences from before stay: when the throttle cannot record the
  wrong token, the answer is 403, not 500; and a right token clears the failures
  of its address even when the password is too weak.
- A cleanup of the audit log confirms its caller before each batch. When their
  access ends, or the permission goes, it removes no more and answers 401 or
  403. What it removed stays removed: the answer says how many entries that
  was, and the audit log has the cleanup as `denied` with the count and size.
- Cleanups of the audit log that run at the same time each state what they
  removed themselves, in entries and in bytes. It takes go-x `auditchain`
  0.9.0.
- A change is stored only while its caller may make it. The transaction that
  writes confirms the session or API token, the account and the permission.
  Otherwise nothing is stored, the answer is 401 when the session or token has
  ended (also for a disabled account) and 403 when only the permission is gone,
  and the audit log has the change as `denied`.
- An open change stream follows the caller's roles, with a session and with an
  API token, which still hears no more than its scope. After a role is removed
  or the account is disabled, the stream names no change made later that the
  caller may not see; one that is behind may still name changes made before. If
  the roles cannot be read, the stream ends, and the client resumes where it
  was.
- New roles are put in force also when the caller who saved them hangs up.
- An MCP `subscriptions/listen` ends within 30 seconds of its token being
  revoked or expiring, or its owner being disabled. A tool call already running
  then finishes and is answered.
- Take go-x `auth/webapi` 0.5.2 and `auth/session` 0.7.0. The account store
  confirms the session and the account in the transaction that stores a change
  of the password, two-factor sign-in, recovery codes or linked identities. A
  refused change stores nothing, answers 401 (linking an identity redirects
  with `sso_error=failed`) and is audited with the reason `account_changed`. Linking an identity to an account
  with two-factor sign-in needs a session that passed the second factor.
- Single sign-on of a disabled account, with provisioning on, returns to the
  sign-in page. It answered 500.

- Resetting a user's two-factor sign-in ends their sessions and their change
  streams, as resetting their password or disabling the account does. If the
  sessions cannot be ended, nothing changes and the request fails.

- The storage page sizes the audit log with go-x's audit chain: the length of
  each stored column, summed. The size is an estimate. It leaves out indexes
  and free space in the database file. The total and the cleanup preview use the
  same measure, so a preview is never larger than the total. The count of events
  is exact.
- Sign-in, the end of streams and shutdown come from go-x `auth/webapi` 0.4.1,
  `httpserver` 0.3 and `mcpserver` 0.6. What behaves differently:
  - The audit log records how someone acted as go-x does: `via: "token"` with
    the token's ID in `run`, or `via: "session"` with the session's ID. Old
    entries keep the old text (`via: "token <id>"`, and nothing for a browser),
    so a search for one form does not find the other. Events of the sign-in
    endpoints for API tokens carry this too; the
    sign-in event itself carries no `via` and no `run`.
  - A change stream opened with an API token ends within 30 seconds of the
    token being revoked or expiring, or its owner being disabled. Before, it
    stayed open.
  - A session's change stream closes without a final `end` event, within 30
    seconds or at once after a sign-out. It also closes when the session is
    renewed, as after a password change; other open tabs may then need a
    reload. A client that
    waits for `end` must also handle a closed connection.
  - An `Authorization` header that is not `Bearer` (a proxy's `Basic`, say) no
    longer hides the session: the cookie counts, with its origin and CSRF
    checks.
  - `Authorization: Bearer` without a token answers 401, also where no sign-in
    is needed.
  - Unlinking a single sign-on identity also ends sessions of earlier versions
    whose provider is no longer configured.
  - A sign-in, a session change or a new token that runs at the same time as a
    password reset or the disabling of the account is taken back.
  - A password change made while the hashing cost of passwords is being raised
    no longer answers 409.
  - With `auth/session` 0.6.1, renewing a session can no longer lose a "sign
    out everywhere" of the same user that runs at the same time.

- CI runs the store tests once more without `-race`, where a write transaction
  may hold the write lock for 100ms rather than 500ms. Work of 100 to 500ms
  inside a transaction now fails that step too. `make test-store-limit` runs
  the same tests locally, and applications made from the template have it.
- A settings change that is tried again names each field once in the audit log.
