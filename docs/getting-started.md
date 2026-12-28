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

A proxy that compresses answers must keep their ETag, or saving fails with 428.
A proxy may change the tag, to a weak one or with a coding, and saving still
works. Envoy removes a strong ETag when it compresses an answer. Set
`weaken_etag_on_compress` (Envoy 1.38 or later) to true in the compressor's
`response_direction_config` to keep it, as a weak tag. Older versions refuse the
setting.

## Remove somebody's access

Disable or delete their account under Settings, Users. Either one signs them out,
revokes their API tokens and turns off the webhooks they added. Enabling the
account again brings back neither: see [webhooks and
accounts](integration-contracts.md#webhooks-and-accounts).

For an account that signs in with single sign-on, **disable it instead of
deleting it**, above all with `provisioning: jit`. A deleted account leaves
nothing behind, so the person gets a new one at their next sign-in if they may
still sign in at the provider.

## Time zone

The server keeps every instant in UTC. An application shows times, and reads the
times typed into its fields, in one zone:

- the zone chosen under Settings, General (`timezone` of the general settings,
  an IANA name such as `Europe/Vilnius`);
- else, while that is empty, the zone of each person's browser.

Where the zone of the application is not the browser's, a date and time field
names it below itself. To give a new installation a zone, set `Timezone` in the
defaults of `General` in `internal/settings/sections.go`; it applies until the
settings are saved. To read one field in the browser's zone, give it
`timeZone=""`.

The server accepts current and earlier names, such as `Asia/Kolkata` and
`Asia/Calcutta`. It carries its own copy of the time zone database for systems
and images that lack a name; a new name needs a build with a newer Go.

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
3. Run this as the user of the server, in the folder that holds `data`, with
   your backup in `backup=`. If your data directory or database is elsewhere,
   change `db=` too. Both are named only there.

   ```sh
   (
     set -e
     backup="data/backups/starter-20260102T030405.000Z.db"
     db="data/starter.db"
     [ "$(head -c 15 "$backup")" = "SQLite format 3" ] ||
       { echo "$backup is missing, empty or not a database. Nothing was changed."; exit 1; }
     [ ! -d "$db" ] ||
       { echo "$db is a folder. db= has to name the database file in it. Nothing was changed."; exit 1; }
     dir=$(dirname "$db")
     mkdir -p "$dir"
     old=$(mktemp -d "$dir/before-restore-$(date +%Y%m%dT%H%M%S)-XXXXXX")
     new="$old/new"
     mkdir "$new"
     for s in "" -wal -shm -journal; do
       if [ -e "$backup$s" ]; then
         cp "$backup$s" "$new/db$s" ||
           { rm -rf "$old"; echo "The copy failed. Nothing was changed."; exit 1; }
         chmod 600 "$new/db$s"
       fi
     done
     for s in "" -wal -shm -journal; do
       if [ -e "$db$s" ]; then
         mv "$db$s" "$old/" || {
           echo "Not all was set aside. Move the files in $old back to $dir, then run this again."
           rm -rf "$new"; exit 1
         }
       fi
     done
     for s in "" -wal -shm -journal; do
       if [ -e "$db$s" ]; then
         echo "$db$s is still there. Nothing was restored. The old files are in $old."; exit 1
       fi
     done
     for s in -wal -shm -journal ""; do
       if [ -e "$new/db$s" ]; then
         mv "$new/db$s" "$db$s" ||
           { echo "The restore is not complete. The old files are in $old. Run this again."; exit 1; }
       fi
     done
     rmdir "$new"
     echo "Restored $backup to $db. The old files are in $old."
   )
   ```

   It stops at the first step that fails. Then do not start the server: fix what
   the message says and run it again. But if it says `Not all was set aside`,
   first move the files in the folder it names back next to the database.
   Otherwise the old database ends up split over two folders. You can run the
   block as often as you like, to try another backup for example. Every run sets
   the database it replaces aside in a new folder. With an empty data directory
   that folder stays empty.

   If it ends without a message, for example because the terminal closed, do not
   start the server either: run it again. If the newest `before-restore-*` folder
   then has a `starter.db-wal` but no `starter.db`, move its files into the folder
   before it. They belong together.

4. Start the server, with the same master key.

To undo a restore, stop the server and run the same block with the database in
the folder that the restore named, such as
`backup="data/before-restore-20260102T030405-Ab12Cd/starter.db"`. The block
copies every `starter.db*` file of that folder, so it also brings back the
changes that were only in `starter.db-wal`. Do not copy `starter.db` alone. The
folder stays as it is, and what you replace goes into a new one.

A restore brings back what was there then, also accounts, sessions and API
tokens that were removed or revoked since. Delete the `data/before-restore-*`
folders when the restored application works.

## With the container image

The image has no shell. The server runs as user 65532 with its data in `/data`.
These commands are for `compose.yaml`.

Back up while the server runs, then copy the backups out of the volume:

```sh
docker compose exec -T starter starter backup </dev/null
docker compose cp starter:/data/backups ./saved-backups
docker compose cp starter:/data/master.key ./saved-master.key
```

`saved-backups` must not exist yet, or the copy lands inside it. The last line is
for the master key that the server made; skip it if you configured another. Keep
the key apart from the backups.

To restore, stop the server, give everything in its volume to the server's user,
and open a shell that sees the volume, as that user:

```sh
docker compose stop
docker run --rm --volumes-from "$(docker compose ps -aq starter)" alpine chown -R 65532:65532 /data
docker run --rm -it --user 65532:65532 --volumes-from "$(docker compose ps -aq starter)" alpine sh
```

In that shell, compare the backup with its manifest, as in step 1:

```sh
sha256sum /data/backups/starter-20260102T030405.000Z.db
cat /data/backups/starter-20260102T030405.000Z.db.manifest.json
```

If they differ, delete nothing yet. First check the copy you have outside the
volume, in another terminal:

```sh
sha256sum saved-backups/starter-20260102T030405.000Z.db
cat saved-backups/starter-20260102T030405.000Z.db.manifest.json
```

Only if these two match, delete the two files in the volume and copy the backup
into it again, as below. If they do not, or you have no copy, keep everything and
restore an older backup instead.

With a backup that matches, paste the block of step 3 above: the volume is at
`/data`, so its paths fit. Type `exit`, then start the server:

```sh
docker compose start
```

A backup that is no longer in the volume has to get back there before you open
that shell. This copies what is in `saved-backups` and gives the volume to the
server's user. It replaces nothing: a file that is already there stays, also a
half-copied one, so compare the checksum as above.

```sh
docker run --rm --volumes-from "$(docker compose ps -aq starter)" -v "$PWD/saved-backups:/restore:ro" alpine \
  sh -c 'mkdir -p -m 700 /data/backups && cp -n /restore/starter-* /data/backups/ && chown -R 65532:65532 /data'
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
