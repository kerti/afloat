package backup

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The Restore's operations: inspect an upload, inspect a stored Backup, the
// Restore itself and the undo of the last one. The Household and the Member are always the signed-in
// User's, from the session; the file's household_id is looked at only to be
// compared with it (ADR 0007, G1, G3).

// failure is a refusal as the wire says it: a status and the envelope. None of
// them carries a row's content or another Household's id.
type failure struct {
	status int
	body   api.Error
}

func code(status int, c api.ErrorCode) failure { return failure{status, api.Error{Code: c}} }

// failureOf maps what the service refused to its answer. A cap is a 413 where
// the body is the request's (an upload) and a 422 where it is not (a stored file,
// or the Household's own rows that the pre-restore Backup cannot hold), as the
// contract says. ok is false for an error that is the server's own.
func failureOf(err error, tooLargeStatus int) (failure, bool) {
	var tooLarge *TooLargeError
	var tooNew *FormatTooNewError
	var body *http.MaxBytesError
	var source *SourceError
	switch {
	case errors.As(err, &tooNew):
		args := map[string]any{"format_version": tooNew.Version, "supported_format_version": tooNew.Supported}
		return failure{http.StatusUnprocessableEntity, api.Error{Code: api.BACKUPFORMATTOONEW, Args: &args}}, true
	case errors.As(err, &tooLarge):
		args := map[string]any{"limit": tooLarge.Limit, "max": tooLarge.Max}
		return failure{tooLargeStatus, api.Error{Code: api.BACKUPTOOLARGE, Args: &args}}, true
	case errors.As(err, &body):
		args := map[string]any{"limit": LimitUploadBytes, "max": body.Limit}
		return failure{http.StatusRequestEntityTooLarge, api.Error{Code: api.BACKUPTOOLARGE, Args: &args}}, true
	case errors.As(err, &source):
		return code(http.StatusBadRequest, api.INVALIDJSONBODY), true
	case errors.Is(err, ErrPassphraseRequired):
		return code(http.StatusUnprocessableEntity, api.BACKUPPASSPHRASEREQUIRED), true
	case errors.Is(err, ErrWrongPassphrase):
		return code(http.StatusUnprocessableEntity, api.BACKUPWRONGPASSPHRASE), true
	case errors.Is(err, ErrWorkFactor):
		return code(http.StatusUnprocessableEntity, api.BACKUPWORKFACTORTOOHIGH), true
	case errors.Is(err, ErrUnreadable):
		// A damaged encrypted file is one of these (ErrDamaged wraps it).
		return code(http.StatusUnprocessableEntity, api.BACKUPUNREADABLE), true
	case errors.Is(err, ErrWrongHousehold):
		return code(http.StatusUnprocessableEntity, api.BACKUPWRONGHOUSEHOLD), true
	case errors.Is(err, ErrTotalsMismatch):
		return code(http.StatusUnprocessableEntity, api.BACKUPTOTALSMISMATCH), true
	case errors.Is(err, ErrUnknownMember):
		return code(http.StatusUnprocessableEntity, api.BACKUPUNKNOWNMEMBER), true
	case errors.Is(err, ErrRestorerNotMember):
		return code(http.StatusUnprocessableEntity, api.BACKUPRESTORERNOTMEMBER), true
	case errors.Is(err, ErrSessionEnded):
		return code(http.StatusUnauthorized, api.UNAUTHORIZED), true
	case errors.Is(err, ErrIDClash):
		return code(http.StatusConflict, api.BACKUPIDCLASH), true
	case errors.Is(err, ErrRetry):
		return code(http.StatusConflict, api.BACKUPRETRY), true
	case errors.Is(err, ErrUndoUnavailable):
		return code(http.StatusGone, api.RESTOREUNDOUNAVAILABLE), true
	case errors.Is(err, ErrHandleGone):
		return code(http.StatusGone, api.BACKUPHANDLEGONE), true
	case errors.Is(err, ErrNotFound):
		return code(http.StatusNotFound, api.NOTFOUND), true
	}
	return failure{}, false
}

func previewWire(in Inspected) api.RestorePreview {
	count := func(c Counts) api.RestoreRowCount {
		return api.RestoreRowCount{Leave: c.Leave, ComeBack: c.ComeBack, Changed: c.Changed}
	}
	return api.RestorePreview{
		Handle:    in.Handle,
		ExpiresAt: wireInstant(in.ExpiresAt),
		TakenAt:   wireInstant(in.TakenAt),
		Rows: api.RestoreRows{
			Pockets:    count(in.Preview.Pockets),
			Categories: count(in.Preview.Categories),
			Budgets:    count(in.Preview.Budgets),
			Expenses:   count(in.Preview.Expenses),
		},
	}
}

