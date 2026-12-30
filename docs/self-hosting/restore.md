# Restoring

| What happened | Go to |
|---|---|
| A mistake in the data, and the server is fine | [In the app](#in-the-app) |
| The server is gone, and you have a Backup | [A Backup on a new server](#a-backup-on-a-new-server) |
| You have a copy of the database files, or a database copy | [Put a copy back](#put-a-copy-back) |
| The app says the database is damaged | [If the database is damaged](#if-the-database-is-damaged) |

## In the app

Any Member can do this on the Backups page: from the list, from off-site storage, or with **Restore from a file**, which takes a plain Backup or an `.age` file with its passphrase.

- Before anything changes, it shows the Backup's date and how many rows would go and come back.
- It writes a Backup of the current state first. **Undo last Restore** brings that back while nothing has changed since; later, restore it from the list.
- **Everyone else in the Household is signed out**, and so are your own other devices.
- Once confirmed it runs to the end, even if you close the page.

It refuses a Backup of another Household, one with a Member this server never had, and one from before you joined. For the last, ask a Member who was there then.

## A Backup on a new server

Do this on a server that does not hold the Household. A Backup has no passwords, so you set one for each Member.

1. **If the Backup is off-site, protect it:** [suspend the lifecycle rule](backups.md#if-you-lose-the-server) and download the newest object.
2. **Get the files and fill in `.env`** as in the [quick start](../../SELF-HOSTING.md#2-get-the-files), with the release that wrote the Backup. **Set `AFLOAT_FOUNDING_DISABLED=true` before you start.** A restored Household does not close founding.
3. **Start the stack** with `docker compose up -d`, and do **not** create an account.
4. **Put the file in the `backups` volume,** from the directory that holds it. An encrypted file goes in as it is; change both names to end in `.age`:

   ```sh
   BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
   docker run --rm -v afloat-selfhost_backups:/backups -v "$PWD":/in:ro "$BUSYBOX" \
     install -o 65532 -g 65532 -m 600 /in/household.json.gz /backups/household.json.gz
   ```

5. **Load it.** An `.age` file asks for its passphrase first. Then it asks for a password for each Member, twice, by email address:

   ```sh
   docker compose exec app /afloat restore /backups/household.json.gz
   ```

   ```text
   Password for alice@example.test: 
   Repeat the password for alice@example.test: 
   Password for bob@example.test: 
   Repeat the password for bob@example.test: 
   Restored the Household with its ids: 2 Members, 2 Pockets, 2 Categories, 4 Expenses. Each Member signs in with the password set here.
   ```

6. **Tell each Member their password.** If [mail](mail.md) is on, Afloat tells them of the Restore, but never the password. If someone could not be told, the command says so.
7. **Delete the file** from the volume. It is a full copy of the Household:

   ```sh
   BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
   docker run --rm -v afloat-selfhost_backups:/backups "$BUSYBOX" rm /backups/household.json.gz
   docker image rm "$BUSYBOX"
   ```

8. **Create the DNS record,** or point it at the new server. Then set up off-site storage and mail in Settings again: they are not in a Backup. Turn the lifecycle rule back on.

### When it refuses

Everything is loaded or nothing is. The command says why it refused:

- The server already holds that Household, even a removed one. Restore [in the app](#in-the-app) instead.
- A Member of another Household on this server has the same email address.
- The Household in the file has no active Member.
- A password is shorter than 10 characters or a common one.
- The passphrase is wrong, or the file is not a Backup this version can read.
- The file asks for more memory than the app spends, as one made with `age -p` does. [Decrypt it yourself](backups.md#open-an-encrypted-backup-without-afloat) and load the plain file.

### From a script

Give one password per line, in order of email address. For an `.age` file, its passphrase is the first line. The command prints the order it expects. Too few or too many lines is a refusal.

```sh
docker compose exec -T app /afloat restore /backups/household.json.gz < passwords.txt
```

Delete `passwords.txt` afterwards.

## Put a copy back

For a directory that holds `afloat.db`: a [copy of the database files](backups.md#copy-the-database-files-by-hand), or a [database copy](#from-a-database-copy) you prepared.

Use the release that wrote the copy, or one with the same schema. Under any other the app [refuses to start](upgrade.md#if-the-app-refuses-to-start).

**This deletes the database you have now.** The commands check the copy first and save your current data in `replaced`. Set `COPY` to the full path of your copy:

```sh
COPY="$PWD/afloat-backup-20261211-000500"
BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
test "$(sqlite3 "$COPY/afloat.db" 'PRAGMA integrity_check;')" = ok &&
sqlite3 "$COPY/afloat.db" 'SELECT count(*) FROM households;' &&
docker pull "$BUSYBOX" &&
mkdir replaced &&
docker compose stop app &&
docker compose cp app:/data/. replaced &&
docker compose down &&
docker volume rm afloat-selfhost_data &&
docker compose create app &&
docker run --rm -v afloat-selfhost_data:/data -v "$COPY":/in:ro "$BUSYBOX" \
  sh -c 'cp -R /in/. /data/ && chown -R 65532:65532 /data' &&
docker image rm "$BUSYBOX" &&
docker compose up -d
```

- **If a command fails,** everything after it is skipped. Put the cause right, then run what is left, from the line that failed. Your copy is untouched.
- **If `mkdir` says `replaced` exists,** it is from an earlier try and may be your only copy of that data. Move it somewhere safe first.
- **Afterwards,** sign in and look at your Expenses. Keep `replaced` until you have; it is as private as the database. If you put back the wrong copy, `replaced` goes back the same way, under another name.

**On a new server,** get the files and fill in `.env` first, with `AFLOAT_FOUNDING_DISABLED=true`. Do **not** start the stack. Run the block without the lines from `mkdir replaced` to `docker volume rm`.

### From a database copy

The app's own copies are single files, `afloat-pre-upgrade-*.sqlite`, and hold no off-site settings. Put one in a directory as `afloat.db`, with your current settings beside it. [Rolling back](upgrade.md#with-the-apps-own-database-copy) has the commands.

## If the database is damaged

The app checks the database at every start and before it writes a Backup. A damaged one stops the start with `the database at /data/afloat.db is damaged, so it is not used`; while the app runs, the log says `database integrity check failed` and no Backup is written. The Backups you have are kept. There is no repair command.

**1. Save the damaged files,** from the directory that holds `.env`:

```sh
mkdir damaged-data &&
docker compose stop app &&
docker compose cp app:/data/. damaged-data
```

If `mkdir` says `damaged-data` exists, move the old one somewhere safe. **Do not delete `damaged-data` until you have signed in and seen off-site storage work again:** `damaged-data/offsite` can be the only copy of the Backup passphrase. It is all in plain text, so keep it private.

If there is no `damaged-data/offsite`, no Household has set up off-site storage or a passphrase: leave out the lines below that copy it.

**2. Check the disk** before you put a database back on it.

**3. Choose what to go back to.** Compare the dates: a Backup is usually much newer, but needs new passwords for everyone.

### From Backups

Copy them out to read their names, and pick the newest `scheduled` or `manual` one of each Household:

```sh
mkdir backups-copy && docker compose cp app:/backups/. backups-copy
```

Set `AFLOAT_FOUNDING_DISABLED=true` in `.env`. Then, with the file's name in both places. **This deletes the damaged database:**

```sh
BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
test -s backups-copy/<the file name> &&
test -d damaged-data/offsite &&
docker pull "$BUSYBOX" &&
docker compose down &&
docker volume rm afloat-selfhost_data &&
docker compose create app &&
docker run --rm -v afloat-selfhost_data:/data -v "$PWD/damaged-data/offsite":/in:ro "$BUSYBOX" \
  sh -c 'mkdir -p /data/offsite && cp -R /in/. /data/offsite/ && chown -R 65532:65532 /data/offsite && chmod 700 /data/offsite' &&
docker image rm "$BUSYBOX" &&
docker compose up -d --wait &&
docker compose exec app /afloat restore /backups/<the file name>
```

Repeat the last line for each other Household. Members set their mail choices again. If Settings says off-site storage needs attention, that directory was damaged too: set it up again. Delete `backups-copy` when you are done; it can hold password hashes.

### From a copy of the whole database

- **One you made by hand:** replace its `offsite` directory with `damaged-data/offsite`, which is newer. Then [put it back](#put-a-copy-back).
- **One the app made before an upgrade:** its schema is that of the version after `_from-` in its name. Take the newest whose `_from-` version is the one you run, or has the same schema. Then [put back](#put-a-copy-back) `putback`:

  ```sh
  mkdir pre-upgrade putback &&
  docker compose cp app:/backups/. pre-upgrade &&
  cp pre-upgrade/<the file name> putback/afloat.db &&
  cp -R damaged-data/offsite putback/offsite
  ```

## Why the `busybox` container

`docker compose cp` keeps the owner a file has on your machine, and the app, which runs as user 65532, then cannot read or write it. The app's image has no shell to fix that. So these steps use a small throwaway container, pinned by digest, to put files into a volume with the right owner. Copying files **out** with `docker compose cp` is fine.
