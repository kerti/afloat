package backup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Restore (docs/adr/go/0007-backups.md, "Restore"): two requests, because the
// Member sees what it will change before it runs. Inspect stages a file and
// answers the counts; Restore takes the staged file and replaces the
// Household's rows with it.
//
// The order of everything a Restore refuses, which a test pins, is the order of
// this file's calls:
//
//	inspect: the cap on the body, then Decode (a file that is not a Backup, a
//	version this binary cannot read, a cap on what it expands to or its rows), then
//	the Household it names, then its totals against its own rows, then every row
//	against the rules of a valid file, then, for a stored file, its name's hash,
//	then the Users it holds: each one the Household's, then the restoring Member
//	among them.
//
//	confirm: after the password and the handle, that the session that asked is
//	still there, then the staged file again by all of the inspect's (a Restore
//	trusts nothing it checked before the password), then the session again and the
//	pre-restore Backup, then one transaction: the session once more, the hash of
//	the live rows against the pre-restore Backup's, both checks of the Users again, the wipe and the reload
//	(an id another Household holds), the Household's settings, the totals proof,
//	the end of the Household's other sessions.

// Who is the Member a Restore is for. All of it comes from the session, never
// from the request's body and never from the file.
type Who struct {
	Member    uuid.UUID
	Household uuid.UUID
	// Session is the stored id of the session that asked (auth.SessionID), the one
	// a Restore does not end, and the one that must still be there when its
	// transaction begins. Empty keeps none and is not looked for: the routes always
	// have one. Never logged.
	Session string
}

// Inspected is what an inspect answers: the handle that Restore takes, when it
// stops working, the file's own instant and the counts.
type Inspected struct {
	Handle    string
	ExpiresAt time.Time
	TakenAt   time.Time
	Preview   Preview
}

// InspectUpload stages the Backup src carries and judges it, leaving the
// Household untouched. src is read to its end or the upload cap, whichever is
// first. A file that begins as an age file is an encrypted one and there is no
// passphrase to open it with (BACKUP_PASSPHRASE_REQUIRED); InspectUploadWith is
// the one that has one.
func (s *Service) InspectUpload(ctx context.Context, who Who, src io.Reader) (Inspected, error) {
	return s.InspectUploadWith(ctx, who, src, "")
}

// InspectUploadWith is InspectUpload for a Member who typed a passphrase: a plain
// Backup (.json.gz) ignores it, and a file that begins as an age file (told by its
// first bytes, never its name) is decrypted into the staging file with it, and
// judged only once the stream has ended cleanly. The passphrase is used once and
// kept nowhere.
func (s *Service) InspectUploadWith(ctx context.Context, who Who, src io.Reader, passphrase string) (Inspected, error) {
	br := bufio.NewReader(src)
	head, err := br.Peek(EncryptedHeadLen)
	if err != nil && !errors.Is(err, io.EOF) {
		return Inspected{}, &SourceError{Err: err}
	}
	var path string
	if IsEncrypted(head) {
		path, err = s.stager.createDecrypted(ctx, br, passphrase)
	} else {
		path, err = s.stager.create(br, UploadMaxBytes)
	}
	if err != nil {
		return Inspected{}, err
	}
	return s.inspect(ctx, who, path, nil)
}

// InspectStored stages one of the Household's own listed Backups, a pre-restore
// one included, by exact name. The file is copied, so that a retention pass
// between the inspect and the Restore cannot take it away.
func (s *Service) InspectStored(ctx context.Context, who Who, requested string) (Inspected, error) {
	f, entry, err := s.Open(who.Household, requested)
	if err != nil {
		return Inspected{}, err
	}
	defer func() { _ = f.Close() }()
	path, err := s.stager.create(f, UploadMaxBytes)
	if err != nil {
		// Over the cap is BACKUP_TOO_LARGE, as it is for an upload of the same
		// size (ruled 20 Dec 2026, R4); the handler answers it with a 422.
		return Inspected{}, err
	}
	return s.inspect(ctx, who, path, &entry.Name)
}

