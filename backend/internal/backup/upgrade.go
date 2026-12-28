package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The database copy before an upgrade (ADR 0007, Q7; Uruni #517's design).
//
// A Backup cannot be restored onto an older binary and `migrate down` is no
// rollback, so before `serve` migrates a database that already has a schema, it
// writes a VACUUM INTO copy of the file the *old* binary opens, in
// AFLOAT_BACKUP_DIR. The copy is the operator's: it holds every Household and the
// auth state, is never listed by a Backup route and never uploaded, and is not a
// Backup. A marker file beside it decides when a copy is due, so a boot that
// fails and is retried does not write another and rotate the clean one out.

// MarkerName is the boot marker's file name (backup-format.md, File names).
const MarkerName = "afloat-boot-version"

// CopyQuota is how many database copies are kept, in a quota of their own: the
// newest 3, by names the copy's own pattern matched, never counted against a
// Household's Backups. Copies dated in the future have as many again (PruneCopies).
const CopyQuota = 3

// unknownVersion stands in a copy's name for a version nothing recorded: a
// database that has a schema and no marker (a first upgrade, or a marker lost).
const unknownVersion = "unknown"

// copyNamePattern is the database copy's name, as backup-format.md gives it. A
// version is [0-9A-Za-z.+-]: '_' is not one, so "_from-" and "_to-" split a name
// one way only.
var copyNamePattern = regexp.MustCompile(`^afloat-pre-upgrade-([0-9]{8})-([0-9]{6})_from-([0-9A-Za-z.+-]+)_to-([0-9A-Za-z.+-]+)\.sqlite$`)

// SanitizeVersion is a version as a file name and the marker carry it: a
// character outside [0-9A-Za-z.+-] becomes '-', so it is one path element and
// one line, and the empty version is "unknown".
func SanitizeVersion(v string) string {
	if v == "" {
		return unknownVersion
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '.', r == '+', r == '-':
			return r
		}
		return '-'
	}, v)
}

// CopyName is a database copy's file name: the instant it was made, in UTC, and
// the version the database was last booted by and the one about to migrate it.
type CopyName struct {
	At       time.Time
	From, To string
}

// String is the file name: afloat-pre-upgrade-<YYYYMMDD>-<HHMMSS>_from-<version>_to-<version>.sqlite.
func (c CopyName) String() string {
	return fmt.Sprintf("afloat-pre-upgrade-%s_from-%s_to-%s.sqlite", c.At.UTC().Format(nameStamp), SanitizeVersion(c.From), SanitizeVersion(c.To))
}

// ParseCopyName reads a database copy's name, and only the shape the contract
// declares: a name that matches but is not a real instant, or is not the name the
// app would write for what it says, is not one of ours and is left alone.
func ParseCopyName(s string) (CopyName, bool) {
	m := copyNamePattern.FindStringSubmatch(s)
	if m == nil {
		return CopyName{}, false
	}
	at, err := time.Parse(nameStamp, m[1]+"-"+m[2])
	if err != nil {
		return CopyName{}, false
	}
	c := CopyName{At: at.UTC(), From: m[3], To: m[4]}
	if c.String() != s {
		return CopyName{}, false
	}
	return c, true
}

// Marker is the boot marker: what a boot of `serve` last recorded (ADR 0007).
//
//   - Booted is the version a boot last got all the way through (the schema is
//     ready and the port is bound). Empty when nothing has.
//   - Snapshotted is the version a copy was last taken for, or that needed none.
//     A boot of a different version takes one. A retried boot of the same version
//     takes none, so a crash loop writes the clean copy once.
//   - Checksum is the SHA-256 of the database file as it was when the last copy
//     was taken, or empty when no boot has hashed it. A boot with a migration
//     pending takes a copy too when the file no longer hashes to this: a file put
//     back from an older copy under the same version differs, and a crash loop
//     leaves the file as it was.
type Marker struct {
	Booted      string
	Snapshotted string
	Checksum    string
}

// encode is the marker's file: three key=value lines. A value is a sanitised
// version or hex, so none holds a newline.
func (m Marker) encode() []byte {
	return []byte("booted=" + m.Booted + "\nsnapshotted=" + m.Snapshotted + "\nchecksum=" + m.Checksum + "\n")
}

var checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// parseMarker reads a marker, strictly: every key once, nothing else. A marker
// that does not parse is no marker, which costs one extra copy and never loses
// one.
func parseMarker(b []byte) (Marker, bool) {
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 3 {
		return Marker{}, false
	}
	var m Marker
	for i, key := range []string{"booted", "snapshotted", "checksum"} {
		v, ok := strings.CutPrefix(lines[i], key+"=")
		if !ok {
			return Marker{}, false
		}
		switch i {
		case 0:
			m.Booted = v
		case 1:
			m.Snapshotted = v
		case 2:
			m.Checksum = v
		}
	}
	if m.Checksum != "" && !checksumPattern.MatchString(m.Checksum) {
		return Marker{}, false
	}
	if m.Booted != "" && SanitizeVersion(m.Booted) != m.Booted || m.Snapshotted != "" && SanitizeVersion(m.Snapshotted) != m.Snapshotted {
		return Marker{}, false
	}
	return m, true
}

// ReadMarker is the marker in dir. ok is false when there is none, or the file is
// not one this app wrote; an error is a marker that could not be read at all.
func ReadMarker(dir string) (m Marker, ok bool, err error) {
	b, err := os.ReadFile(filepath.Join(dir, MarkerName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Marker{}, false, nil
		}
		return Marker{}, false, fmt.Errorf("read the boot marker: %w", err)
	}
	m, ok = parseMarker(b)
	if !ok {
		slog.Warn("the boot marker is not one this version wrote; treating it as missing", "file", filepath.Join(dir, MarkerName))
	}
	return m, ok, nil
}

func writeMarker(dir string, m Marker) error {
	return ReplaceFileAtomic(dir, MarkerName, func(w io.Writer) error {
		_, err := w.Write(m.encode())
		return err
	})
}

// MarkBooted records that a boot of version got all the way through: `serve`
// calls it once the schema is ready and the port is bound, and only when it
// migrates (AFLOAT_AUTO_MIGRATE on). Booted and snapshotted both become the
// version, and the checksum is kept. A failure is logged and not fatal: the
// copy this boot may have taken is already on disk, and the cost of a marker that
// stays behind is one more copy at the next version change.
func MarkBooted(dir, version string) {
	v := SanitizeVersion(version)
	m, _, err := ReadMarker(dir)
	if err != nil {
		slog.Warn("the boot marker could not be advanced", sqlite.ErrAttr(err))
		return
	}
	m.Booted, m.Snapshotted = v, v
	if err := writeMarker(dir, m); err != nil {
		slog.Warn("the boot marker could not be advanced", sqlite.ErrAttr(err))
	}
}

// PreUpgrade is the step `serve` runs before it migrates (AFLOAT_AUTO_MIGRATE on):
// the copy, its retention and the marker. reset-password, healthcheck and
// restore never migrate and never call it.
type PreUpgrade struct {
	// DB is the open database, and Path its file, which is hashed.
	DB   *sql.DB
	Path string
	// Dir is AFLOAT_BACKUP_DIR.
	Dir string
	// Version is the build's version. Now is the application's clock: the copy's
	// name reads it (CLAUDE.md rule 5).
	Version string
	Now     func() time.Time
}

// ErrNoCopy wraps every refusal: the copy before an upgrade could not be made, so
// the caller does not migrate.
var ErrNoCopy = errors.New("refusing to migrate")

// Run takes the copy when one is due, and returns an error, with no data in the
// database changed, when one is due and cannot be written. It writes nothing and
// reads only the marker on a database with no schema, and nothing at all when no
// copy is due.
//
//	copy when   no schema yet                       -> never (a first run)
//	            the marker's snapshotted != version -> yes, from the marker's booted
//	                                                   (or "unknown": no marker)
//	            a migration is pending and the file
//	            no longer hashes to the marker's    -> yes
//
// The hash is taken only on a boot with a migration pending: it reads the whole
// file, and a boot with nothing to migrate needs no answer.
func (u PreUpgrade) Run(ctx context.Context) error {
	if u.Dir == "" || u.Path == "" || u.DB == nil || u.Now == nil {
		return fmt.Errorf("%w: the backup directory, the database path, the database and the clock are all required", ErrNoCopy)
	}
	version := SanitizeVersion(u.Version)

	marker, haveMarker, err := ReadMarker(u.Dir)
	if err != nil {
		return u.refuse(err)
	}
	hasSchema, err := sqlite.HasSchema(ctx, u.DB)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoCopy, err)
	}
	if !hasSchema {
		slog.Info("no schema yet; no database copy is needed before the first migration")
		return nil
	}
	pending, err := sqlite.MigrationPending(ctx, u.DB)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoCopy, err)
	}

	due := !haveMarker || marker.Snapshotted != version
	var sum string
	if pending {
		if sum, err = u.checksum(ctx); err != nil {
			return u.refuse(err)
		}
		if sum != marker.Checksum {
			due = true
		}
	}
	if !due {
		return nil
	}

	from := unknownVersion
	if haveMarker && marker.Booted != "" {
		from = marker.Booted
	}
	name := CopyName{At: u.Now(), From: from, To: version}
	if err := u.writeCopy(ctx, name); err != nil {
		return u.refuse(err)
	}
	// The marker follows the copy, never leads it: a crash between the two costs
	// one more copy, and the other order could cost the only one.
	if err := writeMarker(u.Dir, Marker{Booted: marker.Booted, Snapshotted: version, Checksum: sum}); err != nil {
		return u.refuse(fmt.Errorf("record that the copy was taken: %w", err))
	}
	slog.Info("database copy written before the upgrade", "file", name.String(), "dir", u.Dir, "from", from, "to", version)
	if err := PruneCopies(u.Dir, name.String(), name.At); err != nil {
		slog.Warn("old database copies could not all be removed", sqlite.ErrAttr(err))
	}
	return nil
}

