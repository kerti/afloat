// Adapted from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/settings.go).
// Afloat: Uruni's file holds one Settings; this one holds one per Household
// ({"households": {"<household_id>": ...}}, ADR 0007, S1), so the load and the
// atomic save work on the whole document (LoadAll, SaveAll) and SettingsFile
// serialises the writes that several Households share. The shape checks, the
// atomic write and its temp sweep are Uruni's. Uruni is not changed by this
// copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

// The settings file (ADR-053, "Settings: one screen, one file, nothing in the
// database"). It is state the app writes, never something an operator edits, and
// config.Load does not read it. It lives in a directory of its own beside the
// database, so its mode does not depend on how the data volume was mounted.
// Afloat's holds an entry per Household; Uruni's held one.

const (
	// SettingsDirName is the directory, inside the directory of AFLOAT_DATABASE_PATH.
	SettingsDirName = "offsite"
	// SettingsFileName is the one file in it.
	SettingsFileName = "settings.json"

	dirMode  fs.FileMode = 0o700
	fileMode fs.FileMode = 0o600

	// maxSettingsBytes bounds what Load reads and what a save may write: an entry
	// is a handful of short strings (a few KiB at the contract's own caps), so a
	// file of this size holds more Households than an instance is meant to have.
	maxSettingsBytes = 4 << 20
)

// ErrNotDurable is the cause of a SaveSettings error that came after the rename:
// the new file is in place under its final name and only the directory fsync
// failed, so durability across a power loss is unproven. The save took effect.
var ErrNotDurable = errors.New("offsite: the settings were written but not proven durable")

// ErrSettingsTooLarge is a save whose file would be larger than Load reads.
// Nothing was written: the old file is in place and still readable.
var ErrSettingsTooLarge = errors.New("offsite: the settings would be larger than a read accepts")

// tempPattern is os.CreateTemp's pattern for the write; SweepTemps removes what it
// makes.
const tempPattern = SettingsFileName + ".*.tmp"

// ErrInvalidSettings is the cause of a Load that found a file it will not use:
// not JSON of the expected shape, or holding settings that fail Validate. Any
// other error from Load is the file being unreadable.
var ErrInvalidSettings = errors.New("offsite: the settings file is not valid")

// Settings is a Household's entry in the file: its destination (the endpoint,
// bucket, region, path style and the two keys), which is set or absent as a
// whole, and its Backup passphrase with the key generation (ADR 0009, #377). The
// entry is flat. With a destination it holds every field; after a Remove it holds
// {"passphrase":"...","key_generation":N}; with neither, {"key_generation":N},
// which is why the fields but KeyGeneration are omitempty. A destination never
// stands without a passphrase.
type Settings struct {
	Endpoint   string `json:"endpoint,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	Region     string `json:"region,omitempty"`
	PathStyle  bool   `json:"path_style,omitempty"`
	AccessKey  string `json:"access_key,omitempty"`
	SecretKey  string `json:"secret_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`

	// KeyGeneration is N in an encrypted file's name: which passphrase it was
	// locked with. It goes up whenever the passphrase changes, by one or past
	// what the destination holds, and outlives a Remove and a clear of the passphrase. 0 means "never chosen",
	// which only an entry with no passphrase can hold.
	KeyGeneration int `json:"key_generation"`
}

// DirFor is the settings directory for the database at dbPath.
func DirFor(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), SettingsDirName)
}

// HasDestination reports whether any field of the destination is set. It is what
// "off-site storage is set" means: a passphrase alone is not a destination.
// PathStyle alone does not count.
func (s Settings) HasDestination() bool {
	return s.Endpoint != "" || s.Bucket != "" || s.Region != "" ||
		s.AccessKey != "" || s.SecretKey != ""
}

// IsEmpty reports whether neither a destination nor a passphrase is set: the
// state of a fresh instance and of one whose passphrase was cleared. PathStyle
// alone does not count.
func (s Settings) IsEmpty() bool {
	return !s.HasDestination() && s.Passphrase == ""
}

// Config is the client configuration these settings describe.
func (s Settings) Config() Config {
	return Config{
		Endpoint:  s.Endpoint,
		Bucket:    s.Bucket,
		Region:    s.Region,
		PathStyle: s.PathStyle,
		AccessKey: s.AccessKey,
		SecretKey: s.SecretKey,
	}
}

