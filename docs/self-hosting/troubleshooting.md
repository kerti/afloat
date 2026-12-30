# Troubleshooting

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

The fix is the owner. Put the files in again with the `busybox` line of [Put a copy back into a fresh stack](backups.md#data-and-backups), onto a volume made by `docker compose create app`, not by hand. Do not make `/data` writable by everyone.

**`429` on sign-in or registration.** A wrong password starts a wait for that visitor's address and for that email address: 1 second after the first failure, doubling with each further failure, up to 5 minutes. A request inside the wait is answered `429 TOO_MANY_ATTEMPTS` with a `Retry-After` header in seconds, and the app shows how long to wait. It is a wait, never a lock: a correct sign-in after the wait works and clears it, and a visitor who stays away for about 10 minutes after the wait ended starts again from 1 second. The current password Afloat asks for once you are signed in has a count of its own, forgotten when the right password is given, or once a day has passed after the wait without another wrong one. Registration has its own count with the same curve, keyed on the address, so failed sign-ins do not close registration and the other way round. It counts every attempt that reaches the password hashing, successful ones too, and joining by an Invitation counts under the same key: several people joining from the same home connection, one after another, can meet a `429` and a wait that doubles up to the 5 minutes. A refused join uses up nothing, so the Invitation still works once they wait out the `Retry-After`. In the log it is a request with `"status":429`:

```text
app-1  | {"time":"2026-12-05T15:52:49.412439088Z","level":"INFO","msg":"request","method":"POST","path":"/api/auth/local/login","status":401,"duration_ms":65,"request_id":"001057e262b08294"}
app-1  | {"time":"2026-12-05T15:52:49.437442248Z","level":"INFO","msg":"request","method":"POST","path":"/api/auth/local/login","status":429,"duration_ms":0,"request_id":"d08390fe44206188"}
```

Behind this stack the wait is **per visitor**, not per instance, as long as [the check in step 5](install.md#5-check-that-afloat-sees-your-visitors-not-caddy) passes. If one person's typos lock everyone out, that check is failing.

**A browser that will not hold a session** (you sign in and are asked to sign in again, or sign-in is refused). Two causes:

- The session cookie is `Secure`: a browser keeps it only for an `https://` address. Reach Afloat only through `https://` and the exact name in `AFLOAT_DOMAIN`. Plain HTTP is redirected (`308`); the cookie is `HttpOnly; Secure; SameSite=Lax`.
- Afloat refuses a change request whose `Origin` is another site than the one it was sent to, with `403 CROSS_SITE_REQUEST_BLOCKED`. Another proxy in front of Caddy that changes the `Host` header does this. The compose stack passes `Host` through unchanged; do not rewrite it.

**"This instance isn't accepting new accounts".** `AFLOAT_FOUNDING_DISABLED=true` is set. That is the intended state once you have founded your Household; a new Member needs an Invitation ([First run](install.md#4-found-your-household-before-anyone-else-can), item 5).

**The app refuses to start and says the database is damaged.** [If the database is damaged](restore.md#if-the-database-is-damaged).

**The app refuses to start with a schema line.** [Upgrading](upgrade.md#if-the-app-refuses-to-start).

**I forgot my password.** [Getting back in](maintenance.md#getting-back-in).
