package backup

import (
	"context"
	"database/sql"
	"strings"

	"github.com/kerti/afloat/backend/internal/txguard"
)

// preparing is the transaction's statements, each prepared once and run many
// times: a Restore inserts a Household's rows one statement each, and compiling
// the same INSERT for every one of 150,000 rows is most of what the ceiling is
// spent on. It wraps the transaction and nothing else (the SQL is still sqlc's,
// from queries/restore.sql): only the plain INSERTs are prepared, so a read or
// an aggregate goes to the transaction as it is.
type preparing struct {
	txguard.Tx
	stmts map[string]*sql.Stmt
}

func newPreparing(tx txguard.Tx) *preparing {
	return &preparing{Tx: tx, stmts: map[string]*sql.Stmt{}}
}

func (p *preparing) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if !isInsert(query) {
		return p.Tx.ExecContext(ctx, query, args...)
	}
	stmt, ok := p.stmts[query]
	if !ok {
		var err error
		if stmt, err = p.PrepareContext(ctx, query); err != nil {
			return nil, err
		}
		p.stmts[query] = stmt
	}
	return stmt.ExecContext(ctx, args...)
}

// close releases the prepared statements. A transaction's end releases them too;
// this is for the error that is returned before it.
func (p *preparing) close() {
	for _, s := range p.stmts {
		_ = s.Close()
	}
}

// isInsert is whether a statement is a plain INSERT. sqlc's text starts with a
// "-- name:" line, which is skipped.
func isInsert(query string) bool {
	_, body, found := strings.Cut(query, "\n")
	if !found || !strings.HasPrefix(query, "-- name:") {
		body = query
	}
	return strings.HasPrefix(strings.TrimSpace(body), "INSERT INTO")
}
