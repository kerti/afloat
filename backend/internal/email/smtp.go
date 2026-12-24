package email

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// defaultSendTimeout bounds a Send whose context carries no deadline of its
// own. Without it a hung relay (a dead peer, one that accepts the connection
// and never answers) would block the caller for ever, since neither the dial
// nor the smtp.Client calls time out on their own.
const defaultSendTimeout = 30 * time.Second

// SMTPConfig configures an SMTPMailer. In development it points at Mailpit (no
// auth, no TLS); in production at the operator's relay.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string // empty: no AUTH is attempted
	Password string
	From     string // a bare address or the display-name form
}

// String, GoString and LogValue print the config with the password redacted,
// so a %v, %+v, %#v or slog attribute of it never carries the secret.
func (c SMTPConfig) String() string {
	return fmt.Sprintf("{Host:%s Port:%d Username:%s Password:%s From:%s}", c.Host, c.Port, c.Username, redacted(c.Password), c.From)
}

func (c SMTPConfig) GoString() string { return "email.SMTPConfig" + c.String() }

func (c SMTPConfig) LogValue() slog.Value { return slog.StringValue(c.String()) }

func redacted(secret string) string {
	if secret == "" {
		return ""
	}
	return "[redacted]"
}

type SMTPMailer struct {
	cfg SMTPConfig
	// envelope is the bare address used as the reverse-path (MAIL FROM). A
	// display-name From keeps that form in the From: header but must be reduced
	// to the bare address here, or the relay answers 501 (Balances #192).
	envelope string
	timeout  time.Duration
	// dial is net.Dialer's DialContext; a test replaces it to stand in for a
	// relay whose address never answers the TCP handshake.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	// rootCAs is nil in production, so STARTTLS verifies against the system
	// roots; a test sets it to trust its own certificate.
	rootCAs *x509.CertPool
}

// String, GoString and LogValue print the mailer by its config, redacted: fmt
// does not call String on an unexported field, so without these a %v of the
// mailer would print the password.
func (m *SMTPMailer) String() string { return "SMTPMailer" + m.cfg.String() }

func (m *SMTPMailer) GoString() string { return "&email." + m.String() }

func (m *SMTPMailer) LogValue() slog.Value { return slog.StringValue(m.String()) }

// NewSMTPMailer refuses a configuration that cannot send: a missing host or
// port, or a From that is not one address. `serve` has judged the same already
// (config.ParseMail); this is the mailer's own guard.
func NewSMTPMailer(cfg SMTPConfig) (*SMTPMailer, error) {
	if cfg.Host == "" {
		return nil, errors.New("smtp: host is required")
	}
	if cfg.Port == 0 {
		return nil, errors.New("smtp: port is required")
	}
	// A From carrying a line break is a header injection. The values come from
	// the operator, so refuse rather than guess; the one rescue is the trailing
	// newline a secret file leaves.
	cfg.From = strings.TrimSpace(cfg.From)
	if cfg.From == "" || hasLineBreak(cfg.From) {
		return nil, errors.New("smtp: from address is required, on one line")
	}
	addr, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, errors.New("smtp: from address is not an email address")
	}
	var d net.Dialer
	return &SMTPMailer{cfg: cfg, envelope: addr.Address, timeout: defaultSendTimeout, dial: d.DialContext}, nil
}

// Send is smtp.SendMail's sequence (dial, EHLO, opportunistic STARTTLS, AUTH,
// MAIL, RCPT, DATA) on the lower-level Client, so the connection is dialled with
// ctx and bounded by a deadline: smtp.SendMail takes no context and never times
// out. Every failure is a *SendError, so a caller logs its code and nothing
// else.
func (m *SMTPMailer) Send(ctx context.Context, msg Message) error {
	rcpt, err := validate(msg)
	if err != nil {
		return err
	}
	body, err := buildMultipartMessage(m.cfg.From, rcpt, msg)
	if err != nil {
		return &SendError{CodeInvalidMessage}
	}

	// The deadline is set before the dial so that it bounds the dial too: a relay
	// whose SYN goes unanswered would otherwise hold the caller for the OS's
	// connect timeout before the 30 s even began.
	deadline := time.Now().Add(m.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	dialCtx, cancelDial := context.WithDeadline(ctx, deadline)
	conn, err := m.dial(dialCtx, "tcp", net.JoinHostPort(m.cfg.Host, fmt.Sprint(m.cfg.Port)))
	cancelDial()
	if err != nil {
		return failed(ctx, CodeDial, err)
	}

	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return failed(ctx, CodeDial, err)
	}

	// The deadline bounds the worst case; a context cancelled sooner (the request
	// that asked for this send hung up) aborts the connection at once.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return failed(ctx, CodeGreeting, err)
	}
	defer client.Close() //nolint:errcheck // best-effort cleanup; the outcome is already decided

	// Opportunistic: used when offered, and verified. A relay that offers it and
	// then fails the handshake is an error, never a silent downgrade to clear
	// text, which would send the password across the network.
	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsCfg := &tls.Config{ServerName: m.cfg.Host, RootCAs: m.rootCAs, MinVersion: tls.VersionTLS12}
		if err := client.StartTLS(tlsCfg); err != nil {
			return failed(ctx, CodeStartTLS, err)
		}
	}

	if m.cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return failed(ctx, CodeAuthUnsupported, nil)
		}
		// net/smtp's PlainAuth refuses to send the password over an unencrypted
		// connection to anything but localhost.
		auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return failed(ctx, CodeAuth, err)
		}
	}

	if err := client.Mail(m.envelope); err != nil {
		return failed(ctx, CodeMailFrom, err)
	}
	if err := client.Rcpt(rcpt.Address); err != nil {
		return failed(ctx, CodeRcpt, err)
	}
	w, err := client.Data()
	if err != nil {
		return failed(ctx, CodeData, err)
	}
	if _, err := w.Write(body); err != nil {
		_ = w.Close()
		return failed(ctx, CodeData, err)
	}
	if err := w.Close(); err != nil {
		return failed(ctx, CodeData, err)
	}

	// The relay has accepted the message. A QUIT that then fails says nothing
	// about delivery, and reporting it as a failure would be a lie.
	_ = client.Quit()
	return nil
}

