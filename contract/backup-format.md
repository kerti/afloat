# The Backup file format

The authority on the bytes of a Backup (issue #321, `docs/adr/go/0007-backups.md`). The ADR says what a
Backup is for and when one is made; this file says what is in it, how it is written, how it is read and
which files are refused. A name or a shape that is not here is not decided: ask, do not guess.

The golden file is `contract/testdata/backup.json`. It holds one Backup as a reader sees it and the
numbers this file's rules make of it (the change hash, the totals, the file name), and every test of the
format reads it.

Words are `CONTEXT.md`'s: **Household**, **Member** (a User), **Backup**, **Restore**, **Pocket**,
**Category**, **Kind** (a Category's `bucket`), **Budget Period**, **Recycle Bin**. A Backup is not an
"export"; the instant in it is `taken_at`, never `exported_at`.

## What a Backup is

One UTF-8 JSON document per Household, gzipped, holding **every row** the Household has in nine places:
its own settings, its Users, and the six data tables. **Soft-deleted rows are in it**, the Recycle Bin
included, so a Restore gives back exactly the state the Backup holds (ADR 0007, G7).

**Never in a Backup:** `credentials`, `sessions`, `invitations`, `onboarding_handshakes`,
`login_attempts` (instance-local auth state, `BOOTSTRAP.md` §4), a User's mail settings and marks (instance-local, not auth state, never in a Backup: ADR 0009), a password hash of any kind, and any
off-site setting (ADR 0007, Q10). A User row carries the columns listed below and nothing that proves
who they are.

`format_version` is **1 and stays 1 until v1.0** (ADR 0007, G6): until then the format is edited in place
with the schema, the golden file is regenerated, and a Backup from an older alpha is refused as
unreadable. The previous-release fixture and the N to N+1 steps start at v1.0.

## Serialisation

The file is one JSON object. A writer produces **exactly these bytes**, so that a file written twice from
the same rows is byte-equal and so that the change hash below is defined on bytes:

- **Compact.** No space or newline outside a string. No trailing newline. No byte-order mark.
- **Keys in the order written below**, in the envelope and in every row. Rows in the **canonical order**
  below.
- **UTF-8.** A string is written as a JSON string with these escapes and no others: `"` as `\"`, `\` as
  `\\`, U+0008 as `\b`, U+000C as `\f`, U+000A as `\n`, U+000D as `\r`, U+0009 as `\t`, any other code
  point below U+0020 as `\u00xx` with lowercase hex, and U+2028 and U+2029 as `\u2028` and `\u2029`.
  **Everything else is written as it is**: `&`, `<`, `>`, U+007F, accented and CJK letters, all raw
  UTF-8. (These are the escapes Go's `encoding/json` makes with HTML escaping turned off, from Go 1.22;
  the rule is stated here so that it does not depend on that.)
- **Integers** in decimal, no sign for a positive, no leading zero, no exponent, no fraction. **Booleans**
  as `true` and `false`. **Absent values** as `null`, always written: a key is never left out.
- **Money** as a string at **exactly four decimals**, the wire form (`BOOTSTRAP.md` §4): `"85000.5000"`,
  `"-35000.0000"`, `"0.0001"`. Never a JSON number, never the stored scaled integer, never an exponent,
  never `-0.0000`. A row's money has at most 12 integer digits (`^-?[0-9]{1,12}\.[0-9]{4}$`).
- **Ids** are lowercase canonical UUIDs (`8-4-4-4-12`, version 7, variant `8` to `b`).
- **Instants** (`created_at`, `updated_at`, `deleted_at`, `captured_at`, `taken_at`) are the fixed UTC
  form `YYYY-MM-DDTHH:MM:SS.mmmZ`, to the millisecond. **Dates** (`occurred_on`) are `YYYY-MM-DD`. A time
  of day (`occurred_time`, `day_starts_at`) is `HH:MM`. A `year_month` is `YYYY-MM`.
- **A reader accepts** whitespace between tokens and any key order (see *Reading*), so a file a person
  has pretty-printed still reads. It is no longer the file the writer would have made.

The compressed file is gzip of those bytes. **The gzip is not golden**: its bytes are not stable across Go
releases, so a test compares the JSON bytes, and the `.gz` is only ever a decode test.

## The envelope

Written in this order:

| Key | Type | What |
|---|---|---|
| `format_version` | integer | `1`. |
| `taken_at` | instant | When the Backup was taken, from the injected clock (ADR 0006 R2), never a request. |
| `app_version` | string | The version of the binary that wrote it. Informational: nothing decides on it, and it is not in the change hash. |
| `household_id` | id | The Household. An in-app Restore requires it to equal the session's Household. |
| `totals` | object | The proof: see *Totals*. |
| `household` | object | The Household's own settings row, without its id (the envelope has it). |
| `users` | array | The Household's Users. |
| `pockets` | array | |
| `categories` | array | |
| `budgets` | array | |
| `monthly_budgets` | array | |
| `allocations` | array | |
| `expenses` | array | |

There is **no `kind` in the file** (the kind is in the file's name and in a Backup's place in the
retention quotas), **no `counts`** (the row counts are in `totals`; ADR 0007's earlier "`counts` per
section" is folded into D6's totals), and **no hash in the file** (the hash is of the rows, and the file
name carries its first twelve digits).

## The sections

Every key is always present; a column that can be empty is `null`. `household_id` is **not** a column of
any row: the envelope has it, and a Restore takes the Household from the session, never from a row.

### `household` (one object, not an array)

`household_display_name` (string), `reporting_currency` (`^[A-Z]{3}$`), `period_start_day` (integer, 1 to
28), `day_starts_at` (`HH:MM`), `expected_monthly_income` (money, 0 or more, or `null`),
`allowance_mode` (`adaptive` or `fixed`), `created_at`, `updated_at`, `deleted_at`.

### `users`

`id`, `email` (the stored form: trimmed and lowercase), `user_display_name`, `locale` (`en-GB` or
`id-ID`), `time_zone` (an IANA name `time.LoadLocation` accepts, neither empty nor `Local`; the
`contract/testdata/time_zones.json` rule), `appearance` (`system`, `light` or `dark`), `created_at`,
`updated_at`, `deleted_at`.

**A Backup carries a User's name and email** and never a credential: a recorded exception to #201's
ruling D14 (`GET /users` omits emails on purpose), because a Restore checks each User by id and `afloat
restore` must know whom to ask a password for (ADR 0007, D4). A Restore writes no column of an existing
User (N2).

### `pockets`

`id`, `pocket_display_name`, `active` (boolean), `created_at`, `updated_at`, `deleted_at`.

### `categories`

`id`, `category_display_name`, `bucket` (`daily` or `commitment`), `active` (boolean), `created_at`,
`updated_at`, `deleted_at`.

### `budgets`

`year_month`, `created_at`. The Budget Period's marker; no id and no `deleted_at`.

### `monthly_budgets`

`year_month`, `monthly_budget` (money, 0 or more), `updated_at`.

### `allocations`

`year_month`, `category_id`, `allocation` (money, 0 or more, or `null` for none), `updated_at`.

### `expenses`

`id`, `occurred_on`, `occurred_time` (`HH:MM` or `null`), `captured_at`, `amount` (signed money, never
zero: a negative amount is a refund), `currency` (`^[A-Z]{3}$`), `pocket_id`, `category_id` (or `null`),
`description` (or `null`), `ownership` (`joint` or `sole_owner`), `owner_user_id` (an id exactly when
`sole_owner`, otherwise `null`), `created_at`, `updated_at`, `deleted_at`.

## Canonical row order

Compared as bytes of the ASCII strings, ascending:

| Section | Order by |
|---|---|
| `users`, `pockets`, `categories`, `expenses` | `id` |
| `budgets`, `monthly_budgets` | `year_month` |
| `allocations` | `year_month`, then `category_id` |

A section with no rows is `[]`. The order does not depend on a column a User can edit, so a rename does
not reshuffle a file, and it is total, so two Backups of the same rows are the same bytes.

## The change hash

What the scheduler asks of a Household: *has anything changed since the newest Backup?* (ADR 0007, D5).

**The input** is the bytes of one JSON object holding the eight sections and nothing else:

```
{"household":<household>,"users":<users>,"pockets":<pockets>,"categories":<categories>,
 "budgets":<budgets>,"monthly_budgets":<monthly_budgets>,"allocations":<allocations>,
 "expenses":<expenses>}
```

(written on one line, with no space), each `<...>` serialised exactly as the file serialises it, the
arrays in canonical order. **The hash is SHA-256 of those bytes**, written as 64 lowercase hex digits.
The name carries its first **12** digits (`hash12`).

**It covers the rows only.** It leaves out `format_version`, `taken_at`, `app_version`, `household_id`
and `totals` (which is derived from the rows), so an upgrade alone, or a clock tick, makes no new Backup.
It includes `household`, `users`, soft-deleted rows and every column of each, `updated_at` included: a
Household whose rows are byte-identical is unchanged; one in which anything a Backup holds differs is
changed.

The same hash is computed from the live rows when a Restore re-checks, in its transaction, that nothing
was written since the pre-restore Backup (ADR 0007, G4). A file the app stored is read with its name's
`hash12` checked against its rows; the name of an uploaded file is not read at all, as a person may have
renamed it.

## Totals

The proof written into a file and checked: it is **never stored in the database and never read as a
figure** (`PRD.md` N5). It holds counts and sums of **every row in the file, soft-deleted ones included**,
and is re-summed from the rows when the file is written (in the same read snapshot as the rows) and again
before a Restore's commit.

```
"totals":{
  "rows":{"households":1,"users":N,"pockets":N,"categories":N,"budgets":N,
          "monthly_budgets":N,"allocations":N,"expenses":N},
  "sums":{"expected_monthly_income":"...","monthly_budgets":"...","allocations":"...","expenses":"..."},
  "expenses_by_month":[{"month":"YYYY-MM","amount":"..."}]
}
```

- `rows.households` is always `1`. The others are the section's length.
- Each of `sums` is the sum of the section's one money column: `household.expected_monthly_income`
  (`null` counts as nothing, so a Household with none sums to `"0.0000"`), `monthly_budgets.monthly_budget`,
  `allocations.allocation` (`null` counts as nothing) and `expenses.amount` (refunds subtract).
- `expenses_by_month` is the sum of `expenses.amount` for each **calendar month of `occurred_on`**
  (`YYYY-MM`, its first seven characters), months in ascending order, **a month with no Expense left out**.
  It deliberately does not read Budget Periods: those depend on `period_start_day` and each User's time
  zone, settings a Restore itself changes (ADR 0007, D6, amending Q5's "per Period").
- **A sum is exact and unbounded.** Its integer part may be longer than 12 digits (200,000 rows of
  `999999999999.9999` is `199999999999999980.0000`), which no 64-bit scaled integer holds, so a sum is
  made in arbitrary precision (or at least 128 bits) and written as a money string with as many integer
  digits as it needs: `^-?[0-9]+\.[0-9]{4}$`. Zero is `"0.0000"`, never `"-0.0000"`.

A mismatch between `totals` and the file's own rows refuses the file (`BACKUP_TOTALS_MISMATCH`), and a
Restore whose inserted rows do not sum to `totals` rolls back.

## Reading

**Strict.** A reader refuses, as `BACKUP_UNREADABLE`, a file that is any of:

- not gzip, or gzip whose payload is not exactly one JSON object followed by end of input (anything after
  it, whitespace aside, is a refusal);
- not valid UTF-8, or with a byte-order mark;
- an object with a **key it does not know**, at any depth, or a **duplicate key**, or with a **key
  missing** from any object above;
- a value of the wrong JSON type: money as a JSON number, an id as a number, `active` as `0` or `1`, a
  `null` where the column is not nullable.

The refusal says the file is unreadable, never why in the file's own words, and nothing of its content.

**Version.** A `format_version` **greater than the binary's** is `BACKUP_FORMAT_TOO_NEW`
(`args: {format_version, supported_format_version}`). Anything else that is not `1` is
`BACKUP_UNREADABLE`. Until v1.0 an older alpha's Backup also says `1`; when its shape no longer matches
the schema, strict decode refuses it as `BACKUP_UNREADABLE`. The version is read before the rest is
looked at, so a newer file is told so whatever else it holds.

**Order.** A reader accepts any key order and any whitespace, and **does not trust a file's row order**:
it checks the rows against the rules below, not against the order. A file that is out of canonical order
is valid; it is not byte-equal to what the writer would have made, and its change hash (computed over the
rows in canonical order after sorting) is the writer's.

## What a valid file is

The rules a Restore re-runs. **They are the handlers' own rules, called from the same functions the
requests call, never a second copy** (ADR 0007, G3), so no two can disagree about what a valid row is. The
list here is what those rules come to, for the reader of the spec; where it and a handler disagree, that
is a bug to report, not a licence to pick one.

### Per row

- **Ids** are lowercase canonical UUIDv7. Within a section no two rows share an `id`; no two `budgets` or
  `monthly_budgets` share a `year_month`; no two `allocations` share `(year_month, category_id)`.
- **Names are in their stored form**: trimmed, not blank, no U+0000, no invisible-only text, and at most
  **60** code points for `household_display_name`, `pocket_display_name` and `category_display_name`,
  **255** for `user_display_name`, **200** for an Expense's `description` (which may be `null` but is never
  blank). A name that would be trimmed on write is not stored that way, so a file holding one is refused
  rather than trimmed.
- **`email`** is trimmed and lowercase and a valid address as the sign-in form accepts one.
- **Money**: a `monthly_budget`, an `allocation` and `expected_monthly_income` are 0 or more; an `amount`
  is not zero; every one is at most `999999999999.9999` in magnitude.
- **Instants, dates, times** are real: `2026-02-30` is not a date, `24:00` is not a time.
- **Closed vocabularies**: `locale`, `appearance`, `allowance_mode`, `bucket`, `ownership` as above;
  `period_start_day` 1 to 28.
- **Ownership pair**: `owner_user_id` is non-`null` exactly when `ownership` is `sole_owner`.
- **References**: every `pocket_id`, `category_id`, `owner_user_id` and allocation `category_id` names a
  row **in the file** (a soft-deleted one counts: a deleted Pocket still labels its Expenses); every
  `monthly_budgets` and `allocations` `year_month` names a `budgets` row in the file.

### Across a table

- **Live Pocket names are unique** (case-insensitively, `lower()`), among rows whose `deleted_at` is
  `null`. A deleted row may share a name with a live one.
- **Live Category names are unique** (case-insensitively), **across both Kinds**.
- **Live User emails are unique** (case-insensitively), as `users_email_idx` has it.
- **At least one Pocket is active and live.** (The rule `LAST_POCKET` keeps in the app.)
- **Every Expense's `currency` equals the Household's `reporting_currency`**, soft-deleted ones included.
- **`totals` equals the file's own rows**, and, for a file the app stored, **`hash12` in its name equals
  the first 12 digits of the rows' change hash**.

### Against the instance (a Restore, not a decode)

- `household_id` equals the Household the request is for.
- **Every User in the file is one this instance already has**, in that Household, else
  `BACKUP_UNKNOWN_MEMBER`: a User the instance never had would come back with no credential, and nothing in
  the app could give them one. `afloat restore` is the one path that adds a User (ADR 0007, O5, G1).
- **The signed-in Member is one of its Users, with `deleted_at` `null`**, else `BACKUP_RESTORER_NOT_MEMBER`
  (#373): they were not a Member when the Backup was taken, and one who was can restore it. It is asked after
  the rule above, and an undo of the last Restore is held to it too. `afloat restore` has no signed-in Member.
- **No id in the file is held by another Household's row** (`BACKUP_ID_CLASH`, no arguments, so the answer
  cannot probe another Household's ids). It is found when the transaction inserts the row, not by looking
  at another Household's rows. A *User* of another Household is `BACKUP_UNKNOWN_MEMBER`, the same answer as
  one nobody has.
- **No email can clash in the app**: a Restore writes no User (N2, ruled 19 Dec 2026), so
  `BACKUP_EMAIL_TAKEN` is `afloat restore`'s alone.
- **The Household's `deleted_at` is not restored**: the rest of its row, `created_at` and `updated_at`
  included, is.

### Caps (O2, ruled 18 Dec 2026)

| What | Cap |
|---|---|
| An uploaded body, or an off-site object read as a Backup | **32 MiB** (33,554,432 bytes) |
| A file the writer makes, compressed: room for an upload's multipart framing under the cap above | **32 MiB less 64 KiB** (33,488,896 bytes) |
| What a file expands to, **counted from the bytes actually read**, never from a size the file declares | **64 MiB** (67,108,864 bytes) |
| Rows in any one table | **200,000** |

Over the first: `413 BACKUP_TOO_LARGE {limit: upload_bytes}`; over the second, `{limit: expanded_bytes}`;
over the third, `{limit: rows}` (each with `max`). **The writer refuses to make a file over its own
caps**: a Backup that could not be restored is not written. The numbers are in `contract/openapi.yaml`
(`info.x-afloat-backup-limits`, and each operation's text) and in `backend/internal/backup`, and a test
fails when any of the three disagrees.

## File names

All generated by the app from the injected clock, **never taken from a request**. A name in a request only
selects among the Household's own listed files, by exact match, and is never joined into a path; another
Household's name answers the same `404` as an unknown one. Stamps are **UTC**.

| File | Name |
|---|---|
| A Backup | `afloat-<household_id>-<YYYYMMDD>-<HHMMSS>-<kind>-fv<N>-<hash12>.json.gz` |
| The database copy before an upgrade | `afloat-pre-upgrade-<YYYYMMDD>-<HHMMSS>_from-<version>_to-<version>.sqlite` |
| The boot-version marker | `afloat-boot-version` |
| A temporary or staging file | `.afloat-tmp-` followed by anything |

- `<household_id>` is the lowercase canonical UUID, so listing and retention need no file read.
- `<kind>` is `scheduled`, `manual` or `pre-restore` (**hyphenated in the file name**; the API's `kind`
  spells it `pre_restore`).
- `fv<N>` is `format_version`; `<hash12>` the first 12 hex digits of the change hash.
- `<version>` in the database copy is the app version string as `afloat --version` prints it, with a
  character outside `[0-9A-Za-z.+-]` replaced by `-`, so the name is one path element.
- The marker is a plain file in `AFLOAT_BACKUP_DIR` of three lines, `booted=<version>`, `snapshotted=<version>` and
  `checksum=<64 lower-case hex digits, or empty>`: the version a `serve` boot last got all the way through, the
  version a database copy was last taken for, and the SHA-256 of the database file as that copy was taken (ADR
  0007, the database copy before an upgrade). It is replaced atomically and is not a Backup.
- `afloat-last-restore-<household_id>.json` in `AFLOAT_BACKUP_DIR` is the record of a Household's last Restore, from
  which the offer to undo it is made (ADR 0007, *Undo last restore*). It is not a Backup, and it is the app's own:
  its fields are no part of this format.
- **A temporary file carries the `.afloat-tmp-` prefix, which no listing, retention pass or name check
  matches**, so a file half-written when the process died is never taken for a Backup, and is swept at
  boot. A Backup's final name is given by a rename, after the file is synced.

A name is valid when it matches
`^afloat-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}-[0-9]{8}-[0-9]{6}-(scheduled|manual|pre-restore)-fv[0-9]{1,4}-[0-9a-f]{12}\.json\.gz$`
(`BackupName` in the contract). Retention (7 scheduled, 3 manual, 3 pre-restore, per Household) is applied
only to names that match; it spares the one pre-restore Backup the last Restore's record names, and counts the Backups dated after the
server's clock apart, in quotas of the same size.

## Refusals

Each is one `BACKUP_*` code in the error envelope (codes, not messages: the frontend owns the strings),
and each **changes nothing**. No code carries a row's content or another Household's id.

| Code | Status | When |
|---|---|---|
| `BACKUP_UNREADABLE` | 422 | Not gzip, not one JSON object, an unknown, duplicate or missing key, a wrong type, a `format_version` below `1`, a row that breaks a per-row or across-a-table rule, a `hash12` that disagrees with the rows. |
| `BACKUP_FORMAT_TOO_NEW` | 422 | `format_version` greater than this binary's. |
| `BACKUP_WRONG_HOUSEHOLD` | 422 | `household_id` is not the request's Household. |
| `BACKUP_TOTALS_MISMATCH` | 422 | `totals` disagrees with the rows, or the inserted rows do not sum to it. |
| `BACKUP_TOO_LARGE` | 413 | A cap above, with `args {limit, max}`. |
| `BACKUP_UNKNOWN_MEMBER` | 422 | A User in the file this instance lacks (use `afloat restore`). |
| `BACKUP_RESTORER_NOT_MEMBER` | 422 | The signed-in Member is not in the file's `users`, or is soft-deleted there. |
| `BACKUP_ID_CLASH` | 409 | An id held by another Household's row. No arguments. |
| `BACKUP_EMAIL_TAKEN` | 409 | An email held by a different live User. |

The rest (`BACKUP_RETRY`, `BACKUP_HANDLE_GONE`, `BACKUP_PASSPHRASE_REQUIRED`, `BACKUP_WRONG_PASSPHRASE`,
`BACKUP_WORK_FACTOR_TOO_HIGH`, `BACKUP_OFFSITE_*`) are about a Restore's steps and the off-site step, not the file; the contract states
them.

## Worked check

`contract/testdata/backup.json` holds one Backup whose Household has a soft-deleted Pocket, Category, User
and Expense, an inactive Pocket and Category, both Kinds, a refund, the largest and the smallest amount the
schema holds, a `null` `occurred_time`, `category_id`, `description` and `allocation`, an allocation of zero,
Users in two time zones, a sole-owner Expense, Expenses in two calendar months, and strings that the
escaping rules must handle both ways (a tab and U+2028 inside a description, an emoji, a combining mark, right-to-left text). **Every row in it passes the rules above**, so it is a file a Restore takes, and a test holds that (ruled 20 Dec 2026, R3: the golden changes, not the rule). To recompute its `totals` and `change_hash` from the rows:

1. Sort each section into canonical order.
2. Serialise the eight sections by *Serialisation*, join them as in *The change hash*, and take SHA-256.
3. Sum each money column as an integer in units of one ten-thousandth, and each Expense month by the first
   seven characters of `occurred_on`; write the sums at four decimals.

Neither the hash nor a sum is ever typed by hand: they are computed from the rows by a script that follows
these rules and reads no backend code, as `dashboard.json`'s totals were.
