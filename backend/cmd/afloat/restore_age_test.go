package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/offsite"
)

// `afloat restore <file.age>` (ADR 0007, R1, ruled 23 Dec 2026; built with #328):
// the same command for an encrypted Backup, which asks for its passphrase first,
// decrypts it into a 0600 staging file in AFLOAT_BACKUP_DIR and removes that file
// whatever happens next.

const agePassphrase = "an off-site passphrase for the command"

// encrypted is the fixture's Backup, locked with pass, as a file the operator
// downloaded from the destination.
func (fx restoreFixture) encrypted(t *testing.T, pass string) string {
	t.Helper()
	plain, err := os.ReadFile(fx.path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := offsite.Encrypt(context.Background(), &out, bytes.NewReader(plain), pass); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "downloaded.json.gz.age")
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (tg *instance) configWithStaging(t *testing.T) (config.Config, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := tg.config(true)
	cfg.BackupDir = dir
	return cfg, dir
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, de := range des {
		names = append(names, de.Name())
	}
	return names
}

// The passphrase is the first line of standard input, before the Members' lines.
func TestRestoreTakesAnAgeFileWithItsPassphraseOnTheFirstLineOfStandardInput(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	cfg, staging := tg.configWithStaging(t)

	got := runRestoreCmd(t, cfg, []string{fx.encrypted(t, agePassphrase)}, agePassphrase+"\n"+bothPasswords(), nil, nil)

	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if h := householdHash(t, tg.tdb, fx.household); h != fx.hash {
		t.Errorf("the restored rows hash to %s, the Backup's to %s", h, fx.hash)
	}
	if left := entries(t, staging); len(left) != 0 {
		t.Errorf("the staging directory holds %v after a restore, want nothing", left)
	}
	if code := tg.signIn(t, aliceEmail, passAlice); code != 204 {
		t.Errorf("sign in as alice = %d, want 204: the first Member's line was alice's, not the passphrase's", code)
	}
	if want := "the passphrase on the first line of standard input, then one password per line"; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want the hint to name the passphrase line: %q", got.stderr, want)
	}
}

func TestRestoreFromATerminalAsksTheAgePassphraseOnceThenEachMemberTwice(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	cfg, staging := tg.configWithStaging(t)
	prompt, asked := scriptedPrompts(t, agePassphrase, passAlice, passAlice, passBob, passBob)

	got := runRestoreCmd(t, cfg, []string{fx.encrypted(t, agePassphrase)}, "", prompt, nil)

	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if len(*asked) != 5 || !strings.Contains((*asked)[0], "assphrase") {
		t.Errorf("asked %q, want the passphrase once, first, then alice twice and bob twice", *asked)
	}
	if h := householdHash(t, tg.tdb, fx.household); h != fx.hash {
		t.Errorf("rows hash to %s, want %s", h, fx.hash)
	}
	if left := entries(t, staging); len(left) != 0 {
		t.Errorf("the staging directory holds %v", left)
	}
}

// A plain file asks for no passphrase, and standard input is the Members' alone.
func TestRestoreOfAPlainFileReadsNoPassphraseLine(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	cfg, _ := tg.configWithStaging(t)

	got := runRestoreCmd(t, cfg, []string{fx.path}, bothPasswords(), nil, nil)
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if strings.Contains(got.stderr, "passphrase") {
		t.Errorf("stderr = %q: a plain file's hint names no passphrase", got.stderr)
	}
}

// Every way an encrypted file is refused: nothing is written, the staging file is
// gone, and the words are the operator's, not the passphrase's.
func TestAnAgeFileThatIsRefusedWritesNothingAndLeavesNoStagingFile(t *testing.T) {
	fx := newRestoreFixture(t)
	good := fx.encrypted(t, agePassphrase)
	goodBytes, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	write := func(b []byte) string {
		path := filepath.Join(t.TempDir(), "x.age")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	flipped := bytes.Clone(goodBytes)
	flipped[len(flipped)-30] ^= 1
	wf18, err := os.ReadFile(filepath.Join("..", "..", "internal", "offsite", "testdata", "cli-default-wf18.age"))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		file  string
		stdin string
		want  string
	}{
		{"a wrong passphrase", good, "not the passphrase at all\n" + bothPasswords(), "passphrase does not open"},
		{"no passphrase line", good, "", "no passphrase line"},
		{"an empty passphrase line", good, "\n" + bothPasswords(), "no passphrase line"},
		{"a truncated file", write(goodBytes[:len(goodBytes)-40]), agePassphrase + "\n" + bothPasswords(), "damaged or incomplete"},
		{"a flipped byte", write(flipped), agePassphrase + "\n" + bothPasswords(), "damaged or incomplete"},
		{"work factor 18", write(wf18), agePassphrase + "\n" + bothPasswords(), "age -d"},
		{"fewer Members' lines than Members", good, agePassphrase + "\n" + passAlice + "\n", "fewer password lines"},
		{"a passphrase line that goes on for ever", good, strings.Repeat("x", 9000) + "\n", "longer than a passphrase"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := newTarget(t, true)
			cfg, staging := tg.configWithStaging(t)
			before := tg.snapshot(t)
			sum := fileSum(t, tg.tdb.Path)

			got := runRestoreCmd(t, cfg, []string{tc.file}, tc.stdin, nil, nil)

			if got.code != 1 {
				t.Fatalf("exit %d, stderr %q; want 1", got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.want) {
				t.Errorf("stderr = %q, want it to say %q", got.stderr, tc.want)
			}
			if !strings.Contains(got.stderr, "Nothing was written") {
				t.Errorf("stderr = %q, want it to say nothing was written", got.stderr)
			}
			if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
				t.Error("the database changed")
			}
			if left := entries(t, staging); len(left) != 0 {
				t.Errorf("the staging directory holds %v after a refusal, want nothing", left)
			}
		})
	}
}

