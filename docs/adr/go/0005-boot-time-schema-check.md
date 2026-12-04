# Boot-time schema check

**Status: `draft`.** Editable in place until milestone v0.1.0's image slice (the one that builds it) lands; after that, only the changes the README allows. Ruled in outline by the maintainer on 3 and 4 Dec 2026; this file settles the mechanism. The policy is `BOOTSTRAP.md` §7.1, which this ADR serves and does not restate.

On every boot, after migrating (or instead of migrating, with `AUTO_MIGRATE` off), the binary builds the schema its embedded migration creates inside the session's **temporary schema**, compares it with the live schema, and **refuses to start on any difference**. goose is not asked.

## Why

`BOOTSTRAP.md` §7.1 edits `00001_baseline.sql` in place until v1.0, and goose records only version numbers, so a database that applied an older baseline reports itself current while it holds the old schema (`make test-migrations` pins this). #116 recorded the result: 44 of 189 conformance cases answering `500` for a missing table, with nothing at boot to say why. Until a release exists that is a developer's problem. Once an image is published it is an operator's, so the failure has to be a refusal that says what differs. Uruni's #497 did this for SQLite by building the expected schema in an in-memory database and comparing the DDL; this is the Postgres form of the same idea.

## Decision

1. **Build in `pg_temp`.** Inside one transaction: `SET LOCAL search_path = pg_temp`, execute the baseline's Up section, read the catalog for the live schema and the temporary one through one query, `ROLLBACK`. DDL is transactional, so nothing persists, even on a crash. It needs only the **`TEMP` privilege on the database**, which Postgres grants to everyone by default; a scratch `CREATE SCHEMA` would need `CREATE`, a stronger grant than a deployment should have to give for a check. The live side is `current_schema()`, never a hard-coded `public`.
2. **A difference is set-based.** Objects are keyed by (kind, table, name); the kinds are tables, columns, constraints (types `p`, `u`, `f`, `c`, `x`) and indexes. A column is its type (`format_type`), nullability (`attnotnull`, **not** a constraint, since PG 18 lists `NOT NULL` in `pg_constraint` and PG 17 does not) and default (`pg_get_expr`); a constraint or index is its rendered definition (`pg_get_constraintdef`, `pg_get_indexdef`) with `public.`, the target schema and the temporary schema stripped from every rendering. Not compared: column order, comments, owners and privileges, storage parameters, tablespaces, statistics, row data, goose's table, extension-owned objects.
3. **Each difference is classified** *missing*, *changed* or *unexpected*, and an unexpected one is reported with its `DROP`. The refusal is one line: the count, the first few, and where to read (the upgrade notes for an operator, `make db-reset` for a developer). Schema facts only; never a row.
4. **Below v1.0 any difference refuses**, an unexpected object included. v1.0 revisits unexpected objects, and builds the expected schema from every Up section, because from then on the baseline is not the whole schema.
5. **Failing closed, with no bypass.** A role without `TEMP` is refused with a message that names the privilege. There is no variable that skips the check: a new `§12` variable is a decision the maintainer did not make, and the check is the only thing between an operator and a silently wrong schema.
6. **It is bounded and collision-free.** The check runs under a deadline, so a database that hangs does not hang the boot. Any name it creates (a comparison table, a savepoint) carries a `crypto/rand` suffix, so two instances starting together, and a developer's own temporary objects, cannot collide. The `AUTO_MIGRATE=false` warning is reworded to say the schema is still checked.
7. **The Up section is cut at `-- +goose Down`**, and executed with the simple protocol, since it is several statements. The baseline has no `-- +goose StatementBegin`; a test asserts that, and a second test fails if the baseline creates an object of a kind the comparison does not know (a function, trigger, type, sequence, view, extension, domain or enum), so the comparison must learn a kind before a release can ship using it.

## Tests this ADR requires

A fresh database and an up-to-date one pass. A missing column, an extra column, a changed type, a changed nullability, a changed default, a changed constraint, an extra index, a missing index and an extra table each refuse and name the object with the right class. **A role without `TEMP` refuses with a message naming it.** **The catalog and goose's table are identical before and after, on a pass and on a refusal.** Two checks at once both pass. `AUTO_MIGRATE=false` still checks. The Up-section cutter, and the guard against an unknown object kind. **The whole suite runs on PG 17 as well as PG 18.** Each test gets its own database from a per-test helper in `internal/testutil`, so a refusal test cannot leave a damaged schema for the next.

## Considered alternatives

- **A scratch `CREATE SCHEMA`.** Needs `CREATE` on the database. Rejected for the privilege; otherwise equivalent.
- **A checksum of the baseline recorded in a new table at migrate time** (#116's option 2 as written). Needs a schema addition, and proves only that the *file* changed, not that the *database* differs. Kept only as a fallback.
- **A golden catalog dump embedded in the binary.** Needs docker in `make gen` and a staleness gate that fails rather than skips; more machinery than a boot-time build.
- **`pg_dump --schema-only`.** Not in a distroless image.
- **Warn instead of refuse.** Rejected: a warning is the silent failure with a log line.

## Consequences

- A stale development database refuses to boot instead of answering `500`; `make db-reset` is the answer and the message says so. Whatever was loaded into a development database is lost with it.
- An operator who adds an index of their own is refused until they drop it. That is the price of "any difference" below v1.0, and the refusal names the `DROP`.
- The check costs one transaction of DDL on a temporary schema, once per boot.
