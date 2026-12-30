package auth

import (
	"context"
	"log/slog"
)

// SecurityEvent writes the one line an operator reviewing an incident needs for a
// Restore, a Backup download, a change to what leaves the server or a refused
// current password (#426): who, by id, and from where, as clientip resolved it.
// It is an operator's log line and not telemetry: nothing stores or counts it.
//
// The User is the session's. attrs are the server's own words (a reason, a mode)
// or a file name it made, never anything a caller typed: no name, address,
// password, passphrase, key or destination.
func SecurityEvent(ctx context.Context, level slog.Level, event string, attrs ...any) {
	user, _ := UserFromContext(ctx)
	slog.Log(ctx, level, "security event", append([]any{
		"event", event,
		"household_id", user.HouseholdID,
		"user_id", user.ID,
		"ip", clientIPFrom(ctx),
		"request_id", RequestIDFrom(ctx),
	}, attrs...)...)
}
