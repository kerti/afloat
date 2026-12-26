package email

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func testMailer(t *testing.T, s *fakeServer, tweak func(*SMTPConfig)) *SMTPMailer {
	t.Helper()
	cfg := SMTPConfig{Host: s.host, Port: s.port, From: fakeFrom}
	if tweak != nil {
		tweak(&cfg)
	}
	m, err := NewSMTPMailer(cfg)
	if err != nil {
		t.Fatalf("NewSMTPMailer: %v", err)
	}
	return m
}

var hello = Message{To: fakeTo, Subject: "Hello", HTML: "<p>hello <b>there</b></p>", Text: "hello there"}

func TestSendDeliversAMultipartMessage(t *testing.T) {
	s := newFakeServer(t, nil)
	m := testMailer(t, s, func(c *SMTPConfig) { c.From = "Afloat <" + fakeFrom + ">" })

	if err := m.Send(context.Background(), hello); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// The envelope is the bare address even when the header has a display name.
	if !s.sawCommand("MAIL FROM:<" + fakeFrom + ">") {
		t.Errorf("commands = %v, want MAIL FROM the bare address", s.commands)
	}
	if !s.sawCommand("RCPT TO:<" + fakeTo + ">") {
		t.Errorf("commands = %v, want RCPT TO the recipient", s.commands)
	}

	data, _ := s.received()
	msg, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatalf("the DATA is not a message: %v", err)
	}
	if got := msg.Header.Get("From"); got != "Afloat <"+fakeFrom+">" {
		t.Errorf("From = %q", got)
	}
	if got := msg.Header.Get("To"); got != fakeTo {
		t.Errorf("To = %q", got)
	}
	if got := msg.Header.Get("Subject"); got != "Hello" {
		t.Errorf("Subject = %q", got)
	}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q, %v, want multipart/alternative", msg.Header.Get("Content-Type"), err)
	}
	var parts [][2]string // content type, body
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(p)
		parts = append(parts, [2]string{p.Header.Get("Content-Type"), strings.TrimSpace(string(body))})
	}
	// The plain part first, the HTML part last: the last one a client can show wins.
	want := [][2]string{
		{"text/plain; charset=utf-8", "hello there"},
		{"text/html; charset=utf-8", "<p>hello <b>there</b></p>"},
	}
	if len(parts) != 2 || parts[0] != want[0] || parts[1] != want[1] {
		t.Errorf("parts = %q, want %q", parts, want)
	}
}

func TestSendNeedsAtLeastOnePart(t *testing.T) {
	s := newFakeServer(t, nil)
	m := testMailer(t, s, nil)
	err := m.Send(context.Background(), Message{To: fakeTo, Subject: "x"})
	if CodeOf(err) != CodeInvalidMessage {
		t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeInvalidMessage)
	}
}

// A To or Subject with a line break would put a header of the caller's choosing
// into the message; it is refused before anything is dialled (ADR 0009).
func TestSendRefusesAHeaderValueWithALineBreak(t *testing.T) {
	for name, msg := range map[string]Message{
		"to CR":      {To: fakeTo + "\rBcc: x@example.test", Subject: "s", Text: "t"},
		"to LF":      {To: fakeTo + "\nBcc: x@example.test", Subject: "s", Text: "t"},
		"subject CR": {To: fakeTo, Subject: "s\rBcc: x@example.test", Text: "t"},
		"subject LF": {To: fakeTo, Subject: "s\nBcc: x@example.test", Text: "t"},
		"no to":      {Subject: "s", Text: "t"},
		"no subject": {To: fakeTo, Text: "t"},
		"two to":     {To: fakeTo + ", other@example.test", Subject: "s", Text: "t"},
		// net/smtp checks RCPT TO for line breaks only: a quoted local part would
		// put the caller's words into the command.
		"quoted local part":   {To: `"a> NOTIFY=NEVER"@example.test`, Subject: "s", Text: "t"},
		"space in local part": {To: `"a b"@example.test`, Subject: "s", Text: "t"},
		"non-ASCII address":   {To: "r\u00e9cipient@example.test", Subject: "s", Text: "t"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newFakeServer(t, nil)
			err := testMailer(t, s, nil).Send(context.Background(), msg)
			if CodeOf(err) != CodeInvalidMessage {
				t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeInvalidMessage)
			}
			if len(s.commands) != 0 {
				t.Errorf("a refused message reached the server: %v", s.commands)
			}
		})
	}
}

