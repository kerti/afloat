package config

import (
	"fmt"
	"os"
	"strings"
)

// renamedSettings are the 18 settings that gained the AFLOAT_ prefix (#337),
// in the order the refusal names them. Until v1.0 a process that still sets one
// refuses to start, because a missed rename would otherwise be ignored and the
// setting would fall back to its default (COOKIE_SECURE, TRUSTED_PROXIES and
// FOUNDING_DISABLED are the dangerous ones). This list and checkRenamed are
// removed at v1.0.
var renamedSettings = []string{
	"DATABASE_PATH", "LOG_FORMAT", "LOG_LEVEL", "AUTO_MIGRATE",
	"HTTP_READ_TIMEOUT", "HTTP_WRITE_TIMEOUT", "HTTP_IDLE_TIMEOUT", "SHUTDOWN_TIMEOUT",
	"AUTH_LOCAL_ENABLED", "AUTH_GOOGLE_ENABLED", "FOUNDING_DISABLED",
	"SESSION_TTL", "SESSION_MAX_LIFETIME", "LOGIN_FIRST_BACKOFF", "LOGIN_MAX_BACKOFF",
	"TRUSTED_PROXIES", "COOKIE_SECURE", "VERSION",
}

// checkRenamed refuses an environment that sets an old name, even to an empty
// value. environ nil reads the process's environment, as LoadFrom does.
func checkRenamed(environ map[string]string) error {
	lookup := os.LookupEnv
	if environ != nil {
		lookup = func(k string) (string, bool) { v, ok := environ[k]; return v, ok }
	}
	var found []string
	for _, old := range renamedSettings {
		if _, ok := lookup(old); ok {
			found = append(found, fmt.Sprintf("%s (now AFLOAT_%s)", old, old))
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("renamed settings are set: %s", strings.Join(found, ", "))
}
