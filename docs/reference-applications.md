<!-- template:file -->
# Reference applications

What the five reference applications contain, where the best version of each
feature is, and which project should own it. Read from the source trees on
2026-12-26; the applications were not run and none was changed.

| Letter | Application | Repository (below `~/Projects/Golang`) | Frontend size (`web/src`, no generated or test files) |
| ------ | ----------- | -------------------------------------- | ------------------------- |
| F | Foreman | `foreman` | 163 files, 19,078 lines |
| O | Orbit | `orbit/orbit` | 354 files, 40,232 lines |
| C | Chronicle | `chronicle` | 165 files, 15,088 lines |
| W | Cirrus | `go-cirrus` | 195 files, 22,584 lines |
| P | Playhead | `go-playhead` | 134 files, 10,956 lines |

Percentages are line similarity to Foreman's file (Python `difflib`); 100 means
identical. Paths without a repository are below `web/src`.

## The main finding: two families

**Foreman, Chronicle and Cirrus are copies of one codebase.** `components/ui`
in C and W is identical to F except `code-editor.tsx` (97) and, in W,
`data-table.tsx` (96). All three use go-x, huma, the Terralink SDK and SQLite,
and share the go-x auth contract, light and dark themes, and database-backed
settings.

**Orbit and Playhead are an older lineage.** Their UI primitives are mostly
95 to 100 percent the same as Foreman's, but colour roles have other names, only
a dark theme exists, and session, client and auth code are different. Neither
backend imports go-x. Between the two, the backend is again nearly one codebase:
password code is identical, sessions differ in 8 of 370 lines, users in 16 of
359, `store/db.go` in none of 291.

Shared by all five: React 19.3.1, TypeScript 6.0.3, Vite 8.4.1, Tailwind 4.3.5,
`radix-ui` 1.8.3, cva, lucide-react, sonner, TanStack Query, Router, Form and
Store, Vitest, Playwright with axe, vite-plugin-pwa with a hand-written `sw.ts`,
openapi-typescript, Inter and JetBrains Mono, pnpm 11.23.0, Go 1.27.5.

| Dependency | F | O | C | W | P |
| ---------- | - | - | - | - | - |
| TanStack Table and Virtual, cmdk, CodeMirror, react-markdown | yes | yes | yes | yes | no |
| qrcode.react | yes | no | yes | yes | no |
| Specific | ghostty-web | dnd-kit, iconify, chrono-node | none | uPlot, iconify, weather icons | none |
| go-x | yes | **no** | yes | yes | **no** |
| go-pulse | 0.1.7 | 0.1.9 | 0.2.2 | 0.2.2 | 0.1.9 |

## Frontend feature matrix

"Owner" is the proposed owner. `ts-x-ui/<name>` is a subpath of
`@aurimasniekis/ts-x-ui`; "app" stays in the application; "template" is this
repository.

### Foundations and shell

