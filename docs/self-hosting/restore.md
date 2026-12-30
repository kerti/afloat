# Restoring

### A Backup on a new server

A new server has no Household and no settings, so the app cannot restore into it. The operator command `afloat restore` loads a Backup into it and asks you for a password for each Member, because a Backup has none. It takes a plain Backup (`.json.gz`) or an off-site object (`.age`) as it is, and it **refuses a server that already holds that Household**: use Restore in Settings there. On a server with no Household:

1. Take the release's files and fill in `.env` as in [First run](install.md#first-run) steps 1 and 2, and **set `AFLOAT_FOUNDING_DISABLED=true` before you start**: a restored Household does not close founding by itself, and until it is set anyone who reaches the site can found a second Household. Start the stack ([step 3](install.md#3-start-the-stack)) and do **not** found a Household.
2. Put the file in the `backups` volume, owned by the app's user. An off-site object (its name ends in `.age`) goes in as it was downloaded: `afloat restore` decrypts it itself, into a staging file in the same volume that it removes before it exits. Decrypting it first with `age -d`, as in **Opening an object without Afloat** above, still works, and is the way for a file the app refuses to open because it asks for more memory than the app spends (one made with `age -p`). `docker compose cp` will not do: it keeps the file's owner and permissions from this machine, so a file that only you can read is one the app, which runs as user 65532, cannot read. The app's image has no shell to fix that from inside, so a throwaway [`busybox` container](#putting-files-into-a-volume) does it, from the directory that holds the file:

   ```sh
   BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
   docker run --rm -v afloat-selfhost_backups:/backups -v "$PWD":/in:ro "$BUSYBOX" \
     install -o 65532 -g 65532 -m 600 /in/household.json.gz /backups/household.json.gz
   ```

   For an off-site object, the same with its name: `/in/household.json.gz.age /backups/household.json.gz.age`.

3. Run `afloat restore` in the app container, with the path as the app sees it. It never takes a password as an argument, so it is not left in your shell history or the process list. **On a terminal** it asks for each Member's password twice, without showing it, in the order of their email addresses:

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

   **From a script**, give one password per line on standard input and tell Docker not to open a terminal. The lines are read in the order the command lists the Members, which is **by email address**, and it prints that list to its standard error before it reads, so you can see whose line is whose. Fewer lines than Members, or any line after the last one, is a refusal and nothing is written:

   ```sh
   docker compose exec -T app /afloat restore /backups/household.json.gz < passwords.txt
   ```

   ```text
   afloat restore: one password per line on standard input, for these Members in this order:
     1. alice@example.test
     2. bob@example.test
   ```

   **An off-site object** asks for its passphrase first, once and without showing it, then the Members' passwords as above; from a script the passphrase is the **first line** of standard input, before the Members' lines. A wrong passphrase, a damaged file and a file made with `age -p` are each refused with their own message, and nothing is written:

   ```sh
   docker compose exec app /afloat restore /backups/household.json.gz.age
   ```

   ```text
   Passphrase for the encrypted file: 
   Password for alice@example.test: 
   Repeat the password for alice@example.test: 
   ...
   ```

   ```sh
   docker compose exec -T app /afloat restore /backups/household.json.gz.age < lines.txt
   ```

   ```text
   afloat restore: the passphrase on the first line of standard input, then one password per line, for these Members in this order:
     1. alice@example.test
     2. bob@example.test
   ```

   Delete `passwords.txt` (or `lines.txt`) afterwards: it holds the passwords, and the passphrase, in the clear. When founding is not closed (`AFLOAT_FOUNDING_DISABLED` is not `true`), it ends with one more line on standard error saying a restored Household does not close founding; the line is a reminder and changes nothing.
   **Afloat then tells every Member by mail that their Household was restored**, naming the server's operator at the command line. It needs the mail variables above in the same environment, which `docker compose exec` gives it, and it cannot be turned off for one restore. The Household is loaded whatever happens to the mail, and the exit code is the load's. When someone was not told, one more line on standard error says so and why, for example:

   ```text
   afloat restore: no one was told about this Restore by mail, because mail is off (AFLOAT_SMTP_HOST is not set).
   afloat restore: no one was told about this Restore by mail, because the mail could not be sent (dial).
   afloat restore: 1 of 2 Members could not be told about this Restore by mail (rcpt).
   ```

   A host set without a usable port or sender is reported the same way, naming the variable. There is no retry: tell them yourself. Sending takes 2 minutes at most.

