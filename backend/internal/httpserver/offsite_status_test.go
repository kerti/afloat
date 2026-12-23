package httpserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// GET /offsite/status (#363): the uploader's memory for the caller's Household,
// through the session check, the spec validator and the generated binding. The
// harness does not start the uploader, so a test drives a Pass itself.

type wireOffsiteStatus struct {
	Running bool `json:"running"`
	Pending bool `json:"pending"`
	Button  *struct {
		Result   string  `json:"result"`
		Category *string `json:"category"`
		At       string  `json:"at"`
	} `json:"button"`
	LastOffsiteAt *string `json:"last_offsite_at"`
	Failure       *struct {
		Category string `json:"category"`
		Since    string `json:"since"`
		At       string `json:"at"`
	} `json:"failure"`
}

// status reads the route and hands back the answer decoded, refusing any
// property the contract does not have, and its body as sent (a recorder's body
// can be read once).
func (f backupsFixture) status(t *testing.T) (wireOffsiteStatus, *httptest.ResponseRecorder) {
	t.Helper()
	rec := f.send(http.MethodGet, "/offsite/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /offsite/status = %d (%s)", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	got := decodeJSON[wireOffsiteStatus](t, rec)
	rec.Body.WriteString(raw)
	return got, rec
}

func TestTheOffsiteStatusNeedsASession(t *testing.T) {
	f := newBackupsFixture(t)
	rec := f.send(http.MethodGet, "/offsite/status", "", func(req *http.Request) { req.Header.Del("Cookie") })
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "UNAUTHORIZED")
}