// inspect judges the staged file at path and, if it is one this Household may
// restore, makes it the Member's. A file that is refused is removed. stored is
// the name of the Backup the file is a copy of, nil for an upload.
func (s *Service) inspect(ctx context.Context, who Who, path string, stored *Name) (Inspected, error) {
	hash12 := ""
	if stored != nil {
		hash12 = stored.Hash12
	}
	file, err := s.judgeStaged(path, who.Household, hash12)
	if err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	rows, err := ReadRows(ctx, s.tx, who.Household)
	if err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	if err := knownMembers(file.Users, rows.Users); err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	if err := restorerIsMember(file.Users, who.Member); err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	live, err := rows.sections()
	if err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	preview, err := Compare(live, file.Sections)
	if err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	takenAt, err := sqlite.ParseInstant(file.TakenAt)
	if err != nil {
		s.stager.remove(path)
		return Inspected{}, ErrUnreadable
	}
	from := stagedFrom{takenAt: takenAt, source: sourceUpload}
	if stored != nil {
		from = stagedFrom{takenAt: stored.TakenAt, source: alertSource(stored.Kind)}
	}
	handle, expiresAt, err := s.stager.register(who.Member, who.Household, path, from)
	if err != nil {
		s.stager.remove(path)
		return Inspected{}, err
	}
	return Inspected{Handle: handle, ExpiresAt: expiresAt, TakenAt: takenAt, Preview: preview}, nil
}

// judgeStaged is judge of the file at path.
func (s *Service) judgeStaged(path string, household uuid.UUID, hash12 string) (*File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("backup: open the staged file: %w", err)
	}
	defer func() { _ = f.Close() }()
	return s.judge(f, household, hash12)
}

// judge reads the staged file and holds it to everything a file is held to
// before any row of the instance is looked at: decode, the Household it names,
// its totals, its rows, and, for a stored Backup, that its name's hash is its
// rows'. The Household is the session's, never the file's.
func (s *Service) judge(src io.Reader, household uuid.UUID, hash12 string) (*File, error) {
	decode := s.decode
	if decode == nil {
		decode = Decode
	}
	file, err := decode(src)
	if err != nil {
		return nil, err
	}
	if err := file.Verify(household.String()); err != nil {
		return nil, err
	}
	if err := file.CheckRows(); err != nil {
		return nil, err
	}
	if hash12 != "" {
		hash, err := file.ChangeHash()
		if err != nil {
			return nil, err
		}
		if hash[:len(hash12)] != hash12 {
			return nil, ErrUnreadable
		}
	}
	return file, nil
}

// knownMembers refuses a file that holds a User the Household does not have.
// A Restore writes no column of a User (N2), so it only asks that each is there.
// A User of another Household is answered the same as one nobody has: this is
// the one answer that cannot tell the two apart.
func knownMembers(fileUsers []User, live []db.User) error {
	have := make(map[string]bool, len(live))
	for _, u := range live {
		have[u.ID.String()] = true
	}
	for _, u := range fileUsers {
		if !have[u.ID] {
			return ErrUnknownMember
		}
	}
	return nil
}

// restorerIsMember refuses a file that does not hold the Member the Restore is
// for as a User who is not soft-deleted: they were not a Member when the Backup
// was taken (#373, V1, V2). It is asked after knownMembers, whose refusal no
// Member can get round (V4).
func restorerIsMember(fileUsers []User, member uuid.UUID) error {
	if !slices.Contains(liveMemberIDs(fileUsers), member.String()) {
		return ErrRestorerNotMember
	}
	return nil
}

// sessionStillThere refuses a Restore whose own session has ended since the
// request began (#406): the password check and the wait for the Household's lock
// take time, and another Member's Restore, a password change or a sign-out ends
// sessions. That Restore would replace the rows, and end every session, on the
// word of someone signed out.
//
// A Restore and an undo ask it three times: as soon as they hold the lock, so
// that someone signed out is told so rather than that the offer is over; before
// the pre-restore Backup, which could rotate an older one out, because judging a
// large file takes seconds; and in the transaction, whose answer is the one that
// counts.
func sessionStillThere(ctx context.Context, q db.Querier, who Who) error {
	if who.Session == "" {
		return nil
	}
	n, err := q.CountUserSession(ctx, db.CountUserSessionParams{ID: who.Session, UserID: who.Member})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrSessionEnded
	}
	return nil
}

