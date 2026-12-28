# One backup design

**Status: `draft`.** Decided by the maintainer on 24 Dec 2026, recorded in issue #385 (part of #243): Afloat **adopts Uruni's [ADR-057](https://github.com/kerti/uruni/blob/main/docs/ADR/057-one-backup-design-across-sibling-projects.md), "One backup design"** (accepted and implemented there; the shared design for Uruni, Afloat and later Balances), and this file names Afloat's variant. ADR-057 is the **reference text, never the authority**: where an Afloat ruling differs from it, the ruling wins and the difference is named below. The text read is the merged one, with the corrections of kerti/uruni#1005 and its amendments up to 27 Dec 2026. [ADR 0007](0007-backups.md) stays the record of what was built. The differences no earlier ruling covered are B1 to B7, ruled by the maintainer on 28 Dec 2026 (*Rulings*): **Afloat follows Uruni in all of them**. Editable in place until the issues they led to have landed; an edit that follows from code ships with that code (`docs/adr/README.md`). Dropping the `draft` tag is the maintainer's. **Writing this ADR changed docs only: no contract, schema, fixture, migration or code.**

Afloat's Backup, Restore, off-site storage and Backups page follow the same design as Uruni's, with the differences below.

## Context

Uruni and Afloat built backups separately and then converged by copying from each other. The maintainer ruled one design, written for an app with several Households to an instance, so that a third app copies one description and not two codebases.

Most of it shipped before this file: ADR-057's own list of what Afloat had to change (#370, #372, #373, #374) and the rulings made since (#402, #406, #408, #409, #411).

## Decision

### The words

ADR-057's *tenant* is a **Household**, its *user* a **Member**, its *bucket* **off-site storage** (`CONTEXT.md` keeps "bucket" for Daily and Commitment), its *dump* a **Backup**, its *Cadangan card* the Backups page. *Cadangkan sekarang* is Take a Backup now, *Pulihkan dari berkas* Restore from a file, and *Kembalikan data sebelumnya* Undo last Restore. No word is added to `CONTEXT.md`.

### Afloat's variant of ADR-057