func TestNewSMTPMailerNeedsHostPortAndAUsableFrom(t *testing.T) {
	for name, cfg := range map[string]SMTPConfig{
		"no host":  {Port: 25, From: fakeFrom},
		"no port":  {Host: "h", From: fakeFrom},
		"no from":  {Host: "h", Port: 25},
		"bad from": {Host: "h", Port: 25, From: "afloat"},
		"line break in from": {Host: "h", Port: 25,
			From: fakeFrom + "\r\nBcc: x@example.test"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewSMTPMailer(cfg); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func TestAuthIsSentOnlyWhenAUsernameIsSet(t *testing.T) {
	t.Run("no username, none sent even if offered", func(t *testing.T) {
		s := newFakeServer(t, func(s *fakeServer) { s.auth = true })
		if err := testMailer(t, s, nil).Send(context.Background(), hello); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if s.sawCommand("AUTH") {
			t.Errorf("commands = %v, want no AUTH without a username", s.commands)
		}
	})
	t.Run("username, PLAIN with the credentials", func(t *testing.T) {
		s := newFakeServer(t, func(s *fakeServer) { s.auth = true })
		m := testMailer(t, s, func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword })
		if err := m.Send(context.Background(), hello); err != nil {
			t.Fatalf("Send: %v", err)
		}
		want := "AUTH PLAIN " + plainAuthPayload(fakeUser, fakePassword)
		if !s.sawCommand(want) {
			t.Errorf("commands = %v, want %q", s.commands, want)
		}
	})
	t.Run("username but the relay offers no AUTH", func(t *testing.T) {
		s := newFakeServer(t, nil)
		m := testMailer(t, s, func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword })
		err := m.Send(context.Background(), hello)
		if CodeOf(err) != CodeAuthUnsupported {
			t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeAuthUnsupported)
		}
	})
}

func TestStartTLSIsOpportunisticAndVerified(t *testing.T) {
	cert, pool := selfSignedFor(t)

	t.Run("not offered, sent in the clear", func(t *testing.T) {
		s := newFakeServer(t, nil)
		if err := testMailer(t, s, nil).Send(context.Background(), hello); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, secure := s.received(); secure {
			t.Error("arrived over TLS, but the server did not offer it")
		}
	})
	t.Run("offered and trusted, used", func(t *testing.T) {
		s := newFakeServer(t, func(s *fakeServer) { s.startTLS, s.tlsCert = true, cert })
		m := testMailer(t, s, nil)
		m.rootCAs = pool
		if err := m.Send(context.Background(), hello); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, secure := s.received(); !secure {
			t.Error("did not use STARTTLS the server offered")
		}
	})
	t.Run("offered with a trusted certificate for another name, refused", func(t *testing.T) {
		other, otherPool := selfSigned(t, nil, []string{"other.example.test"})
		s := newFakeServer(t, func(s *fakeServer) { s.startTLS, s.tlsCert = true, other })
		m := testMailer(t, s, nil)
		m.rootCAs = otherPool
		err := m.Send(context.Background(), hello)
		if CodeOf(err) != CodeStartTLS {
			t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeStartTLS)
		}
		if s.sawCommand("MAIL") {
			t.Errorf("sent to a relay whose certificate names another host: %v", s.commands)
		}
	})
	t.Run("offered with a certificate nobody trusts, refused and never downgraded", func(t *testing.T) {
		s := newFakeServer(t, func(s *fakeServer) { s.startTLS, s.tlsCert, s.auth = true, cert, true })
		m := testMailer(t, s, func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword })
		err := m.Send(context.Background(), hello)
		if CodeOf(err) != CodeStartTLS {
			t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeStartTLS)
		}
		if s.sawCommand("AUTH") || s.sawCommand("MAIL") {
			t.Errorf("continued in the clear after a failed STARTTLS: %v", s.commands)
		}
	})
}

