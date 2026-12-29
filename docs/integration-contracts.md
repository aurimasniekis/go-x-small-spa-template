# Integration contracts

What the Go server promises to `ts-x-ui`'s default adapters. `api/openapi.yaml`
is generated from the server and is authoritative for shapes; this page says
what is stable and why. Everything is below `/api/v1`.

## Conventions

| Topic | Contract |
| ----- | -------- |
| Errors | RFC 9457 `application/problem+json` from go-x `apperr`: `status`, `code`, `title`, `detail`, `errors: [{field, message}]`; request ID in `X-Request-ID`; `Retry-After` on 429 |
| Sessions | HttpOnly cookie from go-x `auth/webapi`; unsafe requests need `X-CSRF-Token`, whose value `GET /auth/me` returns |
| Tokens | `Authorization: Bearer …`, same permissions model. With it the cookie is not read, and a bad or empty token is 401; other schemes leave the session |
| Audit actor | `via` is `session` or `token`, `run` the session's or the token's ID |
| Permissions | `object:action`; `*` matches anything |
| Lists | complete: `{items: []}`; paged: `{items: [], next_cursor?}` with `limit` and `cursor` |
| Versions | `ETag` on resources that can be edited, `If-Match` on `PUT`; 412 when someone else was faster |
| Secrets | never returned. `has_<secret>` says one is stored; leaving the field out keeps it; `clear_<secret>: true` removes it |
| Live changes | SSE `GET /changes` (go-x `changefeed`): `position`, `change {seq,type,id,action}`, `gap`. With `live=1&within=S` (whole seconds) the changes of the last S seconds come before the live ones, and the `position` then has `within` and `latest`, the newest change at that moment: changes up to it are replayed, later ones are new. S can be at most 300, and at most 1,000 changes are replayed; a `position` without `within` means the client must fetch its data again. Set S to the seconds since its data request began, plus a margin (for example 10). A change is sent only if the caller's roles and, with a token, its scope allow it. New roles count for every change made after them; a stream that is behind may still send changes made before a role was removed. The connection closes, with no last event, when the session or token ends (checked every 30 s, at once after a sign-out), when the caller's roles cannot be read and when the server shuts down: reconnect |

## Endpoints

