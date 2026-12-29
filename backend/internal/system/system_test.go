package system

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
)

// fakeQuerier stands in for the generated db.Querier. Only Ping is exercised
// here; the rest of the interface is satisfied by the embedded nil, which
// panics if anything reaches for it — a louder failure than a zero value.
type fakeQuerier struct {
	db.Querier
	pingErr error
}

func (f fakeQuerier) Ping(context.Context) (int64, error) {
	if f.pingErr != nil {
		return 0, f.pingErr
	}
	return 1, nil
}

func TestGetHealthOK(t *testing.T) {
	h := New(Deps{Querier: fakeQuerier{}, Version: "1.2.3"})

	resp, err := h.GetHealth(context.Background(), api.GetHealthRequestObject{})
	if err != nil {
		t.Fatalf("GetHealth: %v", err)
	}

	ok, is := resp.(api.GetHealth200JSONResponse)
	if !is {
		t.Fatalf("response = %T, want GetHealth200JSONResponse", resp)
	}
	if ok.Status != api.Ok {
		t.Errorf("status = %v, want ok", ok.Status)
	}
	if ok.Version == nil || *ok.Version != "1.2.3" {
		t.Errorf("version = %v, want 1.2.3", ok.Version)
	}
}

func TestGetHealthDegradedWhenDatabaseUnreachable(t *testing.T) {
	h := New(Deps{Querier: fakeQuerier{pingErr: errors.New("connection refused")}, Version: "1.2.3"})

	resp, err := h.GetHealth(context.Background(), api.GetHealthRequestObject{})
	// The handler must not return an error: a database that is down is a
	// reportable state, not a panic-worthy one, and the probe needs a body.
	if err != nil {
		t.Fatalf("GetHealth returned an error instead of a degraded response: %v", err)
	}

	degraded, is := resp.(api.GetHealth503JSONResponse)
	if !is {
		t.Fatalf("response = %T, want GetHealth503JSONResponse", resp)
	}
	if degraded.Status != api.Degraded {
		t.Errorf("status = %v, want degraded", degraded.Status)
	}
}

// The off-site flag (#428) rides beside status on both answers and changes
// neither; when it does not apply the key is absent, never null.
func TestGetHealthOffsite(t *testing.T) {
	for _, tc := range []struct {
		name      string
		attention bool
		pingErr   error
		wantCode  int
		wantBody  string
	}{
		{"usable or no file", false, nil, 200, `{"status":"ok","version":"1.2.3"}`},
		{"unusable file", true, nil, 200, `{"offsite":"needs_attention","status":"ok","version":"1.2.3"}`},
		{"usable or no file, database down", false, errors.New("down"), 503, `{"status":"degraded","version":"1.2.3"}`},
		{"unusable file, database down", true, errors.New("down"), 503, `{"offsite":"needs_attention","status":"degraded","version":"1.2.3"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(Deps{
				Querier:               fakeQuerier{pingErr: tc.pingErr},
				Version:               "1.2.3",
				OffsiteNeedsAttention: func() bool { return tc.attention },
			})

			resp, err := h.GetHealth(context.Background(), api.GetHealthRequestObject{})
			if err != nil {
				t.Fatalf("GetHealth: %v", err)
			}
			rec := httptest.NewRecorder()
			if err := resp.VisitGetHealthResponse(rec); err != nil {
				t.Fatalf("writing the response: %v", err)
			}
			if rec.Code != tc.wantCode {
				t.Errorf("HTTP status = %d, want %d", rec.Code, tc.wantCode)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Errorf("body = %s, want %s", got, tc.wantBody)
			}
		})
	}
}

func TestGetAuthMethodsReportsConfiguredProviders(t *testing.T) {
	for _, tc := range []struct{ local, google bool }{
		{true, false}, // the MVP posture
		{true, true},  // once Google lands
		{false, true}, // Google-only, if a deployment ever wants it
	} {
		h := New(Deps{Querier: fakeQuerier{}, LocalEnabled: tc.local, GoogleEnabled: tc.google})

		resp, err := h.GetAuthMethods(context.Background(), api.GetAuthMethodsRequestObject{})
		if err != nil {
			t.Fatalf("GetAuthMethods: %v", err)
		}
		got := resp.(api.GetAuthMethods200JSONResponse)
		if got.Local != tc.local || got.Google != tc.google {
			t.Errorf("methods = {local:%v google:%v}, want {local:%v google:%v}",
				got.Local, got.Google, tc.local, tc.google)
		}
	}
}

// founding_open is !AFLOAT_FOUNDING_DISABLED, and independent of which providers are
// on. It controls display only: the commit at the gate enforces it.
func TestGetAuthMethodsReportsWhetherFoundingIsOpen(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		h := New(Deps{Querier: fakeQuerier{}, LocalEnabled: true, FoundingDisabled: disabled})

		resp, err := h.GetAuthMethods(context.Background(), api.GetAuthMethodsRequestObject{})
		if err != nil {
			t.Fatalf("GetAuthMethods: %v", err)
		}
		if got := resp.(api.GetAuthMethods200JSONResponse); got.FoundingOpen == disabled {
			t.Errorf("AFLOAT_FOUNDING_DISABLED=%v: founding_open = %v, want %v", disabled, got.FoundingOpen, !disabled)
		}
	}
}
