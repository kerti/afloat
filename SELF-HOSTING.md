# Self-hosting Afloat

Afloat runs as two containers: the Afloat app (one Go binary that serves the API and the web app, and keeps its data in one SQLite file on a Docker volume) and Caddy in front of it for HTTPS. It is meant to be run for one Household (close founding once you have founded it), and it has no telemetry of any kind.

This file is for someone who can run `docker compose` and has not seen the repository. Follow it top to bottom the first time. `example.com` in every command stands for your own `AFLOAT_DOMAIN`.

> **Status: `0.x` pre-release.** Images are published to `ghcr.io/kerti/afloat`. The tag to run is the one set in the `selfhost.env.example` of the release you take the files from. Read [Read this first](docs/self-hosting/upgrade.md#read-this-first-afloat-is-0x) before you put anything into it that you could not enter again.

## Contents

- [install.md](docs/self-hosting/install.md)
- [reverse-proxy.md](docs/self-hosting/reverse-proxy.md)
- [configuration.md](docs/self-hosting/configuration.md)
- [mail.md](docs/self-hosting/mail.md)
- [backups.md](docs/self-hosting/backups.md)
- [restore.md](docs/self-hosting/restore.md)
- [upgrade.md](docs/self-hosting/upgrade.md)
- [upgrade-from-alpha.5.md](docs/self-hosting/upgrade-from-alpha.5.md)
- [maintenance.md](docs/self-hosting/maintenance.md)
- [troubleshooting.md](docs/self-hosting/troubleshooting.md)

## Licence

Afloat is licensed under the [GNU Affero General Public License v3.0](LICENSE). The image carries the licence and the notices owed by everything compiled or bundled into it under `/licenses` (`LICENSE` and `THIRD-PARTY-NOTICES`). The image has no shell, so copy them out of the running container:

```sh
docker compose cp app:/licenses ./licenses
```

If you run a **modified** version of Afloat for other people, the AGPL's network-use clause (section 13) obliges you to offer those people the source of your modified version. This is a pointer to the licence, not legal advice: read it, and ask someone qualified if it matters to you.
