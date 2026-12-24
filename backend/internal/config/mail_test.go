package config

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// The password a test sets, an obvious fake: it must never come back in an error.
const fakePassword = "not-a-real-password"

func mailEnv(extra map[string]string) map[string]string {
	env := map[string]string{
		"AFLOAT_SMTP_HOST":          "smtp.example.test",
		"AFLOAT_SMTP_PORT":          "587",
		"AFLOAT_EMAIL_FROM_ADDRESS": "afloat@example.test",
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func parseMail(t *testing.T, env map[string]string) (Mail, error) {
	t.Helper()
	setEnv(t, env)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load refused a mail setting, which only serve may judge: %v", err)
	}
	return cfg.ParseMail()
}

// With the host unset mail is off: nothing else is read for it, and the other
// mail settings take their defaults (ADR 0009).
func TestMailIsOffWithTheHostUnset(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"unset":         nil,
		"set but empty": {"AFLOAT_SMTP_HOST": ""},
		"only spaces":   {"AFLOAT_SMTP_HOST": "   "},
		// A port or sender with no host is not an error: there is no mail to set up.
		"port and from, no host": {"AFLOAT_SMTP_PORT": "587", "AFLOAT_EMAIL_FROM_ADDRESS": "afloat@example.test"},
		"junk port, no host":     {"AFLOAT_SMTP_PORT": "abc", "AFLOAT_EMAIL_FROM_ADDRESS": "not an address"},
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, env)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.MailEnabled() {
				t.Error("MailEnabled() = true with no host")
			}
			m, err := cfg.ParseMail()
			if err != nil {
				t.Fatalf("ParseMail: %v", err)
			}
			if m.Enabled || m.Host != "" {
				t.Errorf("Mail = %+v, want off", m)
			}
			if m.SendNowGap != 10*time.Minute || m.MaxAttachmentBytes != 20*1048576 {
				t.Errorf("defaults = gap %s, max %d bytes, want 10m and 20 MiB", m.SendNowGap, m.MaxAttachmentBytes)
			}
		})
	}
}

func TestMailOnWhenTheHostPortAndFromAreSet(t *testing.T) {
	m, err := parseMail(t, mailEnv(map[string]string{
		"AFLOAT_SMTP_USERNAME": "alice", "AFLOAT_SMTP_PASSWORD": fakePassword,
		"AFLOAT_EMAIL_FROM_ADDRESS": "Afloat <afloat@example.test>",
	}))
	if err != nil {
		t.Fatalf("ParseMail: %v", err)
	}
	if !m.Enabled || m.Host != "smtp.example.test" || m.Port != 587 || m.Username != "alice" ||
		m.Password != fakePassword || m.From != "Afloat <afloat@example.test>" {
		t.Errorf("Mail = %+v", m)
	}
}

// Once the host is set, a missing or unusable port or sender refuses `serve`'s
// boot (ADR 0009), and only serve's: Load accepted every one of these.
func TestAHostWithoutAUsablePortOrFromRefusesServe(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		name string
	}{
		"no port":           {mailEnv(map[string]string{"AFLOAT_SMTP_PORT": ""}), "AFLOAT_SMTP_PORT"},
		"port zero":         {mailEnv(map[string]string{"AFLOAT_SMTP_PORT": "0"}), "AFLOAT_SMTP_PORT"},
		"port too big":      {mailEnv(map[string]string{"AFLOAT_SMTP_PORT": "65536"}), "AFLOAT_SMTP_PORT"},
		"port word":         {mailEnv(map[string]string{"AFLOAT_SMTP_PORT": "smtp"}), "AFLOAT_SMTP_PORT"},
		"port signed":       {mailEnv(map[string]string{"AFLOAT_SMTP_PORT": "+587"}), "AFLOAT_SMTP_PORT"},
		"port with a space": {mailEnv(map[string]string{"AFLOAT_SMTP_PORT": "587 "}), "AFLOAT_SMTP_PORT"},
		"no from":           {mailEnv(map[string]string{"AFLOAT_EMAIL_FROM_ADDRESS": ""}), "AFLOAT_EMAIL_FROM_ADDRESS"},
		"from not address":  {mailEnv(map[string]string{"AFLOAT_EMAIL_FROM_ADDRESS": "afloat"}), "AFLOAT_EMAIL_FROM_ADDRESS"},
		"from with a line break": {mailEnv(map[string]string{
			"AFLOAT_EMAIL_FROM_ADDRESS": "afloat@example.test\r\nBcc: someone@example.test"}), "AFLOAT_EMAIL_FROM_ADDRESS"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.env["AFLOAT_SMTP_PASSWORD"] = fakePassword
			_, err := parseMail(t, tc.env)
			if err == nil || !strings.Contains(err.Error(), tc.name) {
				t.Fatalf("ParseMail = %v, want a refusal naming %s", err, tc.name)
			}
			if strings.Contains(err.Error(), fakePassword) {
				t.Errorf("the refusal carries the password: %v", err)
			}
		})
	}
}