// FieldError is a shape refusal that names the field at fault, by its JSON key.
type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string { return fmt.Sprintf("offsite: %s: %v", e.Field, e.Err) }
func (e *FieldError) Unwrap() error { return e.Err }

// InvalidField is the field name, for the HTTP layer's field-naming errors.
func (e *FieldError) InvalidField() string { return e.Field }

// Rule is the refusal in the API's rule vocabulary (the contract's VALIDATION
// {field, rule}): required, min or pattern. Afloat's: Uruni's HTTP layer named
// the field only.
func (e *FieldError) Rule() string {
	switch {
	case errors.Is(e.Err, errEndpointRequired), errors.Is(e.Err, errBucketRequired),
		errors.Is(e.Err, errRegionRequired), errors.Is(e.Err, errAccessKeyRequired),
		errors.Is(e.Err, errSecretKeyRequired), errors.Is(e.Err, errPassphraseRequired):
		return "required"
	case errors.Is(e.Err, ErrPassphraseTooShort):
		return "min"
	}
	return "pattern"
}

var (
	errEndpointRequired   = errors.New("offsite: endpoint is required")
	errBucketRequired     = errors.New("offsite: bucket is required")
	errAccessKeyRequired  = errors.New("offsite: access key is required")
	errSecretKeyRequired  = errors.New("offsite: secret key is required")
	errPassphraseRequired = errors.New("offsite: passphrase is required")
	errNoGeneration       = errors.New("offsite: key generation is missing")
)

// Validate is the shape check that Save runs and Load repeats: with a
// destination, every field present, the endpoint and bucket well formed, an
// IP-literal endpoint allowed by the address rules for its scheme, and a
// passphrase; the passphrase held to ValidatePassphrase whenever there is one.
// It makes no network call, so a name that resolves somewhere forbidden is
// caught where the client dials it, not here. It returns a *FieldError, or nil.
// An empty Settings is valid, and so is a passphrase with no destination; a
// partial destination is not, and neither is a destination with no passphrase.
// It does not look at KeyGeneration: the caller chooses that after the shape is
// known good.
func (s Settings) Validate() error {
	if !s.HasDestination() {
		if s.Passphrase == "" {
			return nil
		}
		return CheckPassphrase(s.Passphrase)
	}
	if s.Endpoint == "" {
		return &FieldError{"endpoint", errEndpointRequired}
	}
	u, err := parseEndpoint(s.Endpoint)
	if err != nil {
		return &FieldError{"endpoint", err}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if err := checkAddr(u.Scheme, ip); err != nil {
			return &FieldError{"endpoint", err}
		}
		if !s.PathStyle {
			return &FieldError{"path_style", errIPNeedsPathForm}
		}
	}
	if s.Bucket == "" {
		return &FieldError{"bucket", errBucketRequired}
	}
	if !validBucket(s.Bucket) {
		return &FieldError{"bucket", errBucketShape}
	}
	if s.Region == "" {
		return &FieldError{"region", errRegionRequired}
	}
	if s.AccessKey == "" {
		return &FieldError{"access_key", errAccessKeyRequired}
	}
	if hasSpaceOrControl(s.AccessKey) {
		return &FieldError{"access_key", errKeysShape}
	}
	if s.SecretKey == "" {
		return &FieldError{"secret_key", errSecretKeyRequired}
	}
	if hasSpaceOrControl(s.SecretKey) {
		return &FieldError{"secret_key", errKeysShape}
	}
	return CheckPassphrase(s.Passphrase)
}

// CheckPassphrase is the Backup passphrase's shape check as a *FieldError naming
// the field: required when empty, then ValidatePassphrase's rules. The one check
// behind a destination's entry, a passphrase-only entry and a Member's
// set of the passphrase.
func CheckPassphrase(p string) error {
	if p == "" {
		return &FieldError{"passphrase", errPassphraseRequired}
	}
	if err := ValidatePassphrase(p); err != nil {
		return &FieldError{"passphrase", err}
	}
	return nil
}