| Feature | Implementations | Common | Application-specific | Best | Customization points | Depends on | Owner | Migration note |
| ------- | --------------- | ------ | -------------------- | ---- | -------------------- | ---------- | ----- | -------------- |
| Tokens, theme | `styles/{tokens,index}.css`, `components/shell/themes.ts` | CSS variables per theme, Tailwind palette off | O and P are dark only with other role names; W adds ember, weather and chart colours | F, plus W's chart drawing tokens | accent, logo, sidebar width, extra tokens | nothing | ts-x-ui/theme, /tailwind.css | alias CSS for O and P; see design-system.md |
| App shell | `components/shell/AppShell.tsx`; C, W 100; O, P 63 | sidebar, main, tab bar, palette, skip link, connection notice | O: capture bar, composer, view editor and folder hosts; P: mini player, no palette | F, with slots | `beforeTabBar`, `overlays`, bottom padding, optional palette, `data-shell` | router, session | /layouts | slots must exist before O or P can move |
| Sidebar, nav, tab bar | `Sidebar.tsx`: C, W 91; P 48; O 40. `nav.ts`, `TabBar.tsx` | nav from one list, permission filter, counts, 60 px rail | O: view tree, quick capture instead of search, sync status; O and P: five fixed tabs and a More page | F for data-driven nav; O for groups and slots | groups with an action, primary action, footer slot, item children, `match` | session permissions, counts query | /navigation | density differs: F header 56 px, C and W 52 |
| Command palette | `CommandPalette.tsx`, `palette.ts`; C, W 100; O 80; P none | pages, settings, actions, recent, search groups | search sources | F | item providers, async groups, keywords | cmdk | /navigation | |
| Page header | `PageHeader.tsx`; C, W 96; O, P 81 | title, back, actions, compact on scroll | app name in the document title; O wide is 1400 px, F 1600 | F | `appName`, `wide`, `back` | none | /layouts | |
| Settings framework | `features/settings/*`, `routes/_app/settings*.tsx` | registry drives navigation, phone list and palette | pages, groups | F; W's `registry.ts` shows groups and keywords used fully | entries, groups, permission | session | /settings | O and P settings are personal pages, not server sections |
| Settings section form | `SectionForm.tsx`; C 98 (adds `readOnly`), W 100; O, P none | draft, `If-Match`, conflict notice, field errors, save bar, leave blocker | fields | F plus C's `readOnly` | fields, readOnly, secret fields | `GET/PUT /settings/{section}` with ETag | /settings | |
| Shortcuts, overlays, announcements | `lib/{shortcuts,overlay-stack,keyboard,announce}.ts`, about 100 everywhere | same | none | F | scopes | none | root | import changes only |
| PWA | `sw.ts`: F 26 lines, P 32, O 266; `lib/sw-register.ts` 94; `lib/install.ts` in O and P (97 to each other) | precache, navigation fallback, update prompt | O: push, offline data, font cache. P: OAuth paths are network only | F for the worker, O and P for the install row and iOS viewport fix | network-only paths, app key | server must not cache `sw.js` | /application, /vite | O keeps its own worker |

### Authentication and administration

| Feature | Implementations | Common | Application-specific | Best | Customization points | Depends on | Owner | Migration note |
| ------- | --------------- | ------ | -------------------- | ---- | -------------------- | ---------- | ----- | -------------- |
| Session, permissions | `lib/session.ts`; C 80, W 81; O, P 13 | who am I, `can()`, sign-out | permission names; O and P use `items.read`, go-x applications `runs:read` | F | adapter, permission type | `/auth/me` or O/P `/session` | /auth | O and P need their own adapter, not a rename |
| Sign-in, second factor | `routes/sign-in.tsx`; C, W 96; O, P 26 | password, TOTP, recovery code, SSO buttons, safe `next` | logo, wording | F; O/P read FormData, which is safer with autofill | logo, name, providers | auth endpoints | /auth | |
| Re-authentication | `features/auth/ReauthDialog.tsx`; C, W 100; O, P 17 | retry the failed call once | O and P accept a code as well | F | adapter | server's reauth error code | /auth | |
| TOTP, recovery codes | `TOTPEnrollment.tsx`, `RecoveryCodes.tsx`; C, W 95 to 100; O, P 23 | enrol, confirm, download codes | app name in the file | F | app name | 2FA endpoints | /auth | |
| Single sign-on linking | C `features/auth/SingleSignOn.tsx` | link, unlink identities | none | C | providers | `/auth/identities`, `/auth/sso/{provider}/link` | /auth | not a separate component in F |
| Users | `UserDialog.tsx` 100, `settings.users.tsx` 100; none in O, P | list, role, disable, reset 2FA | roles | F | role list | `/users` | /users | |
| API tokens | `TokenDialog.tsx`; C 98, W 97; O, P own | scopes, expiry, shown once | permission presets, app name | F | permission groups | `/auth/tokens` | /tokens | |
| Audit log | `features/audit/*` 100 in C, W; none in O, P | filters, infinite list, details, verify chain | labels | F | action labels, target links | `/audit-events` | /audit | O and P have a plain server log, without a chain |
| Health | `HealthStatus.tsx` 100; `settings.health.tsx` C 100, W 57 | checks, version | W: provider checks | F | extra sections | `/health`, `/version` | /settings | |
| Retention | `settings.retention.tsx`; C 53, W 47 | days per category, 0 keeps forever | categories | F form; W has the most categories (10) | field list | settings, storage | /storage | |

### Data display and input

