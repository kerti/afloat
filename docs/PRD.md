# Afloat — Product Requirements

> **Status:** **Draft 1** — 13 September 2026. Implementation-agnostic.
>
> **Companions:** [`BOOTSTRAP.md`](BOOTSTRAP.md) — the ratified scaffold sheet: naming, stack, auth,
> schema conventions, migrations, contract tooling. Read it before writing code.
> [`VISION.md`](VISION.md) — why Afloat exists, and what it refuses to be (stable).
> [`CONTEXT.md`](CONTEXT.md) — domain language and the full calculation spec (authoritative for
> arithmetic; this document does not restate formulas).
>
> **Annotations.** `**[OPEN Q-nn]**` marks something deliberately unresolved; all of them are
> collected in §11. `**[ASSUMED]**` marks something written as a decision that has not actually been
> ratified — challenge it or promote it.
>
> Supersedes `docs/scratch/Product Vision and PRD Foundation Draft.md`. Architecture and repo
> decisions live in `docs/scratch/Decisions Draft.md` pending promotion to ADRs.

---

## 1. Summary

Afloat is a household spending-trajectory app. A Household sets a Monthly Budget, records Expenses in
seconds, and gets one number on the first screen: **how much is left to spend today**, with a State
telling it whether the trajectory is healthy.

It is deliberately not an accounting system. Budgets are expectations, not contracts; records are
mutable; the app informs and never enforces.

## 2. Users and context

### Primary user

The author's Household, replacing an in-use Google Sheets workflow (Ledger / Totals / Dashboard /
Lookups). Indonesian, IDR, `Asia/Jakarta`, spending across e-wallets (OVO, GoPay), bank cards and
cash. This is a real user with a real dataset, not a persona.

### Secondary audience

Recruiters and engineers reading the public repository. This is a stated goal of the project and it
sets a floor on polish: the UI, the README and the docs are part of the deliverable, not decoration
around it.

### Household composition

Afloat is **Household-first**, mirroring Balances. Multiple Users share one set of data, and Expenses
carry an Ownership mode (SoleOwner / Joint). A spending tracker that cannot see a spouse's spending
measures a fraction of a household's outflow and reports it as the whole.

### What the user does today

| Sheet | Contents | Afloat equivalent |
|---|---|---|
| Ledger | Date, Pocket, Description, Amount, Budget/category | Expense capture |
| Totals | Period totals, per-Pocket, per-Category, days in month, days remaining, baseline, remaining allowance, variance, daily totals | Derived on read; no stored aggregates |
| Dashboard | Daily spend graph, target vs actual cumulative lines, variance gauge | Dashboard, minus the gauge |
| Lookups | Pockets, Categories, planned amounts | Setup |

The gauge is dropped. It encodes one scalar in a shape that reads slower than the scalar.

## 3. Goals and success metrics

Success is measured against the spreadsheet, because the spreadsheet is the incumbent and it works.

| # | Metric | Target | How measured |
|---|---|---|---|
| G1 | The Sheet is abandoned | No new rows in the Ledger sheet for 30 consecutive days | Manual check |
| G2 | Capture is fast enough to actually happen | Median capture, app-open to saved, **under 10 seconds** | Timed by hand, periodically. No instrumentation. |
| G3 | The app is opened | ≥ 4 distinct days per week, per active User | Derived from the `captured_at` distribution |
| G5 | Capture is complete | Unattributed share of the Balances residual **< 20%** | Cross-checked manually against Balances |

> **Q-01 resolved (2026-09-13):** **no telemetry of any kind.** G3 falls out of the `captured_at`
> distribution for free and G2 is timed by hand, which deletes an events table, an endpoint, a
> frontend pipeline and a privacy conversation from a self-hosted app. G5 stands; the <20% figure is
> still a guess and should be revisited once three Periods of real data exist. G4 is dropped (2026-11-30, §13).

**Explicit non-goals as metrics:** number of Expenses recorded, streaks, "budget adherence" scores.
Each would push the product toward the enforcement posture §3 of `VISION.md` rejects.

## 4. MVP scope

### In

- Household, Users, Ownership on Expenses. Local email+password auth with a server-side session.
  Invitations by one-time link shown in the UI, and the Household's Users listed in Settings (Members),
  so the person who invited can see the link was used.
- Budget Period with configurable `period_start_day`.
- Monthly Budget; Categories with `daily` / `commitment` buckets and optional allocations; Pockets.
- Expense capture, edit, soft-delete, put back.
- Dashboard: hero figure, State, target-vs-actual cumulative chart, Category and Pocket breakdowns,
  Commitments panel.
