package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/backup"
)

// The transfer routes: the operations that move a Backup, or restore one (#321,
// G8, #402, docs/adr/go/0007-backups.md). Each has limits of its own, and every
// other route keeps every limit it had.

// lowered sets a limit for one test and puts it back.
func lowered[T any](t *testing.T, v *T, to T) {
	t.Helper()
	old := *v
	*v = to
	t.Cleanup(func() { *v = old })
}

// ---- the contract's numbers and the server's ----------------------------------

// contractLimits is info.x-afloat-backup-limits, read as the contract states it.
type contractLimits struct {
	UploadMaxBytes               int64 `json:"upload_max_bytes"`
	UploadReadDeadlineSeconds    int64 `json:"upload_read_deadline_seconds"`
	DownloadWriteDeadlineSeconds int64 `json:"download_write_deadline_seconds"`
	TransferHandlerSeconds       int64 `json:"transfer_handler_seconds"`
	PressHandlerSeconds          int64 `json:"press_handler_seconds"`
	ExpandedMaxBytes             int64 `json:"expanded_max_bytes"`
	BackupFileMaxBytes           int64 `json:"backup_file_max_bytes"`
	RowsMaxPerTable              int64 `json:"rows_max_per_table"`
	StagingExpirySeconds         int64 `json:"staging_expiry_seconds"`
	RestoreDeadlineSeconds       int64 `json:"restore_deadline_seconds"`
}

func readContractLimits(t *testing.T) contractLimits {
	t.Helper()
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	raw, ok := spec.Info.Extensions["x-afloat-backup-limits"]
	if !ok {
		t.Fatal("the contract has no info.x-afloat-backup-limits")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("re-encode the limits: %v", err)
	}
	var c contractLimits
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("decode the limits %s: %v", b, err)
	}
	return c
}

// Ruled by the maintainer, 27 Dec 2026 (#402).
func TestARestoresTransactionMayTake60Seconds(t *testing.T) {
	if backup.RestoreDeadline != 60*time.Second {
		t.Errorf("RestoreDeadline = %v, want 60s", backup.RestoreDeadline)
	}
}

// Ruled by the maintainer, 28 Dec 2026 (#433): the press alone has 15 minutes,
// and the transfer routes keep their 6.
func TestAPressMayTake15MinutesAndATransferStill6(t *testing.T) {
	if backup.PressHandlerBound != 15*time.Minute {
		t.Errorf("PressHandlerBound = %v, want 15m", backup.PressHandlerBound)
	}
	if backup.TransferHandlerBound != 6*time.Minute {
		t.Errorf("TransferHandlerBound = %v, want 6m", backup.TransferHandlerBound)
	}
}

// A number in the contract and the same number in the server are two numbers
// until a test says they are one.
func TestTheContractsBackupLimitsAreTheServers(t *testing.T) {
	c := readContractLimits(t)
	for _, tc := range []struct {
		name             string
		contract, server int64
	}{
		{"upload_max_bytes", c.UploadMaxBytes, backup.UploadMaxBytes},
		{"upload_read_deadline_seconds", c.UploadReadDeadlineSeconds, int64(backup.UploadReadDeadline / time.Second)},
		{"download_write_deadline_seconds", c.DownloadWriteDeadlineSeconds, int64(backup.DownloadWriteDeadline / time.Second)},
		{"transfer_handler_seconds", c.TransferHandlerSeconds, int64(backup.TransferHandlerBound / time.Second)},
		{"press_handler_seconds", c.PressHandlerSeconds, int64(backup.PressHandlerBound / time.Second)},
		{"expanded_max_bytes", c.ExpandedMaxBytes, backup.ExpandedMaxBytes},
		{"backup_file_max_bytes", c.BackupFileMaxBytes, backup.BackupFileMaxBytes},
		{"rows_max_per_table", c.RowsMaxPerTable, int64(backup.RowsMaxPerTable)},
		{"staging_expiry_seconds", c.StagingExpirySeconds, int64(backup.StagingExpiry / time.Second)},
		{"restore_deadline_seconds", c.RestoreDeadlineSeconds, int64(backup.RestoreDeadline / time.Second)},
	} {
		if tc.contract != tc.server {
			t.Errorf("%s: the contract says %d, the server enforces %d", tc.name, tc.contract, tc.server)
		}
	}
}

