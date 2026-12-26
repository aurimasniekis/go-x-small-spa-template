<!-- template:file -->
# Migration strategy

How each reference application can move to `ts-x-ui` and to more of go-x. This
is a plan only: none of the applications has been changed, and a migration needs
its own approval. Findings are in
[reference-applications.md](reference-applications.md),
[component-inventory.md](component-inventory.md) and
[design-system.md](design-system.md).

Effort is relative, not a time estimate. **S**: mostly import changes, behaviour
stays. **M**: adapters or several rewritten screens. **L**: data, contracts or
central features change.

| Application | Frontend | Backend | Overall | Main reason |
| ----------- | -------- | ------- | ------- | ----------- |
| Chronicle | S | S | S | UI copies identical to Foreman, same auth contract |
| Cirrus | S to M | S | M | as Chronicle, plus charts and more own settings |
| Foreman | M | S | M | source of the library, but the most call sites and special screens |
| Playhead | M | L | L | other session and error contract, no go-x |
| Orbit | L | L | L | as Playhead, with twice Foreman's frontend, offline data and own tables |

**Order: Chronicle, Cirrus, Foreman, Playhead, Orbit.** Chronicle tests the
library with the least risk. Cirrus tests charts. Foreman follows when the
library is stable. Playhead comes before Orbit because their backends share most
auth and storage code: what is solved there applies to Orbit.

## Steps for every application

Each step can be released alone. Do not start one while the previous one still
has visual or test differences.

1. **Record the present state.** Playwright screenshots in both themes at phone,
   rail and desktop widths, plus the existing tests and axe checks.
2. **Tokens.** Import the library's CSS; keep the application's own tokens in a
   small file after it. Delete `tokens.css`.
3. **Theme.** Provider, theme switch, script that sets the theme before paint.
   Keep the old storage key, or users lose their choice.
4. **Primitives.** Turn `components/ui/*` into re-exports of the library, then
   change imports in a second change. The first change is small and easy to undo.
5. **Display components.** Code block, diff, markdown, key-value list, notices.
6. **Layout and navigation.** Shell, sidebar, tab bar, header, palette.
7. **Form controls.** Switch rows, secret fields, schema form, date fields.
8. **Tables.** `DataTable` first; leave special tables alone.
9. **Settings.** Registry, layout, section form.
10. **Feature pages.** Audit, users, tokens, auth, integrations.
11. **Backend duplicates.** Only after go-x has the shared module.

Tailwind must scan the library's files (`@source`), or its classes are missing
in the build. Overlay stack, shortcuts and toasts must exist once: while old and
new copies are mixed, Escape can close two layers. Move
`lib/{overlay-stack,shortcuts,announce}` in step 4 together with the primitives.

## Chronicle

| Item | Finding |
| ---- | ------- |
| Frontend architecture | same as Foreman: file routes, Query, typed OpenAPI client, 165 files, 15,088 lines |
| Component library | `components/ui` identical, except `code-editor` (97) |
| Theme | dark and light; sidebar 220 px; no chart tokens |
| Shared infrastructure | shell, audit, auth, users, tokens, settings: 91 to 100 percent |
| Duplicated | `SwitchRow`, `SecretDialog`, webhook and Pulse panels (with Cirrus), `identity`, `settings`, `publish` in Go |
| ts-x-ui candidates | everything in `/theme`, `/layouts`, `/navigation`, `/auth`, `/audit`, `/users`, `/tokens`, `/settings`, `/integrations`. It gives `RadioCards`, `CheckboxGroup`, `SheetSection`, `SingleSignOn`, `MasterDetail` |
| go-x candidates | users and roles, settings sections, webhooks, record in one transaction |
| Compatibility work | compact sidebar density; `readOnly` settings fields; a permission type for the adapter |
| Behaviour that may change | sidebar text and heights; ligatures off in code |
| Risks | approvals shortcuts (j, k, a, e, r) depend on scopes: test them after the shell moves |
| Effort | **S** |

