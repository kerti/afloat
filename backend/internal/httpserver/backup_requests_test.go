package httpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/api"
)

// A multipart body of one `file` part, as a browser sends an upload. The
// passphrase part, when there is one, comes first (the contract says so).
const backupMultipartBoundary = "afloat-test-boundary"

const backupMultipartBody = "--" + backupMultipartBoundary + "\r\n" +
	"Content-Disposition: form-data; name=\"file\"; filename=\"b.json.gz\"\r\n" +
	"Content-Type: application/gzip\r\n\r\n" +
	"\x1f\x8b\x08\x00\r\n" +
	"--" + backupMultipartBoundary + "--\r\n"

type backupRequest struct {
	method, path, contentType, body string
}

// The two inspect requests, as the media-type and shape tests below send them.
var (
	uploadRequest = backupRequest{http.MethodPost, "/restore/inspect/upload",
		"multipart/form-data; boundary=" + backupMultipartBoundary, backupMultipartBody}
	storedRequest = backupRequest{http.MethodPost, "/restore/inspect/stored", "application/json", `{"name":"` + anyBackupName + `"}`}
)

const anyBackupName = "afloat-0192f0a0-0000-7000-8000-000000000001-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"

func (r backupRequest) send(srv http.Handler, cookie string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(r.method, basePath+r.path, strings.NewReader(r.body))
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// An upload that is not multipart/form-data is a body that did not decode: the
// validator does not read this route's body (it is streamed), so the answer is
// the generated decode's, and is the same envelope an undecodable JSON body
// gets.
func TestAnUploadOfTheWrongMediaTypeIsAnUndecodableBody(t *testing.T) {
	f := newHouseholdFixture(t)
	for name, contentType := range map[string]string{
		"JSON":               "application/json",
		"text":               "text/plain",
		"a gzip, bare":       "application/gzip",
		"no boundary":        "multipart/form-data",
		"not a media type":   "applİcation/json",
		"multipart/mixed":    "multipart/mixed; boundary=x",
		"upper case, no gap": "Multipart/Form-Data;boundary=",
	} {
		t.Run(name, func(t *testing.T) {
			r := uploadRequest
			r.contentType = contentType
			rec := r.send(f.srv, f.cookie)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "INVALID_JSON_BODY")
		})
	}
}

// A JSON route of the Backup surface still refuses a body it cannot decode, as
// every JSON route does: the transfer routes' machinery is for the transfer
// routes only.
func TestABackupJSONRouteStillRefusesAWrongMediaType(t *testing.T) {
	f := newHouseholdFixture(t)
	r := backupRequest{http.MethodPost, "/backups/download", "text/plain", `{"name":"` + anyBackupName + `","current_password":"x"}`}
	rec := r.send(f.srv, f.cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_JSON_BODY")
}

// A Backup's name is a shape, and a body that breaks the contract's is a
// VALIDATION, as everywhere. Pins that the contract's pattern is the one the
// validator reads (it is the JSON routes' own path: only the upload skips it).
func TestABackupNameOfAnotherShapeIsAValidationError(t *testing.T) {
	f := newHouseholdFixture(t)
	r := storedRequest
	r.body = `{"name":"../../etc/passwd"}`
	rec := r.send(f.srv, f.cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "VALIDATION")
}

// The contract stubs nothing: every operation it declares is built (#321 put the
// Backup surface in before the code, and #330 closes that).
func TestNoOperationDeclares501(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	for path, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			if op.Responses.Value("501") != nil {
				t.Errorf("%s (%s) declares 501", op.OperationID, path)
			}
		}
	}
}