func bytesInWords(n int64) string {
	if n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	if short := (1<<20 - n%(1<<20)); short%(1<<10) == 0 {
		return fmt.Sprintf("%d MiB less %d KiB", n>>20+1, short>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

func durationInWords(d time.Duration) string {
	switch {
	case d%time.Minute == 0 && d == time.Minute:
		return "1 minute"
	case d%time.Minute == 0:
		return fmt.Sprintf("%d minutes", d/time.Minute)
	default:
		return fmt.Sprintf("%d seconds", d/time.Second)
	}
}

func rowsInWords(n int) string {
	s := fmt.Sprint(n)
	if len(s) > 3 {
		s = s[:len(s)-3] + "," + s[len(s)-3:]
	}
	return s + " rows"
}

// Each operation's text states the numbers that bind it, in words, and they are
// the server's: a reader of the contract is told what the server does.
func TestEachOperationStatesItsLimitsInWords(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	descriptions := map[string]string{}
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			descriptions[op.OperationID] = op.Description
		}
	}
	for opID, want := range map[string][]string{
		"inspectUploadedBackup": {
			bytesInWords(backup.UploadMaxBytes), durationInWords(backup.UploadReadDeadline),
			durationInWords(backup.TransferHandlerBound), bytesInWords(backup.ExpandedMaxBytes),
			rowsInWords(backup.RowsMaxPerTable), durationInWords(backup.StagingExpiry), "1 MiB",
		},
		"downloadBackup": {
			durationInWords(backup.DownloadWriteDeadline), durationInWords(backup.TransferHandlerBound),
			bytesInWords(backup.BackupFileMaxBytes), "1 MiB",
		},
		"inspectOffsiteBackup": {
			bytesInWords(backup.UploadMaxBytes), durationInWords(backup.TransferHandlerBound), "1 MiB",
		},
		"sendMyBackupNow": {
			durationInWords(backup.TransferHandlerBound), "1 MiB",
		},
		"takeBackup": {
			bytesInWords(backup.BackupFileMaxBytes), bytesInWords(backup.ExpandedMaxBytes), rowsInWords(backup.RowsMaxPerTable),
			durationInWords(backup.PressHandlerBound), "1 MiB",
		},
		"restoreBackup": {
			durationInWords(backup.RestoreDeadline), durationInWords(backup.StagingExpiry),
			durationInWords(backup.TransferHandlerBound), "1 MiB",
		},
		"undoRestore": {
			durationInWords(backup.RestoreDeadline), durationInWords(backup.TransferHandlerBound), "1 MiB",
		},
	} {
		text, ok := descriptions[opID]
		if !ok {
			t.Errorf("%s: no such operation in the contract", opID)
			continue
		}
		for _, w := range want {
			// On a word boundary, so "15 minutes" does not satisfy "5 minutes".
			if !regexp.MustCompile(`\b` + regexp.QuoteMeta(w)).MatchString(text) {
				t.Errorf("%s: its description does not say %q", opID, w)
			}
		}
	}
}

// The operations the contract marks as transfers are the seven the server gives
// limits to, each of the kind it names.
func TestTheTransferOperationsAreTheContractsMarkedOnes(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	got := map[string]transferKind{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if raw, ok := op.Extensions[transferExtension]; ok {
				kind, _ := raw.(string)
				got[op.OperationID+" "+method+" "+path] = transferKind(kind)
			}
		}
	}
	want := map[string]transferKind{
		"takeBackup POST /backups":                           transferPress,
		"downloadBackup POST /backups/download":              transferDownload,
		"inspectUploadedBackup POST /restore/inspect/upload": transferUpload,
		"inspectOffsiteBackup POST /restore/inspect/offsite": transferFetch,
		"sendMyBackupNow POST /me/mail/send-now":             transferSend,
		"restoreBackup POST /restore":                        "restore",
		"undoRestore POST /restore/undo":                     "restore",
	}
	if len(got) != len(want) {
		t.Fatalf("the contract marks %v, the server knows %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: the contract marks %q, want %q", k, got[k], v)
		}
	}
	// The server's own table, read from the same contract, is what mounts them.
	ops := transferOperations()
	for _, k := range []string{"POST /backups", "POST /backups/download", "POST /restore/inspect/upload", "POST /restore/inspect/offsite", "POST /me/mail/send-now", "POST /restore", "POST /restore/undo"} {
		if _, ok := ops[k]; !ok {
			t.Errorf("transferOperations has no %s: %v", k, ops)
		}
	}
	if len(ops) != len(want) {
		t.Errorf("transferOperations = %v, want exactly %d", ops, len(want))
	}
}

