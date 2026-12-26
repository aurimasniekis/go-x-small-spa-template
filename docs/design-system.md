<!-- template:file -->
# Design system

Values taken from `web/src/styles/tokens.css` and `index.css` of the five
applications, and from class names in their components. The rule for
differences: Foreman wins unless there is a reason, and the reason is given.
`ts-x-ui` keeps Foreman's CSS variable names (`--bg-canvas`) and Tailwind names
(`bg-surface`, `text-muted`).

## Colours

Tailwind's own palette is switched off (`--color-*: initial`), so only these
exist.

### Surfaces, borders, text

| Role | Dark | Light |
| ---- | ---- | ----- |
| canvas | `#0F1115` | `#F6F7F9` |
| sidebar | `#0C0E12` | `#EEF0F3` |
| surface | `#161920` | `#FFFFFF` |
| surface-hover | `#1C2029` | `#F0F2F5` |
| elevated | `#212632` | `#FFFFFF` |
| elevated-hover | `#2A303D` | `#EDEFF3` |
| border subtle, default, strong | white at .06, .1, .16 | `rgb(15 23 42)` at .09, .15, .26 |
| text primary | `#F3F4F6` | `#171A21` |
| text secondary | `#9CA3AF` | `#474E5C` |
| text muted | `#878E9D` | `#5F6675` |
| text faint | `#6B7280` | `#7F8695` |
| text on accent | `#FFFFFF` | `#FFFFFF` |

### Roles

Each role has a base, a text colour (`-fg`) and a background (`-soft`, the base
at the given opacity).

| Role | Dark base / fg / opacity | Light base / fg / opacity |
| ---- | ------------------------ | ------------------------- |
| accent | `#6366F1` / `#A5B4FC` / .14 | `#5458E0` / `#4347C4` / .1 |
| accent solid / hover | `#5F62E7` / `#5558E3` | `#5458E0` / `#464AD0` |
| warning | `#F59E0B` / `#FBBF24` / .12 | `#D97706` / `#8A4B05` / .12 |
| success | `#10B981` / `#34D399` / .12 | `#059669` / `#046247` / .11 |
| danger | `#F43F5E` / `#FB7185` / .12 | `#E11D48` / `#B0123A` / .09 |
| mcp | `#A855F7` / `#C084FC` / .12 | `#9333EA` / `#7622C4` / .1 |

### Tints, for labels and avatars

| Tint | Dark base / fg (.14) | Light base / fg (.13) |
| ---- | -------------------- | --------------------- |
| 1 | `#7C8DB5` / `#AEBBD8` | `#5F719C` / `#465880` |
| 2 | `#7FA38E` / `#A9C9B5` | `#55806A` / `#3B604D` |
| 3 | `#B39B72` / `#D3BE98` | `#8C7140` / `#6B5329` |
| 4 | `#B08080` / `#D2A9A9` | `#975C5C` / `#7A4343` |
| 5 | `#9A86B8` / `#C2B2DA` | `#77619A` / `#5D487F` |
| 6 | `#6FA3A8` / `#9CC8CC` | `#467E84` / `#2F6066` |

### Charts

| Token | Dark | Light | From |
| ----- | ---- | ----- | ---- |
| chart 1 | `#338CED` | `#257DE0` | F |
| chart 2 | `#E76624` | `#F47230` | F |
| chart 3 | `#00A888` | `#00B894` | F |
| chart 4 | `#D28E05` | `#F2A600` | F |
| chart 5 | `#E24D8B` | `#EE7FAC` | F |
| chart 6 | `#0AAC23` | `#008A17` | F |
| chart 7 | `#9887EF` | `#6A4CE2` | F |
| chart 8 | `#EB6263` | `#EC4647` | W |
| other | `#8D9AAD` | `#8A8A86` | F |
| band | `rgba(156,163,175,.16)` | `rgba(71,78,92,.14)` | W |
| grid | `rgba(255,255,255,.06)` | `rgba(15,23,42,.08)` | W |
| axis | `#878E9D` | `#5F6675` | W |
| cursor | `rgba(255,255,255,.28)` | `rgba(15,23,42,.3)` | W |

Several light chart colours are below 3:1 on white: a chart always needs a table
or text beside it, never colour alone.

### Code, diff, shadow

| Token | Dark | Light |
| ----- | ---- | ----- |
| keyword | `#C792EA` | `#7E3FA8` |
| string | `#ECC48D` | `#8F5A00` |
| number | `#F78C6C` | `#AA3D1B` |
| property | `#7FDBCA` | `#0B6B5E` |
| comment | `#8A97A6` | `#62697A` |
| link | `#82AAFF` | `#2F57B8` |
| diff added | `rgba(16,185,129,.1)` / `#34D399` | `rgba(5,150,105,.12)` / `#046247` |
| diff removed | `rgba(244,63,94,.1)` / `#FB7185` | `rgba(225,29,72,.1)` / `#B0123A` |
| scrim | `rgba(5,6,9,.62)` | `rgba(23,26,33,.38)` |
| shadow colour | `rgba(0,0,0,.45)` | `rgba(23,26,33,.16)` |

## Type

Inter Variable for text and JetBrains Mono Variable for code, bundled with
fontsource. Ligatures are off in code (F).

| Utility | Size | Weight |
| ------- | ---- | ------ |
| large-title | 1.75 rem | 700 |
| title | 1.25 rem | 600 |
| section | .8125 rem | 600 |
| item | .875 rem | 500 |
| body | .875 rem | normal |
| meta | .75 rem | 500 |
| micro | .6875 rem | 500 |

