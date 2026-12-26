package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func closed() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// A goroutine that has stopped is never reported as slow, even when the budget
// ran out at the same moment: the old select picked either ready case at random.
func TestShutdownNamesNoGoroutineThatHasStopped(t *testing.T) {
	budget, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 200; i++ {
		var buf bytes.Buffer
		awaitStopped(budget, slog.New(slog.NewTextHandler(&buf, nil)), time.Second,
			stopper{"backup scheduler", closed()}, stopper{"off-site uploader", closed()})
		if buf.Len() != 0 {
			t.Fatalf("run %d: logged a stopped goroutine as slow: %s", i, buf.String())
		}
	}
}

// The slow one is named, alone, and in the order the goroutines were listed.
func TestShutdownNamesTheSlowGoroutinesInOrder(t *testing.T) {
	budget, cancel := context.WithCancel(context.Background())
	cancel()
	var buf bytes.Buffer
	awaitStopped(budget, slog.New(slog.NewTextHandler(&buf, nil)), time.Second,
		stopper{"backup scheduler", make(chan struct{})}, stopper{"off-site uploader", closed()},
		stopper{"third", make(chan struct{})})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "the backup scheduler did not stop in time") ||
		!strings.Contains(lines[1], "the third did not stop in time") {
		t.Errorf("log = %q", buf.String())
	}
}

// The Alerts are closed only once what can start one has stopped, and are waited
// for.
func TestAlertsAreClosedAfterTheUploaderAndWaitedFor(t *testing.T) {
	first, inFlight, asked := make(chan struct{}), make(chan struct{}), make(chan struct{})
	done := closeAfter(first, func() <-chan struct{} { close(asked); return inFlight })
	select {
	case <-asked:
		t.Fatal("closed before the uploader had stopped")
	case <-time.After(20 * time.Millisecond):
	}
	close(first)
	<-asked
	select {
	case <-done:
		t.Fatal("done with an alert still in flight")
	case <-time.After(20 * time.Millisecond):
	}
	close(inFlight)
	<-done
}

// One that stops within the budget is waited for, not abandoned.
func TestShutdownWaitsForAGoroutineThatStopsInTime(t *testing.T) {
	budget, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	time.AfterFunc(20*time.Millisecond, func() { close(done) })
	var buf bytes.Buffer
	awaitStopped(budget, slog.New(slog.NewTextHandler(&buf, nil)), 5*time.Second, stopper{"x", done})
	if buf.Len() != 0 {
		t.Errorf("logged: %s", buf.String())
	}
}
