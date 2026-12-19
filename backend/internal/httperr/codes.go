// Package httperr writes the one error envelope the API emits:
// `{"code": "<CODE>", "args": {...}}`, identical in shape to Balances ADR-0027
// and declared in contract/openapi.yaml.
//
// It carries CODES, NOT MESSAGES. The frontend looks the code up in its i18n
// catalogue and interpolates args; there is deliberately no `message` field,
// because shipping English beside the code invites the two to drift.
package httperr

// Code is the wire-stable identifier. The set here must stay in step with the
// ErrorCode enum in contract/openapi.yaml — the contract leads, and a code
// emitted from here that the contract does not declare is a bug.
type Code string

const (
	// CodeValidation carries {field, rule} in args and reports the FIRST
	// failing field only, matching the contract.
	CodeValidation Code = "VALIDATION"

	// CodeInvalidJSONBody is a body that did not decode at all.
	CodeInvalidJSONBody Code = "INVALID_JSON_BODY"

	// CodeInvalidCredentials is deliberately one code for every login failure —
	// unknown email, a User holding no credential, and a wrong password. Splitting
	// them enumerates accounts (BOOTSTRAP.md §5.1).
	CodeInvalidCredentials Code = "INVALID_CREDENTIALS"

	// CodeTooManyAttempts is login backoff, with Retry-After set. Backoff, never
	// a hard lockout: a lockout on a self-hosted household app locks the
	// household out of its own data.
	CodeTooManyAttempts Code = "TOO_MANY_ATTEMPTS"

	// CodeUnauthorized is no valid session.
	CodeUnauthorized Code = "UNAUTHORIZED"

	// CodeCrossSiteRequestBlocked is the second CSRF layer behind SameSite=Lax:
	// a non-safe-method request whose Sec-Fetch-Site or Origin names another
	// site, refused before it reaches a handler.
	CodeCrossSiteRequestBlocked Code = "CROSS_SITE_REQUEST_BLOCKED"

	// CodeIDTaken is a create whose client-supplied id is held by something other
	// than a live row of the caller's own Household: another Household's, or one
	// of its own that is deleted. One answer for both, so a foreign id cannot be
	// told from a deleted one.
	CodeIDTaken Code = "ID_TAKEN"

	// CodeNameTaken is a name another row of the Household that is not deleted
	// already holds, case-insensitively. Entity-free on purpose: every named
	// entity (Pockets now, Categories later) shares it.
	CodeNameTaken Code = "NAME_TAKEN"

	// CodeCategoryInUse is a delete of a Category that holds an allocation, a
	// non-null amount, in a Budget Period other than the current one (#130 C8),
	// or any Expense, live or deleted, references the Category (#140 R12).
	CodeCategoryInUse Code = "CATEGORY_IN_USE"

	// CodePocketInUse is a delete of a Pocket that any Expense, live or deleted,
	// references. The answer is to deactivate it instead (#121 R1, #140 R12).
	CodePocketInUse Code = "POCKET_IN_USE"

	// CodeCurrencyLocked is a change of the Household's reporting_currency to
	// another currency once it holds any Expense, live or deleted (#113 D2,
	// #140 R12). A refusal on a setting, never on spending.
	CodeCurrencyLocked Code = "CURRENCY_LOCKED"

	// CodeLastPocket is a delete, or a deactivation, of the Household's last
	// active Pocket: a Household always keeps one, so that capture is never
	// blocked for want of a Pocket to name (#140, R1).
	CodeLastPocket Code = "LAST_POCKET"

	// CodeNotFound is an {id} that names no live row of the caller's own
	// Household. Unknown, another Household's and deleted all answer it, with
	// the same bytes, so one cannot be told from another. A path that matches no
	// route is not this: it answers a bare 404 (#56).
	CodeNotFound Code = "NOT_FOUND"

	// CodeBackupTooLarge is a file over a cap (413 for an upload, 422 for a Take on a
	// Household over the writer's own caps): args carry {limit, max}, `limit`
	// being upload_bytes, expanded_bytes or rows (#321). The rest of the
	// BACKUP_* codes the contract declares join this list with the slice that
	// first emits each.
	CodeBackupTooLarge Code = "BACKUP_TOO_LARGE"

	// CodeInternal is the only code an unexpected failure may produce. The cause
	// is logged; the response says nothing about it.
	CodeInternal Code = "INTERNAL"
)
