# Afloat — Architecture Decision Records

One file per decision, under [`go/`](go/). A decision that spans the whole scaffold is **not** an ADR
here — it belongs in [`../BOOTSTRAP.md`](../BOOTSTRAP.md), the scaffold sheet. Only put an ADR in
`go/` when it's a choice specific to the backend's implementation (a library, a framework idiom, an
internal package shape).

## How an ADR changes

Adopted from the sibling Uruni project's ADR convention (`docs/ADR/README.md` there):

**Numbers are permanent** — never reused, never renumbered.

**Text depends on the tag:**

- **`draft`** — the decision is still editable in place. Grilling a draft, changing your mind,
  tightening the wording: all fine, no ceremony. Use the `grill` agent / `grill-with-docs` skill before
  a draft firms up, especially for anything touching money or trajectory.
- **no tag (implemented)** — code has shipped behind this decision. Change it only by adding a
  superseding ADR and marking this one superseded.

**An implemented ADR may be *amended* only to correct a statement of fact that has since become
false** — never to change the decision, trade-off, or accepted cost itself; that's a superseding ADR.
The test: *would this ADR have been written differently if we had known?* No — amendment. Yes —
supersede. An amendment (like an edit to a `draft`) ships in the same PR as the code that makes it
true, and is recorded in an `## Amendments` section at the foot of the ADR with date and cause.

**The tag comes off when the decision is fully implemented** — the last slice of the milestone that
implements it, not the first. Once any code exists behind a `draft` ADR, an edit to it ships in the
same PR as the code that makes it true — prose drifting ahead of the implementation is the failure
mode this guards against.

**A number is claimed when its ADR is written**, first come. No issue or plan reserves one in advance.

Standing cross-cutting decisions that no ADR owns go in `BOOTSTRAP.md`; product decisions in `PRD.md`'s
change log.

## The decisions

### `go/`

| # | Decision | Stage |
|---|---|---|
| [0001](go/0001-chi-router-and-oapi-codegen-strict-handlers.md) | chi as the HTTP router, with oapi-codegen strict handlers | implemented |
| [0002](go/0002-pgx-and-sqlc-for-typed-postgres-access.md) | pgx and sqlc for typed Postgres access | implemented; superseded in part by 0006 (draft) |
| [0003](go/0003-config-logging-and-validation.md) | Config, logging and validation | implemented |
| [0004](go/0004-testing-strategy.md) | Testing strategy | implemented; superseded in part by 0006 (draft) |
| [0005](go/0005-boot-time-schema-check.md) | Boot-time schema check: build the expected schema in `pg_temp`, refuse on any difference | implemented; mechanism superseded in part by 0006 (draft) |
| [0006](go/0006-sqlite-replaces-postgres.md) | SQLite replaces PostgreSQL | `draft` |
| [0007](go/0007-backups.md) | Backups: one Household's JSON file, a scheduler, off-site storage, Restore | `draft`; every slice built |
| [0008](go/0008-one-backup-design.md) | One backup design: Afloat adopts Uruni's ADR-057, its variant and the rulings on where they differed | `draft` |
| [0009](go/0009-backup-alerts-and-backups-by-mail.md) | Backup alerts and backups by mail: SMTP set by the operator, per-Member settings, the Backup passphrase apart from off-site storage | `draft` |
| [0010](go/0010-prove-backups.md) | A Backup is proven before it is relied on: against the hash in its name, and moved aside when damaged | `draft` |
