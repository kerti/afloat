package email

import "errors"

// Code names why a send failed, and is the whole of what a caller may log about
// it. An error carries no other text: not the relay's reply (which may echo a
// username or an address), not the recipient, not a credential, and not the
// host. An operator who needs more reads the relay's own log.
type Code string

const (
	CodeInvalidMessage  Code = "invalid_message"  // refused before anything was dialled
	CodeDial            Code = "dial"             // the relay could not be reached
	CodeTimeout         Code = "timeout"          // the deadline passed
	CodeCanceled        Code = "canceled"         // the caller's context was cancelled
	CodeGreeting        Code = "greeting"         // the relay did not greet as SMTP
	CodeStartTLS        Code = "starttls"         // STARTTLS was offered and failed (never downgraded)
	CodeAuthUnsupported Code = "auth_unsupported" // a username is set and the relay offers no AUTH
	CodeAuth            Code = "auth"             // the relay refused the credentials
	CodeMailFrom        Code = "mail_from"        // the relay refused the sender
	CodeRcpt            Code = "rcpt"             // the relay refused the recipient
	CodeData            Code = "data"             // the relay refused or dropped the message body
	CodeAttachment      Code = "attachment"       // an attachment could not be read to its end
	CodeUnknown         Code = "unknown"          // an error that did not come from a Mailer
)

// SendError is the one error a Mailer returns. Its text is its code and
// nothing else, and it wraps no cause, so no formatting of it can reach a
// secret the cause held.
type SendError struct{ Code Code }

func (e *SendError) Error() string { return "email: send failed: " + string(e.Code) }

// CodeOf is the Code of a failed send: "" for nil, CodeUnknown for an error
// that is not a SendError.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var se *SendError
	if errors.As(err, &se) {
		return se.Code
	}
	return CodeUnknown
}
