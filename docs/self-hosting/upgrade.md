# Upgrading

**Below v1.0 an upgrade may not keep your data.** A release can change the database schema, and nothing carries the old one across. Afloat never does this silently: if the database does not fit, it [refuses to start](#if-the-app-refuses-to-start) and changes nothing.

## Before you start: where are you coming from?

| Your release | What is different |
|---|---|
| `v0.1.0-alpha.5` | Step 5 ends in a refusal. Then follow [From `v0.1.0-alpha.5`](upgrade-from-alpha.5.md) to keep your data. Rename your settings too (below). |
| `v0.1.0-alpha.2` to `alpha.4` | Settings are renamed (below). Keeping the data was never tried from these. From `alpha.2`, the app's port also moved from `16703` to `16730`: change it in your own proxy or `Caddyfile`. |
| `v0.1.0-alpha.1` | There is no upgrade: it stored its data in PostgreSQL. Run `docker compose down` in its directory, then install in a new one. |

**Renamed settings:** after `v0.1.0-alpha.5` every setting except `PORT` starts with `AFLOAT_`. `FOUNDING_DISABLED` is now `AFLOAT_FOUNDING_DISABLED`. An old name is refused, with a message that gives the new one.

## The steps

1. **Read the release notes** of the new release. Look for a change to the database schema or to the settings.
2. **[Copy the database files by hand](backups.md#copy-the-database-files-by-hand),** and check the copy.
3. **Get the new release's three files,** as in the [quick start](../../SELF-HOSTING.md#2-get-the-files), but into a new directory. Copy your `.env` there and compare it with the new template. Copy your `docker-compose.override.yml` too, if you have one, and repeat any edit you made to `docker-compose.yml`. **Keep the old directory:** you need it to go back. The volumes are shared.
4. **Set `AFLOAT_TAG`** in the new `.env`.
5. **Pull and start,** in the new directory:

   ```sh
   docker compose pull
   docker compose up -d
   ```

   If you replaced the `Caddyfile` in the same directory instead, also run `docker compose restart caddy`. Compose does not notice that change.
6. **Check:** `curl https://example.com/api/health` shows the new `version`, and `docker compose logs app` ends with `schema matches this version` and `listening`.

## If the app refuses to start

`docker compose up -d` ends with `dependency failed to start: container afloat-selfhost-app-1 is unhealthy`, `docker compose ps` shows the app `Restarting`, and the log has a line like this:

```text
app-1  | {"time":"2026-12-10T17:02:10.095781562Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (changed table households). Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files"}
```

The database does not fit this release. **Your data is as it was, but the site is down until you choose.** Do not follow the advice for developers: it deletes your database.

- **Go back** (the safe choice): in the old release's directory, run `docker compose up -d`.
- **From `v0.1.0-alpha.5`:** [keep your data by hand](upgrade-from-alpha.5.md).
- **You added a table or an index of your own** (the line says *unexpected*): go back, copy the database files, remove it from the copy with `sqlite3`, and [put the copy back](restore.md#put-a-copy-back).
- **Start again with an empty database.** **This deletes everything Afloat holds.** Run it only once your copy has passed its check:

  ```sh
  docker compose down
  docker volume rm afloat-selfhost_data
  ```

  Set `AFLOAT_FOUNDING_DISABLED` back to `false`, run `docker compose up -d`, [found your Household](install.md#found-your-household) again, and close founding.

There is no setting that skips the check.

## Rolling back

**If the new version only refused to start,** the old files and the old tag are enough: run `docker compose up -d` in the old directory.

**If it started,** also put back the database from before the upgrade. What was entered since is lost.

### With the copy you made by hand

1. If someone changed off-site storage or the Backup passphrase since that copy, save the current settings and put them in place of the copy's `offsite` directory. `docker compose cp app:/data/. leaving` copies them out, with the app stopped.
2. In the old release's directory, [put the copy back](restore.md#put-a-copy-back).

### With the app's own database copy

1. Copy everything out:

   ```sh
   mkdir pre-upgrade leaving putback &&
   docker compose stop app &&
   docker compose cp app:/backups/. pre-upgrade &&
   docker compose cp app:/data/. leaving &&
   ls -1 pre-upgrade
   ```

2. Take the newest file whose name ends in `_to-` and the version you are **leaving**. Put it in `putback`, with the current off-site settings beside it:

   ```sh
   cp pre-upgrade/<the file name> putback/afloat.db &&
   if [ -d leaving/offsite ]; then cp -R leaving/offsite putback/offsite; fi
   ```

3. In the old release's directory, [put the copy back](restore.md#put-a-copy-back), with `COPY` set to the full path of `putback`.

Keep `leaving` until you have signed in and seen off-site storage work. It holds the keys and the passphrase in plain text.

### Off-site storage says "needs attention" after a rollback

A build from before the Backup passphrase had its own place cannot read an entry with a passphrase and no destination, and then turns off-site storage off for every Household. Before rolling back that far, set a destination, or delete that Household's entry from `offsite/settings.json` and write the passphrase down first.

## The database copy before an upgrade

When the app starts on another version than last time, it first copies the whole database into the `backups` volume. It keeps the newest 3:

```text
afloat-pre-upgrade-20261219-104536_from-v0.1.0-test.1_to-v0.1.0-test.2.sqlite
```

`from-unknown` means the version before kept no record. The time is in UTC; if the server's clock was wrong, find the right file by the log line `database copy written before the upgrade`.

- **It does not replace your own copy.** It is on the same disk, and has no off-site settings.
- **It is not a Backup.** Settings does not list it, and Restore cannot read it.
- **It holds every password hash and sign-in.** Keep it private.
- **Leave the file `afloat-boot-version` alone,** when you roll back too. It keeps a restart loop from filling the volume with copies.

**If the copy cannot be written, the app refuses to migrate:**

```text
{"time":"2026-12-19T10:47:28.540447178Z","level":"ERROR","msg":"fatal","err":"refusing to migrate: the database copy before the upgrade could not be written to /backups: copy the database: database or disk is full (13). No data in the database has changed, and the previous version still runs against it. Make the directory writable and give it room, then start again (SELF-HOSTING.md, The database copy before an upgrade)"}
```

Free some space, or [make `/backups` writable](troubleshooting.md#the-app-cannot-write-its-database-or-its-backups), and start again.
