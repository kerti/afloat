package sqlite

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	msqlite "modernc.org/sqlite"
)

// SQLite's extended result codes for a constraint, which are what a refusal
// the schema makes looks like to Go (docs/adr/go/0006, Mechanics: constraint
// errors carry a code and message text, not the constraint's name, so a handler
// does not tell constraints apart by name; it decides inside its transaction
// and treats the constraint as the backstop).
const (
	CodeConstraintCheck      = 275
	CodeConstraintForeignKey = 787
	CodeConstraintNotNull    = 1299
	CodeConstraintPrimaryKey = 1555
	CodeConstraintUnique     = 2067
)

// ExtendedCode is the extended result code of the driver error in err's chain,
// and false when there is none.
func ExtendedCode(err error) (int, bool) {
	var se *msqlite.Error
	if errors.As(err, &se) {
		return se.Code(), true
	}
	return 0, false
}

// IsConstraint reports whether err is a constraint refusal of the given
// extended code.
func IsConstraint(err error, code int) bool {
	c, ok := ExtendedCode(err)
	return ok && c == code
}

// ErrAttr is the attribute a handler logs a failure under. A driver error is
// logged as its extended code and never its message text, which can name a
// column or a constraint and, for some failures, a value; every other error is
// logged as it is. The wrapping around a driver error (what the handler was
// doing) is kept.
func ErrAttr(err error) slog.Attr {
	var oe *OpaqueError
	if errors.As(err, &oe) && oe.coded {
		return slog.Group("err", slog.String("text", err.Error()), slog.Int("sqlite_code", oe.code))
	}
	var se *msqlite.Error
	if errors.As(err, &se) {
		text := strings.ReplaceAll(err.Error(), se.Error(), fmt.Sprintf("sqlite extended code %d", se.Code()))
		return slog.Group("err", slog.String("text", text), slog.Int("sqlite_code", se.Code()))
	}
	return slog.Any("err", err)
}

// OpaqueError is a failure of a step that keeps no chain: a handler reads
// sql.ErrNoRows from one statement as an answer ("the id is held"), and the same
// error from a later step must stay a failure, so the step's error is wrapped
// without being unwrappable. A driver error keeps its extended code and loses its
// text (ErrAttr logs the code); any other error keeps its text.
type OpaqueError struct {
	text  string
	code  int
	coded bool
}

// Opaque wraps err as the failure of the named step.
func Opaque(step string, err error) error {
	if code, ok := ExtendedCode(err); ok {
		return &OpaqueError{text: step, code: code, coded: true}
	}
	return &OpaqueError{text: fmt.Sprintf("%s: %v", step, err)}
}

// Error implements error.
func (e *OpaqueError) Error() string {
	if e.coded {
		return fmt.Sprintf("%s: sqlite extended code %d", e.text, e.code)
	}
	return e.text
}