// refuse is the message the operator reads: the directory, the error, and that
// the database is as it was.
func (u PreUpgrade) refuse(err error) error {
	return fmt.Errorf("%w: the database copy before the upgrade could not be written to %s: %w. "+
		"No data in the database has changed, and the previous version still runs against it. "+
		"Make the directory writable and give it room, then start again (SELF-HOSTING.md, The database copy before an upgrade)",
		ErrNoCopy, u.Dir, err)
}

// checksum is the SHA-256 of the database file. The WAL is checkpointed first, so
// the file holds everything committed and the same database hashes the same
// whatever the last shutdown left in the log: without it a crash loop after an
// unclean stop would see the file change once under it, on the first close.
func (u PreUpgrade) checksum(ctx context.Context) (string, error) {
	var busy, logFrames, checkpointed int
	if err := u.DB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return "", fmt.Errorf("checkpoint the database before hashing it: %w", err)
	}
	// A checkpoint that could not finish leaves the file short of what is
	// committed, so its hash would not be stable across boots: refuse, as for
	// any copy that cannot be made, rather than copy again on every retry.
	if busy != 0 {
		return "", fmt.Errorf("checkpoint the database before hashing it: the database was busy (%d of %d log frames moved)", checkpointed, logFrames)
	}
	f, err := os.Open(u.Path)
	if err != nil {
		return "", fmt.Errorf("open the database file to hash it: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash the database file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeCopy makes the copy: VACUUM INTO a temporary file in Dir (the TempPrefix,
// which no listing or retention pass matches), fsync, never-overwriting rename,
// directory fsync. VACUUM INTO takes a path of its own, so the temporary file is
// made first, empty, which it accepts.
func (u PreUpgrade) writeCopy(ctx context.Context, name CopyName) error {
	tmp, err := os.CreateTemp(u.Dir, TempPrefix+"pre-upgrade-*")
	if err != nil {
		return fmt.Errorf("create a temporary file: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("create a temporary file: %w", err)
	}
	if _, err := u.DB.ExecContext(ctx, `VACUUM INTO ?`, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("copy the database: %w", err)
	}
	if err := PublishFile(u.Dir, tmpPath, name.String()); err != nil {
		return fmt.Errorf("publish the copy as %s: %w", name.String(), err)
	}
	return nil
}

// PruneCopies keeps the newest CopyQuota database copies and removes the rest.
// Those dated after now are counted apart, in a quota of the same size (#413, as
// #411 rules for Backups): a clock that ran ahead stamped them, and counted
// together they would sort first and push out the real ones. It looks only at names
// the copy's own pattern matched, regular files, so a Backup, the marker, a
// temporary file and anything an operator put in the directory are never touched.
// keep is the copy just written and is never removed, wherever it sorts: a
// backstop, since counting apart covers what used to sort before it after a clock
// was set back. It carries on past a file it could not remove and reports the
// first failure.
func PruneCopies(dir, keep string, now time.Time) error {
	des, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("backup: list %s: %w", dir, err)
	}
	type entry struct {
		file string
		at   time.Time
	}
	var copies []entry
	for _, de := range des {
		c, ok := ParseCopyName(de.Name())
		if !ok || !de.Type().IsRegular() {
			continue
		}
		copies = append(copies, entry{file: de.Name(), at: c.At})
	}
	slices.SortFunc(copies, func(a, b entry) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return strings.Compare(b.file, a.file)
	})
	var first error
	kept := map[bool]int{} // by whether the copy is dated after now
	for _, e := range copies {
		future := e.at.After(now)
		kept[future]++
		if kept[future] <= CopyQuota || e.file == keep {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.file)); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = fmt.Errorf("backup: remove an old database copy: %w", err)
		}
	}
	return first
}
