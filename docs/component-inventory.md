<!-- template:file -->
# Component inventory

Per component: who has it, how alike the copies are, what to extract, and what
real call sites need. Letters and percentages are explained in
[reference-applications.md](reference-applications.md). Paths are below
`web/src` of the named application.

## Primitives (`components/ui`)

C and W are identical to F unless noted. The O and P differences were checked by
diff: nearly all are colour names (`time`, `location`, `urgent` for `warning`,
`success`, `danger`) and the easing name.

| Component | O / P | Extract | What call sites need |
| --------- | ----- | ------- | -------------------- |
| button, IconButton | 95 / 95 | F | 44 px on touch screens. `pointer-coarse:h-11` is added by hand 91 times in O, 14 in P, 6 in F, 7 in W, 6 in C: make it the default or one prop |
| input, textarea, NativeSelect | 97 / 96 | F | P hides the browser's search clear button and overlays its own; a `SearchInput` with icon and clear button covers P's history and library pages |
| select | 97 / 97 | F | takes the CSP nonce; keep |
| checkbox, label, field, segmented, tabs, kbd, popover, tooltip, dropdown-menu | 96 to 100 | F | nothing beyond current props |
| switch | 90 / 90 | F | |
| badge | 84 / 84 | F | tones by role, plus tint tones |
| chip | 70 / none | F | O exports `toneRing`, `toneBar`, `toneText` maps for places that are not chips |
| card | 85 / 85 | F | |
| dialog | 100 / 100 | F | sizes sm, md, lg, xl are all used |
| sheet | 100 / 100 | F | `width` (used: 360, 400, 480, 520, 560) and `bare` |
| overlay-root | 100 / 100 | F | dialog and sheet switch off Radix's Escape and use `lib/overlay-stack`; keep the pair together |
| confirm-dialog | 100 / 84 | F | F focuses Cancel, P focuses Confirm. Add `initialFocus`; Cancel stays the default |
| feedback (EmptyState, ErrorState, Skeleton, Spinner) | 98 / 98 | F | ErrorState names the application in its text: take the name from the provider |
| toaster | 82 / 82 | F | `offset`, for O's capture bar and P's mini player; theme from the provider |
| code-block, CopyButton | 80 / 80 | F | `copyLabel`, `iconOnly`; O and P use a 44 px target |
| code-editor | none | F | F accepts empty JSON; C and W differ there (97) |
| data-table | none | F + W | W makes the scroll area a labelled, focusable region: adopt |
| diff-view, kv-list, markdown, notice, time | none | F | `KVList` must skip falsy items (C builds lists conditionally) |
| bar-chart | F only | F | see Charts |
| run-status | F only | leave in F | |
| status-toggle | O only | leave in O | three-state check for items |

## Shell and navigation (`components/shell`)

| Component | Similarity | Extract | Customization points |
| --------- | ---------- | ------- | -------------------- |
| AppShell | C, W 100; O, P 63 | F | slot between main and tab bar (O `CaptureBar`, P `MiniPlayer`, which needs the sidebar width); extra bottom padding (O +28 px on some routes, P `--miniplayer-height`); overlay hosts (O has three); palette optional (P has none); `data-shell` attribute; extra shortcuts |
| Sidebar | C, W 91; P 48; O 40 | F, with O's structure | labelled groups with an action; primary action in place of search; footer status slot; custom children (O's view tree); icons that are not Lucide; density; home link (`/today` in O) |
| nav items | C 79, W 55, P 26, O 25 | F | `short`, `description`, `keywords`, `paletteLabel`, `perm`, `anyPerm`, `shortcut`, `count`, and exact match for `/` |
| TabBar | C 100, W 96; P 20, O 15 | F | explicit tab list, `match(path)` for a More tab, number badge with text for screen readers, dot |
| PageHeader, PageContainer | C, W 96; O, P 81 | F | application name in the title, optional search button on phones, `wide` |
| CommandPalette | C, W 100; O 80 | F | item sources, asynchronous groups |
| ShortcutsHelp | 100 | F | |
| UserMenu | C, W 100; O, P 76 | F | extra items |
| ListGroup, ListRow | O, P only (97 to each other) | O | rows of 52 px for More and settings on phones: `label`, `icon`, `description`, `count`, `to`, `onClick`, `muted`, `destructive` |
| InstallRow, `lib/install.ts` | O, P only (97) | O | `installed`, `promptable`, `ios`, `unsupported`; application name and dismissal key |
| `lib/standalone.ts` | O, P only | O | iOS viewport fix for the installed application |
| Logo | per application | leave in apps | pass as a prop |

