package httpserver

import (
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/httperr"
)

// The transfer routes: the operations that move a Backup, restore one or wait
// for one to be written, which can break four limits every other route lives
// under (#321, G8, #433, docs/adr/go/0007-backups.md):
// the 1 MiB body cap, AFLOAT_HTTP_READ_TIMEOUT, AFLOAT_HTTP_WRITE_TIMEOUT with the handler
// Timeout at the same value, and the validator's habit of reading a body whole.
//
// Which operations they are is the contract's to say, not this file's: an
// operation marked `x-afloat-transfer` is one, and its value is its kind. The
// numbers are internal/backup's vars, read when a request arrives, and a test
// fails when they and the contract's info.x-afloat-backup-limits disagree. A
// route that is not marked keeps every limit it had.

// ordinaryBodyMax is the body cap every JSON route has: 1 MiB, and the cap a
// transfer route with a JSON body keeps.
const ordinaryBodyMax = 1 << 20

// transferExtension is the contract's marker on a transfer operation.
const transferExtension = "x-afloat-transfer"

// transferKind is what a transfer route does with a Backup.
type transferKind string

const (
	// transferUpload receives a Backup in the request body, streamed.
	transferUpload transferKind = "upload"
	// transferDownload answers a Backup as the response body.
	transferDownload transferKind = "download"
	// transferFetch has the server fetch a Backup from off-site storage while
	// the request waits.
	transferFetch transferKind = "fetch"
	// transferSend has the server mail a Backup while the request waits. It has a
	// fetch's limits: the wait is for another server, and an operator's shorter
	// AFLOAT_HTTP_WRITE_TIMEOUT must not lose the answer of a mail still being sent.
	transferSend transferKind = "send"
	// transferRestore replaces a Household's rows with a Backup's, which is the
	// Restore and its undo. It has a fetch's limits: the request is small, and
	// the password check, the pre-restore Backup and a transaction of up to
	// backup.RestoreDeadline all run while it waits.
	transferRestore transferKind = "restore"
	// transferPress is Take a Backup now: the request waits for the scheduler to
	// visit the Household, which may be behind a Restore or a slow disk, so it
	// is bounded by backup.PressHandlerBound and no other route is.
	transferPress transferKind = "press"
)

// routeLimits is what one transfer route is held to, in the units the standard
// library takes.
type routeLimits struct {
	// bodyMax caps the request body. A transfer route that carries a JSON
	// document keeps the ordinary cap; only an upload has a cap of its own.
	bodyMax int64
	// refuseOversizeAtOnce answers a Content-Length above bodyMax without
	// reading a byte, with BACKUP_TOO_LARGE. A JSON route's body is cut by the
	// cap as the validator reads it, as it always was.
	refuseOversizeAtOnce bool
	// readDeadline and writeDeadline move the connection's own deadlines, which
	// http.Server sets from AFLOAT_HTTP_READ_TIMEOUT and AFLOAT_HTTP_WRITE_TIMEOUT; zero
	// leaves them. Only an upload needs its read deadline moved: net/http drops
	// the server's once a body is read to its end, or at once when there is
	// none, so it cuts no other route's wait short.
	readDeadline, writeDeadline time.Duration
	// handlerBound cuts the handler off, as the ordinary Timeout does at
	// AFLOAT_HTTP_WRITE_TIMEOUT.
	handlerBound time.Duration
	// streamsBody keeps the spec validator off the body: the handler streams it.
	streamsBody bool
}

// writeGrace is what the connection's write deadline outlasts the handler by, so
// the answer of a handler that ran to its bound can still be sent: the reason
// app.writeTimeoutGrace exists for the ordinary routes.
const writeGrace = 5 * time.Second

// limitsFor reads the numbers now, never at start-up.
func limitsFor(kind transferKind) routeLimits {
	l := routeLimits{bodyMax: ordinaryBodyMax, handlerBound: backup.TransferHandlerBound}
	l.writeDeadline = l.handlerBound + writeGrace
	switch kind {
	case transferUpload:
		l.bodyMax = backup.UploadMaxBytes
		l.refuseOversizeAtOnce = true
		l.readDeadline = backup.UploadReadDeadline
		l.streamsBody = true
	case transferDownload:
		// The write deadline is the contract's number and not the handler's
		// bound plus a grace: the answer must be written within it.
		l.writeDeadline = backup.DownloadWriteDeadline
	case transferPress:
		l.handlerBound = backup.PressHandlerBound
		l.writeDeadline = l.handlerBound + writeGrace
	case transferFetch, transferSend, transferRestore:
	}
	return l
}

// transferOperations is every transfer operation of the contract the server was
// built from, "METHOD /path" to its kind. An unknown kind is a contract the
// server cannot honour, so it stops the process as an unknown security scheme
// does (session_required.go).
var transferOperations = sync.OnceValue(func() map[string]transferKind {
	spec, err := api.GetSpec()
	if err != nil {
		panic("httpserver: load embedded openapi spec: " + err.Error())
	}
	ops, err := transferOperationsOf(spec)
	if err != nil {
		panic("httpserver: " + err.Error())
	}
	return ops
})

func transferOperationsOf(spec *openapi3.T) (map[string]transferKind, error) {
	ops := map[string]transferKind{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			raw, marked := op.Extensions[transferExtension]
			if !marked {
				continue
			}
			kind, _ := raw.(string)
			switch k := transferKind(kind); k {
			case transferUpload, transferDownload, transferFetch, transferSend, transferRestore, transferPress:
				ops[method+" "+path] = k
			default:
				return nil, fmt.Errorf("%s %s: unknown %s %q", method, path, transferExtension, kind)
			}
		}
	}
	return ops, nil
}

