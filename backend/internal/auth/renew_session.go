package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// SessionID is the stored id of the session the request came with, the hash of
// its cookie's token, or "" when it came with none. Never logged and never
// answered. It says which session was presented, not that it is live: a caller
// asks UserFromContext for that.
func SessionID(ctx context.Context) string {
	token := sessionTokenFrom(ctx)
	if token == "" {
		return ""
	}
	return HashToken(token)
}

// errSessionGone means there was no session left to renew.
var errSessionGone = errors.New("auth: the session to renew is gone")

// RenewSession replaces the User's session sessionID with a new one and returns
// the new one's cookie: both or neither, in one transaction. The old token stops
// working, as with a password change.
//
// A session that is no longer there gets no successor. It was revoked while the
// request ran (a sign-out, a password change on another device,
// reset-password), and minting one would undo that.
func (h *Handlers) RenewSession(ctx context.Context, userID uuid.UUID, sessionID string) (*http.Cookie, error) {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	ended, err := q.DeleteReplacedSession(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("end the old session: %w", err)
	}
	if ended != 1 {
		return nil, errSessionGone
	}
	cookie, err := h.issueSession(ctx, q, userID, userAgentFrom(ctx), h.now())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return cookie, nil
}