Descriptions are often written as `text-[13px] leading-5` in all applications;
a named size for it would remove most arbitrary values.

## Size and shape

| Item | Value |
| ---- | ----- |
| Radii | 4, 6, 8, 10, 12 px |
| Button | 28, 32, 40 px; 40 or 44 px on touch |
| Input | 32, 40 px |
| Segmented control | 24, 28 px |
| Menu item | 32 px; 44 on touch |
| Navigation item | 32 px |
| Badge, chip | 20, 22 px |
| Table | header 32, row 36 px; 32 in the audit log, 44 for users |
| Sidebar, rail | 240, 60 px |
| Tab bar, compact header | 56, 44 px |
| Page, wide page | 1100, 1600 px |
| Settings navigation, content | 176 (`w-44`), 1080 px |
| Dialog | Tailwind `max-w` sm, md, xl (size lg), 3xl (size xl) |
| Sheet | 400 px by default; 360 to 560 in use |
| Command palette | 640 px |

Spacing is Tailwind's 4 px scale, not changed by any application.

| Shadow | Value |
| ------ | ----- |
| float | `0 16px 40px var(--shadow-color), 0 0 0 1px var(--border-default)` |
| card | `0 24px 48px -24px var(--shadow-color)` |

## Layers

| z | What |
| - | ---- |
| 30 | compact page header |
| 40 | tab bar |
| 50 | dialog, sheet |
| 60 | command palette |
| 70 | popover, menu, select |
| 80 | tooltip |
| 90 | skip link |

Orbit adds 35 for the iOS status bar fill, 80 for its combobox list and 100 for
a debug overlay. In the library the combobox uses 70 like other popovers.

## Breakpoints

| Layout | When |
| ------ | ---- |
| Mobile: tab bar | below 768 px, or an installed application on a touch screen below 1024 px |
| Rail | 768 to 1023 px |
| Desktop: full sidebar | from 1024 px |

```
(max-width: 767.98px), (display-mode: standalone) and (pointer: coarse) and (max-width: 1023.98px)
```

CSS and JavaScript must use the same query. Playhead does this with a
`mobile-shell` variant that follows `data-shell="mobile"` on the shell.

## Motion

150 ms by default with `cubic-bezier(.16, 1, .3, 1)`; sheets take 220 ms.

## Differences and decisions

| Topic | F | C | W | O, P | Decision |
| ----- | - | - | - | ---- | -------- |
| Themes | dark, light | same | same | dark only | both. O and P can force dark until checked in light |
| Role names | warning, success, danger | same | same | time, location, urgent, same dark colours | F; alias file for O and P |
| Easing name | `ease-standard` | same | same | `ease-orbit`, `ease-playhead` | F; alias |
| Muted text | `#878E9D` | same | same | `#868D9B` | F; no visible difference |
| Sidebar width | 240 | 220 | 220 | 240 | variable, 240 by default |
| Sidebar density | header 56, text 14, search 36, status 28 px | header 52, text 13.5, search 32, status 24 | as C | own layout | F, with `density="compact"` for C and W |
| Wide page | 1600 | same | same | 1400 | 1600, as a variable |
| Chart utilities | `bg-chart1` | none | `bg-chart-1` | none | one naming plus aliases; both are in use |
| Chart colours | 7 + other | none | 8 + weather | none | F's, W's eighth and W's drawing tokens |
| Ember | none | none | `#F97316` / `#FB923C`, light `#EA580C` / `#9A3412` | none | stays in Cirrus |
| Weather colours | none | none | `--chart-temp`, `-cold`, `-precip`, `-prob`, `-wind` | none | stays in Cirrus |
| Code ligatures | off | default | default | default | off: operators must read as typed |
| Code, diff, shadow tokens | yes | yes | yes | none; shadow opacity fixed at .6 | F |
| Table | 32 / 36 | same | same | O: 42 / 46 or 36, groups 44 | F, with a comfortable density |
| Phone list row | none | none | none | 52 | take from O and P |
| Page bottom padding | default | same | same | O 48, P 64 on desktop | a shell prop |
| Capture bar, mini player | none | none | none | O 52, P 60; P also has `shadow-bar` | stays in the apps; the shell has a slot and a height variable |
| iOS standalone fixes, `.sticky-top`, `standalone` variant | none | none | none | yes | take from O and P: they fix problems F, C and W would also have when installed |
| `short-landscape` variant | none | none | none | P | stays in Playhead |
| Logo gradient | own | own | own | `#6366F1` to `#818CF8` | per application |
| Sonner's stylesheet | imported as a file, removed from the script at build | same | same | left as is | F: a strict CSP refuses the injected style. Offer the Vite plugin from `/vite` |

## Alias file for Orbit and Playhead

Load it after the library's CSS and delete it when the old names are gone.

```css
@theme inline {
  --color-time: var(--accent-warning);
  --color-time-fg: var(--accent-warning-fg);
  --color-time-soft: var(--accent-warning-bg);
  --color-location: var(--accent-success);
  --color-location-fg: var(--accent-success-fg);
  --color-location-soft: var(--accent-success-bg);
  --color-urgent: var(--accent-danger);
  --color-urgent-fg: var(--accent-danger-fg);
  --color-urgent-soft: var(--accent-danger-bg);
  --ease-orbit: cubic-bezier(0.16, 1, 0.3, 1);
  --ease-playhead: cubic-bezier(0.16, 1, 0.3, 1);
}
```

This is a draft; it was not built against either application.
