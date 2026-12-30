# Installing

The [quick start](../../SELF-HOSTING.md#quick-start) is the short form of this chapter. Here are the requirements in full, what each step does, and the two checks to run once afterwards.

## Requirements

- **Server:** Linux on `amd64` or `arm64`, with Docker Engine and Docker Compose v2 or newer (`docker compose`, not `docker-compose`).
- **Network:** a domain name you control. Ports 80/tcp, 443/tcp and 443/udp (HTTP/3) free and reachable from the internet; Caddy needs 80 and 443 to get its certificate. If a reverse proxy holds them, see [Behind a reverse proxy you already run](reverse-proxy.md).
- **Disk:** a local filesystem for Docker's volumes. SQLite does not work safely on a network share (NFS, SMB).
- **Tools:** `curl` and a browser. `sqlite3` on the server too (the `sqlite3` package on Debian and Ubuntu), for the check below and for proving a copy of the database whole. The Afloat image has no shell and no `sqlite3`.

### Memory and disk

Measured once, on `arm64` in a VM on a laptop, so yours will differ. Look with `docker stats --no-stream`.

| | App | Caddy |
|---|---|---|
| Idle | 36 MiB | 14 MiB |
| After 80 sign-ins, 8 at a time | 203 MiB | 16 MiB |
| While encrypting or decrypting a Backup | up to 174 MiB | |

Leave about 180 MiB for the app if you use off-site storage or Backups by mail, and more if people sign in at the same time. The image is 28 MB, and a new database 400 KiB.

## First run

### Get the files

Take `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` from the [release](https://github.com/kerti/afloat/releases) you will run, never from `main`, which may be ahead of the image. The commands are in the [quick start](../../SELF-HOSTING.md#2-get-the-files).

Two values in `.env` are required: `AFLOAT_DOMAIN`, a bare host name, and `AFLOAT_TAG`, an exact release tag (there is no `latest`). There is no database password. This prints nothing when both are set, and names the blank one when not:

```sh
docker compose config --quiet
```

### Start the stack

**Bringing a Household from another server?** Stop here and go to [Restoring](restore.md): the steps are different.

```sh
docker compose up -d
docker compose ps --format 'table {{.Service}}\t{{.Status}}'
```

```text
SERVICE   STATUS
app       Up 13 seconds (healthy)
caddy     Up 8 seconds
```

Caddy starts once the app is healthy. It has no health check of its own. `docker compose logs app` ends like this:

```text
app-1  | {"time":"2026-12-30T12:18:24.058808268Z","level":"INFO","msg":"schema matches this version"}
app-1  | {"time":"2026-12-30T12:18:24.07708728Z","level":"INFO","msg":"listening","port":16730,"version":"v0.1.0-test.4"}
```

If it has a `"msg":"fatal"` line instead, see [Troubleshooting](troubleshooting.md).

### Publish the name

Create the DNS record only now. Caddy answers only for `AFLOAT_DOMAIN`, so until the name is published, someone who does not know it cannot reach the app and found a Household before you. If the record already exists, you are already exposed: found yours and close founding at once.

Caddy asks a public certificate authority (Let's Encrypt, or ZeroSSL) for a certificate, which works once the name points here and ports 80 and 443 are open. It tries again by itself. To make it try at once:

```sh
docker compose restart caddy
```

When it has worked, this prints a line:

```sh
docker compose logs caddy | grep 'certificate obtained successfully'
```

### Found your Household

Open the site and choose **Create account**. The password needs at least 10 characters and must not be a common one. This opens a registration that lasts 15 minutes and creates nothing yet; **Set up your Household** completes it. If that screen shows an error, choose **Try again**. If it is gone, choose **Create account** again.

The Household is called `<name>'s Household` and has one Pocket, `Cash`. You can rename both in Settings.

### Close founding

Set `AFLOAT_FOUNDING_DISABLED=true` in `.env` and run `docker compose up -d`. Then:

```sh
curl https://example.com/api/auth/methods
```

```text
{"founding_open":false,"google":false,"local":true}
```

Registration is now refused, and the sign-in screen no longer offers **Create account**. Signing in and joining by an Invitation still work.

### Invite the others

In Settings > Members, choose **Invite someone** and type their email address. Afloat shows an Invitation link **once**: copy it and send it yourself, because Afloat does not mail it. It works once and lasts 72 hours. Any Member can invite.

If several people join one after another from the same home connection, some may be told to wait, up to 5 minutes. Their Invitations still work after the wait ([why](troubleshooting.md#too-many-attempts-429)).

## Check that yours is the only Household

Someone could have founded a Household between your DNS record and your closing the door. Copy the database out and count. The site answers `502` for the few seconds the app is stopped:

```sh
docker compose stop app
docker compose cp app:/data/. ./afloat-check
docker compose start app
sqlite3 afloat-check/afloat.db 'SELECT count(*) FROM households'
```

- **`1`:** all is well.
- **`0`:** your founding did not finish. Open founding again if you closed it, finish it in the browser, close it, and count again.
- **`2` or more:** someone else founded one too. If you have entered nothing yet, remove everything with `docker compose down -v`, set `AFLOAT_FOUNDING_DISABLED` back to `false`, and start again from [Start the stack](#start-the-stack). Do not repeat this in a loop: it also deletes the certificate, and the authority limits how often you get one.

Delete `afloat-check` afterwards: it holds your password hash.

## Check that Afloat sees your visitors, not Caddy

Afloat slows down repeated wrong passwords per visitor address, and learns that address from Caddy. If it does not, all visitors share one limit, and nothing in the logs says so. Check it once:

1. On a phone on **mobile data**, not your Wi-Fi, open the site and sign in with a wrong password, once.
2. On the server:

   ```sh
   docker compose stop app
   docker compose cp app:/data/. ./afloat-check
   docker compose start app
   sqlite3 -header -column afloat-check/afloat.db 'SELECT key, failure_count FROM login_attempts ORDER BY key'
   ```

3. The `ip:` row must show the phone's **public** address (an IPv6 one appears as its `/64`). Then delete `afloat-check`.

A private address there (`172.…` or `192.168.…`) means Afloat does not believe Caddy. An attempt made from the server itself always shows one, so it tells you nothing.

### If you see a private address

`docker-compose.yml` tells Afloat to believe proxies in Docker's default address ranges, `172.16.0.0/12` and `192.168.0.0/16`. That is safe and works while four things are true. Check them in order:

1. **The app's port `16730` is not published.** Remove any `ports:` entry you added to `app`.
2. **Only Caddy is on the `web` network with the app.** Afloat believes anything else on it too.
3. **Your `Caddyfile` sets no `trusted_proxies`.** Caddy then replaces an incoming `X-Forwarded-For` instead of passing it on.
4. **Docker uses its default address ranges.** This prints yours:

   ```sh
   docker network inspect afloat-selfhost_web --format '{{range .IPAM.Config}}{{.Subnet}}{{end}}'
   ```

   If it is outside both ranges (Podman's `10.89.x`, or your own `default-address-pools`), add it to `AFLOAT_TRUSTED_PROXIES` in `docker-compose.yml`, separated by a comma, and run `docker compose up -d`.
