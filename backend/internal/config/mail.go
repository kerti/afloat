package config

import (
	"fmt"
	"log/slog"
	"math"
	"net/mail"
	"strconv"
	"strings"
	"time"
)

// Mail is the mail settings, judged (ADR 0009). The zero value is mail off.
type Mail struct {
	// Enabled is whether the operator set an SMTP host. Host, Port and From are
	// the values of a mail that is on, and empty or zero when it is off.
	Enabled  bool
	Host     string
	Port     int
	Username string
	// Password is the SMTP secret. It is here to be handed to the mailer and
	// goes nowhere else: no log, no error, no response.
	Password string
	// From is a bare address or a display-name form, as net/mail parses it.
	From string
	// MaxAttachmentBytes is AFLOAT_MAIL_MAX_ATTACHMENT_MB in bytes.
	MaxAttachmentBytes int64
	// SendNowGap is the least time since a Member's last mail, a scheduled one
	// included, before Send a Backup now mails them again. Zero is no limit: any
	// Member who has the password may send as often as they ask.
	SendNowGap time.Duration
}

// String, GoString and LogValue print the settings with the password
// redacted, so a %v, %+v, %#v or slog attribute of them never carries it.
func (m Mail) String() string {
	pw := ""
	if m.Password != "" {
		pw = "[redacted]"
	}
	return fmt.Sprintf("{Enabled:%t Host:%s Port:%d Username:%s Password:%s From:%s MaxAttachmentBytes:%d SendNowGap:%s}",
		m.Enabled, m.Host, m.Port, m.Username, pw, m.From, m.MaxAttachmentBytes, m.SendNowGap)
}

func (m Mail) GoString() string { return "config.Mail" + m.String() }

func (m Mail) LogValue() slog.Value { return slog.StringValue(m.String()) }

// MailEnabled is whether mail is on: the SMTP host is set. It is the one answer
// GET /me gives the client, and it reads the host alone so that it never needs
// the port or the sender to be judged first (ParseMail refuses `serve` without
// them, so on a running server the two agree).
func (c Config) MailEnabled() bool { return strings.TrimSpace(c.SMTPHost) != "" }

// ParseMail judges the mail settings. Anything it refuses refuses `serve`'s
// boot, and only that (ADR 0009, as AFLOAT_BACKUP_DIR does, ADR 0007 O8): `Load`
// accepts every value, so `healthcheck`, `reset-password` and `restore` never
// refuse on one. With the host unset the port and sender are not read, but the
// two limits still are: a bad one is a typo to be told about, not a setting to
// ignore until mail is turned on. No error carries a value of the password.
func (c Config) ParseMail() (Mail, error) {
	m := Mail{}
	var err error
	if m.SendNowGap, err = c.parseSendNowGap(); err != nil {
		return Mail{}, err
	}
	if m.MaxAttachmentBytes, err = c.parseMaxAttachment(); err != nil {
		return Mail{}, err
	}
	host := strings.TrimSpace(c.SMTPHost)
	if host == "" {
		return m, nil
	}

	port, err := parseDigits(c.SMTPPort)
	if err != nil || port < 1 || port > 65535 {
		return Mail{}, fmt.Errorf("AFLOAT_SMTP_PORT %q: with AFLOAT_SMTP_HOST set, want a whole number from 1 to 65535", c.SMTPPort)
	}

	// A trailing newline from a secret file is the common real case, and is
	// rescued; one inside the value would put a header of the sender's choosing
	// into every mail, and is refused.
	from := strings.TrimSpace(c.EmailFromAddress)
	if from == "" || strings.ContainsAny(from, "\r\n") {
		return Mail{}, fmt.Errorf("AFLOAT_EMAIL_FROM_ADDRESS: with AFLOAT_SMTP_HOST set, want one email address")
	}
	if _, err := mail.ParseAddress(from); err != nil {
		return Mail{}, fmt.Errorf("AFLOAT_EMAIL_FROM_ADDRESS: with AFLOAT_SMTP_HOST set, want one email address")
	}

	m.Enabled = true
	m.Host = host
	m.Port = int(port)
	m.Username = c.SMTPUsername
	m.Password = c.SMTPPassword
	m.From = from
	return m, nil
}

func (c Config) parseSendNowGap() (time.Duration, error) {
	if c.MailSendNowGapMinutes == "" {
		return 10 * time.Minute, nil
	}
	n, err := parseDigits(c.MailSendNowGapMinutes)
	if err != nil || n > int64(math.MaxInt64/time.Minute) {
		return 0, fmt.Errorf("AFLOAT_MAIL_SEND_NOW_GAP_MINUTES %q: want a whole number of minutes, 0 for no limit", c.MailSendNowGapMinutes)
	}
	return time.Duration(n) * time.Minute, nil
}

func (c Config) parseMaxAttachment() (int64, error) {
	const mb = 1048576
	if c.MailMaxAttachmentMB == "" {
		return 20 * mb, nil
	}
	n, err := parseDigits(c.MailMaxAttachmentMB)
	if err != nil || n < 1 || n > math.MaxInt64/mb {
		return 0, fmt.Errorf("AFLOAT_MAIL_MAX_ATTACHMENT_MB %q: want a whole number of megabytes, at least 1", c.MailMaxAttachmentMB)
	}
	return n * mb, nil
}

// parseDigits reads ASCII digits and nothing else, so "+5", "-0", " 5" and
// "1e1" are refused the way ParseScheduleMinute refuses them. A value too
// large for an int64 is an error too.
func parseDigits(s string) (int64, error) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, fmt.Errorf("not a whole number")
	}
	return strconv.ParseInt(s, 10, 64)
}