// ---- the size cap -------------------------------------------------------------

func uploadWith(f householdFixture, body string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	r := uploadRequest
	r.body = body
	return r.send(f.srv, f.cookie, mutate...)
}

// multipartOfSize is a valid multipart body of exactly n bytes: one `file` part
// padded to fit.
func multipartOfSize(t *testing.T, n int) string {
	t.Helper()
	head := "--" + backupMultipartBoundary + "\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"b.json.gz\"\r\n" +
		"Content-Type: application/gzip\r\n\r\n"
	tail := "\r\n--" + backupMultipartBoundary + "--\r\n"
	pad := n - len(head) - len(tail)
	if pad < 0 {
		t.Fatalf("a multipart body of %d bytes cannot be made", n)
	}
	return head + strings.Repeat("a", pad) + tail
}

type tooLargeBody struct {
	Code string         `json:"code"`
	Args map[string]any `json:"args"`
}

// An upload over its cap is refused at once, from its Content-Length, with the
// code and the cap in force, and the file is never read.
func TestAnOverCapUploadAnswers413(t *testing.T) {
	lowered(t, &backup.UploadMaxBytes, 1024)
	f := newHouseholdFixture(t)

	rec := uploadWith(f, multipartOfSize(t, 2048))

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_TOO_LARGE")
	var body tooLargeBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Args["limit"] != "upload_bytes" || body.Args["max"] != float64(1024) {
		t.Errorf("args = %v, want {limit: upload_bytes, max: 1024}", body.Args)
	}
}

// The cap is a cap and not a fence: a body of exactly the cap is read.
func TestAnUploadAtTheCapIsNotRefused(t *testing.T) {
	lowered(t, &backup.UploadMaxBytes, 1024)
	f := newHouseholdFixture(t)

	rec := uploadWith(f, multipartOfSize(t, 1024))

	// Read in full, and refused for what it is: padding is not a Backup.
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422, a file read and refused, not a 413 (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_UNREADABLE")
}

// The order of refusals: no session, then a cross-site request, are answered
// before the size of the body is ever weighed, so neither learns the cap.
func TestAnOverCapUploadIsRefusedForItsSessionAndOriginFirst(t *testing.T) {
	lowered(t, &backup.UploadMaxBytes, 1024)
	f := newHouseholdFixture(t)
	big := multipartOfSize(t, 4096)

	r := uploadRequest
	r.body = big
	if rec := r.send(f.srv, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no session: status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	rec := r.send(f.srv, f.cookie, func(req *http.Request) { req.Header.Set("Sec-Fetch-Site", "cross-site") })
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site: status = %d, want 403 (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "CROSS_SITE_REQUEST_BLOCKED")
}

// The upload is the one route the 1 MiB body cap does not apply to: a file of
// 2 MiB is read under the 32 MiB cap, and no validator buffers it.
func TestAnUploadPastOneMiBIsAnUploadNotAnOversizeJSONBody(t *testing.T) {
	f := newHouseholdFixture(t)

	rec := uploadWith(f, multipartOfSize(t, 2<<20))

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422, read and refused as not a Backup (body %s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_UNREADABLE")
}

// countingReader notes whether anyone read the body.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// The spec validator is the reader of every JSON body and holds it in memory.
// An upload is streamed to disk, so the validator must not touch it: nothing
// reads the body before the handler does.
func TestTheValidatorDoesNotReadAnUploadsBody(t *testing.T) {
	body := &countingReader{r: strings.NewReader(multipartOfSize(t, 1<<20))}
	var seenByHandler int
	var reached bool
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seenByHandler, reached = body.n, true
		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, basePath+"/restore/inspect/upload", body)
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+backupMultipartBoundary)
	rec := httptest.NewRecorder()
	// The validator that leaves the body alone, as the upload's route is given.
	openapiStreamedBodyValidator()(next).ServeHTTP(rec, req)

	if !reached {
		t.Fatalf("the validator stopped the request: status = %d (body %s)", rec.Code, rec.Body.String())
	}
	if seenByHandler != 0 {
		t.Errorf("%d bytes of the upload were read before the handler: it is not being streamed", seenByHandler)
	}
}

// Beyond what the Content-Length says: a body that grows past the cap as it is
// read, chunked and so with no length to weigh first, meets the cap in the
// handler's own read, as every body does under http.MaxBytesReader.
func TestAnUnboundedUploadMeetsTheCapWhereItIsRead(t *testing.T) {
	lowered(t, &backup.UploadMaxBytes, 1024)
	var readErr error
	var read int64
	h := withTransferLimits(transferUpload, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		read, readErr = io.Copy(io.Discard, r.Body)
	}))

	req := httptest.NewRequest(http.MethodPost, "/x", io.NopCloser(strings.NewReader(strings.Repeat("a", 5000))))
	req.ContentLength = -1
	h.ServeHTTP(httptest.NewRecorder(), req)

	var tooBig *http.MaxBytesError
	if !errors.As(readErr, &tooBig) {
		t.Fatalf("read error = %v after %d bytes, want an *http.MaxBytesError", readErr, read)
	}
	if tooBig.Limit != 1024 {
		t.Errorf("limit = %d, want 1024", tooBig.Limit)
	}
	if read > 1024 {
		t.Errorf("read %d bytes past a cap of 1024", read)
	}
}

