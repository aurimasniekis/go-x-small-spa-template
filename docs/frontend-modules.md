# Frontend modules

`web/src` only composes ts-x-ui.

| File | What it decides |
| ---- | --------------- |
| `main.tsx` | name, logo, theme, session |
| `theme.ts` | the look, and which looks people may choose |
| `navigation.ts` | sidebar, tab bar on phones, command palette, `g` shortcuts |
| `settings.ts` | the settings pages, their groups, who sees them, and the sections ⌘K finds |
| `live.ts` | which queries a change makes stale |
| `api.ts` | the typed client |
| `routes/` | one file per page (TanStack Router) |

## Adding a page

<!-- example:begin -->
`src/resources` and `routes/_app.resources.*` are a complete slice to copy:
list with search, filter, order and paging in the address, detail page, dialog
with server errors, versions, live updates and permissions.
<!-- example:end -->

1. `routes/_app.<name>.tsx` with a component from `/layouts`.
2. A line in `navigation.ts` with its `permission` and `feature`.
3. Queries in `src/<name>/queries.ts`. Keys start with the collection.
4. The kind of its changes in `live.ts`.
5. A test in `e2e/` that uses it as a person would.

Large parts such as charts, the editor or tables are loaded with the page that
imports them, because every route is a file of its own.

## Times

Show an instant with `Timestamp` or `RelativeTime`, and let people type one
with `DateTimeField`: all use the [application's zone](getting-started.md#time-zone),
and the field keeps an instant in UTC. Do not format with `toLocaleString`,
which uses the browser's zone. A tooltip needs a mouse, so put `TimeZoneNote`
once on a page that shows times.

<!-- example:begin -->
"Review at" of a resource goes this way, from the field to the column
`review_at`. The server takes any offset, stores the instant and answers in UTC.
An empty field sends nothing. As with the other optional fields, a `PUT`
without it removes it; a change through Terraform, which does not manage it,
leaves it.
<!-- example:end -->

## Removing a page

Delete its route and its line in `settings.ts` or `navigation.ts`. A test
compares the two, so nothing is left pointing nowhere. Turning a module off on
the server hides its page without a change here.