// failed is the SendError for code, unless the context ended or the deadline
// passed, which is the more useful thing to say whatever step it interrupted.
func failed(ctx context.Context, code Code, cause error) error {
	var netErr net.Error
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		code = CodeCanceled
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(cause, context.DeadlineExceeded),
		errors.As(cause, &netErr) && netErr.Timeout():
		code = CodeTimeout
	}
	return &SendError{Code: code}
}

// validate refuses a message that is not one mail to one address, and returns
// the recipient for RCPT TO and the To: header. The address must be plain ASCII
// with no quoting, space or angle bracket: net/smtp checks RCPT TO for line
// breaks only, and a quoted local part such as "a> NOTIFY=NEVER"@host would put
// words of the caller's choosing into the command. A line break in To or Subject is a header
// injection (ADR 0009): nothing a Member typed reaches a header, and this is
// the check that holds when something one day does.
func validate(msg Message) (*mail.Address, error) {
	if msg.To == "" || msg.Subject == "" || hasLineBreak(msg.To) || hasLineBreak(msg.Subject) {
		return nil, &SendError{CodeInvalidMessage}
	}
	if msg.HTML == "" && msg.Text == "" {
		return nil, &SendError{CodeInvalidMessage}
	}
	addr, err := mail.ParseAddress(msg.To)
	if err != nil {
		return nil, &SendError{CodeInvalidMessage}
	}
	for _, r := range addr.Address {
		if r > 0x7E || r <= ' ' || strings.ContainsRune(`"<>()[]\,;:`, r) {
			return nil, &SendError{CodeInvalidMessage}
		}
	}
	return addr, nil
}

func buildMultipartMessage(from string, to *mail.Address, msg Message) ([]byte, error) {
	boundary, err := randomBoundary()
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	headers := []string{
		"From: " + from,
		"To: " + toHeader(to),
		// Q-encoded when it is not ASCII, unchanged when it is.
		"Subject: " + mime.QEncoding.Encode("utf-8", msg.Subject),
		"MIME-Version: 1.0",
		`Content-Type: multipart/alternative; boundary="` + boundary + `"`,
	}
	for _, h := range headers {
		buf.WriteString(h)
		buf.WriteString("\r\n")
	}
	buf.WriteString("\r\n")

	// Plain first and HTML last: the last alternative a client can show is the
	// one it prefers.
	if msg.Text != "" {
		writePart(&buf, boundary, "text/plain; charset=utf-8", msg.Text)
	}
	if msg.HTML != "" {
		writePart(&buf, boundary, "text/html; charset=utf-8", msg.HTML)
	}
	buf.WriteString("--")
	buf.WriteString(boundary)
	buf.WriteString("--\r\n")
	return buf.Bytes(), nil
}

// toHeader is the bare address, or with a display name the form String gives,
// which Q-encodes a name that is not ASCII.
func toHeader(to *mail.Address) string {
	if to.Name == "" {
		return to.Address
	}
	return to.String()
}

func writePart(buf *bytes.Buffer, boundary, contentType, body string) {
	buf.WriteString("--")
	buf.WriteString(boundary)
	buf.WriteString("\r\n")
	buf.WriteString("Content-Type: ")
	buf.WriteString(contentType)
	buf.WriteString("\r\n\r\n")
	// Normalised first, so a body that already has CRLF does not gain a second CR.
	// A lone CR becomes a line break too: textproto's dot writer stuffs a dot only
	// after LF, so "\r.\r" would reach the relay unstuffed, and a relay that takes
	// <CR>.<CR><LF> as the end of DATA would end the message there (SMTP
	// smuggling).
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	buf.WriteString(body)
	buf.WriteString("\r\n")
}

func hasLineBreak(s string) bool { return strings.ContainsAny(s, "\r\n") }

func randomBoundary() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "afloat-" + base64.RawURLEncoding.EncodeToString(b), nil
}