// ---- every other route keeps every limit --------------------------------------

// What a body past 1 MiB did on a JSON route before this slice is what it does
// now: the validator reads it, the cap cuts it, and the answer is the envelope
// for a body that did not decode (#56). That holds for the Backup routes that
// are not uploads, and for the transfer routes whose body is JSON.
func TestABodyPastOneMiBOnAJSONRouteAnswersWhatItDid(t *testing.T) {
	f := newHouseholdFixture(t)
	huge := `{"current_password":"` + strings.Repeat("a", 2<<20) + `"}`

	for _, tc := range []struct{ name, path string }{
		{"an existing route", "/auth/local/change-password"},
		{"a Backup route", "/offsite/remove"},
		{"a transfer route with a JSON body", "/backups/download"},
		{"another transfer route with a JSON body", "/restore/inspect/offsite"},
		{"the Restore", "/restore"},
		{"its undo", "/restore/undo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, basePath+tc.path, strings.NewReader(huge))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("Cookie", f.cookie)
			rec := httptest.NewRecorder()
			f.srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "INVALID_JSON_BODY")
		})
	}
}

// The exemption is the transfer routes' and no one else's: the ordinary caps
// skip exactly the method and path the contract marks, so another operation on
// the same path, or the same method on another, keeps them.
func TestTheOrdinaryCapsSkipOnlyTheTransferRoutes(t *testing.T) {
	routes := transferRoutes()
	for _, p := range []string{"POST /api/backups", "POST /api/backups/download", "POST /api/restore/inspect/upload", "POST /api/restore/inspect/offsite", "POST /api/me/mail/send-now", "POST /api/restore", "POST /api/restore/undo"} {
		if _, ok := routes[p]; !ok {
			t.Errorf("transferRoutes lacks %s: %v", p, routes)
		}
	}
	if len(routes) != 7 {
		t.Errorf("transferRoutes = %v, want exactly seven", routes)
	}

	var read int64
	h := exceptRoutes(routes, maxBodyBytes(10))(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		read, _ = io.Copy(io.Discard, r.Body)
	}))
	for _, tc := range []struct {
		method, path string
		want         int64
	}{
		{http.MethodPost, "/api/restore/inspect/upload", 100},
		{http.MethodPost, "/api/backups/download", 100},
		{http.MethodPut, "/api/restore/inspect/upload", 10},
		{http.MethodGet, "/api/backups/download", 10},
		{http.MethodPost, "/api/restore", 100},
		{http.MethodPost, "/api/restore/undo", 100},
		{http.MethodPost, "/api/restore/inspect/stored", 10},
		// The press is capped per operation, at the same 1 MiB; the list beside
		// it keeps the router's cap.
		{http.MethodPost, "/api/backups", 100},
		{http.MethodGet, "/api/backups", 10},
		{http.MethodPost, "/api/restore/inspect/upload/", 10},
	} {
		read = 0
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, strings.NewReader(strings.Repeat("a", 100))))
		if read != tc.want {
			t.Errorf("%s %s: read %d bytes, want %d", tc.method, tc.path, read, tc.want)
		}
	}
}

