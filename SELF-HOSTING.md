# Self-hosting Afloat

Afloat runs as two containers: the Afloat app (one Go binary that serves the API and the web app, and keeps its data in one SQLite file on a Docker volume) and Caddy in front of it for HTTPS. It is meant to be run for one Household (close founding once you have founded it), and it has no telemetry of any kind.

This file is for someone who can run `docker compose` and has not seen the repository. Follow it top to bottom the first time. `example.com` in every command stands for your own `AFLOAT_DOMAIN`.

> **Status: `0.x` pre-release.** Images are published to `ghcr.io/kerti/afloat`. The tag to run is the one set in the `selfhost.env.example` of the release you take the files from. Read [Read this first](#read-this-first-afloat-is-0x) before you put anything into it that you could not enter again.

## Before you start

**The host.** A Linux server with Docker Engine and Docker Compose v2 or newer (the `docker compose` command, not the older `docker-compose`), on `amd64` or `arm64`. The commands in this file were run with Docker Engine 29.8.2 and Docker Compose v5.5.0, and the Backup, restore and upgrade ones again with Docker Engine 29.10.2 and Docker Compose v5.8.1.

**The network.** A domain name you control, to which you can add an `A` record (and an `AAAA` record, if the server has IPv6) pointing at the server. Ports 80/tcp, 443/tcp and 443/udp (HTTP/3) free on the host and reachable from the internet: Caddy needs 80 and 443 to get its certificate. If a reverse proxy you already run holds those ports, Afloat runs behind it instead: read [Behind a reverse proxy you already run](#behind-a-reverse-proxy-you-already-run) before you start anything. You create the DNS record in [First run](#first-run) after the stack is up, not before; the reason is there.

**Memory and disk.** Measured, not promised, on one machine (OrbStack on macOS, `arm64`, a VM of about 7.8 GiB) and once each, so a few MiB either way is noise. The method: bring the stack up with `docker compose up -d --wait`, found a Household through the API, wait 60 seconds, read `docker stats --no-stream`; then send 80 correct sign-ins, 8 at a time, through Caddy, and read it again 30 seconds after the last. The `v0.1.0-alpha.1` column (app, PostgreSQL 19 and Caddy; Docker Engine 29.8.2, Compose v5.5.0) is an earlier measurement, kept for comparison. The other (app and Caddy, with the `/backups` volume; Docker Engine 29.10.2, Compose v5.8.1) is from a test build made just before `v0.1.0`.

| Memory (`docker stats`) | `v0.1.0-alpha.1` (app + PostgreSQL + Caddy) | `v0.1.0` (app + Caddy) |
|---|---|---|
| Idle, app | 68.9 MiB | 35.8 MiB |
| Idle, database server | 35.6 MiB | none |
| Idle, Caddy | 25.1 MiB | 14.4 MiB |
| **Idle, total** | **129.7 MiB** | **50.2 MiB** |
| After the sign-in burst, app | 167.7 MiB | 202.8 MiB |
| After the burst, database server | 51.2 MiB | none |
| After the burst, Caddy | 24.4 MiB | 16.0 MiB |
| **After the burst, total** | **243.3 MiB** | **218.8 MiB** |

| Disk | `v0.1.0-alpha.1` | `v0.1.0` |
|---|---|---|
| The database, one Household just founded (`du -sk`) | 49,040 KiB (the PostgreSQL volume) | 400 KiB (the data volume) |
| The Afloat image | 23.7 MB | 27.8 MB |
| The PostgreSQL image | 306 MB | not pulled |

Figures from a VM on a laptop: a Linux host's will differ, so measure yours with `docker stats --no-stream`.

Hashing passwords holds about 76 MiB at its busiest (it runs at most four hashes at once), and Go's garbage collector can let the process reach well above that before it hands the memory back.

**Off-site storage costs memory while it encrypts or decrypts.** Each upload, connection test, restore from off-site storage, `.age` upload and mailing of a Backup derives one key with scrypt, which holds 128 MiB for a fraction of a second, and the app runs one derivation at a time and frees its memory before the next starts. Measured on the same machine, reading the app container's anonymous memory every 20 ms, from a freshly started container (about 15 to 17 MiB):

| What ran | Peak |
|---|---|
| A Backup taken and uploaded (4 runs) | 143 to 171 MiB |
| One `.age` file uploaded for a restore (2 runs) | 144 MiB |
| Three `.age` uploads at once (1 run) | 145 MiB |
| A restore from off-site storage in Settings (1 run) | 144 MiB |
| `afloat restore` of an `.age` file, in the running app's container (1 run) | 174 MiB |

So leave about 180 MiB for the app's container while these run, more while people are signing in. Caddy needs memory of its own, and the database file grows with every Expense you enter.

**Also needed:** `curl`, a browser, and `sqlite3` on the host (the `sqlite3` package on Debian and Ubuntu): the checks after founding and after publishing the name read a copy of the database with it, and so does proving a copy of the database files whole ([Data and backups](#data-and-backups)). The Afloat image has no shell and no `sqlite3`.

## Read this first: Afloat is 0.x

Below v1.0 an upgrade is not promised to keep your data. Until then a release may change the database schema by editing its one baseline migration in place, and nothing carries the old schema to the new one ([`docs/BOOTSTRAP.md` §7.1](docs/BOOTSTRAP.md#71-migrations-are-edited-in-place-until-v10), [§14.2](docs/BOOTSTRAP.md#142-versions-and-tags)). Upgrading across such a change means **starting the database again**, and what it held is gone (the one change you can carry your data across by hand is in [From `v0.1.0-alpha.5`](#from-v010-alpha5)). Run a `0.x` release only with data you are willing to enter again, and copy the database files before every upgrade ([Data and backups](#data-and-backups)).

Afloat does not let that happen silently. At every boot, after it has migrated, the binary builds the schema it expects and compares it with the database file it opened. If they differ in any way it **refuses to start**: it logs one line and exits before it listens. Docker restarts it and it refuses again, indefinitely. The line, as `docker compose logs app` shows it (the compose file sets `AFLOAT_LOG_FORMAT=json`), for a file in which one column had been added to `households`:

```text
app-1  | {"time":"2026-12-10T17:02:10.095781562Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (changed table households). Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files"}
```

It counts the differences and names the first few as *missing*, *changed* or *unexpected*. An *unexpected* one is something that is in the database and not in the schema Afloat expects, so adding a table or an index of your own to Afloat's database also stops it from starting. For a table named `stray` that someone created:

```text
app-1  | {"time":"2026-12-10T17:02:23.513709694Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (unexpected table stray). Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files"}
```

The last sentence of that line is for developers, and it deletes the database: as an operator you do not do that. [Upgrading](#if-the-app-refuses-to-start) says what you do. There is no setting that skips the check. What the refusal means and what to do about it is in [Upgrading](#upgrading); the mechanism is [ADR-0005](docs/adr/go/0005-boot-time-schema-check.md).

## First run

### 1. Get the files from the release you will run

Take `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` from the **release you will run** (the assets of its page on [github.com/kerti/afloat/releases](https://github.com/kerti/afloat/releases)), never from the `main` branch, which may be ahead of the image.

```sh
mkdir afloat && cd afloat
TAG=v0.1.0-alpha.2   # the release you will run
for f in docker-compose.yml Caddyfile selfhost.env.example; do
  curl -fsSLO "https://github.com/kerti/afloat/releases/download/$TAG/$f"
done
cp selfhost.env.example .env
```

### 2. Fill in `.env`

Two values are required, and the compose file refuses to start without them:

- `AFLOAT_DOMAIN`: the host name Caddy serves and gets a certificate for, for example `example.com`. A bare host name: no `https://`, no path.
- `AFLOAT_TAG`: the release to run. The copy you took from a release already has that release's tag in it; check that it is the tag you took the files from. It is an exact tag. There is no `latest`.

There is no database password: the database is a file the app opens itself.

Check that Compose is satisfied. It prints nothing when it is, and names the variable that is blank when it is not (`error while interpolating ... required variable AFLOAT_TAG is missing a value`):

```sh
docker compose config --quiet
```

### 3. Start the stack

```sh
docker compose up -d
```

Do not create the DNS record yet: step 4 says when, and why.

**Moving a Household here from a database file?** Do not run `docker compose up -d`. The app would create an empty database in its volume, and the file you bring would have to replace it. Go to [Put a copy back into a fresh stack](#data-and-backups) instead: it creates the volume without starting the app, copies the file in, and only then starts the app.

The first run pulls the Afloat image from `ghcr.io` and the Caddy image from its registry, creates the volumes and the network, and starts the services in order: the app (it creates and migrates its database file, checks the schema and listens); Caddy, once the app is healthy. Then look at them:

```sh
docker compose ps --format 'table {{.Service}}\t{{.Status}}'
```

```text
SERVICE   STATUS
app       Up 13 seconds (healthy)
caddy     Up 8 seconds
```

(Plain `docker compose ps` shows more columns. Caddy has no health check, so it says only `Up`.) The app's log of a first start:

```sh
docker compose logs app
```

```text
app-1  | {"time":"2026-12-30T12:18:24.046978746Z","level":"INFO","msg":"trusted proxies","count":2}
app-1  | {"time":"2026-12-30T12:18:24.047022121Z","level":"INFO","msg":"mail","enabled":false}
app-1  | {"time":"2026-12-30T12:18:24.05183578Z","level":"INFO","msg":"no schema yet; no database copy is needed before the first migration"}
app-1  | {"time":"2026-12-30T12:18:24.058808268Z","level":"INFO","msg":"schema matches this version"}
app-1  | {"time":"2026-12-30T12:18:24.07708728Z","level":"INFO","msg":"listening","port":16730,"version":"v0.1.0-test.4"}
```

A later start logs the same lines, without the `no schema yet` one. If the app logs a line with `"level":"ERROR"` and `"msg":"fatal"` instead of `listening`, see [Troubleshooting](#troubleshooting).

**What Caddy does.** Caddy asks a public certificate authority (by default Let's Encrypt, with ZeroSSL as a fallback) for a certificate for `AFLOAT_DOMAIN` as soon as it starts. The authority checks that you control the name by connecting to it from the internet on port 80 or 443, so until the name resolves to this server and those ports reach Caddy, the request fails; Caddy logs the failure and tries again later, and from the first success the site answers over HTTPS. Plain HTTP is redirected to HTTPS. The first start logs the success; later starts reuse the stored certificate and log nothing like it:

```sh
docker compose logs caddy | grep 'certificate obtained successfully'
```

If you would rather not wait for its next attempt after fixing DNS or a firewall, `docker compose restart caddy` makes it ask again at once.

### 4. Found your Household before anyone else can

The stack is reachable the moment it is up, and **until you set `AFLOAT_FOUNDING_DISABLED=true`, anyone who registers founds a Household on it** ([`docs/BOOTSTRAP.md` §12](docs/BOOTSTRAP.md#12-environment-variables)). Caddy answers only for `AFLOAT_DOMAIN`, so while no DNS record names this server, nobody who does not already know the name can reach the app. That is why the stack is started first and the name published last, and then these go quickly, in this order, without stopping in the middle (if the record already exists, you are already exposed: do 2 and 3 now):

1. **Create the DNS record** (`A`, and `AAAA` if you have IPv6) for `AFLOAT_DOMAIN`, pointing at the server. Wait until it answers over HTTPS, which means Caddy has its certificate:

   ```sh
   curl https://example.com/api/health
   ```

   ```text
   {"status":"ok","version":"v0.1.0-alpha.2"}
   ```

   `version` is the tag the image was built from.
2. **Found the Household at once.** Open `https://example.com` in a browser, choose **Create account**, and enter your email and a password of at least 10 characters that is not a common one (your name is optional). Afloat then sets up your Household for you and signs you in: the Household is named `<name>'s Household` (with your name, or the part of your email before the `@` if you left the name blank) and its first Pocket `Cash`. You can rename both in Settings. The form itself only opens a registration that lasts 15 minutes and creates nothing; the **Set up your Household** screen that follows completes it. If that screen shows an error, choose **Try again**; if it is gone or the 15 minutes have passed, choose **Create account** again.
3. **Check that there is exactly one Household.** Before founding the database held nothing, so this must say `1`. The image has no `sqlite3`, so take a copy of the database with the app stopped (the same three commands as in [Data and backups](#data-and-backups)) and open the copy on the host:

   ```sh
   docker compose stop app
   docker compose cp app:/data/. ./afloat-check
   docker compose start app
   sqlite3 afloat-check/afloat.db 'SELECT count(*) FROM households'
   ```

   ```text
   1
   ```

   The site answers `502` for the few seconds the app is stopped. Delete `afloat-check` when you are done: it holds your password hash.

   - `0` means your founding did not finish: the registration was opened but the Household was never created, and the instance is still open to whoever gets there first. Go back to the browser and finish it as in item 2 (**Try again**, or **Create account** again), then run this again.
   - `2` or more means someone else founded a Household first. The instance is theirs and holds nothing of yours: remove everything with `docker compose down -v` and start again from [step 3](#3-start-the-stack). (`-v` also deletes Caddy's certificate, which it fetches again; the certificate authority limits how often it will, so do not do this in a loop.)
4. **Close founding.** In `.env`, change the commented line `# AFLOAT_FOUNDING_DISABLED=false` to `AFLOAT_FOUNDING_DISABLED=true`, and recreate the app (Compose recreates only the app, since only its settings changed):

   ```sh
   docker compose up -d
   curl https://example.com/api/auth/methods
   ```

   ```text
   {"founding_open":false,"google":false,"local":true}
   ```

   Registration now answers `403 FOUNDING_DISABLED`, and the sign-in screen no longer offers **Create account**. It never stops sign-in.
5. **Invite the others.** In Afloat, open Settings > Members, choose **Invite someone**, and type the person's email address. Afloat shows an Invitation link **once**: copy it and send it yourself (Afloat sends no email). It works once and lasts 72 hours; if it expires or is lost, invite again. The person opens it, enters a name and a password, and is signed in. Any Member can invite. Registration and joining count every attempt that reaches the password hashing, successful ones too, under one key per address, so several people joining from the same home connection one after another can meet `429 TOO_MANY_ATTEMPTS` and a wait that starts at 1 second and doubles up to 5 minutes. Their Invitations are not used up: they wait out the `Retry-After` and try again ([Troubleshooting](#troubleshooting)).

### 5. Check that Afloat sees your visitors, not Caddy

Sign-in and registration are rate limited per visitor (see [`429`](#troubleshooting)). For that, Afloat has to learn each visitor's real address from Caddy. If it does not, every visitor looks like Caddy and they all share one limit, and nothing in the logs says so. Check it once:

1. On a device that is **not on the server's own network** (a phone on mobile data, not your Wi-Fi), open `https://example.com` and sign in with a wrong password, once.
2. On the server, show the key that attempt was recorded under. This is the same copy-and-open as in step 4 (`rm -r afloat-check` first if it is still there):

   ```sh
   docker compose stop app
   docker compose cp app:/data/. ./afloat-check
   docker compose start app
   sqlite3 -header -column afloat-check/afloat.db 'SELECT key, failure_count FROM login_attempts ORDER BY key'
   ```

   You must see **that device's public address** in the `ip:` row (for a phone at `203.0.113.7`, `ip:203.0.113.7`; an IPv6 address appears as its /64, `<prefix>/64`). You must **not** see a private `172.` or `192.168.` address.

A private address there means Afloat is not believing Caddy, with one exception: a request from the server itself arrives from the gateway of Docker's `web` network, which is a private address however well Afloat is set up, so testing from the server tells you nothing. This is the stack as shipped, tested from the same machine as the server (`ip:192.168.117.1` is that gateway; the `register-ip:` row is registration's own count):

```text
           key             failure_count
-------------------------  -------------
email:you@example.com                  1
ip:192.168.117.1                       1
register-ip:192.168.117.1              1
```

When the app does not trust Caddy (here, `AFLOAT_TRUSTED_PROXIES` set to a range that does not hold Caddy), the `ip:` row of a new attempt is Caddy's own address, the same for every visitor (`ip:192.168.117.3`, below, beside the gateway row of the earlier attempt):

```text
           key             failure_count
-------------------------  -------------
email:other@example.com                1
email:you@example.com                  1
ip:192.168.117.1                       1
ip:192.168.117.3                       1
register-ip:192.168.117.1              1
```

Caddy's address, and the network's subnet, are:

```sh
docker network inspect afloat-selfhost_web --format '{{range .Containers}}{{.Name}} {{.IPv4Address}}{{"\n"}}{{end}}'
docker network inspect afloat-selfhost_web --format '{{range .IPAM.Config}}{{.Subnet}}{{end}}'
```

```text
afloat-selfhost-app-1 192.168.117.2/24
afloat-selfhost-caddy-1 192.168.117.3/24

192.168.117.0/24
```

If Caddy's address is what you see, the app's trust list (`AFLOAT_TRUSTED_PROXIES`) is not reaching Caddy. The compose file sets it to Docker's default address pools, `172.16.0.0/12` and `192.168.0.0/16`, and that is safe only while four conditions hold ([`docs/BOOTSTRAP.md` §14.5](docs/BOOTSTRAP.md#145-the-operator-stack)). Check them in order:

1. The app's port `16730` is not published (the compose file only `expose`s it). If you added a `ports:` entry for `app`, remove it.
2. Nothing but Caddy joined the `web` network. Anything else on it is a trusted proxy.
3. Your `Caddyfile` sets no `trusted_proxies`, so that Caddy overwrites an incoming `X-Forwarded-For` with the address it saw instead of passing it on.
4. The Docker daemon uses its **default** address pools. If the subnet printed above is outside `172.16.0.0/12` and `192.168.0.0/16` (custom `default-address-pools` in `10.0.0.0/8`, or Podman's `10.89.x`), add your pool to `AFLOAT_TRUSTED_PROXIES` in `docker-compose.yml`, comma-separated, and `docker compose up -d`.

The failure is safe (nobody can forge a key) but silent, which is why this check is here.

## Getting back in

There is no email in this release, so a Member who has lost their password and has no signed-in device cannot reset it from the browser. You reset it on the server, with a command that sets a new password for one Member and changes nothing else. Run it with the stack up, in the app container, giving the address that Member signs in with:

```sh
docker compose exec app /afloat reset-password sari@example.test
```

It asks for the new password twice, and shows nothing as you type:

```text
New password: 
Repeat the new password: 
Password reset. Every session of that account was signed out, and its sign-in backoff cleared; it signs in with the new password.
```

The Member then signs in with the new password. What it did, and what it left alone:

- **The password follows the same rules as everywhere else**: at least 10 characters, and not one on the list of commonly breached passwords. A password that breaks them is refused and nothing changes.
- **It signs that Member out everywhere**, on every device, and nobody else. It does not sign them back in.
- **It clears the wait after wrong passwords** that Member's account had built up, so that their own earlier attempts no longer hold them. It does not clear the wait that is tied to the visitor's own network address, so a person who had been guessing from one place can still wait out the last of it: up to `AFLOAT_LOGIN_MAX_BACKOFF` (5 minutes by default).
- **The password is never part of the command.** The command takes the address and nothing else, so it is not left in your shell history or visible in the process list. To give it from a script instead, pipe the password in as the first line and tell Docker not to open a terminal: `docker compose exec -T app /afloat reset-password sari@example.test < password.txt`. The password is then in that file, so delete it.
- **The app keeps running.** The command writes to the same database file the app has open and waits its turn if the app is writing. If something holds the file for more than a few seconds it gives up and changes nothing, and you run it again. Run it as the image's own user, which `docker compose exec` does by default, and never with `-u root`: files the command creates beside the database (`afloat.db-wal`, `afloat.db-shm`) would then be owned by root, and the app, which is not root, could not write them.

It refuses, exits with status 1 and changes nothing when there is no Member with that address, or the Member was removed, or the account has no password to replace:

```text
afloat reset-password: no active account has that email address. Nothing was changed.
```

A reset only replaces a password that exists: it never gives a password to an account that had none.

The command is not in `v0.1.0-alpha.1` or `v0.1.0-alpha.2`, and on those releases there is no reset. If other Members can still sign in, one of them can invite you again under a different email address (Settings > Members). That creates a new account and leaves the old one as it was. If that was the only Member, the way out is to start the database again ([Upgrading](#upgrading), "start again").

## Configuration

You set these in `.env`, next to `docker-compose.yml`:

| Variable | Required | What it is |
|---|---|---|
| `AFLOAT_DOMAIN` | yes | The host name Caddy serves and gets a certificate for. |
| `AFLOAT_TAG` | yes | The release to run, an exact tag. |
| `AFLOAT_IMAGE` | no | The image to run. Defaults to `ghcr.io/kerti/afloat`. Change it only to pull from a registry of your own. |
| `AFLOAT_SMTP_HOST`, `AFLOAT_SMTP_PORT`, `AFLOAT_SMTP_USERNAME`, `AFLOAT_SMTP_PASSWORD`, `AFLOAT_EMAIL_FROM_ADDRESS` | no | Mail. Off until `AFLOAT_SMTP_HOST` is set, and then the port and the sender are required. See [Mail](#mail). |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB`, `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | no | Mail's two limits. Defaults `20` and `10`. See [Mail](#mail). |
| `AFLOAT_FOUNDING_DISABLED` | no | Defaults to `false`. Set it to `true` once you have founded your Household: registration and founding are then refused (`403 FOUNDING_DISABLED`) and the only way to a new account is an Invitation. It never stops sign-in or joining by an Invitation. |
| `AFLOAT_SCHEDULE_MINUTE` | no | The minute of every hour (UTC) at which the app runs its Backups, uploads and the like. The compose file already passes it with its default, `20`; set it in `.env` to change it. A value that is not a whole number from 0 to 59 refuses boot. If you run several instances on one box, give each its own minute, at least 5 minutes apart, so their passes do not meet in memory. |

The compose file fixes the rest, deliberately:

- **`AFLOAT_COOKIE_SECURE=true`.** The session cookie is `Secure`, so a browser sends it only over HTTPS, which Caddy provides. It is not a choice here.
- **`AFLOAT_TRUSTED_PROXIES=172.16.0.0/12,192.168.0.0/16`.** The ranges Afloat believes a forwarded client address from, so that the rate limit keys on the visitor and not on Caddy. The four conditions that make it safe, and what to do if the daemon uses other address pools, are in [step 5 of First run](#5-check-that-afloat-sees-your-visitors-not-caddy).
- **`AFLOAT_LOG_FORMAT=json`.** One JSON object per line on standard output, read with `docker compose logs`. A request line carries the method, path, status, duration and a request id, and no client address. A Restore or its undo, a Backup download, a change to the Backup passphrase or to off-site storage, Backups by mail being turned on, and a refused current password each add a `security event` line that does hold the client's address (the one the rate limit keys on), with the Household's and the Member's ids, and no name, email address, password, passphrase or key.
- **`PORT=16730`, never published.** Only Caddy, on the `web` network, can reach the app.
- **`AFLOAT_BACKUP_DIR`** (from `v0.1.0`), left at its default, `/backups`: the `backups` volume, owned by the app's user (uid 65532) like `/data`. A directory the app cannot write refuses boot.
- **`stop_grace_period: 30s`.** Shutdown takes up to `AFLOAT_SHUTDOWN_TIMEOUT` (default `10s`) for the requests in flight, then a fixed 10 s for the background jobs. `stop_grace_period` must exceed `AFLOAT_SHUTDOWN_TIMEOUT` + 10 s, with margin, so if you raise the timeout, raise the grace period too.
- **`AFLOAT_DATABASE_PATH`**, left at its default, `/data/afloat.db`. `/data` is the one named volume, `afloat-selfhost_data`; the image makes it owned by the app's user (uid 65532), and a new volume copies that. There is no database server and no database password.
- **Hardening.** The app runs with a read-only root filesystem (`/tmp` is a tmpfs, `/data` the volume), every Linux capability dropped and `no-new-privileges`; Caddy drops every capability except `NET_BIND_SERVICE`. Each service rotates its own log (10 MB, 3 files) and restarts with `unless-stopped`. The app's own image has no shell.
- **HSTS** is set by Caddy (`Strict-Transport-Security: max-age=31536000`), without `includeSubDomains` or `preload`, because the domain may serve other things Afloat knows nothing about.

Every other backend variable, with its default, is in [`docs/BOOTSTRAP.md` §12](docs/BOOTSTRAP.md#12-environment-variables); this stack leaves them all at their defaults. To change one, add it under `app` > `environment` in `docker-compose.yml`, and carry that edit to the file of every release you upgrade to.

## Mail

Afloat sends mail only if you give it an SMTP relay. **With `AFLOAT_SMTP_HOST` unset, mail is off**: the app starts, sends nothing, and shows no mail option anywhere. There is no mail the app needs to work.

To turn it on, set these in `.env` (the compose file passes them to the app):

| Variable | |
|---|---|
| `AFLOAT_SMTP_HOST` | The relay's host name. Setting it is what turns mail on. |
| `AFLOAT_SMTP_PORT` | Required once the host is set: a whole number from 1 to 65535, for example `587`. |
| `AFLOAT_EMAIL_FROM_ADDRESS` | Required once the host is set: the address mail comes from, `afloat@example.com` or `Afloat <afloat@example.com>`. |
| `AFLOAT_SMTP_USERNAME`, `AFLOAT_SMTP_PASSWORD` | Optional. With a username the app signs in to the relay (AUTH PLAIN); without one it does not try. |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB` | Defaults to `20`. The largest attachment a mail may carry, in megabytes of 1,048,576 bytes. |
| `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | Defaults to `10`. The least time, in whole minutes, since a Backup was last mailed to a Member before **Send a Backup now** mails them again. A scheduled mail counts too. |

**`AFLOAT_MAIL_SEND_NOW_GAP_MINUTES=0` turns the limit off.** Any Member who has the password can then send as often as they ask, through your relay, to any address they have typed as theirs. Leave it at `10` unless you want that.

The app starts the connection in the clear and switches to TLS (STARTTLS) whenever the relay offers it, checking the relay's certificate; if the relay offers TLS and the handshake fails, the mail is not sent, and the app never falls back to clear text. With a username set, a relay that does not offer TLS is refused: the password is never sent in clear text (except to `localhost`), and the send fails with the code `auth`. Only a relay with no username, such as Mailpit in development, is used in the clear. Use a relay that offers STARTTLS, usually on port 587 (or 25), and a password that is only good for sending. **Port 465 (TLS from the first byte) is not supported**: a relay on it waits for a TLS handshake that never comes, and the send fails with `timeout`.

**A host without a usable port or sender stops the app starting.** It logs one `fatal` line naming the variable (`AFLOAT_SMTP_PORT` or `AFLOAT_EMAIL_FROM_ADDRESS`) and exits; so does a limit that is not a whole number (`AFLOAT_MAIL_MAX_ATTACHMENT_MB` of 0 or less, a negative or non-numeric `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES`), whether or not mail is on. `afloat reset-password` and `afloat restore` do not stop for it; `afloat restore` says so if it then cannot tell the Members (see [A Backup on a new server](#a-backup-on-a-new-server)).

**What the app logs about mail.** At boot, one line: `"msg":"mail","enabled":true` or `false`, and nothing about the host, the user, the sender or the password. A mail that fails to send is logged by a short code (`dial`, `timeout`, `starttls`, `auth`, `rcpt` and so on), never by the relay's own words, the recipient or a secret, and a failed mail never fails what the person was doing, except **Send a Backup now**, which says that it failed. There is no queue: a scheduled Backup by mail that did not go leaves the Member due, and each hourly pass tries again until one goes; a Member sees their last failure in Settings. The relay's own log is where the reason is.

### Alerts

With mail on, Afloat also sends short mails about the Backups themselves, to the account email of the Members of the Household concerned, in each one's language and time zone. They carry no attachment, no link and nothing about spending.

- **A Restore was done, or undone.** Every Member gets it, whatever their settings: it is how the others learn that the data was replaced. It says who did it, when, and which Backup was used.
- **Off-site storage has been failing for 24 hours**, and a second mail when it works again. Once for each run of failures, to the Members who left **Backup alerts** on (they are on until a Member turns them off). The server keeps when the failures began in `<data>/offsite/streak.json`, so a restart does not send the mail twice. If that file is damaged the app starts as usual, logs a warning and counts again from the next failure, which can cost one extra mail or one missing "it works again".

Alerts are sent once and are not queued. A failed one is logged by a short code; the off-site pair is tried again at a later hourly run while no Member's mail has gone, and a Restore one is not. Mail that is off sends nothing.

### Backups by mail

A Member can have the newest Backup mailed to their own address, daily or weekly (only when it has changed), or send one at once with **Send a Backup now**. It needs a Backup passphrase, and the Backup is **always encrypted** with it before it leaves the server: the attached file is named like an off-site object and ends in `.age`, and the passphrase is never in the mail.

- **Opening it.** **Restore from a file** on the Backups page takes the `.age` file and asks for the passphrase. Outside Afloat, on any machine with the `age` tool, `age -d -o household.json.gz <the file>` and the passphrase give a plain Backup.
- **A mailed copy is more exposed than one in off-site storage.** It stays in your relay's and the mailbox provider's storage for as long as they keep it, anyone who gets into that mailbox can take it away and try passphrases against it for as long as they like, and Afloat cannot delete it. **The passphrase is the whole defence**: 12 characters is the least the app accepts, so use a long, random one. A Member can have the relay send to any address they have typed as their own, so think about who your Members are before you turn mail on.
- **Size.** A Backup whose encrypted file is over `AFLOAT_MAIL_MAX_ATTACHMENT_MB` is not attached; the mail says so and gives its size. An attached file is about a third larger on the wire than on disk. **Set the limit under your relay's own**, allowing for that third: a relay that refuses the message makes it a failed send, not this notice. A send is given up when nothing has moved for 30 seconds, and after 5 minutes in all, so a large file on a slow uplink has up to 5 minutes; lower the limit if large sends still fail with `timeout`.
- **A slow relay can repeat a mail.** A relay that takes more than 30 seconds to answer after the whole message has gone to it (one that scans attachments, say) can deliver a mail Afloat counts as failed, so the same Backup may arrive again each hour.
- **Behind a reverse proxy.** **Send a Backup now** can take up to about five and a half minutes on a slow uplink, so a proxy with a shorter read timeout loses the answer although the mail still goes.

## Behind a reverse proxy you already run

If the host already runs a reverse proxy that holds ports 80 and 443 (Caddy, nginx, Traefik), do not start Afloat's own Caddy. Start the app only, and let your proxy forward to the app over a Docker network they share.

1. Take the files and fill in `.env` as in [First run](#first-run) steps 1 and 2. `AFLOAT_DOMAIN` is still required, because the compose file refuses to parse without it, but only the Caddy you are not starting reads it.
2. Next to `docker-compose.yml`, add a `docker-compose.override.yml` that also puts the app on your proxy's network. Compose reads this file on its own. Here the network is called `proxy`; use your own network's name:

   ```yaml
   services:
     app:
       networks:
         - web
         - proxy

   networks:
     proxy:
       external: true
   ```

   The app still publishes no port on the host.
3. Start the app by name, **every time**, now and after every upgrade:

   ```sh
   docker compose up -d app
   ```

   A plain `docker compose up -d` also starts Afloat's Caddy, which then fights your proxy for ports 80 and 443.

   ```text
   SERVICE   STATUS
   app       Up 12 seconds (healthy)
   ```
4. Point your proxy at `afloat-selfhost-app-1:16730`, the app's container name and port. Your proxy must terminate HTTPS, because the session cookie is `Secure`. It must also **set** `X-Forwarded-For` to the address it saw, not pass on one it received: that is condition 3 below, applied to your proxy. Caddy's `reverse_proxy` does this by default. For any other proxy, check its documentation.

   A Restore of a very large Household can take more than a minute. Once it is confirmed with the password it runs to the end whatever the proxy does: a proxy that gives up first loses only the answer. The person is then told that the outcome is not known, even when the Restore goes through, and has to look for themselves, so give the proxy a read timeout of at least 6 minutes. **Take a Backup now** may wait up to 15 minutes for its Backup. A proxy that gives up sooner loses only the answer: the Backup is still written, and pressing again is safe.
5. Found your Household ([First run](#first-run) step 4), then run the check in step 5.

**What the trust list means on a shared network.** `AFLOAT_TRUSTED_PROXIES` trusts every address in `172.16.0.0/12` and `192.168.0.0/16`. Your proxy's network almost certainly falls inside those ranges, so the app believes `X-Forwarded-For` from **every** container on that network, not just your proxy. Condition 2 of [step 5](#5-check-that-afloat-sees-your-visitors-not-caddy) no longer holds. Any of those containers could then send requests under a forged visitor address and dodge the sign-in rate limit. That is acceptable if you trust everything on that network. If you do not, give your proxy a fixed address on the network and set `AFLOAT_TRUSTED_PROXIES` in `docker-compose.yml` to that address alone, carrying the edit to every release you upgrade to.

## Data and backups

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
- **A database copy** is a copy of the **whole** database file, every Household and everyone's sign-in state, which the app makes by itself just before an upgrade so that you can run the previous version again. It is yours, the operator's: it is never shown in Settings and never uploaded, and it is not a Backup and cannot be restored as one: [The database copy before an upgrade](#the-database-copy-before-an-upgrade).
- **A copy of the database files**, which you make by hand with the app stopped: [A copy of the database files, by hand](#a-copy-of-the-database-files-by-hand). It holds what the database copy holds, and it is the one way to move a **whole instance**, passwords and sign-ins included, which a Backup cannot do.

### Backups

**What the app does on its own.** There is nothing to switch on. At minute 20 of every hour (UTC; `AFLOAT_SCHEDULE_MINUTE`) it looks at each Household, and it does not do so at boot, so the first look after a start is at most an hour away. If a Household has changed since its newest Backup, and its newest *scheduled* Backup is at least 24 hours less 5 minutes old (or there is none), it writes a new one into `/backups`. For each Household it keeps the newest 7 scheduled Backups, the newest 3 that a Member took by hand and the newest 3 written just before a restore, three separate allowances, and removes older ones (it can keep one more of the last kind for a while, the one the latest restore can be undone to). If the server's clock was ahead for a while, the Backups dated in the future are counted separately, so they push out none of the others until those dates have passed. Names are stamped in UTC. A Backup from an older `0.x` release is refused as unreadable if the format has changed since: below v1.0 the format is edited in place with the schema, and [Read this first](#read-this-first-afloat-is-0x) applies to a Backup as it does to the database. Before it writes one, on schedule or because a Member asked, it checks the database, and **it writes no Backup from a damaged one** ([If the database is damaged](#if-the-database-is-damaged)).

**What a Member can do,** any Member of the Household, in Settings:

- **Take a Backup now.** It is kept like a scheduled one (the newest 3), and it is uploaded to off-site storage at once when the Household has set that up (the page then shows that an upload is waiting, and what the run found when it ends). It does not restart the 24 hours. If nothing has changed since the newest Backup, it writes no new file and says so.
- **Download** one, **upload** one and **restore** one, from an upload (a plain Backup, or an off-site object ending in `.age`, with its passphrase typed in the same form), from the list (a Backup the app wrote, the one written before an earlier restore included) or from off-site storage. A download and a restore ask for the Member's password. Before a restore runs it shows the Backup's date and, for each kind of row, how many would go and how many would come back; then it writes a Backup of the state it is about to replace (kept, on this server only), so a mistaken restore is undone with **Undo last Restore**, offered to every Member while nothing has changed since, or later by restoring that Backup from the list. **A restore signs out everyone else in the Household, and the other devices of the Member who restores**, who stays signed in on the one they used. Once confirmed it runs to the end, even if the page is closed or the connection drops. A restore changes only the Household of the Member who asks. It refuses a Backup of another Household, and one that holds a Member this instance has never had (`afloat restore`, below, is for that). It also refuses one that leaves out the Member restoring it, who joined after it was taken: a Member who was there then can restore it.
- **See where each Backup lives**, "on this server" or "off-site too", and one plain line, "Last Backup", with the time. The app does not remind anyone and has no alarm. The one thing about Backups on `/api/health` is `offsite: needs_attention`, for the whole instance, when the off-site settings file cannot be used ([Checking what runs](#checking-what-runs)): no Household is named and no Backup time is shown.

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

### A Backup on a new server

A new server has no Household and no settings, so the app cannot restore into it. The operator command `afloat restore` loads a Backup into it and asks you for a password for each Member, because a Backup has none. It takes a plain Backup (`.json.gz`) or an off-site object (`.age`) as it is, and it **refuses a server that already holds that Household**: use Restore in Settings there. On a server with no Household:

1. Take the release's files and fill in `.env` as in [First run](#first-run) steps 1 and 2, and **set `AFLOAT_FOUNDING_DISABLED=true` before you start**: a restored Household does not close founding by itself, and until it is set anyone who reaches the site can found a second Household. Start the stack ([step 3](#3-start-the-stack)) and do **not** found a Household.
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

### The database copy before an upgrade

When the app starts on a version different from the one it last recorded in the `backups` volume, and the database already has data in it, it first writes `VACUUM INTO` a copy of the whole database into `/backups`: a consistent copy of a live database, made without stopping the app. The copy is named for the two versions and the moment it was made, in UTC: `afloat-pre-upgrade-<YYYYMMDD>-<HHMMSS>_from-<old version>_to-<new version>.sqlite`. The newest 3 are kept, in a count of their own that no Backup is part of. If the server's clock was ahead for a while, the copies dated in the future are counted separately, so they push out none of the others until those dates have passed. A first run on an empty database makes none, and a database that has data and no record of a version (the first upgrade onto a version that keeps this record) is copied as `from-unknown`.

The app records what it did in one small file in the same directory, `afloat-boot-version`. Leave it alone: it is what stops a version that fails to start, and is restarted again and again, from writing a copy every time and pushing the one taken before the first attempt out of the newest 3. It holds the version the app last started on, the version it last made a copy for, and a checksum of the database file as that copy was made. The app copies again, on a version it has already copied for, only when a migration is waiting and the database file is not the one it copied: a file you put back by hand.

**If the copy cannot be written, the app refuses to migrate** rather than upgrade with no way back. It stops with a message that names the directory and the error, and exits with a non-zero code; no data in the database has changed, and the previous tag still runs against it. Make `/backups` writable and give it room, and start the app again.

What the refusal looks like (captured 19 Dec 2026 on two test builds of `v0.1.0`, `v0.1.0-test.1` and `v0.1.0-test.2`, with a `/backups` too small for the copy; `docker compose logs app` prints the same line after `app-1  | `):

```text
{"time":"2026-12-19T10:47:28.540447178Z","level":"ERROR","msg":"fatal","err":"refusing to migrate: the database copy before the upgrade could not be written to /backups: copy the database: database or disk is full (13). No data in the database has changed, and the previous version still runs against it. Make the directory writable and give it room, then start again (SELF-HOSTING.md, The database copy before an upgrade)"}
```

The app exits with code 1, and `docker compose ps -a` shows it `Restarting (1)` while the restart policy tries again; each try refuses the same way and copies nothing. A `/backups` that is read-only or not owned by uid 65532 is refused even earlier, before the database is opened, with the `AFLOAT_BACKUP_DIR` message in [Troubleshooting](#troubleshooting).

These copies are not Backups: they are never listed in Settings or uploaded, and Restore does not read them. They hold every Household and every sign-in, so [keep them as private as the database](#a-copy-of-the-database-files-by-hand).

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

**You never have to delete `afloat-boot-version`.** Going back is just another change of version: the old tag finds that the app last started on the newer one, makes a copy of the file you put back (`_from-<new>_to-<old>`: harmless, and the newest 3 still hold the one you came back from), and records that it started. The copy you put back stays in the newest 3 until three more version changes have pushed it out, so copy it somewhere of your own as well if you want to keep it longer ([A copy of the database files, by hand](#a-copy-of-the-database-files-by-hand)).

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

### A copy of the database files, by hand

**This is the one you make yourself, with the app stopped** ([`docs/adr/go/0006`](docs/adr/go/0006-sqlite-replaces-postgres.md), R4). It is the only backup there is on `v0.1.0-alpha.5` and earlier. Three things to know before you rely on it:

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

Then open the copy with the four plain statements below. **You need `ok`, nothing printed by the second, and `1` twice** (one Household, one Member, for a stack where you are the only one; more if you have invited others). Do not trust the copy until you have seen it (the app [checks the database it runs on](#if-the-database-is-damaged), but it never sees your copy):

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

If the files went in with the wrong owner, the app cannot write its database: see [Troubleshooting](#troubleshooting).

**A copy of the database files holds the schema of the version that wrote it.** Put it under a version whose schema differs and Afloat refuses to start, with the same line as in [Read this first](#read-this-first-afloat-is-0x). So below v1.0 a copy is for **rolling back** (putting it back under the version that wrote it), not for carrying data across an upgrade that changes the schema. Nothing in Afloat carries data across one (by hand, for one change: [From `v0.1.0-alpha.5`](#from-v010-alpha5)).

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

`damaged-data` is as private as the database ([A copy of the database files, by hand](#a-copy-of-the-database-files-by-hand)), and more: it also holds the off-site settings, with their keys and the Backup passphrase in plain text. A `backups-copy` made below holds every Household's Backups and the database copies, password hashes included. Keep both where only you can read them. **Do not delete `damaged-data` until you have signed in and seen that off-site storage works again:** once the data volume is removed below, `damaged-data/offsite` can be the only copy of those settings and that passphrase, and without the passphrase nobody can open the off-site objects locked with it. Both ways below put that directory back. If there is no `damaged-data/offsite`, no Household has set up off-site storage or a Backup passphrase: leave out the lines that copy it. Check the disk before you put a database back on it. Then take one of these two ways:

- **You have a sound copy of the database.** It brings back every Household, passwords included, as it was when the copy was made. A Backup is usually much newer than a copy made before an upgrade, so compare the dates first.
  - [One you made by hand](#a-copy-of-the-database-files-by-hand): put it back with **Put a copy back into a fresh stack**, above. It has an `offsite` directory of its own, as old as the copy: replace it with `damaged-data/offsite` before you start.
  - A [database copy](#the-database-copy-before-an-upgrade) made before an upgrade: a single `afloat-pre-upgrade-*.sqlite` file on the `backups` volume, not a directory holding `afloat.db`. **Its schema is that of the version after `_from-` in its name**, not the one after `_to-`, so take the newest whose `_from-` version is the one you run or has the same schema. With any other, the app refuses to start with a [schema line](#if-the-app-refuses-to-start). Copy it out, and put it in a directory under the name `afloat.db`, with the off-site settings beside it:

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

## Upgrading

Below v1.0 an upgrade is a gamble you can lose cheaply if you prepare for it.

**From `v0.1.0-alpha.1` there is no upgrade: it is a new install.** That alpha stored its data in PostgreSQL, and this release does not read it. There is no path from the one to the other in this repository, and below v1.0 nothing promises one ([`docs/BOOTSTRAP.md` §14.2](docs/BOOTSTRAP.md#142-versions-and-tags)). Install this release in a new directory, with its own `.env`, as in [First run](#first-run), and found your Household again; this stack has no PostgreSQL service. The two stacks share the project name `afloat-selfhost`, so take the old one down first (`docker compose down` in its directory, which keeps its volume; `down -v` deletes it, so only once you no longer want what it held).

**Settings renamed after `v0.1.0-alpha.5`.** Every setting now starts with `AFLOAT_` except `PORT` (`FOUNDING_DISABLED` is `AFLOAT_FOUNDING_DISABLED`, `TRUSTED_PROXIES` is `AFLOAT_TRUSTED_PROXIES`, and so on; [Configuration](#configuration) lists them). Rename any you set in `.env` when you carry it across in step 3. An old name is refused, not ignored: `docker compose` refuses `FOUNDING_DISABLED`, and the app refuses to start with any other, naming the new one. The refusals go at v1.0.

From a release that is already SQLite, do it in this order. From `v0.1.0-alpha.5` step 5 ends in a refusal and [one more step](#from-v010-alpha5) follows.

1. **Read the release notes** of the tag you are going to. They list the merged pull requests; look for one that changes the database schema (the baseline migration, `00001_baseline.sql`). Nothing guarantees the notes call it out. The refusal below is the guarantee.
2. **Copy the database files and check the copy** ([Data and backups](#data-and-backups); you need the four answers) and keep it (from `v0.1.0` the app also writes a [database copy](#the-database-copy-before-an-upgrade) itself before it migrates, which does not replace your own), and keep the previous release's files (a directory per release works: the project name is fixed in the compose file, so the volumes are shared).
3. **Take the new release's files.** Download its `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` as in [First run](#1-get-the-files-from-the-release-you-will-run), not just a new tag: the files travel with the release. Compare them with yours and carry your `.env` values across; do not overwrite your `.env` with the template.
4. **Set `AFLOAT_TAG`** in `.env` to the new tag.
5. **Pull and start:**

   ```sh
   docker compose pull
   docker compose up -d
   ```

   Compose recreates the containers whose image or settings changed (normally only the app) and leaves the others running; the volume, and so the database, is kept. The app applies its migrations on boot, then checks the schema. **If the new `Caddyfile` differs from yours, also run `docker compose restart caddy`.** The `Caddyfile` is a file mounted into the Caddy container, not part of the configuration Compose compares, so `docker compose up -d` leaves Caddy running on the old one; a restart makes it read the new file.
6. **Check it took:** `curl https://example.com/api/health` reports the new `version`, and `docker compose logs app` ends with `schema matches this version` and `listening`.

**Upgrading to the first release after `v0.1.0-alpha.2`: the app's port moved.** The app listens on `16730`, not `16703` ([ADR-052](https://github.com/kerti/uruni/blob/main/docs/ADR/052-one-port-grid-across-sibling-projects.md), #280). With the `Caddyfile` and `docker-compose.yml` taken from the new release (step 3), there is nothing more to do. With your own `Caddyfile` or proxy still pointing at `app:16703` (or `afloat-selfhost-app-1:16703`), the site answers `502` while the app itself is healthy, until you point it at `16730`. If you cannot change the proxy's target, change the existing `PORT: "16730"` line in `docker-compose.yml`'s `app` environment to `"16703"` (and its `expose` entry to match) and the app stays where it was; the healthcheck follows `PORT`. Each release ships its own `docker-compose.yml`, so carry that edit to every release you upgrade to, or move the proxy when you can.

### From `v0.1.0-alpha.5`

`v0.1.0` adds one table, `mail_settings`, to the schema, and nothing carries an `alpha.5` database to it, so steps 1 to 5 end in the refusal (first the app writes a [database copy](#the-database-copy-before-an-upgrade) named `from-unknown`):

```text
app-1  | {"time":"2026-12-30T12:40:27.477240382Z","level":"INFO","msg":"database copy written before the upgrade","file":"afloat-pre-upgrade-20261230-124027_from-unknown_to-v0.1.0-test.4.sqlite","dir":"/backups","from":"unknown","to":"v0.1.0-test.4"}
app-1  | {"time":"2026-12-30T12:40:27.479423466Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (missing table mail_settings). Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files"}
```

You can add the table yourself, to a copy. This was rehearsed on 30 Dec 2026 from the published `v0.1.0-alpha.5` image, with two Members: every row and figure was the same afterwards, and both signed in with their old passwords. It was not rehearsed from an earlier release.

You need the new release's files and `.env` in place (steps 3 and 4), the old settings renamed, and `sqlite3` 3.37 or newer on the server (`sqlite3 --version`). Run the three blocks below **one at a time**, from the directory that holds the new files, and look at what each prints before you go on. In each, a command that fails stops the rest. The first two leave the database volume as it is; only the third deletes it.

**1. Copy the database out, and check the copy.**

```sh
mkdir old-data &&
docker compose stop app &&
docker compose cp app:/data/. old-data &&
sqlite3 old-data/afloat.db 'PRAGMA integrity_check; PRAGMA foreign_key_check; SELECT count(*) FROM households; SELECT count(*) FROM users;'
```

You need `ok`, then your number of Households and of Members, and nothing else. If you see anything else, stop here. If `mkdir` says `old-data` exists, it is from an earlier try and may be your only good copy: do not delete it, move it somewhere safe first.

**2. Add the table to a second copy.**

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

**3. Put that copy in place. This deletes the database volume.** Go on only if both checks above were right.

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

**To go back to `alpha.5`,** go to the directory with the `alpha.5` files and its own `.env`, with the old setting names: `alpha.5` does not know `AFLOAT_FOUNDING_DISABLED`, so with the new `.env` it would open founding. Put the full path of `old-data` in the first line. **This deletes the database volume,** and what was entered on the new version with it, a Backup passphrase included. A copy of it stays in `replaced`:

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

If you had set `AFLOAT_FOUNDING_DISABLED=true`, set it back to `false` in `.env` now: the new, empty database has no Household, and with founding closed nobody can create one. Then `docker compose up -d`, and found your Household again as in [First run](#4-found-your-household-before-anyone-else-can), including closing founding afterwards. Everything the old database held is gone, and a copy of it cannot be loaded into the new schema (for `alpha.5`, take [the step that keeps it](#from-v010-alpha5) instead).

If the refusal names an *unexpected* table or index you added yourself, the app has no statement for you to run: the image has no `sqlite3`. Copy the database files, remove the object from the copy with `sqlite3`, and put that copy back ([Put a copy back into a fresh stack](#data-and-backups)); or start again.

## Rolling back

Afloat never runs a migration backwards. Rolling back means going back to what you had before the upgrade, which is two things:

1. **The old tag and the old files.** Put the previous release's `docker-compose.yml`, `Caddyfile` and `.env` (with its `AFLOAT_TAG`) back.
2. **The copy of the database files you took before the upgrade**, if the new version ran against your database (it started, and someone used it): a version that wrote to the database may have left it in a shape the old one does not read. Run the four statements from [Data and backups](#data-and-backups) on that copy again (you need the same four answers), then put it back with the commands of [Put a copy back into a fresh stack](#a-copy-of-the-database-files-by-hand). **This deletes the database you have now.** The `offsite` directory in that copy is as old as the copy: if a Household set or changed its off-site storage or Backup passphrase since, copy the current one out first, as below, and put it in the copy's place.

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

Then put the old release's files back, with `AFLOAT_TAG=v0.1.0-test.3` in `.env`, and run the commands of [Put a copy back into a fresh stack](#a-copy-of-the-database-files-by-hand) with `COPY` set to the full path of `putback`. The old tag starts healthy, writes the one harmless copy shown in [The database copy before an upgrade](#the-database-copy-before-an-upgrade), and records `booted=v0.1.0-test.3`. `afloat-boot-version` was not touched by hand. Keep `leaving` until you have signed in and seen that off-site storage works; it is as private as the database, and holds the off-site keys and the passphrase in plain text.

If the new version only ever refused to start, then while the baseline is the only migration nothing was written and the old tag alone is enough; when you are not sure, put the copy back. Either way, anything entered on the new version is lost and must be entered again.

## Checking what runs

```sh
docker compose ps
docker compose logs --tail 20 app
curl https://example.com/api/health
```

`/api/health` is unauthenticated, so the last one works from anywhere and needs no shell on the server. Its `version` is the release tag the image was built from. The examples from here on were captured on `v0.1.0-alpha.1`, the release published when this guide was written: use your own tag.

**For a monitor:** `status` says whether the app can serve (`503` and `degraded` when it cannot reach its database). The answer also carries `"offsite":"needs_attention"` while the [off-site settings](#off-site-storage) file is there, or cannot be checked, and cannot be used, which turns off-site storage and Backups by mail off for every Household until you fix it (the Backup passphrase lives in the same file). The reason is in `docker compose logs app`, in the line `backup: off-site is off, the settings file needs attention`. It changes neither `status` nor the HTTP status, so alert on the field itself, after two probes in a row that carry it: editing the file by hand can show it for a moment. A change of the file can take a few seconds to show. It is absent when the file is good or there is none. It does not report a failing upload.

**The image digest** is what the tag pointed at when you pulled it. The release page's *Image* block lists the digest of the tag; this prints yours, and they must match:

```sh
docker image inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1 --format '{{json .RepoDigests}}'
```

```text
["ghcr.io/kerti/afloat@sha256:41420151d43e36b517be675dbdaa1a37f207ecd25952c9b7aaa361dd7f9d1270"]
```

**What the image is made of.** The tag is an index of two platform images, and the image carries build provenance and a software bill of materials:

```sh
docker buildx imagetools inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1
```

```text
Name:      ghcr.io/kerti/afloat:v0.1.0-alpha.1
MediaType: application/vnd.oci.image.index.v1+json
Digest:    sha256:41420151d43e36b517be675dbdaa1a37f207ecd25952c9b7aaa361dd7f9d1270

Manifests:
  Name:        ghcr.io/kerti/afloat:v0.1.0-alpha.1@sha256:73f36b5a79dc7a75ea3a4247a714c34a483fa0452c3779e9182408e8258dd17c
  MediaType:   application/vnd.oci.image.manifest.v1+json
  Platform:    linux/amd64

  Name:        ghcr.io/kerti/afloat:v0.1.0-alpha.1@sha256:e42776ff2bc9f852200af81cec6e5890d79380d519c717c44198ccb9418ece4a
  MediaType:   application/vnd.oci.image.manifest.v1+json
  Platform:    linux/arm64
```

(The real output goes on with two more entries, `Platform: unknown/unknown` with `vnd.docker.reference.type: attestation-manifest`: those are the provenance and the bill of materials, one pair per platform.) Print them with:

```sh
docker buildx imagetools inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1 --format '{{ json .SBOM }}'
docker buildx imagetools inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1 --format '{{ json .Provenance }}'
```

The first is an SPDX 2.3 document listing the Go modules compiled into the binary and the few operating-system packages of the base image; the second is the build's provenance (the Dockerfile and how it was run).

### Verifying an image

Every release image is built by this repository's release workflow from the tagged commit, and carries a signed attestation that says so. Before you run a tag, you can check it with the [GitHub CLI](https://cli.github.com), signed in (`gh auth login`; without it the command stops with `To get started with GitHub CLI, please run:  gh auth login`):

```sh
gh attestation verify oci://ghcr.io/kerti/afloat:v0.1.0-alpha.1 --repo kerti/afloat
```

```text
Loaded digest sha256:41420151d43e36b517be675dbdaa1a37f207ecd25952c9b7aaa361dd7f9d1270 for oci://ghcr.io/kerti/afloat:v0.1.0-alpha.1
Loaded 1 attestation from GitHub API

The following policy criteria will be enforced:
- Predicate type must match:................ https://slsa.dev/provenance/v1
- Source Repository Owner URI must match:... https://github.com/kerti
- Source Repository URI must match:......... https://github.com/kerti/afloat
- Subject Alternative Name must match regex: (?i)^https://github\.com/kerti/afloat/
- OIDC Issuer must match:................... https://token.actions.githubusercontent.com

✓ Verification succeeded!

The following 1 attestation matched the policy criteria

- Attestation #1
  - Build repo:..... kerti/afloat
  - Build workflow:. .github/workflows/release.yml@refs/tags/v0.1.0-alpha.1
  - Signer repo:.... kerti/afloat
  - Signer workflow: .github/workflows/release.yml@refs/tags/v0.1.0-alpha.1
```

**What a pass proves:** the image's digest (the first line of the output) has a signed attestation made by a workflow of `kerti/afloat` on GitHub's own runners, and the *Signer workflow* line says which one and for which tag: `release.yml`, for the tag you asked about. An image pushed by hand has no such attestation. To make the command itself insist on that workflow, add `--signer-workflow kerti/afloat/.github/workflows/release.yml`; the output is the same. The commit the image was built from is in the attestation:

```sh
gh attestation verify oci://ghcr.io/kerti/afloat:v0.1.0-alpha.1 --repo kerti/afloat --format json \
  | jq -r '.[0].verificationResult.signature.certificate.sourceRepositoryDigest'
```

```text
6d72873d23cc13ed36237f40e241284f41e43d00
```

and the tag, which is annotated, names the same commit:

```sh
git ls-remote https://github.com/kerti/afloat 'refs/tags/v0.1.0-alpha.1*'
```

```text
471e3fd7d07e86fac0bade33bceba07786934aaa	refs/tags/v0.1.0-alpha.1
6d72873d23cc13ed36237f40e241284f41e43d00	refs/tags/v0.1.0-alpha.1^{}
```

**What it does not prove:** that the source is free of defects, or that anyone reviewed it; it says where the image came from, not that the code is good. It covers the Afloat image only: the Caddy image is pinned by digest in the compose file, which fixes which bytes you get but is not an attestation about who made them. And it says nothing about the three files, which you take from the release page.

A failed check means the image did not come from this repository's release workflow, and you should not run it. The command exits with status 1. Pointed at an image that is not Afloat's, for example `oci://caddy:2.11.9`, it ends:

```text
Error: HTTP 404: Not Found (https://api.github.com/repos/kerti/afloat/attestations/sha256:4851e54a46b206517c574821bb5cc67f170d2156041e9fbc4c9193b45e84a75b?per_page=30&predicate_type=https%3A%2F%2Fslsa.dev%2Fprovenance%2Fv1)
```

There is no signature to check with any other tool: this attestation is the only one.

## Troubleshooting

**Caddy has no certificate** (the browser warns, or `curl https://example.com/api/health` says the certificate is wrong; `docker compose logs caddy` shows `error` lines from the certificate request instead of `certificate obtained successfully`). Check, in order:

- DNS: the `A` (and `AAAA`) record for `AFLOAT_DOMAIN` resolves to this server's public address. A wrong or stale `AAAA` record is a common surprise, because the authority may connect over IPv6.
- Ports: 80 and 443 reach Caddy from the internet. Check the cloud provider's firewall or security group as well as the host's.
- Nothing else holds the ports. If something does, `docker compose up -d` fails when it reaches Caddy, with an error about port 80 or 443: `Bind for 0.0.0.0:80 failed: port is already allocated` when another container holds it.
- Rate limits: the certificate authority limits failed requests and repeated issuance for one name. Fix the cause, wait, then `docker compose restart caddy`. Do not delete the `caddy-data` volume to retry: that discards the very thing the limits count.

**`docker compose` names a missing variable.** The compose file requires `AFLOAT_DOMAIN` and `AFLOAT_TAG`, and says which one is empty or unset:

```text
error while interpolating services.app.image: required variable AFLOAT_TAG is missing a value: set AFLOAT_TAG to the release you pin
error while interpolating services.caddy.environment.AFLOAT_DOMAIN: required variable AFLOAT_DOMAIN is missing a value: set AFLOAT_DOMAIN
```

That is a `.env` that still has blanks. Run Compose from the directory that holds `.env`.

**`docker compose pull` says `manifest unknown`.** The tag does not exist: `AFLOAT_TAG` has a typo, or names a release that was never published. The full line is `Error response from daemon: manifest unknown`.

**The app cannot write its database** (the data directory is not writable). Two shapes, both from a `/data` the app's user, uid 65532, does not own: it happens when the files were put in with your own owner (a plain `docker compose cp` of a directory), or when `/data` is a bind mount of a directory you made. If the **directory** is not writable, the app refuses to start and says so, and `docker compose up -d` ends with the same `dependency failed to start` as any refusal:

```text
app-1  | {"time":"2026-12-10T17:04:28.352600364Z","level":"ERROR","msg":"fatal","err":"the database directory /data is not writable by this process: open /data/.afloat-write-check-2000702240: permission denied"}
```

**The app cannot write its Backups** (*from `v0.1.0`*: the `backups` volume is missing or not owned by uid 65532). The app refuses to start and names the setting and the directory, before it opens the database. With the volume left out of your compose file the read-only root filesystem leaves nothing writable at `/backups`; a volume made by hand, or a bind mount of a directory you made, gives the same refusal. The line has the shape below (the reason after the last colon is the system's: `permission denied` for a directory the app's user does not own, `read-only file system` for none mounted, `no such file or directory` for a path that does not exist):

```text
app-1  | {"time":"2026-12-19T09:54:29.972531961Z","level":"ERROR","msg":"fatal","err":"AFLOAT_BACKUP_DIR: the backup directory /backups is not writable by this process: open /backups/.afloat-write-check-2496992201: read-only file system"}
```

The fix is the same as for `/data`: a named volume that Docker seeds from the image, which is owned by uid 65532. Do not make `/backups` writable by everyone.

If `/backups` fills up or turns read-only while the app runs, it keeps running. A Member who takes a Backup, or opens one to restore it, reads that the server couldn't write or store it and that whoever runs the server needs to check its storage; nothing of theirs has changed. The app's log has the system's own reason (`no space left on device`, `read-only file system`).

If the directory is writable but the **file** is not (a restored `afloat.db` owned by someone else), the app starts, answers, and cannot record anything: every sign-in attempt logs a warning like this one, and changes fail:

```text
app-1  | {"time":"2026-12-10T17:01:51.927443502Z","level":"WARN","msg":"sweep login attempts","err":{"text":"sqlite extended code 8","sqlite_code":8}}
```

The fix is the owner. Put the files in again with the `busybox` line of [Put a copy back into a fresh stack](#data-and-backups), onto a volume made by `docker compose create app`, not by hand. Do not make `/data` writable by everyone.

**`429` on sign-in or registration.** A wrong password starts a wait for that visitor's address and for that email address: 1 second after the first failure, doubling with each further failure, up to 5 minutes. A request inside the wait is answered `429 TOO_MANY_ATTEMPTS` with a `Retry-After` header in seconds, and the app shows how long to wait. It is a wait, never a lock: a correct sign-in after the wait works and clears it, and a visitor who stays away for about 10 minutes after the wait ended starts again from 1 second. The current password Afloat asks for once you are signed in has a count of its own, forgotten when the right password is given, or once a day has passed after the wait without another wrong one. Registration has its own count with the same curve, keyed on the address, so failed sign-ins do not close registration and the other way round. It counts every attempt that reaches the password hashing, successful ones too, and joining by an Invitation counts under the same key: several people joining from the same home connection, one after another, can meet a `429` and a wait that doubles up to the 5 minutes. A refused join uses up nothing, so the Invitation still works once they wait out the `Retry-After`. In the log it is a request with `"status":429`:

```text
app-1  | {"time":"2026-12-05T15:52:49.412439088Z","level":"INFO","msg":"request","method":"POST","path":"/api/auth/local/login","status":401,"duration_ms":65,"request_id":"001057e262b08294"}
app-1  | {"time":"2026-12-05T15:52:49.437442248Z","level":"INFO","msg":"request","method":"POST","path":"/api/auth/local/login","status":429,"duration_ms":0,"request_id":"d08390fe44206188"}
```

Behind this stack the wait is **per visitor**, not per instance, as long as [the check in step 5](#5-check-that-afloat-sees-your-visitors-not-caddy) passes. If one person's typos lock everyone out, that check is failing.

**A browser that will not hold a session** (you sign in and are asked to sign in again, or sign-in is refused). Two causes:

- The session cookie is `Secure`: a browser keeps it only for an `https://` address. Reach Afloat only through `https://` and the exact name in `AFLOAT_DOMAIN`. Plain HTTP is redirected (`308`); the cookie is `HttpOnly; Secure; SameSite=Lax`.
- Afloat refuses a change request whose `Origin` is another site than the one it was sent to, with `403 CROSS_SITE_REQUEST_BLOCKED`. Another proxy in front of Caddy that changes the `Host` header does this. The compose stack passes `Host` through unchanged; do not rewrite it.

**"This instance isn't accepting new accounts".** `AFLOAT_FOUNDING_DISABLED=true` is set. That is the intended state once you have founded your Household; a new Member needs an Invitation ([First run](#4-found-your-household-before-anyone-else-can), item 5).

**The app refuses to start and says the database is damaged.** [If the database is damaged](#if-the-database-is-damaged).

**The app refuses to start with a schema line.** [Upgrading](#if-the-app-refuses-to-start).

**I forgot my password.** [Getting back in](#getting-back-in).

## Uninstalling

```sh
docker compose down
```

stops and removes the containers and the network and **keeps the volumes**, so your data and certificate are still there, and `docker compose up -d` brings it all back. To remove everything, including the database, the Backups and the certificate:

```sh
docker compose down -v
```

That cannot be undone: copy the database files first if you might want the data. Afterwards, `docker volume ls | grep afloat-selfhost` prints nothing. Then delete the files, the copies and Backups you no longer want, the DNS record, and, if you like, the image:

```sh
docker image rm "ghcr.io/kerti/afloat:$AFLOAT_TAG"   # the tag in your .env
```

The Caddy image is an ordinary public image; remove it too if nothing else on the host uses it.

## Licence

Afloat is licensed under the [GNU Affero General Public License v3.0](LICENSE). The image carries the licence and the notices owed by everything compiled or bundled into it under `/licenses` (`LICENSE` and `THIRD-PARTY-NOTICES`). The image has no shell, so copy them out of the running container:

```sh
docker compose cp app:/licenses ./licenses
```

If you run a **modified** version of Afloat for other people, the AGPL's network-use clause (section 13) obliges you to offer those people the source of your modified version. This is a pointer to the licence, not legal advice: read it, and ask someone qualified if it matters to you.
