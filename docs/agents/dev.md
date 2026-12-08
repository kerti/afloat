# Local dev / lint / tests

The `Makefile` is a shell so far (`BOOTSTRAP.md` §11 step 1). `make help` is the current list; this
file grows as real targets land.

> **Pending: the SQLite move (`docs/adr/go/0006`, `draft`).** Everything below is what ships today. When
> slices 4 and 5 land: there is no Postgres to start, so `make db-up` and `db-down` go and `make db-reset`
> removes the database file; `make check`, the integration tests and `make conformance` need no docker
> (and `make conformance` stops emptying the developer's database); `make test-pg18` and
> `AFLOAT_REQUIRE_TEST_DB` go; `make test-migrations` runs goose against a throwaway file; the backend
> reads `DATABASE_PATH`, which a developer sets (the default, `/data/afloat.db`, is the image's); CI's
> `migrations`, `schema-pg18` and `conformance` jobs change or go together with `release.yml`'s required
> names and `main`'s branch protection. A query file with a byte above 0x7F fails a guard test. No
> target is added before its slice.

**Today:**

- `make setup` — fresh clone: `hooks-install` (pre-commit pii-guard, seeds the gitignored
  `.pii-patterns`) + `claude-install` (hook executable bits, seeds `.claude/settings.local.json`).
- `make doctor` — toolchain readout against `BOOTSTRAP.md` §3. Never fails.
- `make start-task` — before new work: refuses a dirty tree, checks GitHub access, then switches to
  `main` and fast-forwards it. The SessionStart hook runs it for you only when you are already on a
  clean `main`; from a feature branch, run it yourself when you mean to leave that branch.
- `make check` — the pre-push gate `pre-push-gate.sh` runs. `backend/` is wired (lint, build,
  `go test -race`, coverage), `frontend/` is wired (`check-frontend`), as are generated-code drift
  (Go and TypeScript), the env-var docs gate and the conformance case files. A new surface must be
  wired into `check` and into `.github/workflows/ci.yml` in the same commit that creates it (the two
  mirror step for step).
- `make conformance` — boots the backend from source and runs the black-box conformance suite against
  it (`contract/conformance/`, issue #28). Needs docker and a Go toolchain, so it is **not** in
  `make check`. `make check` compiles the module and runs `go test -short` there, which validates the
  committed case files without needing a live backend. Read `contract/conformance/README.md` before
  adding a case — in particular, a case for a decision that has not landed pins today's accident.
  An existing local volume from before the database was renamed to `afloat` needs `make db-reset`
  (destroys local data). **It empties the `afloat` database**: every case truncates every table and applies
  `contract/conformance/fixtures/seed.sql`, so anything a local run left in it is gone afterwards.
- **Frontend** (`frontend/`, React + Vite, BOOTSTRAP §3): `make frontend-install` (`npm ci`),
  `make frontend-dev` (Vite on 5181, `/api` proxied to the backend on 16703), `make check-frontend`
  (typecheck, ESLint, Prettier check, Vitest with coverage; part of `make check`), `make gen-ts`
  (regenerates `src/api/schema.gen.ts` from the contract; drift fails `make check`), and
  `make frontend-build`, which builds and copies `dist` into `backend/internal/web/dist` so the
  next `go build` embeds it (BOOTSTRAP §8). Bare copy in JSX is a lint **error**: every string lives
  in `src/locales/en-GB.json` and `id-ID.json`, and a test fails if the two key sets differ or a
  contract `ErrorCode` has no wording. The palette is one file, `src/styles/theme.css`.
- `make test-migrations` — applies `backend/internal/migrations/` with the goose CLI to a throwaway
  Postgres container: Up applies, the §7.1 in-place-edit hazard, and Down drops what Up created. Needs
  docker, so it is **not** in `make check`. The schema's own rules (CHECKs, indexes, foreign keys,
  defaults) are Go tests in `backend/internal/migrations/schema_test.go`, which `make check` runs —
  but like every integration test they **skip** when docker is down, and `make check` still reports
  green. Run it as `AFLOAT_REQUIRE_TEST_DB=1 make check` to make a missing docker fail instead.
- `make test-pg18` — the boot-time schema check's tests (`backend/internal/postgres`), the schema's own
  rules and the boot wiring in `cmd/afloat`, on PostgreSQL 18. `make check` runs the whole suite on 19,
  the default; the test container's image is `AFLOAT_TEST_PG_IMAGE` (`backend/internal/testutil`), and
  a test fails if it names a major the container is not. Needs docker, so it is **not** in `make check`;
  CI runs it as the `schema-pg18` job.
- **A test that alters the schema** takes its database from `testutil.NewIsolatedDB` (migrated) or
  `NewEmptyDB`: one database per test in the shared container, dropped after it, so the damage cannot
  reach the next test. `NewTestDB`'s `TRUNCATE` isolation is for tests that only write rows.
- **The binary's subcommands:** `afloat [serve|healthcheck]`; no argument is `serve`, anything else
  prints usage and exits 2. `healthcheck` probes `/api/health` on `127.0.0.1:$PORT` and needs no
  `DATABASE_URL`. At every boot the schema is checked against the baseline's (`BOOTSTRAP.md` §7.1), so a
  stale development database **refuses to start** and the fix is `make db-reset`.
- **Environment variables are documented in `BOOTSTRAP.md` §12**, and `scripts/check-env-docs.sh`
  (in `make check`) treats that table as the source of truth: it fails when the backend reads a name
  the table lacks, lacks one it lists, or defaults differently — including a duration spelled with a
  `d` suffix, which Go's `time.ParseDuration` rejects.
- `make image` — builds the container image (`Dockerfile`, BOOTSTRAP §14.4) as `afloat:local`, with
  `VERSION=dev`; the operator compose runs it with `AFLOAT_IMAGE=afloat AFLOAT_TAG=local`. Needs docker, so
  it is **not** in `make check`. Its CI mirror is `.github/workflows/image.yml`: path-filtered, so **never
  a required check**; it boots the amd64 image against a Postgres under `--read-only --tmpfs /tmp
  --cap-drop ALL --security-opt no-new-privileges:true`, asserts `/api/health`, the version and that
  `GET /` is HTML, boots a second time against a stale schema and expects the refusal, and builds arm64
  without running it. Its `operator-stack` job validates `docker-compose.yml`, asserts the port and
  network conditions, boots the stack and checks health, HSTS, the redirect, a forged
  `X-Forwarded-For` and `Host`. `scripts/third-party-notices.sh` writes `/licenses/THIRD-PARTY-NOTICES` inside the
  build; it needs the stage's own toolchain, so run it through `make image`.
- **The operator stack** is the root `docker-compose.yml` with `Caddyfile` (BOOTSTRAP §14.5), and the
  development Postgres is `docker-compose.dev.yml`: `make db-up`, `db-down` and `db-reset` name it, so a
  bare `docker compose up` starts the operator stack and fails fast without `AFLOAT_TAG`,
  `AFLOAT_DOMAIN` and `AFLOAT_DB_PASSWORD`. To try it on a locally built image: `make image`, then
  `AFLOAT_IMAGE=afloat AFLOAT_TAG=local AFLOAT_DOMAIN=localhost AFLOAT_DB_PASSWORD=$(openssl rand -hex 24) docker compose up -d --wait`
  and `curl -k https://localhost/api/health` (needs ports 80 and 443 free; use `down -v` to throw it away).
- **`SELF-HOSTING.md`** (repository root) is the operator's guide to that stack and is maintained with it
  (BOOTSTRAP §14.5): a change to `docker-compose.yml`, `Caddyfile`, `selfhost.env.example`, a variable the
  compose file reads or the upgrade rules changes it in the same PR. Every command and log line it quotes
  was copied from a run against the real image, so re-run the ones you touch (`docker compose up -d` with
  `AFLOAT_DOMAIN=localhost` and `curl -k` covers most of them) and do not quote from memory. Its relative links
  are checked by hand: there is no link check in `make check`.
- `make lint-install` — installs the `GOLANGCI_VERSION` pinned in the `Makefile`. Optional locally if
  your own `golangci-lint` already matches; CI runs exactly this, so bump the pin in one place.
- **CI** (`.github/workflows/ci.yml`, on `pull_request` and pushes to `main`) has four jobs: `check`
  runs `make check`, `migrations` runs `make test-migrations`, `schema-pg18` runs `make test-pg18`, and
  `conformance` runs `make conformance` — the last three need docker and minutes and so stay out of the
  local gate. It sets
  `AFLOAT_REQUIRE_TEST_DB=1`, which turns the integration tests' docker-missing skip into a failure —
  a runner that has docker must never report green on a suite that never ran.
- **Coverage** is produced by the gate, not beside it. `make check-go` always writes
  `backend/coverage.out`; the `check` job uploads it to Codecov under the flag `backend-go`. A
  separate coverage job would be a second run of the suite and the CI-mirrors-`make check` promise
  would stop being true. Policy
  lives in `codecov.yml`: a fixed 80% floor (not a delta gate, which would punish deleting dead
  code), **every status informational** until the numbers clear it, and an ignore list for generated
  code. The trap worth knowing: `go tool cover` counts statements, but Codecov normalises to
  **lines**, and only Codecov's number is what the gate reads — at `f56fbfc` that is 75.75%, against
  78.76% from the local tool. Compare like for like before concluding coverage moved. Re-validate that file after editing it — a malformed one is accepted silently
  and then ignored:
  `curl -X POST --data-binary @codecov.yml https://codecov.io/validate`.
- **The other workflows** run beside CI rather than inside it, because `check` mirrors `make check`
  and nothing else belongs in that job: `codeql.yml` (Go, manual build mode — autobuild looks at the
  repository root and finds no backend), `gitleaks.yml` (full history,
  and not the same thing as the local pre-commit pii-guard), and `govulncheck.yml` (Go only;
  reachability-based, so it reports a CVE only in a path the binary can reach). `release.yml` runs on a
  `v*` tag, not on a push or PR: see "Cutting a release" below. It is not `.github/release.yml`, which
  is GitHub's release-notes config (labels to headings).
- **Every action is pinned to a commit SHA** with a trailing `# vX.Y.Z` comment. The comment is not
  decoration — Dependabot reads it and rewrites both. `.github/dependabot.yml` groups minor and patch
  bumps per ecosystem; ungrouped, a week's bumps open a dozen PRs and each one burns a full CI run.

**Expected later, per `BOOTSTRAP.md`:**

- Playwright end-to-end tests against a real backend, once there is a flow worth driving: opt-in
  locally, a CI job of its own like `conformance`.

Don't invent targets — if a task needs a dev command `make help` doesn't list, add it to the `Makefile`
(and here) rather than assuming one from Balances-v2 or Uruni carries over unchanged.

## Cutting a release

Tags are the maintainer's (`BOOTSTRAP.md` §13 item 6, §14.3): no agent pushes one.

1. `main` is green, on the commit you mean to tag. The release reads the checks once and does not
   wait, so a check still running is a failed release. Tag a commit whose checks completed: a later push
   to `main` cancels an earlier commit's runs, and a cancelled check fails `verify` too.
2. Tag and push: `git tag vX.Y.Z-alpha.N <commit> && git push origin vX.Y.Z-alpha.N`. The guard accepts
   `vX.Y.Z`, or `vX.Y.Z-alpha.N`, `-beta.N`, `-rc.N`; anything else (a stray `vtest`) publishes nothing.
3. Wait for the run (`.github/workflows/release.yml`). `verify` refuses a commit that is not on `main` or
   whose required checks are not all green; nothing is pushed before it passes, so a failed run costs
   nothing: fix and tag the next `-alpha.N`. The required-check list in that job and `main`'s branch
   protection change together.
4. The image is built once at `ghcr.io/kerti/afloat:<tag>` for `amd64` and `arm64`, after an amd64 smoke
   boot that asserts `GET /api/health` reports the tag. The check is
   `docker buildx imagetools inspect ghcr.io/kerti/afloat:<tag>` (both platforms).
5. **Confirm the package is public.** Anonymous pull is what `SELF-HOSTING.md` tells an operator to rely
   on: `docker pull ghcr.io/kerti/afloat:<tag>` from a logged-out shell. The package took the public
   repository's visibility when `v0.1.0-alpha.1` was pushed, with no manual step; if it is ever not
   public, the visibility toggle is in the package's settings on GitHub.
6. The draft Release carries `docker-compose.yml`, `Caddyfile` and `selfhost.env.example` (with
   `AFLOAT_TAG=` set to the tag) and notes grouped by PR label (`.github/release.yml`). Write the digest,
   then publish it. A tag with a suffix is marked pre-release.
7. An operator can check an image came from this workflow at this commit:
   `gh attestation verify oci://ghcr.io/kerti/afloat:<tag> --repo kerti/afloat`.
