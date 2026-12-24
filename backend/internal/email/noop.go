package email

import "context"

// NoopMailer discards every message. It is wired when mail is off (no SMTP host)
// and in the demo (AFLOAT_DEMO, #223), whatever else is configured. Send returns
// nil, not an error, so a best-effort sender never logs a failure on every
// send when mail is deliberately off; and it logs nothing at all, the recipient
// least of all.
type NoopMailer struct{}

func NewNoopMailer() *NoopMailer { return &NoopMailer{} }

func (NoopMailer) Send(context.Context, Message) error { return nil }
