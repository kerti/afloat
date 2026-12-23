package backup

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var testName = Name{
	HouseholdID: uuid.MustParse("0192f0a0-0000-7000-8000-000000000001"),
	TakenAt:     time.Date(2026, 12, 18, 3, 4, 5, 0, time.UTC),
	Kind:        KindManual, FormatVersion: 1, Hash12: "3f2a9c01d4be",
}

func TestAnObjectIsNamedForItsBackupAndItsKeyGeneration(t *testing.T) {
	want := "afloat-0192f0a0-0000-7000-8000-000000000001-20261218-030405-manual-fv1-3f2a9c01d4be.k3.json.gz.age"
	if got := ObjectKey(testName, 3); got != want {
		t.Fatalf("ObjectKey = %q, want %q", got, want)
	}
	name, gen, ok := ParseObjectKey(want)
	if !ok || name != testName || gen != 3 {
		t.Errorf("ParseObjectKey = %+v, %d, %v; want the Backup's name and generation 3", name, gen, ok)
	}
	if got := ObjectPrefix(testName.HouseholdID); !strings.HasPrefix(want, got) {
		t.Errorf("prefix %q is not a prefix of %q", got, want)
	}
}

// What is in a destination that is not an object this app wrote is ignored
// everywhere: the key-generation listing and the catch-up read nothing from it.
func TestKeysThatAreNotObjectsTheAppWroteAreIgnored(t *testing.T) {
	good := ObjectKey(testName, 1)
	pre := testName
	pre.Kind = KindPreRestore
	for name, key := range map[string]string{
		"the connection test's probe": "afloat-0192f0a0-0000-7000-8000-000000000001-connection-test.age",
		"a plain Backup":              testName.String(),
		"no generation":               strings.Replace(good, ".k1", "", 1),
		"generation 0":                strings.Replace(good, ".k1", ".k0", 1),
		"a leading zero":              strings.Replace(good, ".k1", ".k01", 1),
		"a signed generation":         strings.Replace(good, ".k1", ".k-1", 1),
		"a huge generation":           strings.Replace(good, ".k1", ".k99999999999", 1),
		"a pre-restore Backup":        ObjectKey(pre, 1),
		"a foreign file":              "notes.txt",
		"a path":                      "dir/" + good,
		"another suffix":              strings.TrimSuffix(good, ".age"),
		"upper-case id":               strings.Replace(good, "0192f0a0", "0192F0A0", 1),
		"a Backup name that does not render back": strings.Replace(good, "-fv1-", "-fv01-", 1),
	} {
		if _, _, ok := ParseObjectKey(key); ok {
			t.Errorf("%s: %q parsed as an object", name, key)
		}
	}
}
