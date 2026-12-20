package auth

import (
	"regexp"
	"strings"
)

// emailAddress is the WHATWG rule for <input type=email>, so the server
// accepts what a browser's email field does; contract/testdata/email.json pins
// its answers. No part of it can match the same text two ways, so it stays
// linear on a backtracking engine too.
var emailAddress = regexp.MustCompile("^[a-zA-Z0-9.!#$%&'*+/=?^_`{|}~-]+" +
	`@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

// IsEmailAddress is the one rule for what an email address is, after a trim:
// the contract's `format: email` (the request validator registers it) and a
// Restore's check of every User of a Backup (docs/adr/go/0007-backups.md, G3).
func IsEmailAddress(v string) bool {
	return emailAddress.MatchString(strings.TrimSpace(v))
}
