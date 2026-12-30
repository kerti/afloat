# Data and backups

## Three kinds of copy

| | What it holds | Who makes it | Use it to |
|---|---|---|---|
| **[A Backup](#backups)** | One Household's data. No passwords. | The app, every day something changed | Get your data back. **This is the one to rely on.** |
| **[A database copy](upgrade.md#the-database-copy-before-an-upgrade)** | The whole database, passwords included | The app, just before an upgrade | Go back to the previous version |
| **[A copy of the database files](#copy-the-database-files-by-hand)** | The whole database, passwords included, and the off-site settings | You, with the app stopped | Move a whole server, or go back after an upgrade |

`v0.1.0-alpha.5` and earlier have only the last one.

All of them are private: they hold every Expense and every Member's name and email address.

## Where the data lives

In Docker volumes, with the same names whatever directory your files are in:

| Volume | Holds |
|---|---|
| `afloat-selfhost_data` | The database `afloat.db`, and the off-site settings in `offsite/`. |
| `afloat-selfhost_backups` | Backups and database copies. |
| `afloat-selfhost_caddy-data` | The certificate. Caddy can get a new one, but the authority limits how often. |
| `afloat-selfhost_caddy-config` | Nothing you need to keep. |

## Backups

There is nothing to switch on. Once an hour the app looks at each Household and writes a Backup if something changed and the last scheduled one is about a day old. It keeps the newest 7 scheduled ones, the newest 3 taken by hand, and the newest 3 written just before a Restore.

On the Backups page in Settings, any Member can:

- **Take a Backup now.** If nothing changed since the newest one, it says so and writes none.
- **Download** one, with their password.
- **Restore** one, with their password. [Restoring in the app](restore.md#in-the-app) says what happens.
- **See where each one lives**, "on this server" or "off-site too".

**A Backup on the server dies with the server's disk.** Set up off-site storage, or download one now and then.

Below v1.0, a Backup from an older release is refused as unreadable if the format has changed since.

### Damaged Backups

The app checks a Backup before it relies on it. One that fails is renamed `<name>.damaged`, disappears from Settings, and is replaced by a fresh one; the log has a warning. The app never deletes the damaged file. Find out why it happened (a failing disk, or a file edited by hand), then delete it.

## Off-site storage

Each Household can send its Backups to **S3-compatible object storage**, such as AWS S3, Backblaze B2 or your own MinIO. They are encrypted on the server first, in the `age` format.

1. **At the provider,** create a bucket and a key that may **put, get and list** objects, and nothing else.
2. **Add a lifecycle rule** there that expires objects **90 days** after they were last written, and never sooner than 30. Afloat deletes nothing off-site, so without a rule the storage grows for ever. It writes the newest Backup again about once a week, so a quiet Household does not lose its last copy.
3. **In Afloat,** on the Backups page, set a **Backup passphrase** of at least 12 characters, and **keep it somewhere other than this server**.
4. Set the endpoint, bucket, region and keys on the same page.

What to know:

- **Nobody can recover a lost passphrase**, and without it the off-site and mailed Backups cannot be opened. If you change it, keep the old one too: Backups already sent still need it.
- **The keys and the passphrase are in plain text** in `offsite/settings.json` on the `data` volume. A copy of that volume holds them.
- **If you restrict the app's outgoing traffic,** allow the endpoint. It must be `https`, or plain `http` on a private address.
- **On a server that several Households share,** any Member can make the app connect to private addresses on your network through this setting. Run one Household per server.

### Open an encrypted Backup without Afloat

On any machine with the `age` tool, with the passphrase:

```sh
age -d -o household.json.gz <the .age file>
```

### If you lose the server

**Suspend the lifecycle rule at the provider first, or copy the newest object out.** Nothing renews that object any more, so the rule will delete your last copy in time. Then see [A Backup on a new server](restore.md#a-backup-on-a-new-server).

## Copy the database files by hand

Do this before every upgrade, and to move a whole server. **Stop the app first:** a copy of a running database can miss data or be broken. The site answers `502` for a few seconds.

```sh
B=afloat-backup-$(date +%Y%m%d-%H%M%S)
docker compose stop app
docker compose cp app:/data/. "$B"
docker compose start app
```

**Then prove the copy is whole,** in the same shell:

```sh
sqlite3 "$B/afloat.db" 'PRAGMA integrity_check;'
sqlite3 "$B/afloat.db" 'PRAGMA foreign_key_check;'
sqlite3 "$B/afloat.db" 'SELECT count(*) FROM households;'
sqlite3 "$B/afloat.db" 'SELECT count(*) FROM users;'
```

You need `ok`, nothing from the second, then your number of Households and of Members:

```text
ok
1
1
```

Do not trust the copy if you see anything else.

Keep every file in the directory: after a crash the database is three files, `afloat.db`, `afloat.db-wal` and `afloat.db-shm`. Move the copy off the machine, and encrypt it if it leaves your hands: it holds password hashes and sign-ins, and the off-site keys and passphrase if you set them.

To use it, see [Put a copy back](restore.md#put-a-copy-back). Below v1.0 it works only under a version with the same database schema.
