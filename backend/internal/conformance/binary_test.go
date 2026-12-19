package conformance_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/kerti/afloat/backend/internal/conformance"
)

// What the harness sends and reads for a binary body is what the case's files
// hold, byte for byte: the one thing a hand-written text format could silently
// get wrong, and the whole of what a Backup upload and download case rely on.
func TestBinaryBodiesRoundTripThroughDo(t *testing.T) {
	// A gzip magic number, a NUL, a lone 0xff and a CRLF: bytes that a string
	// conversion, a text normaliser or a UTF-8 replacement would each alter.
	payload := []byte{0x1f, 0x8b, 0x08, 0x00, 0xff, 0xfe, 0x80, '\r', '\n', 0x00, 'a'}

	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(b)
	}))
	defer echo.Close()

	root := t.TempDir()
	fixtures := conformance.FixturesDir(filepath.Join(root, "cases"))
	if fixtures != filepath.Join(root, "fixtures") {
		t.Fatalf("FixturesDir = %s, want the directory beside cases/", fixtures)
	}
	if err := os.MkdirAll(filepath.Join(fixtures, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtures, "sub", "b.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}

	resp, err := do(echo.Client(), server{baseURL: echo.URL, fixtures: fixtures}, conformance.Request{
		Method: "POST", Path: "/echo", BodyFile: "sub/b.bin",
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.body) != string(payload) {
		t.Fatalf("echoed % x, want % x", resp.body, payload)
	}
	if err := (conformance.Expect{BodyFile: "sub/b.bin"}).MatchBinary(fixtures, resp.body); err != nil {
		t.Errorf("the echo does not match its own file: %v", err)
	}
	if err := (conformance.Expect{BodyPrefixHex: "1f8b0800fffe80"}).MatchBinary(fixtures, resp.body); err != nil {
		t.Errorf("the echo does not begin with its own prefix: %v", err)
	}
}
