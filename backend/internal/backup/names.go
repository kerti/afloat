package backup

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Kind is who made a Backup. The kind is in the file's name and in a Backup's
// place in the retention quotas, never in the file (backup-format.md).
type Kind string

const (
	KindScheduled  Kind = "scheduled"
	KindManual     Kind = "manual"
	KindPreRestore Kind = "pre_restore"
)

// Quota is how many of a kind a Household keeps: newest 7 scheduled, 3 manual
// and 3 pre-restore, separate quotas (ADR 0007, D5).
func (k Kind) Quota() int {
	switch k {
	case KindScheduled:
		return 7
	case KindManual, KindPreRestore:
		return 3
	}
	return 0
}

// inName is the kind as a file name spells it: hyphenated, where the API's is
// not.
func (k Kind) inName() string { return strings.ReplaceAll(string(k), "_", "-") }

// TempPrefix starts the name of every temporary or staging file. No listing,
// retention pass or name check matches it, so a file half-written when the
// process died is never taken for a Backup, and is swept at boot.
const TempPrefix = ".afloat-tmp-"

// namePattern is the contract's BackupName, which this file is the code of: the
// name is the contract's, never anything a request makes up.
var namePattern = regexp.MustCompile(`^afloat-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})-([0-9]{8})-([0-9]{6})-(scheduled|manual|pre-restore)-fv([0-9]{1,4})-([0-9a-f]{12})\.json\.gz$`)

// nameStamp is the UTC stamp a name carries, date then time.
const nameStamp = "20060102-150405"

// Name is a Backup's file name taken apart: the Household, the second it was
// taken in UTC, its kind, its format_version and the first 12 hex digits of its
// change hash. It is the whole of what listing reads of a Backup, and no file is
// opened for it.
type Name struct {
	HouseholdID   uuid.UUID
	TakenAt       time.Time
	Kind          Kind
	FormatVersion int
	Hash12        string
}

// String is the file name: afloat-<household_id>-<YYYYMMDD>-<HHMMSS>-<kind>-fv<N>-<hash12>.json.gz.
func (n Name) String() string {
	return fmt.Sprintf("afloat-%s-%s-%s-fv%d-%s.json.gz",
		n.HouseholdID.String(), n.TakenAt.UTC().Format(nameStamp), n.Kind.inName(), n.FormatVersion, n.Hash12)
}

// ParseName reads a name, and only the shape the contract declares. A name that
// matches the pattern but is not a real instant, an id that is not canonical, a
// format_version of 0 or one with a leading zero is not one the app wrote, and
// is not a Backup.
func ParseName(s string) (Name, bool) {
	m := namePattern.FindStringSubmatch(s)
	if m == nil {
		return Name{}, false
	}
	id, err := uuid.Parse(m[1])
	if err != nil || id.String() != m[1] {
		return Name{}, false
	}
	at, err := time.Parse(nameStamp, m[2]+"-"+m[3])
	if err != nil {
		return Name{}, false
	}
	version, err := strconv.Atoi(m[5])
	if err != nil || version < 1 {
		return Name{}, false
	}
	kind := Kind(strings.ReplaceAll(m[4], "-", "_"))
	n := Name{HouseholdID: id, TakenAt: at.UTC(), Kind: kind, FormatVersion: version, Hash12: m[6]}
	// Only a name the app would write itself: one that renders back to the same
	// text (fv01 is not fv1). The store opens and removes by the rendered name,
	// so a look-alike that parsed would be listed but never removable.
	if n.String() != s {
		return Name{}, false
	}
	return n, true
}