- **Include Commitments** and the **bar face** (**the maintainer's ruling, 18 Dec 2026**, issue #306): one
  per-device checkbox that layers All spending onto the charts, and a fourth hero face of one bar for each
  day's spending (D5). It never moves the dial, the Figures or the State.
- Adaptive and fixed allowance modes.
- New-Period rollover: copy previous Period's Budget, or use a recurring default.
- PWA shell, installable, mobile-first capture. **Online-only writes.**
- The Expenses list filtered by Category, Pocket and Budget Period, and opened filtered from Home's
  Category rows (E11; **the maintainer's ruling, 15 Dec 2026**, #192).
- A search of the Expenses list by description, Category, Pocket, owner and exact amount (E12;
  **the maintainer's ruling, 16 Dec 2026**, #309).
- Read API for attributed expense data; write endpoint for `expected_monthly_income`.
  Session-authenticated — API keys are planned, not built (§4.1).
- **Self-hosting on a Linux server** (**the maintainer's ruling, 3 Dec 2026**; milestone v0.1.0): a
  published multi-arch container image, an operator `docker-compose.yml` with Caddy in front, tagged
  releases (`v0.1.0-alpha.N`, then `v0.1.0`) and a `SELF-HOSTING.md` (`BOOTSTRAP.md` §14). Below v1.0 an
  upgrade across a baseline edit means starting the database again, and the binary refuses to start
  rather than run on a schema it did not create (`BOOTSTRAP.md` §7.1).
- **Backup and Restore** (**the maintainer's ruling, 17 Dec 2026**, issue #243, `docs/adr/go/0007`; milestone
  v0.1.0). A **Backup** is one gzipped JSON file for one Household, kept on the server in a `backups` volume
  and, when the Household sets it, uploaded encrypted to S3-compatible off-site storage. It is written by the
  backend's one scheduler (S13), taken by hand, and taken before every Restore. Any Member may take,
  download, upload and **Restore** one (from an upload, plain or encrypted, from the list, or from off-site
  storage), asked for their password on a Restore and a download; a Restore
  replaces the Household's own state and writes no password. The Member who restored stays signed in, on a
  new session, and every other session of the Household ends; once confirmed it runs to the end even if the
  client disconnects (**the maintainer's ruling, 27 Dec 2026**, #406 and #408), and a restorer whose client
  had gone by then keeps the session they had (**28 Dec 2026**, #416). An operator
  command, `afloat restore`, loads a Backup into a new instance. It informs and never nags: Settings shows
  the time of the last Backup and, with off-site storage set up, of the last one there. **Erasure is not in scope** (Q-14).
- **Alerts and Backups by mail** (**the maintainer's ruling, 24 Dec 2026**, issue #375,
  `docs/adr/go/0009`; milestone v0.1.0, held with Uruni's part: no tag until both apps ship it). When the
  operator sets an SMTP server, Afloat sends **mail of two kinds only, each to a Member's own email**:
  **Alerts** about the Backups themselves (a Restore done, and a Restore undone once Undo last restore,
  #374, exists, each always to every Member of the Household; off-site storage failing for 24 hours, once,
  and its recovery; a Backup too large to attach), and **Backups by mail**, a Member's own choice of off,
  daily or weekly, always encrypted under the Household's **Backup passphrase**, with **Send a Backup
  now**. Each Member chooses, for their own mailbox only, the **Backup alerts** switch (which covers the
  off-site Alert and its recovery only) and Backups by mail. It is backup redundancy and never a nag:
  **no reminders, no nudges, no tracking pixels, no sign-in links or tokens and no plain Backup**, and nothing about
  spending. With no SMTP host set nothing is shown or sent, and **the demo never sends**. Invitations and
  password reset by email stay planned (§4.1).

### Out

Income tracking as events. Transfers and top-ups. Pocket balances. Reconciliation. Bank or e-wallet
sync. Bank-statement import. Multi-currency **[OPEN Q-16]** (schema carries `currency`; the UI is pinned to the
reporting currency, mirroring Balances' `multi_currency_enabled` default-off). Forecasting beyond the
State model. Historical budget suggestions. Seasonality. Erasure **[OPEN Q-14]**. Offline write
queue (see §8.3). Notifications and email, other than the Alerts and Backups by mail in §4 In (a reminder
or a nudge is never mail; invitations and password reset by email stay planned, §4.1). Telemetry.

### 4.1 Planned and committed

Not in MVP, but **not speculative** — each is a design constraint, and `BOOTSTRAP.md` §10 records what
must not be foreclosed.

- **Google OAuth.** A second filter chain, enabled by keeping credentials in their own table from day
  one rather than a column on `users`.
- **Email.** Invitations and password reset by email, replacing the on-screen link and the CLI reset.
  The invitation token model is built as though email will deliver it.
- **Scoped, rotatable API keys**, per Household, for the Balances read path. The MVP read endpoints
  must therefore assume nothing about a human session beyond authentication.
- **Import.** Spreadsheet import with **app-provided templates**, mirroring Balances' flow. The
  vocabulary is reserved now: *Import* = template-based ingest into a live Household, *Export* = the
  spreadsheet download, *Backup / Restore* = whole-Household and separate.
- **A public demo** (**the maintainer's ruling, 3 Dec 2026**; milestone v0.2.0, **held and
  unscheduled**). One instance at `demo.afloat.kerti.dev`, run by the project from the published image
  of a final tag, so a visitor can try Afloat without installing it. It is the shipped binary with one
  setting, `AFLOAT_DEMO`, that wipes and seeds the database at boot, refuses a database that is not a
  demo's, and exits after an hour of uptime, so nothing a visitor leaves outlives the hour; it runs on
  Fly (`BOOTSTRAP.md` §14.7), on SQLite on the machine's own disk and with no separate database service
  (ruled in `docs/adr/go/0006` P6). **The accepted cost:** the product carries a demo
  setting and a seed that no self-hoster uses, and the refusal is all that stands between that setting
  and a real Household's data. It adds no telemetry (Q-01), no second tenancy model and nothing that
  gates spending (§10), and visitors share one demo. **It refuses off-site settings, Restore, and Backup
  upload and download** (**the maintainer's ruling, 17 Dec 2026**, #243, `docs/adr/go/0007`; as Uruni's
  demo does), because visitors share a published login. What a visitor signs in as, and what the seed
  holds, are **not decided**; the held issue lists them.

## 5. Setup requirements

### 5.1 Identity and onboarding

- **S1.** A new identity resolves, once, to either founding a Household or joining one by
  invitation. **Founding** happens at the **onboarding gate**, which a registered credential reaches
  only through a short-lived handshake (S2b), and the gate offers founding only. **Joining** does
  not use the gate: an invitation is opened on its own page and accepted in one step, which creates
  the User inside the invitation's Household (S2b). So an invited account never passes the gate. The
  binding is irreversible; a User belongs to exactly one Household. Mirrors Balances (its onboarding
  gate for founding, its local invite accept for joining). **Founding creates the Household with its
  first Pocket** (S10), active and named at the commit, so a Household never exists without one.
- **S2.** All Users in a Household have equal, full read/write access. No roles, no permission tiers.
- **S3.** Household settings: `household_display_name`, `reporting_currency` (default IDR; an ISO 4217
  code), `period_start_day` (default 1; 1 to 28, the highest day every month has, so every Period
  starts on a day that exists), `day_starts_at` (default 04:00), `expected_monthly_income` (nullable;
  denominated in `reporting_currency`), `allowance_mode` (default `adaptive`; `adaptive` or `fixed`).
  Any member may change them (S2). `PATCH /household` writes five: Settings' Household page writes
  `household_display_name`, `reporting_currency`, `period_start_day` and `allowance_mode` (#155 PR 4:
  a choice on that page, saved on change), and the Budget screen writes
  `expected_monthly_income` (#130 PR 5, the first field `null` clears); `day_starts_at` follows with
  the slice that consumes it. **`reporting_currency` is locked once the Household holds any Expense**,
  a deleted one included (the Recycle Bin never empties): a different value is
  `409 CURRENCY_LOCKED`, sending the stored one is a no-op, and it is a refusal on a setting, never on
  spending. Multi-currency stays out of the MVP (Q-16).
- **S4.** User settings: `user_display_name`, `email`, `locale` (default `en-GB`; `en-GB` or `id-ID`),
  `time_zone` (default `Asia/Jakarta`; an IANA name), `appearance` (default `system`; `system`, `light`
  or `dark`) and the password. Each User changes only their own: S2's equal access is about the
  Household's data, and a name, a language, a zone and an appearance are personal. `appearance` is stored
  on the server so it follows the person across devices; it chooses light or dark only, and Shallows
  stays the one palette (§9).
  Changing the email or the password requires the current password, and the password policy is S2b's.
  The address change is not verified, because no email exists (§4); it takes effect at once. A password
  change signs the User out everywhere else.

- **S2a.** MVP authentication is **local email + password**, server-side session, host-only session
  cookie. **Users carry no credential column** — credentials live in their own table, so an
  OAuth-only user is representable and Google OAuth later is an additive filter chain rather than a
  migration of the user model.
- **S2b.** **Registration exists to found a Household, and founding is gated.** While founding is
  open, anyone who reaches the instance can register while local auth is on, but registering creates
  no account: it parks the credential in a 15-minute onboarding handshake, and the User, the
  Household, the credential and the Household's first Pocket are created together, in one
  transaction, only when the SPA commits the choice (silently since #140 R2). An operator sets
  `AFLOAT_FOUNDING_DISABLED=true` to stop any further Household being founded and, with it, registration: a
  registration is then refused `403 FOUNDING_DISABLED`, and the only way to a new account is an
  invitation. Operators found their own Household *before* exposing the instance and then set it:
  until they do, the first person through the gate founds one, and so does an invited person who
  registers instead of opening their link. Passwords are at least 10 code points and not in a
  common-password list, at registration, at joining and at a later change (S4, which also requires
  the current password); a registered address is answered `EMAIL_TAKEN` (registration enumerates,
  login does not). **An invitation** is a one-time link, generated and shown in the UI by any User
  for an address that User types, valid 72 hours. Opening it shows which Household it leads to; one
  request then takes the person's name and a password and, in one transaction, consumes the
  invitation, creates the User bound to the invited address with its credential, and signs the
  person in. That account is created outside the gate and without a handshake: possession of the
  single-use link is the proof of the address, as in Balances. Password reset is a CLI command on
  the instance. Both the link and the CLI are replaced by email later. Mechanics in `BOOTSTRAP.md`
  §5.1.1 and §5.1.2.

> **Q-02 resolved (2026-09-13).** Rationale and cookie attributes in `BOOTSTRAP.md` §5.

### 5.2 The first Budget

The Monthly Budget is the single input every other figure derives from, and a Household typing a
number from thin air produces confident nonsense downstream. Onboarding must therefore ground it:

- **S5.** Onboarding asks for `expected_monthly_income` and proposes a Monthly Budget as a share of
  it, editable. If income is left blank, the Household types a Budget directly.
- **S6.** Where the Monthly Budget exceeds `expected_monthly_income`, Afloat says so plainly, once,
  and proceeds. It does not block. (Consistent with *inform, don't enforce*.) *Once* means at the
  moment it becomes true: the toast of the save that makes the Monthly Budget exceed the income says
  so, and nothing persists or is stored (#130 R17). S5's share is not built: **[OPEN Q-19]**.
- **S7.** `expected_monthly_income` is writable over the API by any authorised client. Afloat has no
  knowledge of what writes it.

> **Q-03 resolved (2026-09-13): start fresh.** Import is planned as a real, template-driven feature
> (§4.1), not built for MVP and not faked with a one-off script. The consequence is accepted
> knowingly: the first Monthly Budget has no historical anchor, and S5's share-of-income proposal is
> the only grounding it gets.

### 5.3 Categories and Pockets

- **S8.** A Category has a name and a `bucket` (`daily` | `commitment`; in the UI its **Kind**), chosen at creation
  and **switchable** (#312): `PATCH /categories/{id}` takes `bucket`, alone or with the other properties, and a
  switch re-reads the Category **in every Budget Period at once, the past ones included**: its allocation moves
  between the Commitments Budget and the Daily Pool's Unallocated, and its Expenses between the daily bucket's
  spend and the Commitment's `paid`, so every figure (Daily Pool, pace, State, Commitments) of every Period
  follows. Nothing is rewritten, so **Undo is switching it back**; a switch is never refused for what it does to a
  figure, asks no confirmation, and is not "from this Period on" (that would need a Kind per Period, which
  Afloat deliberately does not freeze: past figures are read from today's records, and any edit is reversible,
  CONTEXT §Recalculation). Its **allocation is a value of each Budget Period's Budget**, not a property of the
  Category: **optional for both Kinds** (#312 ruling 4). A Commitment can be created with none and its allocation
  cleared (`null`); **a Commitment with none reads as Rp0** in the Commitments Budget, and zero is an allocation.
  A Category's name is unique among the Household's Categories that are not deleted, across
  both buckets (the rule of S10). Any member may **rename** a Category and **deactivate** or
  reactivate it (S2, S10's rules): neither touches an allocation or a figure, and a deactivated
  Commitment keeps reducing the Daily Pool until its allocation is set to zero or none. A Category's allocation
  is changed through the Budget, in **the Budget Period written only**, the current one unless a **past
  Period** is named (`PATCH /budget?period=`, #172 ruling 11): every other Period keeps what it held
  (nothing cascades), and the Periods that follow carry it forward as it stands when first read (S12). A Category can be
  **deleted** and **put back** (the Undo of a delete), a soft delete as a Pocket's (S10). A delete takes
  the Category out of every figure of the **current** Period at once and writes no allocation. **Undo
  means "as if it was never deleted"**: a put-back within the Period it was deleted in brings the figures
  back exactly, and a Period that was first read while the Category was deleted did not carry it
  forward, so the put-back gives the Category the allocation that carry-forward would have given it (its
  allocation as it stands in the nearest earlier Period that holds one for it, S12). A Category whose
  allocation there was "none", or that never had one, comes back with none. A Category that **any other Budget Period holds an
  allocation for**, or that **any Expense, live or in the Recycle Bin, references**, cannot be deleted
  (`409 CATEGORY_IN_USE`, one code for both): it is part of the Household's record, and
  **deactivating** it is the way to retire it. Only the current Period's own allocation never blocks a
  delete. (Deleting a Category in use is #313, not yet ruled in.)
- **S9.** Monthly Budget is authoritative. Category allocations are advisory and need not sum to it.
  The difference is surfaced as **Unallocated**, positive or negative, without being treated as an
  error.
- **S10.** A Pocket has a `pocket_display_name` (at most 60 code points, trimmed, unique among the
  Household's Pockets that are not deleted, active or inactive, compared case-insensitively) and is
  active or inactive. Any member may change them (S2). A Pocket may be **deactivated** (kept in
  history, not offered at capture, reversible) or **deleted** (gone from the UI, undoable from a
  toast, and refused while any Expense, live or in the Recycle Bin, references it: `409 POCKET_IN_USE`,
  answered by deactivating it). Neither act touches an Expense. **A
  Household always keeps at least one active Pocket** (R1 of #140): founding creates the first, and a
  delete or a deactivation that would leave none is refused, `409 LAST_POCKET` (deleting an inactive
  Pocket, and a repeat delete of a deleted one, are unaffected).
- **S11.** Pockets hold no balance. There is no transfer entity, and top-ups are not Expenses. The
  capture UI must make this hard to get wrong. **[OPEN Q-08]** — UI mechanism only, no schema impact.
  No speculative `kind` enum on Pocket: nothing in a Pocket's behaviour differs by type, so there is
  nothing for one to carry.

### 5.4 Period rollover

- **S12.** On the first day of a new Budget Period, the Household's Budget (its Monthly Budget and its
  Category allocations) carries forward from the previous Period unchanged, unless a recurring default
  is set **[OPEN Q-17]**. "Previous" is the nearest earlier Period that holds a Monthly Budget or an
  allocation, else the nearest later one, and the copy is taken as it stands. Categories
  themselves are the Household's and are not per Period.
- **S13.** Rollover is silent, and **lazily materialised on first read of a Period** — never a
  scheduled job. That keeps a scheduler out of the backend, avoids leader election if more than one
  instance ever runs, and keeps the conformance suite purely HTTP instead of growing a hand-maintained
  background-jobs section. **Q-09 resolved (2026-09-13).** **Narrowed on 17 Dec 2026 (#243, G5):** the
  backend gets **one scheduler, for Backups only** (`docs/adr/go/0007`), so the first reason above is now
  about rollover alone; rollover stays lazy, and no job ever writes a Budget, a Period or a figure.
  **The only read that writes is the current
  Period's first read** (#172 ruling 9, clarified 1 Dec 2026): a read that names a **past Period** (`GET
  /dashboard?period=` and `GET /budget?period=`), a gap included, never brings it into being, `HEAD` too,
  so a Period nobody set a Budget for stays a gap and reads as having none. **A write does:** `PATCH
  /budget?period=` on a gap brings it into being, carrying the nearest earlier Period's Budget forward as S12
  says and applying the change to that copy, in one transaction (#172 ruling 11).

## 6. Expense capture

The ten-second target (G2) is the constraint every decision here answers to.

- **E1.** Capture is reachable in one tap from a cold app open: the raised centre tab of the bottom
  bar, the app's one verb tab. The app opens on the dashboard (§7), not on capture (Q-11, reversed
  2026-11-24).
- **E2.** Required to save: **amount only**. Every Expense has a Pocket, and capture is never gated by
  it: a Household always keeps an active Pocket (S10, `409 LAST_POCKET`), so there is always one to
  default to. Category and description may be left empty, and the date has a default.
- **E3.** Defaults: `occurred_on` = Today, which the **server** resolves when it is left out (the
  writer's own `time_zone` and the Household's `day_starts_at`; the client derives no Period Day, and
  reads `today` from `GET /me` only to highlight a date picker); Pocket = the Pocket of the Household's
  most recent live Expense whose Pocket is active, derived on read and offered as `default_pocket_id`
  on `GET /pockets` (Q-21, #140 R3); Category = empty. Ownership = Joint. The Ownership control
  appears once the Household has a second User (or when an Expense is already SoleOwner) and nowhere
  else: not the list, the Recycle Bin or Home.
- **E4.** An uncategorised Expense is valid, counts toward the daily bucket, and is surfaced in a
  "needs a category" list for later. Capture first, organise later.
- **E5.** Every field is editable after the fact, with no exception path and no confirmation friction.
- **E6.** Deletion is soft, mirroring Balances (ADR-0007). A Recycle Bin makes deletion recoverable;
  hard delete is not a UI feature. The Recycle Bin is Expenses only and never empties (Q-23, R11):
  `DELETE /expenses/{id}` is immediate and `POST /expenses/{id}/put-back` its Undo, offered with no
  refusal on what the Expense references, and the bin is `GET /expenses?deleted=true`. **One exception:**
  a Restore (#243, G7) replaces the Household's rows with the Backup's, so afterwards the bin holds what the
  Backup's bin held.
- **E7.** Amounts may be negative, representing a refund with no recorded original. Zero is invalid:
  `CHECK (amount <> 0)`. **Q-07 resolved (2026-09-13).**
- **E8.** `occurred_on` may be in the future. See `CONTEXT.md` for the effect on figures.
- **E9.** The Expense `id` is **client-generated (UUIDv7)** and create is **idempotent** on it. See
  §8.3 — this is the offline-readiness contract, and it is required in MVP even though the queue is
  not.
- **E10.** `captured_at` is recorded separately from `occurred_on`.
- **E11.** The Expenses list can be filtered by Category, Pocket and Budget Period, singly or
  together, and the filter is applied **on the server** (query parameters on `GET /expenses`), so a
  filtered list pages like the unfiltered one. A Daily or Commitment row on Home opens the list
  filtered to that Category and the Period Home is showing, so its rows add up to the figure tapped.
  The Period is named by its `year_month`, as `GET /dashboard` takes it (`period`), and the server
  derives its window; the client derives no date. A filter informs:
  it hides nothing from the figures and changes no total (**the maintainer's ruling, 15 Dec 2026**,
  #192; Uruni's history filter is the UI precedent).
- **E12.** The Expenses list can be **searched** (**the maintainer's ruling, 16 Dec 2026**, #309;
  Uruni's ADR-032 "Lists: paging and search" is the precedent). A search field is always visible at
  the top of the list, above the filter summary. The search is **on the server** (`q` on
  `GET /expenses`): a paged list is never filtered on the client, so it pages and combines with E11's
  filters exactly as they do, hides nothing from any figure, and leaves `uncategorised_count` alone.
  An Expense matches when the text is **contained**, case-insensitively, in its description, its
  Category's name, its Pocket's name or (a `sole_owner` Expense) its owner's display name, or when
  the text is all digits and is the Expense's **exact amount in whole units**: "50000" finds
  Rp50.000. The case fold is **ASCII only**, a stated limit and not a bug. `q` lives in the URL
  (`?q=`), input is debounced, and offline shows the offline state, never "no results".
  **Confirmed by the maintainer, 16 Dec 2026:** an all-digit text matches the amount in **either
  sign**, so a refund of Rp50.000 is found by "50000"; and `q` is trimmed, empty after trimming is no
  search, and it is at most 100 code points (more is `VALIDATION {field: q, rule: max}`; the rule is
  `max`, as `limit` and the name fields use it, not the `max_length` the issue sketched). The
  Recycle Bin is not searched: a `q` beside `deleted=true` that is not empty once trimmed, of any
  length, is `VALIDATION {field: q, rule: invalid}`, as every filter is.

## 7. Dashboard

The first screen answers the core question with no navigation.

- **D1. Hero: Left to Spend Today.** One number, dominant. It is the server's figure, shown toward minus
  infinity at the currency's own minor unit (whole rupiah for IDR: `203448.2758` reads `Rp203.448`,
  `-0.5` reads `-Rp1`), so it never reads as more than the Household can spend. There is no larger
  display unit: the Rp1.000 floor was dropped on 2026-11-26 (it entered in Draft 1's synthesis and
  has no recorded rationale). Negative is shown as negative, not clamped, and neutral. It sits
  in the disc of Home's **dial** (ruled 28 Nov 2026): one card whose ring is the Period (D8) and
  whose disc carries the figure in its top three quarters and the sea in its bottom quarter (D2).
- **D2. State.** One of Afloat / Drifting / Taking on water, **shown as a boat on the dial's sea**
  (ruled 28 Nov 2026, replacing R12's name-only State): the sea holds the bottom quarter of the disc
  whatever the State, and the boat sits in it at one of three fixed depths, the whole hull showing
  when Afloat, the water nearly over the deck when Drifting, and only the cabin and mast above it
  when Taking on water; the waves are a little rougher at each step. The sea and the boat settle as
  Home opens and are then still. The State's name is for screen readers; on screen the boat is the
  reading, beside the numbers and never instead of them. No colour and no sentence about it. Shown
  whenever the server sends a State, and no boat and no sea when it sends none (fully committed,
  where there is no pace to read). While the warm-up pins it, and on day one, it reads plain Afloat
  (Q-05, R13). The maintainer ruled that the low boat stands for Taking on water as it is, against
  `VISION.md` §4's reason for refusing "Sinking", on 28 Nov 2026.
- **D3. Pace, in plain language.** "Rp420.000 surplus against the target", not a signed delta: the whole
  amount through the one money formatter, half-up, no abbreviation and no sign character. **A surplus
  means under-spent** (Trajectory Variance above zero, less spent than the target line) and **a deficit
  means over-spent** (below zero); an amount that shows as zero reads **"Even"**, never "Rp0 deficit",
  and no word carries a direction ("ahead" and "behind" read both ways; retired 16 Dec 2026, #186),
  so the words are chosen from the amount as shown and not from the raw sign (R8, 2026-11-27). The
  amount is shown only while the server sends the variance: not on a Period's first day, when nothing
  has settled, where both pace rows keep their place and read "Starts tomorrow" (1 Dec 2026, so no row
  shifts between day one and day two), and not while fully committed, where both rows are left out. The basis is money first; **the pace in days** (Buffer Days, the server's `buffer_days`) follows it as its own row, at one decimal, half away from zero, "Even" when it shows as 0.0 (29 Nov 2026, overruling R7), as "2.3-day surplus" or "2.3-day deficit".
  Indonesian wording is `CONTEXT.md`'s id-ID table (Q-10's pace words replaced 16 Dec 2026). **Where:** a
  "Pace" row on the hero's Figures face ("Rp420.000 deficit", "Rp420.000 surplus", "Even"; 29 Nov
  2026), and the full sentence names the chart for a screen reader (D5).
- **D4. Baseline beside the adaptive figure.** **Today's allowance** is what the hero is out of,
  a line under it ("of Rp312.500"), left out when the allowance is zero or less, since "of" nothing
  or of a debt says nothing. The **Baseline** is on the hero's Figures face (D8), so an inflated allowance
  reads as borrowed from the Household's own future rather than as found money; one name each, and
  no sentence about borrowing. No cap (Q-04). **In fixed mode** the allowance is the baseline, so
  there is no Baseline figure, chosen from the Household's `allowance_mode` and never by comparing
  amounts (the two are also equal in adaptive mode on day one). While fully committed there is no
  Baseline, with no wording about it. Both allowance figures are rounded as D1's hero is.
- **D5. Cumulative chart.** Target line versus actual line for the Period. The target line is
  straight, from the Budget in force (the Period's one Budget), so a Budget change redraws the whole line
  and leaves no kink (`CONTEXT.md`, #172). Today is drawn as in-progress. **On the
  wire** (`GET /dashboard`'s `chart.points`, #155 PR 8): one point for each day of the Period, first to
  last; both figures are cumulative and read at the **end** of the day, so the first point is one day's
  worth; `target` is the same straight target line, clamped at zero, the Trajectory Variance and the Baseline
  are read from, half-up at four decimals (the chart and the pace cannot disagree), flat while the
  Household is fully committed (the chart is still there); `actual` is the daily-bucket spend through
  that day (a Commitment's never in it), present up to and including Today and absent after, so a
  future-dated Expense is on no point before its date; `in_progress` is `true` on Today's point only.
  The chart is the hero's **third face** (29 Nov 2026), after the dial and the figures (D3, D4, D8):
  the faces loop, swiped between either way or picked by a dot each, and Home opens on the dial;
  there is no separate chart section. It is two lines drawn by `recharts`, a lazy chunk, named for a screen reader by the
  pace sentence and followed by a visually hidden table of the same points; line style and not colour
  tells the lines apart (D9, §9).
  **Include Commitments** (18 Dec 2026, issue #306) is one checkbox, remembered on the device in local
  storage (no money, nothing sent), unticked by default, under both chart faces. It is a **layer toggle**:
  it adds to the daily layer and never takes it away. Unticked the chart is as above. Ticked it draws
  **four lines**: the daily target (the diagonal) and the daily actual, as unticked, and beside them the
  Monthly Budget as a flat line and **All spending** (CONTEXT.md: both buckets) as an actual, each with
  Today treated as the daily actual's is. The four are told apart by style (D9): the daily target dashed,
  the Monthly Budget dotted, both muted; the daily actual solid and 2px in the primary colour, All spending
  a wide (5px) muted band drawn under it, so weight tells the two actuals apart and the daily line rides the
  band wherever no Commitment is paid. With no Monthly Budget to hand the chart stays the two daily lines. The chart is named
  by the pace sentence whichever is ticked. The **bar face** is the hero's **fourth**, after the chart
  (dial, Figures, chart, bars, still a loop): one bar for each Period Day up to Today, the day's own
  spending, a refund day drawing below the zero line and Today's bar marked in progress as Today's point
  is. Unticked each bar is the daily bucket's spending; ticked it is **stacked**, the daily segment (solid) and the
  Commitments' segment on it (striped, as an empty share bar's track, so pattern and not colour alone tells
  them apart) (a negative segment stacks below zero on its own), and a tooltip and a hidden
  table that give the day's daily, Commitments and All spending. The flat line at the Baseline Daily
  Budget is there ticked or not, where the Figures show a Baseline (none while fully committed, and none
  in Fixed allowance mode, which has no Baseline). The server sends every series (N5a): each point also
  carries `actual_all`, `day_spent`, `day_spent_commitments` and `day_spent_all` (present exactly where
  `actual` is; `day_spent` plus `day_spent_commitments` is `day_spent_all`), and the flat line is
  `period_total.monthly_budget`, so the client derives nothing. **State, Trajectory Variance, the pace and
  the baseline read the daily bucket alone**, whatever is ticked.
- **D6. Commitments panel.** Planned versus paid, and what is still due, **per Budget Period**
  (Q-20's interim answer, R16): a section of Home, **Commitments**, after Daily spending and before
  Pockets (1 Dec 2026, replacing "after the chart and before By Category"), of one row for each live Commitment Category (active or
  inactive), in the Category list's order; **the totals row that headed it moved to the Totals section** (D7, 18 Dec 2026). A row has the allocation in force, what has been
  **paid** (the live Expenses of the Category dated in the Period and on or before Today, a
  future-dated one not paid until its day) and what is **still due**, their difference, signed and
  never clamped. A row reads "<paid> / <allocation> (<percent>)" and draws the share as a bar (as
  D7's rows, ruled 28 Nov 2026), with no words about the figures: the still due is on the wire and
  not on screen. A Commitment with no allocation reads as an allocation of zero (#312 ruling 4). **A past Period lists a
  Commitment that holds an allocation or has an Expense in it** (#312 ruling 5, reversing #172 ruling 12), so money
  never drops out of that Period's figures. Separate from every daily figure:
  a Commitment's Expense is in no figure of the trajectory. A Commitment that recurs over more than
  one Period (an annual tax) is read like any other, so the Period it is paid in shows the whole
  payment and the others show it unpaid: **accepted until the plan object (§12)**. With no live
  Commitment Category the section says what will appear.
- **D7. Category and Pocket breakdowns.** Two sections of Home, **Daily spending** (first after the
  hero) and **Pockets** (last), each a list of rows (retitled from "By Category" and "By Pocket",
  1 Dec 2026). Daily spending lists the **Daily Categories** (active or inactive) that have
  spending or an allocation in force, and one row for the spending no Category classifies
  (an uncategorised Expense is Daily); a Commitment Category is not in it and appears in D6 alone,
  so every Category is on Home once. Pockets lists every Pocket with spending, over the Expenses
  of **both buckets** (a Pocket is where money went). A row shows what was **spent** and, where its
  Category has an allocation in force, **"<spent> / <allocation> (<percent>)"** and a **share bar**
  (ruled 28 Nov 2026): the percent whole and toward zero, so 100% shows only once the whole is
  spent, and absent against an allocation of zero; the bar's track runs to 125% with a tick at
  100%, and the share past 100% wears the attention colour. Nothing else is derived from the pair
  (no difference), so "variance" is met by the figures side by side, and Trajectory Variance (D3)
  stays the one variance. Spending counts as the actual line
  does: live Expenses dated in the Period and on or before Today, in both lists, so they add up the
  same Expenses. Rows are ordered by spend, largest first, then by id, declared on the server; the
  uncategorised row follows any row it ties with, and never links to "Needs a category". An
  inactive row wears the muted title and the "Inactive" badge. A section with no row says what will
  appear. Over-allocation is presented as information, never as a violation. **A Totals section** (ruled
  18 Dec 2026, issue #332) sits directly under the hero, before Daily spending, one card of three rows in
  D6's form, **"<spent> / <whole> (<percent>)"** over a share bar and never a link: **Daily spending**
  against the Daily Pool (the Monthly Budget less the Commitments Budget, not the Categories'
  allocations, which may fall short of it; spending counted as the actual line counts it, so it equals
  the Categories' rows and Today's `actual` on the chart), **Commitments** (paid against the
  Commitments Budget, D6's figures) and **All spending** (both buckets against the Monthly Budget).
  Where Commitments are not shown the card holds All spending alone. The section is absent while the
  Period has no Monthly Budget, and has no empty state. Each figure is on Home once, so Daily
  spending, Commitments and Pockets are plain lists. The Totals are display lines and nothing more: no
  pace, no effect on Trajectory Variance or the State, nothing in the hero. The server sends them
  (`daily_total`, `period_total` and D6's `commitments`), and a past Period's are that Period's own.
- **D8. Remaining Daily Pool and Days Remaining**, as supporting figures: the Remaining Daily Pool
  on the hero's Figures face after the Baseline, and Days Remaining as the dial's ring. The ring has a
  tick for each day of the Period, a thin arc for the days gone by with a marker at Today labelled
  "<n> days left", and a thick arc for the share of the Daily Pool spent, labelled "<percent> spent",
  whose part past the whole laps the ring again in the attention colour, as a share bar does past
  100%; the two labels curve along the ring and run away from each other, so they never overlap.
  **Both figures are the server's** (ruled 16 Dec 2026, #187 and #295): the percent is
  `trajectory.spent_share` (a past Period's, `outcome.spent_share`), the **Spent Share** of
  `CONTEXT.md`, and the arc from the Today marker into Today's slot is `trajectory.today_elapsed_share`, **Today Elapsed**,
  the share of Today gone by at the server's clock in the Household's time zone (a 23- or 25-hour
  day is a share of its own length). The arc is drawn from the whole percent, so it and its label
  never disagree (at most 1% short); the marker moves when the dashboard is read again, never on a
  timer. The Spent Share is absent while the Daily Pool is zero or below (no ring to fill); Today
  Elapsed is present whenever there is a trajectory, fully committed included.
  The Remaining Daily Pool is
  `P' − S_settled` (`CONTEXT.md`): what the Available Pool still holds after the spending that has settled
  before Today, the number the adaptive Today's Allowance is made of, so it reconciles with the Days
  Remaining and the allowance beside it. "Remaining Budget" was the scratch draft's name for it; Budget is the whole plan, so
  the name is retired (Q-26).
- **D9. No gauge chart.** The dial (D1) is not one: its ring is the Period and the Daily Pool's
  share, both said in words on it, and its sea and boat move in three fixed steps, one for each
  State, never with a figure.
- **D10. Past Periods** (#172, rulings 5 to 12, and ruling 9 as clarified on 1 Dec 2026). Home can show
  a **past Period** (never "closed", never "month"), named by `period=YYYY-MM` on `GET /dashboard`:
  the Period that starts in that calendar month, cut by the Household's current `period_start_day`.
  Every Period from the first with a Monthly Budget to the current one can be named, a **gap** (no
  Monthly Budget) included; the server sends the list and every Period's dates. A past Period has no
  trajectory; its **outcome** is read with every day settled (`V = P − S`, no warm-up), with its Daily
  Pool and settled spend, and its chart, breakdowns and Commitments are that Period's. Naming a past
  Period or a gap never writes: the only read that writes is the current Period's first read (S13).
  The selector on Home (built and ruled 2 Dec 2026, #172 B-view frontend; a liquid-glass pill,
  `docs/agents/ui-conventions.md`) names the Period in the URL as
  `?period=YYYY-MM`. **Editing a past Period** (ruling 11; the backend is built, the screen follows) is an
  ordinary write to `PATCH /budget?period=YYYY-MM`, answered with that Period's Budget: it overwrites that
  Period's own row, brings a gap into being, is refused before the first Period with a Monthly Budget, and
  changes no other Period, the current one included (no cascade).

> **Q-11 resolved (2026-09-13), reversed (2026-11-24): the dashboard is the launch surface.** The
> 2026-09-13 ruling made capture the default route on mobile. The maintainer reversed it on
> 2026-11-24, following Uruni (ADR-032): the app opens on the dashboard, whose first screen answers
> the core question with no navigation (§7), and capture is one tap away as the bottom bar's raised
> centre tab (E1). A capture returns to the dashboard after a save. Notifications stay out of scope;
> the service worker does app-shell caching only, and web push slots in later without redesign.

## 8. Non-functional requirements

### 8.1 Tenancy and data

- **N1.** Belt-and-suspenders tenancy: every query touching Household-scoped data filters
  `household_id` **in SQL**, not only in middleware. Mirrors Balances.
- **N2.** Monetary values are exact to four decimals and serialised as **strings** on the wire, at
  exactly that scale; the wire mirrors Balances (ADR-0011). Stored as an integer scaled by 10^4, at
  most 12 integer digits and 4 decimals (`999,999,999,999.9999`), replacing `DECIMAL(20,4)`
  (`docs/adr/go/0006` R1, ruled 8 Dec 2026, built with the engine swap, §13 2026-12-10).
- **N3.** Every monetary value carries its `currency` even while the UI is pinned to the reporting
  currency. The exceptions are the Household's plan, which has no `currency` column and is denominated
  in the Household's `reporting_currency`: `households.expected_monthly_income`, the Monthly Budget
  (`monthly_budgets.monthly_budget`) and a Category's allocation (`allocations.allocation`). A plan is
  what reporting-currency spend is compared to (Q-16), so a per-row currency could only disagree with
  the Household's; changing `reporting_currency` relabels these amounts without converting them. A
  **derived figure** is no stored row and has no `currency` of its own either: the answer that carries
  it states one for all of them, `Dashboard.currency`, the Household's `reporting_currency` as read in the
  same snapshot as the figures (#155).
- **N4.** Soft-delete everywhere. Hard delete is not exposed. **One exception:** a Restore (E6, #243 G7;
  `docs/adr/go/0007`) replaces the restoring Household's rows in six tables with the Backup's, and never
  deletes a User or the Household.
- **N5.** No stored aggregates or derived snapshots in MVP. Every figure recomputes on read.
  **[ASSUMED]** — acceptable at single-Household data volumes; revisit if it stops being true. A Backup's
  totals block (#243, D6) is not an exception: it is a proof inside the file, checked during a Restore, never
  stored in the database and never shown as a figure (the maintainer confirmed, 17 Dec 2026).
- **N5a.** **Trajectory is computed server-side.** The client formats for display but derives
  nothing. (It rounds the allowance figures toward minus infinity and every other figure half-up,
  at the currency's minor unit, on the digits of the server's string; that is formatting, not
  arithmetic. The one exception is D6's and D7's share of an allocation, a whole percent worked
  out on the digits and drawn as a bar, ruled 28 Nov 2026: a ratio of two wire figures for display,
  never a figure the trajectory reads. The dial's "<percent> spent" (D8) was a second such exception,
  Today's `actual` over the last chart point's `target`, worked out in the client; **it is resolved
  (ruled 16 Dec 2026, #187 and #295)**: the server sends it as `spent_share`, and the arc from the dial's
  Today marker as `today_elapsed_share`, so the exception is again only D6's and D7's per-row share, and
  `Chart`'s statement that the client derives no figure from the points is true again.) One source of truth. `contract/testdata/trajectory.json` carries the `CONTEXT.md`
  reference rows as a fixture the backend's unit tests read.

### 8.2 Contract

- **N6.** `contract/openapi.yaml` is the single source of truth; the backend satisfies it and the
  frontend generates its types from it.
- **N7.** A single error envelope, following the Balances ADR-0027 shape. It carries **codes, not
  messages**; the frontend owns every user-facing string except the text of a mail, which the
  backend owns (`docs/adr/go/0009`).
- **N7a.** The contract is **hand-written and authoritative**; the Go and TypeScript artefacts are
  generated from it and CI checks they are in sync. This is contract-first, unlike Balances, which
  is code-first — that tooling cannot be lifted across.
- **N8.** `backend/internal/migrations/` is canonical: hand-written goose files, embedded in the binary
  and applied on boot; see `BOOTSTRAP.md` §7.
- **N8a.** One database, a SQLite file the app owns (**ruled 8 Dec 2026**, `docs/adr/go/0006`, `draft`).
  A single container is a deployment shape and nothing more: several Households may share an instance,
  and N1 stands. *Written ahead of the code (§13, 2026-12-08); the code has since landed (§13, 2026-12-10
  and 2026-12-11).*

### 8.3 Offline readiness

The offline write queue is **out of MVP**. The contract that makes it cheap to add is **in MVP**,
because retrofitting it is a contract change plus a migration. On top of these four
rules the queue is **not** a frontend-only change: `captured_at` is server-stamped and an absent
`occurred_on` is the server's Today (N12, E3), so a queue also needs a client-sent `captured_at`
and a cached server Today (`today` on `GET /me`), both additive:

- **N9.** Client-generated UUIDv7 Expense ids (E9).
- **N10.** `POST /expenses` is idempotent on the client-supplied id and safe to replay.
- **N11.** The create payload is fully self-describing — no server round-trip is required to compute
  defaults before a write. Capture must never depend on the server telling the client the current
  allowance or a default Category.
- **N12.** `captured_at` distinct from `occurred_on` (E10), and **stamped by the server, never sent**
  (#140 R5): a device's clock would skew the figures derived from it (G3). With writes online-only
  there is no queued Expense that lands hours later, so nothing yet needs the client's capture time. A
  future queue sends it, additively (the readiness contract is the id, the replay-safe `POST` and the
  two dates being separate columns), and sends the date it chose, from a server-supplied Today.

### 8.3a Internationalisation

- **N12a.** **en-GB and id-ID from day one**, both locale files real, i18next, matching Balances.
  Beyond avoiding a week of string extraction later, this is a product gate: whether the nautical
  state vocabulary survives translation into Indonesian must be known **before** the brand session
  builds an identity around it. Q-10 answered it (§11).

### 8.4 Client

- **N13.** Mobile-first. Capture is designed for a phone at the point of sale; the dashboard is the
  richer large-screen view.
- **N14.** Installable PWA with an app-shell service worker. Reads may be served stale from cache;
  writes require connectivity in MVP and must fail visibly rather than silently dropping.

## 9. Brand and visual identity

Not started, and correctly sequenced **after** the State model — palette and mark are downstream of
what the three States mean. Scoped as a dedicated follow-on session producing an ADR plus
`docs/brand/`, following Balances' precedent: assets **generated from a script**, never hand-drawn in
a design tool, so the set is reproducible.

**Base palette chosen ahead of the session (2026-11-22): Shallows**, sky blue over warm sand, from the
four-palette study, with **Plus Jakarta Sans** as the UI typeface (Uruni's; it replaced Figtree on 28 Nov 2026; self-hosted variable `woff2`, SIL OFL 1.1, no
runtime fetch). Both are tokens in `frontend/src/styles/theme.css` only. The three State colours, the
wordmark's typeface, the mark and every other deliverable below stay the session's; the study's
provisional State pills are a red/green good-bad pairing, which the first constraint below rules out.

Constraints inherited from the domain, to be honoured by whatever is designed:

- **No red/green good-bad pairing.** Overspending is not a moral failure and Afloat does not colour it
  as one. Colour-blind safe throughout.
- **No currency symbol in the mark** — the schema is multi-currency-capable even where the UI is not.
- **Culturally neutral**, Indonesian retail context.
- **The waterline is the identity** (`VISION.md` §4). No mascot.
- Must survive at 16px, and must degrade to a single line of colour in a dense list row.
- Light and dark, matching Balances' theme discipline.

Deliverables for that session: concept, palette (including the three State colours), wordmark, glyph,
favicon, app icon, social card, `docs/brand/logo.md`, `gen.py`, `make brand`.

> **[OPEN Q-12]** There is an **Afloat Budgeting** app on the App Store and a **Keep Afloat**. Not a
> blocker for a self-hosted household tool, but it affects domain availability and how the repo reads
> as a portfolio piece. Confirm the name before any brand work begins — a rename after the identity
> is generated is the expensive ordering.

## 10. Explicit non-goals

Restated here because each was raised and rejected on purpose, and each will be proposed again:

- Blocking, gating or warning-before-spend. Afloat informs.
- Streaks, scores, badges, or any adherence metric.
- Reconciliation of Pockets against real balances.
- Detecting missing or unrecorded money. That is the Balances residual's job.
- A "close the period" ritual or any approval workflow.
- Double-entry, immutable events, or compensating entries. Refunds are edits.
- Any Afloat-side knowledge of Balances.

## 11. Open questions

Struck as resolved on 2026-09-13, each recorded in place above and in `BOOTSTRAP.md`: **Q-01** no
telemetry · **Q-02** local auth, credentials in their own table · **Q-03** start fresh, Import planned
· **Q-07** negatives allowed, `CHECK (amount <> 0)` · **Q-09** lazy rollover, no scheduler (narrowed 17 Dec 2026: Backups have one, S13) · **Q-11**
capture is the launch surface (reversed 2026-11-24: the dashboard is) · **Q-12** name kept.

Raised and answered in the Expenses grilling on 2026-11-24 (issue #140), so never open here: **Q-21**
the default Pocket is the last used, by `captured_at` (R3) · **Q-22** every Expense has a Pocket, and a
Household always keeps an active one (R1) · **Q-23** the Recycle Bin never empties (R11; a Restore replaces it with the Backup's, #243 G7) · **Q-24**
Ownership is stored and on the wire (R6); its control ships with invitations, shown once the Household
has a second User (superseded 2 Dec 2026) · **Q-25** every spend figure is bounded by
the current Budget Period (R13).

Answered in the dashboard rulings on 2026-11-26 (issue #155), each recorded in `CONTEXT.md` and in
§13: **Q-20** (interim, PR 9) D6 reads a Commitment per Budget Period, and the annual-payment
distortion (the paying month shows the whole payment, the other months show it unpaid) is accepted until
the plan object (R16) · **Q-04** no cap on the displayed allowance; Today's allowance and the Baseline are shown as a
pair, one figure in fixed mode, and the pair is the mitigation (R10; PR 5) · **Q-06** two situations, two names: **fully committed** (the baseline in force is zero, so no
State, baseline or variance, and a fixed-mode allowance is 0) and **Available Pool used up**
(`P' − S_settled ≤ 0`, read by the hero as it is, the State computed as usual), independent of each
other, with no sentence or flag by default (R4) · **Q-27** (raised and answered in the grilling, so
never open) `V = T(e) − S_settled` on the target line; Buffer Days, the thresholds and a
fixed-mode allowance use `B`; the slope clamped at zero; `P' = P − max(S_future, 0)` (R2, R3);
**the target line is straight since #172 (ruling A): a Period has one Budget, so the
kinks, the consequences R2 accepted for them (a raise does not cure an overspend already incurred, a hair
trigger just above a clamp) and the clamp's first-segment rule are gone, and the consequences of a
redrawn line are in `CONTEXT.md` §Mid-period Budget changes** · **Q-26** (raised and answered in the grilling, so never open) D8's money
figure is `P' − S_settled`, the number Today's Allowance is made of, frozen through Today, signed, with
Commitments left out as in every daily figure; it is named the **Remaining Daily Pool** and sent as
`remaining_daily_pool` (R6) · **Q-05** the warm-up stays 3 settled days, pinned by a test that holds
`DefaultParameters()` to `contract/testdata/trajectory.json`; the State reads plain Afloat while it is
pinned and on day one, with no distinct "getting a read" presentation (a fourth State by the back door), and
`warming_up` is not on the wire (R13; PR 6) · **Q-10** (ruled at PR 6's phone preview, 27 Nov 2026) the id-ID State names are *aman*, *bocor* and *nyaris tenggelam*: "nearly sinking", never *tenggelam*, which is terminal (VISION §4's "Why not Sinking"); the pace words were *di depan laju*, *di belakang laju* and *sesuai laju*, replaced on 16 Dec 2026 by *surplus* / *defisit* / *pas* (#186, D3).

| # | Question | Blocks |
|---|---|---|
| Q-08 | What UI mechanism actually prevents top-ups and ATM withdrawals being recorded as Expenses? Copy alone will not do it. | Capture |
| Q-13 | Cash discipline. Every cash spend must be recorded individually or the Cash Pocket silently under-reports. Is a periodic "cash reconciliation" adjustment Expense worth the conceptual cost? | Post-MVP, probably |
| Q-14 | **Erasure.** (Split on 17 Dec 2026: **backup and restore are resolved** by issue #243 and `docs/adr/go/0007`, §4 In, and are no longer open here. The 8 Dec 2026 note stands for what it said: the move to SQLite does not answer erasure.) Balances has a GDPR-style erasure path. Afloat holds spending data, which is arguably more sensitive. Defer, or parity from the start? **Whatever the answer, it has to reckon with the copies a Backup makes:** a Backup holds soft-deleted rows and members' names and emails, and off-site storage is append-only (Afloat never deletes anything remote), and a Backup mailed to a Member (`docs/adr/go/0009`) sits, encrypted, in that Member's mailbox and wherever the mail passed, where Afloat can neither find nor delete it, so an erasure that touches only the live database leaves copies behind. Until an in-app Backup ships (#243), the backup is a documented file-copy recipe and there is no engine exit ramp (`docs/adr/go/0006`, R4 and R5). | Post-MVP scope |
| Q-15 | Does a Household ever need more than one Budget Period shape — e.g. a weekly view for the daily bucket? | Post-MVP |
| Q-16 | Multi-currency: exchange-rate source, which date's rate applies, how the trajectory sums mixed currencies. | Post-MVP, planned |
| Q-17 | What is the recurring default? S12 and §4 say a new Period copies the previous Period's Budget "or uses a recurring default", and no document defines it. Three readings: (a) a Household-level standing Budget that rollover uses *instead of* the previous Period, so a one-off December does not carry into January; (b) a per-edit choice, "this Period only" or "from now on"; (c) nothing beyond the carry-forward itself. The maintainer leans to (b). #131, once designed with it, is closed: an edit always applies to its whole Period (2026-11-30, §13), so (b) is now only about what reaches later Periods. Until it is answered a new Period only copies forward. | Period rollover |
| Q-18 | **Answered in part, 2026-11-30 (#172): a past Period can be seen and its Budget edited; planning a future Period stays open.** Does a Household ever need to see or plan the Budget of a Period other than the current one? **`GET /dashboard` can read a past Period as of 1 Dec 2026** (B, view), and **`GET /budget` and `PATCH /budget` take `period` as of 2 Dec 2026** (B, edit, backend; the screen waits for B, edit, frontend). | The Budget screen, Home; future Periods post-MVP, probably |
| Q-19 | What share of `expected_monthly_income` does S5 propose as the first Monthly Budget? S5 says "a share of" it and names none, so the proposal is not built. | Onboarding (S5) |
| Q-20 | **Answered, interim, 2026-11-27 (#155 R16, PR 9): D6 reads per Budget Period, and the annual-payment distortion below is accepted until the plan object (§12).** The cycle reading stays open and post-MVP. **Narrowed 2026-11-27 (#155 R14): D7 no longer reads a Commitment at all**, since it lists Daily Categories and Pockets, and a Pocket's spend is the same whatever the cycle. The question stays open for D6 alone. Do D6 and D7 read a Commitment that recurs over N months (an annual tax, a yearly premium) per Budget Period or over its cycle? Allocating a twelfth each month already shrinks the Daily Pool in the idle months, and the payment never touches a daily figure; but read per Period, the month it is paid shows 12× its allocation and the other eleven show it unpaid. A cycle reading ("Rp1.800.000 set aside over 12 months, Rp1.800.000 paid in March") needs a cadence and a due month on the Commitment, which settles: where the remainder of an uneven division goes; whether the plan overrides a hand edit (#131, Q-17); which Period a due month lands in when `period_start_day` is not 1; and confirming that "set aside", derived from allocations, is planning information and not a balance (`VISION.md`). Until answered, record the payment as an Expense in a Commitment Category allocated a twelfth a month. | The cycle reading of D6, with the plan object (§12); post-MVP |

## 12. Deferred — not commitments

Recurring and annual expense planning as first-class objects. Projected end-of-Period spend as an
explicit figure. Historical budget suggestions after N Periods, always phrased as "consider" and
always editable. Seasonality (December dining, Lebaran). Cross-Category and cross-Period pattern
recognition. Bank-statement import for invisible spending such as account and processing fees. More
sophisticated allowance models separating discretionary from periodic obligations beyond the
two-bucket split. Multi-currency UI. An "Underwater" fourth State for an exhausted Budget. **Charge-date versus due-date
dating for credit-card Pockets** (the former S10 `expense_date_basis`, dropped from MVP on 2026-11-22):
the 13 September scratch draft said only that "Afloat does not impose accounting treatment", and no
document says what a due date does. Doing it properly needs a statement-closing day and a due day on the
Pocket, makes every card purchase future-dated, and would derive the date on the client, against
`BOOTSTRAP.md` §4's Period Day rule. Until then E5 and E8 already let a person date a card Expense on
its due date by hand. Adding it back later is a non-breaking contract change plus a column.

## 13. Change log

One row a day, newest first: what changed and what was ruled, with the issues and the document that holds the
rule. A batch of PRs adds its rows in its last PR. The rows up to 30 Dec 2026 were condensed that day; the text
they replaced is in [this file at `221224a`](https://github.com/kerti/afloat/blob/221224a/docs/PRD.md#13-change-log).

| Date | Change |
|---|---|
| 2027-01-02 | A Household runs one off-site connection test at a time; a second is refused, `409 BACKUP_OFFSITE_TEST_RUNNING` (#356, ADR 0007). |
| 2026-12-30 | **Backup parity with Uruni, most of the batch** (part of #243; ruled 28 and 30 Dec; ADR 0007 unless named). A Backup is proven before it is relied on, and a damaged one is set aside as `.damaged` (#423, ADR 0010). Take a Backup now may wait 15 minutes (#433). Writes in the web app give up after 20 seconds, 120 seconds or 15 minutes, and a lost answer is never called a failure (#435, #425, `ui-conventions.md`). Security log lines carry ids and the caller's address (#426). A staged Restore file is deleted after 10 minutes, was 15 (#429). A gone staged file and a refused undo are `410`, and `/me/mail` sends whole seconds (#434). A wanted passphrase and a wrong one are two codes (#365). Wrong current passwords are remembered for a day and checked one at a time per User; sign-in keeps its limits (#448, BOOTSTRAP §5.1.1). Mail and off-site texts corrected (#431, #432). This log condensed to one row a day. `SELF-HOSTING.md` was rehearsed from real runs and gained a by-hand step that keeps a `v0.1.0-alpha.5` database (#330); it is now a quick start, with the guide in chapters under `docs/self-hosting/` (BOOTSTRAP §14.5). A save that would make the off-site settings file too large to read is refused, `409 BACKUP_OFFSITE_SETTINGS_FULL` (#444). |
| 2026-12-29 | The database is checked at boot and before a Backup is written; on damage the app refuses to start and no Backup is written (#427, ADR 0007). |
| 2026-12-28 | Afloat adopts the shared backup design as **ADR 0008** (#385), with rulings B1 to B7: follow Uruni. Built the same day: only the scheduler writes Backups (#417), a Restore whose answer is lost (#416), three answers of the backup routes, `BACKUP_WRITE_FAILED` among them (#418). `/api/health` says `offsite: needs_attention` when the settings file cannot be used, which replaces 23 Dec's P4 in part (#428). |
| 2026-12-27 | After a Restore the restorer stays signed in on a new session and every other session of the Household ends, which **reverses D3**; an accepted Restore outlives its client (#406, #408). A Restore may take 60 seconds, was 10 (#402). A ceiling of 1,000,000 on the key generation (#389). The Backups page takes the shared card design (#370). ADR 0007. |
| 2026-12-26 | Undo last Restore (#374, U1 to U7). The restoring Member must be in the Backup (#373, V1 to V4). Backup alerts by mail (#379). ADR 0007 and ADR 0009. |
| 2026-12-24 | **Mail enters scope, for Alerts and Backups by mail only** (#375, ADR 0009, M1 to M24; §4). The Backup passphrase gets a place of its own, never in the database. Mail for invitations and password reset stays unbuilt (§4.1), and there is no reminder, tracking or delivery record (Q-01). Release held until Afloat and Uruni both ship ADR-057 and ADR-058. |
| 2026-12-23 | Off-site status, the press and Uruni's ten failure categories (#363 and #364, P1 to P4 and G1 to G10; ADR 0007). |
| 2026-12-19 | A copy of the database before an upgrade, and the boot marker (#323, O11; ADR 0007). Settings becomes an index of sub-pages, which sets aside 24 Nov's single screen (#339, `ui-conventions.md`). |
| 2026-12-18 | The Backup contract, its limits and the file format (#321, O1 and O2; ADR 0007, `contract/backup-format.md`). Home gains a Totals section (#332), the "Include Commitments" checkbox and the "Spending by day" face (#306); State stays daily-only (§4, D5, D6). |
| 2026-12-17 | **Backup and Restore enter scope** for v0.1.0 (#243, ADR 0007; §4). The Recycle Bin's undo is renamed **Put back**, and "Restore" is kept for Backups. `PATCH /budget` reads its answer inside its transaction (#264). A Category made in an earlier time zone reaches later Periods that already exist (#133). |
| 2026-12-16 | A Category's Kind can be switched, and past figures are read from today's records (#312; CONTEXT §Recalculation). Expenses search (#309, E12). Lists in name order (#188). "Surplus" and "deficit" replace "ahead" and "behind" (#186). Spent Share and Today Elapsed come from the server (#187, #295). |
| 2026-12-15 | Expenses filter by Category, Pocket and Budget Period (#192, E11). |
| 2026-12-11 | The self-hosted stack is the app and Caddy, with no database service (#252, `SELF-HOSTING.md`). |
| 2026-12-10 | The database is SQLite: scaled-integer money, UTC text instants, one writer (#250, #251; N2, ADR 0006). An Invitation created while a join for the same address commits first is refused `EMAIL_TAKEN`. |
| 2026-12-08 | The move from PostgreSQL to SQLite is ruled (#247, ADR 0006). |
| 2026-12-04 | Milestone **v0.1.0 "Self-hosted MVP"** planned, with a held demo (ruled 3 Dec; BOOTSTRAP §11 step 10, §14). |
| 2026-12-03 | Invitations built: create, list and revoke (#202), look up and join (#203), the join page (#205), Settings > Members (#206). `FOUNDING_DISABLED` refuses registration (#204). The Ownership control (#207). |
| 2026-12-02 | Invitations and Ownership ruled (#199, #200; S1, S2b, E3). `GET /users` answers ids and names, never an email (#201, D14). Past Periods can be viewed on Home and their Budgets edited (#172, ruling B). |
| 2026-12-01 | `GET /dashboard` serves past Periods (#172). Home's Figures face keeps its rows from day to day (D3). |
| 2026-11-30 | The latest Budget value redraws the whole Period's target line, which **reverses #130 R5**; the kinked line and the edit history are gone (#172, ruling A; CONTEXT). |
| 2026-11-29 | The pace is also given in days (overrules #155 R7). The hero has three faces in a loop: the dial, Figures and the chart (D5). |
| 2026-11-28 | Home's hero becomes a dial (D1, D2, D4, D8, D9). Rows with an allocation show a share bar, which overrules R15 and R16 of #155. |
| 2026-11-27 | Home answers the question (#155, PRs 5 to 9): the hero with no display cap (Q-04) and no rounding to Rp1.000, State and pace, breakdowns, the chart, Commitments per Budget Period (Q-20, interim). D1 to D7. |
| 2026-11-26 | The calculation and the first dashboard figures (#155, PRs 1 to 4; Q-26, Q-27; CONTEXT); `allowance_mode` is writable (S3). Expenses can be deleted and restored, and the Recycle Bin never empties (#140, Q-23). |
| 2026-11-25 | Expenses on the wire: signed amounts, never zero; the server's Today when no date is sent; newest first (#140; E3, N12). |
| 2026-11-24 | The app opens on the dashboard, with five tabs (**reverses Q-11**). A Household always keeps an active Pocket, and founding creates the first (#140). Categories can be deleted while no other Period holds an amount for them, and expected monthly income is writable (#130). Q-20 recorded; Q-21 to Q-25 answered. |
| 2026-11-23 | The Monthly Budget, Categories and allocations, one set per Budget Period, copied forward (#130; Q-17 to Q-19). The appearance picker (#124). |
| 2026-11-22 | Pockets: create, rename, deactivate, delete, undo (#121). `ui-conventions.md` ratified and the UI brought in line with it. Palette Shallows, typeface Figtree (§9). |
| 2026-11-20 | Household settings (#113): a new start day re-derives every Period, and one currency (Q-16). User settings (#119): a password change ends every session, and an email change is immediate. |
| 2026-11-19 | Founding by self-registration behind a gate (#108; S1, S2b). The Kotlin backend is dropped: Afloat is Go-only (N5a to N8a). |
| 2026-09-26 | The trajectory calculation and its fixture: allowances round down, variance half-up, State from exact values (#73). |
| 2026-09-13 | Drafts 1 and 2: Household-first tenancy, two buckets, a configurable start day, "Taking on water", settled-through-yesterday variance, the offline queue deferred. Q-01, Q-02, Q-03, Q-07, Q-09, Q-11 and Q-12 resolved; `BOOTSTRAP.md` added. |