## Charts

No application has a complete set. Three designs are worth joining.

### Time series: Cirrus `components/charts/TimeChart.tsx` (uPlot)

```ts
interface ChartSeries {
  label: string
  values: (number | null | undefined)[]
  color: ChartColor
  kind?: 'line' | 'bars' | 'step' | 'band'
  dashed?: boolean
  width?: number            // 2
  fill?: ChartColor
  hidden?: boolean
  format?: (v: number) => string
  note?: string
}
interface ChartBand { upper: number; lower: number; color?: ChartColor } // indexes of series
interface TimeChartProps {
  label: string
  times: number[]           // milliseconds
  series: ChartSeries[]
  bands?: ChartBand[]
  height?: number           // 180
  unit?: string
  yMin?: number; yMax?: number; yMinSpan?: number
  formatTime: (ms: number) => string
  formatTick: (ms: number, spanMs: number) => string
  syncKey?: string
  showNow?: boolean
  formatValue?: (v: number) => string
  onCursor?: (index: number | null) => void
  className?: string
}
// ChartLegend: items {label, color, note?, dashed?, hidden?}[], onToggle?(index), className?
```

Behaviour to keep:

- A gap is never joined, and null is not 0; a single point is drawn as a dot.
- One y axis per chart. Several metrics are stacked charts with one `syncKey`.
- Canvas colours come from CSS variables and are drawn again when `data-theme`
  changes.
- The plot is rebuilt only when its shape changes; otherwise only data is set.
- Keyboard: `role="slider"` with arrows, Home, End, Escape and `aria-valuetext`.

To change on extraction: the `cirrus-chart` class, the `ChartColor` union with
weather names (accept a token name or CSS variable), and the fixed tooltip offset
of 56 px and font.

Call sites opened: `features/compare/{ForecastCharts,Comparison,Evolution}.tsx`,
`features/history/ObservationsPanel.tsx`, `features/forecast/HourlyForecast.tsx`,
`features/home/SideBySide.tsx`. They need: legend toggles with notes such as "not
in this forecast", high/low bands, `onCursor` to highlight a table row, and time
formatters by zone (`features/weather/chart.ts`). `features/history/series.ts`
(`timeGrid`, `align`) fills missing times with null and belongs with the chart.

### Bars and heatmap

| Component | Has | Lacks |
| --------- | --- | ----- |
| F `components/ui/bar-chart.tsx` | stacked segments, scale, legend, `labelEvery`, summary as image text | reading one bar by keyboard or touch |
| P `features/stats/TimelineChart.tsx` | keyboard and touch reading, caption with the current value, hidden table | stacks |
| P `features/stats/Heatmap.tsx` | 7 × 24 grid, five levels, arrow keys, legend, hidden table | nothing |

Extract F's `BarChart` with P's reading behaviour, and P's `Heatmap` with rows,
columns and level function as props. Some light chart colours are below 3:1 on
white, so every chart needs a table or text alternative.

## Forms

| Component | Where | Extract | Notes |
| --------- | ----- | ------- | ----- |
| SwitchRow | F `features/agents/AgentDialog.tsx`, W `features/integrations/parts.tsx`, C `features/calendars/controls.tsx` | yes | written three times; needs `label`, `hint` (node), `checked`, `onChange`, `disabled`, `id` |
| RadioCards | C `features/calendars/controls.tsx` | yes | native radios; `value`, `label`, `description`, `aside` |
| CheckboxGroup | C, same file | yes | 3 or 4 columns; F's schema form "choices", W's `Toggles` and O's any-of pills are the same need |
| SheetSection | C, same file | yes | title, description, content |
| SchemaForm | F `features/forms/{SchemaForm.tsx,schema.ts}` | yes | JSON Schema subset with a JSON fallback; `value`, `onChange`, `errors`, `disabled` |
| Secret field | F `credentials/CredentialDialog.tsx`, W `ProviderDialog`, O `people/HeadersEditor.tsx`, settings sections | yes | three states: keep, replace, clear. Never shows the stored value; `data-1p-ignore` |
| SecretDialog | F triggers, O oauth, C and W integrations | yes | a secret shown once: `name`, `secret`, `rotated`, `onClose` |
| Combobox | O `features/items/components/Combobox.tsx` | yes | `value`, `label`, `hint`; `onPick`, `onCommit`, `openOnFocus`; its popper needs a z-layer above sheets |
| DateField | O `features/items/inspector/fields/DateField.tsx` | base only | text entry, presets, exact picker, clear; the chrono parser is passed in; remove the fixed dark colour scheme |
| Time zone select | C, W `lib/timezones.ts` | yes | |
| FileDrop | P `features/imports/ImportPage.tsx` | yes | drop area, picker, progress bar, problems per file; `accept`, `multiple`, `validate`, `send(file, onProgress)` |
| ExpressionEditor | O `features/pulse/editor/ExprEditor.tsx` | yes | one-line CodeMirror; `completions`, `errorAt`; F's trigger conditions can use it |
| FilterBuilder, ConditionEditor | O, W | leave | different models |