| Feature | Implementations | Common | Application-specific | Best | Customization points | Depends on | Owner | Migration note |
| ------- | --------------- | ------ | -------------------- | ---- | -------------------- | ---------- | ----- | -------------- |
| Tables | `ui/data-table.tsx` F, C, W 96; O `views/layouts/table/TableLayout.tsx` and `webhooks/DeliveriesTable.tsx`; P none | sort, row click, skeleton, virtual rows | O: resize, reorder, grouping, pinning, saved layout | F for the base, O for column management | column defs, row id, density, row headers | TanStack Table and Virtual | /tables | no application has selection or a pagination component |
| Load more, infinite lists | O, P, C and F, all by hand | "Load more" or "Show older" button, error below the list | grouping by day (P) | P `features/history/HistoryPage.tsx` | labels | cursor pages | /tables | small `LoadMore` component |
| List filters in the URL | P `features/playlists/useLibraryFilter.ts`, O `webhooks/search.ts` | text box is local, URL follows after 250 ms, replaces history | keys | P | schema, delay | router | /tables | |
| Charts | W `components/charts/TimeChart.tsx`; F `ui/bar-chart.tsx`; P `features/stats/{TimelineChart,Heatmap}.tsx` | none shared | weather colours, listening stats | W for time series; F for stacked bars; P for keyboard and touch reading and heatmap | series, axis formatters, sync key, bands | uPlot for W only | /charts | see component-inventory.md |
| Code editor and block, diff, markdown | `ui/{code-editor,code-block,diff-view,markdown}.tsx` in F, C, W; O has its own editors | CodeMirror loaded lazily | F: tolerates empty JSON | F | language, theme by variables | CodeMirror | root, /forms | |
| Schema-driven form | F `features/forms/{SchemaForm.tsx,schema.ts}` | none | none | F | `x-multiline`, JSON fallback | JSON Schema subset | /forms | generic already |
| Condition and filter builders | O `views/editor/FilterBuilder.tsx`; W `features/rules/ConditionEditor.tsx` | rows of field, operator, value; all or any | field catalogues | none is generic | | | app | extract controls only |
| Dates | O `items/inspector/fields/DateField.tsx` (natural language), native inputs in O, W, C | formatting in `lib/format.ts` | O: chrono parsing | O for typed dates; C and W `lib/timezones.ts` for zones | presets, zone, 12/24 h | chrono-node | /forms; chrono optional | O hard-codes a dark colour scheme |
| Drag and drop | O board and `labels/ValuesEditor.tsx` (dnd-kit) | none | board statuses | O, including "Move to…" and announcements | | dnd-kit | app, maybe `SortableList` later | only one application has it |
| File upload | P `features/imports/ImportPage.tsx`, O attachments | drop zone, hidden input, progress, problems per file | accepted types | P | accept, multiple, validate, send with progress | raw upload with CSRF header | /forms `FileDrop` | |
| Icon picker | O `components/icon-picker/*` | none | Iconify sets | O | | iconify | app | |
| Offline data | O `lib/offline/*`, `SyncStatus.tsx` | none | queue, persistence, conflicts | O | | IndexedDB | app | hook in the API client only |
| Terminal and run feed | F `features/{runs,terminal}/*` | none | watch-only terminal, replay | F | | ghostty-web, `wasm-unsafe-eval` in the CSP | app; follow-tail hook and `Disclosure` could move | |
| Triggers, credentials | F `features/{triggers,credentials}/*` | secret is write-only, 412 retry | forms | F | | versioned API | app; `SecretField`, `SecretDialog` to ts-x-ui | |
| Approvals | C `features/approvals/*` | none | proposals, policy | C | | | app; `MasterDetail` to /layouts | |

### Integrations and realtime

