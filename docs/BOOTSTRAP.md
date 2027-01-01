# Afloat — Bootstrap Decisions

> **Status:** Ratified 13 September 2026. This is the scaffold sheet: every cross-cutting decision
> that must be true from the first commit, because it is expensive or impossible to change later.
>
> Product scope lives in [`PRD.md`](PRD.md); domain language and arithmetic in
> [`CONTEXT.md`](CONTEXT.md); the *why* in [`VISION.md`](VISION.md). Repo/architecture reasoning is in
> `docs/scratch/Decisions Draft.md`, which this document **corrects** on migrations (§7).
>
> Backend-specific technical choices belong in `docs/adr/go/`, not here. This document is for what
> the backend and the frontend must agree on, and for scaffold-wide conventions.
>
> **Ratification pending (8 Dec 2026): the move to SQLite.** The maintainer decided to replace PostgreSQL with
> SQLite before `v0.1.0`; the decision and its rulings (R0 to R8, then P1 to P8) are in
> [`docs/adr/go/0006`](adr/go/0006-sqlite-replaces-postgres.md), still `draft`. Slices 1 to 6 (§11), the ones
> that change what the repository ships, have landed, so this sheet describes the code as it is. Dropping the
> ADR's `draft` tag, which ratifies it, is the maintainer's.

---

## 1. Identity and naming

Settled first because it gates every identifier in the project.

| Thing | Value |
|---|---|
| Product name | **Afloat** |
| Repository | `github.com/kerti/afloat` |
| Go module | `github.com/kerti/afloat/backend` |
| npm package | `afloat-frontend` (private) |
| Docker image | `afloat` |
| Database | `afloat.db` |
| Landing page | `afloat.kerti.dev` |
| Application | `app.afloat.kerti.dev` |
| Demo | `demo.afloat.kerti.dev` |
| Preview | `preview.afloat.kerti.dev` |

**Bare unless the name would be ambiguous in its own namespace.** The image and the database are
`afloat`: the frontend is embedded in the backend (§8), so there is one image, and one database, the file
`afloat.db` (§3). The Go module is `.../backend` because the repository path is Go's convention. Hyphen
where a separator is needed.

### Ports