// An encrypted file is decrypted into AFLOAT_BACKUP_DIR, so a directory that is
// not there is refused before the passphrase is asked for.
func TestAnAgeFileNeedsAWritableBackupDirectoryAndSaysSo(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	cfg := tg.config(true)
	cfg.BackupDir = filepath.Join(t.TempDir(), "not-there")
	prompt, asked := scriptedPrompts(t)

	got := runRestoreCmd(t, cfg, []string{fx.encrypted(t, agePassphrase)}, "", prompt, nil)

	if got.code != 1 || !strings.Contains(got.stderr, "AFLOAT_BACKUP_DIR") || !strings.Contains(got.stderr, "not-there") {
		t.Errorf("exit %d, stderr %q; want a refusal that names AFLOAT_BACKUP_DIR and the directory", got.code, got.stderr)
	}
	if len(*asked) != 0 {
		t.Errorf("asked %q before it knew it could decrypt anywhere", *asked)
	}
}

// The file's first bytes tell, not its name: an encrypted file called .json.gz is
// decrypted, and a plain one called .age is not.
func TestAnEncryptedFileIsToldByItsBytesAndNotItsName(t *testing.T) {
	fx := newRestoreFixture(t)
	enc := fx.encrypted(t, agePassphrase)
	renamed := filepath.Join(filepath.Dir(enc), "backup.json.gz")
	if err := os.Rename(enc, renamed); err != nil {
		t.Fatal(err)
	}
	tg := newTarget(t, false)
	cfg, _ := tg.configWithStaging(t)
	if got := runRestoreCmd(t, cfg, []string{renamed}, agePassphrase+"\n"+bothPasswords(), nil, nil); got.code != 0 {
		t.Fatalf("an encrypted file named .json.gz: exit %d, stderr %q", got.code, got.stderr)
	}

	plainAsAge := filepath.Join(t.TempDir(), "backup.age")
	raw, err := os.ReadFile(fx.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plainAsAge, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	tg2 := newTarget(t, false)
	cfg2, _ := tg2.configWithStaging(t)
	if got := runRestoreCmd(t, cfg2, []string{plainAsAge}, bothPasswords(), nil, nil); got.code != 0 {
		t.Fatalf("a plain file named .age: exit %d, stderr %q", got.code, got.stderr)
	}
}

// The command refuses an empty passphrase line itself, so the decryption never
// asks for one; were it to, the operator still reads words and not a wrapped
// internal error.
func TestAPassphraseTheDecryptionFindsWantingIsSaidAsAWrongOneIs(t *testing.T) {
	want := describeDecryptRefusal(backup.ErrWrongPassphrase).Error()
	if got := describeDecryptRefusal(backup.ErrPassphraseRequired).Error(); got != want {
		t.Errorf("describeDecryptRefusal = %q, want %q", got, want)
	}
}

func TestTheAgePassphraseLineIsReadAsTypedAndNothingMoreOrLess(t *testing.T) {
	type tc struct {
		in      string
		want    string
		wantErr error
	}
	for name, c := range map[string]tc{
		"a line":                {"a b  c\nrest", "a b  c", nil},
		"carriage return":       {"abc\r\nrest", "abc", nil},
		"surrounding spaces":    {" abc \n", " abc ", nil},
		"no line ending at EOF": {"abc", "abc", nil},
		"empty":                 {"\nabc", "", errNoPassphrase},
		"nothing":               {"", "", errNoPassphrase},
		"too long":              {strings.Repeat("a", maxPasswordLineBytes+10), "", errPassphraseTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := askPassphrase(restoreEnv{stdin: strings.NewReader(c.in)})
			if !errors.Is(err, c.wantErr) || got != c.want {
				t.Errorf("askPassphrase = %q, %v; want %q, %v", got, err, c.want, c.wantErr)
			}
		})
	}
}
