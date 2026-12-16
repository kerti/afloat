# Codebase conventions

Tactical, load-bearing rules that don't rise to an ADR. `BOOTSTRAP.md` §4 is the authoritative source
for all of these — this file exists so an agent working a specific file doesn't have to re-read the
whole scaffold sheet. If the two ever disagree, `BOOTSTRAP.md` wins and this file is out of date.

> **The database is one SQLite file** (`docs/adr/go/0006`, `draft`, for ratification); `BOOTSTRAP.md` carries
> the long form. **Money** is an `INTEGER` scaled by 10^4 (`sqlite.Money`); **ids** are `TEXT`, lowercase
> canonical, canonicalised before they are bound; **dates** and instants are fixed-form `TEXT`; **no query or
> column default calls `now()`**, the application's clock is passed in. **One connection, `BEGIN IMMEDIATE` on
> every write transaction, and a check and its write in one transaction** are the whole of the locking story
> (BOOTSTRAP §4): there is no row lock, no lock order and no isolation level to choose. **What a guard still
> decides** is the order in which refusals answer, and that a refusal writes nothing. A unique violation is
> not mapped by the constraint's name: the handler pre-checks inside the transaction, and the constraint is a
> backstop that is a `500` logging the extended code. **Names** fold ASCII only in the unique index; **login
> backoff** is arithmetic in Go; **migrations** are edited in place and `make db-reset` removes the file.
> **Query files are pure ASCII** (a test fails on a byte above 0x7F: it would silently truncate the generated
> SQL), and a nested pool call inside a transaction is an error (`txguard`), never a hang.

- **Money:** `INTEGER` columns scaled by 10^4, strings on the wire. A JSON number or scientific notation is a
  bug. Worth its own conformance test rather than trusting review. Out: exactly four decimals
  (`StringFixed(4)`). In: an unsigned decimal string, at most 12 integer digits and 4 decimals, refused
  and never rounded (`MoneyInput`'s `pattern`); an Expense's amount is a `SignedMoneyInput` (a leading
  `-` is a refund) and zero is `VALIDATION {amount, nonzero}`. The Household's plan (income, the Monthly Budget,
  allocations) has no `currency` column: it is in `reporting_currency`.
