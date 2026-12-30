# Maintenance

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

The command is not in `v0.1.0-alpha.1` or `v0.1.0-alpha.2`, and on those releases there is no reset. If other Members can still sign in, one of them can invite you again under a different email address (Settings > Members). That creates a new account and leaves the old one as it was. If that was the only Member, the way out is to start the database again ([Upgrading](upgrade.md#upgrading), "start again").

## Checking what runs

```sh
docker compose ps
docker compose logs --tail 20 app
curl https://example.com/api/health
```

`/api/health` is unauthenticated, so the last one works from anywhere and needs no shell on the server. Its `version` is the release tag the image was built from. The examples from here on were captured on `v0.1.0-alpha.1`, the release published when this guide was written: use your own tag.

**For a monitor:** `status` says whether the app can serve (`503` and `degraded` when it cannot reach its database). The answer also carries `"offsite":"needs_attention"` while the [off-site settings](backups.md#off-site-storage) file is there, or cannot be checked, and cannot be used, which turns off-site storage and Backups by mail off for every Household until you fix it (the Backup passphrase lives in the same file). The reason is in `docker compose logs app`, in the line `backup: off-site is off, the settings file needs attention`. It changes neither `status` nor the HTTP status, so alert on the field itself, after two probes in a row that carry it: editing the file by hand can show it for a moment. A change of the file can take a few seconds to show. It is absent when the file is good or there is none. It does not report a failing upload.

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
