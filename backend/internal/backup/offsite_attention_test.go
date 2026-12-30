package backup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// NeedsAttention is what GET /health reports (#428): a file that is there and
// cannot be used, and nothing else.
func TestNeedsAttention(t *testing.T) {
	const good = `{"households":{"0192f0a0-0000-7000-8000-000000000001":` +
		`{"endpoint":"https://s3.fake.example.test","bucket":"afloat-backups","region":"auto","path_style":true,` +
		`"access_key":"AKIAEXAMPLE","secret_key":"example-secret","passphrase":"an example passphrase","key_generation":1}}}`
	write := func(content string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name  string
		setUp func(t *testing.T, path string)
		want  bool
	}{
		{"no settings file", func(*testing.T, string) {}, false},
		{"a good file", write(good), false},
		{"a file with no Households", write(`{"households":{}}`), false},
		{"not JSON", write(`{"households": not json`), true},
		{"an entry that fails its checks", write(`{"households":{"0192f0a0-0000-7000-8000-000000000001":{"endpoint":"https://s3.fake.example.test","key_generation":1}}}`), true},
		// A directory under the file's name opens and cannot be read, whoever runs
		// the test; a mode of 0 would not stop root.
		{"cannot be read", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setUp(t, filepath.Join(dir, offsite.SettingsFileName))
			o := NewOffsite(OffsiteDeps{Dir: dir})
			if got := o.NeedsAttention(); got != tc.want {
				t.Errorf("NeedsAttention() = %v, want %v", got, tc.want)
			}
		})
	}
}

// Probes need no sign-in, so they must not each read the file (review of #436).
func TestNeedsAttentionKeepsItsAnswerForAWhile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, offsite.SettingsFileName)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// As if the last read were long enough ago.
	age := func(o *Offsite) { o.attention.readAt = o.attention.readAt.Add(-attentionFor) }

	o := NewOffsite(OffsiteDeps{Dir: dir})
	if o.NeedsAttention() {
		t.Fatal("with no file = true, want false")
	}
	write("not json")
	if o.NeedsAttention() {
		t.Error("the file was read again at once")
	}
	age(o)
	if !o.NeedsAttention() {
		t.Error("a broken file was not seen once the answer was old")
	}
	write(`{"households":{}}`)
	if !o.NeedsAttention() {
		t.Error("the file was read again at once after the repair")
	}
	age(o)
	if o.NeedsAttention() {
		t.Error("the repair was not seen once the answer was old")
	}
}
