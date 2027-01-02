# Local dev / lint / tests

The `Makefile` is a shell so far (`BOOTSTRAP.md` §11 step 1). `make help` is the current list; this
file grows as real targets land.

The database is one SQLite file the app owns (`docs/adr/go/0006`), at `AFLOAT_DATABASE_PATH`: a developer sets it
(`.env.example`; the default, `/data/afloat.db`, is the image's), and there is nothing to start. `make check`,
the integration tests, the conformance cases and `make test-migrations` need no docker. A query file with a byte
above 0x7F fails a guard test.

**Today:**

- `make setup` — fresh clone: `hooks-install` (pre-commit pii-guard, seeds the gitignored
  `.pii-patterns`) + `claude-install` (hook executable bits, seeds `.claude/settings.local.json`).
- `make doctor` — toolchain readout against `BOOTSTRAP.md` §3. Never fails.
- `make start-task` — before new work: refuses a dirty tree, checks GitHub access, then switches to
  `main` and fast-forwards it. The SessionStart hook runs it for you only when you are already on a
  clean `main`; from a feature branch, run it yourself when you mean to leave that branch.
- `make check` — the pre-push gate `pre-push-gate.sh` runs. `backend/` is wired (lint, build,
  `go test -race`, coverage), `frontend/` is wired (`check-frontend`), as are generated-code drift
  (Go and TypeScript) and the env-var docs gate. `make check` is
  `make check-backend` plus the frontend surface, and CI runs those two halves as two jobs, so a new
  surface goes into `check-backend` or `check-frontend` (never `check`'s own recipe, which no CI job
  runs), in the same commit that creates it. A step that passes says one line; one that fails also prints
  the lines that mark the failure and the last 60 lines of its output, so a red CI run says why.
- **Backup tests encrypt cheaply.** A real scrypt derivation (work factor 17) costs over a second under
  `-race`, enough to push `internal/backup` past `go test`'s 10-minute package limit (#392), so
  `fixture.newService` swaps in `internal/testutil/cheapscrypt`: the same age format at a factor that costs
  next to nothing. A new test there builds its Service through the fixture; `encrypt_test.go` holds
  production's default at 17, and only tests import the cheap package.
- **The conformance cases** (`contract/conformance/`, issue #28) run inside `go test ./...` (`backend/internal/conformance`,
  #276), so `make check` and CI's `check-backend` run them with everything else: the real server, built by the
  same assembly as the binary (`internal/app`), one per profile, served by `httptest` on a port the OS picks,
  over one SQLite file in a temporary directory. There is no script, port or flag; a case file that does not
  load fails the test. It runs under `-race` with every other package; the seed's hashes are at the cheapest
  Argon2 cost, so its ~700 sign-ins do not make it the slowest package. Read `contract/conformance/README.md` before adding a case — in particular, a case for a
  decision that has not landed pins today's accident. **It empties nothing of yours:** every case empties and
  re-seeds the test's own file, never the one `AFLOAT_DATABASE_PATH` names.
- **Frontend** (`frontend/`, React + Vite, BOOTSTRAP §3): `make frontend-install` (`npm ci`),
  `make frontend-dev` (Vite on 16730, `/api` proxied to the Go server on 16731, which `make backend-dev` runs; with no `.env` its database is `.run/dev/afloat.db`), `make seed` (an invented Household with six months of history, through the running backend's API, into an empty database; sign in as `demo@afloat.test` / `afloat-demo-pass`) and `make seed-topup` (that Household's Expenses up to now; a re-run adds nothing twice), `make preview` (the release build: `frontend-build`, then the binary, on 16734 with its own database under `.run/preview/`; `make preview-stop` stops it; clear its data by deleting that directory), `make check-frontend`
  (typecheck, ESLint, Prettier check, Vitest with coverage; part of `make check`), `make gen-ts`
  (regenerates `src/api/schema.gen.ts` from the contract; drift fails `make check`), and
  `make frontend-build`, which builds and copies `dist` into `backend/internal/web/dist` so the
  next `go build` embeds it (BOOTSTRAP §8). Bare copy in JSX is a lint **error**: every string lives
  in `src/locales/en-GB.json` and `id-ID.json`, and a test fails if the two key sets differ or a
  contract `ErrorCode` has no wording. The palette is one file, `src/styles/theme.css`.
- `make test-migrations` — applies `backend/internal/migrations/` with the goose CLI to a throwaway SQLite
  file: Up applies, the §7.1 in-place-edit hazard, and Down drops what Up created. Needs go and the
  `sqlite3` shell (`make doctor` says if it is missing), no docker; it is **not** in `make check`, which
  CI runs beside it as a job of its own. The schema's own rules (CHECKs, indexes, foreign keys, defaults)
  are Go tests in `backend/internal/migrations/schema_test.go`, which `make check` runs on a migrated
  file of each test's own. No test skips for want of a database: a file that cannot be created fails
  the test.
- `make db-reset` — deletes the development database file and its `-wal` and `-shm` (`AFLOAT_DATABASE_PATH`, from
  the environment or `.env`; it refuses to guess). The next start creates and migrates a fresh one. It is
  the other half of the in-place migration policy: editing `00001_baseline.sql` leaves a development
  database the boot-time schema check refuses to start against, and this is the fix.
- **Every test gets a database of its own**, a migrated SQLite file in its own temporary directory
  (`testutil.NewTestDB`), so no test sees another's rows and none needs a cleanup. `NewIsolatedDB` and
  `NewEmptyDB` are the same file under the names a test that alters the schema, or that wants none
  migrated, reads best under.
- **The binary's subcommands:** `afloat [serve|healthcheck|reset-password <email>|restore <file>]`; no argument is `serve`,
  anything else prints usage and exits 2, and only `reset-password` and `restore` take an argument. `healthcheck` probes
  `/api/health` on `127.0.0.1:$PORT` and needs no `AFLOAT_DATABASE_PATH`. `reset-password` (#118, `BOOTSTRAP.md`
  §5.1) is the operator's way back in: it opens `AFLOAT_DATABASE_PATH`, checks the schema and never migrates, then
  in one transaction replaces the User's password hash, deletes their sessions and clears their backoff keys.
  The password is never an argument: a terminal is prompted twice without echo, a pipe is read for one line
  (`go run ./cmd/afloat reset-password <email> < password-file` from `backend/`, with `AFLOAT_DATABASE_PATH` set;
  against the stack, `docker compose exec app /afloat reset-password <email>`, with `-T` and a pipe). Exit
  `0` done, `1` a refusal (nothing written), `2` usage. Its tests run it in-process and, for the lock
  contention cases, as a second process (the test binary re-run as the CLI, `TestMain`).
  `restore <file>` (#325, `docs/adr/go/0007`) is the operator's way to put a Backup's Household on an instance that
  lost it: same configuration, database checks and exit codes as `reset-password`, plus a Backup that is plain
  (`.json.gz`) or `.age` (the passphrase is asked once on a terminal, or is the first stdin line, before the Members'
  lines; #328). It loads the Household with the file's ids and sets a password for each live
  Member, in one transaction; it refuses an instance that already holds the Household, and an address another
  Household holds. From `backend/`, against a scratch database the server has already migrated (start
  `AFLOAT_DATABASE_PATH=/tmp/scratch.db AFLOAT_BACKUP_DIR=/tmp/scratch-backups go run ./cmd/afloat` once and stop it; the
  Household must not be in it, so a Backup taken from the development database refuses there, as it should):
  `AFLOAT_DATABASE_PATH=/tmp/scratch.db go run ./cmd/afloat restore path/to/backup.json.gz` prompts twice per Member
  on a terminal; piped, it reads one password per line in the order it prints to stderr (by email):
  `... restore backup.json.gz < passwords.txt`. Against the stack, `docker compose exec app /afloat restore
  /backups/<file>` (`-T` and a pipe for the lines). Its tests (`backend/cmd/afloat/restore_test.go`) take a real Backup
  from one test database and restore it into another, and sign the Members in through `POST /auth/local/login`; the
  loading, shared with the in-app Restore, is `backend/internal/backup/load.go`.
  Separately, at every boot the schema is checked against the baseline's (`BOOTSTRAP.md` §7.1), so a
  stale development database **refuses to start** and the fix is `make db-reset`.
- **Environment variables are documented in `BOOTSTRAP.md` §12**, and `scripts/check-env-docs.sh`
  (in `make check`) treats that table as the source of truth: it fails when the backend reads a name
  the table lacks, lacks one it lists, or defaults differently — including a duration spelled with a
  `d` suffix, which Go's `time.ParseDuration` rejects.
- `make image` — builds the container image (`Dockerfile`, BOOTSTRAP §14.4) as `afloat:local`, with
  `VERSION=dev`; the operator compose runs it with `AFLOAT_IMAGE=afloat AFLOAT_TAG=local`. Needs docker, so
  it is **not** in `make check`. Its CI mirror is `.github/workflows/image.yml`: path-filtered, so **never
  a required check**; it boots the amd64 image against a file on a named volume under `--read-only
  --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges:true`, asserts `/api/health`, the version and that
  `GET /` is HTML, boots a second time against a stale schema (a copy of the file with one column added,
  put back owned by 65532) and expects the refusal, and builds arm64 without running it. Its
  `operator-stack` job validates `docker-compose.yml`, asserts the port, network and volume conditions
  (the stack is `app` and `caddy`), boots the stack and checks health, HSTS, the redirect, a forged
  `X-Forwarded-For` (read from a copy of `login_attempts` taken with the app stopped; the image has no
  `sqlite3`, the runner does) and `Host`. `scripts/third-party-notices.sh` writes `/licenses/THIRD-PARTY-NOTICES` inside the
  build; it needs the stage's own toolchain, so run it through `make image`.
- **The operator stack** is the root `docker-compose.yml` with `Caddyfile` (BOOTSTRAP §14.5); there is no
  development compose file, so a bare `docker compose up` starts the operator stack and fails fast without
  `AFLOAT_TAG` and `AFLOAT_DOMAIN`. It is two services, `app` and `caddy`; the database is one SQLite file
  on the named volume `afloat-selfhost_data`, mounted at `/data`. To try it on a locally built image: `make image`, then
  `AFLOAT_IMAGE=afloat AFLOAT_TAG=local AFLOAT_DOMAIN=localhost docker compose up -d --wait`
  and `curl -k https://localhost/api/health` (needs ports 80 and 443 free; use `down -v` to throw it away).
  `make image` stamps `VERSION=dev`, so that call reports `"version":"dev"`; add `--build-arg VERSION=...`
  to `docker build` for another. `docker compose config` prints YAML: use `--format json` to pipe it to `jq`.
- **`SELF-HOSTING.md`** (repository root) and its chapters in `docs/self-hosting/` are the operator's guide to that stack and are maintained with it
  (BOOTSTRAP §14.5): a change to `docker-compose.yml`, `Caddyfile`, `selfhost.env.example`, a variable the
  compose file reads or the upgrade rules changes it in the same PR. Every command and log line it quotes
  was copied from a run against the real image, so re-run the ones you touch (`docker compose up -d` with
  `AFLOAT_DOMAIN=localhost` and `curl -k` covers most of them) and do not quote from memory. Its relative links
  are checked by hand: there is no link check in `make check`.
- `make lint-install` — installs the `GOLANGCI_VERSION` pinned in the `Makefile`. Optional locally if
  your own `golangci-lint` already matches. CI runs `make lint-install-prebuilt`, the same version as the
  release's linux-amd64 binary checked against `GOLANGCI_LINUX_AMD64_SHA256` (#185 D): a version bump
  updates both Makefile variables, or CI's download fails.
- **CI** (`.github/workflows/ci.yml`, on `pull_request` and pushes to `main`) has three jobs:
  `check-backend` runs `make check-backend` and `check-frontend` runs `make check-frontend` (the two
  halves of `make check`, side by side so CI costs the longer one, #185 C), and `migrations` runs
  `make test-migrations`, which takes minutes and so stays out of the local gate. Only `check-backend` saves the Go cache; every other job that sets up Go
  passes `cache: false` (#185 B). None needs docker, and nothing in CI
  skips for want of a database: the engine is a file the test creates, so a run that did not happen is a
  failure and not a skip. The job names are `release.yml`'s required list and `main`'s branch protection;
  see "Cutting a release", step 3.
- **Coverage** is produced by the gate, not beside it. `make check-go` always writes
  `backend/coverage.out`; the `check-backend` job uploads it to Codecov under the flag `backend-go`,
  and `check-frontend` uploads the frontend's under `frontend`. A separate coverage job would be a
  second run of the suite and the CI-mirrors-`make check` promise would stop being true. Policy
  lives in `codecov.yml`: a fixed 80% floor (not a delta gate, which would punish deleting dead
  code), **every status informational** until the numbers clear it, and an ignore list for generated
  code. The trap worth knowing: `go tool cover` counts statements, but Codecov normalises to
  **lines**, and only Codecov's number is what the gate reads — at `f56fbfc` that is 75.75%, against
  78.76% from the local tool. Compare like for like before concluding coverage moved. Re-validate that file after editing it — a malformed one is accepted silently
  and then ignored:
  `curl -X POST --data-binary @codecov.yml https://codecov.io/validate`.
- **The other workflows** run beside CI rather than inside it, because `check-backend` and
  `check-frontend` mirror `make check` and nothing else belongs in those jobs: `codeql.yml` (Go, manual build mode — autobuild looks at the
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
  locally, a CI job of its own like `migrations`.

Don't invent targets — if a task needs a dev command `make help` doesn't list, add it to the `Makefile`
(and here) rather than assuming one from Balances-v2 or Uruni carries over unchanged.

## Cutting a release

Tags are the maintainer's (`BOOTSTRAP.md` §13 item 6, §14.3): no agent pushes one.

1. `main` is green, on the commit you mean to tag. The release reads the checks once and does not
   wait, so a check still running is a failed release. Tag a commit whose checks completed: a later push
   to `main` cancels an earlier commit's runs, and a cancelled check fails `verify` too.
   If `00001_baseline.sql` changed after 30 Dec 2026, `docs/self-hosting/upgrade-from-alpha.5.md` is out of
   date: it holds a copy of the `mail_settings` table. Correct it and rehearse it, or remove it.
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
   and above the generated list what an operator must do to upgrade, because PR titles do not say it:
   - **The database:** whether `00001_baseline.sql` changed since the last release
     (`git diff <last tag> <tag> -- backend/internal/migrations/00001_baseline.sql`). If it did, say that the
     app refuses the old database, and link the by-hand step or say that there is none.
   - **The settings:** every one renamed, removed or newly required.

   Then publish it. A tag with a suffix is marked pre-release.
7. An operator can check an image came from this workflow at this commit:
   `gh attestation verify oci://ghcr.io/kerti/afloat:<tag> --repo kerti/afloat`.
