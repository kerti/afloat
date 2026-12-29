// Package system serves the two unauthenticated endpoints the contract tags
// `system`: liveness and the pre-auth provider list.
package system

import (
	"context"
	"log/slog"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
)

// Handlers implements the system half of api.StrictServerInterface.
type Handlers struct {
	q       db.Querier
	version string

	localEnabled     bool
	googleEnabled    bool
	foundingDisabled bool

	offsiteNeedsAttention func() bool
}

type Deps struct {
	Querier          db.Querier
	Version          string
	LocalEnabled     bool
	GoogleEnabled    bool
	FoundingDisabled bool
	// OffsiteNeedsAttention reports an off-site settings file that is there and
	// cannot be used (backup.Offsite.NeedsAttention). nil reports nothing.
	OffsiteNeedsAttention func() bool
}

func New(d Deps) *Handlers {
	return &Handlers{
		q:                d.Querier,
		version:          d.Version,
		localEnabled:     d.LocalEnabled,
		googleEnabled:    d.GoogleEnabled,
		foundingDisabled: d.FoundingDisabled,

		offsiteNeedsAttention: d.OffsiteNeedsAttention,
	}
}

// LocalEnabled reports whether the local provider is configured. GetAuthMethods
// serves it to the client and the httpserver's login-route gate reads it, so
// the two can never disagree (issue #24).
func (h *Handlers) LocalEnabled() bool { return h.localEnabled }

// GetHealth reports whether this instance can serve. It runs a real query
// rather than a bare ping: a pool that is exhausted, or pointed at a database
// this role cannot read, passes a ping and fails here — which is the difference
// between liveness and readiness.
//
// A failure is 503 with status degraded, never an error envelope: a health
// check is consumed by a probe, not by the frontend, and it should say what is
// wrong in the same shape whether or not it is well.
//
// offsite is beside status and never part of it (#428): a broken off-site
// settings file turns off-site off for every Household and the instance still
// serves. It is read after the query, so no connection is held meanwhile.
func (h *Handlers) GetHealth(ctx context.Context, _ api.GetHealthRequestObject) (api.GetHealthResponseObject, error) {
	_, err := h.q.Ping(ctx)

	var offsite *api.HealthOffsite
	if h.offsiteNeedsAttention != nil && h.offsiteNeedsAttention() {
		v := api.HealthOffsiteNeedsAttention
		offsite = &v
	}

	if err != nil {
		slog.Error("health: database unreachable", sqlite.ErrAttr(err))
		return api.GetHealth503JSONResponse{
			Status:  api.Degraded,
			Version: &h.version,
			Offsite: offsite,
		}, nil
	}
	return api.GetHealth200JSONResponse{
		Status:  api.Ok,
		Version: &h.version,
		Offsite: offsite,
	}, nil
}

// GetAuthMethods is the pre-auth config surface: the client reads it before
// rendering a login screen and shows only what is live. Unauthenticated by
// design — it exposes which providers exist, which is not a secret, and the
// alternative is a login page that offers a button that cannot work.
func (h *Handlers) GetAuthMethods(_ context.Context, _ api.GetAuthMethodsRequestObject) (api.GetAuthMethodsResponseObject, error) {
	return api.GetAuthMethods200JSONResponse{
		Local:  h.localEnabled,
		Google: h.googleEnabled,
		// Display only: the commit at the gate is what enforces it.
		FoundingOpen: !h.foundingDisabled,
	}, nil
}