func TestAFailedSendCarriesAStableCode(t *testing.T) {
	cases := map[string]struct {
		server func(*fakeServer)
		tweak  func(*SMTPConfig)
		want   Code
	}{
		"relay rejects the recipient": {
			server: func(s *fakeServer) { s.rcptReply = "550 5.1.1 no such user " + fakeTo },
			want:   CodeRcpt,
		},
		"relay rejects the credentials": {
			server: func(s *fakeServer) {
				s.auth, s.authReply = true, "535 5.7.8 bad credentials for "+fakeUser+" "+fakePassword
			},
			tweak: func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword },
			want:  CodeAuth,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newFakeServer(t, tc.server)
			err := testMailer(t, s, tc.tweak).Send(context.Background(), hello)
			if CodeOf(err) != tc.want {
				t.Errorf("code = %q (%v), want %q", CodeOf(err), err, tc.want)
			}
		})
	}
}

func TestADialFailureHasItsCode(t *testing.T) {
	// Nothing listens on a port that was only just closed.
	closed := newFakeServer(t, nil)
	closed.close()
	m := testMailer(t, closed, nil)
	err := m.Send(context.Background(), hello)
	if CodeOf(err) != CodeDial {
		t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeDial)
	}
}

// What a caller logs is the code, and nothing the relay said, nobody typed and
// nobody should read in a log: not the provider's text, the recipient, the
// username or the password (ADR 0009).
func TestAnErrorNeverCarriesTheProvidersTextTheRecipientOrASecret(t *testing.T) {
	provider := "provider-says-secret-detail"
	for name, server := range map[string]func(*fakeServer){
		"auth":  func(s *fakeServer) { s.auth, s.authReply = true, "535 "+provider+" "+fakePassword+" "+fakeTo },
		"rcpt":  func(s *fakeServer) { s.auth, s.rcptReply = true, "550 "+provider+" "+fakePassword+" "+fakeTo },
		"mixed": func(s *fakeServer) { s.auth, s.authReply = true, "535 "+provider },
	} {
		t.Run(name, func(t *testing.T) {
			s := newFakeServer(t, server)
			m := testMailer(t, s, func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword })
			err := m.Send(context.Background(), hello)
			if err == nil {
				t.Fatal("want an error")
			}

			var logged strings.Builder
			logger := slog.New(slog.NewTextHandler(&logged, nil))
			logger.Warn("mail not sent", "code", CodeOf(err), "err", err)

			for _, out := range []string{err.Error(), logged.String(), formatAll(err)} {
				for _, secret := range []string{fakePassword, fakeUser, fakeTo, provider, "fake.example.test"} {
					if strings.Contains(out, secret) {
						t.Errorf("%q appears in %q", secret, out)
					}
				}
			}
		})
	}
}

func TestADeadlineBoundsASendWithNoContextDeadline(t *testing.T) {
	hung := hungListener(t)
	m, err := NewSMTPMailer(SMTPConfig{Host: hung.host, Port: hung.port, From: fakeFrom})
	if err != nil {
		t.Fatal(err)
	}
	m.idle = 150 * time.Millisecond

	start := time.Now()
	err = m.Send(context.Background(), hello)
	if CodeOf(err) != CodeTimeout {
		t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeTimeout)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s, want about the 150ms timeout", elapsed)
	}
}

func TestTheDefaultTimeoutsAreThirtySecondsIdleAndFiveMinutesInAll(t *testing.T) {
	m, err := NewSMTPMailer(SMTPConfig{Host: "h", Port: 25, From: fakeFrom})
	if err != nil {
		t.Fatal(err)
	}
	if m.idle != 30*time.Second || m.overall != 5*time.Minute {
		t.Errorf("idle = %s, overall = %s, want 30s without progress and 5m in all", m.idle, m.overall)
	}
}

func TestAContextDeadlineShorterThanTheTimeoutWins(t *testing.T) {
	hung := hungListener(t)
	m, err := NewSMTPMailer(SMTPConfig{Host: hung.host, Port: hung.port, From: fakeFrom})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = m.Send(ctx, hello)
	if CodeOf(err) != CodeTimeout {
		t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeTimeout)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s, want about 150ms", elapsed)
	}
}

