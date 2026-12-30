# Maintenance

## A forgotten password

Afloat mails no password resets. You set a new one on the server, with the stack running:

```sh
docker compose exec app /afloat reset-password sari@example.test
```

```text
New password: 
Repeat the new password: 
Password reset. Every session of that account was signed out, and its sign-in backoff cleared; it signs in with the new password.
```

- The password needs at least 10 characters and must not be a common one.
- Never add `-u root`: the app could then no longer write its database.
- `no active account has that email address` means that nothing changed: the address is wrong, or the Member was removed.
- An account that never had a password cannot be given one this way.
- A wait after many wrong passwords can still hold for that network address, for up to 5 minutes.

From a script, pass the password as the first line of a file, then delete the file:

```sh
docker compose exec -T app /afloat reset-password sari@example.test < password.txt
```

## Check what runs

```sh
docker compose ps
docker compose logs --tail 20 app
curl https://example.com/api/health
```

`/api/health` needs no sign-in, so a monitor can use it:

| Answer | Meaning |
|---|---|
| `"status":"ok"` | The app can serve. |
| `503` and `"status":"degraded"` | It cannot reach its database. |
| `"version"` | The release that runs. |
| `"offsite":"needs_attention"` | The off-site settings file cannot be used, so off-site storage and Backups by mail are off for everyone. The log says why. Alert only when two checks in a row show it. |

It does not report a failing upload. [Mail alerts](mail.md#alerts) do.

## Logs

`docker compose logs app` prints one JSON object per line. A normal request line has no visitor address. A `security event` line does: Afloat writes one for a Restore, a Backup download, a change to the passphrase or to off-site storage, turning on Backups by mail, and a wrong current password. No line holds a name, an email address, a password or a key.

## Verify an image

Release images carry a signed statement that this repository's release workflow built them. Check one with the [GitHub CLI](https://cli.github.com), signed in, before you run it:

```sh
gh attestation verify oci://ghcr.io/kerti/afloat:v0.1.0-alpha.1 --repo kerti/afloat
```

It must say `✓ Verification succeeded!`, and the *Signer workflow* line must name `release.yml` and your tag. If it fails, do not run the image.

This proves where the image came from, not that the code has no defects. It does not cover Caddy, which the compose file pins by digest, or the three files you download.

To compare the image you have with the digest on the release page:

```sh
docker image inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1 --format '{{json .RepoDigests}}'
```

The image also carries a list of what is in it, and how it was built:

```sh
docker buildx imagetools inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1 --format '{{ json .SBOM }}'
docker buildx imagetools inspect ghcr.io/kerti/afloat:v0.1.0-alpha.1 --format '{{ json .Provenance }}'
```

## Uninstall

This removes the containers and **keeps your data**; `docker compose up -d` brings it back:

```sh
docker compose down
```

**This also deletes the database, the Backups and the certificate, and cannot be undone.** [Copy the database files](backups.md#copy-the-database-files-by-hand) first if you might want them:

```sh
docker compose down -v
```

Then delete the files, any copies you made, the DNS record, and the image: `docker image rm` with `ghcr.io/kerti/afloat:` and your tag.
