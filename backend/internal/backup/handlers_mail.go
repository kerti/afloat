package backup

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The signed-in Member's own mail settings (ADR 0009, #378; L1 to L5): GET and
// PUT /me/mail, and Send a Backup now (#380, P2). Only the caller's, from the
// session: no User id and no address is read from the request, and every query
// filters the Household in SQL.

func mailWire(m MailSettings) api.MailSettings {
	out := api.MailSettings{BackupAlerts: m.BackupAlerts, BackupsByMail: api.BackupsByMail(m.BackupsByMail)}
	if !m.LastMailedAt.IsZero() {
		at := wireInstant(m.LastMailedAt)
		out.LastMailedAt = &at
	}
	if m.LastFailure != nil {
		out.LastFailure = &api.MailFailure{Code: m.LastFailure.Code, At: wireInstant(m.LastFailure.At)}
	}
	return out
}

// GetMyMailSettings answers the caller's settings and marks, the defaults for a
// Member with no row. 409 MAIL_NOT_ENABLED while the instance sends no mail.
func (h *Handlers) GetMyMailSettings(ctx context.Context, _ api.GetMyMailSettingsRequestObject) (api.GetMyMailSettingsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.GetMyMailSettings401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	if !h.mailEnabled {
		return api.GetMyMailSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.MAILNOTENABLED},
		}, nil
	}
	m, err := h.svc.MailSettings(ctx, user.HouseholdID, user.ID)
	if err != nil {
		slog.Error("read mail settings", sqlite.ErrAttr(err))
		return api.GetMyMailSettings500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	return api.GetMyMailSettings200JSONResponse(mailWire(m)), nil
}

// SetMyMailSettings writes the caller's two settings. In this order, each
// reachable only if the earlier passed: the body's shape (the validator's),
// MAIL_NOT_ENABLED (a fact about the instance, so it never spends an attempt at
// the password), the current password when Backups by mail goes from off to on,
// then the state: an unreadable settings file, then a Household with no Backup
// passphrase. A refusal writes nothing.
func (h *Handlers) SetMyMailSettings(ctx context.Context, request api.SetMyMailSettingsRequestObject) (api.SetMyMailSettingsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.SetMyMailSettings401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.SetMyMailSettings400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}
	if !h.mailEnabled {
		return api.SetMyMailSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.MAILNOTENABLED},
		}, nil
	}
	in := MailInput{BackupAlerts: body.BackupAlerts, BackupsByMail: MailMode(body.BackupsByMail)}

	needs, err := h.svc.MailNeedsPassword(ctx, user.HouseholdID, user.ID, in.BackupsByMail)
	if err != nil {
		slog.Error("set mail settings: read the current mode", sqlite.ErrAttr(err))
		return setMailInternal(), nil
	}
	verified := false
	if needs {
		if body.CurrentPassword == nil || *body.CurrentPassword == "" {
			return mailPasswordRequired(), nil
		}
		result := h.password.VerifyCurrentPassword(ctx, "turn on Backups by mail", "backups_by_mail_change_refused", user.ID, *body.CurrentPassword)
		switch result.Outcome {
		case auth.CurrentPasswordThrottled:
			retryAfter := result.RetryAfter
			return api.SetMyMailSettings429JSONResponse{
				TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
					Body:    api.Error{Code: api.TOOMANYATTEMPTS},
					Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
				},
			}, nil
		case auth.CurrentPasswordWrong:
			return api.SetMyMailSettings403JSONResponse{
				ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
			}, nil
		case auth.CurrentPasswordUnavailable:
			return setMailInternal(), nil
		}
		verified = true
	}

	m, err := h.svc.SetMailSettings(ctx, user.HouseholdID, user.ID, in, verified, func() {
		auth.SecurityEvent(ctx, slog.LevelInfo, "backups_by_mail_turned_on", "mode", string(in.BackupsByMail))
	})
	switch {
	case errors.Is(err, ErrMailPasswordRequired):
		// The mode changed under the request between the question and the write.
		return mailPasswordRequired(), nil
	case errors.Is(err, ErrOffsiteNeedsAttention):
		slog.Warn("backup: turning on Backups by mail found the settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.SetMyMailSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSUNREADABLE},
		}, nil
	case errors.Is(err, ErrBackupsByMailNeedsPassphrase):
		return api.SetMyMailSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPSBYMAILNEEDSPASSPHRASE},
		}, nil
	case err != nil:
		slog.Error("set mail settings", sqlite.ErrAttr(err))
		return setMailInternal(), nil
	}
	return api.SetMyMailSettings200JSONResponse(mailWire(m)), nil
}