Order: steps 1 to 10 as listed, approvals last with `MasterDetail`.

## Cirrus

| Item | Finding |
| ---- | ------- |
| Frontend architecture | same as Foreman, 195 files, 22,584 lines |
| Component library | identical, except `code-editor` (97) and `data-table` (96) |
| Theme | dark and light; sidebar 220 px; ember, weather and chart tokens |
| Shared infrastructure | as Chronicle; `settings.health` 57, `lib/live` 78 |
| Duplicated | integrations with Chronicle, `SwitchRow`, `SecretDialog`; 13 tables by hand |
| ts-x-ui candidates | as Chronicle, plus `/charts`. It gives `TimeChart`, `ChartLegend`, `PanelHeading`, one-time token in snippets |
| go-x candidates | as Chronicle; network allow list settings |
| Compatibility work | keep `bg-chart-1` names or alias them; weather colours as application tokens passed to the chart; focusable table region must be in the library first |
| Behaviour that may change | chart tooltip position and colours if the chart is generalized |
| Risks | charts are drawn on canvas: ordinary tests do not see errors, so compare screenshots in both themes |
| Effort | **M**: charts and hand-written tables; all else is S |

Order: steps 1 to 6, then charts (first `history`, then `forecast`, `compare`
last because it uses every feature), then steps 7 to 10.

## Foreman

| Item | Finding |
| ---- | ------- |
| Frontend architecture | the source of the library's structure, 163 files, 19,078 lines |
| Component library | the origin; `run-status` and `bar-chart` exist only here |
| Theme | the reference |
| Shared infrastructure | all of it |
| Duplicated | is the original of what C and W copy |
| ts-x-ui candidates | all. It gives `SchemaForm`, `BarChart`, secret form pattern |
| go-x candidates | users and roles, settings sections. It has newer go-x versions than C and W |
| Compatibility work | WebAssembly in the CSP for the terminal; nested forms in trigger dialogs; select nonce |
| Behaviour that may change | little, if the library keeps Foreman's defaults; touch sizes become larger where they were not set |
| Risks | it runs agents: a mistake in run screens has a cost. The execution feed and terminal stay as they are |
| Effort | **M**: much code depends on the parts, but few contracts change |

Order: steps 1 to 10. Triggers and credentials after tables.

## Playhead

| Item | Finding |
| ---- | ------- |
| Frontend architecture | same tools, older structure, 134 files, 10,956 lines; no table, palette or editor packages |
| Component library | primitives 80 to 100 percent; other colour names |
| Theme | dark only |
| Shared infrastructure | MCP pages, install row, watch, OAuth consent, shared with Orbit |
| Duplicated | nearly the whole auth, store and platform backend with Orbit |
| ts-x-ui candidates | `/theme`, `/layouts`, `/navigation`, `/forms`, `/charts`, `/integrations`. It gives `Heatmap`, readable bars, `FileDrop`, URL filters |
| go-x candidates | `auth/*`, `auth/oauth`, `sqlitedb`, `sqlmigrate`, `outbox`, `changefeed`, `keyring`, `config`, `spa`, `mcpserver`, `sqlbackup` |
| Compatibility work | see below |
| Behaviour that may change | confirm dialogs focus Cancel, not Confirm; light theme appears; settings would become sections of the server |
| Risks | signed-out users, tokens in scripts, encrypted Spotify credentials |
| Effort | frontend **M**, backend **L** |

Order:

1. Tokens with the alias file, forced dark theme, primitives.
2. Shell with the mini player in the slot, tab bar with a fixed tab list.
3. An adapter that maps the present session, errors and CSRF token to the
   library's interfaces. The backend does not change yet.
4. MCP, statistics charts, upload.
5. Backend, in the order below. Auth pages move to the library only then.

## Orbit

