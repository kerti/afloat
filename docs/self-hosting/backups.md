# Data and backups

**Where the data lives.** In named Docker volumes. The compose file sets its own project name, `afloat-selfhost`, so the volumes are called the same whatever directory you keep the files in:

```sh
docker volume ls | grep afloat-selfhost
```

```text
local     afloat-selfhost_backups
local     afloat-selfhost_caddy-config
local     afloat-selfhost_caddy-data
local     afloat-selfhost_data
```

- `afloat-selfhost_data` is the database: everything Afloat knows. It is one SQLite file, `afloat.db`, and while the app runs, two companions, `afloat.db-wal` and `afloat.db-shm`.
- `afloat-selfhost_caddy-data` holds the certificate and the account Caddy registered with the certificate authority. It does not need a copy: if you lose it Caddy asks again. But a certificate authority limits how often it will, so do not discard it casually. That is why this file removes only `data` where only the database is meant.
- `afloat-selfhost_caddy-config` is a saved copy of Caddy's configuration. Nothing to keep.
- `afloat-selfhost_backups` (from `v0.1.0`) is where the app writes its Backups and its database copies, `/backups` inside the container. Like `data`, it belongs to the app's user (uid 65532), and **if the app cannot write to it, it refuses to start** and says which directory.

**Three different things go by "a backup", and they are not the same.** (They are in `v0.1.0`. `v0.1.0-alpha.5` and earlier have only the third, and no Backups of their own: the app there has no backup or restore.)

