package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kerti/afloat/backend/internal/config"
)

// healthcheckTimeout bounds the whole probe. The image's HEALTHCHECK allows
// 3 s as well (BOOTSTRAP.md section 14.4).
const healthcheckTimeout = 3 * time.Second

// healthcheck is `afloat healthcheck`: one probe of this machine's server, for
// a distroless image that has no shell and no curl to do it with. It reads
// PORT and nothing else, so it works where AFLOAT_DATABASE_PATH is not set. Exit 0 only
// when /api/health answers 200 with status "ok".
func healthcheck() int {
	return runHealthcheck(os.Stderr, config.LoadPort, healthcheckTimeout)
}

func runHealthcheck(stderr io.Writer, loadPort func() (int, error), timeout time.Duration) int {
	port, err := loadPort()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "healthcheck: %s\n", oneLine(err.Error()))
		return 1
	}
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/api/health"
	if err := probe(context.Background(), url, timeout); err != nil {
		_, _ = fmt.Fprintf(stderr, "healthcheck: %s\n", oneLine(err.Error()))
		return 1
	}
	return 0
}

// probe GETs url and returns nil only for 200 with `"status": "ok"`. It
// follows no redirect: a 3xx is an answer from something that is not the
// health endpoint. The error never carries the response body.
func probe(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /api/health answered %d", resp.StatusCode)
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return errors.New("GET /api/health answered 200 with a body that is not the health JSON")
	}
	if body.Status != "ok" {
		return errors.New(`GET /api/health answered 200 but its status is not "ok"`)
	}
	return nil
}

// oneLine keeps the failure to the single stderr line the probe promises.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