// liveMemberIDs are the ids of the Users who are not soft-deleted.
func liveMemberIDs(users []User) []string {
	ids := make([]string, 0, len(users))
	for _, u := range users {
		if u.DeletedAt == nil {
			ids = append(ids, u.ID)
		}
	}
	return ids
}

// Restore replaces the Household's six tables with the staged file the handle
// names. The caller has asked for the Member's password first (D2): nothing here
// does, and nothing before it may write. It returns the pre-restore Backup that
// undoes it.
//
// The Household's lock is held throughout, so a Take now or a scheduled tick
// cannot interleave with the pre-restore Backup, and two Restores of one
// Household take turns.
func (s *Service) Restore(ctx context.Context, who Who, handle string) (Entry, error) {
	st, staged, err := s.stager.claim(who.Member, who.Household, handle)
	if err != nil {
		return Entry{}, err
	}
	if staged != nil {
		defer func() { _ = staged.Close() }()
	}
	if s.afterClaim != nil {
		s.afterClaim()
	}
	defer s.lock(who.Household)()
	if err := sessionStillThere(ctx, s.q, who); err != nil {
		return Entry{}, err
	}

	if staged == nil || !s.stager.current(who.Member, st) {
		return Entry{}, ErrHandleGone
	}

	file, load, err := s.judgeAndPrepare(staged, who.Household, "")
	if err != nil {
		return Entry{}, err
	}
	rows, err := ReadRows(ctx, s.tx, who.Household)
	if err != nil {
		return Entry{}, err
	}
	by := displayName(rows.Users, who.Member)
	pre, err := s.restoreOver(ctx, who, file, load, rows)
	if err != nil {
		return Entry{}, err
	}
	s.stager.drop(who.Member, st)
	s.alertRestore(who.Household, restoreEvent{at: s.now(), by: by, takenAt: st.from.takenAt, from: st.from.source})
	return pre, nil
}

// displayName is the Member's, as the Restore Alert names them.
func displayName(users []db.User, id uuid.UUID) string {
	for _, u := range users {
		if u.ID == id {
			return u.UserDisplayName
		}
	}
	return ""
}

// judgeAndPrepare is the file work of a Restore, done before the lock of the
// database is taken: the staged file judged, and its rows as the statements take
// them.
func (s *Service) judgeAndPrepare(src io.Reader, household uuid.UUID, hash12 string) (*File, loadSet, error) {
	file, err := s.judge(src, household, hash12)
	if err != nil {
		return nil, loadSet{}, err
	}
	load, err := prepare(file, household)
	if err != nil {
		return nil, loadSet{}, err
	}
	return file, load, nil
}

// restoreOver is what Restore and UndoRestore share, under the Household's lock:
// rows are the live rows as just read, which the pre-restore Backup holds and the
// transaction holds the Household to. It records the Restore for the undo, and
// returns that pre-restore Backup.
func (s *Service) restoreOver(ctx context.Context, who Who, file *File, load loadSet, rows Rows) (Entry, error) {
	household := who.Household
	if err := knownMembers(file.Users, rows.Users); err != nil {
		return Entry{}, err
	}
	if err := restorerIsMember(file.Users, who.Member); err != nil {
		return Entry{}, err
	}
	if err := sessionStillThere(ctx, s.q, who); err != nil {
		return Entry{}, err
	}
	// The pre-restore Backup of the current state, written before the first
	// delete. Its hash is the whole 64 digits, kept in memory: the name's 12 are
	// for listing only.
	sections, err := rows.Sections()
	if err != nil {
		return Entry{}, err
	}
	hash, err := sections.ChangeHash()
	if err != nil {
		return Entry{}, err
	}
	pre, reused, err := s.newestPreRestoreHolding(ctx, household, hash)
	if err != nil {
		return Entry{}, err
	}
	if !reused {
		if pre, _, err = s.publish(household, KindPreRestore, s.now(), sections, hash[:12]); err != nil {
			return Entry{}, err
		}
	}
	// Who the undo is for, taken from what the pre-restore Backup holds.
	members := liveMemberIDs(sections.Users)
	sections, rows = Sections{}, Rows{}

	if s.afterPreRestore != nil {
		s.afterPreRestore()
	}

	// When the Restore was made, read once, for the record and for what it
	// compares. A handler reads its clock when it starts, so a request that began
	// before this and opens a Period after the commit stamps it earlier, and that
	// Period ends the offer: the safe direction.
	restoredAt := s.now()
	settings, err := s.replace(ctx, who, file, load, hash)
	if err != nil {
		return Entry{}, err
	}
	if s.afterCommit != nil {
		s.afterCommit()
	}
	s.recordRestore(household, pre, members, load.loaded(settings), restoredAt)
	return pre, nil
}