- **Several Households to an instance, several Members to a Household.** `household_id` is in every Backup's name and in tenancy: the quotas, the locks, the settings-file entry, the off-site object names and the connection test's probe are each per Household. There is no Owner role, so any Member may do all of it (#243, Q3), and only a Member who is in a Backup restores it (#373).
- **No attachments, so always `.json.gz`**, never a zip.
- **`format_version` is 1 until v1.0** (#243, G6).
- **Names** are `afloat-<household_id>-<YYYYMMDD>-<HHMMSS>-<kind>-fv<N>-<hash12>.json.gz`, in UTC, with no `utc` token: ADR-057 gives that to Uruni alone.
- **A Backup holds no credential** (#243, G1). So `afloat restore` asks a password for each Member, and it refuses an instance that already holds the Household (O3). The in-app Restore loads only into the signed-in Member's own Household, so an upload cannot rebuild a lost server.
- **On the wire** (`contract/openapi.yaml`): `offsite_state` is `not_set`, `set`, `failing` or `needs_attention`; each row says its `location`; the list carries the `undo` offer; the backup routes send UTC whole seconds, except `undo.restored_at` until B3 is built.
- **Mail** (the Restore alert and Backups by mail) is [ADR 0009](0009-backup-alerts-and-backups-by-mail.md).

### Uruni's later ADRs on the same subject

Four of them amend a clause of ADR-057:

| Uruni ADR | Amends | Afloat |
|---|---|---|
| [059](https://github.com/kerti/uruni/blob/main/docs/ADR/059-who-stays-signed-in-after-a-restore.md) | §7, who stays signed in after a Restore | #406 |
| [060](https://github.com/kerti/uruni/blob/main/docs/ADR/060-what-ends-an-undo-offer.md) | §7, what ends an undo offer | #374 (U3) |
| [062](https://github.com/kerti/uruni/blob/main/docs/ADR/062-a-backup-dated-in-the-future-is-never-the-latest.md) | §3, which Backup is the newest | #396, #409 |
| [064](https://github.com/kerti/uruni/blob/main/docs/ADR/064-future-dated-backups-have-a-quota-of-their-own.md) | §2, the quotas | #411, #413 |

[061](https://github.com/kerti/uruni/blob/main/docs/ADR/061-a-confirmed-restore-runs-to-its-end.md) and [063](https://github.com/kerti/uruni/blob/main/docs/ADR/063-a-restore-needs-the-session-that-asked-for-it.md) settle points that ADR-057 and ADR-059 leave open. Afloat's rulings are #408 for 061, and for 063 the one ADR 0007 records (*Who stays signed in*). Three of 061's four points were ruled here: point 1 in part (B7), point 3, which also changes a point of 059 (B5), and point 4 (B6).

### Clause by clause

*Same* is what Afloat ships. *Differs, ruled* names the ruling. *To build* is a difference ruled away in *Rulings* and not built yet.

| § | ADR-057's clause | Afloat | Ruling or issue |
|---|---|---|---|
| 1 | One Household to a file, a logical export, gzipped JSON; a zip only with attachments | Same | #243 |
| 1 | A totals block, proven before the commit | Same | #243 (D6) |
| 1 | `format_version`: one integer, edited in place before releases carry data forward, one upgrade step a change after; a newer file is refused | Same: 1 until v1.0, as §1 itself says | #243 (G6) |
| 1 | The name's shape, in UTC; old names stay readable | Same | #321 (O1) |
| 2 | Keeps 7 scheduled, 3 manual, 3 pre-restore, each kind on its own; future-dated ones apart (064) | Same | #411 |
| 2 | `pre_restore` on the wire, `pre-restore` in a name | Same | #321 (O1) |
| 2 | The database copy before an upgrade: not a Backup, newest 3, boot marker, never uploaded | Same | #323 |
| 2 | Its future-dated copies counted apart (064) | Same | #413 |
| 3 | A pass every hour at `AFLOAT_SCHEDULE_MINUTE` (default 20); a bad value refuses boot; the guide spaces instances | Same | #383 |
| 3 | At boot only the off-site listing runs; saving off-site settings starts an upload at once | Same: the fresh Backup for an older `format_version` waits for the set minute too, once v1.0 gives it something to do | #383 |
| 3 | A 5-minute tolerance on every window | Same | #383 |
| 3 | Written only if changed since the newest scheduled or manual Backup dated by now (062) | Same | #409 |
| 3 | A rolling 24 h window on scheduled Backups only | Same | #383, #396 |
| 3 | An equal pre-restore Backup is reused | Same | #324, #409 |
| 4 | A press writes a manual Backup when the data changed, else nothing, and uploads what is missing | Same | #363 |
| 4 | The press answers with that Backup's entry | **To build**, as Uruni | B1, #418 |
| 4 | Only the scheduler writes | **To build**, as Uruni | B2, #417 |
| 4 | A press joins only a run not yet started; pending never sticks; `uploaded_fresh` survives a re-arm | Same | #363, #372 |
| 5 | The copied package: SigV4, age at work factor 17, collection on slot release | Same | #327, #358 |
| 5 | Settings file outside the database and the backup directory, 0600 in 0700, an entry per Household, never fails boot | Same | #327 |
| 5 | Object names; the app never deletes; catch-up newest first; only scheduled and manual | Same | #327 |
| 5 | 7-day refresh of the newest local Backup dated by now; `last_offsite_at` clamped | Same | #363, #371 |
| 5 | Remove clears the button result and starts no run | Same | #363 |
| 5 | A new destination settles the press; a save that keeps it keeps the result | Same | #363 |
| 5 | Failure as `{category, since, at}`, over ten categories | Same | #363 |
| 5 | The connection test answers put, get and list, with a probe per Household | Same | #327 |
| 6 | The list's shape and each item's | Same; `undo` (§7) also carries the Backup's `taken_at` | #321, #374 |
| 6 | The off-site list: plain names, highest generation | Same | #328 |
| 6 | The off-site status, from memory | Same | #363 |
| 6 | Every instant on the backup routes is UTC, whole seconds | **To build**, as Uruni | B3, #418 |
| 6 | Environment variables carry the app's prefix, shared ones included | Differs, ruled: `PORT` has none, as in Uruni | #337 |
| 6 | Named error cases: too large, settings unreadable, format too new, passphrase required or wrong, in the demo | Same: one code for required and wrong (splitting it is parked, #365) | #321 |
| 6 | Named error case: the write failed | **To build**, as Uruni | B4, #418 |
| 7 | The password before a download, a Restore and every off-site change, on one throttle | Same; no Member signs in without a password | #243 (D2), #322 (O9) |
| 7 | Inspect, then confirm: pre-restore Backup, one transaction, hash re-check, 60 s | Same | #324, #402 |
| 7 | The password and no typed word; the preview names what is replaced and the Backup's date | Same | #370 |
| 7 | Undo last Restore: a file record that survives a restart, its Backup spared and named in the request | Same | #374 (U1, U2, U5, U7) |
| 7 | The button reads *Kembalikan data sebelumnya* | Differs, ruled: *Batalkan pemulihan terakhir*, since *Kembalikan* is Put back | #374 (U4) |
| 7 | The offer ends when something a Restore writes changes, and a login does not (060) | Same | #374 (U3) |
| 7 | The same clause, for a Budget Period Afloat opened on its own | Differs, ruled: it does not end the offer | #374 (U6) |
| 7 | The restorer stays signed in on a new session and everyone else is signed out (059) | Same | #406 |
| 7 | Once the password is accepted, a Restore runs to its end without the client (061) | Same | #408 |
| 7 | It ends with all of it done, the offer included, or with nothing changed (061, point 1) | Same as Uruni builds it: a record that cannot be written leaves the Restore done with no offer, and a commit that fails loses the earlier one | #374 (U1), B7 |
| 7 | A restorer whose client has left keeps the old session (061, point 3) | **To build**, as Uruni | B5, #416 |
| 7 | An app that never got the answer says the outcome is not known, then loads the data afresh (061, point 4) | **To build**, as Uruni | B6, #416 |
| 7 | From off-site storage the stored passphrase is tried first; a field only after a refusal | Same | #328, #329 |
| 7 | An upload takes a plain Backup or `.age` with its passphrase | Same | #243 (O7) |
| 7 | That upload is the way back when the server is lost | Differs, ruled: it loads only the signed-in Member's Household, so the way back is `afloat restore` | #243 (G1) |
| 7 | `<app> restore <file>` on the server, which reads `.age` | Differs, ruled: it reads `.age`, but refuses an instance that already holds the Household, and never migrates | #243 (O3), #325, #328 |
| 8 | The card's order, ending with Restore from a file | Differs, ruled: the Backup passphrase part follows it | `docs/agents/ui-conventions.md`, § Settings > Backups |
| 8 | A press line with `role=status`; a press always gets an answer | Same: a toast, with the line while off-site storage is set up | #370 |
| 8 | Status on two lines, one merged list, the row and its name, the dialog, a confirm that replaces it, no *Lokasi*, no em dash | Same | #370 |
| 9 | Only a Member in the Backup restores | Same, an undo included | #373 |
| 9 | Every Member is told of a Restore, whatever their Backup alerts switch | Same | [ADR 0009](0009-backup-alerts-and-backups-by-mail.md) |
| 10 | In the demo a press writes locally only and the off-site routes answer 403 | Differs, ruled: the status route answers a blank 200, and Restore, upload and download are refused too. The contract says so; nothing is built (#223) | #363 (G10), #243 (O10) |

### Copying between the apps

ADR-057 names the app to copy for each variant, as the reference and not the authority.

| An app later needs | Copy from | Afloat |
|---|---|---|
| Attachments in its Backups | Uruni | Has none |
| Sending mail | Balances | Copied its mailer; built the attachment first, which Balances copies from here ([ADR 0009](0009-backup-alerts-and-backups-by-mail.md), M12) |
| More than one Household to an instance | **Afloat** | The source |
| More than one Member (§9) | Balances, and Afloat for what it lacks | Built here |

Afloat took `internal/offsite` from Uruni; its files name the commit, and a fix there is ported by hand (#243, Q9).

## Consequences

- What is left to build is B1 to B6, in #416, #417 and #418, all before the first release.
- A later change to the shared design is a new Uruni ADR first, then a follow-up here. A ruling for Afloat alone is recorded here with its difference named.
- Balances takes this design and, for more than one Household, Afloat's code.
- No Afloat or Uruni tag until both apps ship their ADR-057 and ADR-058 parts (the maintainer, 24 Dec 2026).

## What it changes in ADR 0007

No decision. The rules that came with the shared design are already there, each written by the change that built it: the scheduler and retention (#383, #396, #409, #411), the status line (#370), Restore (#373, #402, #406, #408), Undo last Restore (#374) and off-site storage (#363, #371). ADR 0007 gains two pointers to this file. Where both speak of a rule, ADR 0007 has the detail.

## Rulings

The maintainer ruled these on 28 Dec 2026, in #385: differences from ADR-057 that no earlier ruling covered. The labels are this file's own.

- **B1. A press says where the Backup lives, as the list does.** When nothing is new, Take a Backup now answers with the newest Backup's entry, and its `location` was always `server`, even for one held in off-site storage. It takes the list's own answer. Until the destination has been listed since the start, both say `server`, as in Uruni. No change to the contract's shape.
- **B2. Only the scheduler writes a scheduled or manual Backup.** The request wrote the manual one itself, under the Household's lock. It now asks the scheduler's goroutine and waits for that visit to end (ADR-056, points 2 and 4): presses that arrive before the visit starts share it and its answer, one that arrives later gets a visit of its own, and a client that leaves does not stop it. **A press visits its own Household only**, never the others: a tick is the whole instance's in Uruni because an instance holds one fund. The pre-restore Backup stays with the Restore that needs it, as in Uruni.
- **B3. `undo.restored_at` is in whole seconds on the wire**, as every other instant on the backup routes is. The stored instant keeps its milliseconds, because the rule for a Period Afloat opened on its own compares it with stored instants (ADR 0007, *Undo last restore*).
- **B4. A file that cannot be written has a code of its own, `BACKUP_WRITE_FAILED`** (ADR-056's `backup_write_failed`), with its words in both locales. It answers a Backup file that Take a Backup now cannot write, the pre-restore Backup of a Restore or an undo, and the temporary file of a Restore's preview. A database read that fails stays `INTERNAL`.
- **B5. A restorer whose client has left keeps the old session** (ADR-061, point 3). It **amends #406**, whose "the old token stops working" holds only while the client is there to receive the new one; every other session still ends in the Restore's transaction. The cost is accepted: a copy of that one cookie held elsewhere stays good, as it was before the Restore, and a password change still ends it. The server sees only a connection that was closed. A phone that merely lost its signal looks connected, and that Member may have to sign in again. Letting the old token live until the new one is used would reach them, and was refused: two live tokens for one session, and a schema change.
- **B6. An app that never got the answer says so** (ADR-061, point 4): a Restore or an undo whose answer is lost says that the outcome is not known, and then the app loads the data afresh. It said "try again", though the Restore runs to its end (#408). The words promise no result, since a large Restore may still be running when the app reloads. It ships with B5: a session that lives on in an app that did not reload would show the replaced data.
- **B7. A commit that fails takes the earlier undo offer with it**, and that stays. The earlier Restore's record goes just before the commit, so that a process that dies between the commit and the new record leaves no offer rather than a wrong one. Uruni does the same and accepts the same cost (kerti/uruni#1028), so this is no difference between the apps, only from the letter of ADR-061, point 1. The earlier pre-restore Backup stays in the list.
