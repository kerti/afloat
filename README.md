# Afloat

**How much is left to spend today?**

Set a Monthly Budget, capture Expenses in seconds, and get one number on the first screen.

[Self-hosting](SELF-HOSTING.md) · [Vision](docs/VISION.md) · [The domain model](docs/CONTEXT.md)

[![CI](https://github.com/kerti/afloat/actions/workflows/ci.yml/badge.svg)](https://github.com/kerti/afloat/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/kerti/afloat?include_prereleases&sort=semver&label=release)](https://github.com/kerti/afloat/releases)
[![codecov](https://codecov.io/gh/kerti/afloat/branch/main/graph/badge.svg)](https://codecov.io/gh/kerti/afloat)
[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](LICENSE)

## What it is

You know roughly what you earn and roughly what you have. What you don't know, on any given Tuesday,
is how much you can safely spend from here to the end of the month. Afloat answers that, with a State
beside the number:

| State | Meaning |
|---|---|
| **Afloat** | Spending is at or near the intended pace. Nothing to do. |
| **Drifting** | Spending is running faster than the intended pace. Recoverable with mild attention. |
| **Taking on water** | At this pace, the budget runs out before the period ends. |

**It informs; it never enforces.** No blocked spending, no streaks, no scores, no scolding.

## What you get

- **Fast capture** from a phone. Installable as an app; saving needs a connection.
- **One shared picture** for the whole Household, with Expenses owned by one person or jointly.
- **Spending against target**, charted, with Category and Pocket breakdowns.
- **Commitments kept apart** from daily spending, so rent doesn't distort today's number.
- **Your own month**: start the Budget Period on the day that suits you.
- **Backup and Restore**, with optional encrypted off-site storage and Backups by mail.
- **English and Indonesian** throughout.

## What it is not

Not a ledger, not a reconciliation system, not a net-worth tracker, and no bank sync. For net worth,
see [Balances](https://github.com/kerti/balances-v2), a separate app.

## Your server, your records

Afloat runs on your own Linux server, with its data in one SQLite file and no telemetry of any kind.
Start with [SELF-HOSTING.md](SELF-HOSTING.md).

## Status

**Public alpha.** Until v1.0 an upgrade may not keep your data. Use it only with data you are willing
to enter again.

## Development

### Layout

| Path | What it is |
|---|---|
| `backend/` | **Go** backend. |
| `backend/internal/migrations/` | Canonical SQL migrations, hand-written goose files embedded in the binary. |
| `frontend/` | React PWA. |
| `contract/openapi.yaml` | The hand-written API contract. The backend's server interfaces and the frontend's types are generated from it. |
| `contract/testdata/` | Calculation and auth fixtures the backend's unit tests read, e.g. `trajectory.json`. |
| `contract/conformance/` | HTTP cases (and the seed) the backend's `go test` runs against the real server, in-process. |

- **The contract leads.** Nobody hand-edits generated code; a change starts in `openapi.yaml` and is
  regenerated.
- **Shape and numbers are checked separately.** The conformance suite proves the backend serves the
  contract's answers; the trajectory fixture proves it computes the right numbers.
- **Trajectory is computed server-side.** The frontend formats; it derives nothing.

### Getting started

```sh
make setup    # git hooks (pii-guard) + Claude Code hooks + frontend npm ci
make doctor   # what's installed, what's missing
make help     # every target
```

To run the app: start the backend (`make backend-dev`; with no `.env` its database is
`.run/dev/afloat.db`, and a `.env` from `.env.example` can name another, a relative
`AFLOAT_DATABASE_PATH` being from `backend/`), then `make frontend-dev` and open http://localhost:16730.
`make seed` fills an empty database with an invented Household and six months of history (sign in as
`demo@afloat.test` / `afloat-demo-pass`), and `make seed-topup` brings its Expenses up to today. For a single binary
that serves both, `make frontend-build` before `go build`.

Until v1.0, a schema change **edits `backend/internal/migrations/00001_baseline.sql` in place**
rather than adding a `00002` — and always alongside `make db-reset`, because goose silently leaves an
existing database on the old schema, so the binary checks the schema at every boot and **refuses to
start** when it differs from the baseline's. The cost is yours: `make db-reset` after every baseline
edit, and whatever you had loaded into the development database (imported, seeded or entered by hand)
is re-loaded. See `BOOTSTRAP.md` §7.1.

Toolchain, per `BOOTSTRAP.md` §3: Go 1.27.x, Node 26 (`.nvmrc`), the `sqlite3` shell for `make test-migrations`, and Docker only for `make image`.

Ports — the front door `16730` (Vite in development, the binary in release and in the image), the development Go server `16731`, preview `16734`, on the sibling port grid
([ADR-052](https://github.com/kerti/uruni/blob/main/docs/ADR/052-one-port-grid-across-sibling-projects.md); `BOOTSTRAP.md` §1).

### Docs

- [`docs/VISION.md`](docs/VISION.md) — why Afloat exists and what it refuses to be.
- [`docs/PRD.md`](docs/PRD.md) — scope, requirements, open questions.
- [`docs/CONTEXT.md`](docs/CONTEXT.md) — domain vocabulary and the calculation spec.
- [`docs/BOOTSTRAP.md`](docs/BOOTSTRAP.md) — stack, conventions, scaffold order.
- [`SELF-HOSTING.md`](SELF-HOSTING.md) — quick start for running Afloat on a Linux server, and the contents of
  the guide in [`docs/self-hosting/`](docs/self-hosting/).
- [`docs/adr/`](docs/adr/) — backend-specific decisions.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — scope, and how to make a change.
- [`SECURITY.md`](SECURITY.md) — reporting a vulnerability.
- [`CLAUDE.md`](CLAUDE.md) — rules for AI agents working in this repo.

## License

[AGPL-3.0](LICENSE). The copyright notice is in [`NOTICE`](NOTICE).