// logUnexpected logs what a handler cannot answer as one of its codes and is
// about to answer 500. A request whose own context was cancelled is the client
// leaving (a closed tab, a dropped connection), which is no fault of the
// server's, so it is a Warn and a stream of them is not a stream of errors, as
// login's wait for an Argon2 permit does; a deadline that passed (the transfer
// route's 6 minutes, a decryption that queued behind the one scrypt slot for
// that long) is the server's to log as an Error, as login's is. The text is the
// error's own, never a passphrase, an object or a row.
func logUnexpected(what string, err error, attrs ...any) {
	attrs = append(attrs, sqlite.ErrAttr(err))
	if errors.Is(err, context.Canceled) {
		slog.Warn(what+": client left", attrs...)
		return
	}
	slog.Error(what, attrs...)
}

// passphraseMaxChars is the contract's longest passphrase; passphraseMaxBytes the
// most that many characters can be in bytes (four each), which bounds the read.
const (
	passphraseMaxChars = 1024
	passphraseMaxBytes = 4 * passphraseMaxChars
)

// InspectUploadedBackup stages the file of a multipart upload and answers what a
// Restore of it would change. The body is streamed to the staging file and never
// held: the parts are read in the order the contract says, the passphrase (which
// a plain file ignores, and an encrypted one is opened with, once, and never
// logged or kept) and then the file, and anything after the file is not read.
func (h *Handlers) InspectUploadedBackup(ctx context.Context, request api.InspectUploadedBackupRequestObject) (api.InspectUploadedBackupResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.InspectUploadedBackup401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	who := Who{Member: user.ID, Household: user.HouseholdID}
	badBody := api.InspectUploadedBackup400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
	}
	if request.Body == nil {
		return badBody, nil
	}

	passphrase := ""
	sawPassphrase := false
	for {
		part, err := request.Body.NextPart()
		if err != nil {
			// No file part, or a body that is not the multipart it says it is, is
			// a body that did not decode; one the request's cap cut is the cap.
			var maxBytes *http.MaxBytesError
			if errors.As(err, &maxBytes) {
				f, _ := failureOf(err, http.StatusRequestEntityTooLarge)
				return uploadFailure(f), nil
			}
			return badBody, nil
		}
		switch part.FormName() {
		case "passphrase":
			// Used only if the file turns out to be an encrypted one; a plain file
			// ignores it. Over the contract's 1024 characters it is the refusal
			// the JSON pick gives (ruled 23 Dec 2026, T3), whether or not the file
			// is encrypted: it comes first, so it is judged before the file. The
			// read is bounded at the most 1024 characters can be in bytes, plus one.
			if sawPassphrase {
				return badBody, nil
			}
			sawPassphrase = true
			raw, err := io.ReadAll(io.LimitReader(part, passphraseMaxBytes+1))
			if err != nil {
				return badBody, nil
			}
			if len(raw) > passphraseMaxBytes || utf8.RuneCount(raw) > passphraseMaxChars {
				args := map[string]any{"field": "passphrase", "rule": "max"}
				return api.InspectUploadedBackup400JSONResponse{
					BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.VALIDATION, Args: &args},
				}, nil
			}
			passphrase = string(raw)
			continue
		case "file":
			in, err := h.svc.InspectUploadWith(ctx, who, part, passphrase)
			if err != nil {
				return h.uploadError(err), nil
			}
			return api.InspectUploadedBackup200JSONResponse(previewWire(in)), nil
		default:
			return badBody, nil
		}
	}
}

func (h *Handlers) uploadError(err error) api.InspectUploadedBackupResponseObject {
	f, ok := failureOf(err, http.StatusRequestEntityTooLarge)
	if !ok {
		logUnexpected("inspect an uploaded backup", err)
		return api.InspectUploadedBackup500JSONResponse{
			InternalErrorJSONResponse: serverFault(err),
		}
	}
	return uploadFailure(f)
}

func uploadFailure(f failure) api.InspectUploadedBackupResponseObject {
	switch f.status {
	case http.StatusRequestEntityTooLarge:
		return api.InspectUploadedBackup413JSONResponse{PayloadTooLargeJSONResponse: api.PayloadTooLargeJSONResponse(f.body)}
	case http.StatusUnprocessableEntity:
		return api.InspectUploadedBackup422JSONResponse{UnprocessableBackupJSONResponse: api.UnprocessableBackupJSONResponse(f.body)}
	case http.StatusBadRequest:
		return api.InspectUploadedBackup400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(f.body)}
	}
	return api.InspectUploadedBackup500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// InspectStoredBackup stages one of the Household's own listed Backups, by exact