- **Ids:** UUIDv7, client-generated, column type `TEXT` (lowercase canonical). The exceptions are online auth flows, where
  there is no queue to replay: the Household, User and first Pocket that `POST /onboarding/choice`
  creates, the User that `POST /auth/local/join` creates, and an Invitation (`POST /invitations`, whose
  secret is shown once) get server-generated UUIDv7s, and the single-use claim (the handshake's, the
  Invitation's) makes a double submit safe. A row only the server creates and no request
  addresses by id (the Budget tables, allocations included) has a composite natural key and no `id`. Create is idempotent:
  `INSERT ... ON CONFLICT (id) DO NOTHING RETURNING *` + read-back, 200 on replay (the row as stored;
  the rest of the body is not compared), 201 on first write. The contract's `pattern` enforces the
  canonical dashed v7 spelling. An id held by another Household or by the caller's own deleted row is
  `409 ID_TAKEN`; a held name is decided by a read inside the create's transaction, before the write, and
  only after the id is looked at (the caller's own live row is the replay), so a unique constraint that fires
  past it is a `500` logging the extended code, never guessed into `NAME_TAKEN`. Only `sql.ErrNoRows` from the
  `INSERT` means the id is held; apart from those clashes, any other error is `500`.
- **Names:** `<entity>_display_name` everywhere. One shared rule (`auth.CheckBoundedName`: trimmed,
  `required` / `max` / `pattern`), a per-entity cap (60 for Household, Pocket and Category). Unique among live
  rows via a partial index on `lower(name)`; a clash is `409 NAME_TAKEN`. Pin only ASCII case folds.
- **Path ids:** an `{id}` that is unknown, another Household's or deleted is one `404 NOT_FOUND` (no
  `args`, same bytes for every body, `{}` included); validation comes before the lookup. A path
  parameter is `format: uuid` with no `pattern` and no `maxLength` (#106). A `PATCH` boolean that a
  `false` must set is `sqlc.narg` and a `*bool`. Deactivating (`active`) is not a delete. Delete and
  put back alone see a deleted row: for them only an unknown or foreign id is the `404`.
- **A list of changes in a `PATCH`** (`PATCH /budget`'s `allocations`): an array of `{key, value}`, the
  value required and nullable (an absent key is a contract failure, never a clear). Checked in full
  before anything is written (repeat `unique`, then per item `invalid` for an unknown, foreign or deleted
  key; `null` is none, for either Kind), written in one transaction in key order so two requests
  need no lock order, each upsert checking tenancy and liveness in its own statement. An answer built from several
  statements is read from one snapshot: a `BeginRead` one for `GET /budget`, and for `PATCH /budget`
  its own write transaction before the commit (#264), so a failed read is a `500` with nothing saved.
- **A read of derived figures** (`GET /dashboard`, #155): `budget.EnsurePeriod` first (it may write once
  per Period, `HEAD` included, committed on its own), then everything the answer holds from one
  `BeginRead` snapshot, the Household row too (the currency a figure is stated in is read
  with the figures). The Position and the settings it is computed from (`period_start_day`, `day_starts_at`,
  `allowance_mode`) come from `budget.LocateHousehold`'s one read before it, and a setting the snapshot
  reads never enters the Period Day arithmetic. One statement reads the Period's Expenses (`PeriodSpend`) and Go folds it, so no two
  figures disagree about one Expense; `captured_at` is never read. A property joins the wire in the PR that
  renders it: only optional properties are added, omitted when empty and never `null`, so each answer is a
  superset of the last. Money in it is stated in `Dashboard.currency`.
- **Collections:** `{"items": [...]}`, empty is `{"items": []}` never `null`, in name order (root collation, ties by `id`, sorted in Go: `internal/namesort`) for the named lists (Categories, Pockets, Users, pending Invitations).
  The exception is the unbounded Expense list: keyset-paged (`limit` 1 to 100, opaque `after` and
  `next`, `next` omitted on the last page), an order ending in `id`, any computed sort key in the
  cursor. Every query on a growing table ships its plan (`EXPLAIN QUERY PLAN`) in the PR.
- **Tenancy:** `household_id` filtered in SQL on every Household-scoped query, never only in
  middleware.
- **Dates:** `occurred_on` is a `date` (the Period Day); `captured_at` is an instant; every
  instant is fixed-form UTC text to the millisecond, and the clock is the application's (ADR 0006 R2). Period Day (`day_starts_at` + per-User `time_zone`) is
  computed server-side only — if the frontend also derives it, the two disagree at 03:59.
- **Soft delete everywhere:** nullable `deleted_at`. No hard-delete endpoint. A table with no delete operation (the Budget tables: budgets, monthly budgets, allocations; an edit overwrites the Period's row) carries
  no `deleted_at`. Scoped to Household-scoped domain data — instance-local auth state (`sessions`, `credentials`,
  `invitations`) is exempt and hard-deletes, because session revocation *is* the row delete.
  `DELETE /<entity>/{id}` is soft (`204`), `POST /<entity>/{id}/put-back` is its Undo (`200` with the
  entity); both idempotent on the caller's own row in one `household_id`-scoped statement, a repeat
  changes no column, and a delete keeps the first `deleted_at`. A put-back into a held name is
  `409 NAME_TAKEN` (a read of the name inside the put-back's transaction decides it; the unique index is the backstop). An entity that history references
  cannot be deleted while referenced (`409 <ENTITY>_IN_USE`, `POCKET_IN_USE` and `CATEGORY_IN_USE`, any
  Expense live or deleted; and `reporting_currency` is locked by any Expense, `409 CURRENCY_LOCKED`): one write
  transaction of separate statements (read the row, then each guard as a read of its own, then the write), and
  every write that inserts a referencing row reads that the row is live in its own transaction before it
  writes (an Expense create reads the Household, then the Pocket, then the Category, each its own statement);
  BOOTSTRAP §4. **A Household always keeps an active Pocket** (`409 LAST_POCKET`): the same shape (read the
  Household, read the Pocket, read whether another active live Pocket exists, then write), taken by every
  writer that can shrink the active set (delete, and `PATCH` with `active: false`), `NOT_FOUND` decided first;
  BOOTSTRAP §4. A put-back is "as if it was never deleted": it redoes, in its own transaction, what a carry-forward skipped (a Category's allocation, through the carry-forward's own SQL, `ON CONFLICT DO NOTHING`; BOOTSTRAP §4). Deactivating is not deleting.
- **Constraints:** `CHECK (amount <> 0)` on expenses. Negative amounts are valid (refunds with no
  recorded original); zero is not.
- **Error envelope:** one shape, identical to Balances ADR-0027:
  `{"code": "SCREAMING_SNAKE", "args": {...}}`, no `message` field, `args` values JSON primitives
  only. Codes, not messages — the frontend localises. `VALIDATION` carries `{field, rule}` and
  reports the first failing field only.
- **Auth:** Argon2id (`m=19456`, `t=2`, `p=1`, salt 16, key 32) as a PHC string, verified by the
  parameters inside it. Session tokens hashed at rest (the cookie keeps the plaintext). Sliding TTL
  with an absolute cap, refreshed on a threshold rather than every request. Login backoff lives in
  the database, not process memory, so it survives a restart. `BOOTSTRAP.md` §5.1 has the reasoning.
- **Contract:** `contract/openapi.yaml` is hand-written and authoritative. Regenerate the Go server
  interfaces and TypeScript types from it; never hand-edit generated output. `make check` regenerates
  into a scratch directory and diffs.
- **Trajectory:** computed server-side. The client formats for display but derives
  nothing. `contract/testdata/trajectory.json` is the fixture the backend's unit tests read — a
  formula change updates the fixture and the tests together.
- **Migrations, pre-release:** a schema change **edits `00001_baseline.sql` in place** — it does not
  add `00002`. That freedom lasts until v1.0. Always reset the database after an in-place edit
  (`make db-reset`): goose has no checksum, skips the file, and would silently leave the database on
  the old schema — observed, and asserted by `make test-migrations` — so the binary now builds the
  baseline's schema at every boot, compares it with the live one, and **refuses to start** on any
  difference. **The cost is the developer's:** `make db-reset` after *every* baseline edit and every
  pull that carries one, and whatever was loaded into the development database (imported, seeded or
  entered by hand) is gone with it, so re-run the load. `BOOTSTRAP.md` §7.1,
  `docs/adr/go/0005-boot-time-schema-check.md`.
- **Migrations:** `backend/internal/migrations/#####_name.sql` is canonical and hand-written, goose
  format with `-- +goose Up` and `-- +goose Down` in one file. The binary embeds them; sqlc reads
  their Up sections as the schema. `BOOTSTRAP.md` §7.
- **i18n:** `en-GB` and `id-ID` both real from day one, centralized strings, no hardcoded UI copy.
- **Frontend UI and UX:** `ui-conventions.md`, beside this file.