func TestCancellingAbortsASend(t *testing.T) {
	hung := hungListener(t)
	m, err := NewSMTPMailer(SMTPConfig{Host: hung.host, Port: hung.port, From: fakeFrom})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	err = m.Send(ctx, hello)
	if CodeOf(err) != CodeCanceled {
		t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeCanceled)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s, want it aborted at the cancel", elapsed)
	}
}

func TestCodeOfAnErrorThatIsNotOurs(t *testing.T) {
	if got := CodeOf(errors.New("boom")); got != CodeUnknown {
		t.Errorf("CodeOf = %q, want %q", got, CodeUnknown)
	}
	if got := CodeOf(nil); got != "" {
		t.Errorf("CodeOf(nil) = %q, want empty", got)
	}
}

func TestANonASCIISubjectIsEncodedAndACRLFBodyKeepsOneCR(t *testing.T) {
	s := newFakeServer(t, nil)
	msg := Message{To: fakeTo, Subject: "Cadangan £ siap", Text: "line one\r\nline two"}
	if err := testMailer(t, s, nil).Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	data, _ := s.received()
	if strings.Contains(data, "£") {
		t.Error("a raw non-ASCII byte went into a header")
	}
	m, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || got != msg.Subject {
		t.Errorf("Subject decodes to %q, %v, want %q", got, err, msg.Subject)
	}
	if strings.Contains(data, "\r\r") {
		t.Error("a CRLF body gained a second CR")
	}
}

func TestTheDeadlineBoundsTheDial(t *testing.T) {
	s := newFakeServer(t, nil)
	m := testMailer(t, s, nil)
	m.idle = 150 * time.Millisecond
	// A relay whose SYN goes unanswered: the dial returns only when its context
	// ends, as net.Dialer does.
	m.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	start := time.Now()
	err := m.Send(context.Background(), hello)
	if CodeOf(err) != CodeTimeout {
		t.Errorf("code = %q (%v), want %q", CodeOf(err), err, CodeTimeout)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s, want about the 150ms timeout", elapsed)
	}
}

func TestALoneCRInABodyIsALineBreak(t *testing.T) {
	s := newFakeServer(t, nil)
	msg := Message{To: fakeTo, Subject: "s", Text: "x\r.\ry", HTML: "<p>x\r.\ry</p>"}
	if err := testMailer(t, s, nil).Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	data, _ := s.received()
	for i := 0; i < len(data); i++ {
		if data[i] == '\r' && (i+1 == len(data) || data[i+1] != '\n') {
			t.Fatalf("a lone CR reached the relay at %d: %q", i, data)
		}
	}
}

func TestANonASCIIDisplayNameInToIsEncoded(t *testing.T) {
	s := newFakeServer(t, nil)
	msg := Message{To: "D\u00e9d\u00e9 <" + fakeTo + ">", Subject: "s", Text: "t"}
	if err := testMailer(t, s, nil).Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !s.sawCommand("RCPT TO:<" + fakeTo + ">") {
		t.Errorf("commands = %v, want RCPT TO the bare address", s.commands)
	}
	data, _ := s.received()
	for i := 0; i < len(data); i++ {
		if data[i] > 0x7E {
			t.Fatalf("an 8-bit byte reached the headers or body at %d: %q", i, data)
		}
	}
	if !strings.Contains(data, "To: =?utf-8?") {
		t.Errorf("To header not Q-encoded: %q", data)
	}
}

func TestPrintingTheConfigRedactsThePassword(t *testing.T) {
	cfg := SMTPConfig{Host: "relay.example.test", Port: 587, Username: fakeUser, Password: fakePassword, From: fakeFrom}
	var logged strings.Builder
	slog.New(slog.NewTextHandler(&logged, nil)).Info("cfg", "smtp", cfg)
	m := testMailer(t, newFakeServer(t, nil), func(c *SMTPConfig) { c.Username, c.Password = fakeUser, fakePassword })
	for _, out := range []string{
		fmt.Sprintf("%v|%+v|%#v|%s", cfg, cfg, cfg, cfg),
		fmt.Sprintf("%v|%+v|%#v", m, m, m),
		logged.String(),
	} {
		if strings.Contains(out, fakePassword) {
			t.Errorf("the password was printed: %s", out)
		}
	}
}
