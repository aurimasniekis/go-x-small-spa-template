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

This copies the database, also while the server runs, into `backups` in the data
directory. Each backup is two files, and you need both when you move it:

- `starter-20260102T030405.000Z.db`, the database, named after the UTC time;
- `starter-20260102T030405.000Z.db.manifest.json`, with its size and checksum.

The command verifies each new backup and keeps the newest 7 (`-keep`, `-dir`).
Backups hold everything in the database. Keep them as safe as the data
directory, and keep the master key (`master.key` in the data directory, unless
you configured another) in a safe place too: without it, stored secrets cannot
be read.

## Restore a backup

1. For a backup with a manifest, run `sha256sum` on the `.db` file and compare
   the result with `sha256` in the manifest. They have to be the same. Backups
   made before manifests are one `.db` file, named like
   `starter-20260102T030405Z.db`, with nothing to compare.
2. Stop the server.
3. Set the current database aside, with the files that belong to it, and put
   the copy in its place. Run this as the user of the server, so that it can
   read the file:

   ```sh
   mkdir data/before-restore
   mv data/starter.db* data/before-restore/
   cp data/backups/starter-20260102T030405.000Z.db data/starter.db
   chmod 600 data/starter.db
   ```

4. Start the server, with the same master key.

A restore brings back what was there then, also accounts, sessions and API
tokens that were removed or revoked since. Delete `data/before-restore` when the
restored application works.