| Item | Finding |
| ---- | ------- |
| Frontend architecture | same tools, 354 files, 40,232 lines; offline queue, own service worker, own tables and board |
| Component library | primitives 80 to 100 percent, chip 70; other colour names |
| Theme | dark only |
| Shared infrastructure | as Playhead |
| Duplicated | with Playhead as above; 91 touch height overrides |
| ts-x-ui candidates | as Playhead, plus palette and later tables. It gives `ListGroup`, `Combobox`, delivery log, install row |
| go-x candidates | as Playhead, plus `objstore` or `s3`, `telegram`, `sqlidempotency`, `ical`; push has no go-x module |
| Compatibility work | shell slots for the capture bar and three overlay hosts; sidebar children for the view tree; client hooks for offline and `Idempotency-Key` |
| Behaviour that may change | page width 1400 to 1600; touch sizes; light theme |
| Risks | changes waiting in the offline queue across an update; push subscriptions; iOS layout of the installed application |
| Effort | **L** |

Order: as Playhead. Keep the table layout, board, composer, offline code and
service worker in Orbit. Never change the queue's format and the API client in
the same release.

## Backend move for Orbit and Playhead

Both have the same problems, so solve them once, in Playhead.

| Part | Now | go-x | Effect |
| ---- | --- | ---- | ------ |
| Passwords | argon2id `m=65536,t=3,p=2`, NFKC | same format documented by `auth/password` | hashes should carry over; **test with real hashes first** |
| Sessions | SHA-256 as hex, own table and cookie | binary digests, `auth_*` tables | everyone signs in again |
| API tokens | `orb_<prefix>_<secret>` in Orbit, hash as hex | `auth/token` | needs an adapter, or tokens are issued again |
| TOTP secrets, credentials | AES-GCM `v1.<key>.<b64>`, key file | `keyring`, `sqlkeystore` | decrypt and seal again in a migration |
| Migrations | 17-digit versions in `schema_migrations` | `sqlmigrate`, which refuses a foreign table | a one-time bridge that checks the old version, renames the table and records a baseline |
| Audit | plain rows | hash chain | keep old rows in their table; the chain starts at the move |
| Errors | `{error: {code, message}}` | problem+json | breaks other API clients: announce, or serve both for a while |
| Permissions | `items.read` | `items:read` style | map names in stored tokens |
| OAuth server | own, complete | `auth/oauth` | compare features first, Orbit's client metadata documents above all |

Order: `config`, `spa` and HTTP middleware; then `sqlitedb` and the migration
bridge; then keys; then password, users, sessions and tokens together; then
audit, changes and outbox; OAuth and MCP last. Back up the database before every
step that changes it, and rehearse on a copy of real data.

## New shared Go modules

The numbers are changed lines between Chronicle and Cirrus, of the total.

| Candidate | Evidence | Note |
| --------- | -------- | ---- |
| Users and roles | `identity/users.go` 2 of 308, `store.go` 63 of 269 | roles as a parameter |
| Record: change, audit and feed in one transaction | `store/store.go` 24 of 224 | |
| Webhooks | `publish/webhooks.go` 78 of 611 | event catalogue as a parameter; Orbit uses the same signature format |
| Pulse publisher | `publish/pulse.go` 31 of 193 | keep apart, so that go-x core does not depend on go-pulse |
| Settings sections | same function set in F, C and W; C and W differ in 329 of 448 lines | extract `Section`, `Get`, `Put`; the sections differ, not the idea |

## Risks for all

| Risk | Answer |
| ---- | ------ |
| A library change breaks several applications | exact versions, changelog, screenshots in the library |
| Two versions of React, Query or Radix in one bundle | peer dependencies and `dedupe` |
| Options grow until components are hard to use | extract when two applications need it; otherwise pass a slot |
| Applications lose their character | logo, accent, navigation, density and own pages stay theirs |
| Fixes go to old copies during the move | delete an old file in the change that replaces it |

## Not verified

No migration was tried. Password compatibility, the migration bridge, the alias
CSS and the slots are conclusions from reading code, not from running it.