// Every contract operation on a path that has a transfer operation is either
// itself marked, or is held to the ordinary limits: a sibling on the same path
// is never carried along by the exemption, as GET /backups beside the press is
// not.
func TestNoUnmarkedOperationSharesATransferPath(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatalf("load contract: %v", err)
	}
	routes := transferRoutes()
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			_, marked := op.Extensions[transferExtension]
			_, exempt := routes[method+" "+basePath+path]
			if exempt != marked {
				t.Errorf("%s %s (%s): marked %v but exempt from the ordinary limits %v", method, path, op.OperationID, marked, exempt)
			}
		}
	}
}

// ---- deadlines ----------------------------------------------------------------

// slowBody delivers n bytes over about d, a chunk at a time.
type slowBody struct {
	chunks int
	gap    time.Duration
	sent   int
}

func (s *slowBody) Read(p []byte) (int, error) {
	if s.sent == s.chunks {
		return 0, io.EOF
	}
	if s.sent > 0 {
		time.Sleep(s.gap)
	}
	s.sent++
	p[0] = 'a'
	return 1, nil
}

// serveTransfer runs h under a real http.Server whose own timeouts are short, so
// that only what the transfer middleware moves can let a slow request through,
// behind the middleware that wrap the writer in production.
func serveTransfer(t *testing.T, serverTimeout time.Duration, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(requestID(securityHeaders(recoverer(requestLogger(h)))))
	srv.Config.ReadTimeout = serverTimeout
	srv.Config.WriteTimeout = serverTimeout
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

// An upload may take 5 minutes to arrive, whatever AFLOAT_HTTP_READ_TIMEOUT says. The
// control is the same slow body to a route with no transfer limits, which the
// server's own read timeout cuts off.
func TestAnUploadsReadDeadlineIsItsOwnNotTheServers(t *testing.T) {
	lowered(t, &backup.UploadReadDeadline, 5*time.Second)
	lowered(t, &backup.TransferHandlerBound, 5*time.Second)

	var withErr, withoutErr error
	var with, without int64
	mux := http.NewServeMux()
	mux.Handle("/with", withTransferLimits(transferUpload, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		with, withErr = io.Copy(io.Discard, r.Body)
	})))
	mux.Handle("/without", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		without, withoutErr = io.Copy(io.Discard, r.Body)
	}))
	srv := serveTransfer(t, 300*time.Millisecond, mux)

	// 12 chunks 100ms apart: well past the server's own 300ms.
	post := func(path string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, io.NopCloser(&slowBody{chunks: 12, gap: 100 * time.Millisecond}))
		req.ContentLength = -1
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}
	post("/without")
	post("/with")

	if withoutErr == nil {
		t.Fatalf("the control read all %d bytes under the server's own read timeout: the test proves nothing", without)
	}
	if withErr != nil || with != 12 {
		t.Errorf("with the upload's limits: read %d bytes, error %v; want all 12 and none", with, withErr)
	}
}

// A download may take 5 minutes to be written, whatever AFLOAT_HTTP_WRITE_TIMEOUT says.
func TestADownloadsWriteDeadlineIsItsOwnNotTheServers(t *testing.T) {
	lowered(t, &backup.DownloadWriteDeadline, 5*time.Second)
	lowered(t, &backup.TransferHandlerBound, 5*time.Second)

	slow := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(600 * time.Millisecond)
		_, _ = io.WriteString(w, "the file")
	})
	mux := http.NewServeMux()
	mux.Handle("/with", withTransferLimits(transferDownload, slow))
	mux.Handle("/without", slow)
	srv := serveTransfer(t, 300*time.Millisecond, mux)

	get := func(path string) (string, error) {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader("{}")) //nolint:noctx // a test against a local server
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}
	if body, err := get("/without"); err == nil && body == "the file" {
		t.Fatal("the control was written under the server's own write timeout: the test proves nothing")
	}
	body, err := get("/with")
	if err != nil || body != "the file" {
		t.Errorf("with the download's limits: body %q, error %v; want the file", body, err)
	}
}