// recordRestore writes the record the offer to undo is made from: the pre-restore
// Backup, the Members in it and the hash of what was loaded. The Restore has committed, so nothing
// here fails it: a record that cannot be made is logged, by the error alone, and
// there is no offer.
func (s *Service) recordRestore(household uuid.UUID, pre Entry, members []string, loaded Rows, restoredAt time.Time) {
	sections, err := loaded.sections()
	var hash string
	if err == nil {
		hash, err = restoredHash(sections, restoredAt)
	}
	if err == nil {
		err = s.store.writeLastRestore(household, lastRestore{preRestore: pre.Name, loadedHash: hash, restoredAt: restoredAt, members: members})
	}
	if err != nil {
		slog.Warn("backup: restore: record the restore for its undo", sqlite.ErrAttr(err))
		s.forgetRestore(household)
		return
	}
	// The Backup an earlier record spared is retention's again.
	if err := s.store.Retain(household, pre.FileName(), s.now()); err != nil {
		slog.Warn("backup: retention", sqlite.ErrAttr(err))
	}
}

func (s *Service) forgetRestore(household uuid.UUID) {
	if err := s.store.clearLastRestore(household); err != nil {
		slog.Warn("backup: remove the record of the last Restore", sqlite.ErrAttr(err))
	}
}

// loaded is the rows the transaction left, as a Backup reads them: the values the
// INSERTs bound, and the Household's row as its UPDATE returned it, which keeps
// the live deleted_at (R1). It costs no read inside the transaction's deadline.
// The conversions stop compiling if a row gains a column the INSERT does not
// bind.
func (ls loadSet) loaded(settings db.Household) Rows {
	rows := Rows{Household: settings}
	for _, p := range ls.pockets {
		rows.Pockets = append(rows.Pockets, db.Pocket(p))
	}
	for _, c := range ls.categories {
		rows.Categories = append(rows.Categories, db.Category(c))
	}
	for _, b := range ls.budgets {
		rows.Budgets = append(rows.Budgets, db.Budget(b))
	}
	for _, m := range ls.monthlyBudgets {
		rows.MonthlyBudgets = append(rows.MonthlyBudgets, db.MonthlyBudget(m))
	}
	for _, a := range ls.allocations {
		rows.Allocations = append(rows.Allocations, db.Allocation(a))
	}
	for _, e := range ls.expenses {
		rows.Expenses = append(rows.Expenses, db.Expense(e))
	}
	return rows
}

// newestPreRestoreHolding is the Household's newest pre-restore Backup when it
// already holds exactly the live rows (the whole 64-digit hash, not the name's
// 12), proven by reading it whole: a damaged one is moved aside and a new one
// written. A Restore that was refused or asked to retry has changed nothing, so
// the next try needs no second copy of the same state: written each time, the
// copies of a refused Restore would push out, at three kept, the one that undoes
// an earlier successful Restore. The error is ctx's own, so that a request that
// ended writes nothing.
func (s *Service) newestPreRestoreHolding(ctx context.Context, household uuid.UUID, hash string) (Entry, bool, error) {
	entries, err := s.List(household)
	if err != nil {
		return Entry{}, false, nil
	}
	now := s.now()
	for _, e := range entries {
		// One dated after now is never the newest (#409).
		if e.Name.Kind != KindPreRestore || e.Name.TakenAt.After(now) {
			continue
		}
		if e.Name.Hash12 != hash[:len(e.Name.Hash12)] {
			break
		}
		held, err := s.store.prove(ctx, e)
		if ended := ctx.Err(); ended != nil {
			return Entry{}, false, ended
		}
		if err != nil || held.hash != hash {
			break
		}
		return e, true, nil
	}
	return Entry{}, false, nil
}

