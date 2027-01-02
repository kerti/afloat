package backup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The off-site settings' four operations (ADR 0007, Off-site storage). The
// Household is always the signed-in User's, from the session and never from the
// request. No answer carries a key, the secret or the passphrase: the wire gets a
// boolean for each, and a failure gets a category.

// offsiteWire is the settings as the API shows them. A Household that has no
// destination is `configured: false` (a Backup passphrase alone is not off-site
// storage), and so is one whose settings file cannot be used: off-site is off
// then, and the list's status line says why.
func offsiteWire(s offsite.Settings) api.OffsiteSettings {
	if !s.HasDestination() {
		return api.OffsiteSettings{}
	}
	return api.OffsiteSettings{
		Configured: true,
		Endpoint:   &s.Endpoint, BucketName: &s.Bucket, Region: &s.Region, PathStyle: &s.PathStyle,
		AccessKeyIdSet: s.AccessKey != "", SecretAccessKeySet: s.SecretKey != "",
	}
}

// GetOffsiteSettings answers the Household's settings without a secret.
func (h *Handlers) GetOffsiteSettings(ctx context.Context, _ api.GetOffsiteSettingsRequestObject) (api.GetOffsiteSettingsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.GetOffsiteSettings401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	s, err := h.svc.Offsite().Settings(user.HouseholdID)
	if err != nil {
		slog.Warn("backup: the off-site settings are unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
	}
	return api.GetOffsiteSettings200JSONResponse(offsiteWire(s)), nil
}

// SaveOffsiteSettings sets or changes the Household's off-site storage. In this
// order, each reachable only if the earlier passed: the body's shape (the
// validator's), the current password, the settings file, the Backup passphrase
// (none is `409 BACKUP_PASSPHRASE_NOT_SET`), then the settings, so a caller
// without the password learns nothing about what a setting would have been
// refused for and nothing is touched.
func (h *Handlers) SaveOffsiteSettings(ctx context.Context, request api.SaveOffsiteSettingsRequestObject) (api.SaveOffsiteSettingsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.SaveOffsiteSettings401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.SaveOffsiteSettings400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "change off-site settings", "offsite_change_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.SaveOffsiteSettings429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.SaveOffsiteSettings403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return saveInternal(), nil
	}

	saved, err := h.svc.Offsite().Save(ctx, user.HouseholdID, SaveInput{
		Endpoint: body.Endpoint, Bucket: body.BucketName, Region: body.Region, PathStyle: body.PathStyle,
		AccessKey: body.AccessKeyId, SecretKey: body.SecretAccessKey,
	}, func() { auth.SecurityEvent(ctx, slog.LevelInfo, "offsite_changed") })
	var field *offsite.FieldError
	var unreachable *UnreachableError
	switch {
	case errors.As(err, &field):
		args := map[string]any{"field": wireField(field.Field), "rule": field.Rule()}
		return api.SaveOffsiteSettings400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.VALIDATION, Args: &args},
		}, nil
	case errors.As(err, &unreachable):
		args := map[string]any{"reason": string(unreachable.Reason)}
		return api.SaveOffsiteSettings502JSONResponse{
			BadGatewayJSONResponse: api.BadGatewayJSONResponse{Code: api.BACKUPOFFSITEUNREACHABLE, Args: &args},
		}, nil
	case errors.Is(err, ErrOffsiteNeedsAttention):
		slog.Warn("backup: a save found the off-site settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.SaveOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSUNREADABLE},
		}, nil
	case errors.Is(err, offsite.ErrSettingsTooLarge):
		slog.Warn("backup: a save of off-site storage was refused, the settings file has no room for it", "household_id", user.HouseholdID)
		return api.SaveOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSFULL},
		}, nil
	case errors.Is(err, ErrOffsiteGenerationTooHigh):
		return api.SaveOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITEGENERATIONTOOHIGH},
		}, nil
	case errors.Is(err, ErrPassphraseNotSet):
		return api.SaveOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPPASSPHRASENOTSET},
		}, nil
	case err != nil:
		slog.Error("save the off-site settings", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return saveInternal(), nil
	}
	return api.SaveOffsiteSettings200JSONResponse(offsiteWire(saved)), nil
}

