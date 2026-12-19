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