// A stray trailing newline in a secret file is the common real case, and is
// not a reason to refuse (Balances' rescue).
func TestAFromWithATrailingNewlineIsTrimmed(t *testing.T) {
	m, err := parseMail(t, mailEnv(map[string]string{"AFLOAT_EMAIL_FROM_ADDRESS": "afloat@example.test\n"}))
	if err != nil || m.From != "afloat@example.test" {
		t.Errorf("ParseMail = %+v, %v, want the trimmed address", m, err)
	}
}

func TestSendNowGapParsing(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
		ok    bool
	}{
		// Unset and set-but-empty are the default, 10 minutes.
		{"", 10 * time.Minute, true},
		{"10", 10 * time.Minute, true},
		{"1", time.Minute, true},
		{"45", 45 * time.Minute, true},
		{"07", 7 * time.Minute, true},
		// 0 is no limit, and is a value, not an error.
		{"0", 0, true},
		{"-1", 0, false}, {"-0", 0, false}, {"+5", 0, false}, {"abc", 0, false}, {"1.5", 0, false},
		{" ", 0, false}, {"10 ", 0, false}, {"1e1", 0, false}, {"99999999999999999999", 0, false},
		// Overflows time.Duration once it is minutes.
		{"9223372036854775807", 0, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			// Judged whether or not mail is on: a bad value refuses serve either way.
			m, err := parseMail(t, map[string]string{"AFLOAT_MAIL_SEND_NOW_GAP_MINUTES": tc.value})
			if tc.ok && (err != nil || m.SendNowGap != tc.want) {
				t.Errorf("ParseMail gap = %s, %v, want %s", m.SendNowGap, err, tc.want)
			}
			if !tc.ok && (err == nil || !strings.Contains(err.Error(), "AFLOAT_MAIL_SEND_NOW_GAP_MINUTES")) {
				t.Errorf("ParseMail = %v, want a refusal naming AFLOAT_MAIL_SEND_NOW_GAP_MINUTES", err)
			}
		})
	}
}

func TestMaxAttachmentParsing(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
		ok    bool
	}{
		// A megabyte is 1,048,576 bytes, as the Backup's caps are counted.
		{"", 20 * 1048576, true},
		{"20", 20 * 1048576, true},
		{"1", 1048576, true},
		{"25", 25 * 1048576, true},
		{"0", 0, false}, {"-5", 0, false}, {"+5", 0, false}, {"abc", 0, false}, {"2.5", 0, false}, {" ", 0, false},
		{"9223372036854775807", 0, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			m, err := parseMail(t, map[string]string{"AFLOAT_MAIL_MAX_ATTACHMENT_MB": tc.value})
			if tc.ok && (err != nil || m.MaxAttachmentBytes != tc.want) {
				t.Errorf("ParseMail max = %d, %v, want %d", m.MaxAttachmentBytes, err, tc.want)
			}
			if !tc.ok && (err == nil || !strings.Contains(err.Error(), "AFLOAT_MAIL_MAX_ATTACHMENT_MB")) {
				t.Errorf("ParseMail = %v, want a refusal naming AFLOAT_MAIL_MAX_ATTACHMENT_MB", err)
			}
		})
	}
}

func TestMailDefaultsAreTheDocumentedOnes(t *testing.T) {
	setEnv(t, nil)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MailSendNowGapMinutes != "10" || cfg.MailMaxAttachmentMB != "20" {
		t.Errorf("defaults = %q, %q, want 10 and 20", cfg.MailSendNowGapMinutes, cfg.MailMaxAttachmentMB)
	}
}

func TestPrintingTheMailSettingsRedactsThePassword(t *testing.T) {
	const pw = "fake-password-0000"
	m := Mail{Enabled: true, Host: "relay.example.test", Port: 587, Username: "fake-user", Password: pw, From: "afloat@example.test"}
	var logged strings.Builder
	slog.New(slog.NewTextHandler(&logged, nil)).Info("mail", "settings", m)
	for _, out := range []string{fmt.Sprintf("%v|%+v|%#v|%s", m, m, m, m), logged.String()} {
		if strings.Contains(out, pw) {
			t.Errorf("the password was printed: %s", out)
		}
	}
}
