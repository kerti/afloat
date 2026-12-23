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

// The off-site settings' four operations (ADR 0007, Off-site storage). The
// Household is always the signed-in User's, from the session and never from the
// request. No answer carries a key, the secret or the passphrase: the wire gets a
// boolean for each, and a failure gets a category.

// offsiteWire is the settings as the API shows them. A Household that has none
// is `configured: false`, and so is one whose settings file cannot be used:
// off-site is off then, and the list's status line says why.
func offsiteWire(s offsite.Settings) api.OffsiteSettings {
	if s.IsEmpty() {
		return api.OffsiteSettings{}
	}
	return api.OffsiteSettings{
		Configured: true,
		Endpoint:   &s.Endpoint, BucketName: &s.Bucket, Region: &s.Region, PathStyle: &s.PathStyle,
		AccessKeyIdSet: s.AccessKey != "", SecretAccessKeySet: s.SecretKey != "", PassphraseSet: s.Passphrase != "",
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
// validator's), the current password, then the settings, so a caller without the
// password learns nothing about what a setting would have been refused for and
// nothing is touched.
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

	result := h.password.VerifyCurrentPassword(ctx, "change off-site settings", user.ID, body.CurrentPassword)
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
		AccessKey: body.AccessKeyId, SecretKey: body.SecretAccessKey, Passphrase: body.Passphrase,
	})
	var field *offsite.FieldError
	var unreachable *UnreachableError
	switch {
	case errors.As(err, &field):
		args := map[string]any{"field": wireField(field.Field), "rule": field.Rule()}
		return api.SaveOffsiteSettings400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.VALIDATION, Args: &args},
		}, nil
	case errors.As(err, &unreachable):
		args := map[string]any{"reason": unreachable.Reason}
		return api.SaveOffsiteSettings502JSONResponse{
			BadGatewayJSONResponse: api.BadGatewayJSONResponse{Code: api.BACKUPOFFSITEUNREACHABLE, Args: &args},
		}, nil
	case errors.Is(err, ErrOffsiteNeedsAttention):
		slog.Warn("backup: a save found the off-site settings file unusable", "household_id", user.HouseholdID, sqlite.ErrAttr(err))
		return api.SaveOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITESETTINGSUNREADABLE},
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

// RemoveOffsiteSettings forgets the Household's settings and stops its uploads.
// Nothing at the destination is touched. The password is checked first, and a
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

	result := h.password.VerifyCurrentPassword(ctx, "remove off-site settings", user.ID, body.CurrentPassword)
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

	err := h.svc.Offsite().Remove(user.HouseholdID)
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
	case errors.Is(err, ErrOffsiteNotSet), errors.Is(err, ErrOffsiteNeedsAttention):
		// With the settings file unusable, off-site is off: there are none to try.
		return api.TestOffsiteSettings409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.BACKUPOFFSITENOTSET},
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
		return api.Passed
	}
	switch ReasonOf(err) {
	case ReasonUnreachable:
		return api.Unreachable
	case ReasonAddressRefused:
		return api.AddressRefused
	case ReasonDenied:
		return api.Denied
	case ReasonMissing:
		return api.Missing
	}
	return api.Failed
}