// The handler of a transfer route is bounded by its own bound, not by chi's
// Timeout at AFLOAT_HTTP_WRITE_TIMEOUT: a handler that waits is cut off at the bound.
func TestATransferHandlerIsCutOffAtItsOwnBound(t *testing.T) {
	lowered(t, &backup.TransferHandlerBound, 80*time.Millisecond)
	var cause error
	h := withTransferLimits(transferFetch, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			cause = r.Context().Err()
		case <-time.After(5 * time.Second):
		}
	}))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/x", nil))

	if !errors.Is(cause, context.DeadlineExceeded) {
		t.Errorf("the handler's context ended with %v, want its deadline", cause)
	}
}

// Limits are read when a request arrives, so a test (or later a setting) that
// moves one is not ignored by a server already built.
func TestLimitsAreReadPerRequest(t *testing.T) {
	a := limitsFor(transferUpload)
	lowered(t, &backup.UploadMaxBytes, a.bodyMax/2)
	if b := limitsFor(transferUpload); b.bodyMax != a.bodyMax/2 {
		t.Errorf("bodyMax = %d after the cap moved, want %d", b.bodyMax, a.bodyMax/2)
	}
}

// What each kind of transfer is given, as the contract states it.
func TestWhatEachKindOfTransferIsGiven(t *testing.T) {
	up := limitsFor(transferUpload)
	down := limitsFor(transferDownload)
	fetch := limitsFor(transferFetch)
	send := limitsFor(transferSend)
	// A Restore is bounded as a fetch is: the password check and the pre-restore
	// Backup run before the transaction's own deadline starts.
	if restore := limitsFor(transferRestore); restore != fetch {
		t.Errorf("restore = %+v, want a fetch's limits %+v", restore, fetch)
	}
	// A send waits for a mail server, so it is bounded as a fetch is and not by
	// AFLOAT_HTTP_WRITE_TIMEOUT.
	if send != fetch {
		t.Errorf("send = %+v, want a fetch's limits %+v", send, fetch)
	}

	if up.bodyMax != backup.UploadMaxBytes || up.readDeadline != backup.UploadReadDeadline || up.handlerBound != backup.TransferHandlerBound {
		t.Errorf("upload = %+v", up)
	}
	if up.writeDeadline <= up.handlerBound {
		t.Errorf("upload's write deadline %v does not outlast its handler bound %v: the answer could not be sent", up.writeDeadline, up.handlerBound)
	}
	if !up.streamsBody {
		t.Error("an upload's body must be streamed, never read by the validator")
	}
	if down.writeDeadline != backup.DownloadWriteDeadline || down.handlerBound != backup.TransferHandlerBound {
		t.Errorf("download = %+v", down)
	}
	if fetch.handlerBound != backup.TransferHandlerBound || fetch.writeDeadline <= fetch.handlerBound {
		t.Errorf("fetch = %+v", fetch)
	}
	for name, l := range map[string]routeLimits{"download": down, "fetch": fetch} {
		if l.bodyMax != ordinaryBodyMax || l.streamsBody {
			t.Errorf("%s keeps the ordinary JSON body: %+v", name, l)
		}
	}
	press := limitsFor(transferPress)
	want := routeLimits{
		bodyMax:       ordinaryBodyMax,
		handlerBound:  backup.PressHandlerBound,
		writeDeadline: backup.PressHandlerBound + writeGrace,
	}
	if press != want {
		t.Errorf("press = %+v, want %+v", press, want)
	}
	if !slices.Contains([]int64{1 << 20}, int64(ordinaryBodyMax)) {
		t.Errorf("ordinaryBodyMax = %d, want 1 MiB", ordinaryBodyMax)
	}
}

// The press's bound is the press's alone: every other transfer operation is
// still cut off at the transfer bound. (The routes outside this table keep the
// ordinary limits: TestNoUnmarkedOperationSharesATransferPath.)
func TestOnlyThePressIsGivenThePressBound(t *testing.T) {
	for op, kind := range transferOperations() {
		want := backup.TransferHandlerBound
		if op == "POST /backups" {
			want = backup.PressHandlerBound
		}
		if got := limitsFor(kind).handlerBound; got != want {
			t.Errorf("%s (%s): handler bound %v, want %v", op, kind, got, want)
		}
	}
	if _, ok := transferOperations()["POST /backups"]; !ok {
		t.Error("POST /backups has no limits of its own")
	}
}
