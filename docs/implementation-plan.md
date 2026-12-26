<!-- template:file -->
# Implementation plan

What was planned, and where it stands. "Checked" names how.

| Phase | State | Checked |
| ----- | ----- | ------- |
| 0 Discovery | done | [reference applications](reference-applications.md), [components](component-inventory.md), [design system](design-system.md) |
| 1 Foundations and theme | done | unit and type tests, contrast of all presets, pictures |
| 2 Components, forms, tables, charts | done | unit tests, every story in dark and light with axe |
| 3 Shell, layouts, router, live updates | done | browser tests on three sizes |
| 4 Session, settings, administration | done | unit tests, and every page of this template against the real server |
| 5 Server | done | race tests, conformance of TerraLink, embedded NATS for Pulse |
| 6 Integration modules | done | against test counterparts only, see below |
| 7 Template interface | done | journeys and all pages, desktop and phone |
| 8 `make init` | done | two fresh copies, with and without the example: build, Go tests, browser tests |
| 9 Documentation | done | read |
| 10 Validation | done | container without rights, packed library in a new application |

## Open

- ts-x-ui is not on npm; the template carries a packed copy.
- Not tried against the real thing: an identity provider, a Pulse server, the
  published Terraform provider.
- CI has not run on GitHub.
- Reference pictures of ts-x-ui exist for macOS only.
- [Requests to go-x](go-x-requests.md): the packages here that belong there.
- [Migration](migration-strategy.md) of the five applications is planned, not begun.
- The template is not an installable (offline) application. `createSPAConfig`
  takes `pwa` options for one.
