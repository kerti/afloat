# Afloat

A household spending-trajectory app. Set a Monthly Budget, capture Expenses in seconds, and get one
number on the first screen — **how much is left to spend today** — with a State reading the
trajectory: **Afloat**, **Drifting** or **Taking on water**.

It informs; it never enforces. Not a ledger, not a reconciliation system, not a net-worth tracker.
See [`docs/VISION.md`](docs/VISION.md).

> **Status:** pre-scaffold. The build follows [`docs/BOOTSTRAP.md`](docs/BOOTSTRAP.md) §11; most of the
> layout below does not exist yet.

## Layout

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

## Getting started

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

Toolchain, per `BOOTSTRAP.md` §3: Go 1.27.x, Node 22 (`.nvmrc`), the `sqlite3` shell for `make test-migrations`, and Docker only for `make image`.

Ports — the front door `16730` (Vite in development, the binary in release and in the image), the development Go server `16731`, preview `16734`, on the sibling port grid
([ADR-052](https://github.com/kerti/uruni/blob/main/docs/ADR/052-one-port-grid-across-sibling-projects.md); `BOOTSTRAP.md` §1).

## Docs

- [`docs/VISION.md`](docs/VISION.md) — why Afloat exists and what it refuses to be.
- [`docs/PRD.md`](docs/PRD.md) — scope, requirements, open questions.
- [`docs/CONTEXT.md`](docs/CONTEXT.md) — domain vocabulary and the calculation spec.
- [`docs/BOOTSTRAP.md`](docs/BOOTSTRAP.md) — stack, conventions, scaffold order.
- [`SELF-HOSTING.md`](SELF-HOSTING.md) — quick start for running Afloat on a Linux server, and the contents of
  the guide in [`docs/self-hosting/`](docs/self-hosting/).
- [`docs/adr/`](docs/adr/) — backend-specific decisions.
- [`CLAUDE.md`](CLAUDE.md) — rules for AI agents working in this repo.

## License

[AGPL-3.0](LICENSE).
