# Getting started

## Try it

With Go, Node and pnpm installed:

```sh
make demo
```

This starts the server with made-up accounts and data on
<http://localhost:8098> and prints how to sign in. Change what you like: it is
all gone when you stop it.

## Run it

```sh
make web build
./bin/starter serve
```

Open <http://127.0.0.1:8090>. While there is no account, the server logs a
one-time token for the setup page, where you create the first administrator.

With Docker, run `make docker` and start from `compose.yaml`.

## Configure it

Use the file `starter.yaml` or environment variables. `./bin/starter config`
prints an example file, and all variables are in the
[reference](reference/environment.md).

Set `STARTER_HTTP_EXTERNAL_URL` to the address people open when the server is
behind a reverse proxy.

## Back it up

```sh
make backup
```

This copies the database, also while the server runs. Keep the master key
(`master.key` in the data directory, unless you configured another) in a safe
place too: without it, stored secrets cannot be read.