// RequireComplete is Validate for a save of the destination: the same checks, and
// a Settings with no destination is refused too, since a save sets the
// destination up and Remove is what switches it off.
func (s Settings) RequireComplete() error {
	if !s.HasDestination() {
		return &FieldError{"endpoint", errEndpointRequired}
	}
	return s.Validate()
}

// Entries is the file's content: each Household's Settings by its id, in the
// canonical lowercase form. A Household with nothing configured may still hold an
// entry, which then carries only its key generation (a removal leaves it).
type Entries map[string]Settings

// document is the file as it is written.
type document struct {
	Households map[string]Settings `json:"households"`
}

// householdID is the canonical lowercase UUID text a Household's id is stored
// under. It is checked here and not parsed, so this package stays free of the
// app's id type; the caller canonicalises before it asks (CLAUDE.md rule 2).
var householdID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidHouseholdID reports whether id is a canonical lowercase UUID.
func ValidHouseholdID(id string) bool { return householdID.MatchString(id) }

// LoadAll reads every Household's settings in dir. A missing file is no entries
// and no error: nothing has been set up. A file that cannot be read comes back as
// that error, and one that can be read but is not usable wraps ErrInvalidSettings:
// one entry that fails its checks makes the whole file unusable, because a file
// this app did not write cannot be trusted for the other Households either. Boot
// never fails on either: the caller treats the feature as off and reports that the
// settings need attention.
func LoadAll(dir string) (Entries, error) {
	if dir == "" {
		// Never a path relative to the working directory.
		return nil, errors.New("offsite: no settings directory")
	}
	// Without O_NONBLOCK, opening a named pipe under the file's name waits for a
	// writer that never comes, and nothing can interrupt it.
	f, err := os.OpenFile(filepath.Join(dir, SettingsFileName), os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // dir is derived from AFLOAT_DATABASE_PATH, the file name is fixed
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Entries{}, nil
		}
		return nil, fmt.Errorf("offsite: reading the settings file: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("offsite: reading the settings file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file", ErrInvalidSettings)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err != nil {
		return nil, fmt.Errorf("offsite: reading the settings file: %w", err)
	}
	if len(raw) > maxSettingsBytes {
		return nil, fmt.Errorf("%w: too large", ErrInvalidSettings)
	}

	var doc document
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	var extra json.RawMessage
	if dec.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("%w: more than one JSON value", ErrInvalidSettings)
	}
	out := make(Entries, len(doc.Households))
	for id, s := range doc.Households {
		if !ValidHouseholdID(id) {
			return nil, fmt.Errorf("%w: an entry is not named by a household id", ErrInvalidSettings)
		}
		if s.KeyGeneration < 0 {
			return nil, fmt.Errorf("%w: negative key generation", ErrInvalidSettings)
		}
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
		}
		if !s.IsEmpty() && s.KeyGeneration < 1 {
			// Save always chooses N before it writes, so a complete entry without one was
			// not written by this app. Saving again lists the bucket and starts it afresh.
			return nil, fmt.Errorf("%w: %w", ErrInvalidSettings, errNoGeneration)
		}
		out[id] = s
	}
	return out, nil
}

// SaveAll writes entries to dir, creating the directory 0700 and the file 0600,
// with the atomic shape every durable file in this app has: a temp file created
// 0600 in the same directory, fsynced, renamed over the old one, and the directory
// fsynced. There is no moment the file is group-readable and a half-written file
// is never read. It does not validate: the caller does, with Validate. Callers
// serialise (SettingsFile does), since the file is shared by every Household.
func SaveAll(dir string, entries Entries) error {
	return saveSettings(osOps, dir, entries)
}

