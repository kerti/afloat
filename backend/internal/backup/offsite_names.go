package backup

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// An off-site object is named for the Backup it holds and the key generation it
// was locked under (ADR 0007, Off-site storage): the Backup's file name without
// ".json.gz", then ".k<N>.json.gz.age". Anyone with the passphrase of
// generation N opens it with `age -d`, and the name says nothing the Backup's
// own name does not.

const (
	backupSuffix = ".json.gz"
	objectSuffix = ".json.gz.age"
)

var objectKeyPattern = regexp.MustCompile(`^(.+)\.k([1-9][0-9]{0,8})\.json\.gz\.age$`)

// ObjectKey is the key of Backup name under key generation gen.
func ObjectKey(name Name, gen int) string {
	return strings.TrimSuffix(name.String(), backupSuffix) + ".k" + strconv.Itoa(gen) + objectSuffix
}

// ParseObjectKey reads a key the way ObjectKey wrote it, and only that. Anything
// else in a destination (the connection test's probe, another tool's file, a
// name with a leading zero in its generation) is not an object this app wrote
// and is ignored everywhere. A pre-restore name never parses as an object: that
// kind is never uploaded.
func ParseObjectKey(key string) (name Name, gen int, ok bool) {
	m := objectKeyPattern.FindStringSubmatch(key)
	if m == nil {
		return Name{}, 0, false
	}
	n, ok := ParseName(m[1] + backupSuffix)
	if !ok || n.Kind == KindPreRestore {
		return Name{}, 0, false
	}
	gen, err := strconv.Atoi(m[2])
	if err != nil {
		return Name{}, 0, false
	}
	if ObjectKey(n, gen) != key {
		return Name{}, 0, false
	}
	return n, gen, true
}

// ObjectPrefix is what every object of one Household's starts with, so a listing
// is narrowed to its own (a destination may hold several Households').
func ObjectPrefix(householdID uuid.UUID) string {
	return "afloat-" + householdID.String() + "-"
}
