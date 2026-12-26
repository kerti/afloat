package email

import (
	"encoding/base64"
	"io"
	"mime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Attachment is a file sent with a Message.
type Attachment struct {
	// Filename is a bare file name, with no path and no control character. It
	// need not be ASCII.
	Filename string
	// ContentType is a media type; empty is application/octet-stream.
	ContentType string
	// Content is read once, as the message is written to the relay, so a large
	// file is never held in memory: the send holds only its copy buffers. The
	// caller closes whatever is behind it, after Send has returned.
	Content io.Reader
}

// base64Columns is the longest line of a base64 body (RFC 2045, section 6.8).
const base64Columns = 76

// attachmentHeader is the headers of an attachment's part, or ok false for an
// attachment that cannot be sent safely. The name and the type are put into the
// headers by mime.FormatMediaType, which quotes and encodes them.
func attachmentHeader(a Attachment) (header string, ok bool) {
	if a.Content == nil || a.Filename == "" || !utf8.ValidString(a.Filename) ||
		strings.ContainsAny(a.Filename, `/\`) || strings.IndexFunc(a.Filename, unicode.IsControl) >= 0 {
		return "", false
	}
	contentType := a.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if strings.IndexFunc(contentType, unicode.IsControl) >= 0 {
		return "", false
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", false
	}
	contentType = mime.FormatMediaType(mediaType, params)
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename})
	if contentType == "" || disposition == "" {
		return "", false
	}
	return "Content-Type: " + contentType + "\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: " + disposition + "\r\n\r\n", true
}

// writeBase64 writes src to dst as base64 in lines of 76 columns, each ended.
func writeBase64(dst io.Writer, src io.Reader) error {
	lines := &lineWriter{w: dst}
	enc := base64.NewEncoder(base64.StdEncoding, lines)
	if _, err := io.Copy(enc, src); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return lines.end()
}

// lineWriter breaks what is written to it into lines of base64Columns.
type lineWriter struct {
	w      io.Writer
	column int
}

func (l *lineWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := min(len(p), base64Columns-l.column)
		if _, err := l.w.Write(p[:n]); err != nil {
			return written, err
		}
		written += n
		l.column += n
		p = p[n:]
		if l.column == base64Columns {
			if err := l.end(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

// end ends the line in progress, if there is one.
func (l *lineWriter) end() error {
	if l.column == 0 {
		return nil
	}
	l.column = 0
	_, err := io.WriteString(l.w, "\r\n")
	return err
}

// sourceReader keeps the error its source returned, so a file that could not be
// read is told from a relay that stopped taking it.
type sourceReader struct {
	r   io.Reader
	err error
}

func (s *sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF { //nolint:errorlint // io.EOF is the sentinel, never wrapped by a Reader
		s.err = err
	}
	return n, err
}