func saveInternal() api.SaveOffsiteSettingsResponseObject {
	return api.SaveOffsiteSettings500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// wireField is the API's name for a field of the settings file.
func wireField(field string) string {
	switch field {
	case "bucket":
		return "bucket_name"
	case "access_key":
		return "access_key_id"
	case "secret_key":
		return "secret_access_key"
	}
	return field
}

// RemoveOffsiteSettings forgets the Household's destination and stops its uploads;
// the Backup passphrase and its key generation stay. Nothing at the destination
// is touched. The password is checked first, and a
// wrong one changes nothing; removing what is not set is a 204 too.
func (h *Handlers) RemoveOffsiteSettings(ctx context.Context, request api.RemoveOffsiteSettingsRequestObject) (api.RemoveOffsiteSettingsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.RemoveOffsiteSettings401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		return api.RemoveOffsiteSettings400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	result := h.password.VerifyCurrentPassword(ctx, "remove off-site settings", "offsite_change_refused", user.ID, body.CurrentPassword)
	switch result.Outcome {
	case auth.CurrentPasswordThrottled:
		retryAfter := result.RetryAfter
		return api.RemoveOffsiteSettings429JSONResponse{
			TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
				Body:    api.Error{Code: api.TOOMANYATTEMPTS},
				Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
			},
		}, nil
	case auth.CurrentPasswordWrong:
		return api.RemoveOffsiteSettings403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.INVALIDCURRENTPASSWORD},
		}, nil
	case auth.CurrentPasswordUnavailable:
		return removeInternal(), nil
	}

	err := h.svc.Offsite().Remove(user.HouseholdID, func() {
		auth.SecurityEvent(ctx, slog.LevelInfo, "offsite_removed")
	})
	if errors.Is(err, ErrOffsiteNeedsAttention) {
		slog.Warn("backup: a removal found the off-site settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.RemoveOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSUNREADABLE},
		}, nil
	}
	if err != nil {
		slog.Error("remove the off-site settings", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return removeInternal(), nil
	}
	return api.RemoveOffsiteSettings204Response{}, nil
}

func removeInternal() api.RemoveOffsiteSettingsResponseObject {
	return api.RemoveOffsiteSettings500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

// TestOffsiteSettings proves put, get and list against the saved settings. A
// failure is a 200 whose result says which permission failed and in what
// category, never the provider's words. It needs no password: it hands nothing
// over and changes nothing but the one probe.
func (h *Handlers) TestOffsiteSettings(ctx context.Context, _ api.TestOffsiteSettingsRequestObject) (api.TestOffsiteSettingsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.TestOffsiteSettings401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	check, err := h.svc.Offsite().Test(ctx, user.HouseholdID)
	switch {
	case IsOff(err):
		// With the settings file unusable, off-site is off: there are none to try.
		return api.TestOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITENOTSET},
		}, nil
	case errors.Is(err, ErrOffsiteTestRunning):
		return api.TestOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITETESTRUNNING},
		}, nil
	case err != nil:
		slog.Error("test the off-site settings", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.TestOffsiteSettings500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	for name, err := range map[string]error{"put": check.Put, "list": check.List, "get": check.Get} {
		if err != nil {
			logRemoteFailure("test "+name, user.HouseholdID, "", err)
		}
	}
	return api.TestOffsiteSettings200JSONResponse(api.OffsiteTestResult{
		Put: checkWire(check.Put), List: checkWire(check.List), Get: checkWire(check.Get),
	}), nil
}

