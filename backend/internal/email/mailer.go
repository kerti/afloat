// Package email sends mail (docs/adr/go/0009). A Mailer is wired behind an
// interface so the transport can change without touching a call site: SMTP when
// the operator has set a host, a no-op when they have not, and nothing else
// until a second transport is asked for. It is Balances' mailer, copied; the
// attachments and the layout are written here to be copied from (M12).
//
// Delivery is best effort: no queue, no retries. A caller logs a failed send by
// its Code (CodeOf), never by the error's text, which this package keeps free
// of the relay's words, the recipient and every secret.
package email

import "context"

// Message is what any Mailer sends: one recipient, a subject, an HTML part and a
// plain-text part, at least one of them non-empty, and any files attached.
type Message struct {
	To          string
	Subject     string
	HTML        string
	Text        string
	Attachments []Attachment
}

// Mailer sends one message. A caller treats the error as information to log,
// not as a reason to fail the request or the operation that asked for the mail.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}