- **A Backup** is a file the app writes for **one Household**: its settings, its Members' names and email addresses, and every Expense, Pocket, Category and Budget row, the Recycle Bin included. It holds **no password and no sign-in session**, and any Afloat instance can read it. The app writes them on its own, a Member can take, download and restore one in Settings, and they can go, encrypted, to storage off the server. This is what to rely on for your data: [Backups](#backups).
- **A database copy** is a copy of the **whole** database file, every Household and everyone's sign-in state, which the app makes by itself just before an upgrade so that you can run the previous version again. It is yours, the operator's: it is never shown in Settings and never uploaded, and it is not a Backup and cannot be restored as one: [The database copy before an upgrade](upgrade.md#the-database-copy-before-an-upgrade).
- **A copy of the database files**, which you make by hand with the app stopped: [A copy of the database files, by hand](#a-copy-of-the-database-files-by-hand). It holds what the database copy holds, and it is the one way to move a **whole instance**, passwords and sign-ins included, which a Backup cannot do.

### Backups

**What the app does on its own.** There is nothing to switch on. At minute 20 of every hour (UTC; `AFLOAT_SCHEDULE_MINUTE`) it looks at each Household, and it does not do so at boot, so the first look after a start is at most an hour away. If a Household has changed since its newest Backup, and its newest *scheduled* Backup is at least 24 hours less 5 minutes old (or there is none), it writes a new one into `/backups`. For each Household it keeps the newest 7 scheduled Backups, the newest 3 that a Member took by hand and the newest 3 written just before a restore, three separate allowances, and removes older ones (it can keep one more of the last kind for a while, the one the latest restore can be undone to). If the server's clock was ahead for a while, the Backups dated in the future are counted separately, so they push out none of the others until those dates have passed. Names are stamped in UTC. A Backup from an older `0.x` release is refused as unreadable if the format has changed since: below v1.0 the format is edited in place with the schema, and [Read this first](upgrade.md#read-this-first-afloat-is-0x) applies to a Backup as it does to the database. Before it writes one, on schedule or because a Member asked, it checks the database, and **it writes no Backup from a damaged one** ([If the database is damaged](restore.md#if-the-database-is-damaged)).

**What a Member can do,** any Member of the Household, in Settings:

- **Take a Backup now.** It is kept like a scheduled one (the newest 3), and it is uploaded to off-site storage at once when the Household has set that up (the page then shows that an upload is waiting, and what the run found when it ends). It does not restart the 24 hours. If nothing has changed since the newest Backup, it writes no new file and says so.
- **Download** one, **upload** one and **restore** one, from an upload (a plain Backup, or an off-site object ending in `.age`, with its passphrase typed in the same form), from the list (a Backup the app wrote, the one written before an earlier restore included) or from off-site storage. A download and a restore ask for the Member's password. Before a restore runs it shows the Backup's date and, for each kind of row, how many would go and how many would come back; then it writes a Backup of the state it is about to replace (kept, on this server only), so a mistaken restore is undone with **Undo last Restore**, offered to every Member while nothing has changed since, or later by restoring that Backup from the list. **A restore signs out everyone else in the Household, and the other devices of the Member who restores**, who stays signed in on the one they used. Once confirmed it runs to the end, even if the page is closed or the connection drops. A restore changes only the Household of the Member who asks. It refuses a Backup of another Household, and one that holds a Member this instance has never had (`afloat restore`, below, is for that). It also refuses one that leaves out the Member restoring it, who joined after it was taken: a Member who was there then can restore it.
- **See where each Backup lives**, "on this server" or "off-site too", and one plain line, "Last Backup", with the time. The app does not remind anyone and has no alarm. The one thing about Backups on `/api/health` is `offsite: needs_attention`, for the whole instance, when the off-site settings file cannot be used ([Checking what runs](maintenance.md#checking-what-runs)): no Household is named and no Backup time is shown.

**A file ending in `.damaged` in the `backups` volume** is a Backup that no longer matches what the app wrote, or that the app could not read. The app checks a Backup before it relies on one or sends it, renames a damaged one `<name>.damaged` (a second of the same name is `.damaged.2`), logs a warning with the file's name and the Household's id, and writes a fresh Backup. It never removes the file, which no longer appears in Settings or counts towards what is kept. Look at why it happened (a failing disk, a file edited or copied in by hand, one the app's user cannot read), then delete it, or keep it if you want to try to recover something from it: it holds the same sensitive data as any Backup.

**A Backup holds sensitive data.** It has every Expense and every Member's name and email address (never a password or a hash). Keep a downloaded one as you keep the database. And **a Backup on the `backups` volume is on the same disk as the database and dies with it**, which is what off-site storage is for.

### Off-site storage

Each Household can name its own off-site storage in Settings. It is **S3-compatible object storage**, such as AWS S3, Backblaze B2 or a MinIO of your own, and nothing else. A Member sets the endpoint, the name S3 calls the bucket, the region, an access key and a secret key; any Member may set, change or remove them, and each change asks for that Member's password. The keys are never shown again. **The passphrase is set apart**, in the *Backup passphrase* part of the Backups page (set, change and clear, each asking for that Member's password), and off-site storage cannot be set up until the Household has one. Removing the off-site storage forgets the endpoint, the name, the region and the keys and keeps the passphrase; clearing the passphrase is refused while off-site storage is set, and while any Member has Backups by mail on.

- **What is uploaded:** scheduled and manual Backups, **encrypted with the passphrase on the server, before they leave it** (the `age` format). The Backups written before a restore stay on the server.
- **The app never deletes anything there.** The key you give it needs permission to put, get and list objects and nothing else. The storage grows until a lifecycle rule you set at the provider ages old objects out. **That rule must expire objects no sooner than 30 days after they were last written, and 90 days is the recommendation.** A Household that has not changed writes no new Backup, so the app keeps its newest copy alive by putting it again, under the same name, once the copy is more than 7 days old; a shorter rule could take the only copy between two of those. Whether your provider can issue a key that cannot delete, and keep old versions of an object, decides how far this protects you from a stolen server; read your provider's documentation, because this file does not vouch for any provider.
- **A lost passphrase cannot be recovered, by anyone.** It is at least 12 characters, and the screen asks for it twice. Keep it somewhere other than this server. It locks the copies in off-site storage and the ones sent by mail alike. Changing it protects the Backups sent from then on; the ones already sent keep the old one, so keep that too.
- **The keys and the passphrase sit in plain text** in a file readable by the app's user only, beside the database on the `data` volume. A snapshot or a copy of that volume has them. They are in no Backup.
- **Rolling back to a build from before the Backup passphrase was set apart (#377).** A Household that holds a passphrase and no off-site storage (one that set the passphrase first, or removed its off-site storage) has an entry in that file, `<data>/offsite/settings.json`, with a passphrase and no destination. An older build refuses such an entry, and one refused entry makes the whole file unusable for every Household: off-site storage is then off for all of them, the Backups list says `needs_attention`, and the uploader logs a warning each run (loud, and nothing is uploaded). Before rolling back, edit the file on the server and delete that Household's entry (its passphrase is then forgotten, so keep a copy), or put a destination back first. The `afloat-pre-upgrade` copy covers the database and not this file.
- **It is a connection the server makes on its own** (the other is to your mail relay, if you set one). If you restrict the container's outgoing traffic, allow the endpoint. The app never connects to a link-local address (cloud metadata services live there); it connects to any other address over `https`, and over plain `http` only to a loopback or private address, so a MinIO on your own network works. **On an instance that several Households share, a Member of one can therefore make the server connect to private addresses.** This file's advice, to run one Household per instance and close founding, avoids it.

**Opening an object without Afloat.** Download the object from your provider, then, on any machine with the `age` tool, `age -d -o household.json.gz <the object>` and the passphrase. What comes out is a plain Backup.

**If you lose the server, mind the lifecycle rule before you restore.** The app that put the newest copy again every week is gone, so that copy now ages out like any other. **Suspend the lifecycle rule at the provider, or copy the newest object out of the storage, before you restore** (and again before any long delay in restoring): the newest object is the Household's last copy, and the rule will take it at the end of its age.

**Restoring from off-site storage, in the app.** Settings lists what the storage holds beside the local Backups; picking one decrypts it with the stored passphrase (an older one may ask for the passphrase it was written under) and then goes through the same preview, password and restore as above.

### A copy of the database files, by hand

**This is the one you make yourself, with the app stopped** ([`docs/adr/go/0006`](../adr/go/0006-sqlite-replaces-postgres.md), R4). It is the only backup there is on `v0.1.0-alpha.5` and earlier. Three things to know before you rely on it:

- **A copy of a running database is not a backup.** While the app runs, recent writes live in `afloat.db-wal` and only the three files together are the database; a copy of `afloat.db` alone, or of the three taken one after another while the app writes, can be missing writes or be torn. Stop the app first.
- **The data directory must be on a local filesystem.** SQLite's write-ahead log needs shared memory, which a network share (NFS, SMB) does not give it. The named volume is local by default; keep it so.
- **There is no `sqlite3` in the image** (it has no shell at all), so you copy files out with `docker compose cp` and open the copy on the host.

**Copy the database files, and prove the copy is whole.** Run these in one shell. The app is down for the few seconds the copy takes, and Caddy answers `502` meanwhile:

```sh
B=afloat-backup-$(date +%Y%m%d-%H%M%S)
docker compose stop app
docker compose cp app:/data/. "$B"
docker compose start app
```

```text
 Container afloat-selfhost-app-1 Stopping 
 Container afloat-selfhost-app-1 Stopped 
 afloat-selfhost-app-1 Copying afloat-selfhost-app-1:/data/. to afloat-backup-20261211-000500
 afloat-selfhost-app-1 Copied afloat-selfhost-app-1:/data/. to afloat-backup-20261211-000500
 Container afloat-selfhost-app-1 Starting 
 Container afloat-selfhost-app-1 Started 
```

`docker compose cp` copies the whole directory, so whichever of the three files exist come with it. After a clean stop that is `afloat.db` alone (the app folds its log into the main file when it shuts down), plus the `offsite` directory if a Household has set a Backup passphrase; after a crash or a `docker compose kill` the directory can also hold `afloat.db-wal` and `afloat.db-shm`, and the copy must keep all three. Use a new directory name each time.

Then open the copy with the four plain statements below. **You need `ok`, nothing printed by the second, and `1` twice** (one Household, one Member, for a stack where you are the only one; more if you have invited others). Do not trust the copy until you have seen it (the app [checks the database it runs on](restore.md#if-the-database-is-damaged), but it never sees your copy):

```sh
sqlite3 "$B/afloat.db" 'PRAGMA integrity_check;'
sqlite3 "$B/afloat.db" 'PRAGMA foreign_key_check;'
sqlite3 "$B/afloat.db" 'SELECT count(*) FROM households;'
sqlite3 "$B/afloat.db" 'SELECT count(*) FROM users;'
```

```text
ok
1
1
```

A copy that is cut short makes `sqlite3` stop with `database disk image is malformed`.

A copy of the database files is as sensitive as the database: it holds every Expense of every Household on the instance, every Member's name and email address, and the password hashes and session records. Keep it off public locations and encrypt it if it leaves the server. A copy that sits on the same disk as the database dies with it, so copy it off the machine (`scp`, `rsync` or an object store; whichever you already use) and keep more than one. The app makes none of these copies for you (it writes Backups and, before an upgrade, a database copy, above): how often you make one is yours to decide, and you make one before every upgrade.