// checkWire is one check's category as the contract's OffsiteCheck says it.
func checkWire(err error) api.OffsiteCheck {
	if err == nil {
		return api.OffsiteCheckPassed
	}
	return api.OffsiteCheck(offsite.CategoryOf(err))
}

// warnIfUnusable says in the log, for the operator, that a Member's call found the
// settings file unusable: the Member is told only that off-site is not set, so
// the log is where the difference is.
func warnIfUnusable(err error, householdID uuid.UUID) {
	if errors.Is(err, ErrOffsiteNeedsAttention) {
		slog.Warn("backup: off-site is off, the settings file needs attention", "household_id", householdID, sqlite.ErrAttr(err))
	}
}

// ListOffsiteBackups answers the Backups the Household's destination holds, one
// row for each at the highest key generation present. It needs no password: a
// list hands over no Expense. A destination that cannot be reached is a category
// and never the provider's words.
func (h *Handlers) ListOffsiteBackups(ctx context.Context, _ api.ListOffsiteBackupsRequestObject) (api.ListOffsiteBackupsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.ListOffsiteBackups401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	found, err := h.svc.Offsite().ListBackups(ctx, user.HouseholdID)
	var unreachable *UnreachableError
	switch {
	case IsOff(err):
		warnIfUnusable(err, user.HouseholdID)
		return api.ListOffsiteBackups409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITENOTSET},
		}, nil
	case errors.As(err, &unreachable):
		args := map[string]any{"reason": string(unreachable.Reason)}
		return api.ListOffsiteBackups502JSONResponse{
			BadGatewayJSONResponse: api.BadGatewayJSONResponse{Code: api.BACKUPOFFSITEUNREACHABLE, Args: &args},
		}, nil
	case err != nil:
		logUnexpected("list the off-site backups", err, "household_id", user.HouseholdID)
		return api.ListOffsiteBackups500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	out := api.OffsiteBackupList{Items: make([]api.OffsiteBackup, 0, len(found))}
	for _, b := range found {
		out.Items = append(out.Items, api.OffsiteBackup{
			Name:              b.Name.String(),
			Kind:              api.BackupKind(b.Name.Kind),
			TakenAt:           b.Name.TakenAt.Truncate(time.Second),
			SizeBytes:         int(b.Size),
			CurrentPassphrase: b.CurrentPassphrase,
		})
	}
	return api.ListOffsiteBackups200JSONResponse(out), nil
}

// GetOffsiteStatus answers what the uploader remembers of the caller's Household:
// memory only, no settings file and no listing, so a page may poll it. A
// Household with nothing to say, which includes one with no off-site storage set
// and one whose settings file cannot be read, gets the blank answer.
func (h *Handlers) GetOffsiteStatus(ctx context.Context, _ api.GetOffsiteStatusRequestObject) (api.GetOffsiteStatusResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.GetOffsiteStatus401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	live := h.svc.Offsite().Live(user.HouseholdID)
	out := api.OffsiteStatus{Running: live.Running, Pending: live.Pending}
	if b := live.Button; b != nil {
		button := api.OffsiteButton{Result: api.OffsiteButtonResult(b.Result), At: wireInstant(b.At)}
		if b.Result == ButtonFailed {
			category := api.OffsiteCategory(b.Category)
			button.Category = &category
		}
		out.Button = &button
	}
	if !live.LastOffsiteAt.IsZero() {
		at := wireInstant(live.LastOffsiteAt)
		out.LastOffsiteAt = &at
	}
	if f := live.Failure; f != nil {
		out.Failure = &api.OffsiteFailure{Category: api.OffsiteCategory(f.Category), Since: wireInstant(f.Since), At: wireInstant(f.At)}
	}
	return api.GetOffsiteStatus200JSONResponse(out), nil
}

// wireInstant is an instant as the contract's date-time carries it: UTC, to the
// whole second, like every other instant of the Backups' and mail routes. For an
// answer only: what is stored or compared keeps its milliseconds.
func wireInstant(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }
