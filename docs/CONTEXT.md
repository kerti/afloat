# Afloat

A household spending-trajectory app. It answers one question — *how much can I safely spend from here
to the end of the period?* — from expenses the household records itself. Net-worth tracking is a
deliberate non-feature; that is [Balances](https://github.com/kerti/balances-v2).

> **Status:** Draft 1 — 13 September 2026. Companion to [`VISION.md`](VISION.md) (why) and
> [`PRD.md`](PRD.md) (what and when). This document owns **language** and **arithmetic**.
> Items marked **[OPEN Q-nn]** are unresolved and cross-referenced in `PRD.md` §11.

**Canonical casing:** the product is **"Afloat"**; the adjective and the State are lowercase
*afloat*. Domain nouns are capitalised in prose when they mean the modelled thing (a Pocket, an
Expense, the Daily Pool).

---

## Language

### Identity and ownership

These mirror Balances exactly, deliberately. Where a definition is identical, it is stated here
anyway so this document stands alone.

**Household**: The unit of access and aggregation — the people sharing economic life. Every Expense,
Budget, Category, Pocket and setting belongs to exactly one Household. Carries a
`household_display_name`, `reporting_currency` (default `IDR`), `period_start_day`, `day_starts_at`,
`allowance_mode` (`adaptive` or `fixed`) and `expected_monthly_income`. _Avoid_: Family, Team, Tenant,
Account.

**User**: An individual member of a Household. Belongs to exactly one Household; all Users have full
read/write access to all of its data. Carries `user_display_name`, `email`, `locale` (default `en-GB`),
`time_zone` (default `Asia/Jakarta`) and `appearance` (default `system`). `email` is the sign-in handle,
never the identity. `time_zone` is an input to Today and is never derived by the client. In the UI a User
is a **Member** (id-ID *anggota*) and Settings' Members section lists them; in prose and code the term is
User. _Avoid_: Account (reserved for the auth identity in prose only).

**Invitation**: A one-time offer, made by a User to an email address that User types, to join the
Household. Delivered as a link shown once in the UI; it works once and lives 72 hours. Opening it shows the
Household, and one step takes the person's name and a password and creates the User under that address: the
address is the new account's email, and possession of the link is the proof of it (no email exists in MVP).
The inviter **invites**, the person **joins**; a pending Invitation can be **revoked**, which ends it at
once and cannot be undone (Delete, in Afloat, means soft delete with Undo). _Avoid_: Invite as a noun,
Request, Token (an implementation word), Accept (the column is `accepted_at`; prose and UI say join).

**Appearance**: A User's choice of light or dark: `system` (follow the device, the default), `light` or
`dark`. Stored per User on the server, so it follows the person across devices, and applied by the client
alone. It is not the palette: Shallows is the one palette (PRD §9), and the palette is what `theme.css`
and "theme" name in the frontend. Appearance chooses which values of that palette show. _Avoid_: Theme
(means the palette), Mode, Dark mode (one of the three values, not the setting).

**Ownership** (Expense attribute): **SoleOwner** — attributed to a specific User for breakdown
purposes; **Joint** — attributed to the Household as a whole. Ownership expresses the Household's
*intent* for attribution, never who physically paid. **Joint** is the default, and the control that sets it
appears once the Household has a second User.

### Time

**Budget Period**: The window a Budget covers. Runs from `period_start_day` of one calendar month to
the day before `period_start_day` of the next, inclusive. With the default `period_start_day = 1` a
Period is exactly a calendar month; with `25` it runs the 25th to the 24th. A Period is identified by
the `year_month` of the calendar month **in which it starts**. _Avoid_: Month, Cycle. (Note the
divergence from Balances, where `year_month` is always a strict calendar month.) A Period's window is
always derived from the Household's current `period_start_day`, which is 1 to 28 so that every Period
starts on a day every month has. Changing it re-cuts the window of every Period, past and in progress,
at once; nothing records the value a Period was lived under.

**Period Day**: One day of a Budget Period, bounded by `day_starts_at` rather than midnight. Default
`04:00` local: an Expense captured at 01:00 falls on the previous Period Day. This matters because
the headline figure is a *daily* one, and midnight is not where a household's day ends.

**Today**: The Period Day containing `now` in the User's `time_zone`, offset by `day_starts_at`.

**Days Remaining**: The count of Period Days from Today to the Period's last day, **inclusive of
Today**. On the last day of a Period, Days Remaining is 1, never 0.

**Days Elapsed**: The count of Period Days strictly before Today, i.e. **settled** days. On day one
of a Period, Days Elapsed is 0.

**Current Period** and **past Period**: The current Period is the Budget Period that contains Today. A
**past Period** is one whose last day is before Today. Neither is "closed", "finished" or a "month": a past
Period's Budget and Expenses stay editable (#172), and it has no state of its own beyond what its figures
read. A Period with no Monthly Budget is a **gap**. Past Periods can be read on Home (`GET /dashboard?period=`,
CONTEXT §Past Periods) and their Budget read and edited (`GET` and `PATCH /budget?period=`); a future Period cannot be named (Q-18).

### Money and buckets

**Monthly Budget**: The Household's total intended spend for a Budget Period. **Authoritative** — it
is a figure the Household sets, never a sum derived from Categories. _Avoid_: Limit, Cap, Target
(each implies enforcement Afloat does not perform).

**Category**: A household-defined bucket an Expense is classified into — Groceries, Transport, Rent.
Each Category carries a name and a `bucket` of `daily` or `commitment` (below; in the UI it is the
Category's **Kind**), chosen at creation and **switchable** (#312): a switch writes that one column and
nothing else, and **every Period, the past ones included, then reads the Category the new way at once**:
its allocation moves between the Commitments Budget and Unallocated, and its Expenses between the daily
bucket's spend and the Commitment's `paid`, so the Daily Pool, the pace, the State and the Commitments of every
Period are recomputed (§Recalculation). Nothing is rewritten, so **Undo is switching it back**, which restores
every figure exactly; a switch is never refused for what it does to a figure, and there is no confirmation
step. What is planned for it is its **allocation**, which belongs to a Period's Budget, not to the Category.
_Avoid_: Budget (as a noun for a category — the scratch drafts' term "Budget/category" is retired), Tag.

**Budget**: The Household's plan for one Budget Period: its Monthly Budget and its Category
allocations. There is one per Period, stored as one Monthly Budget row and one row per allocation, and
**an edit overwrites it**: an edit anywhere in the Period redraws every figure of the whole Period, the days
before the edit included (see Mid-period Budget changes), and the Period keeps no account of its edits. The
**current** Period's Budget comes into being on the first read of that Period, carrying forward the nearest
earlier Period's Budget as it stands, if one had a Budget. **The only read that writes is the current
Period's first read** (#172 ruling 9, as clarified on 1 Dec 2026): a read that names a past Period, a gap
included, never brings it into being, so a Period nobody set a Budget for stays a gap. **A write to a past Period
is an ordinary write** (#172 ruling 11): it overwrites that Period's own rows and changes no other Period, and
one to a gap (a Period with no Monthly Budget row, one that holds only its marker included) brings the gap into
being, carrying the nearest earlier Period's Budget forward before the change lands on it, over nothing the Period
already holds; one before the Household's first Period with a Monthly Budget is refused. A Period's window (derived from
`period_start_day`) and the rows stored for it are separate things: changing `period_start_day`
re-cuts the window and moves which label Today falls in, and rewrites no row.

**Allocation**: What a Category is planned at **in one Budget Period**: a value of that Period's Budget,
not a property of the Category, so a Period's allocation never moves when a later Period's does.
Optional for **both Kinds** (#312, ruling 4); zero is an allocation, and so can be cleared: "none" is a value
too. **A Commitment with none reads as Rp0** in the Commitments Budget (and its row on Home reads zero). None
and zero add the same to every figure but differ in three places, left as they are: what is carried (a following
Period carries a zero but nothing for a "none"), what `CATEGORY_IN_USE` counts (only a non-null allocation), and
whether a past Period lists a Commitment that has no Expense there (a zero lists it, a "none" does not). Changing one changes the
**current** Period's Budget only; a following Period carries it forward as it stands when it is first
read. A Commitment's allocation is part of the Commitments Budget and so moves the Daily Pool; a Daily
Category's moves only Unallocated. A Category's Kind decides which of the two it is, in every Period.

**Deleting a Category** is soft and is the Undo-able act: it takes the Category out of every figure of the
current Period at once, touches no allocation row, and a put-back returns the figures exactly. It is
refused (`CATEGORY_IN_USE`) while any **other** Period holds an allocation for the Category, because that
Period's Budget is a record; the current Period's own allocation never blocks. A Category that cannot be
deleted is **deactivated**, which changes no figure. **Putting back** is "as if it was never deleted": within the Period it was
deleted in the figures come back exactly; after a following Period was first read (its carry-forward
skipped the Category) the put-back gives the Category what that carry-forward would have, its allocation
as it stands in the nearest earlier Period that holds one for it. A Daily Category whose allocation there
is "none", or that never had one, comes back with none. **Each User's Today comes from their own time zone**, so a
Household's members can sit in different Periods, and one may have first read Period N+1 while another still in N
creates a Category with an allocation or puts one back (#133): the create and the put-back then carry the Category
into every later Period that already exists, oldest first, by the same rule (an absent row is filled, a row already
there is never overwritten, so an edit is not cascaded), and each of them ends as it would have had the write landed first.
A Category so carried holds an amount in a later Period, so deleting it is refused as in use (`CATEGORY_IN_USE`), as it is
for any Category a following Period has carried; that refusal is #313's to revisit.

> **Cross-app note:** Balances reserves **Category** for *Income* categories and **Tag** for
> user-defined grouping labels. Afloat's Category is a *spending* bucket. The two apps own separate
> vocabularies; the collision is documented rather than resolved. See §Flagged ambiguities.

**Commitment**: A Category whose spending is large, largely non-discretionary, and lumpy in time —
rent, insurance premiums, school fees, annual taxes, a planned appliance purchase. Commitment
spending is **excluded from every daily figure**: it does not reduce the Daily Pool's per-day maths,
does not move Trajectory Variance, and does not affect State. A Commitment Category normally has an
allocation, which is what sets the money aside in the Daily Pool; one with none sets nothing aside (it reads as
Rp0, #312 ruling 4) but its spending is still left out of the daily figures and still reported as `paid`.
_Avoid_: Fixed cost, Bill.

**Daily Category**: Any Category that is not a Commitment. Its allocation is optional, as a Commitment's is.

**Commitments Budget**: `Σ allocation` over Commitment Categories for the Period.

**paid** (a Commitment's): the signed `Σ amount` of live Expenses in that Commitment Category with
`occurred_on` in the Period and on or before Today. A refund counts negative; a future-dated Expense
counts only once its day arrives. Read per Budget Period (Q-20, interim): a payment that covers more
than one Period, such as an annual premium, reads as over in the Period it falls in and as still
due in the others, which is accepted until the plan object (PRD §12).

**still due** (a Commitment's): `allocation − paid`, with the allocation in force. Signed and
never clamped: below zero, more was paid than was set aside. The panel's total row uses the same
formula over the sums: `Commitments Budget − Σ paid`. An inactive Commitment counts in both, as it
does in the Commitments Budget.

**All spending**: the signed `Σ amount` of every live Expense dated in the Period and on or before Today, the
daily bucket and the Commitment Categories together (an uncategorised Expense is Daily and is in it). It is what
Home's Totals row of that name reads against the Monthly Budget, and what the chart's `actual_all` and
`day_spent_all` are made of (the line and the stacked bar "Include Commitments" adds, #306; the Commitments' own
share of a day is `day_spent_commitments`). It exists to be shown: it **never feeds
State, Trajectory Variance, the pace or any figure of the Calculation spec**, which stay daily-bucket only.
_Avoid_: Total spending, Gross spend.

**Daily Pool** (`P`): `Monthly Budget − Commitments Budget`. The money the daily figures divide. This
single subtraction is why a rent payment on day two does not report a catastrophe.

**Unallocated**: `Daily Pool − Σ allocation over Daily Categories`. May be positive (headroom the
Household has not assigned) or negative (Category allocations promise more than the Budget holds).
Both are shown; neither is an error. This exists because Monthly Budget is authoritative and Category
allocations are advisory — the two are allowed to disagree, visibly.

**Expense**: The core record. A single outflow of money, at a moment, from a Pocket, classified into
a Category. Fields: `id` (client-generated UUIDv7), `occurred_on` (the Period Day it counts against;
Today, as the server reckons it, unless the person picks another), `occurred_time` (the time of day
it happened, optional, no timezone; orders a day's Expenses, falling back to `captured_at`),
`captured_at` (when it was recorded, stamped by the server), `amount`, `currency`, `pocket_id`, `category_id` (nullable),
`description` (free text, optional), `ownership` and, for a SoleOwner Expense, `owner_user_id`. _Avoid_: Transaction (implies a two-sided event
Afloat does not model), Entry, Spend (as a noun).

**Pocket**: A practical container the Household spends *from* — OVO, GoPay, a specific debit card,
cash in a wallet, a credit card. A Pocket exists so the Household can see where spending flows and so
that real-world behavioural barriers ("transport comes out of GoPay") are visible in the data. A
Pocket **holds no balance, has no transfers, and is never reconciled.** Fields: `id`
(client-generated UUIDv7), `pocket_display_name` (at most 60 code points, unique among the
Household's Pockets that are not deleted, case-insensitively), `active`. **Every Expense has exactly
one Pocket, and a Household always has at least one active Pocket**: founding creates the first, and
a delete or deactivate that would leave none is refused (`LAST_POCKET`), so capture is never blocked
for want of one. _Avoid_: Account, Wallet (both imply a balance), Source.

**Deactivate / Inactive**: Retiring a Pocket or Category that has history. An **Inactive** one stays
in the list, keeps its name, keeps labelling its Expenses and keeps its place in breakdowns; it is
only not offered for new capture: no new Expense names it, and no edit moves an Expense into it. An
Expense already in it stays, and deactivating is reversible. It is not a delete: a deleted Pocket is a
soft-deleted row, gone from the UI, that gives up its name and is refused while any Expense
references it; it can be put back (the Undo of a delete) unless another Pocket has taken the name. Neither act edits, moves or removes an Expense, or changes a figure. _Avoid_: Archive,
Close, Disable (each leaves it unclear whether history survives).

**Delete**: In Afloat, always a soft delete: the row is marked deleted, leaves every list and figure,
and can be brought back (Undo, or the Recycle Bin for an Expense). Nothing has a hard delete
(`BOOTSTRAP.md` §4), except that a **Restore** replaces the Household's rows with a Backup's (below).
Revoking an Invitation is not a Delete: it ends the Invitation for good.
_Avoid_: Remove, Erase.

**Recycle Bin**: Where a deleted Expense goes. Deleting an Expense is a soft delete: it leaves every
list and figure, and can be put back from the Recycle Bin at any time. The Recycle Bin never empties;
nothing in it is ever erased, **except that a Restore replaces it with the Backup's** (#243, G7): after one,
the Recycle Bin holds what it held when the Backup was taken. It holds Expenses only. A deleted Expense still counts as using its
Pocket and Category, so neither can be deleted (only deactivated) once it has labelled one. Putting back
an Expense never changes what it was: it comes back in the Pocket and Category it had, even one
deactivated since. The act is **Put back** (id-ID: Kembalikan); **Restore** is for Backups only (§Backups). _Avoid_:
Trash, Archive, Restore (for this act).

> **A Pocket is not a Balances Asset.** The same real-world OVO account may be a bank-account Asset in
> Balances and a Pocket in Afloat. They are unrelated records with unrelated purposes and must never
> be reconciled against each other. See §Flagged ambiguities.

**Top-up**: Moving money into a Pocket (bank → OVO, ATM withdrawal → cash wallet). **A top-up is not
an Expense.** The spend is the Expense; the top-up is invisible to Afloat. Recording top-ups
double-counts and is the single most likely way for a Household to corrupt its own numbers.

### Trajectory

**Baseline Daily Budget** (`B`): The slope of the target line: *"the daily number if spending were even
across the Period."* It is `Daily Pool ÷ Total Period Days`, and never below zero: one slope for every day
of the Period, since a Period has one Budget and the line is straight (see Mid-period
Budget changes). It is zero when the Household is **fully committed**. Used for the target line and for
reading the State.

**Today's Allowance** (`A`): The adaptive per-day figure for Today. It is **frozen against today's
spending**: it is made from settled days only, so buying a coffee does not move it. A rate that fell
every time you bought coffee would punish in real time, which §3 of `VISION.md` forbids. It is not
frozen against recomputation: nothing is stored (Recalculation, below), so it still moves inside the
day when something else it is made from changes: a future-dated Expense, an edit of a past Expense, a
change of the Budget, or a switch of a Category's Kind.

**Left to Spend Today**: `Today's Allowance − today's daily-bucket spend`. **This is the hero figure.**
It ticks down through the day, which is correct — it is a wallet, not a grade. May go negative, and is
displayed as such rather than clamped to zero.

**Forward Daily Rate**: What each remaining day *after* Today is worth at the current position. A
secondary figure, undefined on the last day of a Period (rendered "—").

**Remaining Daily Pool**: `P' − S_settled`: what the Available Pool still holds after the spending that
has settled before Today. In adaptive mode it is the number Today's Allowance is made of (`A × r` before the
floor), so it reconciles with Days Remaining and the allowance beside it: a pool of 6.000.000 with 3.000.000
settled and 15 days left reads 3.000.000, and the allowance is 200.000. In fixed mode the allowance is the
baseline and the two no longer reconcile; the figure is the same. It is frozen through Today (Today's spending is
no part of it), signed, and like every daily figure leaves out Commitments; zero or below is the Available
Pool used up. D8's money figure, shown with Days Remaining. _Avoid_: Remaining Budget (a Budget is the whole
plan), Remaining Daily Allowance.

**Trajectory Variance** (`V`): `T(e) − settled daily-bucket spend`, where `T(e) = B × e` is the target
line's cumulative target through the settled days.
Positive means under pace. Computed on **settled days only** — it does not move during Today. This
keeps the live wallet figure and the trend signal from restating the same fact against each other,
and stops the variance from lurching at every purchase. It is a money figure, and what the Household
reads as the pace. Not sent on the wire while the Household is fully committed, nor on a Period's
first day, when nothing has settled (`e = 0`, so `V = 0`) and there is no pace to say (Home keeps the pace
rows there, reading "Starts tomorrow", so nothing shifts on day two; a row's placeholder, not a State). **How it is said (PRD D3, #155 R8):** positive
is a **surplus** (less spent than the target) and negative is a **deficit** (more spent), the whole
amount unsigned and unabbreviated ("Rp420.000 surplus against the target"); an amount that shows as zero
in the currency's own decimals reads **"Even"**, so the words follow the amount as displayed and not the
raw sign. The words carry no direction: "ahead" and "behind" were retired on 16 Dec 2026 (#186), because
either could be read as the spending's direction or the Household's.

**Buffer Days**: `Trajectory Variance ÷ the Baseline Daily Budget`, signed, in days: how many
days' worth of baseline the Household has in surplus or in deficit. It is the input to State, and it scales with
Budget size automatically, so State thresholds need no per-Household tuning. It is not what the Household
is shown first: the pace is stated in money (Trajectory Variance), and Buffer Days is on the wire as
`trajectory.buffer_days` (four decimals, half-up) and shown under it as the pace in days, at one decimal
(ruled 29 Nov 2026, overruling #155 R7, which had kept it off the wire).
Undefined while fully committed.

**Spent Share**: How much of the Daily Pool the Household has spent, as a whole percent rounded toward
zero: `daily-bucket spend counted so far ÷ P × 100`, truncated (99.6% is 99, and 100 only once the pool
is reached). "Counted so far" is what the chart's in-progress point holds as its `actual`, `S_settled +
S_today` for the current Period, and `S` (the whole Period, every day settled) for a past one. It may
exceed 100 (130: more is spent than the pool holds), is signed where the spend is (net refunds make a
negative share, rounded toward zero as well, so -0.4% is 0 and never -0), and does not exist while the
Daily Pool is zero or below, there being no share of nothing. Worked on the server from the exact
scaled integers and sent as `spent_share` on `trajectory` and on `outcome`; it is what the dial's ring
and its "<percent> spent" label are made of, and the arc is drawn from the whole percent, so the two
never disagree. It is not the per-row share of an allocation (D6, D7), which stays a display-only ratio
in the client. Not a score: no threshold is attached to it, and 100 is a number, not a limit.
_Avoid_: Percent spent, Burn rate, Usage (each reads as a gauge or a verdict, PRD D9).

**Today Elapsed**: How much of Today has gone by, as a whole percent rounded toward zero, 0 to 99 (100
is the next Period Day's 0). Worked on the server at the request's one clock, in the Household's time
zone, between Today's real first instant (the wall clock reaching `day_starts_at`) and the next Period Day's, so a day
that holds a daylight-saving change is 23 or 25 hours long and the share is of that length. Sent as
`today_elapsed_share` on `trajectory` (the current Period only, a past Period has no Today), present
whenever there is a trajectory, fully committed included; it is the length of the arc the dial draws
from the Today marker into Today's slot, and it moves when the dashboard is read again, never on a timer. _Avoid_: Time
left, Day progress.

**Fully committed**: The Household's Baseline Daily Budget is zero, which is exactly when its Daily Pool
is at or below zero: the Commitments Budget meets or exceeds the Monthly Budget, so the target line is flat
at zero. It is a statement about **the target line, not about money**: a Monthly Budget of 6.000.000 with
Commitments of 7.000.000 is fully committed, and so is one of 7.000.000 with Commitments of
exactly 7.000.000, a pool of exactly zero. A change of the Budget is no longer a way to get there: a cut to 2.500.000 on
day 16 with 1.000.000 settled leaves a pool of 2.500.000 over 30 days, a baseline of 83.333 and a State.
With no pace to read there is no State, no Baseline Daily Budget and no Trajectory Variance; Today's
Allowance and Left to Spend Today are still answered, and a fixed-mode allowance is 0. Nothing says the
plan is used up.
_Avoid_: used up, exhausted, spent (each says something about money).

**Available Pool used up**: `P' − S_settled ≤ 0`: what the Household has settled is at or past what the
pool held. It is a statement **about money, and independent of fully committed**: it can hold with a
healthy baseline. Adaptive Today's Allowance is zero or negative, and is shown as it is, negative as
negative; the State is computed as usual, and usually reads *taking on water*, though not always (a future-dated
Expense can use the pool up while the settled pace is afloat, and warm-up reads afloat).

**State**: One of `afloat` | `drifting` | `taking_on_water`. See §Calculation spec. There is none while
fully committed. In the UI it is its name alone, **Afloat**, **Drifting** or **Taking on water**, beside
the numbers: no colour, no gloss, no sentence about it (PRD D2, #155 R12); the waterline arrives with
the brand session. It reads `afloat` on day one and while the warm-up pins it.

### Backups

**Backup**: One file holding one Household's whole state at an instant: its settings, its Users' names and
emails, and every Pocket, Category, Budget row and Expense, soft-deleted ones included, so the Recycle Bin
comes with it. A Backup holds **no password hash and no session**. It is one gzipped JSON format whatever its
kind, readable on any instance. The kinds: a **scheduled** Backup (the app writes it in the background, when
the Household has changed and the last scheduled one is a day old, less five minutes), a **manual** one (a Member took it) and a
**pre-restore** one (the app writes it before every Restore and it never leaves the server). A Backup is kept on
the server and, when the Household sets it, uploaded to **off-site storage**; a Member may also have the newest
sent to them, encrypted, as **Backups by mail**. Settings shows when the last one
was taken, as one plain line. It is not the spreadsheet download. _Avoid_: Dump, Export (the spreadsheet
download, PRD §4.1), Snapshot, Archive.

**Restore**: Replacing the Household's state with a Backup's, after showing how many rows of each kind leave and
how many come back, and after the Member's password. It is for **Backups only**: undoing a delete is **Put
back**. A Restore never deletes a User or the Household. It signs out everyone in the Household but the Member
restoring, whose other devices are signed out too, and it is the one act that
hard-deletes Household rows (BOOTSTRAP §4). The operator's `afloat restore` loads a Backup into an instance that
lost the Household, and refuses one that still holds it; a Restore in the app refuses a Backup that holds a Member the instance
never had, and one that leaves out the Member restoring it, who joined after it was taken. _Avoid_: Recover, Rollback, Import (template-based spreadsheet ingest, PRD §4.1).

**Undo last Restore**: The one step back to the **pre-restore** Backup that the Household's last Restore wrote,
offered only while nothing a Restore writes has changed since: the Household's settings, Pockets, Categories,
Budget rows, Monthly Budgets, allocations or Expenses. A change to a Member does not end it, and nor does a
Budget Period Afloat opened on its own at its first read, holding exactly what was carried forward. It is itself a
Restore, after the Member's password, so it can be undone in turn. A Member who joined
after that Backup was taken is not offered it. Once the offer is over, the way back is to
restore the pre-restore Backup from the list. _Avoid_: Revert, Rollback; it is not **Put back**, which undoes a
delete.

**Database copy**: The operator's copy of the **whole instance** database, every Household and the sign-in
state included, which the app makes with `VACUUM INTO` before an upgrade so the previous version can be run
again. It is for the operator only, never listed in Settings, never uploaded, and is **not a Backup** and
cannot be restored by Restore. _Avoid_: Backup, Snapshot.

**Off-site storage**: S3-compatible object storage that a Household names in its Settings. Its scheduled and
manual Backups are uploaded there, encrypted with the Household's **Backup passphrase** (age), and the app never
deletes anything there. Removing it keeps the Backup passphrase. _Avoid_: **Bucket** (it already means Daily and
Commitment, §Money and buckets; S3's own word is a detail of the storage), Cloud, Sync.

**Mail**: A message the app sends to a Member's own **email**, and the transport that sends it. It is on only
when the operator has set up an SMTP server, and it is never on in the demo: with mail off, Settings shows no
mail setting and nothing is sent. Mail carries two things only, **Alerts** and **Backups by mail**, and never a
reminder, a nudge, a sign-in link or token, a tracking pixel or a plain Backup, and it carries no link at all until
Afloat has a configured public URL (ADR 0009). The words differ on purpose: **email** is the address
(`users.email`), **mail** is what is sent to it. Invitations and password reset by email stay
planned and are not mail in this sense (PRD §4.1). _Avoid_: Notification, Reminder (both out of scope, PRD §4),
Newsletter.

**Alert**: A short mail, with no attachment, about the Backups themselves and about nothing else. There are
four: a **Restore alert** when a Restore was done, a Restore alert when a Restore was undone (Undo last restore,
#374), the **off-site alert** (off-site storage has been failing for 24 hours; a second mail says it recovered)
and the **too-large alert** (a Backup was too large to attach). **Alert** is the family. A Member's **Backup
alerts** setting, on or off and **on by default**, is the switch that covers the off-site alert and its
recovery, and no other. **A Restore alert goes to every Member of the Household whatever that switch
says**: it is a tripwire for a Household's whole state being replaced, not a preference. `afloat restore` sends
it too, or prints that no one was told. **The too-large alert** is the no-file mail of a Backup by mail and goes
whatever the switch says, since the Member asked for the Backups. Each is sent once per event, in the recipient's
language. _Avoid_: Notification, Reminder, Warning, Notice.

**Backups by mail**: A Member's setting for their own mailbox, with a **frequency** of **off** (the default),
**daily** or **weekly**. On, the app mails that Member the Household's newest scheduled or manual Backup,
encrypted under the **Backup passphrase**, whenever it differs from the last one mailed to them (daily: at most
one in any 24 hours; weekly: at most one in any 7 days). A file over the size limit the operator sets is not
attached: the mail goes without it and says so. Turning it on asks for the current password. _Avoid_: Email backup, Subscription, Digest, Cadence and
Schedule (for the frequency; the scheduler writes Backups and this only sends them).

**Send a Backup now**: The act of mailing the newest Backup, encrypted, to the Member who asks and to no one
else, whether or not it changed since the last one mailed; it never takes a Backup. It is available while mail is
on, whatever the frequency, asks for the current password every time, and waits out a minimum gap after the
Member's last mail (10 minutes by default; the operator may set no gap). _Avoid_: Send now, Mail me a backup.

**Backup passphrase**: The Household's one passphrase for every Backup that leaves the server, an off-site copy
or a Backup by mail, both encrypted with age under it. Any Member sets, changes or clears it, with their current
password; it must exist before Backups by mail is turned on, and it cannot be cleared while off-site storage is
set or any Member has Backups by mail on. It lives in the off-site settings file beside the database, **never in
the database and never in a Backup**, and removing off-site storage keeps it. Changing it
raises its **key generation**, the `k<N>` in the name of every encrypted file; a lost passphrase is unrecoverable
and locks every copy encrypted under it. _Avoid_: Password (a Member's sign-in), Off-site passphrase (it no
longer belongs to off-site storage), Encryption key, Key (the access and secret keys are off-site storage's).

**Dormant**: A User with no credential: present, owns data, cannot sign in. `afloat reset-password` refuses a
dormant User, because a reset only replaces a password that exists; `afloat restore` sets one for each live
User of a Household it loads, and never loads a Household the instance already holds. _Avoid_: Inactive (a Pocket's or
Category's state), Disabled, Deactivated.

### Indonesian (id-ID) terms

The one id-ID word for each term. A slice that first shows a term in the UI adds its row here in the
same PR (`docs/agents/ui-conventions.md` § Copy); a translation is never decided only in the locale
JSON. Blank means not yet in the UI.

| Term | id-ID | Since |
|---|---|---|
| Household | rumah tangga | founding (#109), Household settings (#117) |
| User (in the UI: Member) | anggota | approved 2 Dec 2026 (invitations) |
| Invitation | undangan | approved 2 Dec 2026 (invitations) |
| Invitation link | tautan undangan | confirmed by the maintainer (#205): "tautan" is the common Indonesian word for a link |
| Invite someone (the act) | undang seseorang | approved 3 Dec 2026 (#206), provisional |
| Pending invitations | undangan tertunda | approved 3 Dec 2026 (#206), provisional |
| Revoke (an Invitation) | batalkan (undangan) | approved 3 Dec 2026 (#206), provisional; the button reads "Batalkan", its name "Batalkan undangan untuk {{email}}" |
| "(you)" beside the caller in Members | (Anda) | approved 3 Dec 2026 (#206), provisional; text, not a badge |
| Ownership | kepemilikan | approved 2 Dec 2026 (invitations) |
| Joint (Ownership) | bersama | approved 2 Dec 2026 (invitations) |
| Pocket | kantong | approved 22 Nov 2026 (#121) |
| Deactivate / Inactive | nonaktifkan / nonaktif | Pockets PR 2 (#125) |
| Delete | hapus | Pockets PR 3 (#121) |
| Home (the screen) | Beranda | UI retrofit |
| Period | periode anggaran | Household settings (#117) |
| Expense | | |
| Category | kategori | Categories (#130 PR 2), provisional (R16) |
| Daily (bucket) | harian | Categories (#130 PR 2), provisional (R16) |
| Commitment (bucket) | komitmen | Categories (#130 PR 2), provisional (R16); no settled word |
| `bucket` (the field, as a user reads it: **Kind**) | jenis | Categories (#130 PR 2), provisional (R16); en-GB word is "Kind" |
| Allocation | alokasi | Categories (#130 PR 2), provisional (R16) |
| Budget | anggaran | Budget (#130 PR 1), provisional (R16) |
| Monthly Budget | anggaran bulanan | Budget (#130 PR 1), provisional (R16) |
| Commitments Budget | anggaran komitmen | Budget (#130 PR 1), provisional (R16) |
| Daily Pool | dana harian | Budget (#130 PR 1), provisional (R16) |
| Unallocated | belum dialokasikan | Budget (#130 PR 1), provisional (R16) |
| `expected_monthly_income` (as a user reads it: **Expected monthly income**) | penghasilan bulanan yang diharapkan | Budget (#130 PR 5), provisional (R16) |
| Recycle Bin | tempat sampah | Recycle Bin (#140 PR 5), provisional |
| Put back | kembalikan | Recycle Bin (renamed from Restore / pulihkan, 17 Dec 2026, #243 Q11) |
| Backup | cadangan | Backups page (#326), proposed 17 Dec 2026 (#243), provisional |
| Restore (a Backup) | pulihkan | Backups page (#326), proposed 17 Dec 2026 (#243), provisional; the word the Recycle Bin's undo gave up (#243 Q11) |
| Take a Backup now | cadangkan sekarang | Backups page (#326), approved 23 Dec 2026; Uruni's word; the progress form is "mencadangkan" |
| Send a Backup now | kirim cadangan sekarang | Mail page (#380), approved 26 Dec 2026 |
| Restore from a file | pulihkan dari berkas | Backups page (#326), approved 23 Dec 2026 |
| Off-site storage | cadangan di luar server | proposed 17 Dec 2026 (#243); used on the off-site page and Settings row (#329), approved 23 Dec 2026 |
| The ten off-site failure categories | as Uruni's, lower-case mid-sentence (e.g. "akses ditolak; periksa kunci akses dan kunci rahasia") | `offsite.category` (#329), approved 23 Dec 2026 |
| Sending to off-site storage… | mengirim cadangan ke luar server… | the press line (#329), approved 23 Dec 2026; Uruni's words, as are the press results |
| The last upload to off-site storage, at <time>, didn't go through | unggahan terakhir ke cadangan di luar server, pada <time>, tidak berhasil | the failure line (#329), approved 23 Dec 2026; the off-site term as ruled 28 Dec 2026 (#432) |
| Passphrase | frasa sandi | off-site page and the encrypted-file form (#329), approved 23 Dec 2026; already the word in the passphrase error copy |
| Storage address (the S3 endpoint, as a user reads it) | alamat penyimpanan | off-site page (#329), approved 23 Dec 2026 |
| Bucket name (the S3 field; the one place the word appears, but for the `id-ID` key-number refusal, ruled 28 Dec 2026, #432) | nama bucket | off-site setup form (#329), approved 23 Dec 2026; "bucket" is kept as S3's own word, with a muted line saying so; the read-only list says "Storage name" (id "Nama penyimpanan") |
| Region | wilayah | off-site setup form (#329), approved 23 Dec 2026 |
| Path-style addresses | alamat gaya path | off-site setup form (#329), approved 23 Dec 2026; "path" is borrowed as it stands |
| Access key / Secret key | kunci akses / kunci rahasia | off-site setup form (#329), approved 23 Dec 2026 |
| Test connection | uji sambungan | off-site page (#329), approved 23 Dec 2026 |
| `allowance_mode` (as a user reads it: **Allowance mode**) | mode jatah | approved 1 Dec 2026 (replaces "Allowance" / "jatah harian", 26 Nov, #155 PR 4): the label now also names a row on Home's figures face, beside the amounts, where "jatah harian" read as the allowance itself |
| Adaptive / Fixed (the allowance modes) | adaptif / tetap | approved 26 Nov 2026 (#155 PR 4) |
| Baseline Daily Budget (as a user reads it: **Baseline**) | jatah dasar | approved 26 Nov 2026 (#155 PR 4, in the Allowance hint); first a figure label on Home (#155 PR 5) |
| Left to Spend Today | sisa jatah hari ini | approved 1 Dec 2026 (replaces "sisa untuk dibelanjakan hari ini", 27 Nov, which overran the dial's disc); "jatah" as in the Allowance, since the figure is the allowance less today's spend |
| Today's Allowance (as a figure label) | jatah harian hari ini | approved 27 Nov 2026 (#155 PR 5), provisional; "jatah harian" is the ruled word for the allowance; off the screen since 28 Nov 2026 (the dial reads it as the hero's "of" line, "dari") |
| Days Remaining | sisa hari | approved 27 Nov 2026 (#155 PR 5), provisional; off the screen as a label since 28 Nov 2026: the dial's ring says "<n> days left", id-ID "sisa <n> hari" (approved 28 Nov 2026, provisional) |
| Remaining Daily Pool | sisa dana harian | approved 27 Nov 2026 (#155 PR 5), provisional; "dana harian" is the Daily Pool's word |
| State names: Afloat / Drifting / Taking on water | aman / bocor / nyaris tenggelam | approved 27 Nov 2026 (#155 PR 6, Q-10); "nyaris tenggelam" (nearly sinking), never "tenggelam", which is terminal (VISION §4); read to screen readers only on Home since 28 Nov 2026, where the dial's boat shows the State |
| *<amount> surplus against the target* / *<amount> deficit against the target* / *Even* | *surplus <amount> terhadap target* / *defisit <amount> terhadap target* / *pas* | approved 16 Dec 2026 (#186), replacing *ahead of pace* / *behind pace* / *On pace* and *di depan laju* / *di belakang laju* / *sesuai laju* (27 Nov 2026, Q-10): direction words read both ways |
| Target / Actual (the chart's two lines, as its legend and table read them) | target / aktual | approved 27 Nov 2026 (#155 PR 8), provisional; "target" is borrowed as it stands |
| This Period (the chart's name, the hero's third face since 29 Nov 2026) | periode anggaran ini | approved 27 Nov 2026 (#155 PR 8), provisional; "periode anggaran" is the Period's word |
| Today (the name of the hero's dial face, read by its dot) | hari ini | approved 29 Nov 2026 (the hero's faces), provisional |
| Figures (the hero's second face) | angka | approved 16 Dec 2026 (#186) |
| Pace in days, and *<days>-day surplus* / *<days>-day deficit* (the Figures face's row under Pace) | laju dalam hari, *surplus <days> hari* / *defisit <days> hari* | approved 16 Dec 2026 (#186), replacing *<days> days ahead / behind* |
| Pace, and *<amount> surplus* / *<amount> deficit* (the Figures face's row) | laju, *surplus <amount>* / *defisit <amount>* | approved 16 Dec 2026 (#186), replacing *<amount> ahead / behind*; the short forms of the pace sentence's words |
| Date (the chart table's column) | tanggal | approved 27 Nov 2026 (#155 PR 8), provisional |
| Daily spending / Pockets (the Home sections) | pengeluaran harian / kantong | approved 1 Dec 2026 (replaces "By Category" / "By Pocket", "per kategori" / "per kantong", 27 Nov, #155 PR 7); the section holds the daily bucket's Categories and Uncategorised, so it is named for the bucket |
| All spending (the Totals row, the chart's all-spending series) | semua pengeluaran | #332 (Totals), as shipped |
| Include Commitments (the checkbox) | termasuk komitmen | #306, provisional, to be confirmed on the phone: the UI reads "Termasuk Komitmen" |
| Spending by day (the bar face) | pengeluaran per hari | #306: the face's title and its dot (ruled 18 Dec 2026, to be confirmed on the phone). Not "daily": ticked, the bars count Commitments too, and the Daily spending section owns *pengeluaran harian* |
| *Starts tomorrow* (the pace rows on a Period's first day) | mulai besok | approved 1 Dec 2026 |
| *of* (an allocation: "of Rp1.500.000") | dari | approved 27 Nov 2026 (#155 PR 7), provisional; off the screen since 28 Nov 2026 (the share figure "<spent> / <allocation> (<percent>)" replaced it); back on the screen as the hero's "of <Today's allowance>" (28 Nov 2026) |
| Past Period (a Budget Period before the current one; the gap's sentence reads "No Budget was set for this past Period.") | periode anggaran lalu ("Tidak ada anggaran yang diatur untuk periode anggaran lalu ini.") | approved 2 Dec 2026 (#172 B-view frontend); "lalu" over "lampau", which reads as long ago |
| Previous Period / Next Period (the selector's arrows, naming the Period they lead to) | periode anggaran sebelumnya / periode anggaran berikutnya | approved 2 Dec 2026 (#172 B-view frontend); as the calendar's "bulan sebelumnya" / "bulan berikutnya" |
| Budget Period (the selector's name, read by a screen reader) | periode anggaran | the Period's ruled word (above); capitalised only because it starts the label |
| Spent (a past Period's dial and its Figures row) | terpakai | approved 2 Dec 2026 (#172 B-view frontend); the word the ring already uses ("<percent> terpakai") |
| Outcome (a past Period's dial face, read by its dot) | hasil | approved 2 Dec 2026 (#172 B-view frontend) |
| *spent* (the dial's ring: "<percent> spent") | terpakai ("<percent> terpakai") | approved 28 Nov 2026 (the dial), provisional |
| Spent Share (as the dial's "<percent> spent" label reads it) | persen terpakai | proposed 16 Dec 2026 (#187), awaiting the maintainer; the label itself stays "<percent> terpakai" (above) |
| Today Elapsed (the share of Today gone by, drawn as an arc from the dial's Today marker into Today's slot; not shown as words) | hari ini berjalan | proposed 16 Dec 2026 (#295), awaiting the maintainer |
| Uncategorised (a Home row) | tanpa kategori | in the UI since the Expenses list (#140); first on Home (#155 PR 7), provisional |
| Commitments (the Home section) | komitmen | "komitmen" is the Commitment (bucket)'s word; approved 27 Nov 2026 (#155 PR 9), provisional |
| *paid* ("<amount> paid of <allocation>") / Paid (nothing still due) | dibayar / lunas | approved 27 Nov 2026 (#155 PR 9), provisional; "lunas" is paid in full, used for the one word that stands where an amount would; off the screen since 28 Nov 2026 (the share figure "<spent> / <allocation> (<percent>)" replaced it) |
| *still due* ("<amount> still due") | masih harus dibayar | approved 27 Nov 2026 (#155 PR 9), provisional; off the screen since 28 Nov 2026 (the share figure "<spent> / <allocation> (<percent>)" replaced it) |
| *more than you set aside* ("<amount> more than you set aside") | lebih dari yang Anda sisihkan | approved 27 Nov 2026 (#155 PR 9), provisional; "sisihkan" is setting money aside |

---

## Calculation spec

All figures below concern the **daily bucket only**. Commitment spending is excluded from every one
of them and reported separately.

### Symbols

| Symbol | Meaning |
|---|---|
| `P` | Daily Pool in force: the Period's one Budget, one pool for the whole Period |
| `D` | Total Period Days |
| `e` | Days Elapsed (settled days, strictly before Today) |
| `r` | Days Remaining (inclusive of Today); `r = D − e` |
| `T(j)` | The cumulative target through day `j` of the Period: `j × B`; `T(0) = 0` |
| `B` | The slope of the target line, `max(P / D, 0)`: the Baseline Daily Budget, the same on every day |
| `S_settled` | Daily-bucket spend with `occurred_on` in the current Period and strictly before Today |
| `S_today` | Daily-bucket spend with `occurred_on` = Today |
| `S_future` | Daily-bucket spend with `occurred_on` after Today and on or before the current Period's last day (future-dated) |

Every spend figure is bounded by the current Budget Period: an Expense dated in any other Period, earlier
or later, counts toward that Period's figures and none of this one's (Q-25, ruled 24 Nov 2026).

### Core figures

```
B  (Baseline Daily Budget) = max(P / D, 0)                 the target line's one slope
T(j)                       = j × B                         the straight target line
P' (Available Pool)        = P − max(S_future, 0)
A  (Today's Allowance)     = (P' − S_settled) / r          [adaptive mode]
A                          = B                             [fixed mode]
Left to Spend Today        = A − S_today
Forward Daily Rate         = (P' − S_settled − S_today) / (r − 1)     if r > 1
                           = undefined ("—")                          if r = 1
V  (Trajectory Variance)   = T(e) − S_settled              (T(e) = B × e)
Buffer Days                = V / B                         if B > 0
                           = undefined, and so is State    if B = 0  (fully committed)
```

`P'` takes `max(S_future, 0)`, not `S_future`: it is the net of future-dated spend, and a refund dated in
the future never raises Today's Allowance (#155 R3). A refund dated before Today lowers
`S_settled` and so raises it; one dated Today raises Left to Spend Today.

### Why it behaves at the edges

- **Day one** (`e = 0`, `r = D`): for a positive pool, `A = P/D = B`, `V = 0` (not sent on the wire), State is `afloat`
  (at or below zero the Household is fully committed: no State). Nothing pretends to know
  anything yet.
- **Last day** (`r = 1`): `A` equals the entire remaining pool. Under the old "remaining daily
  allowance" framing this read as nonsense; framed as **Left to Spend Today** it is simply true and
  useful — it is the last day, and that *is* what is left. Forward Daily Rate is undefined and shown
  as "—" rather than dividing by zero.
- **Adaptive borrowing.** Under-spending early raises `A`, which is honest but invites spending the
  slack. The UI therefore shows `B` beside `A`, so an inflated allowance is visibly borrowed
  from the Household's own future rather than presented as found money. **Two exceptions:** while
  fully committed there is no `B`, and in **fixed mode** `A = B`, so `A` is shown alone, chosen from
  `allowance_mode` and never by comparing the amounts. No cap on displayed `A` (Q-04, answered).
- **Rounding.** Store four decimals (an integer scaled by 10^4, at most 12 integer digits, `docs/adr/go/0006` R1; it replaced `DECIMAL(20,4)` at the same four decimals, so no figure's rounding moved); serialise decimals as strings
  on the wire. Everything is computed from exact values and rounded only on output — never feed a
  rounded intermediate into another figure, except `A` into Left to Spend Today below.
  - **R1 — allowance figures floor at 4dp on the server.** Baseline Daily Budget, Today's Allowance,
    Forward Daily Rate and Left to Spend Today are **floored** (`RoundingMode.FLOOR`, toward −∞, not
    toward zero) at the storage scale, so Afloat never tells a Household it can spend more than it
    can. `A` is rounded once, then Left to Spend Today is that floored `A` minus `S_today`. Forward
    Daily Rate is computed from exact values, then floored. The server never applies a display unit.
  - **R2 — Trajectory Variance and Buffer Days go on the wire half-up at 4dp.** Half-up means half
    away from zero (shopspring `Round`). State is decided from the *exact*
    (unrounded) `V` and `B` — compared as `V` against `threshold × B`, with no division — never from
    the rounded Buffer Days figure, so a boundary can round to a tidy number while State still reads
    the far side of it.

### Adaptive vs fixed

Adaptive is the default. Fixed (`A = B` always) is a Household setting (the Allowance choice in Settings). The
setting changes only `A`; `V`, Buffer Days and State are read against the same target line in both
modes. A fixed allowance is `B`; while fully committed it is 0, never a negative raw `P / D`.

### State thresholds

```
Buffer Days ≥ −1                      → afloat
−3 ≤ Buffer Days < −1                 → drifting
Buffer Days < −3                      → taking_on_water
```

Buffer Days here is `V ÷ B`, and State is decided from `V` against `threshold × B`. A Household that
changed its Budget mid-Period is read against the Budget it has now, over the whole Period. While fully
committed there is no State. A past Period is read the same way with no warm-up (§Past Periods).

With no future-dated Expense, `Buffer Days < 0` is exactly equivalent to *"projected end-of-period
spend, at the average pace so far, exceeds the Daily Pool"* — the two candidate signals are the same
signal, so Afloat computes one. Under the Period's one Budget the equivalence always holds, and `V = r × (A − B)`
with it (the allowance and the pace are one statement); a future-dated Expense lowers `P'`, and with it
`A`, and leaves `V` alone.

**Warm-up rule.** While `e < 3`, State is pinned to `afloat`. Three settled days is too little
evidence to call a trend, and a State that panics on day two is how a Household stops opening the app
in month one. **Q-05, answered (#155 R13):** three days stays, pinned by a test that holds
`DefaultParameters()` to this fixture's `parameters`, and the State **reads plain `afloat` while pinned**
(and on day one): no distinct "getting a read" presentation, which would be a fourth State by the back
door, and no `warming_up` on the wire. The variance is still sent while the State is pinned, so the pace
sentence can say a Household is in deficit under an `afloat` State.

**Thresholds are configuration, not constants.** They live in one place and are expected to be tuned
once real data exists. Both the warm-up floor (`e < 3` above) and the two State thresholds
(`drifting_below: -1`, `taking_on_water_below: -3`) are **arguments to the calculation**, not literals
inside it — `contract/testdata/trajectory.json`'s `parameters` section carries the defaults, and any
row may override them, so a future change to the defaults is a fixture edit plus the matching edit to
`DefaultParameters()`, and a test pins the second to the first so they cannot drift apart.

### Future-dated Expenses

An Expense may be dated after Today. It reduces the Available Pool immediately (`P'`), so the
allowance reflects money already spoken for. A future-dated **refund** does not raise it: `P'` takes
`max(S_future, 0)`. It does **not** count as a settled day, does **not**
enter `V`, and does **not** appear on the actual cumulative line before its date. On the day it
arrives it becomes an ordinary `S_today`.

### Mid-period Budget changes

**A Period has one Budget, and an edit overwrites it** (issue #172, ruling A and its follow-up). Expenses and Budgets are both
mutable current state, and every derived figure is recomputed from current data (§Recalculation): an edit
of the Monthly Budget, or of any allocation that moves the Daily Pool, redraws the whole Period at once.
The Period has one Daily Pool `P`, one Baseline Daily Budget `B = max(P / D, 0)` and one straight target
line `T(j) = j × B` from day 1, whatever the Budget was on the days before the edit. There is no kink, no
guard, no warning and no "edited" marker, in the figures, on the wire or on screen.

The Budget in force is therefore the Period's one Monthly Budget row and one row for each Category's
allocation, as they stand: an edit is a plain overwrite of that row, so there is no "latest" to choose and
no date on a row. Two overlapping edits of one field resolve as the transaction that commits last wins.
The same holds for each Category's allocation, where "none" is a value and means none, and for the
carry-forward into a Period nobody had read, which copies the nearest earlier Period's rows as they stand.
**Any change of the Daily Pool is one**: the Monthly Budget, a Commitment's allocation (which moves the
Commitments Budget and so the pool), or **a switch of a Category's Kind** (#312), which moves its allocation
between the Commitments Budget and Unallocated, in this Period and in every other. A Daily Category's
allocation moves only Unallocated, and no figure of the trajectory.

A Period keeps **no account of its edits** (the maintainer's follow-up ruling on #172: the history is
dropped). No figure ever read it, and it only existed to key rows by a day and to break a tie between a
carried-forward copy and an edit made in the same transaction, which cannot arise with one row for each
Period. A comparison of one Period with another (month to month, year on year) needs each Period's Budget as
it stands, which every Period keeps, so nothing here forecloses it; a view of how a Budget changed within a
Period is not planned.

**Consequences, ruled and accepted** (#172, ruling A; they reverse #155 R2's):

- A cut can turn *afloat* into *taking on water* with no new spend, and at once. Take D = 30 and a Monthly
  Budget of 6.000.000 with 3.800.000 settled on day 20 (`e` = 19): the line has reached 3.800.000, so `V` = 0,
  **0.0 days, afloat**. Cut to 4.500.000 the same day, the same spend reads **−6.3 days, taking on water**:
  `B` = 150.000, `T(19)` = 2.850.000, `V` = −950.000, Buffer Days −6.33. Today's Allowance is 63.636
  (700.000 over 11 days) beside a Baseline of 150.000, and `V = r × (A − B)` = 11 × (63.636 − 150.000).
- A raise can turn *drifting* into *afloat*, on the same spend. 6.000.000 on day 11 with 2.600.000 settled
  reads −3.00 days, *drifting* (`V` = −600.000 against `B` = 200.000). Raised to 7.500.000 the line is
  steeper from day 1: `T(10)` = 2.500.000, `V` = −100.000 against `B` = 250.000, **−0.4 days, afloat**.
- *Fully committed* is only ever a pool at or below zero: `P ≤ 0`. A cut to 2.500.000 on day 16 with
  1.000.000 settled has a pool of 2.500.000 and reads *afloat* (`B` = 83.333, `V` = +250.000), and a cut to
  2.000.000 with 1.500.000 settled reads *taking on water*. Neither is "fully committed", which the cut used
  to make them.
- There is no hair trigger above a clamp, since there is no clamp above zero: a pool of Rp1 over 30 days has a
  baseline of 0.0333, and a State is read against it as against any baseline. Only a pool at or below zero has
  no State.
- The day of the edit is not an input. Spending before the edit is read against the new line, exactly as if
  the Household had held the new Budget all Period.
- The consequences are not softened. A Household that cuts its Budget sees the line and the State it now
  has; Afloat informs the Household of that position and never blocks the cut or the spending (VISION §3).
- Deleting or putting back a Category carries its allocation from the Period's first day ("as if it was never
  deleted"), which under the Period's one Budget is the same as any other write of its allocation: the Category
  rulings' choice, unchanged here.

**Fully committed** and **Available Pool used up** (the glossary) are independent: the first is about the
line (the baseline is zero, `P ≤ 0`), the second about money (`P' − S_settled ≤ 0`). In the first there is no
State, baseline or variance and nothing says the plan is used up; in the second the allowance reads zero or
negative and the State is computed as usual.

### Past Periods

A past Period's Budget can be **edited** (#172 ruling 11) as the current Period's can, and an edit there is an
ordinary write made now: it overwrites that Period's one row for each field and **nothing cascades**. The Periods
after it, the current one included, keep the rows they hold, so a Period that was read before the edit does not
move, and one that nobody has read yet carries whatever the nearest earlier Period holds when it is first read
(§Budget). A gap can be edited too, and the write brings it into being first.

A **past Period** (§Time) is read with **every day settled** (#172 rulings 6 and 7): `e = D`, there is no Today
inside it, so `S_today = S_future = 0` and `r = 0`, and nothing is "left to spend". The Daily Pool `P` is the
Period's own Budget as it stands (§Mid-period Budget changes), and `S` is the daily bucket's spend over all `D`
days (a Commitment's Expense in no part of it, an uncategorised one in it, a refund subtracting), from
`occurred_on` alone.

```
B = max(P / D, 0)       floored at 4dp (R1)
T(D) = P                the straight line ends on the pool (P > 0)
V = T(D) − S = P − S    half-up at 4dp (R2), from the exact values
Buffer Days = V ÷ B     half-up at 4dp (R2)
State                   as §State thresholds, on the exact V against threshold × B, with NO warm-up
```

The warm-up pins a State while a trend is too short to read; a Period that is over has no such excuse. While
`P ≤ 0` there is no baseline, State, variance or Buffer Days, as for the current Period (fully committed),
and the pool and the spend are still stated. The pace is the Period's whole outcome, never a verdict: no
figure of a past Period scores or ranks it, and none is compared with another Period's.

Worked, D = 30 and `P` = 6.000.000, so `B` = 200.000: `S` = 6.200.000 reads `V` = −200.000, **−1.0 days, afloat**
(`V ≥ −B`, the boundary is afloat); one unit more (6.200.000,0001) reads **drifting**; 6.600.000 is `V = −3B`,
still **drifting**; one unit more is **taking on water**. A 4.500.000 spend reads +1.500.000, **7.5 days, afloat**.
`contract/testdata/trajectory.json`'s `settled` rows pin these, and the dashboard fixture pins whole Periods.

Everything else on a past Period's screen is the current Period's, for that Period:

- **The ring's "spent" keeps the live basis** (ruling 7): the daily bucket's spend over the Daily Pool, for the
  Period on screen. `outcome.settled_spend` and `outcome.daily_pool` are those two figures.
- **The chart** is the whole Period: the target `T(j) = j × P / D` and the cumulative actual, which has a value
  on every day (no point is "in progress").
- **Categories and Pockets** list that Period's Expenses against that Period's allocations.
- **Commitments** list a Commitment Category that holds an allocation **or has an Expense in that Period** (#312
  ruling 5, which reverses #172 ruling 12): money never drops out of a Period's figures. One with an Expense and no
  allocation is a row at an allocation of zero, still due negative; a Commitment made later, or never allocated and
  never spent against in it, is no Commitment of it. Its `paid` is every live Expense in the Period, there being no
  Today to stop at. (The current Period lists every live Commitment, as always.)
- **A gap** (no Monthly Budget; an allocation without one does not make a Budget) reads as **no Budget**, as the
  current Period does before one is set: no figures, only the Period's window. It is listed and selectable
  from the Household's first Period with a Monthly Budget to the current Period, so a Household that skipped a
  Period can see it did.
- **Nothing is written by reading one** (§Budget): the only read that writes is the current Period's first read.
- **A change of `period_start_day` re-cuts** every past Period's window and so which Expenses fall in it
  (ruling 10); an early Expense can be left outside every Period that holds a Budget. The Period's label is
  its `YYYY-MM` of the month in which it starts, so with a start day of 25, `2026-10` runs 25 Oct to 24 Nov.

### Recalculation

Every figure above is derived from current data on read. There are no stored aggregates and no
snapshots in the MVP. Editing or deleting a past Expense correctly changes the past — including
yesterday's State as displayed in history. That is the intended behaviour: Afloat shows what is true
now, not what it believed at the time. Today's Allowance is frozen against *today's spending*, not against
this: a future-dated Expense, an edit of a past one, a change of the Budget or a switch of a Category's Kind moves
it inside the day.

**The principle (#312, ruling 1): past figures are read from today's records, and any edit is reversible.** Afloat
snapshots nothing, so a change that moves a past Period's figures is allowed, as long as it can be undone: editing
a past Expense does it, and so does **switching a Category's Kind**, which re-reads every Period at once and is
undone by switching back (§Money and buckets, Category). It follows that no act of editing a Category's
classification is refused for what it does to a past figure, and that a Kind switch asks no confirmation and wears
no warning: the save says what it did (a toast), and the figures are the information.

### Worked check

These are the reference values the implementation must reproduce. Daily Pool `P` = Rp6.000.000 over
`D` = 30 days, so `B` = Rp200.000/day.

The table below rounds to whole rupiah for readability. The authoritative values are the 4dp ones in
`contract/testdata/trajectory.json`'s `figures` rows (BOOTSTRAP.md §6) — e.g. the day-2 row's `A` is
`203448.2758`, which the table shows as `203.448`. The backend's unit tests read the fixture, never
this table.

| Case | `e` | `S_settled` | `S_today` | `A` | Left today | Fwd rate | Buffer | State |
|---|---|---|---|---|---|---|---|---|
| Day 1, nothing spent | 0 | 0 | 0 | 200.000 | 200.000 | 206.897 | 0.00d | afloat (warm-up) |
| Day 2, spent 100k | 1 | 100.000 | 0 | 203.448 | 203.448 | 210.714 | +0.50d | afloat (warm-up) |
| Day 16, exactly on pace | 15 | 3.000.000 | 0 | 200.000 | 200.000 | 214.286 | 0.00d | afloat |
| Day 16, 600k over | 15 | 3.600.000 | 0 | 160.000 | 160.000 | 171.429 | −3.00d | drifting |
| Day 16, 700k over | 15 | 3.700.000 | 0 | 153.333 | 153.333 | 164.286 | −3.50d | taking on water |
| Day 30, 5.5m settled, 200k today | 29 | 5.500.000 | 200.000 | 500.000 | 300.000 | — | +1.50d | afloat |
| Day 10, 500k future-dated | 9 | 1.800.000 | 0 | 176.190 | 176.190 | 185.000 | 0.00d | afloat |

The day-2 row reproduces the worked example in the original scratch draft (Rp203,4k) exactly.

**Why Commitments must be their own bucket.** Same Household, Rp9.000.000 Monthly Budget, Rp3.000.000
rent paid on day 2:

| Model | Buffer Days on day 2 | State once warm-up ends |
|---|---|---|
| Two buckets (rent is a Commitment) | **+0.50d** | afloat |
| Single pool (rent hits the daily pool) | **−9.33d** | taking on water |

The warm-up rule hides the single-pool result for three days and no longer. The bucket split, not the
warm-up rule, is what makes the first week of a Period readable. (The comparison assumes the rent is set aside as
the Commitment's allocation; one with no allocation keeps its spending out of the daily figures but sets nothing
aside, so the pool is not reduced until an allocation is set.)

**The target line under a change of the Budget.** There is no continuity to preserve, because there is
no seam: `P` 6.000.000 → 7.500.000 on day 11 is a Daily Pool of 7.500.000, and the target runs straight
from 0 on day 0 through 250.000 a day (2.500.000 at day 10, 2.750.000 at day 11) to 7.500.000 at day 30. The
old line, 2.000.000 at day 10 and 2.275.000 at day 11, is not drawn.

**The same Household after a change of the Budget.** `D` = 30; every row's values are in
`contract/testdata/trajectory.json`'s `figures` rows (the table rounds to whole rupiah), each computed
independently in exact rationals. `P` is the Daily Pool in force, and `e` the settled days on
the day it is read.

| Case | `e` | `P` | `S_settled` | `A` | `B` | `V` | Buffer | State |
|---|---|---|---|---|---|---|---|---|
| 6.000.000 on day 20, 3.800.000 settled | 19 | 6.000.000 | 3.800.000 | 200.000 | 200.000 | 0 | 0.00d | afloat |
| The same, **cut to 4.500.000** on day 20 | 19 | 4.500.000 | 3.800.000 | 63.636 | 150.000 | −950.000 | −6.33d | taking on water |
| 6.000.000 on day 11, 2.600.000 settled | 10 | 6.000.000 | 2.600.000 | 170.000 | 200.000 | −600.000 | −3.00d | drifting |
| The same, **raised to 7.500.000** on day 11 | 10 | 7.500.000 | 2.600.000 | 245.000 | 250.000 | −100.000 | −0.40d | afloat |
| 6.000.000 on day 16, 3.150.000 settled | 15 | 6.000.000 | 3.150.000 | 190.000 | 200.000 | −150.000 | −0.75d | afloat |
| The same, cut to 4.000.000 on day 16 | 15 | 4.000.000 | 3.150.000 | 56.667 | 133.333 | −1.150.000 | −8.63d | taking on water |
| Cut to 2.500.000 on day 16, 1.000.000 settled | 15 | 2.500.000 | 1.000.000 | 100.000 | 83.333 | +250.000 | +3.00d | afloat |
| Cut to 2.000.000 on day 16, 1.500.000 settled | 15 | 2.000.000 | 1.500.000 | 33.333 | 66.667 | −500.000 | −7.50d | taking on water |
| Cut to 2.800.000 on day 16, 3.000.000 settled (pool used up) | 15 | 2.800.000 | 3.000.000 | −13.333 | 93.333 | −1.600.000 | −17.14d | taking on water |
| Fixed mode, 7.500.000, 2.400.000 settled | 10 | 7.500.000 | 2.400.000 | 250.000 | 250.000 | +100.000 | +0.40d | afloat |
| Monthly Budget 6.000.000, Commitments 7.000.000 (fully committed) | 5 | −1.000.000 | 0 | −40.000 | 0 | no State | no State | no State |
| Pool used up with a healthy baseline, 6.200.000 settled | 20 | 6.000.000 | 6.200.000 | −20.000 | 200.000 | −2.200.000 | −11.00d | taking on water |

---

## Relationships

- A **Household** has 1..N **Users**; a **User** belongs to exactly one **Household**.
- A **Household** has 0..N **Categories**, 0..N **Pockets**, and one **Budget** per **Budget Period**.
- Every **Expense** belongs to exactly one Household, references exactly one **Pocket**, references
  at most one **Category** (nullable — an uncategorised Expense is valid and counts toward the daily
  bucket), and carries an **Ownership** mode.
- A **Budget** has a Monthly Budget amount and 0..N Category allocations, one row of each for the
  Period, overwritten by an edit; it keeps no account of its edits.
- **Pockets** have no relationships to each other. There is no transfer entity.
- Nothing in Afloat references anything in Balances.

---

## Example dialogue

> **Q:** "I topped up OVO with Rp500k from BCA, then spent Rp80k on GrabFood. What do I record?"
> **A:** One Expense: Rp80k, Pocket = OVO. The top-up is not an Expense — recording it would count
> Rp580k of spending where Rp80k happened. Afloat never sees money that merely moved.

> **Q:** "I withdrew Rp1m from an ATM. Is that spending?"
> **A:** No. It is a top-up of your Cash Pocket. The spending happens when the cash leaves your hand,
> and each of those is its own Expense against the Cash Pocket. This is the hardest discipline Afloat
> asks for, and it is asked for deliberately — a lump ATM Expense would tell you nothing about where
> the money went.

> **Q:** "Rent came out on the 2nd and the app says I'm still afloat. Is it broken?"
> **A:** No. Rent is a Commitment Category, so it never touches the daily figures. If you set rent aside as
> its allocation, your Daily Pool was already reduced by it when the Period began; a Commitment with no
> allocation sets nothing aside, so the pool is not reduced, though its spending is still kept out of the daily
> figures. Commitments are reported on their own line — planned versus paid.

> **Q:** "My spouse paid for dinner from her own card. Whose Expense is it?"
> **A:** Whichever the Household intends for attribution — Ownership captures intent, not who tapped
> the card. If dinner is shared household spending, mark it Joint even though one person paid.

> **Q:** "I refunded a purchase."
> **A:** Edit the original Expense down, or delete it. Afloat has no immutable events to compensate
> for. If the original was never recorded, a negative-amount Expense is valid (Q-07 resolved
> 2026-09-13, PRD.md change log; `CHECK (amount <> 0)` forbids only zero).

---

## Flagged ambiguities

- **"Category"** collides across apps: Balances reserves it for *Income* categories, Afloat uses it
  for *spending* buckets. Resolved as a documented divergence — each app owns its own vocabulary — on
  the grounds that "Category" is the natural user-facing word for a spending bucket and no better
  candidate exists that isn't already reserved (Tag, Bucket, Budget all conflict).
- **"Pocket" vs Balances' "Asset → bank account"** describe the same real-world container for
  different purposes. Resolved: a Pocket has no balance and is never reconciled; the two records are
  independent by design and any future urge to link them should be treated as scope creep.
- **"Budget"** meant both the Monthly Budget amount and an individual spending category in the scratch
  drafts ("Budget/category"). Resolved: **Monthly Budget** for the total, **Category** for the bucket,
  **allocation** for a Category's planned amount.
- **"Month"** is ambiguous once `period_start_day ≠ 1`. Resolved: **Budget Period** is the modelled
  window; "month" is avoided in code and UI copy.
- **"Closed"**, **"month"**, **"history"** for a Period that is over are not words of the vocabulary: it is a
  **past Period** (#172 ruling 5), still editable, labelled by the server's own date range. "Month" stays out
  for the reason above; "closed" implies a finality and an enforcement Afloat does not have (PRD §10).
- **"Latest"** (the Budget's latest value) is no longer a word of the vocabulary: a Period has one Monthly
  Budget row and one row for each allocation, and an edit overwrites it, so there is no history to take
  the latest of (#172 follow-up ruling; before it, the last write, never the greatest `effective_on`).
- **"Restore"** meant both the Recycle Bin's Undo and putting a Backup back. Resolved (#243 Q11): **Restore**
  is for Backups, and the Bin's act is **Put back**.
- **"Backup"** is not "Export" (the spreadsheet download), not the **database copy** the operator takes before an
  upgrade, and not a copy of the database files an operator makes by hand (`SELF-HOSTING.md`). Only the first is
  per Household and restorable in the app (#243).
- **"Email"** is the address and **"mail"** is what the app sends to it (#375): Alerts and Backups by mail only,
  never a notification or a reminder (PRD §4). Invitations and password reset by email stay planned (PRD §4.1).
  **"Alert"** is the family of four; **"Backup alerts"** is only the Member's switch, which covers the off-site
  Alert and its recovery and no other.
- **"Bucket"** is the Daily and Commitment buckets. Where the word would mean S3's container for **off-site
  storage**, say off-site storage. **The one exception** is the S3 wire field `bucket_name` on the off-site
  settings (`contract/openapi.yaml`), kept because it is the S3 standard name (ruled 18 Dec 2026, #321); it
  is a field name only, and the domain word and every user-facing string stay "off-site storage", but for the
  form's own label and the `id-ID` key-number refusal (ruled 28 Dec 2026, #432).
- **"Day"** is ambiguous because of `day_starts_at`. Resolved: **Period Day** in code; UI copy says
  "today" and the offset is invisible unless the user changes it.