// replace is the transaction: BEGIN IMMEDIATE, re-check, wipe, reload, prove,
// commit, all inside RestoreDeadline. The file work is done before it, and what
// is in here is statements, with one exception: the removal of the earlier
// Restore's record, one small file and a directory sync, just before the commit.
// What it costs is that a commit that fails has lost the earlier offer.
func (s *Service) replace(ctx context.Context, who Who, file *File, load loadSet, want string) (settings db.Household, err error) {
	household := who.Household
	ctx, cancel := context.WithTimeoutCause(ctx, RestoreDeadline, errRestoreDeadline)
	defer cancel()

	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return db.Household{}, settle(ctx, err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx = txguard.Mark(ctx)
	prepared := newPreparing(tx)
	defer prepared.close()
	q := db.New(prepared)

	if err := sessionStillThere(ctx, q, who); err != nil {
		return db.Household{}, settle(ctx, err)
	}

	// The re-check (G4): hash the live rows again, under the lock. If a write
	// landed since the pre-restore Backup was taken, it is in no Backup, and a
	// Restore now would lose it for good.
	live, err := readRowsOn(ctx, q, household)
	if err != nil {
		return db.Household{}, settle(ctx, err)
	}
	if !s.skipRecheck {
		sections, err := live.sections()
		if err != nil {
			return db.Household{}, err
		}
		got, err := sections.ChangeHash()
		if err != nil {
			return db.Household{}, err
		}
		if got != want {
			return db.Household{}, ErrRetry
		}
	}
	if err := knownMembers(file.Users, live.Users); err != nil {
		return db.Household{}, err
	}
	if err := restorerIsMember(file.Users, who.Member); err != nil {
		return db.Household{}, err
	}

	if err := load.apply(ctx, q, household); err != nil {
		return db.Household{}, settle(ctx, err)
	}
	settings, err = q.RestoreHouseholdSettings(ctx, load.household)
	if err != nil {
		return db.Household{}, settle(ctx, err)
	}
	if err := proveTotals(ctx, q, household, file.Totals, settings); err != nil {
		return db.Household{}, settle(ctx, err)
	}
	// Everyone else is signed out, and so are the restorer's other devices
	// (#406): a screen left open there still shows the replaced data. It is in this
	// transaction, so a Restore that fails or is told to retry signs no one out.
	// The session that asked is renewed by the handler, after the commit.
	if err := q.DeleteHouseholdSessionsExcept(ctx, db.DeleteHouseholdSessionsExceptParams{
		KeepID: who.Session, HouseholdID: household,
	}); err != nil {
		return db.Household{}, settle(ctx, err)
	}
	// The earlier Restore's record goes before the commit and the new one is
	// written after it, so that a process that dies between the two leaves no
	// offer rather than the earlier one. Not past the deadline: that commit cannot
	// happen, and a Restore that changed nothing keeps the earlier offer.
	if err := ctx.Err(); err != nil {
		return db.Household{}, settle(ctx, err)
	}
	s.forgetRestore(household)
	if err := tx.Commit(); err != nil {
		return db.Household{}, settle(ctx, err)
	}
	return settings, nil
}

// errRestoreDeadline is the cause of the transaction's context when it is
// RestoreDeadline that ended it, which tells that from the caller's own context
// ending (on the routes, the bound of the whole work, outlivingTheClient).
var errRestoreDeadline = errors.New("backup: the Restore's deadline passed")

// settle names why a statement of the transaction failed. Past the deadline,
// whatever the driver says, it is a retry, and nothing changed: the transaction
// rolls back with the context. The caller's own context ending rolls it back too,
// and is answered as what it was, never as a retry. A primary key that another
// Household's row holds is the one clash code. Any other refusal of the schema is
// a file the rules missed, which the schema stopped (the net under them), and is
// refused as one.
func settle(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil && !errors.Is(context.Cause(ctx), errRestoreDeadline):
		return fmt.Errorf("backup: restore: %w (%w)", ctx.Err(), err)
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return ErrRetry
	case errors.Is(err, ErrTotalsMismatch), errors.Is(err, ErrIDClash), errors.Is(err, ErrSessionEnded):
		return err
	case sqlite.IsConstraint(err, sqlite.CodeConstraintPrimaryKey):
		return ErrIDClash
	}
	if code, ok := sqlite.ExtendedCode(err); ok && code != 0 {
		switch code {
		case sqlite.CodeConstraintCheck, sqlite.CodeConstraintForeignKey, sqlite.CodeConstraintNotNull, sqlite.CodeConstraintUnique:
			// Logged by code only: a row's content is never in a log.
			slog.Warn("backup: restore: the schema refused a row the rules passed", slog.Int("sqlite_code", code))
			return ErrUnreadable
		}
	}
	return err
}

