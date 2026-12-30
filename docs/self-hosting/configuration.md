# Configuration

Set these in `.env`, next to `docker-compose.yml`, then run `docker compose up -d`.

| Variable | Default | What it is |
|---|---|---|
| `AFLOAT_DOMAIN` | required | The host name Caddy serves and gets a certificate for. No `https://`, no path. |
| `AFLOAT_TAG` | required | The release to run, an exact tag. |
| `AFLOAT_IMAGE` | `ghcr.io/kerti/afloat` | The image. Change it only to pull from a registry of your own. |
| `AFLOAT_FOUNDING_DISABLED` | `false` | Set it to `true` once you have founded your Household. The only way to a new account is then an Invitation. It never stops sign-in. |
| `AFLOAT_SCHEDULE_MINUTE` | `20` | The minute of every hour (UTC), 0 to 59, at which Backups and uploads run. Give several instances on one server minutes at least 5 apart. |
| `AFLOAT_SMTP_HOST`, `AFLOAT_SMTP_PORT`, `AFLOAT_SMTP_USERNAME`, `AFLOAT_SMTP_PASSWORD`, `AFLOAT_EMAIL_FROM_ADDRESS` | unset | [Mail](mail.md). Off until the host is set. |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB` | `20` | [Mail](mail.md): the largest attachment. |
| `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | `10` | [Mail](mail.md): the least time between Backups mailed to one Member before **Send a Backup now** works again. |

A value the app cannot use stops it starting, with a log line that names the variable.

## What the compose file fixes

These are set on purpose. If you change one in `docker-compose.yml`, carry the edit to every release you upgrade to.

- **`AFLOAT_COOKIE_SECURE=true`**: the session cookie travels only over HTTPS.
- **`AFLOAT_TRUSTED_PROXIES`**: the address ranges Afloat believes a visitor's address from. [What makes that safe](install.md#if-you-see-a-private-address).
- **`AFLOAT_LOG_FORMAT=json`**: one JSON object per line. See [Logs](maintenance.md#logs).
- **`PORT=16730`**, never published. Only the proxy can reach the app.
- **`stop_grace_period: 30s`**: must stay longer than `AFLOAT_SHUTDOWN_TIMEOUT` (`10s`) plus 10 seconds. Raise both together.
- **Two volumes**, `/data` and `/backups`, owned by the app's user, uid 65532. The app refuses to start if it cannot write to either.
- **Hardening:** the app's root filesystem is read-only, and both containers drop the Linux capabilities they do not need. Each keeps at most three log files of 10 MB.
- **HSTS**, set in the `Caddyfile` for one year, without `includeSubDomains`, because the domain may serve other things.

Every other variable of the app is in [`BOOTSTRAP.md` §12](../BOOTSTRAP.md#12-environment-variables). To change one, add it under `app` > `environment` in `docker-compose.yml`.