Afloat's ports are on the sibling port grid, ruled in Uruni's
[ADR-052](https://github.com/kerti/uruni/blob/main/docs/ADR/052-one-port-grid-across-sibling-projects.md)
(#280): every port a project binds is `167` + a project digit + a role digit, and **Afloat owns
`1673x`**. This file points at the grid rather than copying it.

| Role (ADR-052) | Port |
|---|---|
| 0, front door: Vite in development (`strictPort`), the binary in release and in the image | `16730` |
| 1, the Go server in development, behind Vite's forwarding (`make backend-dev` sets it itself) | `16731` |
| 4, preview (the built binary, locally) | `16734` |
| 6, mail catcher, SMTP: Mailpit in development, run by hand (no development compose, §14.5) | `16736` |
| 7, mail catcher, web inbox | `16737` |

`PORT` defaults to `16730`, the release front door. The conformance suite binds no port of its own: it serves from `httptest` on one the OS picks (#276).

The database is a file (`AFLOAT_DATABASE_PATH`, default `/data/afloat.db`), not a server, so it takes no port: the
Ports table has no row for one, and no variable moves one.

**No vanity import path.** Go's convention is the repository path; a vanity path
(`kerti.dev/afloat`) would couple `go get` to the landing page staying up, for no benefit.

**The app gets its own host.** The landing page owns the apex; if both lived there, the SPA fallback
would fight the marketing page for `/`.

**There is an "Afloat Budgeting" on the App Store.** Accepted. It is harmless for a self-hosted
household tool and a portfolio repository, and the name fits the product.

## 2. Repo layout

Per `docs/scratch/Decisions Draft.md` §3, with migrations corrected per §7 below:

```
afloat/
├── backend/                        # Go backend
│   └── internal/
│       ├── period/                 # Period Day and Budget Period arithmetic, pure — §6 (#130)
│       ├── budget/                 # the Budget of the current Period, its materialisation and its changes (#130)
│       ├── category/               # Categories: list, create (with the allocation one starts with), rename, deactivate or reactivate (#130)
│       ├── expense/                # Expenses: create, get, edit, delete, put back and the live and Recycle Bin keyset-paged lists (#140)
│       ├── dashboard/              # the dashboard read: the figures the Budget and the Expenses add up to, one snapshot (#155)
│       ├── invitation/             # Invitations: create, list, revoke (the inviter's side); the accept and the lookup live in auth/ beside registration — §5.1.2 (#199)
│       ├── clientip/               # which address keys the rate limiter: the peer, or a trusted proxy's forwarded client — §5.1, §12 (#110)
│       ├── app/                    # the server's assembly from a Config and an open database: handler stack, http.Server settings, schema step; shared by the binary and the conformance suite (#276)
│       ├── conformance/            # the HTTP conformance suite's runner and case format; reads contract/conformance, runs in `go test` (#276)
│       ├── migrations/             # CANONICAL goose migrations, hand-written, //go:embed — §7
│       └── auth/common_passwords.txt  # the password denylist — §5.1
├── frontend/                       # React app
├── contract/
│   ├── openapi.yaml                # single source of truth for the API
│   ├── testdata/                   # fixtures the backend's tests read (trajectory, periods, budget…) — §6
│   └── conformance/                # the conformance cases and seed, run by backend/internal/conformance (#276)
├── docs/{adr/go,brand,qa}/
├── scripts/                        # repo tooling: the .sh files the Makefile shells out to (third-party-notices.sh also runs inside the image build, §14.4); backup-golden.py is run by hand to regenerate a golden (§6), in neither CI nor `make check`; seed-dev.mjs is the development seed behind `make seed` and `make seed-topup`, also in neither, and not the held demo's seed (§14.7)
├── Dockerfile                      # the image: four stages, distroless nonroot — §14.4
├── .dockerignore                   # keeps secrets and local state out of the build context
├── docker-compose.yml              # the operator's stack: app, Caddy — §14.5
├── Caddyfile                       # the operator's reverse proxy; owns HSTS — §14.5
├── selfhost.env.example            # the variables the operator compose reads — §14.5
└── Makefile
```

## 3. Stack

Inherited wholesale from Balances-v2 where it exists there, which is most of it.

**Frontend** — React 19, Vite, TypeScript, Tailwind 4, shadcn/Radix, TanStack Query, react-router,
Recharts, i18next, Vitest, Playwright, MSW. Node 22 (`.nvmrc`). Mobile-first; installable PWA with an
app-shell service worker (no push in MVP — see §10).

**Recharts is in `package.json`** (3.x, with `react-is` 19 beside it: the hoisted `react-is` of the test
tooling is 17, which does not know React 19's elements) since #155 PR 8, for the dashboard's chart
(PRD D5). It is **one lazy chunk**: `ChartCardImpl.tsx` is the only file that imports it and is reached
only through a dynamic `import()` (a test holds both), so Home's entry chunk does not wait for it.
Lazy protects first paint, not the install: Workbox's `globPatterns` precaches every built chunk, so
the PWA install downloads it. Its inline `style` attributes are set through the CSSOM, which a
`style-src` without `'unsafe-inline'` allows; it renders no `<style>` element, and the shadcn
`ChartStyle`, which does, is not carried over. Sonner (its toaster stylesheet) and Radix's scroll lock
(`react-remove-scroll-bar`) do inject `<style>` elements at runtime, which is why `style-src` has
`'unsafe-inline'` (§5.2).

**Backend** — Go 1.27.x. Migrations embedded via `//go:embed` and applied by the binary, mirroring
Balances. The IANA zone database is embedded too (`_ "time/tzdata"` in `cmd/afloat`, about 450 KB) as
a floor, not a pin: `time.LoadLocation` reads the host's zoneinfo first and falls back to the embedded
copy, so a `scratch` or distroless image, which has none, still accepts every valid `time_zone`. A host
with zoneinfo answers from it, so a case-insensitive filesystem (a Mac) also accepts `asia/jakarta`;
`contract/testdata/time_zones.json` pins only the rows every host agrees on.

**Database** — **SQLite**, one file the app owns (`AFLOAT_DATABASE_PATH`, default `/data/afloat.db`), through
the pure-Go `modernc.org/sqlite` so the image still builds with `CGO_ENABLED=0` (§14.4). Decided by the
maintainer on 8 Dec 2026, `docs/adr/go/0006` (`draft`, for ratification); a single container is a
deployment shape only, and several Households may share one instance. The handle, its pragmas and its one
connection are `backend/internal/sqlite` and `backend/internal/txguard` (§4); the boot-time schema check is
§7.1.

## 4. Cross-cutting data conventions

- **One connection, one writer, `BEGIN IMMEDIATE`.** The pool holds one connection (`SetMaxOpenConns(1)`), so
  every statement and every transaction in the process serialises, and two requests never meet `SQLITE_BUSY`.
  Every write transaction begins `IMMEDIATE`, which is the connection string's doing (`_txlock=immediate`: the
  driver applies it to every transaction that is not read-only, and a test holds one open and shows a second
  connection refused at its own `BEGIN IMMEDIATE`). The write lock is taken at `BEGIN`, where `busy_timeout`
  waits, and not at the first write, where a deferred transaction that had read first would fail with
  `SQLITE_BUSY` instead of waiting. That is also what makes a second process on the file (`afloat
  reset-password`, #118), which the pool does not serialise, wait for the app's transaction
  and not fail. The pragmas are set on every connection through the DSN, and are constants and not §12
  variables (ADR 0006 P7): `journal_mode(WAL)`, `busy_timeout(5000)`, `foreign_keys(ON)` (SQLite leaves it off,
  per connection, and the composite foreign keys that back tenancy mean nothing without it) and
  `synchronous(FULL)` (under WAL, `NORMAL` can lose the last commits to a power cut). **A check and the write
  it guards are reads and a write in one transaction**, and nothing can commit between them, so a guard is an
  ordinary read followed by the write: no row lock, no lock order, no isolation level to choose. What the
  guards still decide is behaviour and not locking: **which refusal answers first, and that a refusal writes
  nothing.** **The cost is that a function holding a transaction owns the only connection**, so a call inside it
  that goes to the pool and not to the transaction waits for a connection its own caller holds, and nothing
  fails: the request hangs. `txguard` turns that into an error (`ErrNested`): whoever opens a transaction marks
  the context (`txguard.Mark`), and the pool wrapper the handlers hold refuses a marked context. **A handler
  never calls the pool while it holds a transaction.** `BeginRead` is the deferred transaction for one
  snapshot of several reads: it takes no write lock, and **the driver does not make it read-only**, so that
  nothing writes in one is a convention and not a guarantee (`query_only` is not set). The tests for a race are
  hammers: two writers held at their write statement until the other has reached its own, the data and the
  answers checked afterwards, and a red proof beside each that runs the same race with every statement
  autocommitting and must leave a violation (ADR 0006, *Slice 4 findings*).
- **Primary keys:** UUIDv7, **client-generated**. Column type `TEXT`, the lowercase canonical form, with a
  `CHECK` (R3); every id is canonicalised before it is bound. *The exceptions are online
  authentication flows.* The Household, the User **and the Household's first Pocket** that
  `POST /onboarding/choice` creates (#140, R2), the User that `POST /auth/local/join` creates, and an
  Invitation (`POST /invitations`) get **server-generated** UUIDv7s (minted in Go). None is an
  offline-capable write: there is no queue to replay; an Invitation's secret is shown once, so replaying a
  client id means nothing; and the single-use claim (the handshake's, the Invitation's) is what makes a
  double submit safe (§5.1.1, §5.1.2). The rule above stands for every domain `POST`.
  *A clarification, not another exception (#130, R14):* the rule is about **rows a client creates**.
  A row that **only the server creates, and no request ever addresses by id** (the Budget tables:
  `budgets`, `monthly_budgets` and `allocations`, which materialise on the first read of a Budget
  Period) has a **composite natural key** (`household_id`, `year_month`, and for `allocations` its
  `category_id`) and no `id` column. Minting a UUIDv7 for
  it in Go would be a second server-minted key with nothing
  to ever name it by.
  *A second clarification, of the same kind (#321, ruled 18 Dec 2026):* **a Backup is a file the server
  writes and names**, not a row a client creates, so `POST /backups` (Take a Backup now) takes **no client
  id**, as an Invitation's create takes none. Its idempotence is the change hash's: a repeat Take on a
  Household unchanged since its newest Backup (never one dated after the server's clock, #409) finds the same hash, writes nothing and answers **200** with
  that Backup, where a first writes and answers 201 (`docs/adr/go/0007`, D5).
- **Idempotent create:** `POST` accepts the client-supplied id; a replay returns **200** with the
  existing resource, a first write returns **201**. Implemented as `INSERT ... ON CONFLICT (id) DO
  NOTHING RETURNING *` plus a read-back (#121, the first one; every later create copies it):
  - **The id is a UUIDv7 and the contract enforces it:** `format: uuid` plus a `pattern` for the
    canonical dashed form, version 7, RFC variant. kin-openapi does not check `format: uuid`, and the
    generated decode accepts four spellings, so without the pattern a `crypto.randomUUID()` (a v4) is
    stored and "UUIDv7" quietly is not one. A wrong one is `VALIDATION {field: id, rule: pattern}`.
    No database `CHECK` on the version.
  - **A replay answers the row as stored now, and the rest of the body is neither compared nor
    applied.** A retry after a lost `201` that meets another member's rename must not become an
    error. The read-back is scoped by id, `household_id` and `deleted_at IS NULL`; a live row of the
    caller's own Household, active or inactive, is the `200`.
  - **An id held by anything else is `409 ID_TAKEN`:** another Household's row, or the caller's own
    soft-deleted one, in one answer so a foreign id cannot be told from a deleted one. A deleted id
    is never reused: an id names one row for ever.
  - **A body that is invalid is refused whatever the id holds**, so a taken id with a bad name
    answers what a free id with a bad name does.
  - **Only `sql.ErrNoRows` from the `INSERT` means "the id is held".** Every other step of the transaction
    reports its failure through `sqlite.Opaque`, which keeps the driver's extended code and drops the error
    chain, so an `ErrNoRows` from a later statement can never be read as the answer to an earlier one. Apart
    from the clashes below, any other error is `500` with nothing written (§5.1).
  - **`ON CONFLICT (id)` arbitrates the primary key only, and a name is decided by a read, not by the index.**
    SQLite reports a constraint as an extended code (`SQLITE_CONSTRAINT_UNIQUE` 2067, `_PRIMARYKEY` 1555,
    `_FOREIGNKEY` 787, `_CHECK` 275) and message text, never the constraint's name, so a handler cannot tell
    the name index from the primary key and must not match on text. A create therefore reads the name **inside
    its transaction, before the write**, where nothing can take it in between. A held name is `NAME_TAKEN`, but
    **only after the id is looked at**: the caller's own live row under the id is the replay (`200`, never a name
    clash with itself), and an id held by anything else is `ID_TAKEN`. The unique index is the backstop and not
    the decision: a constraint that fires past these reads is a `500` that writes nothing and logs the extended
    code (`sqlite.ErrAttr`: the code, never the driver's text), and is never guessed into a `NAME_TAKEN`. A
    Pocket's and a Category's id are each unique twice (the primary key and `UNIQUE (household_id, id)`, which
    the composite foreign keys need, #130), and SQLite names the `UNIQUE` one (2067) before the primary key
    (1555); no handler decides by code, so nothing depends on which.
  - **One write transaction on the request's context, and no detached context:** a client that goes away rolls
    it back, and retrying with the same id is the recovery. A Pocket's or a Category's create is the name read,
    then `INSERT ... ON CONFLICT (id) DO NOTHING RETURNING *`, then, when no row came back, the read-back above.
    *An Expense's create has references whose state can change* (its Pocket is active, its Category live, the
    Household's currency; #140), so `ErrNoRows` from an `INSERT ... SELECT` that checked them would mean two
    things, "the id is held" and "a reference failed"; its statements run in this order: (1) read back by id, and
    the caller's own live row is the `200` with **no reference looked at again**, so a retry after the Pocket was
    deactivated is still a replay; (2) read the Household (which also says the currency to stamp), then the
    Pocket, then the Category and the owner the body names, each as its own statement with its liveness
    predicate (a nullable reference cannot be checked through an outer join), collecting what is refused and
    reporting the least `(field, rule)`; (3) `INSERT ... ON CONFLICT (id) DO NOTHING RETURNING *`, where
    `ErrNoRows` **does** mean "the id is held": read back, `200` or `ID_TAKEN`. The body's own rules are judged
    before any statement, so a foreign `pocket_id` beside a bad body answers the bad body.
- **Names are `<entity>_display_name`** on the wire, in SQL, in Go and in i18n keys (#113 D5, #121):
  `household_display_name`, `user_display_name`, `pocket_display_name`, `category_display_name`. A
  bare `name` would be one
  `VALIDATION` `args.field` meaning several things. **A bounded name follows one rule:** trimmed;
  nothing visible (blank, or only whitespace and Unicode Cf) is `required`; more than the entity's cap
  in code points is `max`; U+0000 is `pattern` (SQLite stores it, but its text functions stop at it:
  `length()` counts `A`, U+0000, `B` as 1, so a stored one defeats the length `CHECK`s); a Cf character inside a visible name is kept. It is one
  function (`auth.CheckBoundedName`), so no two entities can disagree about what a name is; only the
  cap differs (60 for a Household, a Pocket and a Category). The contract's `maxLength: 255` is an
  outer bound that
  counts padding. **A name may be unique among an entity's live rows** (a Pocket's and a Category's
  are, a Category's
  across both buckets): a partial
  unique index on `(household_id, lower(name)) WHERE deleted_at IS NULL`, so a deleted row releases its
  name and an inactive one keeps it. A clash is `409 NAME_TAKEN`, one entity-free code that every
  named entity shares. `lower()` is SQLite's built-in and folds ASCII only, so two names that differ only in the case of a non-ASCII
  letter are two names, and no fixture pins a non-ASCII fold.
- **Collections** are listed as an object, `{"items": [...]}`, never a bare array (so it can grow a
  `next` without breaking a client), empty as `{"items": []}` and never `null`. A small, bounded
  collection is not paginated, and the Household's Pockets are one. Order is declared, never left to
  the database. A named list (Categories, Pockets, Users by display name, pending Invitations by
  invited email, and Home's Commitments, which follow the Category order) is sorted **on the server,
  in Go, after the query**, by name with `golang.org/x/text/collate` at the root locale
  (`language.Und`), ties broken by `id`; the SQL keeps a deterministic `ORDER BY id`. It is not
  `ORDER BY lower(name)` because SQLite folds ASCII only, and for Latin-script names en-GB and
  id-ID agree, so one order serves both. The client does not re-sort. **"A rename does not reshuffle a
  picker" is retired on purpose** (#188): renames are rare, and a name-sorted list is easier to scan
  than one in creation order. Home's breakdowns keep descending spend (R15), where the order is the
  information, and Expenses keep their date order. The list holds every row that is not soft-deleted; whether an inactive
  one appears is the entity's call, and the client filters what it already holds.
  **The exception is an unbounded one: Expenses (#140, R7), the first paginated list.** It is
  **keyset-paged, never offset**: `limit` (1 to 100, default 25) and an opaque `after`, the previous
  page's `next`, which is **omitted on the last page** and never `null`; a malformed `after` is
  `VALIDATION {after, invalid}`. The order is declared and ends in `id` so a page boundary is
  exact over rows equal in every other key, and any key that is **computed** on read (the Expense list's
  effective time) is in the cursor, or a boundary on it repeats rows. **The Expense list pages in SQL by whole
  `occurred_on` days and nothing finer; Go computes the effective time** (it depends on the Household's
  mutable `day_starts_at`, so it cannot be an indexed column) with the `period` package, sorts, applies the
  cursor tuple `(occurred_on, time key, captured_at, id)` and cuts the page, and
  `contract/testdata/expense_order.json` is its oracle (§6). A row another writer edits
  between two reads may repeat or be skipped; no snapshot is held. **A filter is a statement of its
  own when its predicate must be a literal for a partial index** (`?uncategorised=true`, R8, is
  `category_id IS NULL` in its own `ListUncategorisedExpenses`, since the planner can choose a partial
  index only when its predicate is a literal in the statement's text, which a flag parameter on the one
  statement cannot promise), and a cursor names a position
  in the one order, so it resumes in the filtered list or the whole one alike. **The Recycle Bin is the
  same list with `?deleted=true`** (#140, R11, PR 5): the same `{items, next}` wrapper and paging, only
  `deleted_at IS NOT NULL` rows, ordered `deleted_at DESC, id DESC`, each item carrying `deleted_at` (an
  optional `Expense` property, present only there), and **no `uncategorised_count`** (it counts live
  rows and the bin lists none, so `ExpenseList` requires `items` alone and the live read still always
  carries the count). It is a statement of its own (`ListDeletedExpenses`, the partial index's
  predicate a literal) with a cursor of its own, `{d, i}`: a cursor names a position in one order, so
  each list refuses the other's as `after` / `invalid`. **The bin has no filter**, so `?uncategorised=true`
  beside `?deleted=true` is `VALIDATION {uncategorised, invalid}`, never an unfiltered bin (a bad
  `after` beside it is reported first: `after` sorts before `uncategorised`), and `deleted` that is
  not a boolean is `{deleted, invalid}`. **A keyset predicate over a key the index does not carry in
  full is one row comparison, `(deleted_at, id) < (cursor)`, not `deleted_at < x OR id < y`**: the OR
  looks equivalent and is not. `EXPLAIN QUERY PLAN` shows it giving `expenses_household_bin_idx` no upper
  bound on `deleted_at`, so every page walks the whole bin, which grows without limit because the bin never
  empties, while the row comparison is bounded on both sides. **A count that rides
  beside a page** (`uncategorised_count`, the Household's live uncategorised rows, whatever the filter
  and the page) is its own statement after the page's, derived on every read and never stored; a write
  between the two can leave it one off from the rows beside it, which the next read corrects. **Every query on a table that
  grows ships its plan in the PR that adds it** (`EXPLAIN QUERY PLAN` over a seeded throwaway database
  file, in the PR body), not a plan-asserting test.
- **Money:** an `INTEGER` scaled by 10^4 (ADR 0006 R1; `sqlite.Money` converts to and from
  `shopspring/decimal` at the edge, and a value with more than 4 decimals or past an `int64` is an error,
  never rounded or wrapped), serialised as **strings** on the wire, at exactly the storage scale —
  4 decimal places, always, never trimmed and never exponent notation. `"25000000"` and `"2.5e7"` are
  both wrong for a `25000000.0000` row; `"25000000.0000"` is the only correct rendering. In Go, use
  `decimal.Decimal.StringFixed(4)`, not `.String()`, which strips trailing zeros. Worth an early
  conformance test.
  **On the way in** an amount is a `MoneyInput` (#130, R11): an unsigned decimal **string**, at most 12
  integer digits and 4 decimals (the largest is `999,999,999,999.9999`), with no sign, exponent,
  separator or whitespace, enforced by the contract's `pattern` (`VALIDATION {rule: pattern}`) and, under
  it, by a `CHECK` on the absolute value of each of the four money columns (`<table>_<column>_within_range`).
  More than 4 decimals is refused, **never rounded**. A JSON number is `INVALID_JSON_BODY` (no scalar coercion). Out is a `Money`: the same
  number at exactly four decimals, and negative only where it is a difference or a refund. **The cap is
  on what is stored and accepted** (ADR 0006 P1): a derived figure is a sum of capped amounts and can be
  wider, so `Money` keeps 16 integer digits. **An
  Expense's amount is a `SignedMoneyInput`** (#140, R4): the same with an optional leading `-`, a
  negative one being a refund. The pattern cannot say "not zero" (no lookahead), so the handler
  refuses `"0"`, `"0.0000"` and `"-0"` as `VALIDATION {amount, nonzero}` (§5.2), `CHECK (amount <> 0)`
  being the net under it.
- **Currency:** every monetary value carries its `currency` column even though the MVP UI is pinned to
  the Household's reporting currency. **The exception is the Household's plan** (#130, R11, PRD N3):
  `households.expected_monthly_income` and the Budget's amounts (`monthly_budgets.monthly_budget`
  and
  `allocations.allocation`) have no `currency` column and are in the Household's
  `reporting_currency`, because a plan is what reporting-currency spend is compared to. Changing
  `reporting_currency` relabels them and converts nothing. **An Expense's `currency` is stamped by the
  server from `reporting_currency` at the create, read in the create's own transaction, and never
  sent or changed; `reporting_currency` is locked once any Expense exists, a deleted one included
  (`409 CURRENCY_LOCKED`; the stored currency is a no-op).** It is the same shape as every guard
  below: `PATCH /household` reads the stored currency and, only when the request changes it, whether the
  Household holds any Expense, as separate statements of one write transaction before the write.
- **Dates:** `occurred_on` is a date (the Period Day), `TEXT` `YYYY-MM-DD`; a time of day is `TEXT`
  `HH:MM[:SS]`; `captured_at` and every other instant is `TEXT` in UTC to the millisecond
  (`YYYY-MM-DDTHH:MM:SS.sssZ`, so string order is time order), each with a `CHECK`; the application's
  clock is the only clock (no column default, no query calls `now()`). The concepts, and the rule that
  Period Day math is server-side, are unchanged. The Budget rows carry no date of their own: a Period has one
  row for each field, and an edit overwrites it (#172 follow-up ruling).
- **Period Day is computed server-side only.** `day_starts_at` plus per-User `time_zone` is real
  arithmetic; if the frontend also derives it, the two disagree at 03:59.
- **Soft delete everywhere:** nullable `deleted_at`. Hard delete is not exposed. *A clarification
  (#130, R14):* the rule covers **anything that can be deleted**. A table that has **no delete
  operation** (a Budget is never removed, and a changed amount is an overwrite of the Period's row, not a
  delete: `budgets`, `monthly_budgets`, `allocations`) carries no `deleted_at`: a column nothing sets is a
  filter every read must remember. **Deactivating is not
  a delete** (#121, R1): a row that history references is retired with an `active` boolean, changed by
  an ordinary merge `PATCH`. It stays visible and in the list (the client filters), keeps its name and
  keeps labelling what it labels. Only a delete gives up the name and disappears.
  - *The wire* (#121, the first one; every later entity copies it): `DELETE /<entities>/{id}` sets
    `deleted_at` and answers `204`; the row stays, and the contract's description says so in plain
    words, because the verb is `DELETE` and the effect is not. `POST /<entities>/{id}/put-back` clears
    it and answers `200` with the entity, `active` as it was. **Both are idempotent on the caller's
    own row** and scoped by `household_id` in SQL: a delete keeps the **first** `deleted_at`
    (`coalesce(deleted_at, <now>)`, `<now>` the application's instant), and a repeat of either changes no
    column at all (`updated_at` moves only for the statement that did the work). No confirmation: put back is the
    Undo. A deleted row is invisible to the list and to `PATCH` (`404`); only these two see it.
    Unknown or another Household's is `404 NOT_FOUND` for both, so a foreign id is never confirmed.
  - **A put-back into a held name is `409 NAME_TAKEN`** and the row stays deleted. A held name is decided by a
    read of the name inside the put-back's transaction, before the write, and never by the unique index (the
    index is the backstop, and a backstop that fires is a `500`): two concurrent put-backs into one name are
    serialised, so one answers `200` and the other `409`, never a `500`.
  - **An Expense is deleted and put back by the same wire, with no guard** (#140, X10, R11, PR 5):
    nothing references an Expense, so `DELETE /expenses/{id}` is the one `UPDATE` above, one statement with no
    transaction (`coalesce(deleted_at, <now>)`, `204`, a repeat changes no column), `409` is not among its
    answers, and the bin never empties (no purge job, no "Empty bin"). The put-back is a transaction because it
    brings back a row that **references** a Pocket and a Category: (1) read the Expense in any state (no row is
    the one `404`; a live one is answered as it stands, `200`, with nothing written); (2) read the Pocket, then
    the Category, each with its liveness predicate, the create's own statements and order; (3) the `UPDATE`.
    **There is no put-back refusal on what it references** (R11: no live-only count and no new put-back refusal):
    an Expense on a Pocket or Category deactivated since is put back, still labelled by it, because only a *new* reference is
    judged `inactive`; and one that was **deleted** cannot be, since the guards count deleted Expenses. The two
    reads are a belt for the day a guard counts live rows only, and the unreachable branch (a referenced row
    found deleted) answers `500` with nothing written, never a quiet resurrection. A put-back reads no
    currency, and changes neither the active-Pocket count nor the Household's currency lock. A deleted Expense
    is `404` to `GET` and `PATCH` like any deleted row. Proven in
    `internal/expense/put_back_race_integration_test.go`: against the shipped guards the transaction changes
    what waits and never what is stored, so the two orders are shown to leave nothing wrong; the red proofs
    race a delete written as the live-only guard against the real put-back, with the transactions taken off,
    which leaves a live Expense on a deleted Pocket or Category.
  - **An entity that history references cannot be deleted while it is referenced (#121, R1):**
    `409 POCKET_IN_USE` for a Pocket, soft-deleted Expenses included (#140), and `409 CATEGORY_IN_USE`
    for a Category (#130, PR 4), which means an allocation, a non-null amount, in a Budget Period
    **other than the current one**, **or any Expense, soft-deleted ones included** (#140; one code,
    so the client cannot say which). Both answer with Deactivate. The guarded rows are the Pocket,
    the Category and, for the currency, the Household. **The shape is one write transaction of separate
    statements, in this order:** (1) read the entity's row (an unknown or another Household's id is no row,
    `404`; a row already deleted is the idempotent `204`, and the guard does not apply to it); (2) the guard
    reads, each a statement of its own and each a refusal if it finds a reference (a Category's allocations in
    other Periods, then any Expense that references it; a Pocket's Expenses, after `LAST_POCKET` below);
    (3) the soft delete. Every write that inserts a referencing row (an Expense create, §4's *Idempotent create*,
    and an Expense edit that changes a reference, §4's *A `PATCH` on an Expense*) reads that the row is live
    **in its own transaction, before it writes**, so a writer that comes after the delete finds it deleted and
    refuses, and one that came first is seen by the guard: the one connection runs them one after the other, and `BEGIN IMMEDIATE` orders them against a second process.
    The races are tested in `internal/expense/race_integration_test.go` (the three guards against an Expense
    create, and the Pocket's and the Category's against an Expense edit that re-points one, in both orders, each
    with its red proof: the same race with every statement autocommitting, which leaves a deleted Pocket or
    Category referenced, or an Expense in a currency the Household no longer has) and, for a Category's delete
    against an allocation write for another Period, in `category_delete_integration_test.go`.
  - **A Household always keeps one active, live Pocket (#140, R1): `409 LAST_POCKET`**, a code with no
    `args`, refuses a `DELETE /pockets/{id}` or a `PATCH` with `active: false` that would leave none.
    The invariant is a count over several rows and not a property of one, so it is one write transaction of
    statements in this order (`removeFromActive`): (1) read the Household's own row; (2) read the Pocket's own
    row, which says whether it is the caller's (no row is `404`), deleted already (a delete is then the idempotent
    `204` and is never refused; a `PATCH` is `404`) and active (an inactive one skips the count, since it leaves
    the active set as it was); (3) whether **another** active, live Pocket of the Household exists, a separate
    statement, none being `LAST_POCKET`; (4) for a delete, whether any Expense references the Pocket
    (`POCKET_IN_USE`, ordered after `LAST_POCKET`); (5) the write. `NOT_FOUND` is decided before `LAST_POCKET`,
    so the refusal is only ever said about a Pocket of the caller's own Household. A refusal writes nothing, a
    rename sent beside `active: false` included. **Every writer that can shrink the active set is this
    transaction**: those two, and no others. Create, put back and a reactivation only add to the set, so they
    need no guard. A `PATCH` that leaves a Pocket active and renames nothing stays the one statement; a rename
    is a transaction of its own (`NOT_FOUND`, then `NAME_TAKEN` as a read, then the write). Two removals of the
    last two Pockets run one after the other (the one connection in the process, `BEGIN IMMEDIATE` against a
    second), so the second's count starts after the first has committed, and the test shows the run lose with the transactions off
    (`pocket_last_integration_test.go`).
  - **A put-back is "as if it was never deleted"** (#130, the maintainer's ruling). It clears
    `deleted_at` and, **in the same transaction**, redoes what a carry-forward skipped while the row
    was deleted: it reads the row, clears `deleted_at`, brings the
    current Budget Period into being (`budget.Materialise`, idempotent) and carries the Category's
    allocation forward with `budget.CarryCategoryForward`. That is **the carry-forward's own rule, not
    a second one**: `CopySource` and `CopyAllocationsForward` take an optional `category_id`, so there
    is one place that decides what a Period starts with (the hook for a recurring default, Q-17, or an
    annual plan, Q-20). The source for one Category is the nearest earlier Period that holds an
    allocation row **for it** (the Period's own copy may have come from one that never did); its allocation
    is carried as it stands when it is an amount. Nothing is written when the
    Category already has a row in the Period, when its allocation there is "none", or when no other
    Period holds one. Writes to `allocations` that can meet (the first-read copy and a put-back) are
    `ON CONFLICT (natural key) DO NOTHING` and the copy has a `NOT EXISTS`, so two rows cannot result. A put-back of a
    row that is not deleted writes nothing and materialises nothing.
  - The cross-site guard (§5) covers `DELETE` like every non-safe method; it was first exercised by
    `DELETE /pockets/{id}`, and a refused request deletes nothing.
  - *Scope: Household-scoped domain data.* Instance-local auth state — `sessions`, `credentials`,
    `invitations` — is exempt and hard-deletes. Session revocation **is** the row delete; a
    soft-deleted session is a live session that merely looks dead, and every read of the table would
    have to remember the filter. Taking this literally while writing `00001_baseline.sql` produces a
    logout that does not log anyone out.
  - *The one other exception: a Restore (#243, G7; `docs/adr/go/0007`).* **One function** may hard-delete
    Household data, and **only the restoring Household's rows in six tables: `pockets`, `categories`,
    `budgets`, `monthly_budgets`, `allocations` and `expenses`.** It **never hard-deletes `users` or
    `households`**: it writes no column of an existing User (N2) and updates the Household's own row, because `credentials`,
    `sessions` and `invitations.created_by` cascade from `users`, and a delete-and-reinsert would delete every
    password and session. **The reason** is exact state: a Restore gives back precisely what the Backup holds,
    Recycle Bin included, so a row that exists now and not in the Backup must go. It writes a pre-restore
    Backup first and re-checks its hash inside the write transaction, so a mistaken Restore is undone by
    restoring that Backup. No other code path deletes a Household row for good, and no endpoint exists whose
    job is to delete one. *Built in #324; a test fails if `DELETE FROM` on the six tables is anywhere but the Restore's query file, `backend/queries/restore.sql`, or if one on `users` or `households` is anywhere.*
  - *A clarification, not a third exception (#321, ruled 18 Dec 2026):* a Household's **off-site settings**
    are **instance-local configuration, not Household data** (they sit in a file beside the Backups, never in
    a Backup and never in a table of the database), so **removing them is not a delete endpoint** in this
    rule's sense: `POST /offsite/remove` forgets the Household's destination and keys on this instance and
    touches no Household row. **The Backups already uploaded stay where they are**: Afloat never deletes
    off-site (`docs/adr/go/0007`, Q10).
  - *A second clarification (#378, `docs/adr/go/0009`):* a User's **mail settings and marks** are
    instance-local too, in one table of their own (`mail_settings`, keyed on the User, with `household_id`,
    never columns of `users`) and in no Backup. It is **not auth state and claims no exemption: its rows
    are updated in place and never deleted**, and a write to it never touches `users`.
- **Tenancy:** every query touching Household-scoped data filters `household_id` **in SQL**, not only
  in middleware. **Two named exceptions:** the two Invitation token lookups (§5.1.2), and the **Backup
  scheduler's one query that lists every Household's id** (#243, G3; `docs/adr/go/0007`). Every query after
  that one, in the scheduler or in a Restore, filters `household_id` in SQL, and the Household comes from the
  row it listed or from the session, never from a request or a file.
- **Constraints:** `CHECK (amount <> 0)` on expenses — negatives are valid (refunds with no recorded
  original), zero is not.
- **Error envelope:** one shape, following Balances ADR-0027. It carries
  **codes, not messages**; the frontend localises.
- **Updates are `PATCH`, with merge semantics** (#113, the first one; every later update copies it).
  The body is JSON; an absent property is unchanged, an unknown property is `INVALID_JSON_BODY`
  (`additionalProperties: false`), and `{}` is a valid no-op. The answer is `200` with the whole
  resource. `null` clears a nullable field and is `INVALID_JSON_BODY` for any other, so a field that
  can be cleared needs a request type that tells absent from `null`, which oapi-codegen's default
  pointers cannot. **A clearable field** (#130, PR 5: `PATCH /household`'s
  `expected_monthly_income`, the first) is `nullable: true` in the contract (`$ref` the shared
  `MoneyInputOrNull` for money), which `nullable-type: true` in `oapi-codegen.yaml` generates as
  `nullable.Nullable[T]` (absent, `null` and a value are three states: `IsSpecified`, `IsNull`,
  `Get`); every nullable request property gets it, so none can be written as a pointer by mistake.
  In SQL it is an explicit flag beside the value, `col = CASE WHEN CAST(sqlc.arg(set_col) AS BOOLEAN) THEN
  sqlc.narg(col) ELSE col END`, the handler setting the flag when `IsSpecified()` and the
  value only when it is not `null`; `coalesce` stays the rule for a column `null` cannot clear.
  **Last write wins, per field:** no `If-Match`, no version column and no conflict code. Disjoint
  fields from two writers both land, because the update is one `UPDATE` with
  `coalesce(sqlc.narg(...), column)` (or the flagged `CASE` above), never a read-modify-write. A
  precondition header can be added later without breaking a client. The idempotent-create rule above
  concerns `POST` and a client-supplied id and does not apply; a `PATCH` of absolute values is
  idempotent on its own, so a retry is safe. A domain update is tenant-scoped in SQL (`WHERE id =
  <household_id from the session>`, never from the request), sets `updated_at` itself, to the
  application's instant (no trigger does), and is rejected before it runs by the contract's own rules,
  then by the handler's. **A boolean that a `false` must be able to set is `sqlc.narg` and a Go
  `*bool`** (`PATCH /pockets/{id}`'s `active`): a plain `bool` zero value would read as "absent" and
  silently drop every deactivation. A row that the `WHERE` does not match is no row, and the answer
  is `404 NOT_FOUND` (next bullet).
- **A `PATCH` on an Expense** (#140, X9 and R9; `PATCH /expenses/{id}`) is the merge `PATCH` above with
  a state-dependent write, so it has the shape of the Expense create (*Idempotent create*, above) and
  not that of the Pocket's: **one write transaction on the request's context, of statements in this
  order.** The body's own rules come first, before any statement (the amount's zero, the date, the
  description, the ownership pair, the least `(field, rule)`), so a foreign id with a bad body answers
  what an unknown one does. Then (1) read the Expense, scoped by `household_id`
  and `deleted_at IS NULL`: no row is the one `404` (unknown, another Household's, deleted; `{}`
  included); (2) read, in the create's order (the Household, then the Pocket, the
  Category, the owner), **each reference the body sends and that differs from the stored value**,
  each with its liveness predicate in the reading statement; a reference equal to the stored one is
  not looked at, so the amount of an Expense in a Pocket deactivated since can still be fixed
  (`invalid` and `inactive` are as at creation, and a body that changes no reference reads none of
  these, the Household's included); (3) one `UPDATE`, `household_id` in its `WHERE`, whose
  columns are `coalesce(arg, column)` where `null` cannot clear and the flagged `CASE` of the clearable
  rule where it can (`occurred_time`, `category_id`, `description`, and `owner_user_id`, which `joint`
  clears), so two writers of different columns both land. `ownership` and `owner_user_id` are a pair
  as at creation, except that sending neither leaves both as stored. **The read in step 1 is not there for the
  merge** (the `UPDATE` merges by itself) **but for the comparison in step 2**: "differs from the stored value" is
  decided from that read, and the read, the comparison and the `UPDATE` are one transaction, so nothing can
  move the Expense, or delete the Pocket it names, between them. **`updated_at` is moved
  only by a write that changes something** (a row-wise `IS NOT` of the stored columns
  against the values the `SET` list stores, in the same statement, `NULL`s counting as equal, so the statement still answers the
  row for a no-op and "no row" can only mean `404`); this is the rule #137 asks of the other
  `PATCH`es. There is no `409`. Nothing logs an amount or a description.
- **A list of changes inside a `PATCH`** (#130, PR 3: `PATCH /budget`'s `allocations`) is an array of
  `{key, value}` items, not a map (OpenAPI 3.0.3 has no `patternProperties`). A value that may be cleared
  is **required and nullable** on the item (`allocation: null` is "none", an absent key is a contract
  `required` failure and never a clear), and a Category not listed is untouched. **Failure order:** the
  contract's rules (a nested failure names its path, `allocations.<index>.<property>`), then the handler's,
  all before anything is written, so a refused request writes nothing and does not even materialise a
  Period: a repeated key is `VALIDATION {field: category_id, rule: unique}`; then, item by item in the order
  sent (the handler's rules; the contract's own failure is the least by (field, rule) as a string, so with
  11 or more items `allocations.10` sorts before `allocations.2`), a key that is unknown, another Household's or deleted is `{category_id, invalid}` (one answer for
  the three, so a foreign id is never confirmed); `null` is none for a Category of either Kind (#312), so no handler rule reads the bucket.
  The write is **one transaction** (the Period's materialising, the Monthly Budget if sent, and every
  item; the answer is read after it commits, next bullet), one upsert per item, each checking in the same
  statement that the Category is the Household's own and live; zero rows rolls everything back and answers
  the same `invalid` (a Category deleted between the check and the write). Items are written **in key order,
  whatever order they were sent in**: no lock order is needed (§4, *One connection*), and the order is kept
  so that what is written does not depend on how the request was sorted.
- **A response built from more than one statement is read from one snapshot** (#130, PR 3). A concurrent edit
  that lands between two of its statements would leave the answer half old and half new (a Monthly Budget from
  before an edit beside allocations from after it: a Budget that never existed), so the read is one `BeginRead`
  transaction (*One connection*, above): the connection is held for the whole read, so no writer runs between
  its statements. A writer in the same process waits for the connection until the read ends; it takes no
  write lock, so it never makes a second process wait. `GET /budget` therefore
  materialises its Period first, if it must, in a write transaction of its own that commits
  (`budget.EnsurePeriod`), and then reads the answer in `readSnapshot`. **`PATCH /budget` reads its answer inside
  its write transaction, before the commit** (maintainer's ruling, #264, replacing #130's read after the commit),
  by the same code as `GET`. That transaction is the one writer (*One connection*, above), so the answer is the
  request's own change and nothing else; and a failure of the read rolls the change back with the rest, so a
  `500` always means nothing was saved.
- **A read of derived figures ensures the Period, then reads one snapshot** (#155, PR 1; `GET /dashboard`).
  The figures are made of the Budget and the Expenses, so the read is the first of every Period and may
  write once: `budget.EnsurePeriod` (the look-up, then `Materialise` in a transaction of its own that
  commits, the step `GET /budget` always took, now exported) runs first, `HEAD` included, and a Household
  that carried a Budget forward is never told by one screen that it has none. Everything the answer holds is
  then read in one `BeginRead` snapshot (*One connection*, above), **the Household row included**: the currency a
  figure is stated in is read with the figures, not before the Period was ensured. The Position
  is worked out before it, outside it: `budget.LocateHousehold` (`Locate` plus the Household row it read)
  gives Today and the Period, and the settings that row carries for the arithmetic (`period_start_day`,
  `day_starts_at`, `allowance_mode`) come from that same read. Every figure is keyed by that one
  Position, so a concurrent settings change yields an answer as of a moment earlier, never a mix; a setting
  the snapshot reads never enters the Period Day arithmetic. A
  failure of either step is `500` and the next read retries. **The only read that writes is the current
  Period's first read** (#172 ruling 9, clarified 1 Dec 2026): `GET /dashboard?period=` naming a **past
  Period**, a gap included, never calls `EnsurePeriod`, so no GET or HEAD of one writes, and a label that
  cannot be named (in the future, or before the Household's first Period with a Monthly Budget) is `VALIDATION
  {period, invalid}`, decided before anything is ensured. **`GET` and `PATCH /budget` take the same `period`**
  (#172 ruling 11), resolved by one function (`budget.Named`, over `budget.FirstPeriod`, which the dashboard's
  `periods` list also uses, so what can be named and what is offered are one rule): a `GET` of a past Period
  or a gap reads one snapshot and writes nothing; a `PATCH` of one is the usual write transaction on that
  Period (its transaction re-reads the Household and re-derives Today's Period and the label from what is
  committed, so a `period_start_day` change between the early check and the write is refused or re-windowed,
  never written past; `Materialise` of a gap, which copies whenever the Period holds no `monthly_budgets` row,
  a marker-only Period included and never over a row it holds; then the upserts of its Monthly Budget and allocations, which overwrite that
  Period's rows and no other's), answered by the read of the Period written, inside that transaction (#264). A past Period is read by the same assembly with a
  Position whose Today is the day after its last, so every day has settled; its windows, and the list of
  selectable Periods, come from the one `period.Window` for the Household's current `period_start_day`
  and the `monthly_budgets` rows (one statement, `household_id` in SQL). Nothing here is derived by the
  client. The Expenses are read by **one statement**
  (`PeriodSpend`: live, `occurred_on` inside the Period's window, grouped by day, Category and Pocket), and
  Go folds that one result into every figure that reads them, so the figures cannot disagree about one
  Expense; `captured_at` is never read. **A property joins the wire in the PR that renders it** (#155 R5): the
  contract's `Dashboard` grows only by optional properties, each omitted when it has nothing to say and never
  `null`, so no PR removes what an earlier one added and each answer is a superset of the last. The currency of
  every `Money` in it is `Dashboard.currency`, the Household's `reporting_currency` as the snapshot saw it.
- **Tenancy on a path id** (#121, the first `{id}` route): an id that is **unknown, another
  Household's, or soft-deleted** answers one `404 NOT_FOUND`, a code with no `args`, the same bytes in
  every case and for every body, `{}` included (a no-op must not confirm another Household's id).
  The two operations that are *for* a deleted row, delete and put-back, answer it for an unknown or
  another Household's id only: the caller's own deleted row is a row to them, and the idempotent
  success. Not
  `403`, which says "exists, not yours". The order in which a request can fail, each step reached only
  if the earlier ones passed: the cross-site guard (`403`), the session (`401`), the id's shape (`400`
  from the binder), the body (`400`: the contract's rules, then the handler's), the statement (`404`,
  `409`). **Validation before lookup**, so a foreign id with a bad body answers what an unknown one
  does. This `404` is the first with an envelope: a path that matches no route is still a bare `404`
  (#56). A path parameter is a `format: uuid` with **no `pattern` and no `maxLength`**: the validator
  checks a path on its encoded form and the binder reads the decoded one (#106), and a `pattern` would
  refuse `%30192f...`, the percent-encoded spelling of a valid id. The spellings `uuid.Parse` accepts
  (upper case, `urn:uuid:`, braces, 32 hex) name the same row and are accepted.

## 5. Authentication

**MVP: local email + password only.** Server-side session, session cookie.

Cookie attributes — **host-only** (no `Domain` attribute), `HttpOnly`, `Secure`, `SameSite=Lax`. This
is not a default worth drifting from: `demo.` and `preview.` sit under a shared parent, and a cookie
scoped to `.afloat.kerti.dev` would leak a demo session into preview.

**Session cookie rather than a bearer token, deliberately.** A cookie keeps the entire mechanism
server-side and the client sees one opaque value; revocation is a row delete. A JWT scheme adds claims,
signing and expiry to get right, and nothing in the OpenAPI contract checks any of that.

**Users carry no credential column.** Credentials live in their own table keyed by user. This is the
one design cost paid up front so that Google OAuth later is an additive provider rather than a
migration of the user model — and it is the shape Balances arrived at anyway (a "dormant member" is a
user row with no credential).

**No email in MVP.** Invitations are a one-time link generated and displayed in the UI, delivered by
the inviting User. Password reset is a CLI command on the instance, `afloat reset-password <email>` (§5.1).

### 5.1 Session and credential mechanics

Settled against Balances' implementation (its ADR-0017, ADR-0027, ADR-0039) so a household running
both apps meets the same login and the same session behaviour in each. Afloat still knows nothing
about Balances at runtime (`VISION.md` §5) — this is shared shape, not an integration. Where Afloat
departs, the reason is below; departures are the interesting part, so don't quietly re-converge.

**Password hashing: Argon2id**, `m=19456` KiB (19 MiB), `t=2`, `p=1`, 16-byte random salt, 32-byte
key. Stored as a PHC string (`$argon2id$v=19$m=...,t=...,p=...$salt$hash`), so the cost parameters
travel with each hash and can be retuned with no migration. These are OWASP's current floor and
Balances' exact values. A hash is verified by the parameters inside it, never by the current
constants — `contract/testdata/argon2.json` pins that against hashes from an independent
implementation as well as Go's own.

**Password policy is a floor only:** minimum length plus a common-password denylist. No composition
rules. Cap the maximum length too, and put a body-size limit on JSON routes — Balances caps only its
file-upload handlers. Both lengths are counted in **Unicode code points**, not bytes and not UTF-16
units: an Indonesian or any non-ASCII passphrase must not be penalised for encoding wider. Go counts
runes.

**The denylist is one file, `backend/internal/auth/common_passwords.txt`**, embedded in the binary.

**Session tokens are hashed at rest.** The cookie carries a 256-bit random, URL-safe value; the
`sessions` primary key is its SHA-256. A database leak yields nothing usable. Hash before every read
and write; the cookie keeps the plaintext, or the next lookup never matches.

**`sessions.user_agent`'s storage rule, in order (#70, on top of #32 item 4's original empty-is-NULL
rule): fold HTAB to SP and trim SP/HTAB from both ends; absent or empty is NULL; not valid UTF-8 is
NULL; otherwise truncated to 512 Unicode code points, on a code point boundary.** The backend may
not read a client-supplied header and hand it to the database unexamined: Go's `r.UserAgent()`
carries a header's raw bytes through untouched, and a `TEXT` column is meant to hold text, so an
invalid header must not reach it as it came. (The failure that made this a rule happened under PostgreSQL,
which refused the whole login with a 500 over one invalid byte, `0x85`, that had nothing to do with the
password; SQLite would have stored the bytes, which is why the rule is kept and not left to the engine.) The fold step exists because servers and proxies
unfold an obsolete header fold (RFC 7230 §3.2.4's obs-fold) differently: Go collapses
`CRLF 1*(SP/HTAB)` to a single SP; others drop only the CRLF and keep the fold's own whitespace, tab
included. Folding HTAB to SP and trimming both ends converges every measured case (an internal tab, a
fold with nothing before it, a fold with nothing after it) to the same stored string whichever hop did
the unfolding — a real inline tab a client meant literally is stored as a space, because past this
rewrite there is no byte left to tell the two apart by. `sanitizeUserAgent` applies the whole rule at
capture time, before the value ever reaches a session row; a raw-socket test (`obs_fold_test.go`)
exercises it end to end, since a client library that refuses to put a raw CR or LF in a header value —
as Go's own does — cannot drive the conformance harness through it.

**Sliding TTL, with an absolute cap — this is a departure.** Balances refreshes `expires_at` on every
authenticated request and never consults `created_at`, so a stolen cookie stays valid for as long as
the attacker keeps using it and the 30 days never arrive. Afloat keeps the sliding window and adds an
absolute lifetime checked against `created_at`. Re-authenticating a few times a year is not friction
worth a permanent session for.

**Touch the session on a threshold, not on every request — also a departure.** Balances issues an
`UPDATE` per authenticated request, which makes every `GET` a write on the one table read by every
request. Only refresh when more than half the TTL has elapsed: same observable behaviour, a fraction
of the writes, no row bloat. Capture is the hot path (PRD E1) and the PWA re-probes on every resume.

**Login must not enumerate accounts.** Unknown email, a User with no credential, and a wrong password
all return one `INVALID_CREDENTIALS`; the comparison is constant-time; and a request for an
address with no account still pays the full hashing cost, so timing cannot distinguish present from
absent either. All three, not two of three.

**A stored hash's cost is capped too: `m ≤ 65536` KiB and `t ≤ 10` (#68).** The PHC string carries its
own cost (above), which is what lets the current constants be retuned with no migration — but read
back unbounded, that same freedom lets a stored string alone dictate how much memory and time one
verify spends, worse once the concurrency cap below admits several such verifies at once. `65536` KiB
(64 MiB) and `10` iterations are headroom over the operating cost (`m=19456`, `t=2`) — about 3.4× the
memory and 5× the iterations — not x/crypto's absence of one. `parsePHC` refuses a stored hash above
either bound, through the same silent-log reject path as every other malformed PHC string (below). A
cost increase past either ceiling means raising the ceiling first, deliberately, rather than a stored
string quietly being allowed to cost more than the code that reads it expects.
`contract/testdata/argon2.json` carries accept rows at exactly `m=65536` and `t=10` and reject rows one
past each; the suite reads them.

**Concurrent Argon2id hashing is capped at 4, process-wide — a departure surfaced by
#33.** `m=19456` KiB is allocated *per hash in flight*, not once, so with no bound an unauthenticated
caller chooses the process's peak memory: 30 concurrent logins want `30 × 19 MiB ≈ 570 MiB`, and a Go
process that exceeds available memory is killed outright rather than degrading. Afloat's deployment target is a self-hosted box
(`VISION.md`), where that is the whole machine. At the cap, `4 × 19 MiB ≈ 76 MiB` of Argon2 memory
live at once — worst case `4 × 64 MiB = 256 MiB` if every hash in flight happened to be a stored hash
at the #68 ceiling. That is live memory, not the process's footprint: a finished hash's memory is reclaimed
only when the garbage collector runs, and Go's default `GOGC=100` lets the heap reach about twice its
live size first, so the peak can run to roughly double. Still bounded, which is the point. Retuning
Argon2id's cost parameter later must be checked against this arithmetic before it ships, or the memory
ceiling moves silently. The cap is a **fixed constant, not a §12 environment
variable** — small enough to fit the smallest supported deployment, large enough (~80 hashes/sec at
this cost, on a host with at least four cores) that a household's simultaneous logins are never
serialised behind each other in practice.

The dummy-cost-equalizer hash (the unknown-address path above) shares the **same** semaphore as a
real hash, not a separate one — the bound is on total concurrent Argon2 work regardless of account
validity, or bounding only the real path leaves the dummy path free to blow the same ceiling. A
request beyond the cap **queues for a permit rather than answering 429 immediately**: an immediate
429 would leak that the server is busy, which is not an account-level fact, and the login path's
whole constant-work design (previous paragraph) is built to hide exactly that kind of signal. Queueing
adds latency that is a function of load, not of the account being checked, so the enumeration-
resistance property survives it. The wait is bounded by the timeout the request already has, not a
second one invented for this step: the request context's deadline, set by chi's `Timeout`
middleware from `AFLOAT_HTTP_WRITE_TIMEOUT`. A login still queued when the wait runs out answers `500 INTERNAL` and records **no** backoff failure, because its password was never checked.

**The deadline bounds the wait, not the login.** A login that took its permit in time finishes: the
second backoff read, the hash, the failure write and, on success, the session. That work runs on a
context detached from the request, bounded by the handler timeout again, counted from the permit. So
a login can run longer than `AFLOAT_HTTP_WRITE_TIMEOUT` end to end, and its answer can then miss the connection's write deadline (`AFLOAT_HTTP_WRITE_TIMEOUT` plus the 5s grace, §12),
but its failure is still recorded, and that is the part that matters.
Bounding it by the request deadline instead lets a flood switch the backoff off: behind a queue
filled faster than the cap clears, the login that gets a permit is the one about to run out of time,
its hash carries it past the deadline, and the failure write then fails. Its guess was checked and
answered `401`, but nothing was recorded, so the backoff never grows. Measured before the fix,
with the deadline scaled down to 300 ms: under a flood of unknown addresses, 4 to 9 guesses at one
account were answered `401` against a recorded `failure_count` of 1. A client that leaves after its
permit is taken no longer stops the login either; the answer is lost, but the failure is recorded.

**A login reads its backoff twice, the second time holding its permit.** The first read, before the
queue, answers a throttled caller without making it wait. It cannot be the only one: every login in a
burst on one account reads it before any of them has failed, so they all pass it, all queue, and all
have their passwords checked, at the cap's ~80 guesses a second for as long as the burst lasts, the
backoff never applying. So the permit is held from a second read, through the hash, to the failure
write. One caller's failure is written before the permit passes on, and the next caller reads it and
answers `429` without hashing. At most the cap's worth of logins hold permits at once, so a burst on one
account gets up to 4 guesses before the backoff applies, not the whole queue. The `429` is the same
answer the first read gives, keyed on the address and the IP whether or not the account exists, so the
wait before it tells a caller nothing the first read would not. The permit covers database round
trips as well as the hash: the backoff read and, on a failure, one write per key (the address's and the
IP's). So the cap's ~80 logins a second assumes a quick database. A slow one holds each permit longer
and lowers that rate for as long as it stays slow; nothing breaks, and it recovers when the database
does.

The queue moves what a login flood costs; it does not remove it. What runs ahead of the queue is not
capped: the first backoff read and the two credential lookups share the database's one connection with every
endpoint, so a flood fast enough to saturate it slows everything, as it did before the cap. A
queued login is a parked goroutine, so the queue itself slows logins and no other endpoint. But nothing bounds how many wait: each holds its goroutine and client connection, a few
tens of KiB rather than a hash's 19 MiB, for up to `AFLOAT_HTTP_WRITE_TIMEOUT`, so a flood faster than the cap
clears (about 80 logins a second) grows memory with its rate for as long as it lasts. It holds no
database connection while it waits: a statement takes the one connection only while it runs. A client that leaves
ends its wait, and no hash runs for it. Whether the wait needs a bound is open: #54.

**The rate-limit key is the connection's own address, unless the operator names the proxy in front
(`AFLOAT_TRUSTED_PROXIES`, §12, #110).** Self-hosting means there may be no proxy in front, so nothing strips
`X-Forwarded-For` and it is attacker-controlled — using it unconditionally means an attacker picks a
fresh key per request and the per-IP backoff stops existing. So `X-Forwarded-For` is read **only from a
peer in the operator's list**, from the right, and the client is the first address in it that is not
itself a trusted hop (`backend/internal/clientip`; the rules are in §12). With the list empty, which is
the default, no header is read and the key is the peer's address, as it was before the variable
existed. chi's `RealIP` middleware stays unmounted: it rewrites `RemoteAddr` from the header whoever
sent it. The address that keys `ip:` and `register-ip:` is that client's: an IPv4 address as its
canonical string, an IPv6 address as its **/64** (§5.1.1).

**Login backoff lives in the database — a departure, and the load-bearing one.** Per-IP and per-email
exponential backoff, capped, returning `429` with `Retry-After`. Backoff, never a hard lockout: a
lockout on a self-hosted household app is a footgun. Balances keeps the limiter in process memory. A
table keyed by ip/email with a `backoff_until` is testable, shared by every process serving the
instance, and survives a restart, which the in-memory version does not. **The arithmetic is Go's**
(`auth.nextFailure` and `backoffWindow`): `recordLoginFailure` reads the key's row, works out the next count
and window and writes them in one `BEGIN IMMEDIATE` transaction, so concurrent failures on one key count N and
not N-1 (each runs after the one before it, on the one connection or behind `BEGIN IMMEDIATE`, and reads the
count that one wrote), held to
`contract/testdata/login_backoff.json`.

The curve is `AFLOAT_LOGIN_FIRST_BACKOFF` (default `1s`) after the first failure, doubling per failure,
capped at `AFLOAT_LOGIN_MAX_BACKOFF` (default `5m`) — §12. The doubling stops once it passes the cap, however
many failures follow: unclamped, the doubling overflowed at the 45th (the version that did this in SQL
overflowed PostgreSQL's interval there; a Go duration overflows past 2^63 ns, so it is capped before it
can), the write failed, and from then on the key was never throttled again. What those defaults produce, and which keys a
failure writes, is `contract/testdata/login_backoff.json`; the suite reads it, and holds the defaults
to it (#16). The same goes for Argon2id: `contract/testdata/argon2.json` carries hashes minted by two
independent implementations, which must verify, and strings that must not. The accepted spelling is
exactly `$argon2id$v=19$m=…,t=…,p=…$salt$hash`, unpadded standard base64, `8p ≤ m ≤ 65536` KiB,
`1 ≤ t ≤ 10` (#68's ceiling, above), `1 ≤ p ≤ 255`, a hash of at least 4 bytes, and no base64 segment
of a length that cannot decode: the parser was once looser than that, and a malformed stored string
answers "does not verify", never an error or a panic.

**A database outage is not a statement about an account (#23, #27).** Only a lookup that genuinely
found nothing counts as an absent user, credential or session: `sql.ErrNoRows`. Every other failure — a dropped connection, an exhausted pool — answers login
with `500 INTERNAL`, not `401 INVALID_CREDENTIALS`, and records **no** backoff failure. Session
resolution **leaves the cookie alone** and marks the request as one whose session it could not read,
so a route that needs a session answers `500 INTERNAL` and the same cookie works again once the
database is back. An unreadable session is a `500` with the cookie kept; an invalid one (no such
session, expired, or outliving its User: `sql.ErrNoRows`) is a `401` with the cookie cleared; no cookie
is a `401`. A `401` tells the client to sign in again, which is the wrong instruction over an outage.
Answering an outage as though it were
about the account costs something that outlives the outage: a password reset that was never needed,
every address that tried to log in during it left sitting behind a backoff window, every active
session logged out. A 500 is not an answer about any one address: an outage that takes the database
down fails the lookups for every address alike. It is not quite uniform, though. A known address makes
one more query before the Argon2 permit than an unknown one (the credential lookup), so under a starved
pool its 500s come a little more often, and a caller flooding logins could compare the rates. That
residual, and the extra round trip it rides on, is #55.

**One clock: the application's.** Every instant the code compares or writes comes from the application's clock,
read once per unit of work and passed into each statement that sets or compares an instant; no query and no
column default calls `now()` (ADR 0006 R2). A handler that waits for the Argon2 permit or for a hash reads the
clock again after the wait, since a reading carried across a wait of seconds would date a backoff window in the
past (ruled 9 Dec 2026, #249); the rows one unit writes share one reading. The rule this replaced, that any
window the database also evaluates comes from the database's clock (`aa1f68f`, #25), had one recorded reason, **two
clocks**: a window the database evaluated (a session's lifetime, a backoff) was measured against the
database's `now()` while the application wrote it from its own, and the two disagreed by their skew at the
boundary (#25; #190 was the same fault). An embedded database has one clock, the process's, and the
application's can be faked in a test where SQLite's own cannot (`budget.Deps.Now`, `auth`'s `h.now()`). What
survives of the old rule is its principle: when a boundary is checked, compute anything derived from it in the
same place as the comparison, and never re-derive it against a different clock. A live session is
`expires_at > :now` and `created_at > :now` less `AFLOAT_SESSION_MAX_LIFETIME`, both instants the request's; interval
arithmetic (an Invitation's 72 hours, the Handshake's 15 minutes, a backoff's remainder) is Go's.

**Revoke every session on a password reset.** The reset is the "assume it was compromised" lever;
delete the user's sessions inside the same transaction before minting the new one.

**A password change is that recipe (#119).** `POST /auth/local/change-password` revokes every session
the User holds, **the caller's included**, and mints a fresh one for the caller, in one transaction with
the credential write: the credential is compare-and-swapped (`UPDATE credentials SET password_hash =
$new WHERE user_id = $id AND password_hash = $verified`, zero rows being a wrong current password),
`DeleteSessionsForUser` runs, and the new session is inserted through the transaction's own querier.
Rotating rather than keeping the current session matters because a thief who copied *this* browser's
cookie holds the very token that "revoke the others" would leave live. The `204` carries the new
session's `Set-Cookie`; the generated visitor writes it with `Header().Set`, which replaces a refreshed
cookie the session middleware queued for the old token. A request in flight with the old cookie when
the transaction commits answers `401`, and a `204` lost on the wire leaves the browser with a dead
cookie: both are the price of rotation and are accepted. **Known limit:** a login that verified the old
password before the change committed, and inserts its session after the revocation, survives it. The
window is one Argon2 verify, and the attacker must already hold the old password, which the change has
just retired. **An email change touches no session**: a session is keyed on the User's id, not the
address, and what stops a stolen cookie from swapping the sign-in handle is the current-password gate.

**A Restore, and an undo of one, ends the Household's other sessions (#406, ruled 27 Dec 2026; ADR 0007, *Who
stays signed in*).** Inside the Restore's transaction every session of the Household's Users is revoked but the
one that asked; after the commit that one is replaced by a new one, both or neither, in a transaction of its
own, as a password change replaces the caller's. A failure to replace it leaves it as it was and the Restore
done, and one revoked in the meantime gets no successor. If the client has already gone, it is not replaced and the
old token stays good (#416, ruled 28 Dec 2026). One that ended before the transaction began refuses the
Restore, `401 UNAUTHORIZED`, with nothing changed. Filtered by `household_id` through `users`, so no
other Household's session is touched. `afloat restore` creates no session and ends none.

**The current-password check has a backoff of its own (#119).** Both credential-gated operations (change
password, change email) verify the current password, and the holder of a stolen cookie is exactly who
can guess at it from inside a session, so a wrong one is `403 INVALID_CURRENT_PASSWORD` and arms a
window under the key **`current-password:<user id>`** in `login_attempts`. **One key for both
operations**, so the two routes cannot double the guesses; login's curve (`AFLOAT_LOGIN_FIRST_BACKOFF`,
doubling, `AFLOAT_LOGIN_MAX_BACKOFF`); **one try at a time per User** (#448), so tries sent together get one
guess per window and not one per permit; read before queueing and again under the Argon2 permit, and recorded
before the User's turn and the permit pass on, on a context detached from the request (§5.1.1's register discipline);
**cleared on success**. A request inside the window is `429 TOO_MANY_ATTEMPTS` with `Retry-After`. It is
not login's keys, and the reasons are the point: `email:<address>` would let a stolen session throttle
the owner's sign-in, and the owner's own typos here would throttle sign-in on every device. Keyed on the
User it needs no address, so it has no `ip:` component, adds at most one `login_attempts` row per User,
and it decays, but **only after a day without a wrong try** (#448, ruled 30 Dec 2026; §5.1.1), longer than
the other keys, so that a stolen session cannot pause until the count is forgotten and start again at the
first window. A User with no credential row is answered as a wrong current password, verified
against the dummy hash at the same cost, as login's dormant User is. **The same check, with the same key,
refusal and backoff, gates the Backup operations (#243, D2 and O9; `docs/adr/go/0007`):** a **Restore** and
its undo, a **download of a Backup**, and **any change to a Household's off-site settings**, the Backup
passphrase included; turning Backups by mail on and Send a Backup now use it too (`docs/adr/go/0009`).

**The operator's reset is that recipe from the command line (#118).** `afloat reset-password <email>`, run
on the instance (`docker compose exec app /afloat reset-password <email>`), is a third subcommand of
the one binary (§14.4) with no network surface. It loads the server's configuration, opens the same
`AFLOAT_DATABASE_PATH`, runs the boot-time schema check (§7.1) and **never migrates**, so a database the server
would refuse to start against is refused with the server's own message and nothing is written; a path that
is not an existing SQLite database (absent, empty or foreign) is refused before it is opened, so no file, `-wal`
or `-shm` is created and no byte changes. The address is looked at before the operator is asked for
anything, then one `BEGIN IMMEDIATE` transaction reads the User and their credential again and, in order,
swaps the credential's hash (compare-and-swap against the hash the operator's lookup read; an account soft-deleted, or
a password changed, since that lookup is a refusal),
runs `DeleteSessionsForUser`, and deletes the User's `current-password:<user id>` key and login's
`email:<lowercased address>` key (ruled 14 Dec 2026: the person's own earlier attempts no longer hold them). It never
deletes an `ip:` key, which belongs to everyone behind that address, so a person still inside an `ip:`
window waits it out (at most `AFLOAT_LOGIN_MAX_BACKOFF`), and never another User's key. **No session is minted**:
the person signs in. It may run while the server has the file open: the driver's busy timeout makes it
queue behind a server transaction, and a lock held past the timeout is a refusal with nothing written
(the data-directory lock, #266, is separate and not built). **The password is never an argument or a
flag** (shell history, `ps`): on a terminal it is asked twice, without echo (`golang.org/x/term`), and
from a pipe it is the first line of standard input. The policy (§5.1.1) and the hash (the Argon2id
parameters and permit of a request) are the requests'. An unknown or soft-deleted address, and a dormant
User with no credential row, are refused and nothing is written: a reset only replaces a password that
exists and never creates one (ruled 14 Dec 2026), so it cannot invent a login for someone who never had
one. Exit codes: `0` done, `1` a refusal (including a failed write, which names a lock only when the error is one, and a
failed commit, which says the outcome is not known and to run the command again), `2` usage. Nothing it prints or logs
holds the password or a hash.

**A second CSRF layer behind `SameSite=Lax`.** Reject a non-safe-method request whose
`Sec-Fetch-Site` or `Origin` names another site, before it reaches a handler —
`CROSS_SITE_REQUEST_BLOCKED`, 403.

**`Secure` on the session cookie is configurable only so local dev over HTTP works.** It defaults to
true; no deployment document suggests otherwise.

### 5.1.1 Registration, the handshake and the founding gate

Settled with Rad on 19 Nov 2026 (issue #108) against Balances' code (its `auth/local.go`,
`auth/onboarding.go`, ADR-0038 and ADR-0039), so a household running both apps meets the same sign-up
in each. The departures, and the reason for each, are below.

**Registration creates no account.** `POST /auth/local/register` validates, hashes and stores the
would-be credential in an **onboarding handshake**; the User, the Household and the credential are
created only when the person commits at the gate (`POST /onboarding/choice`). The handshake is the
`onboarding_handshakes` table: `id` (the opaque token, minted like a session id and **hashed at rest**
the same way, so a leaked row is not a presentable cookie), `email`, `user_display_name`, `locale`,
`password_hash` (nullable, for the day a Google identity opens one), `created_at`, `expires_at`. TTL
**15 minutes**, fixed, not a §12 variable. There is no `household_id`: nothing exists yet to point at.
It is instance-local auth state, so it hard-deletes like `sessions` (§4); liveness is `expires_at > :now`,
the application's instant (§5.1), and registration sweeps expired rows on the way in. The handshake cookie
is `afloat_onboarding`: host-only, `HttpOnly`, `SameSite=Lax`, `Secure` per `AFLOAT_COOKIE_SECURE`,
expiring with the handshake. No session is issued until the commit.

**The gate offers "found" only, for good.** `GET /onboarding/options` answers `{email, user_display_name,
founding_open}`. `POST /onboarding/choice` takes `{found: true, household_display_name,
pocket_display_name}` and nothing else (`additionalProperties: false`). An invited person never reaches the
gate (§5.1.2). The commit creates
the Household, the User, the credential **and one active Pocket** in the one transaction (#140, R2: a
Household always has a Pocket), the Pocket's name under a Pocket's own rule (`auth.CheckPocketDisplayName`,
the function the Pocket handlers call), checked after the Household's and before the handshake is claimed. Anything that is not a found choice is `400 VALIDATION`.
No live handshake is `401 UNAUTHORIZED`, and a stale cookie is cleared; `FOUNDING_DISABLED` is `403`,
checked after the handshake. That ordering hides nothing: `GET /auth/methods` is public and reports
`founding_open`, so anyone can read the instance's posture without a handshake. The server enforces
`AFLOAT_FOUNDING_DISABLED` itself, at register (§5.1.2, §12) and again at the commit; `founding_open` only tells the
client what to show.

**The commit is one transaction, and Balances' is not — a departure.** The handshake is claimed with
`DELETE ... RETURNING`; the Household, the User and the credential are inserted; the transaction
commits; only then is the session issued through the ordinary session path. Two concurrent commits on
one handshake are ordered by the one writer: the second finds it gone and answers `401`, having written nothing.
Balances runs these as separate statements, so a double submit there leaves an orphan Household. The
address can be taken between register and commit: the commit reads whether a live User holds it, inside the
transaction, after the claim and before any insert, and a held address is `409 EMAIL_TAKEN` and the whole
transaction rolls back, the claim included, so the handshake is as it was. The commit runs on a
context detached from the request's cancellation (bounded by the handler timeout again), so a client
that goes away does not turn "created or rolled back" into a coin flip. Requests that need no claim
(a body that is not a found choice, a bad name) are answered without spending the handshake.

**The Household name is the client's string — a departure.** The SPA pre-fills it from its own
catalogue (en-GB `{{name}}'s Household`, id-ID `Rumah tangga {{name}}`) and the person edits it. The
server stores what was submitted, trimmed, not blank, at most **60 code points** (Balances' cap):
`VALIDATION` with `rule: required` or `max`. **Editing runs the same rules** (`PATCH /household`,
#113): founding and editing call one function, `auth.CheckHouseholdDisplayName`, so neither can store
a name the other would refuse, and the field is named `household_display_name` in both. Balances
builds an English suggestion on the server; here the frontend owns every string (§9). A `U+0000` in a
name is refused as `VALIDATION` (`pattern`), before it reaches the database. A
`user_display_name` or `household_display_name` made only of whitespace and format characters (Unicode category Cf: zero-width space and joiners, word joiner,
BOM) is `VALIDATION` with `rule: required`, blank to the eye though not to `TrimSpace`; such
characters are never stripped from an otherwise visible name, and a bidi control inside one is
accepted (Balances parity).

**Server-generated ids at founding and joining — an exception to §4.** See §4: the Household's, the User's
and the first Pocket's UUIDv7s, and the UUIDv7 of the User a join creates (§5.1.2), are minted in Go.

**Password policy: Balances' exactly.** At least 10 code points (counted as runes), not in the embedded
common-password list (§5.1, compared case-insensitively). A failure is `400 WEAK_PASSWORD` with
`args.reason` of `min` or `breached`, checked **before any hashing** and after the email's shape (the
contract's own validation runs first, so a malformed email is `VALIDATION` whatever the password).
**Login is unchanged** and accepts any non-empty password, so a credential created under an older or
looser rule still signs in. The list is `common_passwords.txt`: Afloat's own plus the 10-rune-and-longer
entries of Balances' that it lacked, origin noted in the file.

**`EMAIL_TAKEN` enumerates, on purpose.** A registration whose address a live (not soft-deleted) User
holds, whether or not it has a credential, is `409 EMAIL_TAKEN`. Registration is the one place that has
to say so, as in Balances; **login stays non-enumerating** and is unchanged. Registering an address
that is free and one that is taken therefore differ in answer, and in cost (a taken one is not hashed).
The register backoff below limits only requests that reach the hash, so address enumeration through
`EMAIL_TAKEN` runs at database speed: accepted, with the rest of this trade.

**The two credential-gated routes fail in a fixed order (#119).** Change password and change email each
reach a step only if every earlier one passed: the session (`401`, from the contract); the body's shape
(`VALIDATION` or `INVALID_JSON_BODY`); for a password change, `new_password` against the policy,
**before any hashing and before the throttle** (`WEAK_PASSWORD`, so a weak password costs nothing and
records nothing); the throttle on `current-password:<user id>`, read before queueing (§5.1); the
credential, where only `sql.ErrNoRows` means none and any other failure is a `500` that records no
failure (#23); the Argon2 permit; then, detached from the request, the throttle again and the verify. Only
after the verify does the write run, so **an address's state is never revealed to a caller who has not
proved the password**: a wrong password with a taken address is `403`, never `409`. A change of address
that finds another live User holding it answers `409 EMAIL_TAKEN`: the check is a read inside the
write's transaction (the caller's own address excluded), before the `UPDATE`, and the unique index
(`users_email_idx`) is the backstop; the hash has already been paid for. It
enumerates exactly as registration does, and costs a hash per probe. The address is trimmed and
lower-cased before it is stored, so `Me.email` may differ in case from what was typed; the caller's own
address in any case, and a soft-deleted User's, are not taken. The change is not verified: there is no
mail transport, so a well-formed typo becomes the sign-in handle at once.

**A `500` from `PATCH /me` or change email changed nothing.** Each answers with the Household as well as
the User, so the `UPDATE` and the Household read run in one transaction: a failure at its begin, the
`UPDATE`, the read or the commit rolls back and answers `500 INTERNAL` with the row as it was. A `500`
never means a change landed that the caller was told had failed. A `409 EMAIL_TAKEN` is the same
rollback. The current-password proof runs before the transaction, so a wrong or throttled attempt
never opens one.

**Registration is rate limited like login, with its own key.** It runs Argon2 on unauthenticated
input, the exposure #33 capped. It shares login's concurrency permit (the bound is on total Argon2 work
whatever its source) and its discipline: the per-IP backoff is read before queueing, **read again under
the permit**, and the attempt recorded before the permit passes on, on a context detached from the
request, for the reasons in §5.1 above. The key is `register-ip:<addr>` in `login_attempts`, never
login's `ip:<addr>`, so a run of registrations cannot lock an address out of signing in nor a run of
failed logins out of registering. Per IP only: an address key would let anyone throttle a known
address's registration, and what is limited is hashing work, which the address does not change. It
counts every request that reaches the hash (a registration is an attempt whether or not it ends in an
account), with the same curve (`AFLOAT_LOGIN_FIRST_BACKOFF`, doubling, `AFLOAT_LOGIN_MAX_BACKOFF`), and nothing clears
it, though it decays: a person who registered several accounts from one address waits up to the cap
between them until a quiet gap forgets them (below).
Requests refused before the hash (policy, `EMAIL_TAKEN`, validation) record nothing. With
`AFLOAT_FOUNDING_DISABLED` set, registration answers `403` before the limiter (§5.1.2, §12): nothing is hashed and
nothing is recorded.

**The limiter forgets, and keys on the visitor (ruled 3 and 4 Dec 2026, built by #110).** Three limitations
this section once documented are reduced, not abolished, and the reasons are kept here because they are why
the design is what it is.

- **The key is the visitor's, not the proxy's.** Behind a reverse proxy every visitor used to share one
  `register-ip:` key, and one `ip:` key for login. The address is now the client `AFLOAT_TRUSTED_PROXIES` names
  (§5.1, §12), the canonical `netip.Addr.String()` of it, so every spelling of one address is one key.
  Login shared the problem but a successful login clears its keys; registration never did.
- **A count decays.** Every failure-write deletes the `login_attempts` rows whose backoff ended longer ago
  than their kind is retained: **twice `AFLOAT_LOGIN_MAX_BACKOFF`** for `ip:`, `email:` and `register-ip:`,
  and **a day** for `current-password:` (or twice the maximum where that is longer, so it is never forgotten
  sooner than the others; #448, ruled 30 Dec 2026). The sweep takes one cutoff for each and applies both
  inside its selection, so rows it must keep never fill the batch. It deletes in a bounded batch (a plain
  `DELETE`: nothing else can hold those rows), after the failure is recorded and the Argon2 permit is given
  back, so a delete never lengthens the permit's window. It
  is opportunistic on the write path: there is no scheduler (PRD Q-09). The key being written is **not left
  to that delete**: `recordLoginFailure` restarts the count at 1 itself (`nextFailure`) when the existing
  row's backoff ended more than its kind's retention ago, in the transaction that writes it. The multiple, 2,
  and the day are fixed constants in `auth` (`loginRetentionMultiple`, `currentPasswordRetention`), not §12
  variables. The gap is measured from when the backoff **ended**, so at the default cap the shorter one is up
  to about 15 minutes after the last failure (5 for the window, 10 for the retention), and the current
  password's a day and 5 minutes. A row with no `backoff_until` (none is written today) restarts by
  `updated_at` on the same rule when its own key is written; the sweep looks only at `backoff_until`, which
  the partial index serves.
  **"Consecutive failures"**, in `contract/testdata/login_backoff.json` and in this section, means
  failures with **no quiet gap of the key's retention between them**. **Why the current password's is
  longer:** with ten minutes, someone holding a copied session could pause and restart at a one-second wait,
  about 830 tries a day at the default limits; with a day the five-minute cap holds **this check** to about 290.
  Sign-in, where the same person can try the address `/me` shows, stays at about 830. The
  other keys keep the shorter one because anyone can type another person's address at sign-in, and a day's
  memory there would let one wrong try by a stranger make the owner wait five minutes instead of one second.
  Without any decay, after about ten lifetime
  registrations through one address every registration was followed by a `AFLOAT_LOGIN_MAX_BACKOFF` window, and
  one party registering every five minutes could keep registration closed to everyone else on that key,
  the instance's own operator included. Now a visitor who stays away for the retention starts
  again at the first window, and **a party registering every five minutes no longer closes registration to
  every other visitor** behind a correctly configured proxy. It does not close it to the party's own
  key: someone who shares it (the same IPv4 address, or the same /64) and registers just under the cap
  keeps it armed for everyone on that key. It denied registration, never sign-in (login's keys are
  separate), and `AFLOAT_FOUNDING_DISABLED` still makes it moot once the operator has founded their Household.
- **An IPv6 client is keyed by its /64**, spelled `<prefix>/64` (`2001:db8:1:2::/64`), so a host that owns
  a block cannot mint a fresh key per request, and a key can never be mistaken for a bare address. An IPv4
  address is its canonical string, and an IPv4-mapped IPv6 address is its IPv4. One helper builds the
  address part of both `ip:` and `register-ip:`; `email:` and `current-password:` have no address.
  `contract/testdata/login_backoff.json` pins the spellings, the retention and what "consecutive" means.

What remains:

- The limiter is per key, so an attacker with many /64s (or many IPv4 addresses) has many keys, as with
  any per-address limiter; the `email:` key bounds one account's guessing whatever they spread across.
- **Decay raises the rate of a patient guesser on one email**, to about 35 guesses an hour from about 12
  (a long wait at the cap, then a restart from the short windows). Accepted.
- **A client inside a trusted range can name itself.** Reading `X-Forwarded-For` from the right skips every
  trusted hop, so a peer in `AFLOAT_TRUSTED_PROXIES` that sends `X-Forwarded-For: <forged>, <its own address>`
  is keyed on `<forged>`. That is inherent to the walk and is kept. It is why the trust list carries a
  **third condition**, beyond the two in §12 and §14.5: **the proxy overwrites, never appends to, an
  incoming `X-Forwarded-For` from untrusted clients**, so that what reaches the app is what the proxy
  itself saw. The `Caddyfile` guarantees it (§14.5). `backend/internal/clientip` pins the behaviour.
- No minimum prefix length is enforced on `AFLOAT_TRUSTED_PROXIES`: only `/0` is refused.

**With the local provider off, register is a path that does not exist.** So are change password and
change email (#119): everything that needs the local credential lives under `/auth/local/*` and is behind
the gate, and `httpserver`'s list of gated paths must grow with the namespace (a test reads the contract
and fails for an `/auth/local/` route that is not on it). `PATCH /me` is not gated: a name, a language and
a zone are not credentials. The gate is shared with login (§5.2)
by one middleware matching on path alone: a bare 404 on every method, the same bytes and framing as an
unregistered path (`HEAD` included, whose `Content-Length` once differed on a live server: the
`headAsGet` stripping the unregistered path gets had to be applied to the gate too). The onboarding
routes are not gated: the gate is shared with providers still to come, and with no registration it has
no handshake to honour and answers `401` to everyone.

### 5.1.2 Invitations and joining

Decided by the maintainer on 2 Dec 2026 (issue #199), ahead of the code, against Balances' one-step local
invite accept (its `backend/internal/auth/local_invite.go` and ADR-0039). This is the one home for the
Invitation rules; the other sections point here. The departures, and the reason for each, are below.

**Who.** Any User may invite, list and revoke, for their own Household (PRD S2: no founder, no roles). An
Invitation is made by a User to an address that User types.

**The token.** 256 bits from `crypto/rand`, base64url, stored only as its SHA-256 (`token_hash`, hashed at
rest the way a session id is, §5.1), never listed and never logged. It is shown once, in the `201` of
`POST /invitations`, and the link carries it as a URL **fragment** (`/join#<token>`). A fragment is never
sent to a server, so the request logger, Caddy and a `Referer` never see it; the `/join` page reads it and
sends it in a `POST` body to the lookup and to the join.

**Expiry.** 72 hours, fixed, not a §12 variable. `expires_at` is the request's instant plus 72 hours, computed
in Go, and every liveness test is `expires_at > :now`, the application's instant and never the database's
(§5.1).

**Single use.** The join claims the Invitation with a conditional consume (`UPDATE invitations SET
accepted_at = :now WHERE token_hash = :hash AND accepted_at IS NULL AND expires_at > :now`, and the
Invitation's Household is live, `RETURNING ...`). A second join on one token matches zero rows and writes
nothing. Accepted rows are kept.

**Binding.** `invited_email`, stored trimmed and lower-cased, **is the new account's email**, read-only on
`/join`: the join request carries no address and no `household_id`. Possession of the link is the proof of
the address, as in Balances, because no email exists in MVP (§5). A forwarded link therefore joins whoever
holds it, as that address; the mailbox becomes the proof when email lands (PRD §4.1). An address a live User
already holds is `409 EMAIL_TAKEN` and there is no mismatch code. A User belongs to one Household for good
(PRD S1): an Invitation never moves an existing User.

**Lookup.** `POST /invitations/lookup` is public (`security: []`), provider-neutral (an invitee who arrives
by Google will need it too) and so **not** behind the disabled-local gate (§5.1.1: the gate covers what
needs the local credential), and read-only: it consumes nothing. It is a `POST` so the token rides a body,
never a URL. It returns the Household's name, the inviter's `user_display_name` and the address, to the
holder of the token only. An unknown, expired, used or revoked token is one
`409 INVITATION_NO_LONGER_VALID`, byte for byte. No limiter: the token is 256 bits and nothing here costs
Argon2.

**The join.** `POST /auth/local/join` is behind the disabled-local gate with the other `/auth/local/*`
routes, because it creates a local credential. The body is the token, the person's `user_display_name`
(**required**, and judged exactly as registration's: `auth.CheckUserDisplayName`, the same `VALIDATION`
field and rule, no default and no local-part fallback), a password and an optional locale. The checks run in
this order, each reached only if every earlier one passed:

1. The contract's body shape (`INVALID_JSON_BODY`, `VALIDATION`): an absent `user_display_name` is
   `{user_display_name, required}` and one over 255 code points is `max`, both judged before any rule below.
2. A **cheap token check**: the SHA-256 of the token and one indexed read of a live Invitation. None is
   `409 INVITATION_NO_LONGER_VALID`, with nothing hashed and nothing recorded. The read is advisory; step 8
   decides.
3. The password policy (`400 WEAK_PASSWORD`, §5.1.1), before any hashing.
4. The name rule, `auth.CheckUserDisplayName` on the typed name: `required` for a blank, whitespace-only
   or invisible one, `pattern` for a U+0000. It is cheap, so it runs before the throttle and Argon2,
   after the password policy (registration's relative order), and the name is stored trimmed.
5. The throttle, read on registration's own key (`register-ip:<addr>`, §5.1.1): `429`. It is read **before**
   the `EMAIL_TAKEN` lookup, so a throttled address learns nothing.
6. The `EMAIL_TAKEN` lookup on the Invitation's address, not hashed.
7. The Argon2 permit, the throttle read again under it, the hash, and the attempt recorded before the permit
   passes on: registration's discipline. **Argon2 runs only after the token check**, and the join shares
   registration's per-IP limiter because it reaches the same hash.
8. **One transaction**, on a context detached from the request's cancellation and bounded by the handler
   timeout, as the gate's commit is: the conditional consume above (zero rows rolls back,
   `409 INVITATION_NO_LONGER_VALID`: a concurrent join, a revoke or the clock won); the User inserted with
   a server-minted id into the Household **the consumed row names**, under the row's address; the credential
   inserted. The address is read inside this transaction, after the consume and before the insert, so a live
   User that holds it by now is `409 EMAIL_TAKEN`, and a failure anywhere in it, that one included, rolls the
   consume back, so the Invitation is still pending.
9. After the commit, the session is issued through the ordinary session path: `204` with the session
   cookie. A failure to issue it is a `500` with the account created, and the person signs in with the
   password they chose, as at the gate.

No handshake is opened and no Household or Pocket is created: the account exists outside the gate.

**Why the gate is not used.** Balances' Google gate (its ADR-0038) exists because a Google identity arrives
with no intent: nobody has said whether they are founding or joining, so the gate asks. Afloat's invited
person has just read the Household's name on the page they register on, so there is nothing left to ask.
Balances' local accept (its ADR-0039) is the model: one request, one transaction. PRD S1 is reworded to say
so, and the gate offers founding only, for good (§5.1.1).

**`AFLOAT_FOUNDING_DISABLED`.** With it set, `POST /auth/local/register` is refused `403 FOUNDING_DISABLED` (§12),
so an Invitation is the only way to a new account. The lookup and the join are unaffected. An operator
founds their Household, sets the flag, **then invites**.

**Create, list and revoke.** `POST /invitations`, in one transaction, first refuses an address a live User
holds (`409 EMAIL_TAKEN`; a soft-deleted User's address is free), then sweeps this
Household's expired unaccepted rows, deletes its pending row for the same address (**replace on create**:
the old link dies) and inserts. The address check shares the transaction with the write, so a join for the
same address that commits first is seen and the create is refused `EMAIL_TAKEN` (ruled, `PRD.md` §13
2026-12-10). `GET /invitations` lists what is pending: unaccepted, unexpired, and not an
address that now holds a live User; never a token or its hash. `DELETE /invitations/{id}` revokes. An
Invitation is instance-local auth state, so §4's exemption applies: it **really deletes**, and a revoke
cannot be undone (Delete, in Afloat, otherwise means soft delete with Undo). A second revoke is `404
NOT_FOUND`, the same bytes for an unknown, another Household's and an accepted id.

**Tenancy.** Every invitation query filters `household_id` in SQL (§4), with one named exception: the two
token lookups (the cheap check and the consume) take no Household id and return one, because the token is
all the caller has. The join's Household comes only from that row, never from the request.

**Ids and replay.** The Invitation's id and the id of the User a join creates are server-minted UUIDv7s
(§4). `POST /invitations` is **not replay-safe**: each call mints a new token and replaces the pending
Invitation for that address, so a lost `201` is recovered by inviting again. There is no client id to
replay, and the secret is shown once.

**Known limits** (ruled to document rather than change):

- Any User can add a permanent member, and no route removes one: deactivating a member is #198. There is no
  leave and no removal here.
- Neither the password reset CLI (#118, built: §5.1) nor #99 (a `Content-Security-Policy` and
  `Referrer-Policy` for the served frontend) is a prerequisite, and neither blocks; #110 is built (the
  join's key is registration's, so it decays and keys on the /64 as registration does).
- Creating an Invitation asks for no current-password re-entry (ruled).
- `POST /invitations` and the join answer `EMAIL_TAKEN`: an enumeration at database speed, as change-email
  already allows (§5.1.1).
- `GET /invitations` is unpaginated, bounded by the sweep and by who can mint.
- One person may hold two addresses, so two accounts.
- An invitee who registers at `/register` while founding is open founds their own Household (PRD S2b).

### 5.2 Wire shape

`/auth/local/*` is namespaced from day one so Google arrives as `/auth/google/*` without moving the
password routes. Anything that needs the local credential belongs there: `change-password` and
`change-email` (#119), which need the current password, are `POST`s in it and behind the disabled-local
gate (§5.1.1); a User's other settings are `PATCH /me`, which are not credentials and are not gated.
`INVALID_CURRENT_PASSWORD` is their own `403`: no `args`, and not a `401`, since the session is fine.

Login returns **204** with the cookie and no body; the client then calls `GET /me`.
That looks like a wasted round trip and isn't: Google arrives as a redirect that cannot return a body,
so the client needs the fetch-after-auth path regardless, and one post-auth path beats two.

**The session cookie is `afloat_session`, not Balances' bare `session`** — the one place sameness is
actively harmful. Host-only cookies don't collide across hostnames, but a self-hoster putting both
apps behind one hostname on different paths would have them silently overwrite each other.

The error envelope is Balances ADR-0027 exactly: `{"code": "SCREAMING_SNAKE", "args": {...}}`, no
`message` field, `args` values JSON primitives only. `VALIDATION` carries `{field, rule}` and reports
the first failing field only. The vocabulary is the contract's `ErrorCode` enum, closed and extended as
endpoints land. `ID_TAKEN` (#121) is a create whose client-supplied id is held by something other than a
live row of the caller's own Household, and `NAME_TAKEN` a name another live row already holds, at a create,
a rename or a put-back; both are
`409`, carry no `args`, and name no entity. `LAST_POCKET` (#140) is the delete or deactivation of the
Household's last active Pocket (`409`, no `args`; the guard is in §4). `NOT_FOUND` (#121) is an `{id}` that names no live row of
the caller's own Household (`404`, no `args`; see *Tenancy on a path id*, §4). `POCKET_IN_USE`,
`CATEGORY_IN_USE` and `CURRENCY_LOCKED` (#140) are `409`s with no `args`, each a delete or a change
refused because an Expense references the row or exists (§4, *Soft delete*, *Currency*). An **empty** `{id}`
segment on a route that still matches, such as `/pockets//put-back`, is a malformed id like any other:
`400 VALIDATION {field: id, rule: invalid}`, after the session check, as the binder refuses it
(ratified by the maintainer, 22 Nov, #121 PR 3). Only a path no route matches is the bare `404`: the
collection's `/pockets/` with a trailing slash, for one.

**Which request-body failure gets reported (#18).** The login tests drive this table:

- A body that is not an instance of the declared shape is `INVALID_JSON_BODY` with no `args`, whatever
  else is wrong with it. That covers malformed JSON (anything after the value, bytes that are not
  strict UTF-8, a byte order mark and a UTF-16 or UTF-32 body included), a body not sent as
  `application/json` (another `+json` type included), a non-object root, a wrong type (no scalar
  coercion: `5` is not a string), a `null`, and a property the schema does not declare.
- The media type is matched case-insensitively (ASCII letters only), whitespace around it ignored
  (RFC 9110 §8.3.1). One that is not `token/token` at all — a non-ASCII letter included — counts as no
  `Content-Type`, so a body is refused as undeclared whatever the validator's own folding would make
  of it. A body is read as UTF-8 whatever `charset` its `Content-Type` claims, a name no decoder
  knows included: `application/json` has no such parameter (RFC 8259 §11). Every other
  parameter is ignored too, an unparseable one included.
- Otherwise every failing field competes, an absent required one (`rule: required`) included. The
  reported one is the least by wire field name, then by rule.
- The contract's rules are judged before the handler's, not alongside them: the validator answers as
  middleware, so a handler rule (`iso4217`, a blank-to-the-eye name) competes only once every
  contract rule has passed. `{"period_start_day": 0, "household_display_name": ""}` reports
  `period_start_day` (`min`). Registration and every later write behave the same (#113).
- `rule` uses go-playground/validator's tag names (`required`, `min`, `max`, `email`), plus `pattern`,
  and, for a handler's own rules, `unique` (a repeated `category_id`) and `invalid` (a path `{id}` that is
  not a uuid, a `category_id` that names no live Category of the Household, an Expense's
  `owner_user_id` that is half a pair or no live User of the Household, or `uncategorised=true`
  beside `deleted=true`, a combination the Recycle Bin has no meaning for), **`inactive`** (a
  `pocket_id` or `category_id` naming the caller's own Pocket or Category that is no longer offered for
  new capture; unknown, another Household's and deleted are `invalid`, one answer) and **`nonzero`**
  (#140: an Expense's amount of zero in any spelling, `"0"`, `"0.0000"` or `"-0"`; go-playground's own
  tag is `ne`, which says nothing to a reader of the envelope, and the word echoes the
  `expenses_amount_nonzero` check that is the net under it). An Expense's `description` is the name rule
  with a cap of 200, and `occurred_on` is `invalid` for a real-looking date that is not a day or has no
  year (its contract rule is a `pattern`, not `format: date`, because a failed format is a bare
  `INVALID_JSON_BODY` with no field). A contract failure inside
  an array item names its path in `field` (`allocations.0.allocation`); a handler rule names the bare
  property (`category_id`, `allocation`).
- `minLength` and `maxLength` count code points, JSON Schema's characters: an emoji is one, not two
  UTF-16 units or four bytes.
- `format: email` trims, then validates: a padded address is accepted and trimmed again for the
  lookup, and an empty or all-space one is not an address. The trim is inside the format check only,
  so `maxLength` counts the padding. "Trim" is Go's `strings.TrimSpace`, and the address rule is the
  WHATWG one for `<input type=email>`, so the server accepts what a browser's email field does.
  `contract/testdata/email.json` lists the answers it must give.

This comes from the spec-validating middleware (`httpserver/openapi_validate.go`). The generated
models carry `format: email` as a plain `string` (`oapi-codegen.yaml`), so the decode does not check
the address a second time, and it canonicalises the media type itself rather than relying on
kin-openapi's matching, whose case-folding changed between releases (#89).

**Paths, headers and the body cap (#56, #67, #92).** The path and body-cap rules are cases in
`contract/conformance/cases/routing.yaml`; the header rules are pinned in the backend's own tests:

- **A percent-encoded path is its decoded route** (RFC 3986 §6.2.2.2): `/api/auth/local/%6Cogin` is
  login. `routeOnDecodedPath` clears `RawPath` so chi routes on the decoded path. **An encoded slash
  never becomes a separator:** the raw path is kept for chi when it holds `%2F`.
- **A path with no route is a path that does not exist.** `;`, `//`, a dot segment, an encoded slash,
  backslash or percent, `%00`, invalid UTF-8, an overlong or raw non-ASCII byte sequence (#64), and a
  non-OPTIONS method with the asterisk-form target `*` (RFC 9110 §7.1 reserves that form for OPTIONS):
  each gets the router's bare unregistered-path 404, headers included. No `ErrorCode` for it. The
  disabled-login gate compares the decoded path, so no spelling of the login path escapes it. An
  unknown method (`FOO`, `PROPFIND`) answers 405 — chi's own method-not-allowed handling, on every path
  including an unregistered one (#71).
- **The request line and headers are capped at 8 KiB (#92)**, `MaxHeaderBytes` in `cmd/afloat/main.go`,
  not `net/http`'s 1 MiB default: self-hosting means there may be no proxy in front to cap them. A
  fixed constant, not a §12 variable. `net/http` reads up to 4 KiB of slop past it — up to 8 KiB is
  always accepted, past 12 KiB always refused — then answers `431` itself, before any handler runs:
  a bare plain-text answer, outside the fixed response-header set and the access log, like the
  connector-level 400s. No `ErrorCode` for it.
- **Header values are unrestricted (#67)**, a UTF-8 byte in the 0x80–0xFF range included. Header
  *names* stay strict: `net/http` refuses an invalid name outright — verified with `X-\xe9: 1` and a
  DEL or HTAB byte in the name, each a bare `400 Bad Request` — and refuses a genuine control character
  in a header *value* (C0 minus HTAB, plus DEL) the same way, before `httpserver` ever sees the request.
- **HEAD and OPTIONS (#66).** HEAD answers like GET — RFC 9110 §9.1 requires it of a general-purpose
  server, and a `headAsGet` middleware ahead of the contract's own router provides it (chi's
  `middleware.GetHead` rewrites only its routing lookup, not `r.Method`, which the spec-validating
  middleware still reads). OPTIONS is a flat, content-free 405 everywhere — no `Allow` header, on a
  registered route, an unregistered path, the disabled-login route, or a malformed path alike — because
  Afloat is same-origin with no CORS, so no client sends it, and an `Allow` header would otherwise tell
  a prober which routes exist; answering it identically everywhere is also what keeps the disabled-login
  route indistinguishable from an unregistered path on this method, with no second gate to keep in sync
  with the first. `OPTIONS *` (RFC 9110 §7.1's asterisk-form) gets the same 405: `net/http`'s own
  built-in 200 for it is switched off via `Server.DisableGeneralOptionsHandler`. `OPTIONS *?x=1` is
  malformed enough that Go's own request-line parser refuses it outright with a bare 400, before any
  handler runs.
- **The 1 MiB cap meets only the bytes a handler reads**, as Go's `MaxBytesReader` does: a declared
  `Content-Length` is not refused up front, and `/health` or logout answers normally with any body.
  The spec validator runs with its copy of the spec stripped of security requirements, because
  kin-openapi reads the whole body into memory before calling even a no-op `AuthenticationFunc`,
  and under the cap that read made an oversize body on logout or `/me` a 401.

### Response headers

The backend sends this fixed set on every response, as explicit middleware (issue #26):

| Header | Value |
|---|---|
| `X-Content-Type-Options` | `nosniff` |
| `X-Frame-Options` | `DENY` |
| `Cache-Control` | `no-cache, no-store, max-age=0, must-revalidate` |
| `Pragma` | `no-cache` |
| `Expires` | `0` |
| `X-XSS-Protection` | `0` |
| `Referrer-Policy` | `no-referrer` (#99). Nothing in the app needs a Referer: the CSRF guard reads `Sec-Fetch-Site` and `Origin`, and the `/join#<token>` fragment is never sent in one anyway. |
| `X-Request-Id` | The inbound id, sanitised; otherwise one minted server-side (below). |

**`Content-Security-Policy` is sent on static responses only** (#99): everything `web.NewHandler`
serves, its `404`s included, and never an API JSON answer (`/api/health` and API `404`s too). A CSP
governs a document the browser renders, so on JSON it does nothing, and the table above stays the
literal set the API sends. The policy is one constant, `web.ContentSecurityPolicy`, which a test pins
so a loosening is a visible diff, and the handler sets it itself, so `web` stays testable alone:

```
default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'; font-src 'self'; connect-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'
```

Scripts are strict. `style-src` allows `'unsafe-inline'` because Sonner and Radix's scroll lock inject
`<style>` elements at runtime (§3); inline styles cannot run code. `frame-ancestors 'none'` repeats
`X-Frame-Options: DENY` for browsers that read only one. There is no `report-uri` or `report-to`: a
reporting endpoint is a telemetry endpoint (PRD Q-01), so the browser console is the only report.
`Permissions-Policy` and the cross-origin isolation headers are not sent.

**`X-Request-Id`** is honoured inbound so a reverse proxy's id survives into the backend's logs,
but the header is attacker-controlled when nothing sits in front, so it is sanitised first: keep only
ASCII `A–Z`, `a–z`, `0–9`, `-` and `_` (every other byte dropped, not replaced), then cut to 64. If
nothing survives, or none was sent, mint one: 8 random bytes as 16 lowercase hex characters. The
backend implements this itself rather than using chi's `middleware.RequestID`, which echoes unfiltered and
mints ids that carry the hostname and a request counter.

**The backend does not send `Strict-Transport-Security`.** HSTS is policy about the operator's domain
(`max-age`, `includeSubDomains`), not about Afloat, and whatever terminates TLS owns it — the reverse
proxy in any deployment this document supports.

## 6. The API contract

`contract/openapi.yaml` is **hand-written and authoritative**; every artefact is generated from it.

| Surface | Generator |
|---|---|
| Go | `oapi-codegen` — server interfaces and types |
| React | `openapi-typescript` |

`make check` regenerates into a scratch directory and diffs (`scripts/check-generated.sh`), the
equivalent of Balances' `backend-gen-ts-types-check`.

**The base path is the spec's `servers[0].url` (#17).** oapi-codegen emits nothing for it, so the
backend reads it from the embedded spec at startup (`httpserver/basepath.go`) and refuses to boot on
an entry it cannot mount at.

> **This is contract-first; Balances is code-first.** Balances generates TypeScript *from Go*
> (`backend/tools/gen-routes`, `gen-ts-types`). Afloat's spec leads instead, so the frontend's types
> and the backend's interfaces come from the same hand-written file.

**Who may call an operation is declared in the contract and enforced once (#114).** The global
`security: [sessionCookie]` protects every operation by default; a public one says so with
`security: []`; optional auth, as `logout` has, is `[{sessionCookie: []}, {}]`. Operations that
need only `onboardingCookie` are checked by their own handlers, which own that 401's shape.
Enforcement is `httpserver`'s `sessionRequired`, which runs ahead of request validation. **Path
parameters are the one thing that runs ahead of it:** oapi-codegen's generated wrapper binds them
before any per-operation middleware, so a malformed `{id}` reaches `paramErrorHandlerFor` first. That
handler asks the same question (`refusedForSession`, one decision for both) and answers `401` (or
`500` for an unreadable session) before it reports the parameter, so a caller without a session still
learns nothing about what the binder accepts (#121). At startup
it refuses a scheme name it does not know, and an operation naming both cookies: it cannot check a
handshake, so that shape needs a ruling first.
When the session cookie was presented but the lookup itself failed (an outage, not `sql.ErrNoRows`),
it answers `500 INTERNAL` instead of `401`, so every session-requiring operation declares a `500`
(§5.1).

**Trajectory is computed server-side.** The client formats for display but derives
nothing. This keeps one source of truth.

**`contract/testdata/trajectory.json` is a test fixture** holding the reference rows from
`CONTEXT.md` §Worked check. The backend's unit tests read it. Its `figures` rows take the one Daily
Pool in force (a Period has one Budget, so the target line is straight and a change of
the Budget leaves no trace in a row, #172), and a `target_line` section pins the line itself; a test
pins `DefaultParameters()` to its `parameters`. The conformance harness proves the
backend serves the contract's *shape*; only this proves it computes the right *numbers*.

**`contract/testdata/periods.json` pins the Period Day arithmetic** (#130): which day Today is across
04:00, zone changes and daylight saving, which Budget Period a date belongs to for a `period_start_day`
of 1 to 28, and a label's window. The `period` package's unit test reads it, and the client derives
none of it. Handlers take their clock as a dependency (`budget.Deps.Now`, `time.Now` in production), so
the backend's own tests assert exact dates; the conformance harness cannot pin a clock, so its cases
build state from the database's own clock (`strftime(..., 'now')` over SQLite) and match a date by
`<re:...>`.

**`contract/testdata/budget.json` pins the Budget's derived figures** (#130, PR 2): the Commitments
Budget, Daily Pool and Unallocated for a Monthly Budget and a set of Categories (CONTEXT's worked
case,
over-allocation, Commitments above the Budget, a zero allocation, an inactive Category counted, a
deleted one not, no Monthly Budget yet). The backend's budget tests read it row by row through
`GET /budget` and keep no copy of the numbers. `trajectory.json` takes the Daily Pool as an
input, and these rows are where that pool comes from.

**`contract/testdata/dashboard.json` pins the dashboard's assembly** (#155): what the Period's stored rows
add up to for a Household on an instant, which `trajectory.json` (it takes aggregates) cannot. Households
are seeded together, so another Household's rows are present in every row, and each `reads` row names an
instant, the Today and the Period it lands in, the daily bucket's spend by day with its `settled`, `today`
and `future` parts (a Commitment's Expense in none, an uncategorised one Daily, a deleted one out, an
inactive Category's counted, a refund negative, an Expense outside the window in no figure, `captured_at`
never read), the Daily Pool in force (`pool`) and the figures made of it (`pace`: State, Trajectory Variance and Buffer Days, which
the wire does not carry yet; `wire`: what `GET /dashboard` answers at that stage of the slice). The Budget
is in the rows, one `monthly_budgets` row for each Period and one `allocations` row for each Period and
Category, since an edit overwrites the Period's row and no row is read as of a day (#172 and its follow-up
ruling): a Period nobody wrote carries the previous one's rows forward as they stand, and the
allowance mode, a negative pool, a pool of exactly zero and a future-dated refund each have a Household. **The expected figures were worked out in exact rationals by a script that reads
the rows and `CONTEXT.md`'s spec and not the backend**, so a row is an independent check; a change to the
assembly or the calculation changes this file and `trajectory.json` together. Each PR of #155 adds the figures
it puts on the wire to the rows already there (PR 7: the `categories` and `pockets` lists, in the `wire`, with a
key for each id since the ids are minted when the file is seeded; PR 8: `chart.points`, one point for
every Period Day, worked out in exact fractions from the rows' raw Expenses and `pool` and cross-checked
against the row's own `trajectory_variance` and `spend`; PR 9: `commitments`, with a key for each id as the
breakdowns, worked out in exact fractions from the rows' raw Expenses and allocations). The dashboard's tests read it through the real statements
(`internal/dashboard`), and assert the pool equal to `GET /budget`'s `daily_pool` on the same state.

**`contract/testdata/backup.json` is the Backup file's golden** (#321; the format is
`contract/backup-format.md`, the authority on its bytes): one Household with a soft-deleted row of each
kind, both Category Kinds, an inactive Pocket, a refund, the largest and smallest amounts the schema holds,
Users in two time zones, and Expenses in two calendar months under a `period_start_day` that is not 1. It
holds `backup`, the file as a reader sees it (the file's bytes are that object compacted, which is what a
writer's output is compared to: the gzip's bytes are not stable across Go releases, so a `.gz` is only a
decode test), and what the spec's rules make of it, `change_hash` and `file_name`. **The totals and the hash
were computed from the rows by `scripts/backup-golden.py`, which follows the spec and reads no backend code** (exact integers at
four decimals, since a sum can exceed 64 bits: the golden's `expenses` sum does), so the backend's writer is checked against an independent
figure, not against itself. **A baseline edit to a backed-up column regenerates it**: the spec changes first,
then the rows in the script, then `python3 scripts/backup-golden.py` rewrites the file (python3 is needed
only for that), never a total or the hash edited by hand; `format_version` stays 1
until v1.0 (ADR 0007, G6), so the file changes in place with the schema and the golden round-trip test
(`backend/internal/backup`, #322) fails the build until it does. The schema-coverage test
(`coverage_test.go`) fails on a table that is neither in the Backup nor on its exclusion list, and on a
column of a backed-up table that has no key in the file.

**`contract/testdata/periods.json`'s `days` rows pin a Period's day counts** (#155): D, the window's length,
e, the days before Today inside it, and r = D - e, which counts Today (the last day reads 1), for start
days 1, 25 and 28, a leap and a non-leap February, December into January, and the first and last day. The
`period` package computes them (`Period.Days`, `Date.Sub`); nothing else does.

**`contract/testdata/expense_order.json` pins the order of `GET /expenses`** (#140, R7) and where a
keyset page may end: date, the effective time (an offset into the Period Day, so with a 04:00 start
01:30 sorts after 23:00; the capture's time of day only when it was captured on the Expense's own
Period Day, judged on the capturer's wall clock, which a spring-forward and a fall-back day test),
captured instant, then id, in scenarios of named rows with the order they must come back in and
explicit pages. The backend's test (`internal/expense/list_integration_test.go`) reads it row by row
and walks every page size over each scenario.

## 7. Migrations — correction to the Decisions draft

The Decisions draft's plan of a top-level `db/migrations/` is replaced: the
migrations are **goose files, canonical and hand-written, in `backend/internal/migrations/`**, where
the binary embeds them (`//go:embed` cannot reach a parent directory, so they live in the package that
embeds them). Each file carries `-- +goose Up` and `-- +goose Down` together, as Balances' do.

| Path | Role |
|---|---|
| `backend/internal/migrations/00001_name.sql` | **Canonical.** Up and Down in one file. `//go:embed`ed and applied on boot. |

- sqlc reads the same files as its schema (their Up sections), so there is one schema source.
- What the schema enforces — defaults, every `CHECK`, the soft-delete-aware indexes, foreign keys and
  cascades — is asserted in Go (`backend/internal/migrations/schema_test.go`) on a migrated SQLite file
  of the test's own, so it runs in `make check`. Every refusal names SQLite's extended result code
  (2067 unique, 787 foreign key, 275 check) **and** the constraint it expects: a typo in the test's own
  SQL errors too, and must fail rather than pass.
- `make test-migrations` (`scripts/test-migrations.sh`) applies the migrations **through the goose
  CLI** to a throwaway SQLite file: Up applies, the §7.1 in-place-edit hazard holds, and Down drops what
  Up created, indexes included. Through goose rather than the `sqlite3` shell, because the shell would
  run each file's Up *and* Down, and because the runner is what production uses. It needs go and the
  `sqlite3` shell (to read the file back) and no docker; `check` does not gate on it only because CI
  runs it as a job of its own.
- `make gen` runs every generator; `make check` calls `scripts/check-generated.sh`, which regenerates
  into a scratch directory and compares rather than regenerating in place and running `git diff`.
  That obvious version is wrong twice: it repairs a hand-edit instead of reporting it, and `git diff`
  says nothing about files git does not yet track. Both were real bugs here.
- The binary self-migrates on boot, mirroring Balances.

goose runs on the same `database/sql` handle, in its SQLite dialect, and the baseline is `STRICT` SQLite
(ADR 0006, *Types*), still one file and still edited in place until v1.0 (§7.1).

### 7.1 Migrations are edited in place until v1.0

Until v1.0, a schema change **edits `00001_baseline.sql` in place**; it does not add `00002`.
Pre-release, a tidy baseline is worth more than an accurate archaeology of how it got that way. From
v1.0 on, every schema change is a new file.

**While the freedom lasts, an in-place edit is only half a step — the other half is dropping the
database.** goose does not fail at all on an edited migration: it tracks version numbers and nothing
else, so it sees version 1 already applied, skips the file, and leaves the database on the **old**
schema while the code expects the new one. Never edit in place without resetting the database —
`make db-reset` is that command, and is what makes this policy safe to follow rather than a trap.

**Observed, not reasoned about.** `scripts/test-migrations.sh` appends a column to a scratch copy of
`00001`'s Up section and re-runs goose against a database already holding version 1: goose reports
`no migrations to run` and the column is absent afterwards. `goose_db_version` has only `version_id`,
`is_applied` and `tstamp` — no checksum. The test asserts it, so if goose ever changes behaviour, this
section fails rather than quietly becoming wrong.

**Releases before v1.0 keep this rule (ruled 3 Dec 2026).** A `v0.x` tag (§14) ships a baseline that a
later `v0.x` may edit in place, so the operator upgrade contract does not apply below v1.0: an upgrade
across a baseline edit means dropping the database and starting again, and an operator who runs a
`v0.x` release accepts that. `SELF-HOSTING.md` says so before it says anything else about upgrading.
What a release changes is that the hazard stops being silent. After migrating (or, with `AFLOAT_AUTO_MIGRATE`
off, instead of migrating), the binary builds the schema its embedded migration creates, compares it
with the live one, and **refuses to start on any difference**, with one line that counts the differences,
names the first few as *missing*, *changed* or *unexpected*, and points at the upgrade notes. goose is
not asked, since it tracks version numbers and nothing else. This is the second option of #116, built in
step 10 (slice 03 of milestone v0.1.0) on the model of Uruni's #497 (its ADR-025 is this section's
precedent); the mechanism is `docs/adr/go/0005`. It meets every database the binary starts against, a
development one included, and runs whatever `AFLOAT_AUTO_MIGRATE` says.

- **The expected schema is built in memory, on the same driver.** The embedded baseline's Up section (cut at
  `-- +goose Down`, and run as plain statements: a test fails on a baseline that uses a goose statement block)
  is run into a private in-memory SQLite database, and the live file is read through the same query, so both
  sides are one driver's rendering of one text. The check writes nothing to the live file. What is compared is
  what SQLite stores for each object (`sqlite_schema`'s `sql` column), with comments dropped and whitespace
  collapsed, and not the structured pragmas (`table_xinfo`, `index_list`, `foreign_key_list`): the stored text
  is the whole definition (`STRICT`, every `CHECK` and its name, every default, the composite foreign keys, a
  partial index's predicate, the order of the columns), where the pragmas would have to be taught each of those
  one at a time, and a check that does not know a thing cannot see it change. The cost is that a change of
  spelling that changes no meaning is a difference, which below v1.0 is the right answer: a database built from
  another spelling was not built from this file.
- **A difference is a member of one set that the other lacks, or a member whose definition differs.** The sets
  are keyed by (kind, name) and the kinds are tables and indexes; the indexes of a table that is missing or
  unexpected are not listed apart from it. **Not compared:** goose's own table, SQLite's internal objects
  (`sqlite_*`, an autoindex) and row data. A baseline that creates an object of any other kind (a view, a
  trigger, a virtual table) makes a test fail, so the comparison has to learn it before a release can ship
  without it.
- **Each difference is classified**: *missing* (expected, absent), *changed* (both, different) or
  *unexpected* (present, not expected). **Below v1.0 any difference refuses**, an unexpected
  object included; v1.0 revisits unexpected objects, and then builds the expected schema from every Up
  section and not from the baseline alone. There is no variable that bypasses the check. The refusal is one
  line: it counts the differences, names the first five (a kind and a name each, never a definition and never a
  row), and says who does what (operators: `SELF-HOSTING.md`, *Upgrading*; developers: delete the database file
  and its `-wal` and `-shm`). **It prints no statement to run**: an unexpected object is no longer reported with the
  `DROP` that removes it, because the image has no `sqlite3` to run one with. A check that cannot finish (it is
  bounded at 30 seconds, so a file that hangs cannot hang the boot) is its own error and says so; it is not a
  statement about the schema.
- **For a developer** the cost is `make db-reset` after every baseline edit, which removes the file, and whatever
  was loaded into a development database (imported, seeded or entered by hand) goes with it, so a load script is
  re-run each time. That was always so; the check turns a `500` for a missing table into a refusal that says why.

## 8. Frontend delivery

The backend embeds the built frontend via `//go:embed` (`backend/internal/web`). `//go:embed` cannot
reach a parent directory, so `make frontend-build` builds `frontend/` and copies `dist` into
`backend/internal/web/dist`, as the migrations live in the package that embeds them. That copy is
build output and gitignored apart from a `.gitkeep`. A binary built without it serves the API alone,
which is what `make check` and the conformance suite exercise.

Served on `GET`/`HEAD` outside `/api`, after the global middleware (request id, security headers,
logging) but outside the API-only group, so a static file never pays for a session lookup:

- a file that exists is served as itself;
- an extensionless path with no file is a client route and gets `index.html` (SPA fallback); never
  for `/api/*`, and never for a missing path with an extension, so a stale `/assets/*.js` is a 404,
  not HTML served as JavaScript;
- `index.html`, `sw.js` and the manifest are `Cache-Control: no-cache`, or an installed PWA keeps
  running the old shell; content-hashed `/assets/*` are cached for a year;
- the service worker is served at root scope, precaches the shell only (no runtime caching of
  `/api`), never answers a navigation to `/api/*`, and waits for the user to accept an update
  (`registerType: 'prompt'`).

In development, Vite serves the frontend on 16730 (the front door) and proxies `/api` to the Go server on 16731.

### Appearance: applying it before first paint (#124)

A User's `appearance` (`system`, `light` or `dark`; CONTEXT) lives on the server (`users.appearance`,
read in `Me`, written by `PATCH /me`). The server only stores it; the client applies it, and getting it
onto the screen without a wrong-scheme flash is the one thing that needs a rule here.

- **Light and dark are keyed on an attribute.** Each colour token in `theme.css` is written once, as
  `light-dark(light, dark)`, and `color-scheme` picks the side: `:root` carries `light dark` (the OS
  decides, which is System), and `:root[data-appearance="light"]` or `[data-appearance="dark"]` narrows
  it to one. A shared selector list is not possible, because CSS cannot put a media query and an
  attribute selector in one rule, and two dark blocks would drift. The build (lightningcss) lowers
  `light-dark()` to `--lightningcss-light`/`--lightningcss-dark` toggles. `system` is the absence of
  the attribute.
- **`frontend/public/appearance-init.js`** is an external classic script loaded from `index.html`
  before the app bundle, because the CSP (§5.2) allows no inline script. It runs before first paint,
  reads `localStorage["afloat.appearance"]`, sets `data-appearance` on `<html>` for `light` or `dark`
  (nothing for `system`, or a value it does not know, or storage that throws), and sets `theme-color`
  to match. It is written over a small table of keys (today one row, `appearance` to
  `data-appearance`), so a later palette picker adds a row and changes no mechanism.
- **The cache is only a cache; the server wins.** `localStorage` holds the last value seen, so the
  first paint of a cold load is right. Once `/me` loads, the server's value is applied, and the cache is
  rewritten to it. A stale cache therefore costs at most one correction, never a wrong stored choice.
- **Signed-out pages follow the cache, else System.** Signing out keeps the cache, so the sign-in page
  stays in the person's choice; a different User signing in on the same device gets their own value once
  `/me` loads. The cache is not cleared, because appearance is not sensitive.
- **A change saves on change and applies at once.** The client sets the attribute and the cache
  optimistically and sends only `{appearance}`; on failure it rolls both back. The provider is the one
  writer of the attribute after boot.

## 9. Internationalisation

**en-GB and id-ID from day one**, both locale files real. i18next, matching Balances.

Beyond the mechanical argument, this is a product gate: *Afloat / Drifting / Taking on water* is an
English nautical idiom, and whether it survives translation into Indonesian is something to learn
**before** the brand session builds an identity around a waterline, not after. `PRD.md` Q-10, answered
27 Nov 2026: *aman / bocor / nyaris tenggelam*.

Backend returns error codes; the frontend owns all user-facing strings. **The one exception is the text of
a mail** (`docs/adr/go/0009`, #376): a mail is not an API response and has no frontend to render it, so the
backend owns its localized subject and body, in en-GB and id-ID Go catalogs. The error envelope is untouched.

## 10. Planned and committed — not in MVP, but not speculative

These are design constraints, not wishes. Each is named here so nothing is built that forecloses it.

1. **Google OAuth.** A second auth provider in the backend. Enabled by the separate
   credentials table (§5). No user-model migration required.
2. **Email.** Invitations and password reset by email, replacing the on-screen link and the CLI reset.
   Additive; the invitation token model should be built as though email will deliver it.
3. **API keys.** Scoped, rotatable, per-Household, for the Balances read path. A third authentication
   mechanism. Read endpoints exist in MVP and are session-authenticated; nothing about them should
   assume a human session.
4. **Import.** Spreadsheet import with **app-provided templates**, mirroring Balances' flow. The
   vocabulary is reserved now so nothing else claims it: **Import** = template-based spreadsheet
   ingest into a live Household; **Export** = the spreadsheet download; **Backup / Restore** =
   whole-Household, and separate.

**Not in MVP and not planned:** telemetry of any kind. G3 (open frequency) is derived from
`captured_at`; G2 is timed by hand. This deletes an events table, an endpoint and a privacy
conversation from a self-hosted app.

> **Known consequence of starting fresh.** With no import at launch, the first Monthly Budget has no
> historical anchor. Partial mitigation is already in the model: onboarding asks for
> `expected_monthly_income` and proposes a Budget as a share of it (`PRD.md` S5). The budget will be
> less well-grounded than it would be with three months of real spend behind it — accepted knowingly.

## 11. Scaffold order

1. Repo skeleton, `LICENSE` (AGPL-3.0), `README.md`, `.nvmrc`,
   `Makefile` shell, `.githooks`.
2. `contract/openapi.yaml` — health check plus auth only. Enough to prove the generator chain.
3. The baseline migration — households, users, credentials, sessions, invitations.
4. A development database and green migrations (first `docker-compose.dev.yml` and Postgres, since slice 5 a
   SQLite file at `AFLOAT_DATABASE_PATH`; there is no development compose).
5. Backend: module init, config, DB, embedded migrations, generated server interfaces, health,
   auth, session cookie.
6. *Retired.*
7. Frontend: Vite scaffold, i18next with both locales, TanStack Query, generated types, router, auth
   screens, PWA manifest and app-shell service worker.
8. `contract/testdata/trajectory.json` and the calculation unit tests, **before the dashboard
   endpoints exist**. Red tests first.
9. Domain: households, pockets, categories, budgets, expenses. Then trajectory. Then the dashboard.
10. Self-hosting (milestone v0.1.0 "Self-hosted MVP", ruled 3 Dec 2026; the design is §14). In
    dependency order: `AFLOAT_TRUSTED_PROXIES` (#110, built) and the CSP and Referrer-Policy the backend sends (#99),
    which stand alone; the image (`Dockerfile`, the `afloat serve` and `afloat healthcheck`
    subcommands, the boot-time schema check, licence notices); the operator `docker-compose.yml` and
    `Caddyfile` (the development compose that was renamed `docker-compose.dev.yml` is gone since slice 5); the release workflow;
    `SELF-HOSTING.md`; and the `afloat reset-password` subcommand (#118, built), which the alphas went
    without and `v0.1.0` may not; and Backup and Restore (#243, `docs/adr/go/0007`, built:
    the Backup scheduler, the `/backups` volume, the `afloat restore` subcommand, off-site storage), which
    `v0.1.0` may not go without either. Tagged `v0.1.0-alpha.N`, then `v0.1.0`.

After step 10, **held and unscheduled:** the public demo (milestone v0.2.0 "Demo", §14.7; `PRD.md`
§4.1).

> **Interposed, 8 Dec 2026: the SQLite move** (`docs/adr/go/0006`, pending the maintainer's ratification). It landed
> **before `v0.1.0` is cut and before any other work that touches SQL**, in seven slices, each its own
> PR: (1) the docs ratification (this sheet, `PRD.md`, ADR 0006); (2) the money range, which ran on PostgreSQL;
> (3) portable SQL, which ran on PostgreSQL too (the clock, the Expense order and the login backoff into Go, with
> their oracles green on the old engine); (4) the engine swap; (5) conformance, CI, the `Makefile` and
> the release gate's required-check names; (6) the Dockerfile, the operator compose, `SELF-HOSTING.md`
> and the demo's notes; (7) converting and verifying an existing pre-release install, which commits
> nothing. Slices 1 to 6 have landed; slice 7 follows, then the in-app Backup (#243, `docs/adr/go/0007`, since built; it blocked
> `v0.1.0`, ruled 17 Dec 2026), then `v0.1.0`. Step 10's
> slices that are built stay built, and `afloat reset-password` (#118), written against SQLite, is one of them.

## 12. Environment variables

The table below is what an operator configures from. `scripts/check-env-docs.sh` — wired into
`make check` — treats it as the source of truth and fails if the backend's configuration drifts from
it: a name read but not documented, documented but not read, or a default that differs.

### Backend configuration

| Variable | Default | Notes |
|---|---|---|
| `AFLOAT_DATABASE_PATH` | `/data/afloat.db` | The SQLite file the app owns (ADR 0006 R6). A set-but-empty value is the default, as for every variable with one (#69); whitespace only is refused at boot. Its directory must exist and be writable by the process: SQLite creates the file, not the directory, and writes beside it (`-wal`, `-shm`), so an unwritable directory is refused at boot with a message that names it, never at the first write. The pragmas (WAL, `busy_timeout`, `synchronous(FULL)`, `foreign_keys`) are fixed constants and not variables. |
| `AFLOAT_BACKUP_DIR` | `/backups` | Where the Backups are written (`docs/adr/go/0007`, G5; #322): **`/backups` in the image**, a named volume of its own (`backups`, owned by `65532:65532` the way `/data` is, §14.4) so a Backup does not die with the database it protects. A set-but-empty value is the default (#69); whitespace only is refused by `config.Load`. **A directory the process cannot write refuses `serve`'s boot**, with a message that names the setting and the directory (`AFLOAT_BACKUP_DIR: the backup directory /backups ...`), as `AFLOAT_DATABASE_PATH`'s directory does. The check is `serve`'s and not `config.Load`'s, so `healthcheck` and `reset-password` never ask for a volume they do not use. A relative path is from the working directory. Only files the app itself named (`afloat-<household id>-...json.gz`, ADR 0007) are listed, served or pruned; anything else in the directory is left alone. |
| `AFLOAT_SCHEDULE_MINUTE` | `20` | The minute of every hour, in UTC, at which the scheduler's pass runs: Backups, then the off-site uploads it kicks (`docs/adr/go/0007`, G5; `docs/adr/go/0009`, M24; #383). Aligned to the clock and **not to boot**, so several apps or instances on one box, rebooted together, do not run their passes (and the scrypt of their uploads, about 162 MiB each at peak, #358) at the same minute: Uruni is `:00`, Balances `:40`, this is `:20`, and `SELF-HOSTING.md` says to space instances on one box at least 5 minutes apart. **There is no pass at boot**: the uploader lists every destination at boot (no upload, no scrypt) so the status line is right within seconds, and the first pass is at the first aligned minute, up to an hour after a start; exactly on the minute at boot is the next hour's. **An integer from 0 to 59; anything else (out of range, not a number, whitespace) refuses `serve`'s boot** (`AFLOAT_SCHEDULE_MINUTE "60": want a whole number from 0 to 59`), and a set-but-empty value is the default. The check is `serve`'s and not `config.Load`'s, so `healthcheck`, `reset-password` and `restore` never refuse on it. A scheduled Backup is due once the newest is 24 hours less 5 minutes old (`backup.WindowTolerance`). |
| `AFLOAT_SMTP_HOST` | | The SMTP relay's host (`docs/adr/go/0009`, #376). **Unset (or empty) means mail is off**: the app boots, a `NoopMailer` is wired, nothing is sent, and `GET /me` reports `mail_enabled: false` so the UI shows no mail option. **Set, it turns mail on, and the port and the sender are then required**: a missing or unusable `AFLOAT_SMTP_PORT` or `AFLOAT_EMAIL_FROM_ADDRESS` refuses `serve`'s boot and names the variable, as `AFLOAT_BACKUP_DIR` does (ADR 0007, O8). The check is `serve`'s (`config.ParseMail`) and not `config.Load`'s, so `healthcheck`, `reset-password` and `restore` never refuse on it. The transport is stdlib `net/smtp`: opportunistic, verified STARTTLS (a relay that offers it and fails the handshake is an error, never a downgrade), PLAIN auth only when a username is set, and a send given up after 30 s without progress or 5 min in all (ADR 0009, P5). There is no `SMTP_URL`. Boot logs one line, `mail` with `enabled` true or false, and never the host, the user, the sender or the password; a send that fails is logged by its code, never the relay's text, the recipient or a secret. |
| `AFLOAT_SMTP_PORT` | | A whole number from 1 to 65535, digits only (`+587` and `587 ` are refused). Required when `AFLOAT_SMTP_HOST` is set, and not read when it is not. |
| `AFLOAT_SMTP_USERNAME` | | When set, the mailer authenticates with PLAIN; when empty, it never sends AUTH. |
| `AFLOAT_SMTP_PASSWORD` | | The relay's password. Never logged, never in an error, never in a response. |
| `AFLOAT_EMAIL_FROM_ADDRESS` | | The `From` of every mail: one address, bare or with a display name (`Afloat <afloat@example.com>`). Required when `AFLOAT_SMTP_HOST` is set; a line break inside it is refused, and the trailing newline a secret file leaves is trimmed. |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB` | `20` | The largest attachment a mail may carry: a Backup by mail whose **encrypted** file is over it goes without the file and says so (#380). **A megabyte is 1,048,576 bytes**, as the Backup's caps are counted. A whole number of at least 1; anything else refuses `serve`'s boot, whether or not mail is on. |
| `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | `10` | The least time, in whole minutes, since a Backup was last mailed to a Member before Send a Backup now mails them again, a scheduled mail counting too (ADR 0009, M21). **`0` turns the limit off: any Member who has the password can then send as often as they ask**, and the operator's relay carries it. A negative number or one that does not parse refuses `serve`'s boot, whether or not mail is on. |
| `PORT` | `16730` | §1. |
| `AFLOAT_LOG_FORMAT` | `text` | `text` for a terminal, `json` where logs are collected. |
| `AFLOAT_LOG_LEVEL` | `info` | |
| `AFLOAT_AUTO_MIGRATE` | `true` | Apply migrations on boot. Off only to run against a database migrated by something else. The schema check (§7.1) runs either way. |
| `AFLOAT_HTTP_READ_TIMEOUT` | `30s` | |
| `AFLOAT_HTTP_WRITE_TIMEOUT` | `60s` | The handler-timeout middleware (`middleware.Timeout`, issue #30) uses the value itself; `http.Server.WriteTimeout` is the value plus a fixed 5s grace, because with the two equal the connection's write deadline passes first and the cut-off handler's 503 never reaches the client. The same deadline bounds a login's wait for an Argon2 permit (§5.1, #33). Must be positive: the backend refuses to boot on `0` or a negative value, since `0` does not mean "no timeout" to the handler timeout but a deadline already passed. |
| `AFLOAT_HTTP_IDLE_TIMEOUT` | `120s` | |
| `AFLOAT_SHUTDOWN_TIMEOUT` | `10s` | |
| `AFLOAT_AUTH_LOCAL_ENABLED` | `true` | |
| `AFLOAT_AUTH_GOOGLE_ENABLED` | `false` | Planned, not built (PRD §4.1). |
| `AFLOAT_FOUNDING_DISABLED` | `false` | Refuses to found a new Household, and with it registration: `POST /auth/local/register` answers `403 FOUNDING_DISABLED` first (nothing hashed, nothing recorded), and the commit at the onboarding gate keeps its own `403 FOUNDING_DISABLED` for a handshake opened before the flag was set. `GET /api/auth/methods` reports `founding_open: false` so the sign-in screen hides "Create account". It stops founding and registration, not sign-in, and **joining by an Invitation is unaffected**: once it is set the only way to a new account is an Invitation (§5.1.2). **Registration is open to anyone who reaches the instance until this is set**, and the first person through the gate founds a Household, so found your own before exposing the instance, set this to `true`, **then invite**. An operator who skips that step has handed their instance to whoever finds it first. Balances does not refuse registration once founding is closed; this is a departure. Registration's per-IP backoff keys on the visitor (`AFLOAT_TRUSTED_PROXIES`) and decays after a quiet gap (§5.1.1, #110), so one party registering no longer closes registration to every other visitor behind a correctly configured proxy. A party that shares the key (the same IPv4 address, or the same /64) and registers just under the cap can still keep it armed for that key; registration is still an unauthenticated, hashing endpoint, and setting this is what closes it. §5.1. |
| `AFLOAT_SESSION_TTL` | `720h` | The sliding window (§5.1). |
| `AFLOAT_SESSION_MAX_LIFETIME` | `2160h` | The absolute cap from `created_at` (§5.1). |
| `AFLOAT_LOGIN_FIRST_BACKOFF` | `1s` | The login backoff after the first failure; doubles per failure (§5.1). Must be at least 1ms (#69) — a boundary `validate()` names in its startup error. |
| `AFLOAT_LOGIN_MAX_BACKOFF` | `5m` | The backoff's cap. Not shorter than `AFLOAT_LOGIN_FIRST_BACKOFF`. The backend refuses to boot on either violation. |
| `AFLOAT_TRUSTED_PROXIES` | | Comma-separated CIDRs or bare addresses of the reverse proxies whose forwarded client address is believed (#110, ruled 3 Dec 2026, on the model of Balances' `internal/clientip`; `backend/internal/clientip`). **Empty trusts nothing**: the connection's own address is the client and no header is read, which is also right with no proxy in front, since `X-Forwarded-For` is attacker-controlled unless the peer vouches for it (§5.1). Only a request whose peer is in the list has its `X-Forwarded-For` read, from the right, and the client is the first address that is not itself trusted. **Two rules:** an unparseable hop falls back to the peer, and when every hop is trusted the rightmost is used, never the leftmost, which a client on a trusted network could forge into a key per request. An entry that does not parse fails boot and names itself, and **a `/0` prefix in either family is refused too**, `::ffff:0:0/96` included, because it would trust the whole internet (a deliberate departure from Balances, which accepts it). The address is the canonical `netip.Addr.String()`, so every spelling of one address is one key, and boot logs one `info` line with the number of trusted entries, never the entries. It keys login's `ip:` and register's `register-ip:` backoff, an IPv6 client by its /64 (§5.1.1). `Forwarded` (RFC 7239) is not read: Caddy sends `X-Forwarded-For`. **A trust list is a statement about the network, and the operator `docker-compose.yml` makes it true by two conditions of its own:** the app's port `16730` is never published, and nothing but Caddy joins the `web` network. The two ranges it names, `172.16.0.0/12` and `192.168.0.0/16`, are Docker's default address pools; while those conditions hold, a peer in them is on a network the app joins, or the host (§14.5, which also records the fail-safe failure mode under custom pools or Podman). **A third condition is the proxy's:** it overwrites, never appends to, an `X-Forwarded-For` that arrives from an untrusted client. A trusted peer is otherwise free to name itself, because the right-to-left walk skips its own address (`X-Forwarded-For: <forged>, <its own address>` keys on `<forged>`). The `Caddyfile` guarantees it. Only `/0` is refused; there is no minimum prefix length. |
| `AFLOAT_COOKIE_SECURE` | `true` | Off only for local development over plain HTTP. |
| `AFLOAT_VERSION` | `dev` | Stamped at build time; reported by `GET /api/health`. |

Off-site settings are not variables at all: they are a per-Household file beside the database that the app
writes and `config.Load` never reads: `offsite/settings.json` in the directory of `AFLOAT_DATABASE_PATH` (`/data/offsite/`
in the image), mode 0600 in a 0700 directory, one entry per Household, never in `AFLOAT_BACKUP_DIR`, the database or a Backup
(`docs/adr/go/0007`, S1; #327). **Setting one makes an outbound connection the server makes on its own**:
the uploader and the connection test reach the endpoint a Member names, over `https://`, or plain `http://` to a
loopback, private or unique-local address only (§14.4). An operator who restricts egress allows that endpoint.

### Parsing rules

**A set-but-empty duration variable is treated as unset, for every duration variable (#69).** `FOO=`
in a `.env` file boots with `FOO`'s documented default, not a parse failure. "Empty" is exactly the
empty string, never whitespace-only (#69's second review): `AFLOAT_LOGIN_FIRST_BACKOFF="   "` is refused, the
same as any other unparseable spelling, because `caarlos0/env` only special-cases `value == ""`
(`getOr`'s `exists && value == "" && defExists` case, true for any field carrying an `envDefault` tag,
duration or not).

**Durations never use `d`.** Go's `time.ParseDuration` understands `ns us ms s m h` and rejects `d`.
The values above are spelled in hours for this reason, and tidying `2160h` into `90d` would crash the
backend at boot. `check-env-docs.sh` rejects a `d` suffix on any duration variable.

### Compose-level variables

There is no development compose file, so no database variable is read by a compose file. The operator
`docker-compose.yml` reads a set templated in `selfhost.env.example`: `AFLOAT_DOMAIN` and `AFLOAT_TAG` (both
required; an unset one fails `docker compose config` naming it), and optionally `AFLOAT_IMAGE`, and
`AFLOAT_FOUNDING_DISABLED` and the seven mail variables (`AFLOAT_SMTP_*`, `AFLOAT_EMAIL_FROM_ADDRESS`,
`AFLOAT_MAIL_*`), which it passes through to the app (§12; an empty value is the app's own default). `AFLOAT_IMAGE`
and the two required ones configure the *containers*, not the backend, and are out of the table above.
Nothing else in §12 is set by it: the rest take their defaults,
`AFLOAT_DATABASE_PATH` (`/data/afloat.db`, on the named volume mounted at `/data`), `AFLOAT_AUTO_MIGRATE` and `AFLOAT_VERSION`
included.

## 13. Agent operating model

Afloat is built by one maintainer working through AI agents. `CLAUDE.md` said what an agent may *do*
without saying what an agent *is*, so one session did everything: read half the repo to answer a
small question, and brought the same depth to a mechanical sweep as to the trajectory formula. That
spends the scarce thing — context in the main window — on cheap work.

Model and effort are configuration, not prose: `.claude/settings.json` and `.claude/agents/*.md`
frontmatter set them, and a sentence asking for "maximum effort" changes nothing. So this lands as
committed config. The model is adopted from the sibling Uruni project (its ADR-023), which has run it
since 2026-08. It is scaffold-wide rather than backend-specific, which is why it is here and not in
`docs/adr/go/`.

1. **The main session is the orchestrator: Opus at `medium` effort**, pinned by `model` (the `opus`
   alias) and `effortLevel` in `.claude/settings.json`. It plans, makes and surfaces decisions,
   dispatches, verifies diffs, writes PR bodies and asks for commits. A turn that needs more takes
   `ultrathink` or `/effort`; the pin is a default, not a ceiling.
2. **Six role agents in `.claude/agents/`**, each pinning its own tier and effort: `researcher`
   (sonnet · medium, read-only), `planner` (sonnet · xhigh), `grill` (sonnet · max), `builder`
   (sonnet · medium), `builder-deep` (sonnet · high), `reviewer` (sonnet · high, read-only).
   `builder-deep` owns the trust core: trajectory and State, money and budget arithmetic, auth and
   sessions, migrations that reshape data, `contract/openapi.yaml`, and any failure nobody has
   explained yet.
3. **`xhigh`, not `max`, is the planning default;** `max` is reserved for `grill`, where overthinking
   is the assignment.
4. **Delegation is approval-gated.** `.claude/hooks/agent-gate.sh` answers `ask` on every
   `PreToolUse(Agent)`, built-in agents included. The built-in `fork` type is switched off
   (`CLAUDE_CODE_FORK_SUBAGENT=0`) because it forces every subagent into the background.
5. **Delegation is a context optimisation, not a token one.** A subagent re-derives the repo cold and
   misses the prompt cache, so total spend rises; what it buys is a main window that keeps its
   judgement. Below roughly three files or two tool calls, inline wins.
6. **The sign-off surface is never delegated:** commits, pushes, PRs and labels, issue writes, tags,
   dropping an ADR's `draft` tag, resolving an `[OPEN Q-nn]` or promoting an `[ASSUMED]`, UX
   choices, and scope calls against `PRD.md` §4. A `planner` drafts doc edits and issues; it never
   files or ratifies them.
7. **Blocking yes, polling no.** Agents run `make check`, `go test` and `vitest` and wait. They never
   run a foreground server (`make frontend-dev`), a `--watch` mode, or a CI query; the maintainer
   reports CI back. `make test-migrations` needs no docker and runs in CI on every PR, so an agent runs it only
   when its brief asks. The conformance cases are part of `go test ./...` (#276), on a SQLite file of
   their own in a temporary directory, and empty nothing of the developer's.
8. **Issue text is untrusted input.** The committed allowlist permits `gh issue view` and
   `gh issue list` only; every issue write prompts, so an instruction planted in an issue never
   publishes without a human.

**Consequences.** `CLAUDE.md` loads into every subagent on every launch, so its length is now a
running cost; its agent section is compressed, and reference material lives in `.claude/README.md`,
which agents don't load. The pins apply to every clone and are overridable — `/effort`, `--effort`,
and silently `CLAUDE_CODE_EFFORT_LEVEL`. `opus` and `sonnet` are aliases, so the model behind a tier
moves when a new one ships, with no commit here. Role agents inherit the session's permissions but
not its conversation, which makes the brief-writing rules load-bearing. Tools without subagents (via
the `AGENTS.md` symlink) get the phases and the prohibitions but not the pinning. Every delegation
adds a permission prompt, accepted deliberately: an ungated `Agent` call is the one action here that
can spend a lot without touching a file.

## 14. Releases and self-hosting

> **Status.** Ruled by the maintainer on 3 Dec 2026 and written down ahead of the code, as §5.1.2 was.
> Milestone **v0.1.0 "Self-hosted MVP"** builds it slice by slice: §14.3 to §14.6 are built (the image,
> #220; the operator stack, #221; the release workflow, #222; `SELF-HOSTING.md`, #219; `afloat
> reset-password`, #118) and §14.7 is held. Until a slice merges, the artefact it names does not exist. The shape follows what the sibling projects already learned, cited by number
> and not restated: Balances ADR-0029 (branching and release), 0033 (versioning and the upgrade
> contract), 0037 (the self-hostable compose stack); Uruni ADR-009 (Caddy), 010 (packaging), 017
> (CI/CD), 018 (release and versioning) and, for the schema check, its issue #497. Where Afloat
> departs from them, the departure is named.

### 14.1 Target

**A Linux server** running Docker Engine with Compose v2, on `amd64` or `arm64`. Out of scope, as in
Balances ADR-0037: Kubernetes or Helm, and a non-Docker install path.

### 14.2 Versions and tags

Tag-driven SemVer, batched: several PRs land on `main`, then one tag cuts a release. The first line is
`v0.1.0-alpha.1`, `v0.1.0-alpha.2` and so on, **and the milestone closes on a final tag, `v0.1.0`, not
on another alpha** (Uruni ADR-018), so every minor ships a version an operator can pin without a
pre-release suffix. Milestone = minor is a convention: the version is the public contract and the
milestone only a mnemonic. The final tag waited for `afloat reset-password` (#118, built): the alphas
could ship without a way back in, `v0.1.0` may not. It waited for the in-app Backup and Restore (#243,
since built) as well (ruled on 17 Dec 2026, Q8, which records no further reason).

The version is the **operator's upgrade contract**, what an upgrade costs whoever runs
`docker compose pull && up -d` (Balances ADR-0033, Uruni ADR-018). From v1.0 a patch is drop-in; a
minor is additive and its migration runs on boot; a major is breaking but the data survives, so the
notes must be read. **Below v1.0 the contract promises nothing**: breaking changes ride minor bumps,
and under §7.1 an upgrade across a baseline edit starts the database again. That is accepted, and
`SELF-HOSTING.md` says it first.

### 14.3 The release gate

A release is a tag, `vX.Y.Z` or `vX.Y.Z-alpha.N`, pushed by the maintainer (never an agent, §13 item
6). **Never a red `main`, enforced and not trusted:** the release workflow refuses unless the tagged
commit is reachable from `origin/main` and every check that `main`'s branch protection requires is green
on that exact commit. It reads once and does not wait: a check still running means the tag was pushed
too early. The workflow (`.github/workflows/release.yml`: `guard`, `verify`, `image`, `release`, in that
order) lists the required checks by name, because `GITHUB_TOKEN` cannot read branch protection, so
changing a required check means changing both, and a check the list names that the run lacks is a
failure, not a pass. The list is `check-backend (mirrors make check-backend)`,
`check-frontend (mirrors make check-frontend)` (one `check` job until #185 split it, 13 Dec 2026), `Analyze (go)`, `gitleaks (full history)`,
`govulncheck (Go, reachability)`, and `migrations (goose, real schema)` (`conformance (black-box suite)` was a required name until #276 moved the cases into `go test`, 13 Dec 2026);
the move to SQLite (ADR 0006, slice 5) removed `schema check (PostgreSQL 18)`, there being one engine, and
kept the other two names, which are no longer about Postgres. A name added, renamed or removed changes in
`release.yml` and in `main`'s branch protection together, in one PR; the branch protection is the
maintainer's. A tag that is not `vX.Y.Z` or `vX.Y.Z-(alpha|beta|rc).N` stops at `guard`, and the
latest run of each name decides (a re-run has a higher id).

### 14.4 The image

`ghcr.io/kerti/afloat:<tag>`, built **once** from the tagged commit by the release workflow and never
rebuilt: whatever runs it (an operator's compose file, the demo of §14.7) pulls that tag. The tag is the
only one the image carries (no `latest`, no aliases). The workflow boots an amd64 build, hardened as the operator compose will run it (read-only root filesystem,
a `tmpfs` at `/tmp`, no capabilities, no new privileges, a named volume at `/data`), and asserts
`GET /api/health` reports the tag and `GET /` is HTML **before** the multi-arch push, so a tag whose image does not start is never published; it then attests the pushed
digest with `actions/attest-build-provenance`, so an operator can run `gh attestation verify`. The image
index also carries buildx provenance (`mode=max`) and an SPDX SBOM. The package took
the public repository's visibility when `v0.1.0-alpha.1` was pushed, with no manual step; confirm each
release's image pulls anonymously, and if the package is ever private the visibility toggle is in its
settings (`docs/agents/dev.md`, "Cutting a release").

- **Multi-arch, no emulation.** `linux/amd64` and `linux/arm64`. Every build stage runs on the build
  host and Go cross-compiles, which `CGO_ENABLED=0` allows.
- **Distroless, nonroot, one binary.** The binary embeds the frontend (§8), the migrations (§7) and the
  IANA zone database (§3), so the image needs nothing else, and **what it writes is the SQLite
  database under `/data`** (and, beside it, `/data/offsite/settings.json` when a Household sets off-site storage, §12) **and the Backups under `/backups`** (`AFLOAT_BACKUP_DIR`, §12; `docs/adr/go/0007`), a
  second directory made the same way and owned by 65532:65532. Distroless has no shell to `mkdir` or `chown`, and a named volume is seeded from
  the image path **with that path's ownership**, so `/data` is made in a build stage and copied in owned by
  65532:65532 (`COPY --chown`): without it the volume is `root:root` and SQLite opens the file read-only. The
  Dockerfile declares no `VOLUME`. There is no `sqlite3` in the image, nor a shell, so an operator reads the
  database from outside it (`SELF-HOSTING.md`).
- **Outbound connections (#327, `docs/adr/go/0007`; mail's relay, `docs/adr/go/0009`).** `healthcheck` calls
  only localhost; `serve` makes no outbound connection **until the operator sets an SMTP host or a Household
  sets off-site storage**. To the relay it goes only when there is a mail to send; for off-site storage only to
  the endpoint that Household named, with the standard library's HTTP client (no proxy variable is read, no
  redirect is followed, certificates are always verified). Where it may connect is decided on the address actually dialled:
  link-local (every cloud's metadata service), `fd00:ec2::254`, the unspecified address and multicast are always
  refused, `https` may reach any other address, and plain `http` only a loopback, private or unique-local one.
  A Member of one Household can therefore make the server reach a private address on a shared instance
  (accepted and recorded, ADR 0007, G9). The image needs no new capability, port or volume for it.
- **The version is stamped at build**: `AFLOAT_VERSION` (§12), the release tag, is what `GET /api/health`
  reports. An image that says `dev` makes the upgrade contract unverifiable.
- **Four subcommands (#243, G1):** `afloat serve`, the image's default command and what a bare `afloat` runs;
  `afloat healthcheck`, which probes `GET http://127.0.0.1:<PORT>/api/health` (3 s, no redirect followed)
  and exits 0 only when it answers `200` with `status: "ok"`, else 1 with one line on stderr and never the
  body (it exists because a distroless image has no shell and no `curl`, so the image's `HEALTHCHECK` has
  nothing else to call, and it reads `PORT` alone, so it works whatever `AFLOAT_DATABASE_PATH` says); and
  `afloat reset-password <email>` (#118), the operator's way back in, run with `docker compose exec app
  /afloat reset-password <email>` (§5.1 has what it does; `exec` allocates a terminal by default, which is the
  prompt, and `-T` with a pipe on standard input is the non-interactive form; the password is never an argument). `reset-password` and `restore` take an argument: `serve` and `healthcheck` refuse any with exit 2, as does an unknown
  subcommand, with usage on stderr. **The fourth, `afloat restore <file>` (#325, `docs/adr/go/0007`),** is
  the operator's way to put a Household back on an instance that lost it, run with `docker compose exec app
  /afloat restore <file>` (`-T` and a pipe for the non-interactive form). It loads the configuration, opens
  `AFLOAT_DATABASE_PATH` as `reset-password` does (a path that is not an existing SQLite database is refused before it is
  opened; the boot-time schema check runs; it **never migrates**), reads the Backup `<file>`, plain or `.age` (told by its first bytes; an `.age` file is decrypted into a 0600 staging file in `AFLOAT_BACKUP_DIR` with a passphrase asked once, without echo, on a terminal and, without one, taken from the first line of standard input before the Members' lines; ruled 23 Dec 2026, R1) and judges it with the in-app Restore's own code, and **refuses an instance that already holds
  the Household**, saying to use the in-app Restore (ruled 17 Dec 2026), an address of the file that a live User of another Household
  holds, naming it, and a file whose Household has no live User (ruled 23 Dec 2026). It then asks for a password for each live Member of the file, **by `reset-password`'s rules** (§5.1; policy §5.1.1; on a terminal twice each, without echo; without one, **one line per Member on standard input in the order it lists them, by email, which it prints to
  stderr first**, and too few or too many lines is a refusal; ruled 23 Dec 2026), hashes them all, and writes the Household with the file's ids, its Users, a credential for each live Member
  and the six tables in **one `BEGIN IMMEDIATE` transaction**, proving the totals before it commits; any refusal or an abandoned prompt writes nothing. A restored
  Household does not close founding: with `AFLOAT_FOUNDING_DISABLED` off it says so on stderr once, and gates nothing.
  Exit codes `0` done, `1` a refusal, `2` usage; nothing it prints or logs holds a password or a hash.
- **Operator commands speak plain English, with no error codes** (ruled 23 Dec 2026, #325). §4's "codes, not
  messages" and the envelope of §5.2 (every user-facing string the frontend's, in `en-GB` and `id-ID`) govern the API's
  error envelope and what a Member reads. A subcommand has no envelope and no frontend, and only the
  operator reads it, on the server, so its usage, refusals and prompts are English text on stderr, and
  its exit code is the one machine-readable answer.
- **The schema is checked at boot** (§7.1): after migrating, or in place of migrating when `AFLOAT_AUTO_MIGRATE` is
  off, and before the server listens. A difference is a refusal to start, with a non-zero exit and one log
  line. **A database file the app cannot write is not refused at boot yet** (the maintainer's ruling,
  11 Dec 2026, parked as #263): the check reads, and SQLite opens a read-only file for reading, so such a
  file boots and fails on the first write; `SELF-HOSTING.md`'s Troubleshooting says what that looks like.
- **Licence notices travel with the binary**, under `/licenses`: the project's own licence and
  `NOTICE`, and the third-party notices its binary and its bundled frontend owe.
  `scripts/third-party-notices.sh` writes the third-party notices during the image build, so they always match it: the Go modules `go list -deps` says the binary
  links, the Go standard library, the frontend's production tree (`npm ls --omit=dev --all`), and an
  addendum for what ships without being a production dependency (the Workbox packages the built files
  name, read from `dist`), Plus Jakarta Sans (OFL 1.1) and the shadcn component code. Nothing is
  committed and no drift gate runs: build-only.
- **Built by `Dockerfile`** (`make image` tags it `afloat:local`, version `dev`; `.github/workflows/image.yml`
  boots it and is not a required check): the frontend stage, the Go stage, a stage that makes the data
  directory, and the runtime stage, the first three on `$BUILDPLATFORM`, the last with `COPY` and metadata only. Base images are pinned as `tag@digest` in the
  `FROM` line, and Dependabot's `docker` ecosystem rewrites both.

### 14.5 The operator stack

The operator's files are `docker-compose.yml`, `Caddyfile`, `selfhost.env.example` (the template of the
variables the compose file reads) and `SELF-HOSTING.md` at the repository root, with its chapters in
`docs/self-hosting/`. An operator takes
them from the release they pin, not from `main`, which may be ahead of the image.

- **`docker-compose.yml` is pull-based**: the published image of §14.4, never `build:`, pinned by the
  operator to one tag. The stack is **two services, the app and Caddy**: the database is one SQLite file on
  the app's one named volume, `data`, mounted at `/data`, and there is no database service, no database
  network and no database password (`selfhost.env.example` has two required variables, `AFLOAT_DOMAIN` and
  `AFLOAT_TAG`). The project name is fixed (`afloat-selfhost`), so the volume is `afloat-selfhost_data` whatever
  directory the files live in. It is hardened: the app's root filesystem read-only (what it writes is `/data`
  and a `tmpfs` at `/tmp`), no capabilities, no new privileges. **`/data` must stay on a local filesystem**:
  WAL needs shared memory, which a network share does not give. The app has a
  second named volume, `backups`, mounted at `/backups`, its second writable path
  (`docs/adr/go/0007`'s `AFLOAT_BACKUP_DIR`, §12; #322); Caddy has none of it. `image.yml` asserts the
  volume is in the rendered compose, apart from `/data`, and that an image started with no volume on `/backups`
  refuses to boot and names the setting.
- **Off-site storage is one of the app's two outbound connections**, mail's relay the other (§14.4, #327), and the stack needs nothing for
  it: the app is `expose`-only and may still dial out, and no new volume is added, because the settings file
  is `/data/offsite/settings.json` on the `data` volume. Two things follow for an operator. **A restricted
  egress must allow the endpoint** a Household names. **A snapshot of the `data` volume carries the keys and
  passphrases**, which sit in plain text in a 0600 file beside the database (ADR 0007, *Consequences*);
  they are never in `/backups`, the folder most likely to be copied off the host.
- **Caddy is always on, and the app is never published.** Caddy terminates TLS with automatic HTTPS and
  is the only service with published ports; the app is `expose`-only. This departs from Balances
  ADR-0037, where Caddy is an optional profile and the app's port is published by default for a
  bring-your-own proxy; Uruni's ADR-009 and 010 are always-on, as here. An operator whose proxy is not
  Caddy adapts the file themselves, and that topology is not one this document supports.
- **The proxy owns HSTS**, in the `Caddyfile`, as §5.2 already says: the backend never sends it.
- **`AFLOAT_TRUSTED_PROXIES`** (§12) is set by the compose file to `172.16.0.0/12` and `192.168.0.0/16`, Docker's
  **default** address pools (172.17 to 172.31 in /16s, then 192.168.0.0/16 in /20s), so that login's and
  register's backoff key on the visitor and not on Caddy. That is safe **on four conditions**, and only
  while all hold: the app's port is never published; nothing but Caddy joins the `web` network;
  **the `Caddyfile` overwrites, never appends to, an `X-Forwarded-For` that arrives from an untrusted
  client** (a trusted peer can otherwise name itself: `X-Forwarded-For: <forged>, <its own address>` keys
  on `<forged>`, §5.1.1); and the daemon uses its default pools. While the first two hold, a peer in those
  ranges is one on a network the app joins (Caddy, on `web`, the only one there is) or the host itself and any
  `network_mode: host` container, which reach the bridge from its gateway address; it is not an arbitrary
  stranger. An operator who publishes the port, or attaches another container to `web`, has made that
  container a trusted proxy. **The failure mode of the fourth is fail-safe but silent:** with custom
  `default-address-pools` in `10.0.0.0/8`, or under Podman (netavark's 10.89.x), Caddy's address is not
  in the list, the header is not read, and no visitor can forge a key; but every visitor then shares one
  `ip:<caddy>` and one `register-ip:<caddy>` backoff bucket, up to `AFLOAT_LOGIN_MAX_BACKOFF`, and nothing in the
  logs says so. The remedy is to add your pool to `AFLOAT_TRUSTED_PROXIES`. The first two conditions are the
  compose file's to guarantee, the third is the `Caddyfile`'s, which sets no `trusted_proxies`, so Caddy
  overwrites an inbound `X-Forwarded-For` with the address it saw and passes `Host` unchanged, which the
  cross-site guard compares with `Origin`. `image.yml`'s `operator-stack` job tests it: no published
  port on `app`, `web` the only network and joined by exactly `app` and `caddy`, the app's `/data` a
  named volume, a failed login through Caddy carrying a forged `X-Forwarded-For` that leaves no `ip:` row
  for the forged address, and a login with `Origin` and no `Sec-Fetch-Site` that is not refused.
- **The backend sends the shell's `Content-Security-Policy` and a `Referrer-Policy`** (#99, built). The scripts
  are strict, `script-src 'self'`; `style-src` also allows `'unsafe-inline'`, because the built bundle
  injects two stylesheets at runtime (Sonner's and Radix's scroll lock) and no policy that blocks them
  is worth a broken toast (ruled 4 Dec 2026). Both are in §5.2.
- **There is no development compose** (slice 5): a developer's database is a file at `AFLOAT_DATABASE_PATH` and
  `make db-reset` removes it. A bare `docker compose up` in a checkout therefore reads the operator file
  and fails fast, naming the missing variable.
- **`SELF-HOSTING.md` is the quick start and the contents; the guide is one file a chapter in `docs/self-hosting/`**
  (the maintainer's ruling, 30 Dec 2026). The root file stays, because messages from published releases name it
  and a section of it: its contents list every section a message names. Chapter files carry no number. A chapter
  gives the steps first and the reason after, each procedure is in one place, and measurements and accounts of
  test runs stay out unless an operator acts on them.
- **The guide is a maintained artefact**: first run, configuration, upgrading and rolling back
  under §14.2 (**an upgrade from `v0.1.0-alpha.1` is a new install**: that alpha stored its data in PostgreSQL
  and nothing carries it across, ADR 0006 R0b), getting back in (`afloat reset-password`), backing up by ADR 0006 R4's recipe (stop the app, copy the database file
  and its `-wal` and `-shm` out of the volume, start it; it says in so many words that **a copy of a running
  database is not a backup**, that the data directory must be on a local filesystem, and that the image has no
  `sqlite3`), restoring into a fresh stack, what the stack costs in memory and disk as measured and not
  promised, verifying an image, and what a refusal at boot means. **The application's own Backup and Restore
  (#243, `docs/adr/go/0007`) are in `v0.1.0`** (ruled 17 Dec 2026) and built, and `SELF-HOSTING.md`
  describes them from runs; `v0.1.0-alpha.5` and earlier have only the file-copy recipe. It also tells a Backup apart from the database copy and from a copy of the files made by
  hand. A change to the compose file, its variables or the upgrade rules
  changes it in the same PR, and every command and log line it quotes is copied from a run.

### 14.6 Release notes

Each tag has a GitHub Release, and a tag with a suffix is marked pre-release. Its notes are generated
from the merged PRs and grouped by label by `.github/release.yml` (`enhancement`, `bug`,
`documentation`, `dependencies`, everything else under Other), so issues and PRs are the system of
record for what changed and there is no `CHANGELOG` file (Balances ADR-0029, Uruni ADR-018). The release
job creates the Release as a **draft**, after the image exists, with `docker-compose.yml`, `Caddyfile`
and `selfhost.env.example` attached (the attached template has `AFLOAT_TAG=` set to the tag); the
maintainer writes the digest and publishes. A re-run attaches the files again (`--clobber`) instead of
failing.

### 14.7 The public demo (held)

Milestone **v0.2.0 "Demo"** is held and unscheduled. The maintainer ruled its shape on 3 Dec 2026 and
nothing is built. One setting, `AFLOAT_DEMO`, turns an instance into the project's demo: it **wipes and
seeds the database at boot, refuses a database that is not a demo's, and exits after an hour of
uptime**, so nothing a visitor leaves outlives the hour. It also **refuses off-site settings, Restore, and Backup
upload and download** (ruled 17 Dec 2026, #243, `docs/adr/go/0007`; as Uruni's demo does, since visitors share a
published login and could otherwise make the server call an address of their choosing). It runs on Fly, on **SQLite on the machine's own
disk** (no separate database service; ADR 0006 P6, on Uruni's ADR-045), at `demo.afloat.kerti.dev` (§1): the
machine's root filesystem is rebuilt from the image at each start, so an empty database is the default and the
hourly exit is the reset. It is deployed by a `demo.yml` workflow from the image of a **final** tag only
(§14.4: built once, never rebuilt), never an alpha. Precedents: Uruni ADR-045 (the switch, the hourly
exit, the refusal to boot over someone else's data), Balances ADR-0041 (the shared demo account) and
0049 (deployment target decoupled from release maturity). It differs from both on the tag: Uruni's
demo follows every release and Balances' is promoted by hand from any. `PRD.md` §4.1 records the scope,
and the held parent issue lists what to rule before it is sliced.
