package backup

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The Household's Backup passphrase (ADR 0009, #377), a resource of its own
// beside off-site storage. Like the off-site writes, a set and a clear are
// confirmed with the current password, checked and throttled on the one
// `current-password:<user id>` key. No answer carries the passphrase: the wire
// gets whether it is set and the key generation.

func passphraseWire(st PassphraseState) api.BackupPassphrase {
	return api.BackupPassphrase{Set: st.Set, KeyGeneration: st.KeyGeneration}
}

// GetBackupPassphrase answers whether the Household has a Backup passphrase and
// its key generation. A settings file that cannot be used is the blank answer, as
// GET /offsite's is `configured: false`: the list's status line says why.
func (h *Handlers) GetBackupPassphrase(ctx context.Context, _ api.GetBackupPassphraseRequestObject) (api.GetBackupPassphraseResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.GetBackupPassphrase401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	st, err := h.svc.Offsite().Passphrase(user.HouseholdID)
	if err != nil {
		slog.Warn("backup: the Backup passphrase cannot be read, the settings file is unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
	}
	return api.GetBackupPassphrase200JSONResponse(passphraseWire(st)), nil
}

// SetBackupPassphrase sets or changes the Household's Backup passphrase. In this
// order, each reachable only if the earlier passed: the body's shape (the
// validator's), the current password, the settings file, then the passphrase's
// rules.
func (h *Handlers) SetBackupPassphrase(ctx context.Context, request api.SetBackupPassphraseRequestObject) (api.SetBackupPassphraseResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.SetBackupPassphrase401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.SetBackupPassphrase400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "set the Backup passphrase", "backup_passphrase_change_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.SetBackupPassphrase429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.SetBackupPassphrase403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return setPassphraseInternal(), nil
	}

	st, err := h.svc.Offsite().SetPassphrase(ctx, user.HouseholdID, body.Passphrase, func() {
		auth.SecurityEvent(ctx, slog.LevelInfo, "backup_passphrase_changed")
	})
	var field *offsite.FieldError
	switch {
	case errors.As(err, &field):
		args := map[string]any{"field": wireField(field.Field), "rule": field.Rule()}
		return api.SetBackupPassphrase400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.VALIDATION, Args: &args},
		}, nil
	case errors.Is(err, ErrOffsiteNeedsAttention):
		slog.Warn("backup: a set of the Backup passphrase found the settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.SetBackupPassphrase409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSUNREADABLE},
		}, nil
	case errors.Is(err, offsite.ErrSettingsTooLarge):
		slog.Warn("backup: a set of the Backup passphrase was refused, the settings file has no room for it", "household_id", user.HouseholdID)
		return api.SetBackupPassphrase409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSFULL},
		}, nil
	case err != nil:
		slog.Error("set the Backup passphrase", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return setPassphraseInternal(), nil
	}
	return api.SetBackupPassphrase200JSONResponse(passphraseWire(st)), nil
}

func setPassphraseInternal() api.SetBackupPassphraseResponseObject {
	return api.SetBackupPassphrase500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// ClearBackupPassphrase forgets the Household's Backup passphrase and keeps its
// key generation. The password is checked first, and a wrong one changes
// nothing; clearing what is not set is a 204 too. The refusals follow it in the
// order of ClearPassphrase: the file, off-site storage, then mail.
func (h *Handlers) ClearBackupPassphrase(ctx context.Context, request api.ClearBackupPassphraseRequestObject) (api.ClearBackupPassphraseResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.ClearBackupPassphrase401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.ClearBackupPassphrase400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "clear the Backup passphrase", "backup_passphrase_change_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.ClearBackupPassphrase429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.ClearBackupPassphrase403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return clearPassphraseInternal(), nil
	}

	err := h.svc.Offsite().ClearPassphrase(ctx, user.HouseholdID, h.mailEnabled, func() {
		auth.SecurityEvent(ctx, slog.LevelInfo, "backup_passphrase_cleared")
	})
	switch {
	case errors.Is(err, ErrOffsiteNeedsAttention):
		slog.Warn("backup: a clear of the Backup passphrase found the settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.ClearBackupPassphrase409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSUNREADABLE},
		}, nil
	case errors.Is(err, ErrPassphraseUsedByOffsite):
		return api.ClearBackupPassphrase409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPPASSPHRASEUSEDBYOFFSITE},
		}, nil
	case errors.Is(err, ErrPassphraseUsedByMail):
		return api.ClearBackupPassphrase409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPPASSPHRASEUSEDBYMAIL},
		}, nil
	case err != nil:
		slog.Error("clear the Backup passphrase", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return clearPassphraseInternal(), nil
	}
	return api.ClearBackupPassphrase204Response{}, nil
}

func clearPassphraseInternal() api.ClearBackupPassphraseResponseObject {
	return api.ClearBackupPassphrase500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