func mailPasswordRequired() api.SetMyMailSettingsResponseObject {
	args := map[string]any{"field": "current_password", "rule": "required"}
	return api.SetMyMailSettings400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.VALIDATION, Args: &args},
	}
}

func setMailInternal() api.SetMyMailSettingsResponseObject {
	return api.SetMyMailSettings500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// SendMyBackupNow mails the newest Backup to the caller and answers once the
// mail server has taken it (P2). In this order, each reachable only if the
// earlier passed: the body's shape (the validator's), MAIL_NOT_ENABLED, the
// current password, then the wait for a send in flight, the Household's state
// and the send (SendNow).
func (h *Handlers) SendMyBackupNow(ctx context.Context, request api.SendMyBackupNowRequestObject) (api.SendMyBackupNowResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.SendMyBackupNow401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.SendMyBackupNow400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}
	if !h.mailEnabled {
		return sendNowConflict(api.MAILNOTENABLED), nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "send a Backup now", "send_now_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		return sendNowLater(api.TOOMANYATTEMPTS, result.RetryAfter), nil
	case auth.CurrentPasswordWrong:
		return api.SendMyBackupNow403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return sendNowInternal(), nil
	}

	sent, err := h.svc.SendNow(ctx, user.HouseholdID, user.ID)
	var tooSoon *SendNowTooSoonError
	var failed *SendNowFailedError
	switch {
	case errors.Is(err, ErrSendNowInProgress):
		return sendNowConflict(api.SENDNOWINPROGRESS), nil
	case errors.Is(err, ErrOffsiteNeedsAttention):
		slog.Warn("backup: Send a Backup now found the settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return sendNowConflict(api.BACKUPOFFSITESETTINGSUNREADABLE), nil
	case errors.Is(err, ErrSendNowNeedsPassphrase):
		return sendNowConflict(api.SENDNOWNEEDSPASSPHRASE), nil
	case errors.Is(err, ErrSendNowNoBackup):
		return sendNowConflict(api.SENDNOWNOBACKUP), nil
	case errors.As(err, &tooSoon):
		return sendNowLater(api.SENDNOWTOOSOON, tooSoon.RetryAfter), nil
	case errors.As(err, &failed):
		args := map[string]any{"reason": failed.Reason}
		return api.SendMyBackupNow502JSONResponse{
			BadGatewayJSONResponse: api.BadGatewayJSONResponse{Code: api.SENDNOWFAILED, Args: &args},
		}, nil
	case err != nil:
		slog.Error("Send a Backup now", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return sendNowInternal(), nil
	}
	m := mailWire(sent.Settings)
	return api.SendMyBackupNow200JSONResponse{
		Attached: sent.Attached, BackupAlerts: m.BackupAlerts, BackupsByMail: m.BackupsByMail,
		LastMailedAt: m.LastMailedAt, LastFailure: m.LastFailure,
	}, nil
}

func sendNowConflict(code api.ErrorCode) api.SendMyBackupNowResponseObject {
	return api.SendMyBackupNow409JSONResponse{ConflictJSONResponse: api.ConflictJSONResponse{Code: code}}
}

func sendNowLater(code api.ErrorCode, retryAfter int) api.SendMyBackupNowResponseObject {
	return api.SendMyBackupNow429JSONResponse{
		TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
			Body:    api.Error{Code: code},
			Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
		},
	}
}

func sendNowInternal() api.SendMyBackupNowResponseObject {
	return api.SendMyBackupNow500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
