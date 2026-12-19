package httpserver

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/api"
)

// The Backup surface is in the contract before it is built (#321), so each of
// its operations answers a bare 501 until its slice lands. This file is the
// stubs' test, and it shrinks with them: a slice that builds an operation
// deletes its 501 from the contract, its row below, and its method from
// backup_stubs.go. #330's tests assert that none remain.

// A multipart body of one `file` part, as a browser sends an upload. The
// passphrase part, when there is one, comes first (the contract says so).
const stubMultipartBoundary = "afloat-stub-boundary"

const stubMultipartBody = "--" + stubMultipartBoundary + "\r\n" +
	"Content-Disposition: form-data; name=\"file\"; filename=\"b.json.gz\"\r\n" +
	"Content-Type: application/gzip\r\n\r\n" +
	"\x1f\x8b\x08\x00\r\n" +
	"--" + stubMultipartBoundary + "--\r\n"

type stubRequest struct {
	method, path, contentType, body string
}

// One request for each operation that declares a 501, valid for the contract,
// so that only the 501 can be what answers it.
var stubRequests = map[string]stubRequest{
	"listBackups":    {http.MethodGet, "/backups", "", ""},
	"takeBackup":     {http.MethodPost, "/backups", "", ""},
	"downloadBackup": {http.MethodPost, "/backups/download", "application/json", `{"name":"` + stubBackupName + `","current_password":"x"}`},
	"inspectUploadedBackup": {http.MethodPost, "/restore/inspect/upload",
		"multipart/form-data; boundary=" + stubMultipartBoundary, stubMultipartBody},
	"inspectStoredBackup":  {http.MethodPost, "/restore/inspect/stored", "application/json", `{"name":"` + stubBackupName + `"}`},
	"inspectOffsiteBackup": {http.MethodPost, "/restore/inspect/offsite", "application/json", `{"name":"` + stubBackupName + `"}`},
	"restoreBackup":        {http.MethodPost, "/restore", "application/json", `{"handle":"h","current_password":"x"}`},
	"getOffsiteSettings":   {http.MethodGet, "/offsite", "", ""},
	"saveOffsiteSettings": {http.MethodPut, "/offsite", "application/json",
		`{"endpoint":"https://s3.example.com","bucket_name":"afloat-backups","region":"auto","path_style":true,"current_password":"x"}`},
	"removeOffsiteSettings": {http.MethodPost, "/offsite/remove", "application/json", `{"current_password":"x"}`},
	"testOffsiteSettings":   {http.MethodPost, "/offsite/test", "", ""},
	"listOffsiteBackups":    {http.MethodGet, "/offsite/backups", "", ""},
}

const stubBackupName = "afloat-0192f0a0-0000-7000-8000-000000000001-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"

// operationsDeclaring501 is every operation id the contract still stubs.
func operationsDeclaring501(t *testing.T) []string {
	t.Helper()
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	var ids []string
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			if op.Responses.Value("501") != nil {
				ids = append(ids, op.OperationID)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// The table above is the contract's stubs, no more and no fewer: a slice that
// removes a 501 must remove its row, and a stub added later must add one.
func TestTheStubTableIsTheContractsStubs(t *testing.T) {
	var table []string
	for id := range stubRequests {
		table = append(table, id)
	}
	slices.Sort(table)
	if got := operationsDeclaring501(t); !slices.Equal(got, table) {
		t.Fatalf("the contract declares 501 on %v, the table covers %v", got, table)
	}
}

func (r stubRequest) send(srv http.Handler, cookie string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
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

// Each unbuilt operation answers 501, with no body and no code of its own.
func TestEachStubAnswers501(t *testing.T) {
	f := newHouseholdFixture(t)
	for id, r := range stubRequests {
		t.Run(id, func(t *testing.T) {
			rec := r.send(f.srv, f.cookie)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("status = %d, want 501 (body %s)", rec.Code, rec.Body.String())
			}
			if rec.Body.Len() != 0 {
				t.Errorf("body = %q, want none: a stub says nothing", rec.Body.String())
			}
		})
	}
}

// No session is a 401 before anything else about the request is looked at,
// the upload's multipart body and its cap included.
func TestEachStubRefusesWithoutASession(t *testing.T) {
	f := newHouseholdFixture(t)
	for id, r := range stubRequests {
		t.Run(id, func(t *testing.T) {
			rec := r.send(f.srv, "")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "UNAUTHORIZED")
		})
	}
}

// Every Backup operation that writes is behind the cross-site guard, as every
// other route is: refused before a session or a body is looked at.
func TestEachStubWhichWritesRefusesACrossSiteRequest(t *testing.T) {
	f := newHouseholdFixture(t)
	for id, r := range stubRequests {
		if r.method == http.MethodGet {
			continue
		}
		t.Run(id, func(t *testing.T) {
			rec := r.send(f.srv, f.cookie, func(req *http.Request) { req.Header.Set("Sec-Fetch-Site", "cross-site") })
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body %s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "CROSS_SITE_REQUEST_BLOCKED")
		})
	}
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
			r := stubRequests["inspectUploadedBackup"]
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
	r := stubRequests["downloadBackup"]
	r.contentType = "text/plain"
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
	r := stubRequests["inspectStoredBackup"]
	r.body = `{"name":"../../etc/passwd"}`
	rec := r.send(f.srv, f.cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "VALIDATION")
}

// A stub is a Backup operation and nothing else: no other part of the contract
// may be left unbuilt behind a 501. (The converse is not asserted: a built
// Backup operation has lost its 501 and stays in its tag.)
func TestNoOtherOperationIsStubbed(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	for path, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			stubbed := op.Responses.Value("501") != nil
			backupTagged := slices.ContainsFunc(op.Tags, func(tag string) bool {
				return slices.Contains([]string{"backup", "restore", "offsite"}, tag)
			})
			if stubbed && !backupTagged {
				t.Errorf("%s (%s) declares 501 and is not a Backup operation", op.OperationID, path)
			}
		}
	}
}
