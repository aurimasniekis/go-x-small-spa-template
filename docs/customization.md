# Customization

Everything here works through props, theme and composition. If you need
`!important`, a selector on library classes or a copy of a component, the
library is missing something: say so there. The full contract is in ts-x-ui's
`docs/customization.md`.

## Look

`web/src/theme.ts`. Start with `brand`; add `radius`, `typography`, `colors`,
`spacing` or `dimensions`:

```ts
const own = createTheme({ name: 'starter', brand: '#0ea5e9', radius: 'small', typography: { sans: 'Georgia, serif' } })
```

People can choose a preset and an accent under Settings, Appearance. To fix the
look instead, give `createApplication` `theme: { theme: own, defaultMode: 'dark' }`
and replace the page by `<AppearancePage />`.

Defaults and classes of single components also belong to the theme:

```ts
components: { Button: { defaultProps: { size: 'lg' } }, Card: { classNames: { title: 'uppercase' } } }
```

The logo is `web/src/logo.tsx` and `web/public/favicon.svg`.

## Shell

`web/src/routes/_app.tsx`. `AppShell` takes `sidebarFooter`, `header`, `aside`
and more, or can be built from `AppShell.Root`, `.Sidebar`, `.Main` and the
other parts for a completely different frame.

## Built-in pages

Every page takes `sections` to replace, wrap or remove a part, and `before` and
`after`:

```tsx
<StoragePage sections={{ usage: (own) => <>{own}<Forecast /></>, categories: null }} />
<LoginPage appName="Starter" left={<Picture />} footer={<Imprint />} />
<UsersPage auditPath="/settings/audit" />
```

If that is not enough, write the route with your own markup: the queries,
dialogs and tables the page is made of are exported next to it.

## Tables

`DataTable` takes `classNames` and `slotProps` per part, custom cells, and a
toolbar made of its parts. `useDataTable` is its logic without any markup.
