# Working on Starter

For people and coding agents. Read [docs/architecture.md](docs/architecture.md)
first.

- Generic server code belongs in go-x, generic interface code in ts-x-ui. Here
  is only composition and the product.
- Do not copy a component to change it. See [docs/customization.md](docs/customization.md).
- Every operation has a rule. Hiding something in the interface is not one.
- Changes go through a `store` transaction and `Record`: `st.Tx`, with the
  request's context. `st.DB.Tx` and `st.Write()` do not confirm the caller:
  they are for start-up and background work only. Pass it the request's
  context: that is what confirms the caller again.
- Never return a secret, log one, or overwrite a stored one with an empty value.
- Released migrations are never edited.
- A new module gets demo data in `cmd/demo/data.go`, a new page of the docs a line
  in `docs/.vitepress/config.ts`.
- No path of your machine in committed files: no `replace`, no `link:`.
- Generated files (`*.gen.ts`, `api/`, `docs/reference/`) come from `make gen`.
<!-- template:begin -->
- `make init` depends on markers. Lines of the example are between
  `example:begin` and `example:end`, or the file starts with `example:file`;
  imports only the example needs are inside the markers too. After a change,
  run init on a copy with `EXAMPLE=0` and build it.
<!-- template:end -->

Before you finish: `make gen check`, then `make web build e2e`. Look at the
pictures in `web/test-results/pictures`.

Write plain, short sentences. Interface text says what happened and what to do
next. Comments say why, not what.
