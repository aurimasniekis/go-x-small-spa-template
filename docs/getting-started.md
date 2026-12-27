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
3. Run this as the user of the server, in the folder that holds `data`, with the
   name of your backup in the second line. If your data directory or database is
   elsewhere, change those paths too.

   ```sh
   (
     set -e
     backup=data/backups/starter-20260102T030405.000Z.db
     test -f "$backup" || { echo "There is no file $backup. Nothing was changed."; exit 1; }
     mkdir -p data
     old=$(mktemp -d "data/before-restore-$(date +%Y%m%dT%H%M%S)-XXXXXX")
     cp "$backup" "$old/restore.db"
     chmod 600 "$old/restore.db"
     for f in data/starter.db data/starter.db-wal data/starter.db-shm data/starter.db-journal; do
       if [ -e "$f" ]; then mv "$f" "$old/"; fi
     done
     mv "$old/restore.db" data/starter.db
     echo "Restored $backup. What was there before is in $old."
   )
   ```

   It stops at the first step that fails. Then do not start the server: fix what
   the message says and run it again. You can run it as often as you like, to try
   another backup for example. Every run sets the database it replaces aside in a
   new folder. With an empty data directory that folder stays empty.

4. Start the server, with the same master key.

A restore brings back what was there then, also accounts, sessions and API
tokens that were removed or revoked since. Delete the `data/before-restore-*`
folders when the restored application works.

## With the container image

The image has no shell. The server runs as user 65532 with its data in `/data`.
These commands are for `compose.yaml`.

Back up while the server runs, then copy the backups out of the volume:

```sh
docker compose exec starter starter backup
docker compose cp starter:/data/backups ./saved-backups
docker compose cp starter:/data/master.key ./saved-master.key
```

`saved-backups` must not exist yet, or the copy lands inside it. The last line is
for the master key that the server made; skip it if you configured another. Keep
the key apart from the backups.

To restore, stop the server and open a shell that sees its volume, as the
server's user:

```sh
docker compose stop
docker run --rm -it --user 65532:65532 --volumes-from "$(docker compose ps -aq starter)" alpine sh
```

In that shell, paste the block of step 3 above: the volume is at `/data`, so
its paths fit. Type `exit`, then start the server:

```sh
docker compose start
```

A backup that is no longer in the volume has to get back there before you open
that shell. This copies what is in `saved-backups`, replaces nothing, and gives
the files to the server's user:

```sh
docker run --rm --volumes-from "$(docker compose ps -aq starter)" -v "$PWD/saved-backups:/restore:ro" alpine \
  sh -c 'mkdir -p -m 700 /data/backups && cp -n /restore/starter-* /data/backups/ && chown -R 65532:65532 /data/backups'
```

On a new installation, run `docker compose create` instead of
`docker compose stop`, so that the server does not start before its data is
back. Put the master key back too. A key that is already there stays:

```sh
docker run --rm --volumes-from "$(docker compose ps -aq starter)" -v "$PWD/saved-master.key:/restore.key:ro" alpine \
  sh -c '[ -e /data/master.key ] || cp /restore.key /data/master.key; chown 65532:65532 /data/master.key; chmod 600 /data/master.key'
```

If `backups` in the data directory is a symbolic link, the command works, but the
storage page shows no backups.
