# A Backup is proven before it is relied on

**Status: `draft`.** Ruled by the maintainer on 28 Dec 2026 (#423, part of #243). Afloat adopts Uruni's [ADR-065](https://github.com/kerti/uruni/blob/main/docs/ADR/065-a-backup-is-proven-before-it-is-relied-on.md), the reference text for both apps; where an Afloat ruling differs, the ruling wins.

## Context

A Backup file was trusted by its name. The hash in the newest file's name decided "nothing new", and the raw bytes were uploaded, refreshed after 7 days and mailed without being opened. A damaged file could stop fresh Backups, or replace the good copy in off-site storage.

## Decision

1. **Proof.** Afloat reads the whole `.json.gz`, so gzip's checksum and length are checked, recomputes the change hash from what it read, and compares it with the hash in the name. It also checks that the file belongs to the Household its name carries. Anything else, a file that cannot be read included, is damaged. Running out of memory or file handles is the server's own trouble, not the file's, and never marks a Backup damaged.
2. **When.** As the reason to write nothing (a press, a scheduled pass, the scheduled window); when a pre-restore Backup is reused; and right before an upload, a refresh or a mail.
3. **Cost.** While it runs, Afloat remembers proven files by path, size and modification time, so the hourly check reads a file again only when that no longer matches. Uploads, refreshes, mails and reused pre-restore Backups always read the file in full.
4. **Damaged.** The file is moved aside at once: renamed `<name>.damaged`, 0600, same folder, and logged as a warning. It leaves the list, the retention counts and every send, and stays out after a restart. Afloat never removes it; `SELF-HOSTING.md` tells the operator to look at it or delete it. The run that found it writes a fresh Backup. An upload, refresh or mail that finds it is skipped, and the next scheduled pass writes the fresh one. Other Households are not affected.
5. **The off-site settings file** holds every Household's entry, so Afloat keeps refusing to write over a broken one, as it does today. The operator repairs it.

## Consequences

- Damage that changes neither a file's size nor its time is found at the next upload, refresh, mail or reuse, not at the hourly check.
- `.damaged` files stay until the operator removes them.
