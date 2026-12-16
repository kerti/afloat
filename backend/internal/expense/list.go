package expense

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
)

const (
	defaultLimit = 25
	minLimit     = 1
	maxLimit     = 100

	// maxCursorBytes bounds what is decoded, so a pasted megabyte is `invalid`
	// before anything reads it. A real cursor is about 100 bytes.
	maxCursorBytes = 512

	// maxSearchRunes bounds a trimmed search text, in code points (#309).
	maxSearchRunes = 100

	// maxAmountDigits is the most integer digits an amount can have (12, with
	// four decimals: BOOTSTRAP.md section 4); an all-digit search of more is
	// no amount.
	maxAmountDigits = 12

	microsPerDay = int64(24 * time.Hour / time.Microsecond)
)

var (
	minCapturedAtMicros = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
	maxCapturedAtMicros = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).UnixMicro()
)

// ListExpenses answers one page of the caller's Household's live Expenses,
// newest first (#140 R7), or of those with no Category with ?uncategorised=true
// (R8), narrowed by the filters (#192) and the search q (#309), and the
// Household's count of them either way; or, with ?deleted=true,
// one page of its Recycle Bin (R11) and no count. The Household is the
// authenticated User's, taken from the context and never from the request, and
// every SELECT filters on it in SQL.
//
// The order is Go's (compareRows), with id as its last key so a page boundary is
// exact over rows equal in every other; the statements only choose which whole
// days to read (queries/expense.sql). It is keyset-paged: the cursor carries the
// last row's sort key, the computed effective time included, because a page
// boundary that fell on a wrapped time would otherwise repeat rows. A cursor is
// opaque to the client and is not signed: it can only move the reader through
// their own Household's rows, since every statement filters on household_id.
func (h *Handlers) ListExpenses(ctx context.Context, request api.ListExpensesRequestObject) (api.ListExpensesResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a SELECT with a zero
		// household_id.
		return api.ListExpenses401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	limit := defaultLimit
	if request.Params.Limit != nil {
		limit = *request.Params.Limit
	}
	// The contract's own range check answers first through the router; this is
	// for a caller that does not go through it.
	if limit < minLimit {
		return listValidation("limit", "min"), nil
	}
	if limit > maxLimit {
		return listValidation("limit", "max"), nil
	}

	search := searchOf(request.Params.Q)
	if request.Params.Deleted != nil && *request.Params.Deleted {
		return h.listBin(ctx, user, request.Params, limit, search.active())
	}

	uncategorised := request.Params.Uncategorised != nil && *request.Params.Uncategorised

	var after *cursor
	if request.Params.After != nil {
		c, err := decodeCursor(*request.Params.After)
		if err != nil {
			return listValidation("after", "invalid"), nil
		}
		after = &c
	}

	// A Category and no Category at once has no answer; the new parameter is the
	// one named, as the bin names the filter that has no place beside it.
	if uncategorised && request.Params.CategoryId != nil {
		return listValidation("category_id", "invalid"), nil
	}
	f, ok := filtersOf(request.Params)
	if !ok {
		return listValidation("period", "pattern"), nil
	}

	// After the other parameters' checks: q sorts after them, uncategorised aside.
	if search.tooLong {
		return listValidation("q", "max"), nil
	}

	rows, err := h.listRows(ctx, user, after, limit, uncategorised, f, search)
	if err != nil {
		logFailure("list expenses", err)
		return api.ListExpenses500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}

	// The count is its own statement, after the page and outside any
	// transaction: a write landing between the two can leave it one off from the
	// rows beside it, which the next read corrects and nothing is decided on.
	// The Recycle Bin read does not carry it (listBin).
	count, err := h.q.CountUncategorisedExpenses(ctx, user.HouseholdID)
	if err != nil {
		logFailure("count uncategorised expenses", err)
		return api.ListExpenses500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}

	n := int(count)
	out := api.ExpenseList{
		Items:              make([]api.Expense, 0, min(len(rows), limit)),
		UncategorisedCount: &n,
	}
	for i, row := range rows {
		if i == limit {
			// The extra row is only the proof that there is another page.
			next := encodeCursor(rows[limit-1])
			out.Next = &next
			break
		}
		out.Items = append(out.Items, response(row.expense))
	}
	return api.ListExpenses200JSONResponse(out), nil
}