// transferRoutes is the method and path of each transfer operation as a request
// carries them (under the base path), which the ordinary body cap and handler
// Timeout step aside for: their own are applied per operation, inside, once the
// session is known. Keyed on the method as well as the path, so another
// operation on the same path (GET /backups, beside the press) keeps the
// ordinary limits, as transferKindOf holds only the marked one to the
// transfer's. It runs before the router has matched anything, as
// disabledLocalAuth404's gate does.
var transferRoutes = sync.OnceValue(func() map[string]struct{} {
	routes := map[string]struct{}{}
	for key := range transferOperations() {
		method, path, _ := strings.Cut(key, " ")
		routes[method+" "+basePath+path] = struct{}{}
	}
	return routes
})

// exceptRoutes applies mw to every request but those to a listed "METHOD path".
func exceptRoutes(routes map[string]struct{}, mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		applied := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, skip := routes[r.Method+" "+r.URL.Path]; skip {
				next.ServeHTTP(w, r)
				return
			}
			applied.ServeHTTP(w, r)
		})
	}
}

// transferKindOf is the matched operation's kind, if it is a transfer.
func transferKindOf(r *http.Request) (transferKind, bool) {
	rctx := chi.RouteContext(r.Context())
	if rctx == nil {
		return "", false
	}
	pattern := strings.TrimPrefix(rctx.RoutePattern(), basePath)
	kind, ok := transferOperations()[r.Method+" "+pattern]
	return kind, ok
}

// transferLimitsMiddleware is the per-operation middleware that holds a transfer
// route to its limits and passes any other through. It sits inside sessionRequired
// and outside the validator (operationMiddlewaresFor): a caller with no session
// is refused before the cap is weighed, and a body is capped before anything
// reads it.
func transferLimitsMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		limited := map[transferKind]http.Handler{
			transferUpload:   withTransferLimits(transferUpload, next),
			transferDownload: withTransferLimits(transferDownload, next),
			transferFetch:    withTransferLimits(transferFetch, next),
			transferSend:     withTransferLimits(transferSend, next),
			transferRestore:  withTransferLimits(transferRestore, next),
			transferPress:    withTransferLimits(transferPress, next),
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if kind, ok := transferKindOf(r); ok {
				limited[kind].ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// withTransferLimits holds next to the limits of its kind: the body capped, the
// connection's deadlines moved, the handler bounded.
func withTransferLimits(kind transferKind, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l := limitsFor(kind)

		if l.refuseOversizeAtOnce && r.ContentLength > l.bodyMax {
			// Before a byte is read, so the file is never staged and the answer
			// does not depend on how much of it the client sends.
			writeTooLarge(w, "upload_bytes", l.bodyMax)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, l.bodyMax)

		rc := http.NewResponseController(w)
		now := time.Now()
		if l.readDeadline > 0 {
			setDeadline(r, "read", rc.SetReadDeadline(now.Add(l.readDeadline)))
		}
		if l.writeDeadline > 0 {
			setDeadline(r, "write", rc.SetWriteDeadline(now.Add(l.writeDeadline)))
		}

		middleware.Timeout(l.handlerBound)(next).ServeHTTP(w, r)
	})
}

// setDeadline logs a deadline that could not be moved. A writer that supports
// none (a test's recorder) is not a failure; a connection that refused one is
// worth a line, since the route then runs under the server's own deadline.
func setDeadline(r *http.Request, which string, err error) {
	if err == nil || errors.Is(err, http.ErrNotSupported) {
		return
	}
	slog.Warn("transfer deadline not set", "which", which, "path", r.URL.Path, "err", err)
}

// writeTooLarge is BACKUP_TOO_LARGE: which cap and what it is, nothing of the
// file.
func writeTooLarge(w http.ResponseWriter, limit string, maxBytes int64) {
	httperr.Write(w, http.StatusRequestEntityTooLarge, httperr.CodeBackupTooLarge, map[string]any{
		"limit": limit,
		"max":   maxBytes,
	})
}

// streamedBodyAware picks, per request, the validator that reads the body or the
// one that leaves it to the handler. Both are built around next once.
//
// A validator that does not read the body does not check its media type either,
// and the generated decode is more lenient than the contract: Go's
// MultipartReader takes multipart/mixed as well as multipart/form-data. So the
// media type an upload declares is checked here, with the answer the validator
// gives any body of an undeclared type.
func streamedBodyAware(next http.Handler) http.Handler {
	reading := openapiRequestValidator()(next)
	streaming := openapiStreamedBodyValidator()(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kind, ok := transferKindOf(r); ok && limitsFor(kind).streamsBody {
			canonicalMediaType(r.Header)
			if !isFormData(r.Header.Get("Content-Type")) {
				httperr.Write(w, http.StatusBadRequest, httperr.CodeInvalidJSONBody, nil)
				return
			}
			streaming.ServeHTTP(w, r)
			return
		}
		reading.ServeHTTP(w, r)
	})
}

// isFormData reports whether a Content-Type is multipart/form-data with a
// boundary, the one type an upload declares.
func isFormData(contentType string) bool {
	mediaType, params, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "multipart/form-data" && params["boundary"] != ""
}