| Endpoint | Module | Notes |
| -------- | ------ | ----- |
| `/auth/*` | core | go-x `auth/webapi`: `me`, `login`, `login/2fa`, `logout`, `logout/others`, `reauth`, `password`, `2fa/*`, `sessions`, `tokens`, `identities`, `sso/*`. go-x describes them: operation IDs start with `auth`, schema names with `Auth`, and they are never MCP tools. The document lists all of them; with API tokens off or without single sign-on, theirs answer 404. When a single sign-on is refused or fails after the provider's answer was verified, the audit log keeps the subject the sign-in provider sent. A change of the account, a new session or a new token fails with 500 when its audit entry cannot be stored. `password.change` and `identity.unlink` are followed by `password.change_sessions` and `identity.unlink_sessions`, which carry the counts. `POST /auth/logout` answers 500 and keeps the cookie when the session cannot be ended: the user is still signed in and can try again |
| `GET /setup` `POST /setup` | core | public. `{required}`; `{token, username, display_name, password}` creates the first administrator with the one-time token from the server log and answers 201 with the account, without signing in; 403 for a wrong token, 429 after too many, 503 when the client's address is unknown, 404 once an account exists |
| `GET /features` | core | signed in. `{name, version, timezone, features: {<module>: bool}}`; `name` and `timezone` come from the general settings, an empty `timezone` means the browser's. The interface shows times and reads typed ones in that zone; the API takes and gives instants as RFC 3339, in UTC |
| `GET /access` | core | signed in. `{roles: [{id,label,description,permissions}], permissions: [{id,label}]}`, weakest role first |
| `GET/PUT /preferences` | core | the caller's own interface preferences: `{value: object}`, at most 64 KiB |
| `GET /version`, `GET /health` | core | go-x `buildinfo`, `health` |
| `GET/PUT /settings/{section}` | core | versioned; sections `general`, `retention`, and `mcp`, `pulse`, `webhooks` while their module is on |
| `/users`, `/users/{id}`, `/users/{id}/reset-two-factor` | users | versioned. A new password, disabling and a two-factor reset end the user's sessions and revoke their API tokens for good, as deleting does; disabling and deleting also turn off [the account's webhooks](#webhooks-and-accounts); a change of roles or names, and a password people change themselves, revoke nothing. Enabling a disabled account revokes any token it still holds. The audit entry has `access_ended` and `tokens_revoked`; for an enabling that changes no password, only `tokens_revoked`. After a two-factor reset the password alone signs in, so after a suspected takeover an administrator should set a new password too. Refusals name what is wrong in `errors` with the fields `username`, `display_name`, `password` and `roles`. 403: nobody changes their own roles, and whoever may manage users without being an administrator cannot change an administrator or make somebody one. 409: the name is taken, or it is the last administrator who can sign in. A new name needs 2 characters. Saving what is stored already answers 200, without an audit entry or event |
| `GET /audit-events`, `POST /audit-events/verify` | audit | filters `action, actor_id, target_kind, target_id, outcome, since, until` |
| `GET /jobs`, `POST /jobs/{name}/run` | jobs | `{name, description, interval_seconds, running, last_run_at, last_duration_ms, last_error, next_run_at, runs, failures}`; run answers 202 at once, 409 while the job is running and 503 while the server starts or stops. The next scheduled run is one interval after it. The audit log has the caller in `job.run` and what the run writes as the job. Jobs are not in the change stream: ask again while one runs |
| `GET /storage`, `POST /storage/{category}/cleanup` | storage | `{database: {size_bytes, wal_bytes}, disk: {total_bytes, free_bytes}, categories: [{id,label,description,count,bytes,oldest_at,cleanable}], checked_at}`; cleanup takes `{older_than_days, dry_run}`, both required, and answers `{count, bytes, dry_run}`. See [storage cleanup](#storage-cleanup) for the audit log |
| `GET /mcp-tools`, `GET /mcp-activity`, `POST /mcp` (at the root, not below the prefix) | mcp | tools come from the OpenAPI document; `POST /mcp` accepts API tokens only, never the session cookie. A `subscriptions/listen` ends with its token, checked every 30 s; a tool call already running finishes and is answered |
| `GET /pulse/status`, `POST /pulse/test`, `POST /pulse/events/{id}/give-up`, `POST /pulse/events/{id}/send-again` | pulse | `{state, error, url, client_id, since, pending, published, dead, last_error, refused}`, with `refused` as `{id, subject, error, since}`; all but the first need `settings:manage`; see [Pulse events](#pulse-events) |
| `/webhooks`, `/webhooks/{id}`, `/webhooks/{id}/test`, `/webhooks/{id}/rotate-secret`, `/webhook-deliveries`, `/webhook-deliveries/{id}/retry`, `/event-types` | webhooks | versioned; create and rotate-secret answer with `secret`, which is shown only then. `event_types` of a new or changed webhook takes event names (`user.created`), the start of names followed by `.*` (`user.*`) and `*`; an empty list means every event. A change may keep names that the webhook already has and no event has now. At most 100 filters, with names of at most 255 bytes; a new or changed `url` has at most 2048 bytes and no `#fragment`. `waiting` is how many events wait to be sent or tried again; see [webhook deliveries](#webhook-deliveries). `created_by` and `disabled_reason`: see [webhooks and accounts](#webhooks-and-accounts) |
| `GET /terralink` | terralink | what the Link serves, its resource types and their attributes |
| `/resources`, `/resources/{id}` | example | the removable example: server-side `q`, `tag`, `enabled`, `sort`, `limit`, `cursor` |

A disabled module's endpoints are not registered and answer 404 as a problem.

### Pulse events

A recorded change is queued for Pulse in the transaction of the change, while
Pulse is on. A change made while it is off is never published.

- **Connecting.** The server connects at start and after a change of the
  settings, and tries again with growing pauses of up to 30 seconds. Saving the
  settings does not wait for it; `POST /pulse/test` connects anew and waits.
- **Settings.** `url` is one address or several separated by commas. Each
  address of a list is checked: it has the scheme `nats`, `tls`, `ws` or
  `wss`, and only `ws` and `wss` take a path. `prefix` starts with `evt.` and
  has only `a` to `z`, `0` to `9`, `_` and `-` between the dots. A stored prefix
  that is not so is named in the status, and events made with it are given up.
  An address stored with a user name is shown without it, one that cannot be
  read may be left out, and saving the form stores what is shown: check the list
  before you save.
- **No credentials.** Removing the stored credentials while Pulse is on
  disconnects. The status says that no credentials are stored, and events wait
  until there are some.
- **New settings that do not work** leave the connection that is up in use, so
  events still go to where the old settings point, with the old credentials.
  `state` is `error` and `error` says why. Turning Pulse off disconnects.
- **Waiting.** Events wait while there is no connection, for any length of
  time, and go out in the order of the changes. Events that wait when Pulse is
  turned off go out when it is on again.
- **Repeats.** An event is sent again, with the same ID, when the answer of
  Pulse did not arrive: the connection was lost or Pulse answered too late, or
  the process was killed while sending. Pulse drops a repeat within 2 minutes
  of the first; a later one is stored again, so consumers should tolerate it.
- **Refusals.** An event that Pulse refuses for now (no stream, no permission)
  holds back the ones after it and is tried again, at most 5 minutes apart. It
  is given up only when Pulse has refused without a break for 7 days and the
  event is 7 days old. A restart of the server, a lost connection or a new
  connection (a changed address, CA or credentials, or a connection test) starts the 7 days afresh.
  One that Pulse can never take, such as one with a too large payload, is given
  up at once. `dead` counts both; they are removed after the retention time of
  finished events.
- **One event that is refused every time**, while Pulse would take others, holds
  back all later ones. The status shows the error, and the server log names the
  event's ID and subject (`outbox: publish failed, will retry`). Best change
  what Pulse refuses it for, such as a stream that does not cover the subject,
  or credentials that may not publish it. It is then sent at its next attempt
  and the others follow. If that cannot be done, give the event up. A refusal
  can also pass by itself, such as a full stream or a short restart, so wait
  first when it may.
- **The refused event.** `refused` in the status names the first waiting event
  while Pulse is connected and refuses it: an answer that says no, such as no
  stream, a full stream or a missing permission. Silence is not a refusal,
  because a Pulse that is out of reach looks the same. A missing stream is also
  silence while something else subscribes to the subject. `refused` is not
  stored. `since` is the first refusal of this event, and starts anew after a
  restart or a lost connection. Until the next attempt, up to 5 minutes later,
  the status has no `refused` then.
- **Giving up.** `POST /pulse/events/{id}/give-up` (`settings:manage`, the
  button on the Pulse page) takes only the event in `refused`. It is counted in
  `dead`, the ones behind it are sent in their order, and the audit log has
  `pulse_event.give_up` with its ID and subject. It answers 409 when the event
  is not the first one that waits any more, and 503 while it is first and not
  refused, or is being sent for longer than a few seconds: it still waits then.
  **A given up event may have been delivered**: an earlier attempt that got no
  answer may have reached Pulse.
- **Sending it again.** `POST /pulse/events/{id}/send-again`, with the ID from
  the audit log, queues it anew, as long as the retention has not removed it.
  It takes its old place, so it is normally first again and **holds back the
  others until it is sent or given up**. Pulse drops repeats by ID for two
  minutes only. While it waits, `last_error` still starts with `given up:` until
  the next attempt. The audit log has `pulse_event.send_again`. This entry says
  that it was asked for: it is written first, so after a stop or a failure at
  that moment the event is still given up. Ask again.
- **Size.** The outbox has no limit of attempts, age or size for waiting events:
  it grows with the changes made while they cannot be sent.

### Storage cleanup

A cleanup that is not a dry run has two entries in the audit log, both with the
category as target. `storage.cleanup_start` has who asked and
`older_than_days`. It is written first: when it cannot be, nothing is removed.
`storage.cleanup` has the result: `count` and `bytes` of what went. Its
outcome is `failure` when the cleanup ended with an error, and `denied` when
the caller may not go on; both then have `incomplete`. A caller refused before
anything went has a `denied` `storage.cleanup` without details and without the
category; the start before it names it. A start with no result means that the
server stopped, or could not write the result.

A cleanup of the audit log keeps the newest event, which is then its own start.
The event that was newest before goes too when it is old enough, and a dry run
counts it.

### Webhooks and accounts

A webhook keeps who added it: `created_by` has the account's ID and the name it
had then, also after the account is deleted. It is `null` when that is not known.
Somebody else who changes the webhook does not replace it.

Disabling or deleting an account turns off the webhooks it added, in the same
change: when that cannot be done, the account stays as it was. Each one gets a
`webhook.disable` entry in the audit log, with `reason` and `account_id`, and
has `disabled_reason`:

- `account_disabled`: the account was disabled.
- `account_deleted`: the account was deleted. A webhook that was off because the
  account was disabled gets this reason then, and another entry.

A webhook that a person had turned off keeps no reason. Enabling the account
again turns nothing on: a person who may manage webhooks does that, which clears
the reason. Losing the permission for webhooks, a password reset and a two-factor
reset change nothing. `GET /features` has `stops_webhooks: true`, and
`keeps_api_tokens: false` because [API tokens](#endpoints)
are revoked for good. ts-x-ui says both before an account is disabled or
changed.

With Terraform, a webhook turned off like this shows as drift, and applying a
configuration turns it on again unless it has `enabled = false`. Look at the plan.

Webhooks from before this was kept have their creator from the audit log, as far
as it still had the entry. Those without one are never turned off like this, and
neither are those of an account that was already deleted at the upgrade. Those of
an account that was already disabled then stay on until it is deleted. Check them
by hand.

### Webhook deliveries

go-x `webhook` sends them, within the limits and network rules of the webhook
and the settings at that moment. If the settings cannot be read, the attempt
fails and counts.

- Any 2xx answer is a success. A redirect is not followed and is a failure.
  After a failure the next attempt is in 30 seconds, then 1 minute, 2 minutes
  and so on, up to 6 hours. A longer `Retry-After` is kept to, up to 6 hours. After its
  last attempt, or the answer 410, a delivery is `dead`.
- `status` is `pending` before the first attempt, `failed` while another one
  follows, `succeeded` or `dead`.
- A disabled webhook gets no new events. What already waits for it stays, and is
  sent when it is enabled again. `waiting` says how much that is.
- `test` and `retry` answer once the receiver did. When that takes about 5
  seconds longer than the webhook's timeout they answer with the delivery as it
  is: a `pending` one is still going to be sent. `retry` gives a `failed` or
  `dead` delivery all its attempts again and answers 409 for any other.
- The audit log has `webhook.test` and `webhook.retry`, with the webhook as
  target and the IDs of the delivery and the event. The entry is written with the
  delivery, before anything is sent: when it cannot be, nothing is sent. It says
  that sending was asked for, not how it ended. A `retry` of a delivery that is
  being sent at that moment sends nothing more and has no entry.
- A delivery can arrive twice when the server stops while it is sent. Receivers
  should remember `Starter-Delivery-Id`. The other headers are
  `Starter-Event-Id`, `Starter-Event-Type`, `Starter-Attempt` and
  `Starter-Signature`, which is made of the time and the body with the
  webhook's secret.
- An event larger than 1 MiB is refused, with the change it is about.
- Finished deliveries are kept as long as the retention settings say, counted
  from their end.