func TestTheOffsiteStatusIsBlankWhenNothingIsSetOrTheFileCannotBeRead(t *testing.T) {
	f := newBackupsFixture(t)
	const blank = `{"pending":false,"running":false}`
	if _, rec := f.status(t); strings.TrimSpace(rec.Body.String()) != blank {
		t.Errorf("nothing set = %s, want %s", rec.Body.String(), blank)
	}
	// A press with nothing set presses nothing.
	f.take(t, http.StatusCreated)
	if _, rec := f.status(t); strings.TrimSpace(rec.Body.String()) != blank {
		t.Errorf("after a press with nothing set = %s, want %s", rec.Body.String(), blank)
	}
	// And so does one over a settings file that cannot be read.
	if err := os.MkdirAll(f.offsite, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.settingsPath(), []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.send(http.MethodPost, "/backups", "")
	if _, rec := f.status(t); strings.TrimSpace(rec.Body.String()) != blank {
		t.Errorf("unreadable file = %s, want %s", rec.Body.String(), blank)
	}
	if len(f.s3.Calls()) != 0 {
		t.Errorf("the status route asked the destination: %v", f.s3.Calls())
	}
}

func TestAPressIsPendingBeforeTakeAnswersAndTheButtonThenSaysWhatTheRunDid(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	f.svc.Offsite().Pass(t.Context()) // the save's own run: a listing
	created := f.take(t, http.StatusCreated)

	got, rec := f.status(t)
	if !got.Pending || got.Running || got.Button != nil {
		t.Fatalf("status after the press = %s, want pending and no button", rec.Body.String())
	}
	calls := len(f.s3.Calls())

	f.svc.Offsite().Pass(t.Context())
	got, rec = f.status(t)
	if got.Pending || got.Running || got.Button == nil || got.Button.Result != "uploaded_fresh" || got.Button.Category != nil || got.Button.At != "2026-12-19T03:04:05Z" {
		t.Fatalf("status after the run = %s, want uploaded_fresh at the injected clock's second", rec.Body.String())
	}
	if got.LastOffsiteAt == nil || *got.LastOffsiteAt != created.TakenAt || got.Failure != nil {
		t.Errorf("status after the run = %s, want last_offsite_at = the Backup's taken_at %s and no failure", rec.Body.String(), created.TakenAt)
	}
	// Reading it again asks nothing of the destination.
	after := len(f.s3.Calls())
	f.status(t)
	if after <= calls || len(f.s3.Calls()) != after {
		t.Errorf("calls %d -> %d -> %d: the run listed and uploaded, the status route did nothing", calls, after, len(f.s3.Calls()))
	}

	// An unchanged Household: nothing new.
	f.take(t, http.StatusOK)
	if got, _ := f.status(t); !got.Pending || got.Button != nil {
		t.Errorf("a press clears the last button: %+v", got)
	}
	f.svc.Offsite().Pass(t.Context())
	if got, rec := f.status(t); got.Button == nil || got.Button.Result != "nothing_new" {
		t.Errorf("status = %s, want nothing_new", rec.Body.String())
	}
}

func TestAFailedRunIsAFailureWithItsCategoryAndTheButtonSaysFailed(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	f.s3.FailList = &offsiteUnreachable
	f.take(t, http.StatusCreated)
	f.svc.Offsite().Pass(t.Context())

	got, rec := f.status(t)
	if got.Failure == nil || got.Failure.Category != "cannot_connect" || got.Failure.Since != "2026-12-19T03:04:05Z" || got.Failure.At != got.Failure.Since {
		t.Errorf("status = %s, want a cannot_connect failure since = at = the clock's second", rec.Body.String())
	}
	if got.Button == nil || got.Button.Result != "failed" || got.Button.Category == nil || *got.Button.Category != "cannot_connect" || got.Pending {
		t.Errorf("status = %s, want a failed button with the category", rec.Body.String())
	}
	assertNoSecret(t, "the status", rec)
	// A clean run ends it.
	f.s3.FailList = nil
	f.svc.Offsite().KickAll()
	f.svc.Offsite().Pass(t.Context())
	if got, rec := f.status(t); got.Failure != nil {
		t.Errorf("status after a clean run = %s, want no failure", rec.Body.String())
	}
}

// The status is the caller's own Household's: another Household's press, failure
// and instant are never in it, and the id of neither is in the request.
func TestTheOffsiteStatusIsEachHouseholdsOwn(t *testing.T) {
	f := newBackupsFixture(t)
	// The other Household has off-site storage that fails, and has pressed.
	otherSet := offsite.Settings{
		Endpoint: "https://" + fakes3.HostDenied, Bucket: "afloat-backups", Region: "auto", PathStyle: true,
		AccessKey: offsiteAccessKey, SecretKey: offsiteSecretKey, Passphrase: offsitePassphrase, KeyGeneration: 1,
	}
	if err := offsite.NewSettingsFile(f.offsite).Set(f.other.String(), otherSet); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Take(t.Context(), f.other); err != nil {
		t.Fatal(err)
	}
	if !f.svc.Offsite().Live(f.other).Pending {
		t.Fatal("the other Household's press did not register")
	}

	// Mine has nothing set: blank, though the other's state exists.
	if _, rec := f.status(t); strings.TrimSpace(rec.Body.String()) != `{"pending":false,"running":false}` {
		t.Errorf("my status with only the other Household pending = %s", rec.Body.String())
	}
	// Mine is set and succeeds; the other's run fails. Neither shows in the other's answer.
	f.saved(t)
	f.take(t, http.StatusCreated)
	f.svc.Offsite().Pass(t.Context())

	got, rec := f.status(t)
	if got.Failure != nil || got.Button == nil || got.Button.Result != "uploaded_fresh" || got.LastOffsiteAt == nil {
		t.Errorf("my status = %s, want my own success and none of the other Household's failure", rec.Body.String())
	}
	theirs := f.svc.Offsite().Live(f.other)
	if theirs.Failure == nil || theirs.Failure.Category != offsite.CategoryAccessDenied || theirs.Button == nil || theirs.Button.Result != "failed" || !theirs.LastOffsiteAt.IsZero() {
		t.Errorf("the other Household's live = %+v, want its own failure and no instant of mine", theirs)
	}
}

func TestTheOffsiteStatusAnswersNothingAnUnknownPropertyOrASecret(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	f.take(t, http.StatusCreated)
	f.svc.Offsite().Pass(t.Context())
	_, rec := f.status(t) // decodeJSON refuses an unknown field
	assertNoSecret(t, "the status", rec)
}