## Tables and lists

`DataTable` (F) has `label`, `columns`, `rows` (undefined shows skeletons),
`rowId`, `onRowClick`, `selectedId`, `sort`, `onSortChange`, `empty`, `busy`,
`virtualHeight`, `rowHeight`. It has no selection, column visibility, expansion
or pagination, and no application has a pagination component.

What call sites show is missing:

- Row headers and columns made at run time: W writes 13 tables by hand beside
  its charts.
- Column resize, order, pinning, grouping, density and saved layout: O
  `features/views/layouts/table/TableLayout.tsx` (header 42 px, rows 46 or 36).
- Cards on phones: O `TableLayout` and `features/webhooks/DeliveryCards.tsx`.
- "Load more" for cursor pages: O, P, F and C each write the button, its busy
  state and the error under the list.
- Filters in the URL: P `features/playlists/useLibraryFilter.ts` keeps the box
  local, writes after 250 ms with `replace`, and resets the box only when the
  URL changes from elsewhere. O's webhook page does the same for pills, a select
  and the open sheet.
- Filter pills: O `features/webhooks/WebhooksPage.tsx` (scrolls on phones,
  `aria-pressed`), C approvals (links with counts).

Rows that can be clicked must keep a real button or link inside, as O's
`DeliveriesTable` does; the row is only a larger mouse target.

## Layouts and data helpers

| Component | Where | Extract |
| --------- | ----- | ------- |
| MasterDetail | C `features/approvals/ApprovalsPage.tsx` | yes: list of 26 rem, detail beside it, a sheet on phones, selection in the URL. j/k keys as an option |
| PanelHeading, When/Stamp, EnabledBadge | W `features/integrations/parts.tsx` | yes: heading with actions; time in the user's zone and clock |
| ActivityFeed | F `features/runs/ExecutionFeed.tsx` | yes: entries of its own instead of run events; follows the end while live |
| Terminal: live, player | F `features/terminal/*` | yes: any source; F's records and asciinema files |
| Calendar: week, agenda, small month | C `features/calendar/*` | yes: events of its own instead of C's API types; the month view is new |
| Board | O `views/layouts/board/*` | yes: columns, cards and moving; grouping and sort keys stay in O |
| Swipe actions | O `views/layouts/list/useSwipe.ts` | later: one user |
| SortableList | O `labels/ValuesEditor.tsx` | yes: W's order of providers can use it |

## Feature packages

| Feature | Take from | Customization points |
| ------- | --------- | -------------------- |
| Settings: `SettingsPage`, `SettingsSection` (`bare`, `actions`), `SettingsList`, `SettingsRow`, `Meta` | F | registry entries |
| `SectionForm` and fields | F, with C's `readOnly` | per-field read-only |
| Auth screens | F; `SingleSignOn` from C | application name, logo, adapter |
| Audit | F | action labels, target links |
| Users, tokens | F | roles, permission groups, presets |
| MCP | O and P `features/mcp/*` | application slug, environment names, snippets, grant presets, all hard-coded today |
| One-time token in snippets | W `fresh-token.tsx` | none |
| Webhooks | W panels, O delivery log | event catalogue, status labels |
| Pulse | W | extra switches |

Names written into code today and needed from one provider: page titles, error
messages, recovery code file, token dialog, sign-in, re-authentication, install
row, consent page, and the storage key (`foreman.ui.v1`, `orbit.ui.v1`).

## Leave in the applications

- F: how run events become feed entries, agents, images, task editor, run status.
- O: items, composer, views, what a move on the board changes, notifications, offline queue,
  icon picker, Pulse rules.
- C: calendar accounts, proposals, decision dialogs, policy fields.
- W: weather, forecast, comparison, providers, rules, MCP clients.
- P: player, library, playlists, statistics pages.