// loadSet is the file's rows as the statements take them, converted before the
// lock is taken: parsing 160,000 money strings is not the transaction's work.
type loadSet struct {
	pockets        []db.RestoreInsertPocketParams
	categories     []db.RestoreInsertCategoryParams
	budgets        []db.RestoreInsertBudgetParams
	monthlyBudgets []db.RestoreInsertMonthlyBudgetParams
	allocations    []db.RestoreInsertAllocationParams
	expenses       []db.RestoreInsertExpenseParams
	household      db.RestoreHouseholdSettingsParams
}

func prepare(f *File, household uuid.UUID) (loadSet, error) {
	var ls loadSet
	inst := func(s string) (sqlite.Instant, error) {
		t, err := sqlite.ParseInstant(s)
		return sqlite.NewInstant(t), err
	}
	optInst := func(s *string) (sqlite.Instant, error) {
		if s == nil {
			return sqlite.Instant{}, nil
		}
		return inst(*s)
	}
	cash := func(s string) (sqlite.Money, error) {
		d, err := decimal.NewFromString(s)
		return sqlite.NewMoney(d), err
	}
	optCash := func(s *string) (sqlite.Money, error) {
		if s == nil {
			return sqlite.Money{}, nil
		}
		return cash(*s)
	}
	optID := func(s *string) (uuid.NullUUID, error) {
		if s == nil {
			return uuid.NullUUID{}, nil
		}
		id, err := uuid.Parse(*s)
		return uuid.NullUUID{UUID: id, Valid: err == nil}, err
	}

	var err error
	fail := func() (loadSet, error) { return loadSet{}, ErrUnreadable }

	h := f.Household
	income, err := optCash(h.ExpectedMonthlyIncome)
	if err != nil {
		return fail()
	}
	created, err := inst(h.CreatedAt)
	if err != nil {
		return fail()
	}
	updated, err := inst(h.UpdatedAt)
	if err != nil {
		return fail()
	}
	ls.household = db.RestoreHouseholdSettingsParams{
		HouseholdID: household, HouseholdDisplayName: h.HouseholdDisplayName,
		ReportingCurrency: h.ReportingCurrency, PeriodStartDay: int32(h.PeriodStartDay),
		DayStartsAt: h.DayStartsAt, ExpectedMonthlyIncome: income, AllowanceMode: h.AllowanceMode,
		CreatedAt: created, UpdatedAt: updated,
	}

	ls.pockets = make([]db.RestoreInsertPocketParams, 0, len(f.Pockets))
	for _, p := range f.Pockets {
		id, err1 := uuid.Parse(p.ID)
		c, err2 := inst(p.CreatedAt)
		u, err3 := inst(p.UpdatedAt)
		d, err4 := optInst(p.DeletedAt)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			return fail()
		}
		ls.pockets = append(ls.pockets, db.RestoreInsertPocketParams{
			ID: id, HouseholdID: household, PocketDisplayName: p.PocketDisplayName, Active: p.Active,
			CreatedAt: c, UpdatedAt: u, DeletedAt: d,
		})
	}
	ls.categories = make([]db.RestoreInsertCategoryParams, 0, len(f.Categories))
	for _, cat := range f.Categories {
		id, err1 := uuid.Parse(cat.ID)
		c, err2 := inst(cat.CreatedAt)
		u, err3 := inst(cat.UpdatedAt)
		d, err4 := optInst(cat.DeletedAt)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			return fail()
		}
		ls.categories = append(ls.categories, db.RestoreInsertCategoryParams{
			ID: id, HouseholdID: household, CategoryDisplayName: cat.CategoryDisplayName, Bucket: cat.Bucket,
			Active: cat.Active, CreatedAt: c, UpdatedAt: u, DeletedAt: d,
		})
	}
	ls.budgets = make([]db.RestoreInsertBudgetParams, 0, len(f.Budgets))
	for _, b := range f.Budgets {
		c, err := inst(b.CreatedAt)
		if err != nil {
			return fail()
		}
		ls.budgets = append(ls.budgets, db.RestoreInsertBudgetParams{HouseholdID: household, YearMonth: b.YearMonth, CreatedAt: c})
	}
	ls.monthlyBudgets = make([]db.RestoreInsertMonthlyBudgetParams, 0, len(f.MonthlyBudgets))
	for _, m := range f.MonthlyBudgets {
		amount, err1 := cash(m.MonthlyBudget)
		u, err2 := inst(m.UpdatedAt)
		if err := errors.Join(err1, err2); err != nil {
			return fail()
		}
		ls.monthlyBudgets = append(ls.monthlyBudgets, db.RestoreInsertMonthlyBudgetParams{
			HouseholdID: household, YearMonth: m.YearMonth, MonthlyBudget: amount, UpdatedAt: u,
		})
	}
	ls.allocations = make([]db.RestoreInsertAllocationParams, 0, len(f.Allocations))
	for _, a := range f.Allocations {
		cat, err1 := uuid.Parse(a.CategoryID)
		amount, err2 := optCash(a.Allocation)
		u, err3 := inst(a.UpdatedAt)
		if err := errors.Join(err1, err2, err3); err != nil {
			return fail()
		}
		ls.allocations = append(ls.allocations, db.RestoreInsertAllocationParams{
			HouseholdID: household, YearMonth: a.YearMonth, CategoryID: cat, Allocation: amount, UpdatedAt: u,
		})
	}
	ls.expenses = make([]db.RestoreInsertExpenseParams, 0, len(f.Expenses))
	for _, e := range f.Expenses {
		id, err1 := uuid.Parse(e.ID)
		pocket, err2 := uuid.Parse(e.PocketID)
		category, err3 := optID(e.CategoryID)
		owner, err4 := optID(e.OwnerUserID)
		amount, err5 := cash(e.Amount)
		captured, err6 := inst(e.CapturedAt)
		c, err7 := inst(e.CreatedAt)
		u, err8 := inst(e.UpdatedAt)
		d, err9 := optInst(e.DeletedAt)
		if err := errors.Join(err1, err2, err3, err4, err5, err6, err7, err8, err9); err != nil {
			return fail()
		}
		ls.expenses = append(ls.expenses, db.RestoreInsertExpenseParams{
			ID: id, HouseholdID: household, OccurredOn: e.OccurredOn, OccurredTime: e.OccurredTime,
			CapturedAt: captured, Amount: amount, Currency: e.Currency, PocketID: pocket, CategoryID: category,
			Description: e.Description, Ownership: e.Ownership, OwnerUserID: owner,
			CreatedAt: c, UpdatedAt: u, DeletedAt: d,
		})
	}
	return ls, nil
}