func saveSettings(ops fileOps, dir string, entries Entries) error {
	if dir == "" {
		return errors.New("offsite: no settings directory")
	}
	doc := document{Households: entries}
	if doc.Households == nil {
		doc.Households = Entries{}
	}
	data, err := json.Marshal(doc) //nolint:gosec // the file is where the keys and passphrase belong: 0600, in a 0700 directory
	if err != nil {
		return fmt.Errorf("offsite: encoding the settings: %w", err)
	}
	data = append(data, '\n')
	// A larger file would be refused by every later read, for every Household, and
	// by every later save, which reads it first (#444).
	if len(data) > maxSettingsBytes {
		return ErrSettingsTooLarge
	}

	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("offsite: creating %s: %w", dir, err)
	}
	// MkdirAll applies the umask and leaves an existing directory as it is.
	if err := os.Chmod(dir, dirMode); err != nil {
		return fmt.Errorf("offsite: securing %s: %w", dir, err)
	}

	// A crash between CreateTemp and rename leaves the plaintext secrets behind in a
	// file nothing reads again, so every write clears the old ones first.
	SweepTemps(dir)

	tmp, err := os.CreateTemp(dir, tempPattern) // created 0600
	if err != nil {
		return fmt.Errorf("offsite: creating a temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(fileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("offsite: securing the temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("offsite: writing the temp file: %w", err)
	}
	if err := ops.syncFile(tmp); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("offsite: syncing the temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("offsite: closing the temp file: %w", err)
	}
	if err := ops.rename(tmpPath, filepath.Join(dir, SettingsFileName)); err != nil {
		return fmt.Errorf("offsite: replacing the settings file: %w", err)
	}
	renamed = true
	if err := ops.syncDir(dir); err != nil {
		// The new file is in place; only its durability is unproven.
		return fmt.Errorf("offsite: syncing %s: %w: %w", dir, ErrNotDurable, err)
	}
	return nil
}

// SettingsFile is the file as the running app uses it: every read goes to the
// file, so what the app answers is what is on disk (a file an operator repaired
// is used at the next request, and a test's second server over the same
// directory sees the first one's save), and every write is serialised, since
// the Households share one file. It holds nothing but the directory.
type SettingsFile struct {
	dir string
	ops fileOps
	mu  sync.Mutex
}

// NewSettingsFile is the settings file in dir. It reads nothing and creates
// nothing: boot never fails on it.
func NewSettingsFile(dir string) *SettingsFile { return &SettingsFile{dir: dir, ops: osOps} }

// Dir is the directory.
func (f *SettingsFile) Dir() string { return f.dir }

// Get is one Household's settings: the zero Settings when it has none. The error
// is the file's own, as LoadAll says it.
func (f *SettingsFile) Get(householdID string) (Settings, error) {
	entries, err := LoadAll(f.dir)
	if err != nil {
		return Settings{}, err
	}
	return entries[householdID], nil
}

// Set replaces one Household's entry and writes the whole file again, atomically.
// It refuses, with the error LoadAll gives, to write over a file it could not
// read, so one Household's save never destroys the entries it cannot see.
// ErrNotDurable means the new file is in place and only its durability is unproven.
func (f *SettingsFile) Set(householdID string, s Settings) error {
	if !ValidHouseholdID(householdID) {
		return errors.New("offsite: the household id is not canonical")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	entries, err := LoadAll(f.dir)
	if err != nil {
		return err
	}
	entries[householdID] = s
	return saveSettings(f.ops, f.dir, entries)
}

// SweepTemps removes the temp files an interrupted SaveSettings left in dir. They
// hold the same secrets as the settings file, so Remove clears them too. Best
// effort: a file that cannot be removed is left for the next write, and a missing
// directory is nothing to sweep. The write that follows a sweep is serialised by the
// caller, so a live temp file is never removed from under it.
func SweepTemps(dir string) {
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasPrefix(name, SettingsFileName+".") && strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// fileOps are the three steps of the atomic write whose order is the point;
// a test swaps in a recorder.
type fileOps struct {
	syncFile func(*os.File) error
	rename   func(oldPath, newPath string) error
	syncDir  func(dir string) error
}

var osOps = fileOps{
	syncFile: func(f *os.File) error { return f.Sync() },
	rename:   os.Rename,
	syncDir:  syncDirectory,
}

// syncDirectory fsyncs dir so a rename into it survives a power loss. A volume
// that cannot fsync a directory (EINVAL, ENOTSUP, ENOSYS) gives no such guarantee
// and that is not a failed write.
func syncDirectory(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // dir is derived from AFLOAT_DATABASE_PATH
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil && !errors.Is(syncErr, errors.ErrUnsupported) &&
		!errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.ENOTSUP) && !errors.Is(syncErr, syscall.ENOSYS) {
		return syncErr
	}
	return closeErr
}