// listBin is the Recycle Bin read (#140 R11): the Household's deleted Expenses,
// deleted_at then id descending, keyset-paged by its own cursor, and no
// uncategorised_count (it counts live rows, and the bin lists none).
//
// The bin has no filter, so ?uncategorised=true, category_id, pocket_id or
// period beside it is refused as {that parameter, invalid} and never answered as
// an unfiltered bin, and so is a search (#309): a `q` that is empty once
// trimmed is no search and is let through, as `uncategorised=false` is. A bad
// `after` is judged first: the failures that compete are reported least (field,
// rule), and `after` sorts before the filters, which sort category_id, period,
// pocket_id, q, uncategorised (BOOTSTRAP.md §5.2).
func (h *Handlers) listBin(ctx context.Context, user db.User, p api.ListExpensesParams, limit int, searching bool) (api.ListExpensesResponseObject, error) {
	params := db.ListDeletedExpensesParams{
		HouseholdID: user.HouseholdID,
		PageSize:    int64(limit + 1),
	}
	if p.After != nil {
		c, err := decodeBinCursor(*p.After)
		if err != nil {
			return listValidation("after", "invalid"), nil
		}
		params.AfterDeletedAt = sqlite.Instant{Time: time.UnixMicro(c.deletedAt).UTC(), Valid: true}
		params.AfterID = uuid.NullUUID{UUID: c.id, Valid: true}
	}
	switch {
	case p.CategoryId != nil:
		return listValidation("category_id", "invalid"), nil
	case p.Period != nil:
		return listValidation("period", "invalid"), nil
	case p.PocketId != nil:
		return listValidation("pocket_id", "invalid"), nil
	case searching:
		return listValidation("q", "invalid"), nil
	case p.Uncategorised != nil && *p.Uncategorised:
		return listValidation("uncategorised", "invalid"), nil
	}

	rows, err := h.q.ListDeletedExpenses(ctx, params)
	if err != nil {
		logFailure("list deleted expenses", err)
		return api.ListExpenses500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}

	out := api.ExpenseList{Items: make([]api.Expense, 0, min(len(rows), limit))}
	for i, row := range rows {
		if i == limit {
			next := encodeBinCursor(rows[limit-1])
			out.Next = &next
			break
		}
		out.Items = append(out.Items, response(row))
	}
	return api.ListExpenses200JSONResponse(out), nil
}

// listRow is a row of either list: the Expense and the effective time it was
// sorted by, which the cursor carries.
type listRow struct {
	expense db.Expense
	// timeKey is the effective time, microseconds into the Period Day.
	timeKey int64
}

// filters are the list's optional narrowings (#192, PRD E11). An unset one
// filters nothing. The window is the `period` label's, cut by the Household's
// period_start_day once the settings are read.
type filters struct {
	categoryID uuid.NullUUID
	pocketID   uuid.NullUUID
	// period is the `YYYY-MM` label, or "" for none.
	period string
}

// filtersOf reads the filter parameters. ok is false for a `period` not shaped
// YYYY-MM: the contract's pattern answers that first through the router, and
// this is for a caller that does not go through it.
func filtersOf(p api.ListExpensesParams) (f filters, ok bool) {
	if p.CategoryId != nil {
		f.categoryID = uuid.NullUUID{UUID: uuid.UUID(*p.CategoryId), Valid: true}
	}
	if p.PocketId != nil {
		f.pocketID = uuid.NullUUID{UUID: uuid.UUID(*p.PocketId), Valid: true}
	}
	if p.Period != nil {
		if _, err := time.Parse("2006-01", *p.Period); err != nil {
			return filters{}, false
		}
		f.period = *p.Period
	}
	return f, true
}

// search is the list's `q` (#309, PRD E12) as the statements take it. The zero
// value is no search.
type search struct {
	// text is the trimmed `q`, or nil for none.
	text *string
	// tooLong is a trimmed `q` of more than maxSearchRunes code points.
	tooLong bool
	// amountPos and amountNeg are the whole units an all-ASCII-digit `q` spells,
	// in each sign, as amounts; not Valid for any other `q`, and for digits that
	// can be no amount.
	amountPos, amountNeg sqlite.Money
}

// active is whether there is a search to apply or to refuse beside the bin.
// A `q` too long to search is still present: beside the bin it is refused as
// any other is, and not answered as an unfiltered bin.
func (s search) active() bool { return s.text != nil || s.tooLong }