// name, and answers what a Restore of it would change. It needs no password: it
// changes nothing in the Household.
func (h *Handlers) InspectStoredBackup(ctx context.Context, request api.InspectStoredBackupRequestObject) (api.InspectStoredBackupResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.InspectStoredBackup401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	if request.Body == nil {
		return api.InspectStoredBackup400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}
	in, err := h.svc.InspectStored(ctx, Who{Member: user.ID, Household: user.HouseholdID}, request.Body.Name)
	if err != nil {
		f, ok := failureOf(err, http.StatusUnprocessableEntity)
		switch {
		case ok && f.status == http.StatusNotFound:
			return api.InspectStoredBackup404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusUnprocessableEntity:
			return api.InspectStoredBackup422JSONResponse{UnprocessableBackupJSONResponse: api.UnprocessableBackupJSONResponse(f.body)}, nil
		}
		logUnexpected("inspect a stored backup", err)
		return api.InspectStoredBackup500JSONResponse{
			InternalErrorJSONResponse: serverFault(err),
		}, nil
	}
	return api.InspectStoredBackup200JSONResponse(previewWire(in)), nil
}

// RestoreBackup is the second request: it replaces the Household's rows with the
// staged Backup's. In this order, each reachable only if the earlier passed: the
// body's shape (the validator's), the current password, then the handle. The
// password comes before the pre-restore Backup or any other write (D2), and a
// wrong one writes nothing.
func (h *Handlers) RestoreBackup(ctx context.Context, request api.RestoreBackupRequestObject) (api.RestoreBackupResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.RestoreBackup401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.RestoreBackup400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "restore", "restore_confirm_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.RestoreBackup429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.RestoreBackup403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return restoreInternal(), nil
	}

	// A client that left before its password was accepted starts nothing.
	if err := ctx.Err(); err != nil {
		logUnexpected("restore a backup", err)
		return restoreInternal(), nil
	}
	client := ctx
	ctx, cancel := outlivingTheClient(ctx)
	defer cancel()

	who := Who{Member: user.ID, Household: user.HouseholdID, Session: auth.SessionID(ctx)}
	pre, err := h.svc.Restore(ctx, who, body.Handle)
	if err != nil {
		f, ok := failureOf(err, http.StatusUnprocessableEntity)
		switch {
		case ok && f.status == http.StatusUnauthorized:
			return api.RestoreBackup401JSONResponse{UnauthorizedJSONResponse: api.UnauthorizedJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusConflict:
			return api.RestoreBackup409JSONResponse{ConflictJSONResponse: api.ConflictJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusGone:
			return api.RestoreBackup410JSONResponse{GoneJSONResponse: api.GoneJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusUnprocessableEntity:
			return api.RestoreBackup422JSONResponse{UnprocessableBackupJSONResponse: api.UnprocessableBackupJSONResponse(f.body)}, nil
		}
		// Never the handle, the file or a row: only the failure's own code.
		logUnexpected("restore a backup", err)
		return api.RestoreBackup500JSONResponse{InternalErrorJSONResponse: serverFault(err)}, nil
	}
	// The rows are replaced, whether or not anybody is left to read the answer.
	auth.SecurityEvent(ctx, slog.LevelWarn, "restore_confirmed")
	return api.RestoreBackup200JSONResponse{
		Body:    api.RestoreResult{PreRestoreBackup: wire(pre)},
		Headers: api.RestoreBackup200ResponseHeaders{SetCookie: h.renewedSession(ctx, client, "restore a backup", who)},
	}, nil
}

// outlivingTheClient is ctx for the work of a Restore or an undo whose password
// was accepted: it runs to the end even if the client goes, a closed page, a lost
// connection or a proxy that gives up (ruled by the maintainer, 27 Dec 2026,
// #408). The Member confirmed it with their password, and whether it happens must
// not turn on the connection lasting: a large Restore behind a short proxy
// timeout would otherwise roll back at every try. It keeps ctx's deadline, which
// on these routes is TransferHandlerBound from the request's start, so it is not
// unbounded; the transaction has RestoreDeadline of its own.
func outlivingTheClient(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(TransferHandlerBound)
	}
	return context.WithDeadline(context.WithoutCancel(ctx), deadline)
}

// renewedSession replaces the restorer's session once the Restore has committed,
// and is the Set-Cookie of the new one. The Restore stands whatever happens here
// (#406): a failure is logged, sets no cookie and leaves the old session as it
// was.
//
// As the password change's (auth.ChangeLocalPassword): the generated response
// writes it with Header().Set, which replaces any refreshed-cookie header the
// session middleware added for the OLD token on a session past half its life.
// The client must end up holding this one.
//
// client is the request's own context. Cancelled, the client has gone and nobody
// would receive the new token, so the old one stays good (#416). A deadline that
// passed is not a client that left.
func (h *Handlers) renewedSession(ctx, client context.Context, what string, who Who) *string {
	if errors.Is(client.Err(), context.Canceled) {
		return nil
	}
	cookie, err := h.sessions.RenewSession(ctx, who.Member, who.Session)
	if err != nil {
		slog.Warn(what+": the session was not renewed", sqlite.ErrAttr(err))
		return nil
	}
	set := cookie.String()
	return &set
}

func restoreInternal() api.RestoreBackupResponseObject {
	return api.RestoreBackup500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// UndoRestore restores the pre-restore Backup of the Household's last Restore. In
// this order, as RestoreBackup: the body's shape, the current password on the
// same throttle, then whether there is still a Restore to undo.
func (h *Handlers) UndoRestore(ctx context.Context, request api.UndoRestoreRequestObject) (api.UndoRestoreResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.UndoRestore401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.UndoRestore400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "undo restore", "restore_undo_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.UndoRestore429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.UndoRestore403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return undoInternal(), nil
	}

	// As RestoreBackup.
	if err := ctx.Err(); err != nil {
		logUnexpected("undo a restore", err)
		return undoInternal(), nil
	}
	client := ctx
	ctx, cancel := outlivingTheClient(ctx)
	defer cancel()

	who := Who{Member: user.ID, Household: user.HouseholdID, Session: auth.SessionID(ctx)}
	pre, err := h.svc.UndoRestore(ctx, who, body.Name)
	if err != nil {
		f, ok := failureOf(err, http.StatusUnprocessableEntity)
		switch {
		case ok && f.status == http.StatusUnauthorized:
			return api.UndoRestore401JSONResponse{UnauthorizedJSONResponse: api.UnauthorizedJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusConflict:
			return api.UndoRestore409JSONResponse{ConflictJSONResponse: api.ConflictJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusGone:
			return api.UndoRestore410JSONResponse{GoneJSONResponse: api.GoneJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusUnprocessableEntity:
			return api.UndoRestore422JSONResponse{UnprocessableBackupJSONResponse: api.UnprocessableBackupJSONResponse(f.body)}, nil
		}
		// Never the file or a row: only the failure's own text.
		logUnexpected("undo a restore", err)
		return api.UndoRestore500JSONResponse{InternalErrorJSONResponse: serverFault(err)}, nil
	}
	auth.SecurityEvent(ctx, slog.LevelWarn, "restore_undone")
	return api.UndoRestore200JSONResponse{
		Body:    api.RestoreResult{PreRestoreBackup: wire(pre)},
		Headers: api.UndoRestore200ResponseHeaders{SetCookie: h.renewedSession(ctx, client, "undo a restore", who)},
	}, nil
}

func undoInternal() api.UndoRestoreResponseObject {
	return api.UndoRestore500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// InspectOffsiteBackup stages one of the Household's Backups from its off-site
// storage and answers what a Restore of it would change. It needs no password, as
// the other two inspects need none: it changes nothing in the Household. The
// passphrase of the body, when there is one, is used once and kept nowhere.
func (h *Handlers) InspectOffsiteBackup(ctx context.Context, request api.InspectOffsiteBackupRequestObject) (api.InspectOffsiteBackupResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.InspectOffsiteBackup401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	if request.Body == nil {
		return api.InspectOffsiteBackup400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}
	in, err := h.svc.InspectOffsite(ctx, Who{Member: user.ID, Household: user.HouseholdID}, request.Body.Name, request.Body.Passphrase)
	if err == nil {
		return api.InspectOffsiteBackup200JSONResponse(previewWire(in)), nil
	}

	var unreachable *UnreachableError
	switch {
	case IsOff(err):
		warnIfUnusable(err, user.HouseholdID)
		return api.InspectOffsiteBackup409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITENOTSET},
		}, nil
	case errors.As(err, &unreachable):
		args := map[string]any{"reason": string(unreachable.Reason)}
		return api.InspectOffsiteBackup502JSONResponse{
			BadGatewayJSONResponse: api.BadGatewayJSONResponse{Code: api.BACKUPOFFSITEUNREACHABLE, Args: &args},
		}, nil
	}
	f, ok := failureOf(err, http.StatusRequestEntityTooLarge)
	switch {
	case ok && f.status == http.StatusNotFound:
		return api.InspectOffsiteBackup404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(f.body)}, nil
	case ok && f.status == http.StatusRequestEntityTooLarge:
		return api.InspectOffsiteBackup413JSONResponse{PayloadTooLargeJSONResponse: api.PayloadTooLargeJSONResponse(f.body)}, nil
	case ok && f.status == http.StatusUnprocessableEntity:
		return api.InspectOffsiteBackup422JSONResponse{UnprocessableBackupJSONResponse: api.UnprocessableBackupJSONResponse(f.body)}, nil
	}
	// Never the passphrase, the object or a row: only the failure's own text,
	// which holds none of them.
	logUnexpected("inspect an off-site backup", err)
	return api.InspectOffsiteBackup500JSONResponse{
		InternalErrorJSONResponse: serverFault(err),
	}, nil
}
