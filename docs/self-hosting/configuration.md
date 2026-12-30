# Configuration

You set these in `.env`, next to `docker-compose.yml`:

| Variable | Required | What it is |
|---|---|---|
| `AFLOAT_DOMAIN` | yes | The host name Caddy serves and gets a certificate for. |
| `AFLOAT_TAG` | yes | The release to run, an exact tag. |
| `AFLOAT_IMAGE` | no | The image to run. Defaults to `ghcr.io/kerti/afloat`. Change it only to pull from a registry of your own. |
| `AFLOAT_SMTP_HOST`, `AFLOAT_SMTP_PORT`, `AFLOAT_SMTP_USERNAME`, `AFLOAT_SMTP_PASSWORD`, `AFLOAT_EMAIL_FROM_ADDRESS` | no | Mail. Off until `AFLOAT_SMTP_HOST` is set, and then the port and the sender are required. See [Mail](mail.md#mail). |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB`, `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | no | Mail's two limits. Defaults `20` and `10`. See [Mail](mail.md#mail). |
| `AFLOAT_FOUNDING_DISABLED` | no | Defaults to `false`. Set it to `true` once you have founded your Household: registration and founding are then refused (`403 FOUNDING_DISABLED`) and the only way to a new account is an Invitation. It never stops sign-in or joining by an Invitation. |
| `AFLOAT_SCHEDULE_MINUTE` | no | The minute of every hour (UTC) at which the app runs its Backups, uploads and the like. The compose file already passes it with its default, `20`; set it in `.env` to change it. A value that is not a whole number from 0 to 59 refuses boot. If you run several instances on one box, give each its own minute, at least 5 minutes apart, so their passes do not meet in memory. |

The compose file fixes the rest, deliberately:

- **`AFLOAT_COOKIE_SECURE=true`.** The session cookie is `Secure`, so a browser sends it only over HTTPS, which Caddy provides. It is not a choice here.
- **`AFLOAT_TRUSTED_PROXIES=172.16.0.0/12,192.168.0.0/16`.** The ranges Afloat believes a forwarded client address from, so that the rate limit keys on the visitor and not on Caddy. The four conditions that make it safe, and what to do if the daemon uses other address pools, are in [step 5 of First run](install.md#5-check-that-afloat-sees-your-visitors-not-caddy).
- **`AFLOAT_LOG_FORMAT=json`.** One JSON object per line on standard output, read with `docker compose logs`. A request line carries the method, path, status, duration and a request id, and no client address. A Restore or its undo, a Backup download, a change to the Backup passphrase or to off-site storage, Backups by mail being turned on, and a refused current password each add a `security event` line that does hold the client's address (the one the rate limit keys on), with the Household's and the Member's ids, and no name, email address, password, passphrase or key.
- **`PORT=16730`, never published.** Only Caddy, on the `web` network, can reach the app.
- **`AFLOAT_BACKUP_DIR`** (from `v0.1.0`), left at its default, `/backups`: the `backups` volume, owned by the app's user (uid 65532) like `/data`. A directory the app cannot write refuses boot.
- **`stop_grace_period: 30s`.** Shutdown takes up to `AFLOAT_SHUTDOWN_TIMEOUT` (default `10s`) for the requests in flight, then a fixed 10 s for the background jobs. `stop_grace_period` must exceed `AFLOAT_SHUTDOWN_TIMEOUT` + 10 s, with margin, so if you raise the timeout, raise the grace period too.
- **`AFLOAT_DATABASE_PATH`**, left at its default, `/data/afloat.db`. `/data` is the one named volume, `afloat-selfhost_data`; the image makes it owned by the app's user (uid 65532), and a new volume copies that. There is no database server and no database password.
- **Hardening.** The app runs with a read-only root filesystem (`/tmp` is a tmpfs, `/data` the volume), every Linux capability dropped and `no-new-privileges`; Caddy drops every capability except `NET_BIND_SERVICE`. Each service rotates its own log (10 MB, 3 files) and restarts with `unless-stopped`. The app's own image has no shell.
- **HSTS** is set by Caddy (`Strict-Transport-Security: max-age=31536000`), without `includeSubDomains` or `preload`, because the domain may serve other things Afloat knows nothing about.

Every other backend variable, with its default, is in [`docs/BOOTSTRAP.md` §12](../BOOTSTRAP.md#12-environment-variables); this stack leaves them all at their defaults. To change one, add it under `app` > `environment` in `docker-compose.yml`, and carry that edit to the file of every release you upgrade to.