4. Each Member signs in with the password you set. The file you put in the volume is not one of the app's own Backups (the app lists only files named the way it writes them), so it sits there unused; it is a full copy of the Household, so remove it the same way it went in:

   ```sh
   BUSYBOX=busybox:1.37.0@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
   docker run --rm -v afloat-selfhost_backups:/backups "$BUSYBOX" rm /backups/household.json.gz
   # or, for an off-site object: rm /backups/household.json.gz.age
   docker image rm "$BUSYBOX"
   ```

What it does, and what makes it refuse:

- **It loads the Household with the ids the file holds**, its Members, and all its rows, in one step: either all of it is written or none of it. A refusal, a password that breaks the rules, a wrong number of lines or an interrupted prompt writes nothing.
- **The password rules are the same as everywhere else**: at least 10 characters, and not one on the list of commonly breached passwords.
- **It refuses a server that already holds the Household** (even one that was removed), and says to use Restore in Settings instead. It never replaces anything.
- **It refuses an email address that a Member of another Household on this server already has**, and names the address. Nothing is written.
- **It refuses a file whose Household has no live Member**, because nobody could ever sign in to it. Nothing is written.
- **It refuses a file that is not a Backup this version can read**, or whose totals do not match its rows, with the same checks as Restore in Settings.
- **It never changes the database's layout.** Run it against the same release that wrote the Backup, or a newer one; if the database was made by another release it refuses with the same message the app gives at start.

A Member who has no password on the instance is *dormant*, and `afloat reset-password` refuses one, because a reset only replaces a password that exists. That refusal stands after a restore too. `afloat restore` cannot help a dormant Member of a Household the server already holds, because it loads only a Household the server does not hold; it sets a password for every live Member of the Household it loads, so none of them is dormant.

**Put a copy back into a fresh stack.** Start from an empty data volume and put the files in **before the app has ever run on it**: an app that starts on an empty volume creates a database, and the files you bring would have to replace it. A fresh stack on another machine is the same, without the lines from `mkdir replaced` to `docker volume rm`: take the files of the release the copy came from and fill in `.env` first. `COPY` is the full path of the directory that holds the copy; here it is the one from the step above.

**This deletes the database you have now.** `docker volume rm` throws away everything Afloat holds on this stack. Run it only once the copy you are putting back has passed the check above. The `&&` at the end of each line matters: a copy that is not there, or any command that fails, stops everything after it. If it stops after the volume is gone, put the cause right and run what is left, from the line that failed; the copy is untouched. **The block first copies the data you have now to `replaced`,** so putting back the wrong copy can be undone: rename that directory and put it back in the same way. A `replaced` directory that is already there stops the block, so running it twice changes nothing. Keep `replaced` until you have signed in and looked; it is as private as the database.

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

`docker compose create app` makes the container and the new, empty volume without starting anything. The `busybox` line copies the files in and makes them **owned by 65532**, the app's user ([Putting files into a volume](#putting-files-into-a-volume) says why `docker compose cp` will not do). The last command starts the app, then Caddy.

Afterwards the app finds its schema as expected, and signed-in devices stay signed in, because the sessions are in the file. The app logs the same lines as any later start. A `docker compose logs app` that shows no error is not the end of the check: sign in, and look at your Expenses.

If you had set `AFLOAT_FOUNDING_DISABLED=true`, it is still in `.env`, which is what you want for a restored Household. On a new machine, put `AFLOAT_FOUNDING_DISABLED=true` in the new `.env` before the last line starts the app. A restored Household does not close founding by itself: until that is set, anyone who reaches the site can found a second Household.

