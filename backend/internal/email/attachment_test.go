package email

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

// binary is every byte value several times over, more than one base64 line and
// not a multiple of three.
func binary(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

type wirePart struct {
	header map[string][]string
	body   []byte
}

func readParts(t *testing.T, contentType string, body io.Reader) (string, []wirePart) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatalf("Content-Type %q: %v", contentType, err)
	}
	var parts []wirePart
	mr := multipart.NewReader(body, params["boundary"])
	for {
		p, err := mr.NextRawPart()
		if errors.Is(err, io.EOF) {
			return mediaType, parts
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, wirePart{header: p.Header, body: raw})
	}
}

func (p wirePart) get(k string) string {
	if v := p.header[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func TestAnAttachmentTravelsInMultipartMixedAroundTheAlternative(t *testing.T) {
	for _, size := range []int{0, 1, 56, 57, 58, 114, 100_000} {
		s := newFakeServer(t, nil)
		content := binary(size)
		msg := hello
		msg.Attachments = []Attachment{{Filename: "file.json.gz.age", Content: bytes.NewReader(content)}}
		if err := testMailer(t, s, nil).Send(context.Background(), msg); err != nil {
			t.Fatalf("%d bytes: Send: %v", size, err)
		}
		data, _ := s.received()
		m, err := mail.ReadMessage(strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Header.Get("MIME-Version"); got != "1.0" {
			t.Errorf("MIME-Version = %q", got)
		}
		mediaType, parts := readParts(t, m.Header.Get("Content-Type"), m.Body)
		if mediaType != "multipart/mixed" || len(parts) != 2 {
			t.Fatalf("%d bytes: %s with %d parts, want multipart/mixed with 2", size, mediaType, len(parts))
		}

		altType, alt := readParts(t, parts[0].get("Content-Type"), bytes.NewReader(parts[0].body))
		if altType != "multipart/alternative" || len(alt) != 2 ||
			strings.TrimSpace(string(alt[0].body)) != "hello there" || strings.TrimSpace(string(alt[1].body)) != "<p>hello <b>there</b></p>" {
			t.Errorf("%d bytes: the first part is %s %q, want the text and HTML alternative", size, altType, parts[0].body)
		}

		att := parts[1]
		if got := att.get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("Content-Type = %q", got)
		}
		if got := att.get("Content-Transfer-Encoding"); got != "base64" {
			t.Errorf("Content-Transfer-Encoding = %q", got)
		}
		disposition, params, err := mime.ParseMediaType(att.get("Content-Disposition"))
		if err != nil || disposition != "attachment" || params["filename"] != "file.json.gz.age" {
			t.Errorf("Content-Disposition = %q (%v)", att.get("Content-Disposition"), err)
		}
		for _, line := range strings.Split(strings.TrimRight(string(att.body), "\r\n"), "\r\n") {
			if len(line) > 76 {
				t.Fatalf("%d bytes: a base64 line of %d columns", size, len(line))
			}
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(att.body), "\r\n", ""))
		if err != nil || !bytes.Equal(decoded, content) {
			t.Errorf("%d bytes: the attachment decodes to %d bytes (%v), want the same bytes", size, len(decoded), err)
		}
	}
}

func TestAMessageWithNoAttachmentKeepsItsForm(t *testing.T) {
	s := newFakeServer(t, nil)
	if err := testMailer(t, s, nil).Send(context.Background(), hello); err != nil {
		t.Fatal(err)
	}
	data, _ := s.received()
	if strings.Contains(data, "multipart/mixed") || strings.Contains(data, "Content-Disposition") {
		t.Errorf("a message with nothing attached changed form: %q", data)
	}
}

func TestANonASCIIAndAQuotedFilenameAreSafeInTheHeader(t *testing.T) {
	for _, name := range []string{`a "quoted" name; x=y.age`, "cadangan \u00a3.age"} {
		s := newFakeServer(t, nil)
		msg := hello
		msg.Attachments = []Attachment{{Filename: name, ContentType: "application/gzip", Content: strings.NewReader("x")}}
		if err := testMailer(t, s, nil).Send(context.Background(), msg); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		data, _ := s.received()
		m, err := mail.ReadMessage(strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		_, parts := readParts(t, m.Header.Get("Content-Type"), m.Body)
		_, params, err := mime.ParseMediaType(parts[1].get("Content-Disposition"))
		if err != nil || params["filename"] != name {
			t.Errorf("filename = %q (%v), want %q", params["filename"], err, name)
		}
		for i := 0; i < len(data); i++ {
			if data[i] > 0x7E {
				t.Fatalf("%q: an 8-bit byte reached the wire", name)
			}
		}
	}
}

func TestAnUnusableAttachmentIsRefusedBeforeAnythingIsDialled(t *testing.T) {
	for label, a := range map[string]Attachment{
		"no name":          {Content: strings.NewReader("x")},
		"CR in the name":   {Filename: "a\rBcc: x@example.test", Content: strings.NewReader("x")},
		"LF in the name":   {Filename: "a\nb", Content: strings.NewReader("x")},
		"a control char":   {Filename: "a\x00b", Content: strings.NewReader("x")},
		"a path":           {Filename: "../a", Content: strings.NewReader("x")},
		"no content":       {Filename: "a"},
		"bad content type": {Filename: "a", ContentType: "text/plain\r\nBcc: x@example.test", Content: strings.NewReader("x")},
	} {
		t.Run(label, func(t *testing.T) {
			s := newFakeServer(t, nil)
			msg := hello
			msg.Attachments = []Attachment{a}
			err := testMailer(t, s, nil).Send(context.Background(), msg)
			if CodeOf(err) != CodeInvalidMessage {
				t.Errorf("code = %q (%v)", CodeOf(err), err)
			}
			if len(s.commands) != 0 {
				t.Errorf("a refused message reached the server: %v", s.commands)
			}
		})
	}
}

type brokenReader struct{ left int }

func (b *brokenReader) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, errors.New("secret-read-detail /some/path")
	}
	n := min(len(p), b.left)
	b.left -= n
	return n, nil
}

// A file that fails part way must not be delivered as if it were whole: the
// connection is dropped without the line that ends DATA.
func TestAnAttachmentThatFailsPartWayIsNeverDeliveredTruncated(t *testing.T) {
	s := newFakeServer(t, nil)
	msg := hello
	msg.Attachments = []Attachment{{Filename: "a.age", Content: &brokenReader{left: 200_000}}}
	err := testMailer(t, s, nil).Send(context.Background(), msg)
	if CodeOf(err) != CodeAttachment {
		t.Fatalf("code = %q (%v), want %q", CodeOf(err), err, CodeAttachment)
	}
	if strings.Contains(err.Error(), "secret-read-detail") {
		t.Errorf("the error carries the cause's text: %v", err)
	}
	s.waitIdle()
	if data, _ := s.received(); data != "" {
		t.Errorf("the relay took %d bytes of a message that could not be read whole", len(data))
	}
}
