# Self-hosting Afloat

Afloat runs as three containers: the Afloat app (one Go binary that serves the API and the web app), PostgreSQL as its only store, and Caddy in front of it for HTTPS. It is built for one Household per instance, and it has no telemetry of any kind.

This file is for someone who can run `docker compose` and has not seen the repository. Follow it top to bottom the first time. `example.com` in every command stands for your own `AFLOAT_DOMAIN`.

> **Status: `0.x` pre-release.** Images are published to `ghcr.io/kerti/afloat`. The tag to run is the one set in the `selfhost.env.example` of the release you take the files from. Read [Read this first](#read-this-first-afloat-is-0x) before you put anything into it that you could not enter again.

## Before you start

**The host.** A Linux server with Docker Engine and Docker Compose v2 or newer (the `docker compose` command, not the older `docker-compose`), on `amd64` or `arm64`. The commands in this file were run with Docker Engine 29.8.2 and Docker Compose v5.5.0.

**The network.** A domain name you control, to which you can add an `A` record (and an `AAAA` record, if the server has IPv6) pointing at the server. Ports 80/tcp, 443/tcp and 443/udp (HTTP/3) free on the host and reachable from the internet: Caddy needs 80 and 443 to get its certificate. If a reverse proxy you already run holds those ports, Afloat runs behind it instead: read [Behind a reverse proxy you already run](#behind-a-reverse-proxy-you-already-run) before you start anything. You create the DNS record in [First run](#first-run) after the stack is up, not before; the reason is there.

**Memory and disk.** TODO(maintainer): measured resource figure

What Afloat's own arithmetic gives is a floor, not a recommendation. Hashing passwords holds about 76 MiB at its busiest (it runs at most four hashes at once), and Go's garbage collector lets the process reach about twice that before it hands the memory back. PostgreSQL and Caddy need memory of their own, and the database grows with every Expense you enter.

**Also needed:** `openssl` (to make a password), `curl`, and a browser.

## Read this first: Afloat is 0.x

Below v1.0 an upgrade is not promised to keep your data. Until then a release may change the database schema by editing its one baseline migration in place, and nothing carries the old schema to the new one ([`docs/BOOTSTRAP.md` §7.1](docs/BOOTSTRAP.md#71-migrations-are-edited-in-place-until-v10), [§14.2](docs/BOOTSTRAP.md#142-versions-and-tags)). Upgrading across such a change means **starting the database again**, and what it held is gone. Run a `0.x` release only with data you are willing to enter again, and take a dump before every upgrade ([Data and backups](#data-and-backups)).

Afloat does not let that happen silently. At every boot, after it has migrated, the binary builds the schema it expects and compares it with the database it is connected to. If they differ in any way it **refuses to start**: it logs one line and exits before it listens. Docker restarts it and it refuses again, indefinitely. The line, as `docker compose logs app` shows it (the compose file sets `LOG_FORMAT=json`):

```text
app-1  | {"time":"2026-12-05T15:44:09.115350063Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 2 differences (missing column expenses.occurred_time; changed column pockets.pocket_display_name). Operators: see SELF-HOSTING.md, Upgrading. Developers: run make db-reset"}
```

It counts the differences and names the first few as *missing*, *changed* or *unexpected*. An *unexpected* one is something that is in the database and not in the schema Afloat expects, so adding a table, a column or an index of your own to Afloat's database also stops it from starting. It is printed with the statement that removes it; here, for a table named `stray` that someone created:

```text
app-1  | {"time":"2026-12-05T22:06:01.198129315Z","level":"ERROR","msg":"fatal","err":"the database schema does not match this version of afloat: 1 difference (unexpected table stray (remove with DROP TABLE public.stray)). Operators: see SELF-HOSTING.md, Upgrading. Developers: run make db-reset"}
```

Run that statement only if you put the object there yourself (a `DROP COLUMN` destroys what the column held): once it is gone, Afloat starts on its next restart without further help. A *missing* or *changed* difference has no such statement, because the database lacks or differs from what the release expects. There is no setting that skips the check. What the refusal means and what to do about it is in [Upgrading](#upgrading); the mechanism is [ADR-0005](docs/adr/go/0005-boot-time-schema-check.md).

## First run

### 1. Get the files from the release you will run

Take `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` from the **release you will run** (the assets of its page on [github.com/kerti/afloat/releases](https://github.com/kerti/afloat/releases)), never from the `main` branch, which may be ahead of the image.

```sh
mkdir afloat && cd afloat
TAG=v0.1.0-alpha.1   # the release you will run
for f in docker-compose.yml Caddyfile selfhost.env.example; do
  curl -fsSLO "https://github.com/kerti/afloat/releases/download/$TAG/$f"
done
cp selfhost.env.example .env
```

### 2. Fill in `.env`

Three values are required, and the compose file refuses to start without them:

- `AFLOAT_DOMAIN`: the host name Caddy serves and gets a certificate for, for example `example.com`. A bare host name: no `https://`, no path.
- `AFLOAT_TAG`: the release to run. The copy you took from a release already has that release's tag in it; check that it is the tag you took the files from. It is an exact tag. There is no `latest`.
- `AFLOAT_DB_PASSWORD`: the database password. Make one with `openssl rand -hex 24` and paste it in. It must be hex (it is spliced into a URL), and it is read only when PostgreSQL first creates its volume, so keep it: changing it afterwards stops the app from signing in to its database.

Check that Compose is satisfied. It prints nothing when it is:

```sh
docker compose config --quiet
```

### 3. Start the stack

```sh
docker compose up -d
```

Do not create the DNS record yet: step 4 says when, and why.

**Moving a Household here from a dump?** Do not run `docker compose up -d`. The app would create an empty schema that the dump cannot be loaded over. Go to [Restore into a fresh stack](#data-and-backups) instead: it starts PostgreSQL alone, loads the dump, and only then starts the app.

The first run pulls the Afloat image from `ghcr.io` and the PostgreSQL and Caddy images from their registries, creates the volumes and the two networks, and starts the services in order: PostgreSQL; the app, once PostgreSQL is healthy (it migrates the empty database, checks the schema and listens); Caddy, once the app is healthy. Then look at them:

```sh
docker compose ps --format 'table {{.Service}}\t{{.Status}}'
```

```text
SERVICE    STATUS
app        Up 8 seconds (healthy)
caddy      Up 3 seconds
postgres   Up 14 seconds (healthy)
```

(Plain `docker compose ps` shows more columns. Caddy has no health check, so it says only `Up`.) The app's log of a first start:

```sh
docker compose logs app
```

```text
app-1  | {"time":"2026-12-05T15:39:48.052108017Z","level":"INFO","msg":"trusted proxies","count":2}
app-1  | {"time":"2026-12-05T15:39:48.08228223Z","level":"INFO","msg":"OK   00001_baseline.sql (21.94ms)","source":"goose"}
app-1  | {"time":"2026-12-05T15:39:48.082299438Z","level":"INFO","msg":"goose: successfully migrated database to version: 1","source":"goose"}
app-1  | {"time":"2026-12-05T15:39:48.114460571Z","level":"INFO","msg":"schema matches this version"}
app-1  | {"time":"2026-12-05T15:39:48.122934542Z","level":"INFO","msg":"listening","port":16703,"version":"v0.1.0-alpha.1"}
```

On a later start the migration lines read `goose: no migrations to run. current version: 1`. If the app logs a line with `"level":"ERROR"` and `"msg":"fatal"` instead of `listening`, see [Troubleshooting](#troubleshooting).

**What Caddy does.** Caddy asks a public certificate authority (by default Let's Encrypt, with ZeroSSL as a fallback) for a certificate for `AFLOAT_DOMAIN` as soon as it starts. The authority checks that you control the name by connecting to it from the internet on port 80 or 443, so until the name resolves to this server and those ports reach Caddy, the request fails; Caddy logs the failure and tries again later, and from the first success the site answers over HTTPS. Plain HTTP is redirected to HTTPS. The first start logs the success; later starts reuse the stored certificate and log nothing like it:

```sh
docker compose logs caddy | grep 'certificate obtained successfully'
```

If you would rather not wait for its next attempt after fixing DNS or a firewall, `docker compose restart caddy` makes it ask again at once.

### 4. Found your Household before anyone else can

The stack is reachable the moment it is up, and **until you set `FOUNDING_DISABLED=true`, whoever registers first founds the Household the instance then belongs to** ([`docs/BOOTSTRAP.md` §12](docs/BOOTSTRAP.md#12-environment-variables)). Caddy answers only for `AFLOAT_DOMAIN`, so while no DNS record names this server, nobody who does not already know the name can reach the app. That is why the stack is started first and the name published last, and then these go quickly, in this order, without stopping in the middle (if the record already exists, you are already exposed: do 2 and 3 now):

1. **Create the DNS record** (`A`, and `AAAA` if you have IPv6) for `AFLOAT_DOMAIN`, pointing at the server. Wait until it answers over HTTPS, which means Caddy has its certificate:

   ```sh
   curl https://example.com/api/health
   ```

   ```text
   {"status":"ok","version":"v0.1.0-alpha.1"}
   ```

   `version` is the tag the image was built from.
2. **Found the Household at once.** Open `https://example.com` in a browser, choose **Create account**, and enter your email and a password of at least 10 characters that is not a common one (your name is optional). Afloat then sets up your Household for you and signs you in: the Household is named `<name>'s Household` (with your name, or the part of your email before the `@` if you left the name blank) and its first Pocket `Cash`. You can rename both in Settings. The form itself only opens a registration that lasts 15 minutes and creates nothing; the **Set up your Household** screen that follows completes it. If that screen shows an error, choose **Try again**; if it is gone or the 15 minutes have passed, choose **Create account** again.
3. **Check that there is exactly one Household.** Before founding the database held nothing, so this must say `1`:

   ```sh
   docker compose exec postgres psql -U afloat -d afloat -c 'SELECT count(*) FROM households'
   ```

   ```text
    count 
   -------
        1
   (1 row)
   ```

   - `0` means your founding did not finish: the registration was opened but the Household was never created, and the instance is still open to whoever gets there first. Go back to the browser and finish it as in item 2 (**Try again**, or **Create account** again), then run this again.
   - `2` or more means someone else founded a Household first. The instance is theirs and holds nothing of yours: remove everything with `docker compose down -v` and start again from [step 3](#3-start-the-stack). (`-v` also deletes Caddy's certificate, which it fetches again; the certificate authority limits how often it will, so do not do this in a loop.)
4. **Close founding.** In `.env`, change the commented line `# FOUNDING_DISABLED=false` to `FOUNDING_DISABLED=true`, and recreate the app (Compose recreates only the app, since only its settings changed):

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
2. On the server, show the key that attempt was recorded under:

   ```sh
   docker compose exec postgres psql -U afloat -d afloat -c 'SELECT key, failure_count FROM login_attempts ORDER BY key'
   ```

   You must see **that device's public address** in the `ip:` row (for a phone at `203.0.113.7`, `ip:203.0.113.7`; an IPv6 address appears as its /64, `<prefix>/64`). You must **not** see a private `172.` or `192.168.` address.

A private address there means Afloat is not believing Caddy, with one exception: a request from the server itself arrives from the gateway of Docker's `web` network, which is a private address however well Afloat is set up, so testing from the server tells you nothing. This is the stack as shipped, tested from the same machine as the server (`ip:192.168.147.1` is that gateway):

```text
          key          | failure_count 
-----------------------+---------------
 email:you@example.com |             1
 ip:192.168.147.1      |             1
(2 rows)
```

When the app does not trust Caddy, the `ip:` row is Caddy's own address, the same for every visitor:

```text
          key          | failure_count 
-----------------------+---------------
 email:you@example.com |             1
 ip:192.168.147.3      |             1
(2 rows)
```

Caddy's address, and the network's subnet, are:

```sh
docker network inspect afloat-selfhost_web --format '{{range .Containers}}{{.Name}} {{.IPv4Address}}{{"\n"}}{{end}}'
docker network inspect afloat-selfhost_web --format '{{range .IPAM.Config}}{{.Subnet}}{{end}}'
```

```text
afloat-selfhost-caddy-1 192.168.147.3/24
afloat-selfhost-app-1 192.168.147.2/24

192.168.147.0/24
```

If Caddy's address is what you see, the app's trust list (`TRUSTED_PROXIES`) is not reaching Caddy. The compose file sets it to Docker's default address pools, `172.16.0.0/12` and `192.168.0.0/16`, and that is safe only while four conditions hold ([`docs/BOOTSTRAP.md` §14.5](docs/BOOTSTRAP.md#145-the-operator-stack)). Check them in order:

1. The app's port `16703` is not published (the compose file only `expose`s it). If you added a `ports:` entry for `app`, remove it.
2. Nothing but Caddy joined the `web` network. Anything else on it is a trusted proxy.
3. Your `Caddyfile` sets no `trusted_proxies`, so that Caddy overwrites an incoming `X-Forwarded-For` with the address it saw instead of passing it on.
4. The Docker daemon uses its **default** address pools. If the subnet printed above is outside `172.16.0.0/12` and `192.168.0.0/16` (custom `default-address-pools` in `10.0.0.0/8`, or Podman's `10.89.x`), add your pool to `TRUSTED_PROXIES` in `docker-compose.yml`, comma-separated, and `docker compose up -d`.

The failure is safe (nobody can forge a key) but silent, which is why this check is here.

## Getting back in

**There is no way to reset a forgotten password yet.** This release has no reset command, so a Member who has lost their password and has no signed-in device cannot get back in, and if that was the only Member the way out is to start the database again ([Upgrading](#upgrading), "start again"). A command for it, `afloat reset-password`, is planned, and the final `v0.1.0` will not ship without it.

If other Members can still sign in, one of them can invite you again under a different email address (Settings > Members). That creates a new account and leaves the old one as it was.

## Configuration

You set these in `.env`, next to `docker-compose.yml`:

| Variable | Required | What it is |
|---|---|---|
| `AFLOAT_DOMAIN` | yes | The host name Caddy serves and gets a certificate for. |
| `AFLOAT_TAG` | yes | The release to run, an exact tag. |
| `AFLOAT_DB_PASSWORD` | yes | The database password: hex only, set once, kept. |
| `AFLOAT_IMAGE` | no | The image to run. Defaults to `ghcr.io/kerti/afloat`. Change it only to pull from a registry of your own. |
| `FOUNDING_DISABLED` | no | Defaults to `false`. Set it to `true` once you have founded your Household: registration and founding are then refused (`403 FOUNDING_DISABLED`) and the only way to a new account is an Invitation. It never stops sign-in or joining by an Invitation. |

The compose file fixes the rest, deliberately:

- **`COOKIE_SECURE=true`.** The session cookie is `Secure`, so a browser sends it only over HTTPS, which Caddy provides. It is not a choice here.
- **`TRUSTED_PROXIES=172.16.0.0/12,192.168.0.0/16`.** The ranges Afloat believes a forwarded client address from, so that the rate limit keys on the visitor and not on Caddy. The four conditions that make it safe, and what to do if the daemon uses other address pools, are in [step 5 of First run](#5-check-that-afloat-sees-your-visitors-not-caddy).
- **`LOG_FORMAT=json`.** One JSON object per line on standard output, read with `docker compose logs`. A request line carries the method, path, status, duration and a request id, and no client address.
- **`PORT=16703`, never published.** Only Caddy, on the `web` network, can reach the app.
- **`DATABASE_URL`**, built from `AFLOAT_DB_PASSWORD`. The app and PostgreSQL talk over the `db` network, which is `internal`: PostgreSQL has no route out. The connection does not use TLS (`sslmode=disable`) and never leaves that network.
- **Hardening.** The app runs with a read-only root filesystem (`/tmp` is a tmpfs), every Linux capability dropped and `no-new-privileges`; Caddy drops every capability except `NET_BIND_SERVICE`; PostgreSQL has `no-new-privileges`. Each service rotates its own log (10 MB, 3 files) and restarts with `unless-stopped`. The app's own image has no shell.
- **HSTS** is set by Caddy (`Strict-Transport-Security: max-age=31536000`), without `includeSubDomains` or `preload`, because the domain may serve other things Afloat knows nothing about.

Every other backend variable, with its default, is in [`docs/BOOTSTRAP.md` §12](docs/BOOTSTRAP.md#12-environment-variables); this stack leaves them all at their defaults. To change one, add it under `app` > `environment` in `docker-compose.yml`, and carry that edit to the file of every release you upgrade to.

## Behind a reverse proxy you already run

If the host already runs a reverse proxy that holds ports 80 and 443 (Caddy, nginx, Traefik), do not start Afloat's own Caddy. Start PostgreSQL and the app only, and let your proxy forward to the app over a Docker network they share.

1. Take the files and fill in `.env` as in [First run](#first-run) steps 1 and 2. `AFLOAT_DOMAIN` is still required, because the compose file refuses to parse without it, but only the Caddy you are not starting reads it.
2. Next to `docker-compose.yml`, add a `docker-compose.override.yml` that also puts the app on your proxy's network. Compose reads this file on its own. Here the network is called `proxy`; use your own network's name:

   ```yaml
   services:
     app:
       networks:
         - web
         - db
         - proxy

   networks:
     proxy:
       external: true
   ```

   The app still publishes no port on the host.
3. Start the two services by name, **every time**, now and after every upgrade:

   ```sh
   docker compose up -d postgres app
   ```

   A plain `docker compose up -d` also starts Afloat's Caddy, which then fights your proxy for ports 80 and 443.

   ```text
   SERVICE    STATUS
   app        Up 30 minutes (healthy)
   postgres   Up 30 minutes (healthy)
   ```
4. Point your proxy at `afloat-selfhost-app-1:16703`, the app's container name and port. Your proxy must terminate HTTPS, because the session cookie is `Secure`. It must also **set** `X-Forwarded-For` to the address it saw, not pass on one it received: that is condition 3 below, applied to your proxy. Caddy's `reverse_proxy` does this by default. For any other proxy, check its documentation.
5. Found your Household ([First run](#first-run) step 4), then run the check in step 5.

**What the trust list means on a shared network.** `TRUSTED_PROXIES` trusts every address in `172.16.0.0/12` and `192.168.0.0/16`. Your proxy's network almost certainly falls inside those ranges, so the app believes `X-Forwarded-For` from **every** container on that network, not just your proxy. Condition 2 of [step 5](#5-check-that-afloat-sees-your-visitors-not-caddy) no longer holds. Any of those containers could then send requests under a forged visitor address and dodge the sign-in rate limit. That is acceptable if you trust everything on that network. If you do not, give your proxy a fixed address on the network and set `TRUSTED_PROXIES` in `docker-compose.yml` to that address alone, carrying the edit to every release you upgrade to.

## Data and backups

**Where the data lives.** In named Docker volumes. The compose file sets its own project name, `afloat-selfhost`, so the volumes are called the same whatever directory you keep the files in:

```sh
docker volume ls | grep afloat-selfhost
```

```text
local     afloat-selfhost_caddy-config
local     afloat-selfhost_caddy-data
local     afloat-selfhost_postgres-data
```

- `afloat-selfhost_postgres-data` is the database: everything Afloat knows.
- `afloat-selfhost_caddy-data` holds the certificate and the account Caddy registered with the certificate authority. It does not need a backup: if you lose it Caddy asks again. But a certificate authority limits how often it will, so do not discard it casually. That is why this file removes only `postgres-data` where only the database is meant.
- `afloat-selfhost_caddy-config` is a saved copy of Caddy's configuration. Nothing to keep.

**The application has no backup or restore of its own, and does not claim one** ([`docs/PRD.md`](docs/PRD.md) Q-14). The backup is PostgreSQL's own tool, run by you.

**Take a dump, and prove it is whole.** Do not pipe `pg_dump` into `gzip`: when `pg_dump` fails, the pipe still writes a valid, empty `.gz` and exits 0, and `gzip -t` approves it. Dump to a file, compress it only if the dump succeeded, then look at the end of what you got. Run all three lines in one shell:

```sh
F=afloat-$(date +%Y%m%d-%H%M%S).sql
docker compose exec -T postgres pg_dump -U afloat afloat > "$F" && gzip "$F"
gunzip -c "$F.gz" | tail -n 10 | grep -q 'PostgreSQL database dump complete' && echo ok || echo "NOT A COMPLETE DUMP"
```

`-T` keeps Compose from allocating a terminal, which would corrupt the output. `pg_dump` writes `-- PostgreSQL database dump complete` as the last thing it does, and a dump that was cut short does not have it. **You need `ok`. Do not trust the file, and do not go on to a restore, until this prints `ok`.**

With PostgreSQL not running, the first command fails and the check agrees (between the two lines, `gunzip` also says the `.gz` is not there, in words that vary by system). A failed run leaves an empty `.sql` file behind: delete it.

```text
service "postgres" is not running
NOT A COMPLETE DUMP
```

A dump is as sensitive as the database: it holds every Expense, every Member's name and email address, and the password hashes and session records. Keep it off public locations and encrypt it if it leaves the server. A dump that sits on the same disk as the database dies with it, so copy it off the machine (`scp`, `rsync` or an object store; whichever you already use) and keep more than one. There is no scheduler in Afloat: how often you dump is yours to decide, and you take one before every upgrade.

**Restore into a fresh stack.** Start from an empty database volume, with **only PostgreSQL running**, load the dump, then start the rest. If the app is running first it creates the schema itself, and a dump cannot be loaded over that. A fresh stack on another machine is the same, minus the first two lines: take the three files of the release the dump came from, fill in `.env`, and start at the third.

**This deletes the database you have now.** `docker volume rm` throws away everything Afloat holds on this stack. Run it only once the dump you are restoring has passed the check above and printed `ok`.

```sh
docker compose down
docker volume rm afloat-selfhost_postgres-data
docker compose up -d --wait postgres
gunzip -c afloat-20261206-050519.sql.gz | docker compose exec -T postgres psql -q -U afloat -d afloat -v ON_ERROR_STOP=1 --single-transaction
docker compose up -d
```

The load prints two small result tables, `set_config` and `setval`, and nothing else when it works. `ON_ERROR_STOP` and `--single-transaction` make it all or nothing. Run against a database the app has already filled, it stops at the first table:

```text
ERROR:  relation "allocations" already exists
```

Afterwards the app finds its migration already applied and its schema as expected, and signed-in devices stay signed in, because sessions are in the dump:

```text
app-1  | {"time":"2026-12-05T15:42:48.790004666Z","level":"INFO","msg":"goose: no migrations to run. current version: 1","source":"goose"}
app-1  | {"time":"2026-12-05T15:42:48.820255421Z","level":"INFO","msg":"schema matches this version"}
```

If you had set `FOUNDING_DISABLED=true`, it is still in `.env`, which is what you want for a restored Household. On a new machine, put `FOUNDING_DISABLED=true` in the new `.env` before the last line starts the app. A restored Household does not close founding by itself: until that is set, anyone who reaches the site can found a second Household.

**A dump holds the schema of the version that wrote it.** Load it under a version whose schema differs and Afloat refuses to start, with the same line as in [Read this first](#read-this-first-afloat-is-0x). So below v1.0 a dump is for **rolling back** (restoring onto the version that wrote it), not for carrying data across an upgrade that changes the schema. Nothing in Afloat carries data across one.

## Upgrading

Below v1.0 an upgrade is a gamble you can lose cheaply if you prepare for it. Do it in this order:

1. **Read the release notes** of the tag you are going to. They list the merged pull requests; look for one that changes the database schema (the baseline migration, `00001_baseline.sql`). Nothing guarantees the notes call it out. The refusal below is the guarantee.
2. **Take a dump and check it** ([Data and backups](#data-and-backups); you need `ok`) and keep it, and keep the previous release's three files (a directory per release works: the project name is fixed in the compose file, so the volumes are shared).
3. **Take the new release's files.** Download its `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` as in [First run](#1-get-the-files-from-the-release-you-will-run), not just a new tag: the files travel with the release. Compare them with yours and carry your `.env` values across; do not overwrite your `.env` with the template. Look at the `postgres:` image line in particular: PostgreSQL cannot open a data directory written by another major version, so if the major changed, the old volume cannot be reused. Dump and check the dump, then remove `afloat-selfhost_postgres-data` and restore into the new version ([restore](#data-and-backups); it deletes the current database, so only with a dump that printed `ok`).
4. **Set `AFLOAT_TAG`** in `.env` to the new tag.
5. **Pull and start:**

   ```sh
   docker compose pull
   docker compose up -d
   ```

   Compose recreates the containers whose image or settings changed (normally only the app) and leaves the others running. The app applies its migrations on boot, then checks the schema. **If the new `Caddyfile` differs from yours, also run `docker compose restart caddy`.** The `Caddyfile` is a file mounted into the Caddy container, not part of the configuration Compose compares, so `docker compose up -d` leaves Caddy running on the old one; a restart makes it read the new file.
6. **Check it took:** `curl https://example.com/api/health` reports the new `version`, and `docker compose logs app` ends with `schema matches this version` and `listening`.

### If the app refuses to start

The schema of the new release is not the schema of your database ([Read this first](#read-this-first-afloat-is-0x)). Under `restart: unless-stopped` that is a restart loop, and `docker compose ps` shows it:

```text
SERVICE    STATUS
app        Restarting (1) 2 seconds ago
caddy      Created
postgres   Up 12 seconds (healthy)
```

`docker compose up -d` itself exits with status 1 and ends with:

```text
dependency failed to start: container afloat-selfhost-app-1 is unhealthy
```

and `docker compose logs app` shows the [refusal line](#read-this-first-afloat-is-0x), repeating (an *unexpected* object comes with the `DROP` statement that removes it; see there). **Caddy never starts until the app is healthy** (`depends_on` waits for it): on a cold start it stays `Created` and nothing answers on port 443. In an upgrade, where Caddy was already running, it stays up and answers every request with `502`, because there is nothing behind it. Either way the site is down until you choose one of these. **The refusing app has written nothing,** for as long as the baseline is the only migration, as it is below v1.0: it refuses before it listens, and your data is as it was. A release that added a migration of its own would apply it before the check.

**Go back.** Put the previous `AFLOAT_TAG` (and the previous release's files) back and run `docker compose up -d`. While the baseline is the only migration, the refusing release changed nothing and you are where you were. If a release ever adds a migration of its own, it applies that before the check, so after such an upgrade going back means restoring the dump you took before it. [Rolling back](#rolling-back) has the rest.

**Start again.** The new release works only on a database it created. Take a dump first, and check it (you may want to go back). **The next two commands delete the database you have now:** run them only once the dump has printed `ok`, or when you are sure you want nothing from the old one.

```sh
docker compose down
docker volume rm afloat-selfhost_postgres-data
```

If you had set `FOUNDING_DISABLED=true`, set it back to `false` in `.env` now: the new, empty database has no Household, and with founding closed nobody can create one. Then `docker compose up -d`, and found your Household again as in [First run](#4-found-your-household-before-anyone-else-can), including closing founding afterwards. Everything the old database held is gone, and a dump of it cannot be loaded into the new schema.

## Rolling back

Afloat never runs a migration backwards. Rolling back means going back to what you had before the upgrade, which is two things:

1. **The old tag and the old files.** Put the previous release's `docker-compose.yml`, `Caddyfile` and `.env` (with its `AFLOAT_TAG`) back.
2. **The dump you took before the upgrade**, if the new version ran against your database (it started, and someone used it): a version that wrote to the database may have left it in a shape the old one does not read. Run the check from [Data and backups](#data-and-backups) on that dump again (its third line, with that file's name in place of `$F.gz`; it must print `ok`), then restore it. **This deletes the database you have now.**

   ```sh
   docker compose down
   docker volume rm afloat-selfhost_postgres-data
   docker compose up -d --wait postgres
   gunzip -c afloat-20261206-050519.sql.gz | docker compose exec -T postgres psql -q -U afloat -d afloat -v ON_ERROR_STOP=1 --single-transaction
   docker compose up -d
   ```

If the new version only ever refused to start, then while the baseline is the only migration nothing was written and the old tag alone is enough; when you are not sure, restore the dump. Either way, anything entered on the new version is lost and must be entered again.

## Checking what runs

```sh
docker compose ps
docker compose logs --tail 20 app
curl https://example.com/api/health
```

`/api/health` is unauthenticated, so the last one works from anywhere and needs no shell on the server. Its `version` is the release tag the image was built from. The examples from here on use `v0.1.0-alpha.1`: use your own tag.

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

**What it does not prove:** that the source is free of defects, or that anyone reviewed it; it says where the image came from, not that the code is good. It covers the Afloat image only: the PostgreSQL and Caddy images are pinned by digest in the compose file, which fixes which bytes you get but is not an attestation about who made them. And it says nothing about the three files, which you take from the release page.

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

**`docker compose` names a missing variable.** The compose file requires `AFLOAT_DOMAIN`, `AFLOAT_TAG` and `AFLOAT_DB_PASSWORD`, and says which one is empty or unset:

```text
error while interpolating services.app.environment.DATABASE_URL: required variable AFLOAT_DB_PASSWORD is missing a value: set AFLOAT_DB_PASSWORD
error while interpolating services.caddy.environment.AFLOAT_DOMAIN: required variable AFLOAT_DOMAIN is missing a value: set AFLOAT_DOMAIN
error while interpolating services.postgres.environment.POSTGRES_PASSWORD: required variable AFLOAT_DB_PASSWORD is missing a value: set AFLOAT_DB_PASSWORD
```

That is a `.env` that still has blanks. Run Compose from the directory that holds `.env`.

**`docker compose pull` says `manifest unknown`.** The tag does not exist: `AFLOAT_TAG` has a typo, or names a release that was never published. The full line is `Error response from daemon: manifest unknown`.

**The app exits with a database error** such as `password authentication failed for user "afloat" (SQLSTATE 28P01)` in `docker compose logs app`. `AFLOAT_DB_PASSWORD` in `.env` is not the one PostgreSQL created its volume with. Put the original back. If it is lost, restore from a dump into a new volume, as in [Data and backups](#data-and-backups).

**`429` on sign-in or registration.** A wrong password starts a wait for that visitor's address and for that email address: 1 second after the first failure, doubling with each further failure, up to 5 minutes. A request inside the wait is answered `429 TOO_MANY_ATTEMPTS` with a `Retry-After` header in seconds, and the app shows how long to wait. It is a wait, never a lock: a correct sign-in after the wait works and clears it, and a visitor who stays away for about 10 minutes after the wait ended starts again from 1 second. Registration has its own count with the same curve, keyed on the address, so failed sign-ins do not close registration and the other way round. It counts every attempt that reaches the password hashing, successful ones too, and joining by an Invitation counts under the same key: several people joining from the same home connection, one after another, can meet a `429` and a wait that doubles up to the 5 minutes. A refused join uses up nothing, so the Invitation still works once they wait out the `Retry-After`. In the log it is a request with `"status":429`:

```text
app-1  | {"time":"2026-12-05T15:52:49.412439088Z","level":"INFO","msg":"request","method":"POST","path":"/api/auth/local/login","status":401,"duration_ms":65,"request_id":"001057e262b08294"}
app-1  | {"time":"2026-12-05T15:52:49.437442248Z","level":"INFO","msg":"request","method":"POST","path":"/api/auth/local/login","status":429,"duration_ms":0,"request_id":"d08390fe44206188"}
```

Behind this stack the wait is **per visitor**, not per instance, as long as [the check in step 5](#5-check-that-afloat-sees-your-visitors-not-caddy) passes. If one person's typos lock everyone out, that check is failing.

**A browser that will not hold a session** (you sign in and are asked to sign in again, or sign-in is refused). Two causes:

- The session cookie is `Secure`: a browser keeps it only for an `https://` address. Reach Afloat only through `https://` and the exact name in `AFLOAT_DOMAIN`. Plain HTTP is redirected (`308`); the cookie is `HttpOnly; Secure; SameSite=Lax`.
- Afloat refuses a change request whose `Origin` is another site than the one it was sent to, with `403 CROSS_SITE_REQUEST_BLOCKED`. Another proxy in front of Caddy that changes the `Host` header does this. The compose stack passes `Host` through unchanged; do not rewrite it.

**"This instance isn't accepting new accounts".** `FOUNDING_DISABLED=true` is set. That is the intended state once you have founded your Household; a new Member needs an Invitation ([First run](#4-found-your-household-before-anyone-else-can), item 5).

**The app refuses to start with a schema line.** [Upgrading](#if-the-app-refuses-to-start).

**I forgot my password.** [Getting back in](#getting-back-in).

## Uninstalling

```sh
docker compose down
```

stops and removes the containers and the networks and **keeps the volumes**, so your data and certificate are still there, and `docker compose up -d` brings it all back. To remove everything, including the database and the certificate:

```sh
docker compose down -v
```

That cannot be undone: take a dump first if you might want the data. Afterwards, `docker volume ls | grep afloat-selfhost` prints nothing. Then delete the files (`.env` holds the database password), the dumps you no longer want, the DNS record, and, if you like, the image:

```sh
docker image rm ghcr.io/kerti/afloat:v0.1.0-alpha.1
```

The PostgreSQL and Caddy images are ordinary public images; remove them too if nothing else on the host uses them.

## Licence

Afloat is licensed under the [GNU Affero General Public License v3.0](LICENSE). The image carries the licence and the notices owed by everything compiled or bundled into it under `/licenses` (`LICENSE` and `THIRD-PARTY-NOTICES`). The image has no shell, so copy them out of the running container:

```sh
docker compose cp app:/licenses ./licenses
```

If you run a **modified** version of Afloat for other people, the AGPL's network-use clause (section 13) obliges you to offer those people the source of your modified version. This is a pointer to the licence, not legal advice: read it, and ask someone qualified if it matters to you.
