package backup

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const aHousehold = "0192f0a0-0000-7000-8000-000000000001"

func TestParseNameReadsTheContractsShapeAndOnlyIt(t *testing.T) {
	good := "afloat-" + aHousehold + "-20261218-030405-pre-restore-fv1-3f2a9c01d4be.json.gz"
	name, ok := ParseName(good)
	if !ok {
		t.Fatalf("ParseName(%q) refused a well-formed name", good)
	}
	want := Name{
		HouseholdID: uuid.MustParse(aHousehold), TakenAt: time.Date(2026, 12, 18, 3, 4, 5, 0, time.UTC),
		Kind: KindPreRestore, FormatVersion: 1, Hash12: "3f2a9c01d4be",
	}
	if name != want {
		t.Errorf("ParseName = %+v, want %+v", name, want)
	}
	if name.String() != good {
		t.Errorf("String = %q, want the name back: %q", name.String(), good)
	}

	for label, bad := range map[string]string{
		"empty":               "",
		"a path":              "./" + good,
		"a traversal":         "../" + good,
		"a suffix":            good + ".bak",
		"upper-case hex":      strings.ToUpper(good),
		"a short hash":        strings.Replace(good, "3f2a9c01d4be", "3f2a9c01d4b", 1),
		"a long hash":         strings.Replace(good, "3f2a9c01d4be", "3f2a9c01d4bee", 1),
		"an unknown kind":     strings.Replace(good, "pre-restore", "nightly", 1),
		"the API's kind":      strings.Replace(good, "pre-restore", "pre_restore", 1),
		"no version":          strings.Replace(good, "-fv1-", "-", 1),
		"a version of 0":      strings.Replace(good, "-fv1-", "-fv0-", 1),
		"five version digits": strings.Replace(good, "-fv1-", "-fv12345-", 1),
		// It parses as version 1 but is not the name the app writes, so the
		// store could list it and never open or remove it (#322 review, M1).
		"a leading-zero version": strings.Replace(good, "-fv1-", "-fv01-", 1),
		"not a date":             strings.Replace(good, "20261218", "20261318", 1),
		"not a time":             strings.Replace(good, "030405", "250405", 1),
		"a short id":             strings.Replace(good, aHousehold, aHousehold[:35], 1),
		"a trailing newline":     good + "\n",
		"a different extension":  strings.Replace(good, ".json.gz", ".json", 1),
	} {
		if n, ok := ParseName(bad); ok {
			t.Errorf("ParseName accepted %s (%q) as %+v", label, bad, n)
		}
	}
}

func TestQuotas(t *testing.T) {
	for kind, want := range map[Kind]int{KindScheduled: 7, KindManual: 3, KindPreRestore: 3, "other": 0} {
		if got := kind.Quota(); got != want {
			t.Errorf("%s keeps %d, want %d", kind, got, want)
		}
	}
}

func TestWriteFileAtomicNeverOverwritesAndLeavesNothingHalfWritten(t *testing.T) {
	dir := t.TempDir()
	name := "afloat-" + aHousehold + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"
	write := func(content string) func(io.Writer) error {
		return func(w io.Writer) error { _, err := io.WriteString(w, content); return err }
	}

	if err := WriteFileAtomic(dir, name, write("first")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(dir, name, write("second")); !errors.Is(err, ErrExists) {
		t.Fatalf("a second write of the same name = %v, want ErrExists", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != "first" {
		t.Fatalf("the file holds %q (%v), want the first write untouched", got, err)
	}

	// A fill that fails leaves no file, and no temporary one.
	boom := errors.New("boom")
	if err := WriteFileAtomic(dir, "afloat-x", func(io.Writer) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("a failing fill = %v, want its own error", err)
	}
	if err := WriteFileAtomic(dir, name+"2", func(w io.Writer) error { _, _ = io.WriteString(w, "half"); return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	des, _ := os.ReadDir(dir)
	if len(des) != 1 || des[0].Name() != name {
		var names []string
		for _, de := range des {
			names = append(names, de.Name())
		}
		t.Fatalf("directory = %v, want only the first Backup", names)
	}

	// While it is being written, the file is a temporary one that nothing lists.
	store := NewStore(dir)
	var during []Entry
	hid := uuid.MustParse(aHousehold)
	other := "afloat-" + aHousehold + "-20261219-030405-manual-fv1-aaaaaaaaaaaa.json.gz"
	err = WriteFileAtomic(dir, other, func(w io.Writer) error {
		_, _ = io.WriteString(w, "in progress")
		var lerr error
		during, lerr = store.List(hid)
		return lerr
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 {
		t.Errorf("a half-written file was listed: %d entries while writing, want the 1 finished Backup", len(during))
	}
}

func TestSweepTempRemovesOnlyTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{TempPrefix + "a", TempPrefix + "b", "keep", "afloat-boot-version"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	NewStore(dir).SweepTemp()
	des, _ := os.ReadDir(dir)
	if len(des) != 2 {
		t.Fatalf("%d files left, want keep and the marker", len(des))
	}
}

func TestCheckWritableDirNamesTheDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := CheckWritableDir(dir); err != nil {
		t.Fatalf("a writable directory = %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the check left %d files behind", len(entries))
	}
	missing := filepath.Join(dir, "nope")
	if err := CheckWritableDir(missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("a missing directory = %v, want an error that names it", err)
	}
	file := filepath.Join(dir, "file")
	_ = os.WriteFile(file, nil, 0o600)
	if err := CheckWritableDir(file); err == nil || !strings.Contains(err.Error(), file) {
		t.Errorf("a file = %v, want an error that names it", err)
	}
	if os.Geteuid() != 0 {
		ro := filepath.Join(dir, "ro")
		if err := os.Mkdir(ro, 0o500); err != nil {
			t.Fatal(err)
		}
		if err := CheckWritableDir(ro); err == nil || !strings.Contains(err.Error(), ro) || !strings.Contains(err.Error(), "not writable") {
			t.Errorf("an unwritable directory = %v, want a refusal that names it", err)
		}
	}
}

// A symlink under a Backup's name is not one: listing never follows it.
func TestASymlinkUnderABackupsNameIsNotListed(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "afloat-" + aHousehold + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"
	if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	entries, err := NewStore(dir).List(uuid.MustParse(aHousehold))
	if err != nil || len(entries) != 0 {
		t.Fatalf("List = %v, %v; a symlink is not a Backup", entries, err)
	}
}