// apply wipes the Household's six tables, children first, and reloads them,
// parents first, with plain INSERT. Every statement carries the session's
// household, never anything in the file.
func (ls loadSet) apply(ctx context.Context, q *db.Queries, household uuid.UUID) error {
	for _, wipe := range []func(context.Context, uuid.UUID) error{
		q.RestoreWipeExpenses, q.RestoreWipeAllocations, q.RestoreWipeMonthlyBudgets,
		q.RestoreWipeBudgets, q.RestoreWipeCategories, q.RestoreWipePockets,
	} {
		if err := wipe(ctx, household); err != nil {
			return err
		}
	}
	return ls.insert(ctx, q)
}

// insert reloads the six tables, parents first, with plain INSERT. It is the half
// of apply that `afloat restore` shares: an instance with no Household has
// nothing to wipe, and the command never deletes.
func (ls loadSet) insert(ctx context.Context, q *db.Queries) error {
	for _, p := range ls.pockets {
		if err := q.RestoreInsertPocket(ctx, p); err != nil {
			return err
		}
	}
	for _, c := range ls.categories {
		if err := q.RestoreInsertCategory(ctx, c); err != nil {
			return err
		}
	}
	for _, b := range ls.budgets {
		if err := q.RestoreInsertBudget(ctx, b); err != nil {
			return err
		}
	}
	for _, m := range ls.monthlyBudgets {
		if err := q.RestoreInsertMonthlyBudget(ctx, m); err != nil {
			return err
		}
	}
	for _, a := range ls.allocations {
		if err := q.RestoreInsertAllocation(ctx, a); err != nil {
			return err
		}
	}
	for _, e := range ls.expenses {
		if err := q.RestoreInsertExpense(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

// proveTotals sums what the transaction inserted, in the database, and compares
// it with the file's own totals before the commit (Q5, D6): the counts of the
// six tables, the sums of the money columns, and the Expenses of each calendar
// month. A difference is BACKUP_TOTALS_MISMATCH and the transaction rolls back.
// The in-app Restore inserts no User and so counts none; `afloat restore`, which
// inserts them, counts its own in the database after this proof (load.go).
func proveTotals(ctx context.Context, q *db.Queries, household uuid.UUID, want Totals, settings db.Household) error {
	for _, c := range []struct {
		count func(context.Context, uuid.UUID) (int64, error)
		want  int
	}{
		{q.RestoreCountPockets, want.Rows.Pockets},
		{q.RestoreCountCategories, want.Rows.Categories},
		{q.RestoreCountBudgets, want.Rows.Budgets},
		{q.RestoreCountMonthlyBudgets, want.Rows.MonthlyBudgets},
		{q.RestoreCountAllocations, want.Rows.Allocations},
		{q.RestoreCountExpenses, want.Rows.Expenses},
	} {
		got, err := c.count(ctx, household)
		if err != nil {
			return err
		}
		if got != int64(c.want) {
			return ErrTotalsMismatch
		}
	}

	income := new(big.Int)
	if settings.ExpectedMonthlyIncome.Valid {
		income.SetInt64(settings.ExpectedMonthlyIncome.Decimal.Shift(4).IntPart())
	}
	monthly, err := q.RestoreSumMonthlyBudgets(ctx, household)
	if err != nil {
		return err
	}
	allocations, err := q.RestoreSumAllocations(ctx, household)
	if err != nil {
		return err
	}
	expenses, err := q.RestoreSumExpenses(ctx, household)
	if err != nil {
		return err
	}
	if formatMoney(income) != want.Sums.ExpectedMonthlyIncome ||
		formatMoney(halves(monthly.Whole, monthly.Frac)) != want.Sums.MonthlyBudgets ||
		formatMoney(halves(allocations.Whole, allocations.Frac)) != want.Sums.Allocations ||
		formatMoney(halves(expenses.Whole, expenses.Frac)) != want.Sums.Expenses {
		return ErrTotalsMismatch
	}

	months, err := q.RestoreSumExpensesByMonth(ctx, household)
	if err != nil {
		return err
	}
	got := make([]MonthTotal, 0, len(months))
	for _, m := range months {
		got = append(got, MonthTotal{Month: m.Month, Amount: formatMoney(halves(m.Whole, m.Frac))})
	}
	if !slices.Equal(got, want.ExpensesByMonth) {
		return ErrTotalsMismatch
	}
	return nil
}

// halves is a sum taken in two exact halves, whole units and ten-thousandths,
// as one number in ten-thousandths.
func halves(whole, frac int64) *big.Int {
	n := big.NewInt(whole)
	n.Mul(n, big.NewInt(scale))
	return n.Add(n, big.NewInt(frac))
}
