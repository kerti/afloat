# Installing

## Before you start

**The host.** A Linux server with Docker Engine and Docker Compose v2 or newer (the `docker compose` command, not the older `docker-compose`), on `amd64` or `arm64`. The commands in this file were run with Docker Engine 29.8.2 and Docker Compose v5.5.0, and the Backup, restore and upgrade ones again with Docker Engine 29.10.2 and Docker Compose v5.8.1.

**The network.** A domain name you control, to which you can add an `A` record (and an `AAAA` record, if the server has IPv6) pointing at the server. Ports 80/tcp, 443/tcp and 443/udp (HTTP/3) free on the host and reachable from the internet: Caddy needs 80 and 443 to get its certificate. If a reverse proxy you already run holds those ports, Afloat runs behind it instead: read [Behind a reverse proxy you already run](reverse-proxy.md#behind-a-reverse-proxy-you-already-run) before you start anything. You create the DNS record in [First run](#first-run) after the stack is up, not before; the reason is there.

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

**Also needed:** `curl`, a browser, and `sqlite3` on the host (the `sqlite3` package on Debian and Ubuntu): the checks after founding and after publishing the name read a copy of the database with it, and so does proving a copy of the database files whole ([Data and backups](backups.md#data-and-backups)). The Afloat image has no shell and no `sqlite3`.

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

**Moving a Household here from a database file?** Do not run `docker compose up -d`. The app would create an empty database in its volume, and the file you bring would have to replace it. Go to [Put a copy back into a fresh stack](backups.md#data-and-backups) instead: it creates the volume without starting the app, copies the file in, and only then starts the app.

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

A later start logs the same lines, without the `no schema yet` one. If the app logs a line with `"level":"ERROR"` and `"msg":"fatal"` instead of `listening`, see [Troubleshooting](troubleshooting.md#troubleshooting).

**What Caddy does.** Caddy asks a public certificate authority (by default Let's Encrypt, with ZeroSSL as a fallback) for a certificate for `AFLOAT_DOMAIN` as soon as it starts. The authority checks that you control the name by connecting to it from the internet on port 80 or 443, so until the name resolves to this server and those ports reach Caddy, the request fails; Caddy logs the failure and tries again later, and from the first success the site answers over HTTPS. Plain HTTP is redirected to HTTPS. The first start logs the success; later starts reuse the stored certificate and log nothing like it:

```sh
docker compose logs caddy | grep 'certificate obtained successfully'
```

If you would rather not wait for its next attempt after fixing DNS or a firewall, `docker compose restart caddy` makes it ask again at once.

### 4. Found your Household before anyone else can

The stack is reachable the moment it is up, and **until you set `AFLOAT_FOUNDING_DISABLED=true`, anyone who registers founds a Household on it** ([`docs/BOOTSTRAP.md` §12](../BOOTSTRAP.md#12-environment-variables)). Caddy answers only for `AFLOAT_DOMAIN`, so while no DNS record names this server, nobody who does not already know the name can reach the app. That is why the stack is started first and the name published last, and then these go quickly, in this order, without stopping in the middle (if the record already exists, you are already exposed: do 2 and 3 now):

1. **Create the DNS record** (`A`, and `AAAA` if you have IPv6) for `AFLOAT_DOMAIN`, pointing at the server. Wait until it answers over HTTPS, which means Caddy has its certificate:

   ```sh
   curl https://example.com/api/health
   ```

   ```text
   {"status":"ok","version":"v0.1.0-alpha.2"}
   ```

   `version` is the tag the image was built from.
2. **Found the Household at once.** Open `https://example.com` in a browser, choose **Create account**, and enter your email and a password of at least 10 characters that is not a common one (your name is optional). Afloat then sets up your Household for you and signs you in: the Household is named `<name>'s Household` (with your name, or the part of your email before the `@` if you left the name blank) and its first Pocket `Cash`. You can rename both in Settings. The form itself only opens a registration that lasts 15 minutes and creates nothing; the **Set up your Household** screen that follows completes it. If that screen shows an error, choose **Try again**; if it is gone or the 15 minutes have passed, choose **Create account** again.
3. **Check that there is exactly one Household.** Before founding the database held nothing, so this must say `1`. The image has no `sqlite3`, so take a copy of the database with the app stopped (the same three commands as in [Data and backups](backups.md#data-and-backups)) and open the copy on the host:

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
5. **Invite the others.** In Afloat, open Settings > Members, choose **Invite someone**, and type the person's email address. Afloat shows an Invitation link **once**: copy it and send it yourself (Afloat sends no email). It works once and lasts 72 hours; if it expires or is lost, invite again. The person opens it, enters a name and a password, and is signed in. Any Member can invite. Registration and joining count every attempt that reaches the password hashing, successful ones too, under one key per address, so several people joining from the same home connection one after another can meet `429 TOO_MANY_ATTEMPTS` and a wait that starts at 1 second and doubles up to 5 minutes. Their Invitations are not used up: they wait out the `Retry-After` and try again ([Troubleshooting](troubleshooting.md#troubleshooting)).

### 5. Check that Afloat sees your visitors, not Caddy

Sign-in and registration are rate limited per visitor (see [`429`](troubleshooting.md#troubleshooting)). For that, Afloat has to learn each visitor's real address from Caddy. If it does not, every visitor looks like Caddy and they all share one limit, and nothing in the logs says so. Check it once:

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

If Caddy's address is what you see, the app's trust list (`AFLOAT_TRUSTED_PROXIES`) is not reaching Caddy. The compose file sets it to Docker's default address pools, `172.16.0.0/12` and `192.168.0.0/16`, and that is safe only while four conditions hold ([`docs/BOOTSTRAP.md` §14.5](../BOOTSTRAP.md#145-the-operator-stack)). Check them in order:

1. The app's port `16730` is not published (the compose file only `expose`s it). If you added a `ports:` entry for `app`, remove it.
2. Nothing but Caddy joined the `web` network. Anything else on it is a trusted proxy.
3. Your `Caddyfile` sets no `trusted_proxies`, so that Caddy overwrites an incoming `X-Forwarded-For` with the address it saw instead of passing it on.
4. The Docker daemon uses its **default** address pools. If the subnet printed above is outside `172.16.0.0/12` and `192.168.0.0/16` (custom `default-address-pools` in `10.0.0.0/8`, or Podman's `10.89.x`), add your pool to `AFLOAT_TRUSTED_PROXIES` in `docker-compose.yml`, comma-separated, and `docker compose up -d`.

The failure is safe (nobody can forge a key) but silent, which is why this check is here.