If the files went in with the wrong owner, the app cannot write its database: see [Troubleshooting](troubleshooting.md#troubleshooting).

**A copy of the database files holds the schema of the version that wrote it.** Put it under a version whose schema differs and Afloat refuses to start, with the same line as in [Read this first](upgrade.md#read-this-first-afloat-is-0x). So below v1.0 a copy is for **rolling back** (putting it back under the version that wrote it), not for carrying data across an upgrade that changes the schema. Nothing in Afloat carries data across one (by hand, for one change: [From `v0.1.0-alpha.5`](upgrade-from-alpha.5.md#from-v010-alpha5)).

### If the database is damaged

A failing disk, or a write cut off by a power loss on a disk that does not keep its promises, can leave `afloat.db` damaged. The app looks for that with SQLite's `quick_check`:

- **At every start, before it copies or migrates anything.** A damaged database is not used: the app exits with code 1 (under `restart: unless-stopped`, a restart loop) and `docker compose logs app` has a `fatal` line saying `the database at /data/afloat.db is damaged, so it is not used`, followed by what SQLite found. `afloat restore` refuses it in the same way.
- **Before it writes a Backup.** While the app runs, damage shows the next time there is a Backup to write: none is written, the log usually has an `ERROR` line with the `household_id` and `database integrity check failed` (damage in some tables shows instead as a failed read with `sqlite_code=11`), and a Member who chose Take a Backup now is told the Backup could not be written. A Household with nothing new is not checked. The Backups already there are kept. Stop the app and follow the steps below.

**Keep the damaged files, then go back to something sound.** There is no repair command. From the directory that holds `.env`:

```sh
mkdir damaged-data &&
docker compose stop app &&
docker compose cp app:/data/. damaged-data
```

If `mkdir` says `damaged-data` exists, it is from an earlier try: move it somewhere safe first, and do not delete it.

`damaged-data` is as private as the database ([A copy of the database files, by hand](backups.md#a-copy-of-the-database-files-by-hand)), and more: it also holds the off-site settings, with their keys and the Backup passphrase in plain text. A `backups-copy` made below holds every Household's Backups and the database copies, password hashes included. Keep both where only you can read them. **Do not delete `damaged-data` until you have signed in and seen that off-site storage works again:** once the data volume is removed below, `damaged-data/offsite` can be the only copy of those settings and that passphrase, and without the passphrase nobody can open the off-site objects locked with it. Both ways below put that directory back. If there is no `damaged-data/offsite`, no Household has set up off-site storage or a Backup passphrase: leave out the lines that copy it. Check the disk before you put a database back on it. Then take one of these two ways:

- **You have a sound copy of the database.** It brings back every Household, passwords included, as it was when the copy was made. A Backup is usually much newer than a copy made before an upgrade, so compare the dates first.
  - [One you made by hand](backups.md#a-copy-of-the-database-files-by-hand): put it back with **Put a copy back into a fresh stack**, above. It has an `offsite` directory of its own, as old as the copy: replace it with `damaged-data/offsite` before you start.
  - A [database copy](upgrade.md#the-database-copy-before-an-upgrade) made before an upgrade: a single `afloat-pre-upgrade-*.sqlite` file on the `backups` volume, not a directory holding `afloat.db`. **Its schema is that of the version after `_from-` in its name**, not the one after `_to-`, so take the newest whose `_from-` version is the one you run or has the same schema. With any other, the app refuses to start with a [schema line](upgrade.md#if-the-app-refuses-to-start). Copy it out, and put it in a directory under the name `afloat.db`, with the off-site settings beside it:

    ```sh
    mkdir pre-upgrade putback &&
    docker compose cp app:/backups/. pre-upgrade &&
    cp pre-upgrade/<the file name> putback/afloat.db &&
    cp -R damaged-data/offsite putback/offsite
    ```

    Then run the commands of **Put a copy back into a fresh stack**, above, with `COPY="$PWD/putback"`.
- **You restore from Backups.** They are on the `backups` volume, which the steps below leave alone, and in off-site storage if a Household set it up. Copy them out to read their names (`mkdir backups-copy && docker compose cp app:/backups/. backups-copy`), and for each Household take the newest `scheduled` or `manual` one. Set `AFLOAT_FOUNDING_DISABLED=true` in `.env`, start on an empty database with the off-site settings put back, and load each with `afloat restore` ([A Backup on a new server](#a-backup-on-a-new-server), step 3):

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

  Every Member gets a new password, and what was entered after that Backup must be entered again. Mail settings are not in a Backup: each Member sets them again. Off-site storage and the Backup passphrase are not in one either, but they come back with `damaged-data/offsite`, because a restored Household keeps its id. Look at them in Settings: if the app says they need attention, that directory was damaged too, and each Household sets them again.

### Putting files into a volume

Every step in this file that puts a file into one of the app's volumes does it with a throwaway `busybox` container, and none with `docker compose cp`:

- **`docker compose cp` keeps the file's owner and permissions from this machine.** The app runs as user 65532, so it cannot read a file that only its owner can read (`afloat restore` says `permission denied`) or write a database copied in that way.
- **The app's image has no shell**, so nothing inside its container can change an owner or delete a file.
- **`busybox` can, and works the same on Linux and macOS.** `docker run --rm` mounts the volume beside the directory that holds your files, copies them in owned by 65532, and removes the container when it exits. It never touches the app's container. The volumes are called `afloat-selfhost_data` and `afloat-selfhost_backups` on every install, because the compose file fixes the project name.
- **It is pinned by digest**, as Caddy is in the compose file, so the image you run is the one this file was tested with. Each procedure ends with `docker image rm "$BUSYBOX"`, so it does not stay on the server, and each block sets `BUSYBOX` itself, so a block run in a new shell still works.

Copying files *out* of a volume (`docker compose cp app:/data/. ...`) is fine as it is: the copy is yours to read.
