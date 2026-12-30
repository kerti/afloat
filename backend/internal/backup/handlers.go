package backup

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// PasswordVerifier is the current-password gate (auth.Handlers.VerifyCurrentPassword):
// one function and one backoff key for every operation that asks for the
// password, so the routes cannot multiply the guesses (ADR 0007, O9).
type PasswordVerifier interface {
	VerifyCurrentPassword(ctx context.Context, op, refusedEvent string, userID uuid.UUID, password string) auth.CurrentPasswordResult
}

// SessionRenewer replaces the session a Restore was asked with
// (auth.Handlers.RenewSession): the sign-in rules are auth's.
type SessionRenewer interface {
	RenewSession(ctx context.Context, userID uuid.UUID, sessionID string) (*http.Cookie, error)
}

// Handlers implements the local-Backup half of api.StrictServerInterface: the
// list, Take now and the download. The Household is always the signed-in User's,
// from the session and never from the request, and a request's Backup name is
// only ever compared against that Household's own listed names.
type Handlers struct {
	svc      *Service
	password PasswordVerifier
	sessions SessionRenewer
	// mailEnabled is whether the instance sends mail (ADR 0009): the operator has
	// set an SMTP host. While it is false the mail settings are not there to read
	// or write (409 MAIL_NOT_ENABLED), the same fact GET /me reports.
	mailEnabled bool
}

// HandlerOption configures Handlers.
type HandlerOption func(*Handlers)

// WithMailEnabled says whether the instance sends mail. The demo passes false
// whatever is configured, as it does to the auth handlers (#223).
func WithMailEnabled(enabled bool) HandlerOption {
	return func(h *Handlers) { h.mailEnabled = enabled }
}

