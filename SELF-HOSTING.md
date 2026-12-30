# Self-hosting Afloat

Afloat runs on your own Linux server as two containers: the app, which keeps its data in one SQLite file, and Caddy, which gives it HTTPS. One server is meant for one Household. It has no telemetry of any kind.

This page gets you running. The [chapters](#contents) cover the rest.

> **Afloat is `0.x`: an upgrade may not keep your data.** Until v1.0 a release can change the database in a way that means starting again. Use it only with data you are willing to enter again. See [Upgrading](docs/self-hosting/upgrade.md).

> **Read this guide at the tag of the release you run** (on GitHub, pick the tag in the branch menu). This version is for releases after `v0.1.0-alpha.5`. Up to that release the settings have other names, and **the names used here are ignored there without a message**: founding would stay open.

## Quick start

`example.com` stands for your own domain name throughout.

### 1. What you need

- A Linux server (`amd64` or `arm64`) with Docker Engine and Docker Compose v2 or newer.
- A domain name whose DNS you control. **Do not point it at the server yet.**
- Ports 80 and 443 free on the server and reachable from the internet. If a reverse proxy already holds them, follow [Behind a reverse proxy you already run](docs/self-hosting/reverse-proxy.md) instead.

### 2. Get the files

Pick a release from the [releases page](https://github.com/kerti/afloat/releases) and put its tag in the second line:

```sh
mkdir afloat && cd afloat
TAG=vX.Y.Z   # the release you will run
for f in docker-compose.yml Caddyfile selfhost.env.example; do
  curl -fsSLO "https://github.com/kerti/afloat/releases/download/$TAG/$f"
done
cp selfhost.env.example .env
```

Open `.env` and set `AFLOAT_DOMAIN` to your domain name, with no `https://` in front. `AFLOAT_TAG` already holds the release's tag.

### 3. Start it

```sh
docker compose up -d
docker compose ps
```

The app must say `healthy`. Caddy has no certificate yet, which is expected.

### 4. Create your account, then close the door

**Until you close founding, anyone who reaches the site can create a Household on it.** So do these in one go:

1. Create the DNS record: `A`, and `AAAA` if the server has IPv6.
2. Wait until this answers with `"status":"ok"`:

   ```sh
   curl https://example.com/api/health
   ```

3. Open `https://example.com`, choose **Create account**, and finish **Set up your Household**.
4. In `.env`, change `# AFLOAT_FOUNDING_DISABLED=false` to `AFLOAT_FOUNDING_DISABLED=true`, without the `#`. Then:

   ```sh
   docker compose up -d
   curl https://example.com/api/auth/methods
   ```

   The answer must contain `"founding_open":false`.

You are running. To add people, open Settings > Members and choose **Invite someone**.

### 5. Do these soon

- [Check that yours is the only Household](docs/self-hosting/install.md#check-that-yours-is-the-only-household).
- [Check that Afloat sees your visitors, not Caddy](docs/self-hosting/install.md#check-that-afloat-sees-your-visitors-not-caddy). If it does not, one person's wrong passwords slow everyone's sign-in.
- [Set up off-site storage](docs/self-hosting/backups.md#off-site-storage). Afloat makes Backups by itself, but they sit on the same disk as the database.

Something went wrong? See [Troubleshooting](docs/self-hosting/troubleshooting.md).

## Contents

Messages from the app name a section of this file. This table says where each one is.

| Chapter | What is in it |
|---|---|
| 1. [Installing](docs/self-hosting/install.md) | Requirements, memory and disk, the first run in detail, the two checks after it |
| 2. [Behind a reverse proxy you already run](docs/self-hosting/reverse-proxy.md) | Using your own Caddy, nginx or Traefik |
| 3. [Configuration](docs/self-hosting/configuration.md) | Every setting, and what the compose file fixes |
| 4. [Mail](docs/self-hosting/mail.md) | Setting up a relay, alerts, Backups by mail |
| 5. [Data and backups](docs/self-hosting/backups.md) | Where data lives, Backups, off-site storage, copying the database files |
| 6. [Restoring](docs/self-hosting/restore.md) | [A Backup on a new server](docs/self-hosting/restore.md#a-backup-on-a-new-server), [putting back a copy](docs/self-hosting/restore.md#put-a-copy-back), [If the database is damaged](docs/self-hosting/restore.md#if-the-database-is-damaged) |
| 7. [Upgrading](docs/self-hosting/upgrade.md) | The steps, [If the app refuses to start](docs/self-hosting/upgrade.md#if-the-app-refuses-to-start), [Rolling back](docs/self-hosting/upgrade.md#rolling-back), [The database copy before an upgrade](docs/self-hosting/upgrade.md#the-database-copy-before-an-upgrade) |
| 8. [Maintenance](docs/self-hosting/maintenance.md) | A forgotten password, health checks, verifying an image, uninstalling |
| 9. [Troubleshooting](docs/self-hosting/troubleshooting.md) | What you see, why, and what to do |
| Appendix: [From `v0.1.0-alpha.5`](docs/self-hosting/upgrade-from-alpha.5.md) | Keeping an `alpha.5` database |

## Licence

Afloat is licensed under the [GNU Affero General Public License v3.0](LICENSE). The image carries the licence and third-party notices; copy them out with `docker compose cp app:/licenses ./licenses`.

If you run a **modified** version of Afloat for other people, section 13 of the AGPL obliges you to offer them the source of your version. This is a pointer to the licence, not legal advice.