| Feature | Implementations | Common | Application-specific | Best | Customization points | Depends on | Owner | Migration note |
| ------- | --------------- | ------ | -------------------- | ---- | -------------------- | ---------- | ----- | -------------- |
| MCP page | O, P `features/mcp/*` (90 to 100 to each other); C, W `features/integrations/mcp/*`; W `McpAccessPanel.tsx` | endpoint, snippets per client, tools, activity | O, P: OAuth assistants; C, W: MCP clients with own limits | O/P cards; W for clients | app slug, env names, presets, snippets | tool list, activity endpoint | /integrations | client limits stay in C and W |
| Webhooks | C, W `features/integrations/Webhook*.tsx` (34 to 58 to each other); O `features/webhooks/*` (delivery log); F trigger deliveries | endpoint form, event filter, secret shown once, deliveries, redeliver | C and W forms differ | W panels; O for the delivery log with URL filters and phone cards | event catalogue, status labels | webhook endpoints | /integrations | |
| Pulse | C, W `PulsePanel.tsx` (75), `PublishedEventsPanel.tsx` (61), `EventCatalogue.tsx` (94); F `settings.pulse`; O `features/pulse/*` rules | URL, sealed credentials, status, test | O: rules engine; F: event triggers | W | extra switches | settings section, status, test | /integrations | |
| Terralink | none has a page; F, C, W serve a Link | none | none | none | | `GET /terralink` | /integrations, new | managed resources shown as read-only in F, C, W |
| Live updates | F, C, W `lib/live.ts`, `lib/watch.ts` (C, W 100); O, P `lib/watch.ts` + `watch-sync.ts` | EventSource, back-off, invalidate by kind, resync after a gap | kind to query map | F; O/P batch for 120 ms | the map, batching | `GET /changes` SSE | /realtime | |
| API client | `lib/api/client.ts`; C 96, W 95; O 25; P 19 | CSRF header, problem errors, reauth retry | O: offline handler, `Idempotency-Key` | F, typed by the OpenAPI document | base path, headers, handlers, raw upload with progress | OpenAPI | /api | O and P errors are `{error:{code,message}}`, not problem+json |
| Push notifications | O `lib/push.ts`, `notifications/PushCard.tsx` | none | device list, test send | O | | webpush-go, worker code | app | candidate if a second application needs it |

## Backend feature matrix

