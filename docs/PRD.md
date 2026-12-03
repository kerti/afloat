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
- Expense capture, edit, soft-delete, restore.
- Dashboard: hero figure, State, target-vs-actual cumulative chart, Category and Pocket breakdowns,
  Commitments panel.
- Adaptive and fixed allowance modes.
- New-Period rollover: copy previous Period's Budget, or use a recurring default.
- PWA shell, installable, mobile-first capture. **Online-only writes.**
- Read API for attributed expense data; write endpoint for `expected_monthly_income`.
  Session-authenticated — API keys are planned, not built (§4.1).

### Out

Income tracking as events. Transfers and top-ups. Pocket balances. Reconciliation. Bank or e-wallet
sync. Bank-statement import. Multi-currency **[OPEN Q-16]** (schema carries `currency`; the UI is pinned to the
reporting currency, mirroring Balances' `multi_currency_enabled` default-off). Forecasting beyond the
State model. Historical budget suggestions. Seasonality. Backup / restore / erasure. Offline write
queue (see §8.3). Notifications. Email. Telemetry.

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
  Any member may change them (S2). `PATCH /household` writes five: the settings screen writes
  `household_display_name`, `reporting_currency`, `period_start_day` and `allowance_mode` (#155 PR 4:
  a choice in the Household section, saved on change), and the Budget screen writes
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
  `FOUNDING_DISABLED=true` to stop any further Household being founded and, with it, registration: a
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

- **S8.** A Category has a name and a `bucket` (`daily` | `commitment`), the bucket fixed at creation.
  Its **allocation is a value of each Budget Period's Budget**, not a property of the Category:
  **optional for a Daily Category; required for a Commitment, whose allocation is never cleared**. A Commitment is created
  with its allocation, and an allocation can be changed (zero is an allocation) but not removed from a
  Commitment. A Category's name is unique among the Household's Categories that are not deleted, across
  both buckets (the rule of S10). Any member may **rename** a Category and **deactivate** or
  reactivate it (S2, S10's rules): neither touches an allocation or a figure, and a deactivated
  Commitment keeps reducing the Daily Pool until its allocation is set to zero. A Category's allocation
  is changed through the Budget, in **the Budget Period written only**, the current one unless a **past
  Period** is named (`PATCH /budget?period=`, #172 ruling 11): every other Period keeps what it held
  (nothing cascades), and the Periods that follow carry it forward as it stands when first read (S12). Clearing an
  allocation (`null`) is allowed for a Daily Category and is refused for a Commitment. A Category can be
  **deleted** and **restored** (the Undo of a delete), a soft delete as a Pocket's (S10). A delete takes
  the Category out of every figure of the **current** Period at once and writes no allocation. **Undo
  means "as if it was never deleted"**: a restore within the Period it was deleted in brings the figures
  back exactly, and a Period that was first read while the Category was deleted did not carry it
  forward, so the restore gives the Category the allocation that carry-forward would have given it (its
  allocation as it stands in the nearest earlier Period that holds one for it, S12), so a Commitment always
  has one. A Daily Category whose allocation there was "none",
  or that never had one, comes back with none. A Category that **any other Budget Period holds an
  allocation for**, or that **any Expense, live or in the Recycle Bin, references**, cannot be deleted
  (`409 CATEGORY_IN_USE`, one code for both): it is part of the Household's record, and
  **deactivating** it is the way to retire it. Only the current Period's own allocation never blocks a
  delete.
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
  background-jobs section. **Q-09 resolved (2026-09-13).** **The only read that writes is the current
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
  `DELETE /expenses/{id}` is immediate and `POST /expenses/{id}/restore` its Undo, offered with no
  refusal on what the Expense references, and the bin is `GET /expenses?deleted=true`.
- **E7.** Amounts may be negative, representing a refund with no recorded original. Zero is invalid:
  `CHECK (amount <> 0)`. **Q-07 resolved (2026-09-13).**
- **E8.** `occurred_on` may be in the future. See `CONTEXT.md` for the effect on figures.
- **E9.** The Expense `id` is **client-generated (UUIDv7)** and create is **idempotent** on it. See
  §8.3 — this is the offline-readiness contract, and it is required in MVP even though the queue is
  not.
- **E10.** `captured_at` is recorded separately from `occurred_on`.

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
- **D3. Pace, in plain language.** "Rp420.000 ahead of pace", not a signed delta: the whole amount through
  the one money formatter, half-up, no abbreviation and no sign character. **Ahead of pace means
  under-spent** (Trajectory Variance above zero, less spent than the target line) and **behind pace means
  over-spent** (below zero); an amount that shows as zero reads **"On pace"**, never "Rp0 behind pace",
  so the words are chosen from the amount as shown and not from the raw sign (R8, 2026-11-27). The
  amount is shown only while the server sends the variance: not on a Period's first day, when nothing
  has settled, where both pace rows keep their place and read "Starts tomorrow" (1 Dec 2026, so no row
  shifts between day one and day two), and not while fully committed, where both rows are left out. The basis is money first; **the pace in days** (Buffer Days, the server's `buffer_days`) follows it as its own row, at one decimal, half away from zero, "On pace" when it shows as 0.0 (29 Nov 2026, overruling R7). Localised Indonesian wording
  was ruled at PR 6's phone preview (Q-10, answered; `CONTEXT.md`'s id-ID table). **Where:** a
  "Pace" row on the hero's Figures face ("Rp420.000 behind", "Rp420.000 ahead", "On pace"; 29 Nov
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
- **D6. Commitments panel.** Planned versus paid, and what is still due, **per Budget Period**
  (Q-20's interim answer, R16): a section of Home, **Commitments**, after Daily spending and before
  Pockets (1 Dec 2026, replacing "after the chart and before By Category"), of a totals row and then one row for each live Commitment Category (active or
  inactive), in the Category list's order. A row has the allocation in force, what has been
  **paid** (the live Expenses of the Category dated in the Period and on or before Today, a
  future-dated one not paid until its day) and what is **still due**, their difference, signed and
  never clamped. A row reads "<paid> / <allocation> (<percent>)" and draws the share as a bar (as
  D7's rows, ruled 28 Nov 2026), with no words about the figures: the still due is on the wire and
  not on screen. Separate from every daily figure:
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
  appear. Over-allocation is presented as information, never as a violation.
- **D8. Remaining Daily Pool and Days Remaining**, as supporting figures: the Remaining Daily Pool
  on the hero's Figures face after the Baseline, and Days Remaining as the dial's ring. The ring has a
  tick for each day of the Period, a thin arc for the days gone by with a marker at Today labelled
  "<n> days left", and a thick arc for the share of the Daily Pool spent, labelled "<percent> spent",
  whose part past the whole laps the ring again in the attention colour, as a share bar does past
  100%; the two labels curve along the ring and run away from each other, so they never overlap.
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
- **N2.** Monetary values `DECIMAL(20,4)`; decimals serialised as **strings** on the wire. Mirrors
  Balances (ADR-0011).
- **N3.** Every monetary value carries its `currency` even while the UI is pinned to the reporting
  currency. The exceptions are the Household's plan, which has no `currency` column and is denominated
  in the Household's `reporting_currency`: `households.expected_monthly_income`, the Monthly Budget
  (`monthly_budgets.monthly_budget`) and a Category's allocation (`allocations.allocation`). A plan is
  what reporting-currency spend is compared to (Q-16), so a per-row currency could only disagree with
  the Household's; changing `reporting_currency` relabels these amounts without converting them. A
  **derived figure** is no stored row and has no `currency` of its own either: the answer that carries
  it states one for all of them, `Dashboard.currency`, the Household's `reporting_currency` as read in the
  same snapshot as the figures (#155).
- **N4.** Soft-delete everywhere. Hard delete is not exposed.
- **N5.** No stored aggregates or derived snapshots in MVP. Every figure recomputes on read.
  **[ASSUMED]** — acceptable at single-Household data volumes; revisit if it stops being true.
- **N5a.** **Trajectory is computed server-side.** The client formats for display but derives
  nothing. (It rounds the allowance figures toward minus infinity and every other figure half-up,
  at the currency's minor unit, on the digits of the server's string; that is formatting, not
  arithmetic. The one exception is D6's and D7's share of an allocation, a whole percent worked
  out on the digits and drawn as a bar, ruled 28 Nov 2026: a ratio of two wire figures for display,
  never a figure the trajectory reads. The dial's "<percent> spent" (D8) is the same kind of ratio,
  Today's `actual` over the last chart point's `target`, worked out in the client **for now**: the
  maintainer means to move it to the server, and `Chart`'s contract description, which says the
  client derives no figure from the points, is to be squared then.) One source of truth. `contract/testdata/trajectory.json` carries the `CONTEXT.md`
  reference rows as a fixture the backend's unit tests read.

### 8.2 Contract

- **N6.** `contract/openapi.yaml` is the single source of truth; the backend satisfies it and the
  frontend generates its types from it.
- **N7.** A single error envelope, following the Balances ADR-0027 shape.
  It carries **codes, not messages**; the frontend owns every user-facing string.
- **N7a.** The contract is **hand-written and authoritative**; the Go and TypeScript artefacts are
  generated from it and CI checks they are in sync. This is contract-first, unlike Balances, which
  is code-first — that tooling cannot be lifted across.
- **N8.** `backend/internal/migrations/` is canonical: hand-written goose files, embedded in the binary
  and applied on boot; see `BOOTSTRAP.md` §7.
- **N8a.** One Postgres instance, one database, `afloat`.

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
· **Q-07** negatives allowed, `CHECK (amount <> 0)` · **Q-09** lazy rollover, no scheduler · **Q-11**
capture is the launch surface (reversed 2026-11-24: the dashboard is) · **Q-12** name kept.

Raised and answered in the Expenses grilling on 2026-11-24 (issue #140), so never open here: **Q-21**
the default Pocket is the last used, by `captured_at` (R3) · **Q-22** every Expense has a Pocket, and a
Household always keeps an active one (R1) · **Q-23** the Recycle Bin never empties (R11) · **Q-24**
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
`warming_up` is not on the wire (R13; PR 6) · **Q-10** (ruled at PR 6's phone preview, 27 Nov 2026) the id-ID State names are *aman*, *bocor* and *nyaris tenggelam*: "nearly sinking", never *tenggelam*, which is terminal (VISION §4's "Why not Sinking"); the pace words are *di depan laju*, *di belakang laju* and *sesuai laju*.

| # | Question | Blocks |
|---|---|---|
| Q-08 | What UI mechanism actually prevents top-ups and ATM withdrawals being recorded as Expenses? Copy alone will not do it. | Capture |
| Q-13 | Cash discipline. Every cash spend must be recorded individually or the Cash Pocket silently under-reports. Is a periodic "cash reconciliation" adjustment Expense worth the conceptual cost? | Post-MVP, probably |
| Q-14 | Backup / restore / erasure. Balances has all three, including a GDPR erasure path. Afloat holds spending data, which is arguably more sensitive. Defer, or parity from the start? | Post-MVP scope |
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

| Date | Change |
|---|---|
| 2026-12-03 | The Ownership control, built (issue #207, slice 08 of #199: **frontend and docs**; description-only contract edits, no wire or schema change). Capture and the Expense edit route gain an **Ownership** select (one Radix `Select`, after Category): **Joint** first, then each member by name, the caller marked "(you)" as text. It shows once `GET /users` lists more than one User, or when the Expense being edited is already `sole_owner`; for a one-person Household Capture is what it was. It loads beside the form and never blocks it (N11, G2): while `GET /users` loads or fails the control is absent and Capture saves Joint. The form's Ownership state starts from the stored Expense, never from the Users list, so an unrelated edit cannot send it. Wire: create omits both properties for Joint; edit sends the pair only when it differs (`{ownership: "joint"}`, or `{ownership: "sole_owner", owner_user_id}`), never one half; Capture's reconcile PATCH carries it. A stored owner missing from the list selects nothing and sends nothing. `VALIDATION {owner_user_id}` shows under the field and refetches the Users. The shell warms `GET /users`. Ownership reads no figure: no breakdown, State, chart or fixture changes. The three "no control" texts (the `Ownership` description, `createExpense`, the baseline comment) now say the control appears once the Household has a second User. The maintainer confirmed the control (one select after Category, the "(you)" marker, the visibility rule) on a scratch preview with two Users, and ruled that a refused owner on edit reverts to the stored owner; `docs/agents/ui-conventions.md` § Forms records it. |
| 2026-12-03 | Invitations, Settings > Members, built (issue #206, slice 07 of #199: **frontend and docs only**; no contract, schema or backend change). Settings gains a **Members** section between Household and Pockets: the Household's Users (the caller marked "(you)" as text), the pending invitations each with an immediate **Revoke** (no confirm, no Undo; a `404` refetches quietly), and **Invite someone**, a URL-driven dialog (`?new=invitation`) with one email field. A created invitation's link (`/join#<token>`) is shown **once** in a card with Copy, in component state only (never stored, logged or cached), and the create ends in one plain toast. Frontend: `GET /invitations`, `POST /invitations` and `DELETE /invitations/{id}` in the client and hooks; a new `StaticRow` in `components/List.tsx`. i18n: `members.*` in both locales; CONTEXT's id-ID table gains the provisional terms. The new UI elements and id-ID terms were confirmed by the maintainer on the phone preview and are recorded in `ui-conventions.md` § Settings > Members. |
| 2026-12-03 | Invitations, the invitee's page, built (issue #205, slice 06 of #199: **frontend only**; no contract, schema or backend change). New public route `/join` (`routes.join`): an Invitation link is `/join#<token>`, the token is read from the fragment, kept there until the account exists and sent only in a POST body. It shows the Household and the inviter and the read-only address before the person sets a name and password (S1, S2), then one `POST /auth/local/join`, then `/me` is refetched and Home opens with `replace`. States: signed in (no lookup, "already belongs"), local sign-in off, dead link, an address that already has an account (`EMAIL_TAKEN`), valid. The name is typed and required (ruled 2 Dec 2026). `429 TOO_MANY_ATTEMPTS` shows the wait above the button, as register does. Copy: `register.closed` and `errors.FOUNDING_DISABLED` point to an invitation link. `OnboardingPage`'s header comment now says the gate offers founding only. The service worker's navigation fallback and the Go SPA mount are generic (only `/api` is excluded), so `/join` needs no entry in either. |
| 2026-12-03 | `FOUNDING_DISABLED` refuses registration, built (issue #204, slice 05 of #199, ruling D7; **contract and backend**, no schema change, no new error code, no frontend change: `LoginPage` and `RegisterPage` already hid their entry points on `founding_open`). **Contract (additive):** `localRegister` gains `403` (the shared `Forbidden` response, `FOUNDING_DISABLED`); its description now says registration exists to found a Household and pins the order of its checks (the body's shape, then `FOUNDING_DISABLED`, then the password policy and the name rule, then the throttle, then `EMAIL_TAKEN`, then the hash). The texts the flag falsified are rewritten: `AuthMethods.founding_open` (no longer "display only"), `OnboardingOptions.founding_open`, the `Forbidden` response and the commit's description (its own `403` stays, as defence in depth for a handshake opened before the flag was set). **Behaviour:** with the flag set, `LocalRegister`'s first act is the `403`, before the policy, the name rule, the throttle read, the `EMAIL_TAKEN` lookup, the Argon2 permit and any backoff write, so it hashes nothing, records nothing and parks no handshake; the contract validator still runs first, so a malformed body is still `400`. Flag off, nothing changes; joining is unaffected. This revisits #108 ruling 1 ("open registration, gated founding") and makes #110's never-decaying register backoff moot while the flag is set (a request refused at the door records nothing), though invitees' own joins still count toward the shared per-IP key. **Tests rewritten:** the two `founding-disabled` onboarding conformance cases and the two gate integration tests seed their handshake in SQL, since register can no longer open one on a closed instance; `contract/conformance/README.md` no longer says the profile writes only what a registration does. New conformance cases for a valid register, a weak-password register and a malformed body on the profile. |
| 2026-12-03 | Invitations, the invitee's side, built (issue #203, slice 04 of #199: **contract and backend**; no schema change (comment-only edits to `00001_baseline.sql`), no screen: nothing in the UI calls it until slice 06). **Contract (additive):** `POST /invitations/lookup` (`lookupInvitation`, `security: []`, tag `invitation`: body `InvitationLookupRequest {token}`, `200 InvitationPreview {household_display_name, inviter_user_display_name, invited_email}`, `400`, `409 INVITATION_NO_LONGER_VALID`, `500`) and `POST /auth/local/join` (`localJoin`, `security: []`, tag `auth`: body `LocalJoinRequest {token, user_display_name, password, locale?}`, `204` with the session cookie, `400`, `409`, `429`, `500`). `ErrorCode` gains `INVITATION_NO_LONGER_VALID` (`409`, no `args`) and `VALIDATION.args.field` gains `token`. The token is `maxLength: 512` with **no `pattern`**, so a link a chat app mangled reads as no longer valid, not as `VALIDATION`; the lookup is a `POST` so the token rides a body, never a URL. `user_display_name` is **required** on the join (no default, no local-part fallback, ruled 2 Dec 2026), and the body carries no address and no `household_id`. The contract stops promising a join choice at the gate (`info.description`, the `onboarding` tag, `getOnboardingOptions`, `OnboardingChoiceRequest`); `OnboardingOptions` and `OnboardingChoiceRequest` keep their shape. **Rulings as built (`BOOTSTRAP.md` §5.1.2):** the lookup is public and provider-neutral, so it is **not** in `localPaths`; the join is (`/auth/local/join`), so with the local provider off it is a path that does not exist. A dead token (unknown, expired, used, revoked) is one `409 INVITATION_NO_LONGER_VALID`, byte for byte. The join checks in the pinned order: the contract's body shape, a cheap SHA-256 read of a live Invitation (a dead one answers before anything is hashed or recorded), the password policy, `auth.CheckUserDisplayName` on the typed name, the throttle on registration's own `register-ip:` key (read before the `EMAIL_TAKEN` lookup), `EMAIL_TAKEN` on the Invitation's address, the Argon2 permit with the attempt recorded before it passes on (register's discipline, copied), then **one transaction** on the detached, deadline-bounded context: a conditional consume (`accepted_at IS NULL AND expires_at > now()`, zero rows is `409`), the User with a server-minted UUIDv7 in the **consumed row's** Household under its address, the credential. A unique violation on `users_email_idx` is `409 EMAIL_TAKEN` and rolls the consume back; the session is issued only after the commit, and a failure to issue it is a `500` with the account created. The two token queries are the one named exception to the Tenancy rule: they take no Household id and return one. Neither the token, the password nor the body is ever logged (tests capture `slog`). The only frontend change is `errors.INVITATION_NO_LONGER_VALID` in both locales (id-ID wording approved by the maintainer) and its entry in the client's known codes. Conformance gains `join.yaml`, and `auth-local-disabled.yaml` the join's disabled-local cases; the backend suite gains the lookup, happy-path, cheap-checks-first, ordering, throttle-order, tenancy, rollback, concurrency (two accepts; join against revoke and against replace-on-create, in both interleavings) and logging tests. |
| 2026-12-03 | Invitations, the inviter's side, built (issue #202, slice 03 of #199: **contract and backend**; no schema change, no screen: nothing in the UI calls it until slices 04 and 06, and the links it mints open nothing until then). **Contract (additive):** tag `invitation`; `POST /invitations` (`createInvitation`: `201 InvitationCreated {invitation, token}`, `400`, `401`, `409 EMAIL_TAKEN`, `500`), `GET /invitations` (`listInvitations`: `200 InvitationList`, `401`, `500`) and `DELETE /invitations/{id}` (`revokeInvitation`: `204`, `400`, `401`, `404 NOT_FOUND`, `500`), all session-cookie, none under `/auth/local/` and so none gated by a disabled local provider. `Invitation` is `id`, `invited_email`, `created_at` and `expires_at` and nothing else (no token, no hash); every object is `additionalProperties: false`; the `{id}` is `format: uuid` with no `pattern` and no `maxLength` (#106). `VALIDATION.args.field` gains `invited_email` (documented in `ErrorCode`); no new error code. **Rulings as built (`BOOTSTRAP.md` §5.1.2):** the token is 256 bits of `crypto/rand`, base64url, 43 characters, returned in the `201` and never again, stored only as `auth.HashToken(token)` (the generator is the sessions' own, exported from `auth` as `NewOpaqueToken` beside `NewUUIDv7` and `NormalizeEmail`, not copied); the id is a server-minted UUIDv7 (D17); `expires_at = now() + 72 hours` is computed in SQL from a package constant and every liveness test is `expires_at > now()` in SQL, never the Go clock; the address is stored trimmed and lower-cased; `created_by` and `household_id` are the session's, never the request's. **Create** refuses an address a live User holds (`409 EMAIL_TAKEN`, any Household; a soft-deleted User's address is free), then in one transaction sweeps this Household's expired unjoined rows, deletes its pending row for the same address (**replace on create**: the old link dies) and inserts; it is **not replay-safe** (a lost `201` is recovered by inviting again), two concurrent creates for one address may leave two live rows and neither errors. **List** is pending only (unjoined, unexpired, and not an address a live User now holds), `created_at` then `id`, unpaginated, never a token or its hash. **Revoke is a real delete** (ruled 2 Dec 2026: `invitations` is instance-local auth state, so CLAUDE.md rule 4 and `BOOTSTRAP.md` §4 exempt it), one `DELETE ... WHERE id AND household_id AND accepted_at IS NULL`, and zero rows is one `404 NOT_FOUND` for an unknown, another Household's and a joined id; an expired unjoined row a stale list still shows is deleted and answers `204`. Neither the token nor the request body is ever logged (a test captures `slog` and asserts it). No limiter: authenticated, Household-scoped, swept, and one address replaces its own pending row. The new package `backend/internal/invitation` imports `auth`, never the reverse. Conformance gains `invitations.yaml`; the backend suite gains the hash-at-rest, tenancy, replace-on-create, sweep, `EMAIL_TAKEN`, validation-order, race, rollback and no-logging tests. |
| 2026-12-02 | `GET /users`, built (issue #201, slice 02 of #199: **contract, backend and the frontend's typed client**; no schema change, no screen). **Contract (additive):** `GET /users` (`listUsers`, tag `household`, session cookie; `200 UserList`, `401`, `500`) answers the caller's Household's live Users (not soft-deleted), oldest first (`created_at`, then `id`), always at least the caller, `{"items": []}`-shaped like every collection; `User` is `id` and `user_display_name` only, both schemas `additionalProperties: false`. **No `email`** (ruling D14: an address is the sign-in handle, S4, and nothing that lists the Household's Users needs it): the query selects only the two columns, so no address reaches the handler either. The Household is the session's, never the request's, and `ListUsersByHousehold` filters on it in SQL (`users_household_id_idx`). The frontend gains `listUsers`, `useUsers()` and `usersKey` and a fake-server handler (the caller alone by default, settable to two Users); nothing renders them until the Members section and the Ownership control (slices 07 and 08). `HEAD` is answered as `GET` and an unauthenticated request is `401`, both by the existing contract-driven guards with no special case. Conformance gains `users.yaml`; the backend suite gains the tenancy, soft-delete, order, no-address and `401` tests. An `active` flag waits on removal (#198). |
| 2026-12-02 | Invitations and the Ownership control, decided ahead of building (issue #199, slice 01 (#200); **docs only**: no contract, schema, fixture, migration or code change, the way the 2026-11-30 row did for #172). **S1, S2b and E3 are reworded ahead of the code that makes them true**, and §4 and CONTEXT with them, so S1 and S2b describe a join the backend does not have yet and behaviour is unchanged until the later slices of #199 land. Rulings from the maintainer, as they bear on the docs: **Q1**, an invited person joins by a **one-step accept** (the lookup reads, one `POST` consumes the Invitation, creates the User and its credential in one transaction, then signs the person in) and never passes the onboarding gate, so **S1 is reworded**: the gate offers founding only, for good. The model is Balances' local invite accept (its ADR-0039), not its Google gate (its ADR-0038), which exists because a Google identity arrives with no intent; Afloat's invitee has just read the Household's name on the page they register on, so there is nothing to ask. No handshake, no gate branch, no new column. **D7**, `FOUNDING_DISABLED` refuses registration as well as founding (`403 FOUNDING_DISABLED`), so an Invitation is then the only way to a new account (S2b, `BOOTSTRAP.md` §12), a departure from Balances. **D10**, the Ownership control ships with invitations, shown once the Household has a second User or when an Expense is already SoleOwner (E3), so **Q-24's "no control" is superseded** in §11 (R6 stands: Ownership is stored and on the wire). **D17**, the User a join creates and an Invitation get server-minted UUIDv7s, so the one exception to client-generated ids widens from founding to online authentication flows (`BOOTSTRAP.md` §4). **Q5**, **`BOOTSTRAP.md` §7.1 is reversed**: migrations are edited in place **until v1.0**, replacing the earlier ruling that froze `00001` sooner. The Invitation rules have one home, the new `BOOTSTRAP.md` §5.1.2. `CONTEXT.md` gains **Invitation**, makes Member the UI word for a User, and adds four id-ID terms (anggota, undangan, kepemilikan, bersama). |
| 2026-12-02 | A past Period's Budget can be edited, built (issue #172, ruling B, edit: **contract and backend**; the only frontend change is the regenerated API types (`schema.gen.ts`); no schema change). **Contract:** `GET /budget` and `PATCH /budget` (and `HEAD`) take the same optional `period` (`YYYY-MM`) as `GET /dashboard`, with its two refusals: a malformed label is `VALIDATION {period, pattern}`, and a future one, or one before the first Period with a Monthly Budget, `VALIDATION {period, invalid}`, decided before anything is written. `GET /budget` gains the `400`. The answers are the existing `Budget`, of the Period named: **a `PATCH` of a past Period answers that Period's Budget, not the current one's.** **Rulings (#172, 9 and 11) as built:** a read naming a past Period or a gap writes nothing, `HEAD` included, and a gap answers as a current Period with no Budget does; a `PATCH` is an ordinary write made now (`updated_at`; a row has no date of its own), overwrites that Period's own Monthly Budget row and allocation rows, and **nothing cascades** (no other Period, the current one included, is touched; a Period nobody has read yet carries what is then the nearest earlier Period's rows when it is first read, as always). **A gap is brought into being by the write**, in the one transaction: its marker, a carry-forward from the nearest earlier Period (`CopySource`, unchanged), then the request's changes; `{}` brings it into being too, as it does the current Period. **A gap is a Period with no `monthly_budgets` row, a marker-only Period included** (one a `period_start_day` re-cut left with a marker and nothing else): `Materialise` now copies whenever the Period holds no Monthly Budget, whether it just inserted the marker or found it, where it used to copy only for the marker it inserted. The copy cannot overwrite: the Monthly Budget copy is `ON CONFLICT DO NOTHING` and the allocations copy skips every Category the Period already has a row for (a "none" too), so a marker-only Period that already holds allocations keeps them and gains the source's Monthly Budget and the rest. This reaches the current Period's writes too (`PATCH`, a Category's first allocation, a restore); **a read of the current Period still looks at the marker alone** (`EnsurePeriod`), so it opens no write transaction for a Household that carried nothing and a marker-only current Period reads as having no Budget until something writes to it. **The write re-checks the label inside its transaction**: `Named` runs first outside it as the cheap refusal, then the transaction takes the Household's row `FOR SHARE` (a settings change conflicts and waits) and works Today's Period and the label out again, so a `period_start_day` change committed in between either refuses the label (`VALIDATION {period, invalid}`, nothing written) or writes it at its new window. The Period is checked before the Categories, and a refused body leaves a gap a gap. What can be named is the dashboard's `periods` rule, in one place (`budget.FirstPeriod`, `budget.Named`). `BudgetedPeriods` moves from `dashboard.sql` to `budget.sql`. CONTEXT, BOOTSTRAP, S8, S13, D10 and Q-18 updated; conformance gains `budget-periods.yaml` with a tenancy row. **Open:** the screen (B, edit, frontend). |
| 2026-12-02 | Past Periods on Home, built (issue #172, ruling B, view: **the frontend and docs only**; no contract, schema or backend change). Home gains a **Period selector** above the hero (arrows and a themed picker over the server's `periods`, the first disabling previous and the current one next, absent while only one Period is listed), and the Period on screen lives in the URL as `?period=YYYY-MM`, absent meaning the current Period (selecting the current Period, or naming it by hand, removes the parameter; each other choice is a history entry, so back and forward work). `GET /dashboard` is sent with `period` only while the parameter is present; a label the server refuses (`VALIDATION {period, pattern|invalid}`) falls back to the current Period in place, with no alert. The dashboard's query key gains the Period (`["dashboard", period ?? "current"]`), so every write's prefix invalidation reaches every Period read. **A past Period with a Budget** reads as its `outcome`: the hero is "Spent" (the settled spend, with "of" the Daily Pool, the ring whole with no marker or "days left", the State's boat as it ended), the Figures face carries the Daily Pool, the spend, the Baseline and the pace, and the chart, Daily spending, Commitments and Pockets are that Period's as sent; no allowance, no "left to spend today". A fully committed past Period shows the two figures it always states. **A gap** reads "No Budget was set for this past Period." with no link, and nothing on a past Period writes. Periods are named by the server's `starts_on` and `ends_on` only; the client derives no Period and no date, and says "past Period", never "closed" or "month". The maintainer ruled at the phone preview: the selector is one liquid-glass pill with the arrows inside either end and the month abbreviated ("1 Nov to 30 Nov 2026", the one exception to the long-style date rule); the id-ID wording is approved (CONTEXT id-ID terms). **Open:** editing a past Period (B, edit). |
| 2026-12-01 | Home's Figures face and sections (the frontend and docs only; no contract, schema or backend change). **The Figures face keeps its rows from day to day:** an **Allowance mode** row first ("Adaptive" / "Fixed"; the Settings label becomes "Allowance mode" / "mode jatah", replacing "Allowance" / "jatah harian" there too), and on a Period's first day both pace rows show "Starts tomorrow" / "Mulai besok" instead of being absent (D3); fully committed still leaves them out. A row placeholder, not a fourth State, so R13 stands. **Home's sections** run Daily spending, Commitments, Pockets, retitled from By Category and By Pocket (D6, D7). **Tapping Home while on Home** brings the hero back to the dial and replays the sea's settle, and the ring's arrow and gauge grow from zero (1.6s) as Home opens and on that tap, the sign a refetch is under way; reduced motion moves nothing. All ruled by the maintainer on the dev server, 1 Dec 2026. |
| 2026-12-01 | Past Periods on the dashboard, built (issue #172, ruling B, view: contract and backend; **no frontend**). **Contract:** `GET /dashboard` and `HEAD` take an optional `period` (`YYYY-MM`, the month in which the Period starts, so `2026-10` with a start day of 25 is 25 Oct to 24 Nov); `Dashboard` gains `period` and `periods` (always present: the Period the answer is about, and every Period that can be named, oldest first, from the first Period with a Monthly Budget to the current one, gaps included, each with `starts_on`, `ends_on`, `is_current` and `has_budget`) and `outcome` (a past Period with a Monthly Budget: `daily_pool` and `settled_spend`, and, while the pool is above zero, the baseline, variance, Buffer Days and State). A past Period has no `trajectory`; its chart, Categories, Pockets and Commitments are the current Period's for that Period, a Commitment listed only if it holds an allocation there. A malformed `period` is `VALIDATION {period, pattern}`; a future one, or one before the first Period with a Monthly Budget, `VALIDATION {period, invalid}`. **Rulings (#172, rulings 5 to 10, 12) as built:** a past Period is read with every day settled (`e = D`, `V = P - S`, no warm-up), the ring's "spent" keeps the live basis, `starts_on` and `ends_on` are always sent, "has a Budget" is a `monthly_budgets` row (an allocation without one is a gap). **Ruling 9, clarified on 1 Dec 2026:** the only read that writes is the current Period's first read (S13 and #130 R6 unchanged); a read naming a past Period or a gap writes nothing, `HEAD` included, and a refusal is decided before the current Period is ensured. `CONTEXT.md` gains §Past Periods and the terms **past Period** and **gap**; `contract/testdata/trajectory.json` gains `settled` rows and `dashboard.json` past-Period reads (each Household's `wire` carries `period` and `periods`); conformance gains `dashboard-periods.yaml` with a tenancy row. **Open:** the id-ID wording of "past Period" and of the selector (frontend slice), and the Period selector itself. |
| 2026-11-30 | The Budget's edit history dropped (#172 follow-up ruling; backend, schema, fixtures, conformance, docs; **no wire change**, contract descriptions only). `monthly_budgets` keeps one row for each Period and `allocations` one row for each Period and Category, and an edit is a plain overwrite of that row (`INSERT ... ON CONFLICT ... DO UPDATE`, `updated_at` moved); `effective_on` is removed from both tables, every query, the code, the fixtures and the conformance cases. Under ruling A no figure read it: it keyed the history and broke the `updated_at` tie between a carried-forward copy and an edit made in the same transaction, which cannot arise with one row for each Period. The carry-forward copies the nearest earlier Period's rows as they stand, and the planned month-to-month and year-on-year comparison is unaffected (each Period keeps its own Budget). Consequence: a Category whose earlier-Period amount was later cleared no longer holds an amount there, so `CATEGORY_IN_USE` (R9) no longer counts it. `00001_baseline.sql` was edited in place (BOOTSTRAP §7.1), so a local database needs `make db-reset`. |
| 2026-11-30 | The latest Budget wins, built (issue #172, ruling A; CONTEXT, backend, fixtures, conformance; **contract descriptions only, no wire or schema change**). The target line is one straight line `T(j) = j × B` from the Period's single Daily Pool, the latest write (`updated_at`, ties broken by the greater `effective_on`) of the Monthly Budget and of each allocation; the kink at an edit, the as-of reads and the clamp above zero are removed, and *fully committed* is only `P ≤ 0`. The carry-forward into an unread Period copies the same latest state. Budget and allocation rows stay as an account of the edits that nothing reads. `trajectory.json` and `dashboard.json` were recomputed independently in exact rationals; CONTEXT §Mid-period Budget changes carries the day-20 consequence (6.000.000 cut to 4.500.000 with 3.800.000 settled: 0.0 days afloat becomes −6.3 days taking on water). |
| 2026-11-30 | Budget edits and past Periods, decided ahead of building (issue #172; **docs only**, no requirement, contract, fixture or code change yet). Rulings from the maintainer: **A**, the Budget in force is always its **latest** value (the last write, not the greatest `effective_on`), so an edit to the Monthly Budget or an allocation redraws the target line for its whole Period. This **reverses #130 R5's versioning as an input**: the versions stay as an account of the edits, never read by a figure, and the kinked-line machinery is deleted. `VISION.md` §3 is amended here; `CONTEXT.md` §Mid-period Budget changes, D1/D4/D8, the trajectory and dashboard fixtures and the contract descriptions change in the PR that builds A, and its consequences (a cut can read Taking on water at once, a raise can read Afloat) are written there with no guard, warning or "edited" marker. **B**, Q-18 is answered in part: a **past Period** (never "closed", never "month") can be seen on Home and its Budget edited, which **reverses #130 R2**; built after A as view, then edit. Its rulings (a past Period read with every day settled, the wire shape, refusals, no materialising on a read, re-cut by `period_start_day`, no cascade) are recorded on #172 and written into the requirements by the PRs that build them. **G4 is dropped** from §3: nothing computes it, a "within ±10% of the Budget" target sits beside the "budget adherence" non-goal, and under A it would need a rule for which Budget it means. **#131 is closed**, since every edit now applies to its whole Period; **Q-17** stays open on its own. |
| 2026-11-29 | The pace in days (contract, backend and Home). **The maintainer overrules #155 R7**, which kept Buffer Days off the wire and the pace in money only; its recorded reason was only to settle D3 (money) against CONTEXT (days) in money's favour. `GET /dashboard`'s `Trajectory` gains the optional `buffer_days` (days, not money: `trajectory_variance` over the baseline in force Today, four decimals half-up, a string), present exactly when `trajectory_variance` is, strictly additive; the backend maps the trajectory package's existing figure and recomputes nothing. `contract/testdata/dashboard.json` gains `buffer_days` on all 22 rows with a variance, worked independently in exact rationals; conformance gains `cases/dashboard.yaml` and two path-based expectations, `body_json_at` and `body_absent`, because a black-box case cannot pin the server's Today. Home's Figures face gains **Pace in days** under Pace ("2.3 days behind", "On pace" when it shows as 0.0; one decimal, half away from zero, from the wire string, formatting only). D3 and CONTEXT's Buffer Days entry reworded. New strings provisional (id-ID "laju dalam hari", "<days> hari di depan / di belakang"). No schema change. |
| 2026-11-29 | The hero's three faces, in a loop (the frontend only, no contract, schema or backend change). The hero is now **the dial, Figures, then the chart**, swiped either way with no end (past the last comes the first) or picked by a dot each; the swipe is pointer events, so the scroll-snap track is gone. **Figures** is a table of the Baseline (adaptive, not while fully committed), the Remaining Daily Pool and a **Pace** row ("Rp420.000 behind", "Rp420.000 ahead", "On pace"); the pace sentence and the figures row under the dial are removed, and the sentence now only names the chart for a screen reader. D3, D4, D5 and D8 reworded. New strings: "Figures" (id-ID "angka"), "Pace" ("laju"), "<amount> ahead" / "<amount> behind" ("<amount> di depan" / "<amount> di belakang"), all provisional. |
| 2026-11-29 | The chart moves into the hero (the frontend only, no contract, schema or backend change). **D5 is reworded:** the hero has two faces, the dial and then the cumulative chart, swiped between (CSS scroll-snap, no new dependency) or picked by two dots under them, and Home opens on the dial every visit; the pace sentence and the supporting figures stay under both faces. The "This Period" section is removed, so Commitments follows the hero, and the chart loses its own card surface inside the hero's. The faces are named "Today" and "This Period" (id-ID "hari ini", provisional, and "periode anggaran ini"). With no chart from the server the hero is the dial alone, with no dots. Neither Uruni nor Balances has a carousel; the maintainer accepted it at the phone preview. |
| 2026-11-28 | Home's dial, Capture's Category, the row chevron (polish pass; the frontend only, no contract, schema or backend change). **The hero becomes a dial** (D1, D2, D4, D8, D9): one card holding a ring for the Budget Period (a tick a day, the days gone by to a marker at Today labelled "<n> days left", the Daily Pool's share spent as a thick arc labelled "<percent> spent", the part past the whole in `--attention`), a disc with the label, the figure and its "of <Today's allowance>" line in its top two thirds and the sea in its bottom third, then the pace sentence and the Baseline and Remaining Daily Pool at its foot. Today's allowance and Days Remaining are no longer rows; the "of" line is left out when the allowance is zero or less. **The State is a boat** riding the sea at one of three fixed depths, replacing R12's name-only State (now for screen readers); the waterline the brand session was to bring (§9) arrives here, and its colours (`--sky`, `--sea`, `--sea-back`, `--sea-crest`, `--marker`) are provisional until that session. The sea and the boat settle over about three seconds as Home opens, then are still, and do not move at all under reduced motion. The maintainer ruled the low boat stands for Taking on water as it is, against `VISION.md` §4's reason for refusing "Sinking". The share spent is an N5a exception worked out in the client for now; the maintainer means to move it to the server. **Capture's Category starts at "No Category"**, as the edit route does for an Expense without one, so the two read alike (an exception to "a picker starts blank"). **Rows that go to another screen share `RowChevron`.** All ruled by the maintainer at the phone preview. |
| 2026-11-28 | Share bars and one figure form on Home (polish pass; the frontend only, no contract, schema or backend change). **The maintainer overrules R15 and R16's "no bar, no share, no colour"**, whose recorded reason was that a bar is "a gauge by another name (D9) and a verdict by shape (§10)": a row that has an allocation now reads **"<spent> / <allocation> (<percent>)"**, D6's paid for spent, over a **share bar** (`ShareBar`), on every Commitment row, the Commitments totals row and each By Category row with an allocation above zero; By Pocket, the uncategorised row and a Category with no allocation keep spent alone. The percent is whole and toward zero (99.6% reads 99%), absent against an allocation of zero, and grouped as the locale groups. The bar's track runs to 125% with a tick at 100%, the share past 100% wears `--attention` and the fill stops at the track's end; it is hidden from assistive technology, since the figures say it. D6's still-due words ("still due", "Paid", "more than you set aside") and the "paid of" and "of <allocation>" lines are retired; `still_due` stays on the wire. N5a gains the share as its one exception: a ratio of two wire figures for display, worked out on the digits. The longer figure is set a step smaller (`FigureRow` `small`). **The UI typeface is Plus Jakarta Sans** (Uruni's), replacing Figtree, whose figures read too rounded: self-hosted variable `woff2` from `@fontsource-variable/plus-jakarta-sans@5.3.0`, SIL OFL 1.1, weights 200 to 800. All ruled by the maintainer at the phone preview. |
| 2026-11-27 | The chart (issue #155, PR 8 of 9: the contract, the backend and the Home section). **R17 (D5):** `GET /dashboard`'s `Dashboard` gains the optional `chart` (`Chart`: `points`, an array of `ChartPoint`: `date`, `target`, `actual`, `in_progress`), strictly additive, omitted with `trajectory` while there is no Monthly Budget and never `null`. There is one point for every Period Day, in date order, and both figures are **cumulative at the end of the day** (`T(j)` of CONTEXT's §Mid-period Budget changes, so `trajectory_variance` is the target on the point before Today's, less what has settled, and Today's point is about one `baseline_daily_budget` further on, to 0.0001, since the target is half-up and the baseline floored): `target` is the existing target line, kinked where the Daily Pool changed on or before Today and with every slope clamped at zero, half-up at four decimals, folded from nothing new (`Assembly` keeps the line it built); `actual` is the **daily bucket's** spend summed from the first day, from the per-day totals `FoldSpend` already makes of `PeriodSpend`'s rows (never the breakdown rows, which count a Commitment's Expense under its Pocket), present for days up to and including Today and absent after, so a future-dated Expense, and a future-dated refund, are on no point before their date; `in_progress` is `true` on Today's point only and absent elsewhere. **Fully committed:** the chart is still sent, its target flat (zero from day 1, or at the value the line had reached when the pool was cut to at or below it), because the chart is a statement about spending and `trajectory` is what says there is no pace. **No new SQL statement, no schema change, no `make db-reset`, no new environment variable**; `dashboard.json` gains `chart` for every row with a Monthly Budget, worked out in exact fractions from the rows and cross-checked against each row's own variance and spend. **`recharts` (3.x, with `react-is` 19 as its peer) is added, approved by R17 as D5 asked:** BOOTSTRAP §3 named it and the repository did not carry it. It is a lazy chunk behind one themed chart card, imported by `ChartCardImpl.tsx` alone (a test holds it), drawn as two lines told apart by line style and not colour (D9), with Today's last stretch dashed and ending in an open dot, 12px axis text, Y ticks in the currency's digits with no symbol (the one formatter) and X ticks the Period's first and last day from the date strings; the card is a `role="img"` named by the pace sentence beside a visually hidden table of the same `points`, with Recharts' keyboard layer off. Home's order is the figure, the allowance, what is left, the State and the pace, **the chart** under the title **This Period**, then By Category and By Pocket. **The 25 Nov "no inline SVG" rule is recorded as an icon rule** (ui-conventions § Icons): a data graphic drawn by Recharts is not one. The chart card, its title and legend wording and its id-ID words (*target*, *aktual*, *periode anggaran ini*, *tanggal*) were **confirmed by the maintainer at the phone preview, 27 Nov 2026** (R18), as were the flat target while fully committed, the error boundary and `react-is` as a direct dependency. |
| 2026-11-27 | Commitments (issue #155, PR 9 of 9: the contract, the backend and the Home section). **R16 (Q-20 answered, interim, in §11):** D6 reads per Budget Period, and **the annual-payment distortion is accepted until the plan object (§12)**: the month a yearly Commitment is paid shows the whole payment against a twelfth, and the other eleven show it unpaid, and "still due" is wrong for a payment made last month. `Dashboard` gains the optional `commitments` (`Commitments`: `commitments_budget`, `paid`, `still_due` and `items`, each `CommitmentFigure`: `category_id`, `category_display_name`, `active`, `allocation`, `paid`, `still_due`), strictly additive, money at four decimals, omitted with `trajectory` while there is no Monthly Budget and omitted while the Household has no live Commitment Category (never `null`, never an empty `items`). `items` holds every live Commitment Category, active or inactive, in the Category list's order, with the allocation in force Today (read as zero where none is in force for the viewer's Today, so the row stays); `commitments_budget` is their sum, the Commitments Budget the Daily Pool of Today was made of. `paid` is the live Commitment-bucket Expenses dated in the Period and on or before Today (the actual line's rule, so a future-dated payment, and a future-dated refund, are not paid until their day) and `still_due = allocation - paid`, **signed and never clamped**, in the totals as in the rows. No new statement: the fold reads `PeriodSpend`'s rows (the ones the hero is folded from), the Category list and `AllocationsAsOf` as of Today, in the one snapshot, so the panel and the Daily Pool cannot disagree about a Commitment; no schema change, no `make db-reset`. **D6 is reworded.** Home shows the section after the chart: a totals row first, then a row for each Commitment as a `FigureRow` with the still due as words ("Rp500.000 still due", "Paid", "Rp200.000 more than you set aside", chosen from the amount as it shows, so never "Rp0 still due") and the muted detail line "Rp1.500.000 paid of Rp2.000.000" under it; no colour, bar or tone. New id-ID terms (Commitments, paid, still due) are provisional. No client write needed a new invalidation: every write that moves an allocation, a Category or an Expense already refreshes the dashboard. |
| 2026-11-27 | Breakdowns (issue #155, PR 7 of 9: the contract, the backend and the two Home sections). **R5:** `Dashboard` gains the optional `categories` (`CategoryFigure`: `category_id`, `category_display_name`, `active`, `spent`, `allocation`) and `pockets` (`PocketFigure`: `pocket_id`, `pocket_display_name`, `active`, `spent`), strictly additive, money at four decimals; both are omitted with `trajectory` while there is no Monthly Budget and, beyond that, omitted when empty (never `null`, never `[]`); the names and flags travel with the figures from the same snapshot. **R14 (Q-20 narrowed in §11, "Blocks" becomes D6):** D7 lists the Daily Categories, with one row without a `category_id` for uncategorised spend, and the Pockets, over both buckets; a Commitment Category is never in `categories`, its Expenses are in `pockets`. **R15:** a row is `spent` and, where an allocation is in force Today, "of <allocation>", and nothing derived; **D7 is reworded** (it asked for "variance", which Trajectory Variance alone is). `spent` counts live Expenses dated in the Period and on or before Today in both lists; `allocation` is the one in force Today. The order is declared on the server: `spent` descending, then id ascending, the uncategorised row after the rows it ties with. A deleted Category or Pocket never appears (it cannot be deleted while any Expense references it, and a deleted Category's allocation is left out); an inactive one does, with its flag. No new statement: the fold reads `PeriodSpend`'s rows (the ones the hero is folded from, so the lists and the hero cannot disagree about an Expense), `AllocationsAsOf` as of Today and `ListCategories` for the name of an allocation with no spending, all in the one snapshot; no schema change, no `make db-reset`. The row is a `FigureRow` with an optional muted detail line right-aligned under the amount ("Rp40.000 / of Rp1.500.000"), **confirmed by the maintainer at the phone preview, 27 Nov 2026** (R18), with the id-ID words. Every Pocket write now also invalidates the dashboard. New id-ID terms (per kategori, per kantong, dari) are provisional. |
| 2026-11-27 | State and pace (issue #155, PR 6 of 9: the contract and the backend, with the Home text). **R7, R8:** `GET /dashboard`'s `trajectory` gains `state` (the new `TrajectoryState` enum: `afloat`, `drifting`, `taking_on_water`) and `trajectory_variance` (money, four decimals, half-up), each optional and omitted, never `null`: both are absent while the Household is fully committed, and on a Period's first day `state` reads `afloat` and the variance is absent because nothing has settled; while the warm-up pins the State both are sent. `buffer_days` and `warming_up` stay off the wire. **D2 is reworded:** the State is shown as its name only (R12), and the waterline treatment is **not met in this slice**, arriving with the brand session. **D3 is reworded:** "Rp420.000 ahead of pace" means under-spent, "behind pace" over-spent, an amount that shows as zero reads "On pace", chosen from the amount as shown (R8). **Q-05 is recorded in §11 as answered (R13):** the warm-up stays 3 and the State reads plain Afloat while pinned. **Q-10 answered at the phone preview, 27 Nov 2026:** *aman* / *bocor* / *nyaris tenggelam* and *di depan laju* / *di belakang laju* / *sesuai laju* (R18; *tenggelam* alone was refused as terminal, VISION §4). VISION §4's Drifting sentence is reworded to say "running faster than the intended pace", since "ahead of pace" meant the opposite there (the maintainer's wording). Home shows the State's name and the pace sentence below the supporting figures; the text uses the existing Body and Muted body roles, confirmed by the maintainer at the preview. `contract/testdata/dashboard.json`'s `wire` expectations carry the two properties. No schema change, no `make db-reset`, no new environment variable. |
| 2026-11-27 | Home answers the question (issue #155, PR 5 of 9: the frontend only; no contract, schema or backend change). **R10 (Q-04 recorded in §11 as answered):** no cap on the displayed allowance. Under the hero, **Today's allowance** and the **Baseline** are shown as a pair, and in `fixed` mode Today's allowance alone, chosen from `allowance_mode` and never by comparing amounts; while fully committed there is no Baseline and the allowance stands alone with no wording about it; "Daily allowance" is retired (D4). **R11:** D1's "Floored to Rp1.000" is dropped (it had no recorded rationale) and no replacement display unit exists. The allowance figures (the hero, Today's allowance, the Baseline) are formatted **toward minus infinity at the currency's own minor unit** (IDR: whole rupiah, so `203448.2758` reads `Rp203.448` and `-0.5` reads `-Rp1`, never `-Rp0`), on the digits and never a float; every other figure stays half-up. N5a is reworded: "the client formats for display but derives nothing". The Home screen shows the hero, the pair, Days Remaining and the Remaining Daily Pool (D8, half-up), a sentence and a link to Budget while there is no Monthly Budget, Loading, a retryable failure, and keeps the previous figures while a refetch runs; it shows no State, pace, chart or breakdown yet (PRs 6 to 9), no colour, gauge or nag (D9), and its placeholder lines ("Signed in as", the Household line, "coming soon") are gone. The hero element and its size, the pair and the allowance rounding were **confirmed by the maintainer on the phone preview, 27 Nov 2026 (R18)**, with the id-ID words. A failed refresh keeps the figures shown, with no alert (ruled the same day). The same PR fixes `useChoice`'s one-frame flash of the old value after a save-on-change write (it cleared its pending value a tick before the refetched `/me` arrived). New id-ID terms are provisional in `CONTEXT.md`. |
| 2026-11-26 | `allowance_mode` is writable (issue #155, PR 4 of 9: the backend and the contract; the Settings choice is the frontend half of the same PR). **R9 (T15):** `PATCH /household` gains `allowance_mode`, the existing `AllowanceMode` enum (`adaptive` or `fixed`), strictly additive: merge semantics like the other fields (left out is unchanged), `null` and a value outside the enum are `INVALID_JSON_BODY` as for the User's `locale` (the spec validator refuses them, so no new `VALIDATION` field or rule), the answer is the whole Household, and **no new error code**. It is written in the same one `UPDATE` with `coalesce` as the other three non-clearable settings, tenant-filtered in SQL, and needs no lock and no guard (it is a setting, not a refusal on spending). S3 now lists five writable settings. It sits before Home (PR 5) so fixed mode is reachable when Home ships; the dashboard already reads the mode from the Household, so the next `GET /dashboard` answers a fixed Today's Allowance as the Baseline Daily Budget. No schema change, so no `make db-reset`; no new environment variable. |
| 2026-11-26 | The figures on the wire (issue #155, PR 3 of 9: `GET /dashboard` answers its first figures; no screen yet). Rulings from the maintainer, as they bear on this PR: **R5**, `Dashboard` gains the optional `trajectory`, strictly additive and a property joins the wire in the PR that renders it: `left_to_spend_today`, `todays_allowance`, `days_remaining`, `remaining_daily_pool` and `baseline_daily_budget` (absent while fully committed), omitted while the Household has no Monthly Budget and never `null`; `state`, `trajectory_variance` and the rest wait for the PRs that render them (the State and the pace, PR 6), and `buffer_days`, `warming_up`, flags and every day count but `days_remaining` are never on the wire. **R6 (Q-26 recorded in §11 as answered):** D8's money figure is `P' − S_settled`, named the **Remaining Daily Pool** (a `CONTEXT.md` entry), and D8 is reworded from "Remaining Budget". **R1, R2, R3:** the assembly in `backend/internal/dashboard` reads the Daily Pool by the same two functions `GET /budget` uses (the two answers are asserted equal), reads the pool as of the Period's first day as the base and builds the target line from the days after it and on or before Today on which the pool really changed, whether the Monthly Budget's or a Commitment's allocation (a Daily Category's moves nothing and a version after the viewer's Today is not in force), and feeds `trajectory.Calculate` the pool in force Today with `DefaultParameters()`; the allowance mode is the one `LocateHousehold` read, never the snapshot's. `contract/testdata/dashboard.json` gains the expected pool, pace and wire figures for every row, worked in exact rationals independently of the backend, and rows for versions before, inside and after a re-cut window, a Commitment's change, a future-dated refund, the fixed mode and a negative pool. The frontend gains `useDashboard` and invalidates it from every Expense, Budget, Category and Household write and from `useUpdateMe` (R5). No schema change, so no `make db-reset`; no new environment variable. |
| 2026-11-26 | The calculation (issue #155, PR 2 of 9: the pure `trajectory` package only, no endpoint, no database). **This is a formula change**, ruled by the maintainer (R2, R3, R4) and made here together with `contract/testdata/trajectory.json` and the tests (N5a). **R2 (Q-27 recorded in §11 as answered):** Trajectory Variance is `V = T(e) − S_settled` on the target line, which kinks when the Daily Pool changes, where it was `(B × e) − S_settled` on a flat `B`; Buffer Days and the State thresholds use `B_now`, the slope in force Today; a fixed-mode allowance is `B_now`; every segment's slope is clamped at zero, the first included; any change of the Daily Pool kinks the line. For a Period whose pool never changed, was positive and had no future-dated refund, the two formulas are the same number, so every existing fixture row is unchanged and still holds. **R3:** `P' = P − max(S_future, 0)`, so a refund dated in the future never raises Today's Allowance. **R4 (Q-06 recorded in §11 as answered):** "fully committed" (the baseline in force is zero: no State, baseline or variance, and a fixed-mode allowance of 0) and "Available Pool used up" (`P' − S_settled ≤ 0`) are two situations; `Calculate` no longer refuses a zero Daily Pool and answers the allowance without a State. The fixture gains `figures` rows for each case and a `target_line_changes` section, and `DefaultParameters()` is pinned to its `parameters`. Nothing is on the wire yet: the dashboard (#155 PR 3 onward) is the first caller. |
| 2026-11-26 | The dashboard read, groundwork (issue #155, PR 1 of 9: no figure is computed or shown yet). Rulings from the maintainer, as they bear on this PR: **R1**, a new package `backend/internal/dashboard/` (BOOTSTRAP §2), `budget` exports `EnsurePeriod` and `LocateHousehold` (behaviour-neutral: `GET /budget` runs the first as it always ran its look-up and materialising), and a new fixture `contract/testdata/dashboard.json` pins the assembly beside `trajectory.json`; **R5**, `GET /dashboard` (and `HEAD`), tag `dashboard`, strictly additive: **a property joins the wire in the PR that renders it**, so no PR removes what an earlier one added, and this one answers `currency` alone. **N3** gains the sentence that a derived figure's currency is `Dashboard.currency`, the Household's `reporting_currency` read in the same snapshot as the figures. The read may write once per Period, as `GET /budget` does, because Home is the first read of every Period (S13); everything it answers is then read from one `REPEATABLE READ`, `READ ONLY` snapshot (BOOTSTRAP §4). `period` gains the day counts D, e and r (`days` rows in `periods.json`, BOOTSTRAP §6); two statements, `PeriodSpend` and `ListAllocationChangeDays`, are written, tested and wired to nothing, with their plans in the PR. No schema change, so no `make db-reset`; no new environment variable. |
| 2026-11-26 | Delete, restore and the Recycle Bin (issue #140, PR 5 of 5; closes #140). Rulings from the maintainer, as they bear on this PR: **R11** (Q-23), the bin never empties: `DELETE /expenses/{id}` is a soft delete (`204`, the first `deleted_at` kept, no guard since nothing references an Expense), `POST /expenses/{id}/restore` its Undo (`200` with the Expense, idempotent), and `GET /expenses?deleted=true` the bin, ordered `deleted_at DESC, id DESC`, each item carrying `deleted_at` and the list carrying no `uncategorised_count` (`ExpenseList` requires `items` alone); **no new restore refusal**, so an Expense whose Pocket or Category was deactivated while it sat in the bin is restored into it, still labelled; **R12**, the restore share-locks its Pocket and Category as every writer of a referencing row does (it takes no Household lock), a belt that no shipped guard needs while they count deleted Expenses; **R17**, a bin row opens a read-only dialog whose one act is Restore. Ruled by the maintainer, 26 Nov 2026: the restore of an Expense whose Pocket or Category is found deleted, which the guards make impossible, answers `500` with nothing written; `uncategorised=true` beside `deleted=true` is `VALIDATION {uncategorised, invalid}`; the bin is reached by a link on the Expenses title row; Delete on the edit route is immediate, with an 8 s Undo, and sits above Save as a dialog's record acts do (ui-conventions). No schema change (the bin's index was in the baseline). |
| 2026-11-25 | Expenses on the wire (issue #140, PR 3a of 5: `POST` and `GET /expenses`, live list only). Rulings from the maintainer, as they bear on this PR: **R3**, the default Pocket is the last used (`default_pocket_id` on `GET /pockets`, E3 reworded); **R4**, money in is a `SignedMoneyInput` (a leading minus is a refund), out is a `Money`; zero in any spelling is refused by the handler as `VALIDATION {amount, nonzero}`, `CHECK (amount <> 0)` being the net, and the `currency` is stamped from `reporting_currency`, never sent; **R5**, an absent `occurred_on` is the writer's Today, resolved by the server, `captured_at` is the server's and never sent (N12 reworded, and the offline queue is no longer "a frontend-only change"); **R6**, `ownership` and `owner_user_id` are stored and on the wire as a pair, with no UI; **R7**, the list is newest first by `occurred_on`, the effective time (wrapping at `day_starts_at`), `captured_at` and `id`, keyset-paged, with all seven indexes in the baseline; **R10**, a new reference to an inactive Category is refused as an inactive Pocket is; **R12**, the three guards: `409 POCKET_IN_USE`, `409 CATEGORY_IN_USE` extended to any Expense, and `409 CURRENCY_LOCKED`, each a lock on the protected row, an `EXISTS` in a later statement, then the write, with every create share-locking the Household, then the Pocket and Category; **R15**, `today` on `GET /me`. The `expenses` table, `UNIQUE (household_id, id)` on `pockets` and `users`, in `00001_baseline.sql` in place, so everyone runs `make db-reset`. |
| 2026-11-24 | Founding and the Pocket invariant (issue #140, PR 2 of 5). Rulings from the maintainer, as they bear on this PR: **R1**, a Household always keeps at least one active Pocket: `DELETE /pockets/{id}` and `PATCH /pockets/{id}` with `active: false` that would leave none are refused, `409 LAST_POCKET` (a new code, no `args`), by one transaction that locks the Household row, counts the other active live Pockets in a later statement and then writes, so two concurrent removals of the last two cannot both pass; deleting an inactive Pocket, deactivating an inactive one and a repeat delete of a deleted one are never refused, and `NOT_FOUND` is decided before `LAST_POCKET`. **R2**, `OnboardingChoiceRequest` gains `pocket_display_name` (required, a Pocket's name rules), and founding creates the Household, the User, the credential and one active Pocket, server-minted UUIDv7, in the one transaction. S1, S2b, S10 and E2 reworded to match. **The SPA founds silently**: register lands on `/onboarding`, which commits the choice itself with both names from i18n ("{{name}}'s Household", "Cash" / "Tunai") and is otherwise only the pending, retry and founding-closed screen; the gate's form and its "You're registering as" line go. Home then shows a one-time `NoticeCard` naming the Household, the Pocket and the currency, carried by router state and never stored (R2, R11; copy the maintainer's). **Pocket Delete and Deactivate follow the refusable-act rule** (#136): the dialog waits, undismissable, and a refusal or failure shows above its actions (ruled 24 Nov 2026). No schema change, no backfill: a Household without a Pocket exists only in a dev database (R19).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| 2026-11-24 | Navigation, ruled by the maintainer ahead of the Expenses slice, from Uruni's Shell (ADR-032, ADR-046, ADR-047). **Q-11 reversed:** the app opens on the dashboard, as Uruni's does, and capture is one tap away (E1 reworded); a capture returns to the dashboard after a save. A fixed bottom bar with five tabs, icon and label each: Home `/`, Expenses `/expenses`, Capture `/capture` (raised, centre, on a rounded square rather than Uruni's circle, the one verb tab, a full screen, never a dialog; no floating button), Budget `/budget`, Settings `/settings`. **Settings is one sectioned screen**, Household, Pockets and You, folding in `/settings/household`, `/settings/user` and `/pockets`; this sets aside #119's "no settings hub" (one screen, not a hub of links). Budget and its Categories stay a tab (an operation, not configuration). The Recycle Bin is a sub-screen at `/expenses/recycle-bin` with "← Expenses" and the Expenses tab lit. The top bar keeps the home link and Sign out; a screen that becomes a tab loses its "← Home". The bar ships with the first Expenses PR, never with tabs that lead nowhere. Recorded in `docs/agents/ui-conventions.md` § Layout and navigation. |
| 2026-11-24 | Expected monthly income (issue #130, PR 5 of 5; #130 itself closed with PR 4, #136). `PATCH /household` writes `expected_monthly_income` (S7): a money string, at least 0, the same rule as `monthly_budget`; `null` clears it and an absent property leaves it alone. It is the first property that `null` clears, so BOOTSTRAP §4 now types a clearable field as `nullable` in the contract, `nullable.Nullable[T]` in Go (oapi-codegen `nullable-type`, which also retypes the two existing nullable `allocation` properties, with the same behaviour), and a set flag beside the value in SQL, still one `UPDATE`. S6 as ruled in R17: the toast of the save that makes the Monthly Budget exceed the income says so, compared exactly on the wire strings, never as floats; nothing persists or is stored. S5's share stays unbuilt (**Q-19**); onboarding is unchanged. The input sits under the Monthly Budget on `/budget`. UI rulings from the maintainer, recorded in `docs/agents/ui-conventions.md`: "(optional)" in the label, a hint under the field, a clearable `MoneySetting` saves a blank as `null`, a save's toast carries the sentence for what it made true, settings stack in one Section with a Save each, amounts compared exactly. `CONTEXT.md` gains the id-ID term (provisional, R16). |
| 2026-11-24 | Delete and restore a Category (issue #130, PR 4 of 5: `DELETE /categories/{id}` and `POST /categories/{id}/restore`, `409 CATEGORY_IN_USE`). Rulings from the maintainer, as they bear on this PR: **R9** (C8), a Category is soft-deleted as a Pocket is (`204`, idempotent, the first `deleted_at` kept, `NAME_TAKEN` on a restore into a held name, one `404` for an unknown or another Household's id) and `CATEGORY_IN_USE` is **refused while the Category holds an allocation, a non-null amount, in a Budget Period other than the current one**, earlier or later, any row counting (a Category an earlier Period held an amount for is part of that Period's record, even if a later version cleared it) while a Period that holds only a "none" row does not; only the current Period's own allocation never blocks, so a Category made today and deleted today is a mistake that can be undone. Deactivating is the way to retire the rest. A repeat delete of a Category already deleted is `204` and is never refused. A delete **writes no allocation** and takes the Category out of every figure of the current Period at once, the days before today included (reads join live Categories). **Ruled by the maintainer (replacing #130's Edge 2): Undo means "as if it was never deleted".** A restore within the Period it was deleted in brings the figures back exactly and writes nothing; one after a following Period was first read (whose copy skipped the Category) **carries the allocation forward**, in the restore's own transaction: the latest state of the nearest earlier Period that holds an allocation for that Category, dated the current Period's first day, so a Commitment always has one (R10 holds). It brings the current Period into being first if no request has, writes nothing for a Category that already has any row in the Period, and nothing for a Daily Category whose latest state is "none" or that never had one. The selection is the carry-forward's own, in one place (`CopySource` and `CopyAllocationsForward`, which take an optional Category), so a future annual plan (Q-20) hooks in there. A restore racing the Period's first read leaves one row and no error (`ON CONFLICT DO NOTHING` on the natural key). Such a Category holds an allocation in an earlier Period, so it can be deactivated but not deleted again. The deleted Category is not carried forward (PR 2's copy joins live Categories). **Race-free:** the delete is one transaction, a `FOR UPDATE` on the Category row, then the check of other Periods' allocations in a **later statement**, then the soft delete; every write of a non-null allocation (the `PATCH /budget` upsert, the create's first allocation, the materialising copy) takes `FOR SHARE` on the row, so an allocation being written for another Period while the delete runs is either seen by the check or refused as not live. The check is not folded into the `UPDATE`'s `WHERE`: under `READ COMMITTED` an `UPDATE` that waited for a lock does not re-run its subquery against what committed meanwhile, and `BOOTSTRAP.md` §4's earlier wording ("inside the delete statement") is corrected. New code `CATEGORY_IN_USE` (`409`, no `args`). No schema change. |
| 2026-11-24 | **Q-21 to Q-25 recorded in §11 as answered** (issue #140, rulings R1, R3, R6, R11, R13): proposed and ruled in the same grilling, so none was ever open. Each requirement they touch (E2, E3, E6, the Ownership fields, `S_future`) is reworded by the #140 PR that builds it. |
| 2026-11-24 | **Q-20 added to §11**: whether D6 and D7 read a Commitment that recurs over N months per Budget Period or over its cycle. Raised by the maintainer about an annual car tax: a twelfth allocated each month already shrinks the Daily Pool in the idle months and the payment touches no daily figure; only the per-Category readings would spike. Recorded so the dashboard slice does not build the per-Period reading by default. |
| 2026-11-23 | Editing Categories and allocations (issue #130, PR 3 of 4: `PATCH /categories/{id}` and `allocations` on `PATCH /budget`; delete and restore follow in PR 4). Rulings from the maintainer, as they bear on this PR: **R1** and **R2**, an allocation change applies to the **current** Budget Period only and past Periods are never touched; **R7**, "from now on" is not built (the recurring default stays deferred to Q-17 and #131), so a change reaches a following Period only through that Period's carry-forward on first read; **R8**, a Category's name follows a Pocket's (`NAME_TAKEN`, case-insensitive, across both buckets) and its `bucket` is not a property of the update, so sending one is `INVALID_JSON_BODY`; **R9**, a rename or a deactivation changes no figure and no allocation; **R10** (C9), `null` for a Commitment's allocation is `VALIDATION {allocation, required}`, `null` for a Daily Category means none, `"0"` is an allocation; **R11**, an allocation is a `MoneyInput` (at most 4 decimals, never rounded). The list of changes is checked before anything is written (a repeated `category_id` is `unique`; a `category_id` that is unknown, another Household's or deleted is `invalid`, one answer for the three), and the Monthly Budget, every allocation and the materialising of the Period are one transaction. The answer, of `GET /budget` and of the `PATCH` alike, is read from one snapshot (for the `PATCH`, after the write commits, so a failed read answers `500` with the change saved). No schema change. |
| 2026-11-23 | Categories and their allocations (issue #130, PR 2 of 4: `GET` and `POST /categories`, the allocation a Category starts with, and what a new Period carries forward; edit, delete and restore follow in PRs 3 and 4). Rulings from the maintainer, as they bear on this PR: **R1**, an allocation is a per-Period value of the Budget, and a Category carries none; **R7**, copy-forward only, with the copy source chosen in one place (`CopySource`), now for the Monthly Budget and the allocations alike (the nearest earlier Period that holds a Monthly Budget or an allocation, else the nearest later one, dated the first day, only non-null allocations of Categories that are not deleted, inactive ones included); **R8**, a Category's name follows a Pocket's, unique across both buckets among the Household's live Categories, and the `bucket` is fixed at creation; **R10** (C9), S8 reworded: an allocation is optional for a Daily Category, required for a Commitment and never cleared, a create with one writes it in the same transaction as the Category, to the Period Today is in, dated Today, and a replay applies none; **R12** (C11), the Commitments Budget, Daily Pool and Unallocated are computed on read from the allocations in force (never stored), pinned by `contract/testdata/budget.json`, and a negative one is sent as such, what a zero or negative Daily Pool shows being the trajectory slice's under Q-06; **R14**, `allocations` has a composite natural key and no `deleted_at`, and a composite foreign key onto `categories (household_id, id)`. Two new tables in `00001_baseline.sql` in place, so everyone runs `make db-reset`. |
| 2026-11-23 | The Monthly Budget (issue #130, PR 1 of 4: the Budget as one Monthly Budget per Budget Period; Categories and allocations follow in PRs 2 to 4, `expected_monthly_income` in PR 5). Rulings from the maintainer, R1 to R18, as they bear on this PR: **R1**, Categories and Budgets are one slice designed around the Budget Period, and an allocation is a per-Period value, not a column on the Category; **R2**, `GET /budget` and `PATCH /budget` address the Period containing the caller's Today and no other, so a past Period keeps what it held (Q-18); **R4**, a Budget is stored per Period, keyed by `year_month` (`YYYY-MM` of the month in which it starts), and its window is derived from the Household's current `period_start_day` each time, so #113 D1 stands; **R5**, the Monthly Budget is versioned within its Period by `effective_on` (the writer's Today): a second change the same Period Day overwrites the first, a later day adds a version, and the first Monthly Budget of a Period is read as in force from its first day (`max(day, first version)`); the one as-of function is `budget.MonthlyBudgetAsOf`; **R6**, a Period is materialised by the first request that finds it missing (`GET`, `HEAD` or `PATCH`), in one transaction with what it carries forward, behind an `ON CONFLICT DO NOTHING` marker, so two concurrent first reads produce one Period; the copy comes from the latest version of the nearest earlier Period that has a Monthly Budget, else the nearest later one, else nothing, dated the Period's first day; **R7**, **the recurring default is deferred** (a scope cut from §4 "copy previous Period's Budget, or use a recurring default": only the copy is built, S12's "unless a recurring default is set" clause is not), recorded as **Q-17**; **R11**, Budget rows carry no `currency` and do not lock `reporting_currency` (N3 amended); **R12**, the Commitments Budget, Daily Pool and Unallocated are computed on the server, exactly, and a negative one is sent as such (S9), what a zero or negative Daily Pool shows being the trajectory slice's, under Q-06; **R13**, Period Day arithmetic is the `period` package, pinned by `contract/testdata/periods.json`, behind an injected clock (`budget.Deps.Now`); **R14**, `budgets` and `monthly_budgets` have composite natural keys and no `deleted_at` (BOOTSTRAP §4). Money is a string at four decimals on the way out, and on the way in an unsigned decimal of at most 16 integer digits and 4 decimals, refused and never rounded. **Q-17, Q-18 and Q-19 added to §11**; Q-19 is S5's unnamed share, so S5's proposal is not built. Two new tables in `00001_baseline.sql` in place, so everyone runs `make db-reset`. |
| 2026-11-23 | Appearance picker (issue #124), a scope addition by the maintainer. **D1 to D6 ratified**: D1, the name is `appearance`, not `theme`, because `theme` already means the palette (`styles/theme.css`, §9) and CONTEXT allows one word per concept, with values `system`, `light`, `dark` and default `system` so nothing changes until a person chooses; D2, `users.appearance text NOT NULL DEFAULT 'system'` behind the named CHECK `users_appearance_known`, `Me.appearance` required, `UpdateMeRequest.appearance` an optional enum, a value outside it or `null` is `INVALID_JSON_BODY`, one more merge column in `PATCH /me`, no new endpoint, an in-place baseline edit (BOOTSTRAP §7.1) so everyone runs `make db-reset`; D3, `theme.css` writes each colour token once as `light-dark()`, with `color-scheme` following the OS unless `data-appearance` names `light` or `dark` (a departure from the draft's shared selector list, which CSS cannot express, ratified 23 Nov), and an external boot script, `frontend/public/appearance-init.js`, applies the cached value before first paint, written over a small table of keys so a later palette picker adds a row and changes no mechanism; D4, signed-out pages follow the cached value else System, sign-out keeps the cache, and the server's value wins once `/me` loads; D5, an Appearance Select on `/settings/user` that saves on change, optimistic, per `docs/agents/ui-conventions.md`; D6, strings in both locales. S4 gains `appearance`; CONTEXT gains Appearance, distinct from the palette; BOOTSTRAP §8 gains the boot script and the cache-then-server rule. Not built: a palette picker, per-device overrides, high-contrast or reduced-motion settings, the State colours (Q-10). |
| 2026-11-22 | Pockets, delete and restore (issue #121, PR 3 of 3). `DELETE /pockets/{id}` is a **soft** delete (`204`: the row stays with `deleted_at` set, the Pocket leaves the list and `PATCH`, and its name is free at once) and `POST /pockets/{id}/restore` is its Undo (`200` with the Pocket, `active` as it was). Both are idempotent on the caller's own Pocket and change no column on a repeat; a delete keeps the first `deleted_at`. An unknown or another Household's id is one `404 NOT_FOUND` for both. A restore into a name another Pocket now holds is `409 NAME_TAKEN` and the Pocket stays deleted; the unique index decides it, so concurrent restores cannot both win or `500`. **`409 POCKET_IN_USE` (R1) is not built:** it arrives with the Expenses slice, inside the delete statement, because no Expense can reference a Pocket yet; the contract has no such code until then. The repo's first `DELETE` is covered by the cross-site guard. The #106 path-parameter table is now run against `DELETE` as well as `PATCH`. BOOTSTRAP §4 (*Soft delete everywhere*, *Tenancy on a path id*), §5.2 and `docs/agents/conventions.md` carry the wire. Frontend, UI rulings from the maintainer (recorded in `docs/agents/ui-conventions.md`): an edit dialog's record-level acts sit in **`DetailActions`** (Uruni #768), a two-column grid of outline buttons below a hairline with the destructive one last, and the footer holds only the dialog's decision (Save); a **destructive tone** (`Button` variant, and DetailActions' destructive text) on `--destructive`, provisionally `#b4453c` light and `#ec8b80` dark until the brand session; Delete is immediate with no confirm and raises the 8 s "Deleted OVO." Undo toast, whose Undo calls restore. |
| 2026-11-22 | UI retrofit to `docs/agents/ui-conventions.md`, all rulings from the maintainer, recorded in that file: one Shell (fixed top bar in Uruni's liquid glass, the placeholder mark linking home, one `max-w-xl` column), `BackLink`, `lib/routes.ts`; `--attention` for every error, `--scrim` with a blur, the light `--muted-foreground` darkened to `#566a78` for AA on `--muted`; settings save by control kind; a shared element catalogue that pages compose with layout classes only, and the rule that a missing element is proposed before it is built; every toast hides on a tap; id-ID domain nouns lowercase mid-sentence; meta-tests for each rule. The mark (`public/icon.svg`) stays a placeholder until the brand session (§9). |
| 2026-11-22 | Pockets, rename and deactivate (issue #121, PR 2 of 3): `PATCH /pockets/{id}` renames (the same name rule and `409 NAME_TAKEN` as at creation) and sets `active` (R1's deactivate and reactivate, an ordinary merge update, never a delete; an inactive Pocket is still listed and still holds its name). An id that is unknown, another Household's or deleted is one `404 NOT_FOUND`; validation comes before the lookup (BOOTSTRAP §4). The session is now answered ahead of a malformed path id (P10, BOOTSTRAP §6). The frontend follows `docs/agents/ui-conventions.md`: edit and create in a URL-driven dialog opened by tapping the row, Deactivate/Reactivate in its footer, one toast per write naming the Pocket. UI rulings from the maintainer, added to that file: reactivating carries the same 8 s Undo as deactivating (every reversible act's toast carries Undo); only a dialog that records money ignores an outside tap (Uruni ADR-046; the first draft of the file said "a dialog that writes", which was a misreading); plus the dialog, row, footer, validation and state rules the builder proposed from Uruni and Balances precedent. |
| 2026-11-22 | UI conventions ratified: `docs/agents/ui-conventions.md`, from a study of Uruni (primary) and Balances (secondary). Rulings from the maintainer: editing one record is a URL-driven dialog; tapping a row opens it, record-level acts sit in its footer; Submit disabled only while pending or unchanged, field errors on blur and submit; errors use an `--attention` token, never red, `--destructive` for Delete only; one Shell with fixed top bar (and fixed bottom tabs once tabs exist), one `max-w-xl` column; sentence case, domain nouns capitalised; Radix Select for short lists, native `<select>` for long ones until a combobox; money grouped live as typed, decimal-aware; toasts name the object; id-ID terms tabled in `CONTEXT.md`. Builders follow the file. For a choice the file doesn't cover, the builder applies the nearest Uruni/Balances precedent as a proposal. The maintainer always confirms it before the PR, and the PR adds it to the file. |
| 2026-11-22 | Base palette: **Shallows**, UI typeface: **Figtree**, self-hosted (§9). The light primary is a deeper step of the study's accent (`#1F74AC`, not `#2E8BC9`) so button text meets WCAG AA. State colours still open. |
| 2026-11-22 | Pockets (issue #121, PR 1 of 3; R1's deactivate and delete and R3's Undo toast are built in PRs 2 and 3). Rulings from Rad, R1 to R9: R1, a Pocket can be **deactivated** (an `active` boolean: it stays in the list, keeps labelling its Expenses and its name, is not offered at capture, reversible) or **deleted** (a soft delete, gone from the UI, gives up its name), two different acts; a Pocket any Expense row references, live or in the Recycle Bin, cannot be deleted (`409 POCKET_IN_USE`, built by the Expenses slice), and the UI offers Deactivate instead; R2, the Recycle Bin is for Expenses only, for now; R3, Undo is a timed toast of 8 seconds, paused on hover, as in Balances; R4, no Pocket search; R5, online-only, the offline queue and everything built on it deferred, while the readiness contract stays (client-generated UUIDv7 ids, a replay-safe `POST`, `captured_at` apart from `occurred_on`); R6, for the Expenses slice, an Expense stores `occurred_on` (a `date`, unchanged) and an optional time of day with no timezone, ordered by date, then time, then `captured_at`; R7, inactive Pockets are hidden unless "Show inactive Pockets" is ticked; R8, **`expense_date_basis` is dropped from MVP** (a scope cut, not a resolved question: no Q-17), see §12; R9, the toast library is `sonner`, as in Balances. The name is `pocket_display_name`, extending #113 D5 (S10), at most 60 code points and unique among live Pockets, active or inactive, case-insensitively, `409 NAME_TAKEN`; a create is idempotent on the client-supplied UUIDv7 (`200` for a replay of a live Pocket, `409 ID_TAKEN` for another Household's id or the caller's own deleted one); the table is added to `00001_baseline.sql` in place (`make db-reset`). S10 and S11 reworded. |
| 2026-11-20 | User settings (issue #119). Rulings from Rad, D1 to D8, ratified as recommended: three operations, not one `PATCH` (`PATCH /me` for name, language and zone; `POST /auth/local/change-password` and `POST /auth/local/change-email`, behind the disabled-local gate); a password change revokes every session the User holds, the caller's included, and mints one for the caller in the same transaction, an email change touches none; no email verification, the change is immediate, because there is no mail transport; a wrong current password is `403 INVALID_CURRENT_PASSWORD` with a backoff keyed `current-password:<user id>`, shared by both operations; `time_zone` is validated server-side and the binary embeds `time/tzdata`, Period Day math is not touched and the client derives none; the handlers live in `backend/internal/auth/`; the settings screen is `/settings/user`, three forms, no settings hub. S4 gains the password and each User's own-only rule, S2b the current-password clause. Handed forward: the CLI password reset S2b describes is not built (#118), and what the trajectory slice owes a `time_zone` change. |
| 2026-11-20 | Household settings (issue #113). Rulings from Rad: D1, a `period_start_day` change takes effect at once and re-derives every Period window, past and current, from the current value, with nothing stored and one line of helper text, never a confirmation; D2, `reporting_currency` is writable with no guard until money rows exist, and multi-currency stays out of MVP as a planned item, recorded as **Q-16**; D3, accepted currency codes are ISO 4217, checked server-side; D4, three fields are writable now, and each later S3 field is one additive property; D5, `flat` becomes `fixed` (CONTEXT, §4 and the trajectory already said `fixed`), and the unqualified name field, which meant two things, is retired for `household_display_name` and `user_display_name` on the wire, in the database, in Go and in i18n keys; D6, the update convention (PATCH, merge semantics, last write wins per field, `BOOTSTRAP.md` §4); D7, the handler lives in `backend/internal/household/`. S3 and S4 renamed and S3 given its ranges; N3 records `expected_monthly_income`'s missing currency column; §4 Out marks Multi-currency `[OPEN Q-16]`. |
| 2026-11-19 | Founding: self-registration and the onboarding gate (issue #108, found-only). Rulings from Rad: open registration with founding gated by `FOUNDING_DISABLED`, following Balances' code rather than its self-hosting notes; register creates no account, only a 15-minute handshake; the gate offers "found" only until invitations land; a registered address is `409 EMAIL_TAKEN` (enumeration accepted on register, login unchanged); Balances' password policy exactly; Household and User ids server-generated at founding (an exception to client-generated keys, which stand for domain POSTs); the Household name is pre-filled by the frontend from i18n and capped at 60 code points. S1 and S2b updated. |
| 2026-11-19 | The Kotlin learning track is dropped; Afloat is Go-only. The Kotlin backend, the cross-backend parity requirement and the Flyway migration format are removed: migrations are hand-written goose files in `backend/internal/migrations/`, the database is `afloat`, and the conformance harness tests the one backend against its cases. N5a, N6–N8a updated to match. |
| 2026-09-26 | Trajectory fixture and Go calculation (issue #73, BOOTSTRAP.md §11 step 8 part A). Rulings R1–R4: R1, allowance figures (Baseline Daily Budget, Today's Allowance, Left to Spend Today, Forward Daily Rate) floor at 4dp on the server, toward −∞; R2, Trajectory Variance and Buffer Days go on the wire half-up (half away from zero) at 4dp, and State is decided from exact, unrounded values with no division; R3, the warm-up floor and the two State thresholds are arguments to the calculation, carried as fixture defaults with per-row overrides — Q-05 stays open; R4, the Q-04 display cap and the Q-06 fully-committed presentation stay out of scope, while the mid-period Budget change's clamp *arithmetic* is in scope. |
| 2026-09-13 | Draft 2 — technical-gate session. Resolved Q-01, Q-02, Q-03, Q-07, Q-09, Q-11, Q-12. Added §4.1 Planned and committed; N5a server-side trajectory; N7a contract-first; N8/N8a migration scheme and two databases; N12a i18n from day one. `BOOTSTRAP.md` added as the scaffold sheet. |
| 2026-09-13 | Draft 1. Synthesised from the two scratch drafts and a grill session. Decisions taken: Household-first tenancy mirroring Balances; two-bucket Commitment split in MVP; configurable `period_start_day`; `expected_monthly_income` as the sole inbound integration; "Taking on water" replacing "Sinking"; no mascot; hero figure reframed from *remaining daily allowance* to *left to spend today*; variance settled-through-yesterday; offline queue deferred but its contract locked. |