// searchOf reads `q`: trimmed of Unicode whitespace, empty meaning none. Only
// ASCII digits make an amount (unicode.IsDigit would take other scripts'): the
// leading zeros are no part of it, and more than maxAmountDigits left is no
// amount, which is a search that finds no amount and not an error. An amount is
// never zero, so "0" finds none either.
func searchOf(q *string) search {
	if q == nil {
		return search{}
	}
	text := strings.TrimSpace(*q)
	if text == "" {
		return search{}
	}
	if utf8.RuneCountInString(text) > maxSearchRunes {
		return search{tooLong: true}
	}
	s := search{text: &text}

	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return s
		}
	}
	digits := strings.TrimLeft(text, "0")
	if digits == "" || len(digits) > maxAmountDigits {
		return s
	}
	var units int64
	for i := 0; i < len(digits); i++ {
		units = units*10 + int64(digits[i]-'0')
	}
	s.amountPos = sqlite.NewMoney(decimal.New(units, 0))
	s.amountNeg = sqlite.NewMoney(decimal.New(-units, 0))
	return s
}

// lastDay is a date past every Expense a Household can hold (the contract's
// dates stop at 9999-12-31), standing for "no cursor" so that no statement
// needs a NULL or an infinity for the top of the order.
var lastDay = period.Date{Year: 9999, Month: time.December, Day: 31}