| Feature | Implementations | Common | Application-specific | Best | Owner | Migration note |
| ------- | --------------- | ------ | -------------------- | ---- | ----- | -------------- |
| Configuration | F, C, W `internal/config` on go-x `config`; O, P own YAML and env loader (P's `load` and `fields` are identical to O's) | small bootstrap config, `desc` and `default` tags, secrets as `env:` or `file:` references | O and P configure everything statically (`ORBIT_…`) | F `internal/config/config.go` | go-x `config`, template | O and P must decide which values move to settings |
| Lifecycle, wiring | F, C, W `internal/app/app.go`; O `internal/app/wire.go` with an ordered feature list and `needs` | open store, build services, serve, stop in order | services | O's feature list is the best model for modules that can be switched off | template | |
| HTTP, API | huma in all; go-x `httpserver`, `httpmw`, `humakit`; chi in O and P | OpenAPI is the source of client types | rules per operation (`httpapi/visibility.go`) | C `internal/httpapi/api.go` (`Rule`, `Operations`, `Add`) | go-x `humakit`, template | |
| SQLite | go-x `sqlitedb` in F, C, W; O, P `internal/store/db.go` | WAL, one writer, reader pool | none | go-x | go-x | |
| Migrations | go-x `sqlmigrate` (`0001_name.sql`); O, P 17-digit `*_up.sql` in `schema_migrations` | forward only, backup before migrating | none | go-x | go-x | go-x refuses a foreign `schema_migrations` table (`sqlmigrate/errors.go`), so O and P need a bridge |
| Record: change + audit in one transaction | C, F, W `internal/store/store.go` (C and W differ in 24 of 224 lines) | audit event and changefeed entry in the same transaction | none | C | candidate for go-x | same code three times |
| Authentication | go-x `auth/*` with `auth/webapi` in F, C, W; O, P `internal/auth`, `authapi` | password, TOTP, recovery codes, sessions, tokens | O, P: break-glass, enforced TOTP | go-x | go-x | argon2id parameters and format match go-x's documented ones; not tested with real hashes |
| Users and roles | F, C, W `internal/identity` (C and W `users.go` differ in 2 of 308 lines) | users, roles to permissions, bootstrap administrator, last-administrator guard | role list | C | candidate for go-x | strongest backend duplicate |
| SSO | F, C, W `internal/app/sso.go`; O, P `internal/auth/oidc` | OIDC, account rules, link | provider list in YAML | F (rules: domains, groups, tenants) | go-x `auth/oidc`; rules to go-x or template | |
| OAuth server for MCP | O `internal/auth/oauth*.go` (about 2,900 lines); P `internal/oauthsrv` (about 1,277) | dynamic registration, consent, audience | O: client ID metadata documents, managed clients | O | go-x `auth/oauth` exists; F, C, W do not use it | compare behaviour before replacing |
| Audit | go-x `audit` + `auditchain` in F, C, W; O, P plain table | actor, action, target, outcome | O, P: `via`, no hash chain | go-x | go-x | O and P history cannot be chained after the fact |
| Settings | F, C, W `internal/settings`: `Section`, `Get`, `Put`, `Default`, sealed secret | one JSON document per section, version for `If-Match`, validation from struct tags | sections; C: fields managed by configuration | W for the generic part, C for managed fields | candidate for go-x | same functions three times |
| Secrets at rest | go-x `keyring`, `sqlkeystore`; O, P AES-GCM `v1.<key>.<b64>` with a key file | sealed with context | none | go-x | go-x | reseal on migration |
| Webhooks | C, W `internal/publish/webhooks.go` (differ in 78 of 611 lines); O own | HMAC-SHA256 `t=,v1=`, rotation, retries, delivery log, `netpolicy` dialer | event types | W | candidate for go-x | second strongest duplicate |
| Pulse | C, W `internal/publish/pulse.go` (31 of 193 lines differ) through an outbox; F `internal/pulsebus` publishes and subscribes | connect from settings, reconfigure, status, test | F: subscriptions for triggers | W for publishing, F for subscribing | template module on go-pulse | |
| Outbox | go-x `outbox` in C, W; O, P own; F none | written in the transaction, relay afterwards | none | go-x | go-x | |
| MCP server | F, C, W go-x `mcpserver.FromOpenAPI` with an in-process call; O, P MCP SDK by hand | tools from the API, filtered by permission | C, W: a separate API for agents (`internal/agentapi`) | F `internal/app/mcp.go` | go-x, template | |
| Terralink | F 1,562, C 3,229, W 2,918 lines in `internal/terralink`; none in O, P | resource schema, state, create, read, update, delete, import | resources | W `client.go` and `location.go` for the shape | app; helpers in the template | |
| Retention | F, C, W `App.retain` or `Retain` every 10 minutes; O, P jobs | days per category, 0 keeps forever | categories | W | template | |
| Jobs | go-x `jobs.Periodic` in F, C, W; O `internal/app/jobs.go` with run at start and metrics | named periodic work | jobs | O for visible status | go-x `jobs`, extended | no application can show or start a job in the UI |
| Backup | C `internal/store/backup.go`, F `cmd/foreman/backup.go`; O, P `internal/ops` with a bundle | SQLite snapshot | O, P: files in the bundle | go-x `sqlbackup` exists | go-x | |
| Static files, CSP | go-x `spa` in F, C, W; O, P `internal/webui` | nonce, hidden files, API prefixes, `sw.js` revalidated | F: WebAssembly for the terminal | W `internal/webui/webui.go` (44 lines) | go-x | |

go-x versions differ slightly: C and W use the same set (`apperr` 0.2.1,
`auditchain` 0.2.0, `auth/webapi` 0.2.2, `spa` 0.2.0, `outbox` 0.2.0). F is newer
(`apperr` 0.3.0, `auditchain` 0.3.0, `auth/webapi` 0.3.0, `spa` 0.2.1) and does
not use `outbox`.

## Not inspected

- Orbit: composer, search, calendar pages beyond one form, the Pulse rule
  sheet, dry run and event stream, `routes/connect.tsx`, most of the icon picker
  and the offline queue, and the Telegram, push and calendar backends.
- Playhead: `features/playback/Player.tsx`, Spotify code, playlist pages, most
  of the library filter.
- Cirrus: `RuleEditor`, locations, sources and weather screens, the MCP
  `ClientSheet`.
- Chronicle: `ClientSheet`, `WebhookDialog`, `PulsePanel` and `EventCatalogue`
  were compared by diff only.
- Terralink SDK and go-pulse sources: only file lists and call sites. In go-x,
  mostly the module list and the auth storage schema.
- O and P `mcp`, `ops` and `obs` packages: only sizes and diffs.
