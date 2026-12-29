package email

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"testing"
	"time"
)

// sent sends msg from a mailer configured with from, and returns the DATA and
// the message read from it.
func sent(t *testing.T, from string, msg Message, tweak func(*SMTPMailer)) (string, *mail.Message) {
	t.Helper()
	s := newFakeServer(t, nil)
	m := testMailer(t, s, func(c *SMTPConfig) { c.From = from })
	if tweak != nil {
		tweak(m)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := m.Send(ctx, msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	data, _ := s.received()
	parsed, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatalf("the DATA is not a message: %v", err)
	}
	return data, parsed
}

func TestAMessageIsDatedByTheMailersClockInUTC(t *testing.T) {
	at := time.Date(2026, 3, 5, 4, 7, 9, 0, time.FixedZone("WIB", 7*60*60))
	_, msg := sent(t, fakeFrom, hello, func(m *SMTPMailer) { m.now = func() time.Time { return at } })

	if got := msg.Header.Get("Date"); got != "Wed, 04 Mar 2026 21:07:09 +0000" {
		t.Errorf("Date = %q", got)
	}
	if got, err := msg.Header.Date(); err != nil || !got.Equal(at) {
		t.Errorf("Date parses to %s, %v, want %s", got, err, at)
	}
}

func TestEveryMessageHasItsOwnMessageID(t *testing.T) {
	wellFormed := regexp.MustCompile(`^<[A-Za-z0-9_-]{22}@example\.test>$`)
	var ids [2]string
	for i := range ids {
		_, msg := sent(t, "Afloat <"+fakeFrom+">", hello, nil)
		ids[i] = msg.Header.Get("Message-ID")
		if !wellFormed.MatchString(ids[i]) {
			t.Errorf("Message-ID = %q", ids[i])
		}
	}
	if ids[0] == ids[1] {
		t.Errorf("two messages share the Message-ID %q", ids[0])
	}
}

func TestTheTextAndHTMLPartsAreQuotedPrintable(t *testing.T) {
	long := "Rp 1.000 \u2014 Caf\u00e9 = " + strings.Repeat("a long line ", 12)
	body := Message{
		To: fakeTo, Subject: "s",
		Text: long + "\nsecond line \n",
		HTML: `<p class="x">` + long + "</p>",
	}
	for name, attachments := range map[string][]Attachment{
		"alone":              nil,
		"with an attachment": {{Filename: "a.age", Content: bytes.NewReader([]byte("x"))}},
	} {
		t.Run(name, func(t *testing.T) {
			msg := body
			msg.Attachments = attachments
			data, parsed := sent(t, fakeFrom, msg, nil)
			_, parts := readParts(t, parsed.Header.Get("Content-Type"), parsed.Body)
			if attachments != nil {
				_, parts = readParts(t, parts[0].get("Content-Type"), bytes.NewReader(parts[0].body))
			}
			want := []string{strings.ReplaceAll(body.Text, "\n", "\r\n"), body.HTML}
			if len(parts) != len(want) {
				t.Fatalf("%d parts, want %d", len(parts), len(want))
			}
			for i, p := range parts {
				if got := p.get("Content-Transfer-Encoding"); got != "quoted-printable" {
					t.Errorf("part %d: Content-Transfer-Encoding = %q", i, got)
				}
				decoded, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(p.body)))
				if err != nil || string(decoded) != want[i] {
					t.Errorf("part %d decodes to %q, %v, want %q", i, decoded, err, want[i])
				}
			}
			for _, line := range strings.Split(data, "\r\n") {
				if len(line) > 76 && !strings.HasPrefix(line, "Content-Type: multipart/") {
					t.Errorf("a line of %d columns: %q", len(line), line)
				}
			}
			for i := 0; i < len(data); i++ {
				if data[i] > 0x7E {
					t.Fatalf("an 8-bit byte reached the wire at %d", i)
				}
			}
		})
	}
}

func TestANonASCIISenderNameIsEncoded(t *testing.T) {
	for _, name := range []string{"Caf\u00e9 Afloat", "Caf\u00e9, Afloat"} {
		data, msg := sent(t, `"`+name+`" <`+fakeFrom+">", hello, nil)
		raw := msg.Header.Get("From")
		if !strings.HasPrefix(raw, "=?utf-8?") || strings.Contains(data, "\u00e9") {
			t.Errorf("From = %q, want it encoded", raw)
		}
		addr, err := (&mail.AddressParser{WordDecoder: new(mime.WordDecoder)}).Parse(raw)
		if err != nil || addr.Name != name || addr.Address != fakeFrom {
			t.Errorf("From decodes to %v, %v, want %q <%s>", addr, err, name, fakeFrom)
		}
	}
}

func TestAnASCIIFromIsSentAsConfigured(t *testing.T) {
	for _, from := range []string{fakeFrom, "Afloat <" + fakeFrom + ">", `"Afloat, home" <` + fakeFrom + ">"} {
		_, msg := sent(t, from, hello, nil)
		if got := msg.Header.Get("From"); got != from {
			t.Errorf("From = %q, want %q", got, from)
		}
	}
}