// listRows is the page's rows, newest first, and at least limit+1 of them when
// the Household holds that many beyond the cursor: the page, and the proof that
// there is another.
//
// SQL reads whole days and Go does the rest. The statement names the newest
// limit+2 days at or before the cursor's, among the Household's live rows (or
// those with no Category, for the uncategorised list: two statements, so the
// second names `category_id IS NULL` in its text and the partial index can
// serve it), and answers every row of those days; a day is never cut to a row
// limit, so what Go sorts is complete. Go then works out each row's effective
// time (timeKey), sorts by (occurred_on, effective time, captured_at, id) and
// drops what the cursor has already shown.
//
// limit+2 days are enough whatever the cursor leaves: every day named holds a
// row, the cursor's own day may have none after it, and the page needs limit+1.
// A day can hold more rows than the page: it is read whole, every time a page
// starts in it, and Go cuts it at the limit; the cost of a page is the rows of
// the days it reads, not the rows it shows.
func (h *Handlers) listRows(ctx context.Context, user db.User, after *cursor, limit int, uncategorised bool, f filters, q search) ([]listRow, error) {
	settings, err := h.q.GetHouseholdListSettings(ctx, user.HouseholdID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dayStartsAt, err := period.ParseTimeOfDay(settings.DayStartsAt)
	if err != nil {
		return nil, err
	}
	// The window is the dashboard's own derivation (period.Window), under the
	// Household's current period_start_day, and both ends are inclusive.
	var startsOn, endsOn *string
	if f.period != "" {
		window, err := period.Window(f.period, int(settings.PeriodStartDay))
		if err != nil {
			return nil, err
		}
		s, e := window.StartsOn.String(), window.EndsOn.String()
		startsOn, endsOn = &s, &e
	}
	loc, err := time.LoadLocation(user.TimeZone)
	if err != nil {
		return nil, err
	}

	onOrBefore := lastDay
	if after != nil {
		onOrBefore = after.occurredOn
	}
	dayLimit := int64(limit + 2)

	var expenses []db.Expense
	if uncategorised {
		expenses, err = h.q.ListUncategorisedExpenses(ctx, db.ListUncategorisedExpensesParams{
			HouseholdID: user.HouseholdID,
			PocketID:    f.pocketID,
			StartsOn:    startsOn,
			EndsOn:      endsOn,
			Q:           q.text,
			AmountPos:   q.amountPos,
			AmountNeg:   q.amountNeg,
			OnOrBefore:  onOrBefore.String(),
			DayLimit:    dayLimit,
		})
	} else {
		expenses, err = h.q.ListExpenses(ctx, db.ListExpensesParams{
			HouseholdID: user.HouseholdID,
			CategoryID:  f.categoryID,
			PocketID:    f.pocketID,
			StartsOn:    startsOn,
			EndsOn:      endsOn,
			Q:           q.text,
			AmountPos:   q.amountPos,
			AmountNeg:   q.amountNeg,
			OnOrBefore:  onOrBefore.String(),
			DayLimit:    dayLimit,
		})
	}
	if err != nil {
		return nil, err
	}

	rows := make([]listRow, 0, len(expenses))
	for _, e := range expenses {
		row := listRow{expense: e, timeKey: timeKey(e, loc, dayStartsAt)}
		if after == nil || row.follows(*after) {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b listRow) int { return -compareRows(a, b) })
	return rows, nil
}

// timeKey is an Expense's effective time (#140 R7), computed on read and never
// stored or shown, as microseconds into its Period Day:
//  1. its occurred_time, when it has one;
//  2. else, when it was captured on that same Period Day, the time of day it was
//     captured at, on the wall clock of the caller's zone;
//  3. else the start of the day.
//
// Every time is an offset into its Period Day, (t - day_starts_at) mod 24h, so
// with a 04:00 start 01:30 sorts after 23:00. The Period Day of a capture is
// period.Today's, the one rule for it (wall clock, never elapsed time, so a DST
// jump cannot move where the day ends). contract/testdata/expense_order.json
// pins every branch.
func timeKey(e db.Expense, loc *time.Location, dayStartsAt time.Duration) int64 {
	startsAt := dayStartsAt.Microseconds()
	offset := func(t int64) int64 { return ((t-startsAt)%microsPerDay + microsPerDay) % microsPerDay }

	if e.OccurredTime != nil {
		t, err := period.ParseTimeOfDay(*e.OccurredTime)
		if err == nil {
			return offset(t.Microseconds())
		}
		// The column's CHECK admits only HH:MM, so this is not reached; were it,
		// the row sorts as one with no time of day, not as a failure of the page.
	}
	captured := e.CapturedAt.Time
	if period.Today(captured, loc, dayStartsAt) != occurredOn(e) {
		return 0
	}
	h, m, sec := captured.In(loc).Clock()
	return offset(int64(h)*int64(time.Hour/time.Microsecond) +
		int64(m)*int64(time.Minute/time.Microsecond) +
		int64(sec)*int64(time.Second/time.Microsecond) +
		int64(captured.Nanosecond()/1000))
}

// compareRows orders two rows ascending by the list's sort key, (occurred_on,
// effective time, captured_at, id), the page being read in its reverse.
func compareRows(a, b listRow) int {
	if c := cmp.Compare(a.expense.OccurredOn, b.expense.OccurredOn); c != 0 {
		return c
	}
	if c := cmp.Compare(a.timeKey, b.timeKey); c != 0 {
		return c
	}
	if c := cmp.Compare(a.expense.CapturedAt.Time.UnixMicro(), b.expense.CapturedAt.Time.UnixMicro()); c != 0 {
		return c
	}
	return bytes.Compare(a.expense.ID[:], b.expense.ID[:])
}

// follows reports whether the row is after the cursor in the list's order, the
// newest first: its sort key is the lesser. The statement keeps no row of a
// later day, so the date is only ever equal or less.
func (r listRow) follows(c cursor) bool {
	return compareRows(r, listRow{
		expense: db.Expense{
			OccurredOn: c.occurredOn.String(),
			CapturedAt: sqlite.NewInstant(time.UnixMicro(c.capturedAt).UTC()),
			ID:         c.id,
		},
		timeKey: c.timeKey,
	}) < 0
}

func listValidation(field, rule string) api.ListExpensesResponseObject {
	return api.ListExpenses400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": field, "rule": rule},
		},
	}
}

// cursor is the last row of a page's sort key, before the id breaks every tie.
type cursor struct {
	occurredOn period.Date
	// timeKey is the effective time as microseconds into its Period Day, the
	// computed key the order sorts by, so the next page resumes exactly after
	// the last row even where that key was derived rather than stored.
	timeKey    int64
	capturedAt int64 // microseconds since the Unix epoch (stored to the millisecond)
	id         uuid.UUID
}

// wireCursor is the cursor's one JSON spelling, base64url without padding. A
// field is a pointer so that an absent one is told from a zero.
type wireCursor struct {
	OccurredOn *string `json:"o"`
	TimeKey    *int64  `json:"k"`
	CapturedAt *int64  `json:"c"`
	ID         *string `json:"i"`
}

