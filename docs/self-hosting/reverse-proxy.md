# Behind a reverse proxy you already run

If the host already runs a reverse proxy that holds ports 80 and 443 (Caddy, nginx, Traefik), do not start Afloat's own Caddy. Start the app only, and let your proxy forward to the app over a Docker network they share.

1. Take the files and fill in `.env` as in [First run](install.md#first-run) steps 1 and 2. `AFLOAT_DOMAIN` is still required, because the compose file refuses to parse without it, but only the Caddy you are not starting reads it.
2. Next to `docker-compose.yml`, add a `docker-compose.override.yml` that also puts the app on your proxy's network. Compose reads this file on its own. Here the network is called `proxy`; use your own network's name:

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

   The app still publishes no port on the host.
3. Start the app by name, **every time**, now and after every upgrade:

   ```sh
   docker compose up -d app
   ```

   A plain `docker compose up -d` also starts Afloat's Caddy, which then fights your proxy for ports 80 and 443.

   ```text
   SERVICE   STATUS
   app       Up 12 seconds (healthy)
   ```
4. Point your proxy at `afloat-selfhost-app-1:16730`, the app's container name and port. Your proxy must terminate HTTPS, because the session cookie is `Secure`. It must also **set** `X-Forwarded-For` to the address it saw, not pass on one it received: that is condition 3 below, applied to your proxy. Caddy's `reverse_proxy` does this by default. For any other proxy, check its documentation.

   A Restore of a very large Household can take more than a minute. Once it is confirmed with the password it runs to the end whatever the proxy does: a proxy that gives up first loses only the answer. The person is then told that the outcome is not known, even when the Restore goes through, and has to look for themselves, so give the proxy a read timeout of at least 6 minutes. **Take a Backup now** may wait up to 15 minutes for its Backup. A proxy that gives up sooner loses only the answer: the Backup is still written, and pressing again is safe.
5. Found your Household ([First run](install.md#first-run) step 4), then run the check in step 5.

**What the trust list means on a shared network.** `AFLOAT_TRUSTED_PROXIES` trusts every address in `172.16.0.0/12` and `192.168.0.0/16`. Your proxy's network almost certainly falls inside those ranges, so the app believes `X-Forwarded-For` from **every** container on that network, not just your proxy. Condition 2 of [step 5](install.md#5-check-that-afloat-sees-your-visitors-not-caddy) no longer holds. Any of those containers could then send requests under a forged visitor address and dodge the sign-in rate limit. That is acceptable if you trust everything on that network. If you do not, give your proxy a fixed address on the network and set `AFLOAT_TRUSTED_PROXIES` in `docker-compose.yml` to that address alone, carrying the edit to every release you upgrade to.
