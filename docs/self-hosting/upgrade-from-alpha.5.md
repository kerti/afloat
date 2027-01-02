# From `v0.1.0-alpha.5`

The release after `alpha.5` adds a table, `mail_settings`, to the database. Nothing adds it for you, so the upgrade ends in a refusal that says `1 difference (missing table mail_settings)`. You can add the table yourself, to a copy. **If the refusal names anything else, stop: these steps are not for you.**

This was tried on 30 Dec 2026, and again on 2 Jan 2027, with a database made by the published `alpha.5` image: all data was the same afterwards, and the old passwords worked.

**You need** steps 1 to 4 of [Upgrading](upgrade.md#the-steps) done, the settings renamed, and `sqlite3` 3.37 or newer (`sqlite3 --version`).

Run the three blocks **one at a time** in the directory with the new files, and read what each prints before you go on. Only the third deletes anything.

## 1. Copy the database out, and check the copy

```sh
mkdir old-data &&
docker compose stop app &&
docker compose cp app:/data/. old-data &&
sqlite3 old-data/afloat.db 'PRAGMA integrity_check; PRAGMA foreign_key_check; SELECT count(*) FROM households; SELECT count(*) FROM users;'
```

You need `ok`, then your number of Households and of Members, and nothing else. If you see anything else, stop here. If `mkdir` says `old-data` exists, it is from an earlier try and may be your only good copy: do not delete it, move it somewhere safe first.

## 2. Add the table to a second copy

```sh
mkdir upgraded &&
cp -R old-data/. upgraded/ &&
sqlite3 -bail upgraded/afloat.db <<'SQL' &&
CREATE TABLE mail_settings (
    user_id            TEXT PRIMARY KEY NOT NULL,
    household_id       TEXT NOT NULL,
    backup_alerts      INTEGER NOT NULL DEFAULT 1,
    backups_by_mail    TEXT NOT NULL DEFAULT 'off',
    last_mailed_hash12 TEXT,
    last_mailed_at     TEXT,
    last_failure_code  TEXT,
    last_failure_at    TEXT,

    FOREIGN KEY (household_id, user_id) REFERENCES users (household_id, id),
    CONSTRAINT mail_settings_user_id_uuid
        CHECK (user_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT mail_settings_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT mail_settings_backup_alerts_boolean
        CHECK (backup_alerts IN (0, 1)),
    CONSTRAINT mail_settings_backups_by_mail_known
        CHECK (backups_by_mail IN ('off', 'daily', 'weekly')),
    CONSTRAINT mail_settings_last_mailed_hash12_shape
        CHECK (last_mailed_hash12 IS NULL
               OR (length(last_mailed_hash12) = 12 AND last_mailed_hash12 NOT GLOB '*[^0-9a-f]*')),
    CONSTRAINT mail_settings_last_mailed_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', last_mailed_at) IS last_mailed_at),
    CONSTRAINT mail_settings_last_mailed_both_or_neither
        CHECK ((last_mailed_hash12 IS NULL) = (last_mailed_at IS NULL)),
    CONSTRAINT mail_settings_last_failure_code_not_blank
        CHECK (last_failure_code IS NULL OR trim(last_failure_code) <> ''),
    CONSTRAINT mail_settings_last_failure_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', last_failure_at) IS last_failure_at),
    CONSTRAINT mail_settings_last_failure_both_or_neither
        CHECK ((last_failure_code IS NULL) = (last_failure_at IS NULL))
) STRICT;

CREATE INDEX mail_settings_household_idx ON mail_settings (household_id);
SQL
sqlite3 upgraded/afloat.db 'PRAGMA integrity_check; PRAGMA foreign_key_check; SELECT count(*) FROM mail_settings;'
```

You need `ok` and `0`, and nothing else. If you see anything else, stop here. An `upgraded` directory from an earlier try can be deleted; run this block again after that.

## 3. Put that copy in place

**This deletes the database volume.** Go on only if both checks above were right.

```sh
BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
test "$(sqlite3 upgraded/afloat.db 'PRAGMA integrity_check;')" = ok &&
sqlite3 upgraded/afloat.db 'SELECT count(*) FROM mail_settings;' &&
docker pull "$BUSYBOX" &&
docker compose down &&
docker volume rm afloat-selfhost_data &&
docker compose create app &&
docker run --rm -v afloat-selfhost_data:/data -v "$PWD/upgraded":/in:ro "$BUSYBOX" \
  sh -c 'cp -R /in/. /data/ && chown -R 65532:65532 /data' &&
docker image rm "$BUSYBOX" &&
mv upgraded upgraded-in-use &&
docker compose up -d
```

The `mv` makes a second run of this block stop at its first check, instead of dropping what was entered since. If the block stops after the volume is gone, put the cause right and run what is left, from the line that failed.

Then check that it took: `docker compose logs app` ends with `schema matches this version` and `listening`, `curl https://example.com/api/health` reports the new version, you can sign in, and your Expenses, Pockets, Categories and Budget are as they were.

**Keep `old-data` until you have signed in and looked.** It is the database as `alpha.5` left it, and as sensitive as the database. The `from-unknown` database copy in `/backups` holds the same. Delete `old-data` and `upgraded-in-use` when you no longer want them.

## To go back to `alpha.5`

Go to the directory with the `alpha.5` files and its own `.env`, with the old setting names: `alpha.5` does not know `AFLOAT_FOUNDING_DISABLED`, so with the new `.env` it would open founding. Put the full path of `old-data` in the first line. **This deletes the database volume,** and what was entered on the new version with it, a Backup passphrase included. A copy of it stays in `replaced`:

```sh
OLD_DATA=/full/path/to/old-data
BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
test "$(sqlite3 "$OLD_DATA/afloat.db" 'PRAGMA integrity_check;')" = ok &&
sqlite3 "$OLD_DATA/afloat.db" 'SELECT count(*) FROM households;' &&
docker pull "$BUSYBOX" &&
mkdir replaced &&
docker compose stop app &&
docker compose cp app:/data/. replaced &&
docker compose down &&
docker volume rm afloat-selfhost_data &&
docker compose create app &&
docker run --rm -v afloat-selfhost_data:/data -v "$OLD_DATA":/in:ro "$BUSYBOX" \
  sh -c 'cp -R /in/. /data/ && chown -R 65532:65532 /data' &&
docker image rm "$BUSYBOX" &&
docker compose up -d
```
