package backup

import (
	"errors"
	"fmt"
)

// The refusals of the format (contract/backup-format.md, "Refusals"). Each
// changes nothing, and none carries a row's content or another Household's id.

var (
	// ErrUnreadable is BACKUP_UNREADABLE: not gzip, not one JSON object, an
	// unknown, duplicate or missing key, a value of the wrong type, a version
	// below 1. It never says why in the file's own words.
	ErrUnreadable = errors.New("backup: the file is unreadable")

	// ErrWrongHousehold is BACKUP_WRONG_HOUSEHOLD: household_id is not the
	// Household asked for.
	ErrWrongHousehold = errors.New("backup: the file is another Household's")

	// ErrTotalsMismatch is BACKUP_TOTALS_MISMATCH: totals disagrees with the
	// file's own rows.
	ErrTotalsMismatch = errors.New("backup: the totals do not match the rows")

	// ErrUnknownMember is BACKUP_UNKNOWN_MEMBER: the file holds a User this
	// Household does not have. A Restore writes no column of a User (ruled 19
	// Dec 2026, N2), and a User the instance never had would come back with no
	// credential, so `afloat restore` is the one way to load such a file.
	ErrUnknownMember = errors.New("backup: the file holds a Member this Household lacks")

	// ErrRestorerNotMember is BACKUP_RESTORER_NOT_MEMBER: the Member the Restore
	// is for is not in the file's Users, or is soft-deleted there (#373, V1, V2).
	// `afloat restore` has no signed-in Member and never answers it.
	ErrRestorerNotMember = errors.New("backup: the file does not hold the restoring Member")

	// ErrIDClash is BACKUP_ID_CLASH: the file holds an id that another
	// Household's row holds. It carries nothing, so it cannot be used to probe
	// another Household's ids.
	ErrIDClash = errors.New("backup: an id in the file is held by another Household")

	// ErrRetry is BACKUP_RETRY: a write landed between the pre-restore Backup and
	// the transaction, or the transaction passed its deadline. Nothing changed.
	ErrRetry = errors.New("backup: the Household changed or the deadline passed, retry")

	// ErrSessionEnded is UNAUTHORIZED: the session that asked for the Restore ended
	// while it waited (#406, ruled 27 Dec 2026). Nothing changed. `afloat restore`
	// has no session and never answers it.
	ErrSessionEnded = errors.New("backup: the session that asked for the Restore has ended")

	// ErrWriteFailed is BACKUP_WRITE_FAILED: a file could not be written to the
	// backup directory (full, read-only), the Backup itself or a Restore's staging
	// file (#418, ruled 28 Dec 2026). It wraps the volume's own error, for the log.
	// A Backup not written because the database is damaged is one too (#427, ruled
	// 29 Dec 2026), and wraps sqlite.ErrIntegrity; no other failed read is.
	ErrWriteFailed = errors.New("backup: the file could not be written")

	// ErrNotFound is a name that selects nothing among the Household's own
	// listed Backups: unknown, another Household's, malformed. One answer for
	// all of them, so a name cannot be used to probe another Household.
	ErrNotFound = errors.New("backup: no such Backup")

	// ErrExists is a name already taken in the directory. A Backup is never
	// written over another file.
	ErrExists = errors.New("backup: a file of that name already exists")
)

// FormatTooNewError is BACKUP_FORMAT_TOO_NEW: a format_version greater than the
// binary's.
type FormatTooNewError struct {
	Version   int
	Supported int
}

func (e *FormatTooNewError) Error() string {
	return fmt.Sprintf("backup: format_version %d is newer than this binary's %d", e.Version, e.Supported)
}

// The caps' names, as the contract's args.limit spells them.
const (
	LimitUploadBytes   = "upload_bytes"
	LimitExpandedBytes = "expanded_bytes"
	LimitRows          = "rows"
)

// TooLargeError is BACKUP_TOO_LARGE: a cap was passed. Limit says which, Max is
// the cap. Table names the table for a row cap and is never sent: it is for the
// log.
type TooLargeError struct {
	Limit string
	Max   int64
	Table string
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("backup: over the %s cap of %d", e.Limit, e.Max)
}
