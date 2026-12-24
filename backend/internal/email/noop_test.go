package email

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
)

var _ Mailer = NoopMailer{}
var _ Mailer = (*SMTPMailer)(nil)

// With mail off every send is a clean no-op: nil, whatever the payload, and
// nothing written anywhere, the recipient included (ADR 0009).
func TestNoopMailerSendsNothingAndSaysNothing(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	for _, msg := range []Message{hello, {}} {
		if err := NewNoopMailer().Send(context.Background(), msg); err != nil {
			t.Errorf("Send(%+v) = %v, want nil", msg, err)
		}
	}
	if logged.Len() != 0 {
		t.Errorf("the no-op logged %q, want nothing", logged.String())
	}
}
