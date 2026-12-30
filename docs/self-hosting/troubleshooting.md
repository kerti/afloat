# Troubleshooting

Start with `docker compose ps` and `docker compose logs app`. When the app refuses to start, the log has a line with `"msg":"fatal"` that says why.

| What you see | Go to |
|---|---|
| The browser warns about the certificate | [No certificate](#no-certificate) |
| `docker compose` stops with an error | [Compose errors](#compose-errors) |
| `schema does not match` | [If the app refuses to start](upgrade.md#if-the-app-refuses-to-start) |
| `the database at … is damaged` | [If the database is damaged](restore.md#if-the-database-is-damaged) |
| `not writable`, or no change can be saved | [The app cannot write](#the-app-cannot-write-its-database-or-its-backups) |
| `refusing to migrate` | [The database copy before an upgrade](upgrade.md#the-database-copy-before-an-upgrade) |
| `502` | The app is stopped, starting or refusing to start. Look at its log. |
| Sign-in says to wait | [Too many attempts](#too-many-attempts-429) |
| Signed out at once, or `CROSS_SITE_REQUEST_BLOCKED` | [Sign-in does not hold](#sign-in-does-not-hold) |
| "This instance isn't accepting new accounts" | Founding is closed, as it should be. New people need an [Invitation](install.md#invite-the-others). |
| Forgotten password | [A forgotten password](maintenance.md#a-forgotten-password) |
| A mail does not arrive | [When a mail does not arrive](mail.md#when-a-mail-does-not-arrive) |

## No certificate

Check in this order, then run `docker compose restart caddy`:

1. **DNS:** the `A` record points at this server. So does the `AAAA` record, if there is one; a stale one is a common cause.
2. **Ports:** 80 and 443 are open from the internet, in the provider's firewall as well as the server's.
3. **Limits:** the certificate authority limits failed requests. Fix the cause, then wait. Do not delete the `caddy-data` volume: that makes it worse.

`docker compose logs caddy` has the authority's reason.

## Compose errors

- **`required variable AFLOAT_TAG is missing a value`** (or `AFLOAT_DOMAIN`): it is blank in `.env`, or you are not in the directory that holds `.env`.
- **`manifest unknown`:** there is no release with the tag in `AFLOAT_TAG`.
- **`Bind for 0.0.0.0:80 failed: port is already allocated`:** something else holds the port. See [Behind a reverse proxy you already run](reverse-proxy.md).
- **`FOUNDING_DISABLED is now AFLOAT_FOUNDING_DISABLED`:** rename it in `.env`. See [Upgrading](upgrade.md#before-you-start-where-are-you-coming-from).

## The app cannot write its database or its Backups

The app runs as user 65532 and must own its two volumes. It refuses to start when it cannot write to a directory:

```text
app-1  | {"time":"2026-12-10T17:04:28.352600364Z","level":"ERROR","msg":"fatal","err":"the database directory /data is not writable by this process: open /data/.afloat-write-check-2000702240: permission denied"}
```

If only the database **file** has the wrong owner, the app starts, but no change is saved and the log has `"sqlite_code":8`.

Usual causes, and what to do:

- **You put files in with `docker compose cp`.** Put them in again as in [Put a copy back](restore.md#put-a-copy-back).
- **You replaced a volume with a directory of your own.** Use the named volumes of the compose file, which get the right owner by themselves.
- **The `backups` volume is missing from your compose file.** The message names `AFLOAT_BACKUP_DIR`. Take the file from the release again.

Do not make `/data` or `/backups` writable for everyone.

If `/backups` fills up while the app runs, only Backups fail. The log has the reason, such as `no space left on device`.

## Too many attempts (429)

Each wrong password starts a wait for that visitor's address and that email address: 1 second, then double, up to 5 minutes. It is never a lock. After the wait, the right password works and clears it.

Creating an account and joining by an Invitation have a wait of their own per address, and there successful ones count too. So several people joining from one connection may have to wait. Their Invitations stay valid.

**If one person's typos slow everyone down,** Afloat does not see its visitors' addresses: [check that](install.md#check-that-afloat-sees-your-visitors-not-caddy).

## Sign-in does not hold

- Open Afloat only at `https://` and the exact name in `AFLOAT_DOMAIN`. The session cookie does not work over plain HTTP.
- `403 CROSS_SITE_REQUEST_BLOCKED` means that a proxy in front changes the `Host` header. Make it pass `Host` on unchanged.
