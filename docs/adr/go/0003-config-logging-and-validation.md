# Config, logging and validation


Three small picks, recorded together because none justifies its own file and all three are load-
bearing from the first commit: **`caarlos0/env/v11`** for configuration, **`log/slog`** for logging,
**`go-playground/validator/v10`** for request validation.

## Configuration: environment only, parsed into a struct, validated at boot

`caarlos0/env` maps environment variables onto a tagged struct. No config file, no flags beyond the
subcommand.

- **Self-hosting is the deployment model**, so configuration arrives as environment variables in a
  compose file. A config-file format would be a second thing to document and keep in sync.
- **Missing required configuration fails at boot**, not at the first request that needs it. The
  struct is parsed once in `main`, and a server with no `DATABASE_URL` never reaches `ListenAndServe`.
- Defaults live in struct tags beside the field, so the default and its documentation cannot drift.

Afloat's ports come from `BOOTSTRAP.md` §1 — the Go backend defaults to `16703`, and the default is
written in the tag rather than assumed.

*Amendment, 13 Dec 2026 (#280): Afloat's ports moved onto the sibling port grid (ADR-052). `PORT` now defaults to `16730`, the front door; the development Go server is `16731`. The `16703` above is history.*

## Logging: `log/slog`, structured, no dependency

Standard library since 1.21. Structured output, levels, handlers, and nothing to choose.

**No request logging of user content, ever.** `PRD.md` §3 (Q-01) rules out telemetry of any kind, and a log
line containing an Expense description is telemetry that happens to be written to disk. Logs carry
request method, path, status, duration and error codes — never bodies, never amounts, never the
session token. Error paths log the internal cause; the response carries only a code
(`BOOTSTRAP.md` §4). The security log lines of ADR 0007 (#426) also carry the Household's and the
Member's ids and the caller's address, and nothing a Member typed.

## Validation: `go-playground/validator/v10`

Struct-tag validation on decoded request bodies, producing the `VALIDATION` code with `{field, rule}`
args that `contract/openapi.yaml` already declares.

The contract is the primary source of what is valid, and `oapi-codegen` enforces the parts OpenAPI
can express — required fields, types, enums, `maxLength`. `validator` covers what it cannot, and
handlers stay free of hand-written `if x == "" ` chains that drift from the spec.

**Where the two disagree, the contract wins** and the struct tag is the bug.

## Consequences

- `backend/internal/config` owns the `Config` struct and is the only package that reads the
  environment. Nothing else calls `os.Getenv`.
- The `slog` handler is selected by `LOG_FORMAT` (`text` for dev, `json` for deployment) and
  installed as the default logger in `main` before anything else runs.
- Validation failures map to `VALIDATION` in `internal/httperr`, first failing field only, matching
  the contract.
- **Handlers use `httperr.Validator()`, never `validator.New()`.** The shared instance registers a
  tag-name function so a failure reports the JSON field name; without it `DisplayName` is reported as
  `displayname` and the frontend looks up a catalogue key that does not exist. A single-word field
  like `email` hides the bug, which is how it survived its first test.

## Amendments

- **2026-11-19** — The Kotlin learning track was dropped (`PRD.md` change log); statements about the
  Kotlin side, and about migrations generated from Flyway-format files, were removed or corrected.
  The decision itself is unchanged.
- **2026-11-20** — The first paragraph under "No request logging of user content" cited `PRD.md` N6
  for the no-telemetry ruling. N6 is the contract rule; the ruling is `PRD.md` §3 (Q-01), restated in
  §4 Out and `BOOTSTRAP.md` §10. The citation was corrected (found in #113). The decision itself is
  unchanged.
- **2026-12-09** — "a server with no `DATABASE_URL`" is a server with an empty `DATABASE_PATH`
  (ADR 0006 R6). The variable has a default (`/data/afloat.db`), so the absent case is the default and the
  boot-time refusal is of a whitespace-only value and, in `main`, of a database directory the process
  cannot write (`sqlite.CheckWritableDir`). The decision itself is unchanged: a bad configuration fails at
  boot, never at the first request.

- **2026-12-19** — settings renamed to the `AFLOAT_` prefix (#337); the names above are the old ones.
