# Upgrading

Below v1.0 an upgrade is a gamble you can lose cheaply if you prepare for it.

**From `v0.1.0-alpha.1` there is no upgrade: it is a new install.** That alpha stored its data in PostgreSQL, and this release does not read it. There is no path from the one to the other in this repository, and below v1.0 nothing promises one ([`docs/BOOTSTRAP.md` §14.2](../BOOTSTRAP.md#142-versions-and-tags)). Install this release in a new directory, with its own `.env`, as in [First run](install.md#first-run), and found your Household again; this stack has no PostgreSQL service. The two stacks share the project name `afloat-selfhost`, so take the old one down first (`docker compose down` in its directory, which keeps its volume; `down -v` deletes it, so only once you no longer want what it held).

**Settings renamed after `v0.1.0-alpha.5`.** Every setting now starts with `AFLOAT_` except `PORT` (`FOUNDING_DISABLED` is `AFLOAT_FOUNDING_DISABLED`, `TRUSTED_PROXIES` is `AFLOAT_TRUSTED_PROXIES`, and so on; [Configuration](configuration.md#configuration) lists them). Rename any you set in `.env` when you carry it across in step 3. An old name is refused, not ignored: `docker compose` refuses `FOUNDING_DISABLED`, and the app refuses to start with any other, naming the new one. The refusals go at v1.0.

From a release that is already SQLite, do it in this order. From `v0.1.0-alpha.5` step 5 ends in a refusal and [one more step](upgrade-from-alpha.5.md#from-v010-alpha5) follows.

1. **Read the release notes** of the tag you are going to. They list the merged pull requests; look for one that changes the database schema (the baseline migration, `00001_baseline.sql`). Nothing guarantees the notes call it out. The refusal below is the guarantee.
2. **Copy the database files and check the copy** ([Data and backups](backups.md#data-and-backups); you need the four answers) and keep it (from `v0.1.0` the app also writes a [database copy](#the-database-copy-before-an-upgrade) itself before it migrates, which does not replace your own), and keep the previous release's files (a directory per release works: the project name is fixed in the compose file, so the volumes are shared).
3. **Take the new release's files.** Download its `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` as in [First run](install.md#1-get-the-files-from-the-release-you-will-run), not just a new tag: the files travel with the release. Compare them with yours and carry your `.env` values across; do not overwrite your `.env` with the template.
4. **Set `AFLOAT_TAG`** in `.env` to the new tag.
5. **Pull and start:**

   ```sh
   docker compose pull
   docker compose up -d
   ```

   Compose recreates the containers whose image or settings changed (normally only the app) and leaves the others running; the volume, and so the database, is kept. The app applies its migrations on boot, then checks the schema. **If the new `Caddyfile` differs from yours, also run `docker compose restart caddy`.** The `Caddyfile` is a file mounted into the Caddy container, not part of the configuration Compose compares, so `docker compose up -d` leaves Caddy running on the old one; a restart makes it read the new file.
6. **Check it took:** `curl https://example.com/api/health` reports the new `version`, and `docker compose logs app` ends with `schema matches this version` and `listening`.

**Upgrading to the first release after `v0.1.0-alpha.2`: the app's port moved.** The app listens on `16730`, not `16703` ([ADR-052](https://github.com/kerti/uruni/blob/main/docs/ADR/052-one-port-grid-across-sibling-projects.md), #280). With the `Caddyfile` and `docker-compose.yml` taken from the new release (step 3), there is nothing more to do. With your own `Caddyfile` or proxy still pointing at `app:16703` (or `afloat-selfhost-app-1:16703`), the site answers `502` while the app itself is healthy, until you point it at `16730`. If you cannot change the proxy's target, change the existing `PORT: "16730"` line in `docker-compose.yml`'s `app` environment to `"16703"` (and its `expose` entry to match) and the app stays where it was; the healthcheck follows `PORT`. Each release ships its own `docker-compose.yml`, so carry that edit to every release you upgrade to, or move the proxy when you can.

## Read this first: Afloat is 0.x

Below v1.0 an upgrade is not promised to keep your data. Until then a release may change the database schema by editing its one baseline migration in place, and nothing carries the old schema to the new one ([`docs/BOOTSTRAP.md` §7.1](../BOOTSTRAP.md#71-migrations-are-edited-in-place-until-v10), [§14.2](../BOOTSTRAP.md#142-versions-and-tags)). Upgrading across such a change means **starting the database again**, and what it held is gone (the one change you can carry your data across by hand is in [From `v0.1.0-alpha.5`](upgrade-from-alpha.5.md#from-v010-alpha5)). Run a `0.x` release only with data you are willing to enter again, and copy the database files before every upgrade ([Data and backups](backups.md#data-and-backups)).

Afloat does not let that happen silently. At every boot, after it has migrated, the binary builds the schema it expects and compares it with the database file it opened. If they differ in any way it **refuses to start**: it logs one line and exits before it listens. Docker restarts it and it refuses again, indefinitely. The line, as `docker compose logs app` shows it (the compose file sets `AFLOAT_LOG_FORMAT=json`), for a file in which one column had been added to `households`:

```text
app-1  | {"time":"2026-12-10T17:02:10.095781562Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (changed table households). Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files"}
```

It counts the differences and names the first few as *missing*, *changed* or *unexpected*. An *unexpected* one is something that is in the database and not in the schema Afloat expects, so adding a table or an index of your own to Afloat's database also stops it from starting. For a table named `stray` that someone created:

```text
app-1  | {"time":"2026-12-10T17:02:23.513709694Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (unexpected table stray). Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files"}
```

The last sentence of that line is for developers, and it deletes the database: as an operator you do not do that. [Upgrading](#if-the-app-refuses-to-start) says what you do. There is no setting that skips the check. What the refusal means and what to do about it is in [Upgrading](#upgrading); the mechanism is [ADR-0005](../adr/go/0005-boot-time-schema-check.md).

### The database copy before an upgrade

When the app starts on a version different from the one it last recorded in the `backups` volume, and the database already has data in it, it first writes `VACUUM INTO` a copy of the whole database into `/backups`: a consistent copy of a live database, made without stopping the app. The copy is named for the two versions and the moment it was made, in UTC: `afloat-pre-upgrade-<YYYYMMDD>-<HHMMSS>_from-<old version>_to-<new version>.sqlite`. The newest 3 are kept, in a count of their own that no Backup is part of. If the server's clock was ahead for a while, the copies dated in the future are counted separately, so they push out none of the others until those dates have passed. A first run on an empty database makes none, and a database that has data and no record of a version (the first upgrade onto a version that keeps this record) is copied as `from-unknown`.

The app records what it did in one small file in the same directory, `afloat-boot-version`. Leave it alone: it is what stops a version that fails to start, and is restarted again and again, from writing a copy every time and pushing the one taken before the first attempt out of the newest 3. It holds the version the app last started on, the version it last made a copy for, and a checksum of the database file as that copy was made. The app copies again, on a version it has already copied for, only when a migration is waiting and the database file is not the one it copied: a file you put back by hand.

**If the copy cannot be written, the app refuses to migrate** rather than upgrade with no way back. It stops with a message that names the directory and the error, and exits with a non-zero code; no data in the database has changed, and the previous tag still runs against it. Make `/backups` writable and give it room, and start the app again.

What the refusal looks like (captured 19 Dec 2026 on two test builds of `v0.1.0`, `v0.1.0-test.1` and `v0.1.0-test.2`, with a `/backups` too small for the copy; `docker compose logs app` prints the same line after `app-1  | `):

```text
{"time":"2026-12-19T10:47:28.540447178Z","level":"ERROR","msg":"fatal","err":"refusing to migrate: the database copy before the upgrade could not be written to /backups: copy the database: database or disk is full (13). No data in the database has changed, and the previous version still runs against it. Make the directory writable and give it room, then start again (SELF-HOSTING.md, The database copy before an upgrade)"}
```

The app exits with code 1, and `docker compose ps -a` shows it `Restarting (1)` while the restart policy tries again; each try refuses the same way and copies nothing. A `/backups` that is read-only or not owned by uid 65532 is refused even earlier, before the database is opened, with the `AFLOAT_BACKUP_DIR` message in [Troubleshooting](troubleshooting.md#troubleshooting).

These copies are not Backups: they are never listed in Settings or uploaded, and Restore does not read them. They hold every Household and every sign-in, so [keep them as private as the database](backups.md#a-copy-of-the-database-files-by-hand).

From the same run. An upgrade writes the copy before anything else and says so:

```text
app-1  | {"time":"2026-12-19T10:45:36.110264833Z","level":"INFO","msg":"database copy written before the upgrade","file":"afloat-pre-upgrade-20261219-104536_from-v0.1.0-test.1_to-v0.1.0-test.2.sqlite","dir":"/backups","from":"v0.1.0-test.1","to":"v0.1.0-test.2"}
```

The volume after two upgrades, the first onto a version that keeps the record (`from-unknown`) and the second from it (`docker compose cp app:/backups/. pre-upgrade`, then `ls -1 pre-upgrade` and `cat pre-upgrade/afloat-boot-version`):

```text
afloat-boot-version
afloat-pre-upgrade-20261219-104521_from-unknown_to-v0.1.0-test.1.sqlite
afloat-pre-upgrade-20261219-104536_from-v0.1.0-test.1_to-v0.1.0-test.2.sqlite
```

```text
booted=v0.1.0-test.2
snapshotted=v0.1.0-test.2
checksum=
```

A restart on the same version writes no copy. The first start on an empty database writes none either:

```text
app-1  | {"time":"2026-12-19T10:46:14.875888977Z","level":"INFO","msg":"no schema yet; no database copy is needed before the first migration"}
```

**To go back after a bad upgrade:** the copy is a whole `afloat.db` made by the version you are going back to.

1. Stop the app and copy the newest copy out of the volume: `docker compose stop app`, then `docker compose cp app:/backups/. pre-upgrade` and pick the newest `afloat-pre-upgrade-*.sqlite` whose name ends `_to-<the version you are leaving>` in it. If the server's clock was wrong at the time of an upgrade, the date in a name can mislead: take the file named in that upgrade's `database copy written before the upgrade` log line instead.
2. Put the previous release's files and `AFLOAT_TAG` back ([Rolling back](#rolling-back)).
3. Put that file in as `afloat.db`, with the `offsite` directory of the data volume beside it, using the commands in [Rolling back](#rolling-back). The copy does not hold the off-site settings or the Backup passphrase.

Entries made since the copy are lost and must be entered again.

**You never have to delete `afloat-boot-version`.** Going back is just another change of version: the old tag finds that the app last started on the newer one, makes a copy of the file you put back (`_from-<new>_to-<old>`: harmless, and the newest 3 still hold the one you came back from), and records that it started. The copy you put back stays in the newest 3 until three more version changes have pushed it out, so copy it somewhere of your own as well if you want to keep it longer ([A copy of the database files, by hand](backups.md#a-copy-of-the-database-files-by-hand)).

Going back from `v0.1.0-test.2` to `v0.1.0-test.1` with these steps (the commands are in [Rolling back](#rolling-back)), the old tag's first lines:

```text
app-1  | {"time":"2026-12-19T10:45:56.734618426Z","level":"INFO","msg":"database copy written before the upgrade","file":"afloat-pre-upgrade-20261219-104556_from-v0.1.0-test.2_to-v0.1.0-test.1.sqlite","dir":"/backups","from":"v0.1.0-test.2","to":"v0.1.0-test.1"}
app-1  | {"time":"2026-12-19T10:45:56.736673093Z","level":"INFO","msg":"schema matches this version"}
app-1  | {"time":"2026-12-19T10:45:56.75215551Z","level":"INFO","msg":"listening","port":16730,"version":"v0.1.0-test.1"}
```

and the volume after it, the copy you put back still in it:

```text
afloat-boot-version
afloat-pre-upgrade-20261219-104521_from-unknown_to-v0.1.0-test.1.sqlite
afloat-pre-upgrade-20261219-104536_from-v0.1.0-test.1_to-v0.1.0-test.2.sqlite
afloat-pre-upgrade-20261219-104556_from-v0.1.0-test.2_to-v0.1.0-test.1.sqlite
```

### If the app refuses to start

The schema of the new release is not the schema of your database ([Read this first](#read-this-first-afloat-is-0x)). Under `restart: unless-stopped` that is a restart loop, and `docker compose ps` shows it:

```text
SERVICE   STATUS
app       Restarting (1) 1 second ago
```

On a cold start Caddy is not even created, so it is not listed. `docker compose up -d` itself exits with status 1 and ends with:

```text
dependency failed to start: container afloat-selfhost-app-1 is unhealthy
```

and `docker compose logs app` shows the [refusal line](#read-this-first-afloat-is-0x), repeating. **Caddy never starts until the app is healthy** (`depends_on` waits for it): on a cold start nothing answers on port 443. In an upgrade where Compose leaves Caddy running, it stays up and answers every request with `502`, because there is nothing behind it; where Compose recreates Caddy (one of its own settings changed, or the files are in a new directory) it waits for the app too, and nothing answers. Either way the site is down until you choose one of these. **The refusing app has written nothing to the database,** for as long as the baseline is the only migration, as it is below v1.0: it refuses before it listens, and your data is as it was. (It does first write the [database copy](#the-database-copy-before-an-upgrade) into `/backups`.) A release that added a migration of its own would apply it before the check.

**Go back.** Put the previous `AFLOAT_TAG` (and the previous release's files) back and run `docker compose up -d`. While the baseline is the only migration, the refusing release changed nothing and you are where you were. If a release ever adds a migration of its own, it applies that before the check, so after such an upgrade going back means putting back the copy of the database files you took before it. [Rolling back](#rolling-back) has the rest.

**Start again.** The new release works only on a database it created. Copy the database files first, and check the copy (you may want to go back). **The next two commands delete the database you have now:** run them only once the copy has passed the check, or when you are sure you want nothing from the old one.

```sh
docker compose down
docker volume rm afloat-selfhost_data
```

If you had set `AFLOAT_FOUNDING_DISABLED=true`, set it back to `false` in `.env` now: the new, empty database has no Household, and with founding closed nobody can create one. Then `docker compose up -d`, and found your Household again as in [First run](install.md#4-found-your-household-before-anyone-else-can), including closing founding afterwards. Everything the old database held is gone, and a copy of it cannot be loaded into the new schema (for `alpha.5`, take [the step that keeps it](upgrade-from-alpha.5.md#from-v010-alpha5) instead).

If the refusal names an *unexpected* table or index you added yourself, the app has no statement for you to run: the image has no `sqlite3`. Copy the database files, remove the object from the copy with `sqlite3`, and put that copy back ([Put a copy back into a fresh stack](backups.md#data-and-backups)); or start again.

## Rolling back

Afloat never runs a migration backwards. Rolling back means going back to what you had before the upgrade, which is two things:

1. **The old tag and the old files.** Put the previous release's `docker-compose.yml`, `Caddyfile` and `.env` (with its `AFLOAT_TAG`) back.
2. **The copy of the database files you took before the upgrade**, if the new version ran against your database (it started, and someone used it): a version that wrote to the database may have left it in a shape the old one does not read. Run the four statements from [Data and backups](backups.md#data-and-backups) on that copy again (you need the same four answers), then put it back with the commands of [Put a copy back into a fresh stack](backups.md#a-copy-of-the-database-files-by-hand). **This deletes the database you have now.** The `offsite` directory in that copy is as old as the copy: if a Household set or changed its off-site storage or Backup passphrase since, copy the current one out first, as below, and put it in the copy's place.

From `v0.1.0`, if you took no copy of your own, the app's [database copy](#the-database-copy-before-an-upgrade) from just before the upgrade is the copy to put back: the newest one whose name ends `_to-` and the version you are leaving. You do not touch `afloat-boot-version`: starting the old tag after the copy is put back is one more change of version, and the app handles it.

That database copy is the database alone. **The off-site settings and the Backup passphrase are in `/data/offsite`, not in it,** and go with the volume unless you put them beside it, as the second block does. The rollback as it was run on 30 Dec 2026, from `v0.1.0-test.4` back to `v0.1.0-test.3`:

```sh
mkdir pre-upgrade leaving putback &&
docker compose stop app &&
docker compose cp app:/backups/. pre-upgrade &&
docker compose cp app:/data/. leaving &&
ls -1 pre-upgrade
```

```sh
# the newest name ending _to-v0.1.0-test.4:
cp pre-upgrade/afloat-pre-upgrade-20261230-130146_from-v0.1.0-test.3_to-v0.1.0-test.4.sqlite putback/afloat.db &&
if [ -d leaving/offsite ]; then cp -R leaving/offsite putback/offsite; fi
```

Then put the old release's files back, with `AFLOAT_TAG=v0.1.0-test.3` in `.env`, and run the commands of [Put a copy back into a fresh stack](backups.md#a-copy-of-the-database-files-by-hand) with `COPY` set to the full path of `putback`. The old tag starts healthy, writes the one harmless copy shown in [The database copy before an upgrade](#the-database-copy-before-an-upgrade), and records `booted=v0.1.0-test.3`. `afloat-boot-version` was not touched by hand. Keep `leaving` until you have signed in and seen that off-site storage works; it is as private as the database, and holds the off-site keys and the passphrase in plain text.

If the new version only ever refused to start, then while the baseline is the only migration nothing was written and the old tag alone is enough; when you are not sure, put the copy back. Either way, anything entered on the new version is lost and must be entered again.