func encodeCursor(row listRow) string {
	on := row.expense.OccurredOn
	key := row.timeKey
	captured := row.expense.CapturedAt.Time.UnixMicro()
	id := uuid.UUID(row.expense.ID).String()
	raw, err := json.Marshal(wireCursor{OccurredOn: &on, TimeKey: &key, CapturedAt: &captured, ID: &id})
	if err != nil {
		// A struct of strings and integers cannot fail to marshal.
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

var errCursor = errors.New("not a cursor this operation produced")

// decodeCursor accepts exactly what encodeCursor writes and nothing else: the
// alphabet, one JSON object with the four keys and no others, no trailing data,
// a real calendar date with a year, a time of day inside a day, and a canonical
// UUID. Anything else is `after` / `invalid`.
func decodeCursor(s string) (cursor, error) {
	if len(s) > maxCursorBytes {
		return cursor{}, errCursor
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return cursor{}, errCursor
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var w wireCursor
	if err := dec.Decode(&w); err != nil {
		return cursor{}, errCursor
	}
	// A second value after the first, or garbage after it, is not ours.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return cursor{}, errCursor
	}
	if w.OccurredOn == nil || w.TimeKey == nil || w.CapturedAt == nil || w.ID == nil {
		return cursor{}, errCursor
	}
	date, err := period.ParseDate(*w.OccurredOn)
	if err != nil || date.Year < 1 || date.String() != *w.OccurredOn {
		return cursor{}, errCursor
	}
	if *w.TimeKey < 0 || *w.TimeKey >= microsPerDay {
		return cursor{}, errCursor
	}
	// Inside the years a timestamptz round-trips through Go, so that no integer
	// can reach the driver as an instant it cannot encode.
	if *w.CapturedAt < minCapturedAtMicros || *w.CapturedAt > maxCapturedAtMicros {
		return cursor{}, errCursor
	}
	id, err := uuid.Parse(*w.ID)
	if err != nil || id.String() != *w.ID {
		return cursor{}, errCursor
	}
	return cursor{occurredOn: date, timeKey: *w.TimeKey, capturedAt: *w.CapturedAt, id: id}, nil
}

// binCursor is the last row of a Recycle Bin page's sort key: when it was
// deleted, then its id. A different shape from the live list's, on purpose: a
// cursor names a position in ONE order, so each decoder refuses the other's.
type binCursor struct {
	deletedAt int64 // microseconds since the Unix epoch (stored to the millisecond)
	id        uuid.UUID
}

type wireBinCursor struct {
	DeletedAt *int64  `json:"d"`
	ID        *string `json:"i"`
}

func encodeBinCursor(row db.Expense) string {
	deleted := row.DeletedAt.Time.UnixMicro()
	id := uuid.UUID(row.ID).String()
	raw, err := json.Marshal(wireBinCursor{DeletedAt: &deleted, ID: &id})
	if err != nil {
		// A struct of a string and an integer cannot fail to marshal.
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeBinCursor accepts exactly what encodeBinCursor writes, under the rules
// decodeCursor holds the live one to: the alphabet, one JSON object with the two
// keys and no others, no trailing data, an instant a timestamptz round-trips,
// and a canonical UUID. Anything else, the live list's cursor included, is
// `after` / `invalid`.
func decodeBinCursor(s string) (binCursor, error) {
	if len(s) > maxCursorBytes {
		return binCursor{}, errCursor
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return binCursor{}, errCursor
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var w wireBinCursor
	if err := dec.Decode(&w); err != nil {
		return binCursor{}, errCursor
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return binCursor{}, errCursor
	}
	if w.DeletedAt == nil || w.ID == nil {
		return binCursor{}, errCursor
	}
	if *w.DeletedAt < minCapturedAtMicros || *w.DeletedAt > maxCapturedAtMicros {
		return binCursor{}, errCursor
	}
	id, err := uuid.Parse(*w.ID)
	if err != nil || id.String() != *w.ID {
		return binCursor{}, errCursor
	}
	return binCursor{deletedAt: *w.DeletedAt, id: id}, nil
}

// occurredOn is the Period Day an Expense is on. The column's CHECK admits only
// a calendar date, so the parse cannot fail.
func occurredOn(e db.Expense) period.Date {
	d, _ := period.ParseDate(e.OccurredOn)
	return d
}
