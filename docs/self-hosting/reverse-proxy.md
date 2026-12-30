# Behind a reverse proxy you already run

If Caddy, nginx or Traefik already holds ports 80 and 443, do not start Afloat's own Caddy. Start only the app, and let your proxy reach it over a Docker network they share.

1. Get the files and fill in `.env` as in the [quick start](../../SELF-HOSTING.md#2-get-the-files). `AFLOAT_DOMAIN` is still required, although only Afloat's Caddy reads it.
2. Next to `docker-compose.yml`, create `docker-compose.override.yml`. Here your proxy's network is called `proxy`; use its real name:

   ```yaml
   services:
     app:
       networks:
         - web
         - proxy

   networks:
     proxy:
       external: true
   ```

3. Start the app **by name, every time**, after an upgrade too. Where this guide says `docker compose up -d`, use this instead, or Afloat's Caddy starts and fights yours for the ports:

   ```sh
   docker compose up -d app
   ```

4. Point your proxy at `afloat-selfhost-app-1:16730`. It must:
   - **serve HTTPS**, because the session cookie is sent only over HTTPS;
   - **set `X-Forwarded-For` to the address it saw**, not pass on one it received. Caddy's `reverse_proxy` does this by default; for another proxy, read its documentation;
   - **leave the `Host` header unchanged**;
   - **wait long enough for an answer** (see below).
5. [Found your Household and close founding](install.md#found-your-household), then run [both checks](install.md#check-that-yours-is-the-only-household).

## Timeouts

Set your proxy's read timeout to at least these:

| Action | Read timeout |
|---|---|
| Restore, and **Send a Backup now** | 6 minutes |
| **Take a Backup now** | 15 minutes |

A proxy that gives up sooner loses only the answer: the work still finishes. The person is then told that the outcome is not known, and has to look for themselves.

## Who can forge an address

Afloat believes `X-Forwarded-For` from **every** container on your proxy's network, because that network almost certainly lies in the ranges it trusts. Any of them could dodge the sign-in limit under a made-up address. If you do not trust them all, give your proxy a fixed address and set `AFLOAT_TRUSTED_PROXIES` in `docker-compose.yml` to that address alone. Carry that edit to every release you upgrade to.