func NewHandlers(svc *Service, password PasswordVerifier, sessions SessionRenewer, opts ...HandlerOption) *Handlers {
	h := &Handlers{svc: svc, password: password, sessions: sessions}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// ListBackups answers the Household's Backups, newest first, the status line's
// instants and the offer to undo the last Restore. The list is read from the
// files' names alone, with no password, because a list hands over no Expense
// (ADR 0007, D2); only the offer, and only while there is a record of a Restore,
// reads the Household's rows (UndoOffer). The off-site
// labels and the status line are the uploader's memory: until this process has
// listed the Household's destination every Backup reads "server" and the instant
// is omitted, so the label never claims a copy this process has not seen.
func (h *Handlers) ListBackups(ctx context.Context, _ api.ListBackupsRequestObject) (api.ListBackupsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.ListBackups401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	// The offer first, so that the Backup it names is in the list read after it.
	offer, offered := h.svc.UndoOffer(ctx, Who{Member: user.ID, Household: user.HouseholdID})
	entries, err := h.svc.List(user.HouseholdID)
	if err != nil {
		slog.Error("list backups", sqlite.ErrAttr(err))
		return api.ListBackups500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	status := h.svc.Offsite().Status(user.HouseholdID)
	out := api.BackupList{Items: make([]api.Backup, 0, len(entries)), OffsiteState: api.OffsiteState(status.State)}
	for _, e := range entries {
		b := wireAt(e, status)
		out.Items = append(out.Items, b)
		if offered && b.Name == offer.Name {
			out.Undo = &api.RestoreUndo{Name: offer.Name, TakenAt: offer.TakenAt, RestoredAt: wireInstant(offer.RestoredAt)}
		}
	}
	if at, ok := Status(entries, h.svc.now()); ok {
		out.LastBackupAt = &at
	}
	return api.ListBackups200JSONResponse(out), nil
}

// TakeBackup is Take a Backup now: a manual Backup, or, on a Household whose rows
// are those of the newest Backup that is not pre-restore, no new file and that
// Backup in a 200. A Household over the writer's caps cannot be backed up. The
// scheduler's goroutine writes it, and the request waits (press).
func (h *Handlers) TakeBackup(ctx context.Context, _ api.TakeBackupRequestObject) (api.TakeBackupResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.TakeBackup401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	v, err := h.svc.press(ctx, user.HouseholdID)
	var tooLarge *TooLargeError
	switch {
	case errors.As(err, &tooLarge):
		args := map[string]any{"limit": tooLarge.Limit, "max": tooLarge.Max}
		return api.TakeBackup422JSONResponse(api.Error{Code: api.BACKUPTOOLARGE, Args: &args}), nil
	case err != nil:
		slog.Error("take a backup", sqlite.ErrAttr(err))
		return api.TakeBackup500JSONResponse{InternalErrorJSONResponse: serverFault(err)}, nil
	}
	// The one the list would give, so that an unchanged Household is told of a
	// copy the destination holds too (#418).
	b := wireAt(v.entry, v.offsite)
	if v.created {
		return api.TakeBackup201JSONResponse(b), nil
	}
	return api.TakeBackup200JSONResponse(b), nil
}

// DownloadBackup answers one of the Household's Backups, byte for byte as it lies
// on the volume. In this order, each reachable only if the earlier passed: the
// body's shape (the validator's), the current password, then the name. The
// password is checked before any file is opened, so a caller without it learns
// nothing about which names exist, and a name only selects among the
// Household's own listed Backups by exact match.
func (h *Handlers) DownloadBackup(ctx context.Context, request api.DownloadBackupRequestObject) (api.DownloadBackupResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.DownloadBackup401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.DownloadBackup400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "download backup", "backup_download_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.DownloadBackup429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.DownloadBackup403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return downloadInternal(), nil
	}

	f, entry, err := h.svc.Open(user.HouseholdID, body.Name)
	switch {
	case errors.Is(err, ErrNotFound):
		return api.DownloadBackup404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	case err != nil:
		slog.Error("download a backup", sqlite.ErrAttr(err))
		return downloadInternal(), nil
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		slog.Error("download a backup: stat", sqlite.ErrAttr(err))
		return downloadInternal(), nil
	}
	// Logged as the download starts, not once it has been sent: a transfer that
	// breaks part-way has already handed over what it sent, and nothing tells the
	// server how much of it arrived. The name holds ids, a time and a hash.
	auth.SecurityEvent(ctx, slog.LevelInfo, "backup_downloaded", "name", entry.FileName())
	// The name is the app's own, matched against the pattern the contract
	// declares: nothing in it needs quoting.
	disposition := `attachment; filename="` + entry.FileName() + `"`
	return api.DownloadBackup200ApplicationgzipResponse{
		// The response closes it once it has been streamed to the client.
		Body:          f,
		ContentLength: info.Size(),
		Headers:       api.DownloadBackup200ResponseHeaders{ContentDisposition: &disposition},
	}, nil
}

func downloadInternal() api.DownloadBackupResponseObject {
	return api.DownloadBackup500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// serverFault is the 500 of a backup route: BACKUP_WRITE_FAILED for a file the
// volume did not take, which whoever runs the server can put right, and INTERNAL
// for every other fault (#418). The caller logs err.
func serverFault(err error) api.InternalErrorJSONResponse {
	if errors.Is(err, ErrWriteFailed) {
		return api.InternalErrorJSONResponse{Code: api.BACKUPWRITEFAILED}
	}
	return api.InternalErrorJSONResponse{Code: api.INTERNAL}
}

// wireAt is wire with where the Backup lives, as far as the uploader has seen.
func wireAt(e Entry, status OffsiteStatus) api.Backup {
	b := wire(e)
	if status.Holds(e) {
		b.Location = api.ServerAndOffsite
	}
	return b
}

// wire is a Backup read from its name and its size, on this server. It is enough
// for a pre-restore one, which is never uploaded; any other goes through wireAt.
func wire(e Entry) api.Backup {
	kind := api.BackupKind(e.Name.Kind)
	return api.Backup{
		Name:          e.FileName(),
		Kind:          kind,
		TakenAt:       e.Name.TakenAt.Truncate(time.Second),
		FormatVersion: e.Name.FormatVersion,
		SizeBytes:     int(e.Size),
		Location:      api.Server,
	}
}
