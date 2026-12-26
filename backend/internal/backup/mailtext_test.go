package backup

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

var takenAt = time.Date(2026, 12, 19, 3, 4, 5, 0, time.UTC)

func TestEveryMailStringIsWrittenInBothLanguages(t *testing.T) {
	if len(mailCatalogs) != 2 {
		t.Fatalf("catalogs = %d, want en-GB and id-ID", len(mailCatalogs))
	}
	for _, locale := range []string{"en-GB", "id-ID"} {
		v := reflect.ValueOf(mailCatalogs[locale])
		for i := range v.NumField() {
			if v.Field(i).Kind() != reflect.String {
				continue
			}
			s := v.Field(i).String()
			if s == "" {
				t.Errorf("%s: %s is empty", locale, v.Type().Field(i).Name)
			}
			if strings.ContainsRune(s, '—') {
				t.Errorf("%s: an em dash in %q", locale, s)
			}
			if strings.Count(s, "%s") != strings.Count(reflect.ValueOf(mailCatalogs["en-GB"]).Field(i).String(), "%s") {
				t.Errorf("%s: %s takes another number of values than en-GB", locale, v.Type().Field(i).Name)
			}
		}
	}
}

func TestAMailIsWrittenInTheRecipientsLanguageAndTimeZone(t *testing.T) {
	for _, c := range []struct {
		locale, zone, subject, inBody string
	}{
		{"en-GB", "Asia/Jakarta", "Your Afloat Backup, 19 December 2026 at 10:04 WIB", "Restore from a file"},
		{"id-ID", "Asia/Jakarta", "Cadangan Afloat Anda, 19 Desember 2026 pukul 10.04 WIB", "Pulihkan dari berkas"},
		{"fr-FR", "Europe/London", "Your Afloat Backup, 19 December 2026 at 03:04 GMT", "Restore from a file"},
		{"en-GB", "Not/AZone", "Your Afloat Backup, 19 December 2026 at 03:04 UTC", "age -d"},
	} {
		msg, err := backupMail(c.locale, c.zone, takenAt, true, 1234, false)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Subject != c.subject {
			t.Errorf("%s %s: subject = %q, want %q", c.locale, c.zone, msg.Subject, c.subject)
		}
		if !strings.Contains(msg.Text, c.inBody) || !strings.Contains(msg.Text, "age -d") {
			t.Errorf("%s: text = %q", c.locale, msg.Text)
		}
		for _, bad := range []string{"%!", "http", "<a "} {
			if strings.Contains(msg.Text+msg.HTML+msg.Subject, bad) {
				t.Errorf("%s: %q is in the mail", c.locale, bad)
			}
		}
		if msg.To != "" || msg.Attachments != nil {
			t.Error("the text of a mail names no recipient and no file")
		}
	}
}

func TestATooLargeMailGivesTheSizeAndWhereElseToGetIt(t *testing.T) {
	// 21 MiB and a byte rounds up, so the size never reads as within a 21 MB limit.
	size := int64(21*1048576 + 1)
	for locale, want := range map[string][]string{
		"en-GB": {"21.1 MB", "too large to attach", "Download", "Off-site storage"},
		"id-ID": {"21,1 MB", "terlalu besar untuk dilampirkan", "Unduh", "Cadangan di luar server"},
	} {
		msg, err := backupMail(locale, "Asia/Jakarta", takenAt, false, size, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(msg.Text, w) {
				t.Errorf("%s: text lacks %q: %q", locale, w, msg.Text)
			}
		}
		if strings.Contains(msg.Text, "age -d") {
			t.Errorf("%s: it says how to open a file it does not carry", locale)
		}
	}
}

func TestTheFooterSaysWhyTheMailCame(t *testing.T) {
	scheduled, err := backupMail("en-GB", "UTC", takenAt, true, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	asked, err := backupMail("en-GB", "UTC", takenAt, true, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scheduled.Text, "Settings, under Mail") || strings.Contains(asked.Text, "Settings, under Mail") || !strings.Contains(asked.Text, "You asked for this") {
		t.Errorf("scheduled = %q\nasked = %q", scheduled.Text, asked.Text)
	}
}
