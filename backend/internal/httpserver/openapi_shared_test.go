package httpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The validator's document is parsed once and shared by every server built in
// the process, so servers built and used at the same moment must read it
// without writing. Run under -race, which is where a write would show.
func TestSharedRequestValidatorServesConcurrentServers(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := openapiRequestValidator()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			for body, want := range map[string]int{
				`{"email":"a@example.com","password":"a valid password"}`: http.StatusNoContent,
				`{"email":"nope","password":"a valid password"}`:          http.StatusBadRequest,
				`{`: http.StatusBadRequest,
			} {
				req := httptest.NewRequest(http.MethodPost, basePath+"/auth/local/login", strings.NewReader(body))
				req.Header.Set("Content-Type", "Application/JSON")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != want {
					t.Errorf("body %s: status = %d, want %d", body, rec.Code, want)
				}
			}
		}()
	}
	wg.Wait()
}
