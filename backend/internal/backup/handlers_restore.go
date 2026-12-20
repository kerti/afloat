package backup

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The Restore's three operations: inspect an upload, inspect a stored Backup,
// and the Restore itself. The Household and the Member are always the signed-in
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
	case errors.Is(err, ErrUnreadable):
		return code(http.StatusUnprocessableEntity, api.BACKUPUNREADABLE), true
	case errors.Is(err, ErrWrongHousehold):
		return code(http.StatusUnprocessableEntity, api.BACKUPWRONGHOUSEHOLD), true
	case errors.Is(err, ErrTotalsMismatch):
		return code(http.StatusUnprocessableEntity, api.BACKUPTOTALSMISMATCH), true
	case errors.Is(err, ErrUnknownMember):
		return code(http.StatusUnprocessableEntity, api.BACKUPUNKNOWNMEMBER), true
	case errors.Is(err, ErrIDClash):
		return code(http.StatusConflict, api.BACKUPIDCLASH), true
	case errors.Is(err, ErrRetry):
		return code(http.StatusConflict, api.BACKUPRETRY), true
	case errors.Is(err, ErrHandleGone):
		return code(http.StatusNotFound, api.BACKUPHANDLEGONE), true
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
		ExpiresAt: in.ExpiresAt,
		TakenAt:   in.TakenAt,
		Rows: api.RestoreRows{
			Pockets:    count(in.Preview.Pockets),
			Categories: count(in.Preview.Categories),
			Budgets:    count(in.Preview.Budgets),
			Expenses:   count(in.Preview.Expenses),
		},
	}
}

// InspectUploadedBackup stages the file of a multipart upload and answers what a
// Restore of it would change. The body is streamed to the staging file and never
// held: the parts are read in the order the contract says, the passphrase (which
// a plain file ignores) and then the file, and anything after the file is not
// read.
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
			// Sent with a plain file, a passphrase is ignored; read to its end so
			// the next part can be reached, within the contract's own length.
			if sawPassphrase {
				return badBody, nil
			}
			sawPassphrase = true
			if _, err := io.Copy(io.Discard, io.LimitReader(part, 4096)); err != nil {
				return badBody, nil
			}
			continue
		case "file":
			in, err := h.svc.InspectUpload(ctx, who, part)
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
		slog.Error("inspect an uploaded backup", sqlite.ErrAttr(err))
		return api.InspectUploadedBackup500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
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
		slog.Error("inspect a stored backup", sqlite.ErrAttr(err))
		return api.InspectStoredBackup500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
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

	result := h.password.VerifyCurrentPassword(ctx, "restore", user.ID, body.CurrentPassword)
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

	pre, err := h.svc.Restore(ctx, Who{Member: user.ID, Household: user.HouseholdID}, body.Handle)
	if err != nil {
		f, ok := failureOf(err, http.StatusUnprocessableEntity)
		switch {
		case ok && f.status == http.StatusNotFound:
			return api.RestoreBackup404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusConflict:
			return api.RestoreBackup409JSONResponse{ConflictJSONResponse: api.ConflictJSONResponse(f.body)}, nil
		case ok && f.status == http.StatusUnprocessableEntity:
			return api.RestoreBackup422JSONResponse{UnprocessableBackupJSONResponse: api.UnprocessableBackupJSONResponse(f.body)}, nil
		}
		// Never the handle, the file or a row: only the failure's own code.
		slog.Error("restore a backup", sqlite.ErrAttr(err))
		return restoreInternal(), nil
	}
	return api.RestoreBackup200JSONResponse{PreRestoreBackup: wire(pre)}, nil
}

func restoreInternal() api.RestoreBackupResponseObject {
	return api.RestoreBackup500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
