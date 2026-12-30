package auth_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
)

// The retention and the sweep (BOOTSTRAP.md §5.1.1, #110). What a quiet gap does
// to the key being written is pinned by the shared fixture
// (backoff_fixture_test.go); these are the rest: the other rows, every key kind,
// the bound, and concurrency.

// retentionOf is how long an email:, ip: or register-ip: key's backoff must
// have been over for it to be forgotten.
func retentionOf() time.Duration {
	return time.Duration(auth.LoginRetentionMultipleForTest()) * testMaxBackoff
}

// dayOf is the same for a current-password: key, as the shared fixture pins it.
func dayOf(t *testing.T) time.Duration {
	t.Helper()
	fx, _, maxBackoff := loadBackoffFixture(t)
	return fx.currentPasswordRetention(t, maxBackoff)
}

// every key kind the table holds.
var keyKinds = []string{
	"ip:203.0.113.7",
	"email:swept@example.com",
	"register-ip:203.0.113.7",
	"current-password:00000000-0000-0000-0000-000000000001",
}

// seedAttempt writes a row whose backoff ended endedAgo ago, by the
// application's clock: the one the failure write and the sweep measure by.
func (h harness) seedAttempt(t *testing.T, key string, failures int, endedAgo time.Duration) {
	t.Helper()
	ended := h.now().Add(-endedAgo)
	if _, err := h.tdb.Pool.Exec(context.Background(), `
		INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES (?1, ?2, ?3, ?3)`,
		key, failures, sqlite.FormatInstant(ended)); err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
}

func (h harness) hasAttempt(t *testing.T, key string) bool {
	t.Helper()
	var n int
	if err := h.tdb.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM login_attempts WHERE key = ?1`, key).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", key, err)
	}
	return n == 1
}

func (h harness) sweepParams(t *testing.T) db.SweepLoginAttemptsParams {
	t.Helper()
	return db.SweepLoginAttemptsParams{
		Cutoff:                sqlite.Instant{Time: h.now().Add(-retentionOf()), Valid: true},
		CurrentPasswordCutoff: sqlite.Instant{Time: h.now().Add(-dayOf(t)), Valid: true},
		CurrentPasswordPrefix: "current-password:",
		Batch:                 int64(auth.LoginSweepBatchForTest()),
	}
}

// AFLOAT_LOGIN_MAX_BACKOFF can be set so high that twice it is longer than a
// day. A current-password: key is then kept as long as the others, never less.
func TestCurrentPasswordIsNeverRetainedForLessThanTheOtherKeys(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		maxBackoff, others, currentPassword time.Duration
	}{
		{maxBackoff: 5 * time.Minute, others: 10 * time.Minute, currentPassword: day},
		{maxBackoff: 12 * time.Hour, others: day, currentPassword: day},
		{maxBackoff: 13 * time.Hour, others: 26 * time.Hour, currentPassword: 26 * time.Hour},
	} {
		if got := auth.LoginRetentionForTest("email:a@example.com", c.maxBackoff); got != c.others {
			t.Errorf("at %s: email: retained %s, want %s", c.maxBackoff, got, c.others)
		}
		key := auth.CurrentPasswordKey(uuid.Nil)
		if got := auth.LoginRetentionForTest(key, c.maxBackoff); got != c.currentPassword {
			t.Errorf("at %s: current-password: retained %s, want %s", c.maxBackoff, got, c.currentPassword)
		}
	}
}

// A failed login deletes the rows of other keys whose backoff ended past their
// kind's retention, and nothing else: a current-password: row is kept for a day,
// the other kinds for the shorter one (#448).
func TestAFailedLoginSweepsStaleRowsOfEveryKeyKind(t *testing.T) {
	h := newHarness(t, time.Now)
	retentions := map[string]time.Duration{}
	for _, key := range keyKinds {
		retentions[key] = retentionOf()
		if strings.HasPrefix(key, "current-password:") {
			retentions[key] = dayOf(t)
		}
	}
	// The suffix, not a prefix: the key has to stay of its kind.
	for _, key := range keyKinds {
		h.seedAttempt(t, key+"/stale", 7, retentions[key]+time.Minute)
		h.seedAttempt(t, key+"/recent", 7, retentions[key]-time.Minute)
	}
	// Still inside its window: not ended at all.
	if _, err := h.tdb.Pool.Exec(context.Background(), `
		INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES ('ip:armed', 3, ?1, '2026-11-23T00:00:00.000Z')`, h.now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	if _, is := h.login(ipContext("198.51.100.30"), t, "nobody@example.com", "not the password").(api.LocalLogin401JSONResponse); !is {
		t.Fatal("want INVALID_CREDENTIALS")
	}

	for _, key := range keyKinds {
		if h.hasAttempt(t, key+"/stale") {
			t.Errorf("a stale %q row survived", key)
		}
		if !h.hasAttempt(t, key+"/recent") {
			t.Errorf("a row inside its retention was deleted: %q", key)
		}
	}
	if !h.hasAttempt(t, "ip:armed") {
		t.Error("a key inside its window was deleted")
	}
	for _, key := range []string{"email:nobody@example.com", "ip:198.51.100.30"} {
		if !h.hasAttempt(t, key) {
			t.Errorf("the failure just recorded is missing: %q", key)
		}
	}
}

// current-password: keys sort before every other kind, and more than a batch of
// them can be past the shorter retention while still inside their day. They are
// left out of the batch, not filtered from it, or they would fill every sweep and
// the stale rows behind them would never be reached.
func TestRowsStillInsideTheirDayDoNotFillTheSweepBatch(t *testing.T) {
	h := newHarness(t, time.Now)
	held := auth.LoginSweepBatchForTest() + 10
	if _, err := h.tdb.Pool.Exec(context.Background(), `
		INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at)
		WITH RECURSIVE n(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM n WHERE n < ?3)
		SELECT 'current-password:' || n, 3, ?1, ?2 FROM n`, h.now().Add(-time.Hour), h.now(), held); err != nil {
		t.Fatal(err)
	}
	h.seedAttempt(t, "ip:stale", 3, retentionOf()+time.Minute)

	if _, is := h.login(ipContext("198.51.100.31"), t, "nobody@example.com", "not the password").(api.LocalLogin401JSONResponse); !is {
		t.Fatal("want INVALID_CREDENTIALS")
	}

	if h.hasAttempt(t, "ip:stale") {
		t.Error("the stale row behind the held ones was never reached")
	}
	// Plus the email: and ip: rows of the failure itself.
	if left := h.loginAttemptRows(t); left != held+2 {
		t.Errorf("%d rows left, want %d", left, held+2)
	}
}

// The gate itself, on a clock the test moves: 11 minutes of quiet, which would
// forget any other key, leaves the count; a day forgets it; and the right
// password clears it at once (#448).
func TestCurrentPasswordCountLastsADayAndTheRightPasswordClearsIt(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	h := newHarness(t, func() time.Time { return at })
	m := h.seedMemberAlone(t, "owner@example.com")
	key := currentPasswordKey(m)
	verify := func(password string, want auth.CurrentPasswordOutcome) {
		t.Helper()
		if got := h.auth.VerifyCurrentPassword(context.Background(), "test", "test_refused", m.id, password); got.Outcome != want {
			t.Fatalf("outcome %v, want %v", got.Outcome, want)
		}
	}

	for range 3 {
		verify("not the password", auth.CurrentPasswordWrong)
		at = at.Add(testMaxBackoff)
	}
	at = at.Add(11 * time.Minute)
	verify("not the password", auth.CurrentPasswordWrong)
	if got := h.failureCount(t, key); got != 4 {
		t.Errorf("11 minutes of quiet: count %d, want 4", got)
	}

	at = at.Add(dayOf(t) + time.Minute)
	verify("not the password", auth.CurrentPasswordWrong)
	if got := h.failureCount(t, key); got != 1 {
		t.Errorf("a day of quiet: count %d, want 1", got)
	}

	at = at.Add(testMaxBackoff)
	verify(m.password, auth.CurrentPasswordVerified)
	if h.hasAttempt(t, key) {
		t.Error("the right password left the count behind")
	}
}

// Tries sent at the same moment are checked one at a time: the first one's
// failure is recorded before the next reads the throttle, so a burst gets one
// guess per window and not one per Argon2 permit (#448).
func TestABurstOfWrongCurrentPasswordsGetsOneGuessPerWindow(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	h := newHarness(t, func() time.Time { return at })
	m := h.seedMemberAlone(t, "owner@example.com")
	const windows, burst = 5, 16
	for window := range windows {
		outcomes := make(chan auth.CurrentPasswordOutcome, burst)
		var wg sync.WaitGroup
		for range burst {
			wg.Go(func() {
				outcomes <- h.auth.VerifyCurrentPassword(context.Background(), "test", "test_refused", m.id, "not the password").Outcome
			})
		}
		wg.Wait()
		close(outcomes)
		got := map[auth.CurrentPasswordOutcome]int{}
		for o := range outcomes {
			got[o]++
		}
		if got[auth.CurrentPasswordWrong] != 1 || got[auth.CurrentPasswordThrottled] != burst-1 {
			t.Fatalf("window %d: outcomes %v, want one checked and the rest throttled", window, got)
		}
		at = at.Add(testMaxBackoff)
	}
	if got := h.failureCount(t, currentPasswordKey(m)); got != windows {
		t.Errorf("count %d, want %d", got, windows)
	}
}

// The prefix is tested at the start of the key and nowhere else: an email: key
// holds text a visitor typed, and must not buy itself a day.
func TestAKeyThatOnlyContainsThePrefixIsSweptAsItsOwnKind(t *testing.T) {
	h := newHarness(t, time.Now)
	const typed = "email:current-password:someone@example.com"
	h.seedAttempt(t, typed, 3, retentionOf()+time.Minute)
	if _, is := h.login(ipContext("198.51.100.32"), t, "nobody@example.com", "not the password").(api.LocalLogin401JSONResponse); !is {
		t.Fatal("want INVALID_CREDENTIALS")
	}
	if h.hasAttempt(t, typed) {
		t.Error("the row was kept as a current-password: one")
	}
}

// A registration is a failure-write too, so it sweeps, and register-ip: decays
// with the rest. The cap is 5 minutes at the default: a count that had not
// decayed would put the second registration of a returning address at it.
func TestRegisterCountDecaysAfterAQuietGap(t *testing.T) {
	h := newHarness(t, time.Now)
	ctx := ipContext("203.0.113.40")
	const key = "register-ip:203.0.113.40"
	h.seedAttempt(t, key, 12, retentionOf()+time.Minute)
	h.seedAttempt(t, "register-ip:203.0.113.41", 12, retentionOf()+time.Minute)

	h.registerOK(ctx, t, "first@example.com")
	if failures, window := h.rowOf(t, key); failures != 1 || window != testFirstBackoff.Seconds() {
		t.Errorf("after a quiet gap: count %d, window %gs; want 1 and %s", failures, window, testFirstBackoff)
	}
	if h.hasAttempt(t, "register-ip:203.0.113.41") {
		t.Error("another address's stale register-ip: row survived the sweep")
	}

	h.expireBackoff(t)
	h.registerOK(ctx, t, "second@example.com")
	failures, window := h.rowOf(t, key)
	if failures != 2 || window >= testMaxBackoff.Seconds() {
		t.Errorf("second registration after the gap: count %d, window %gs; want 2, well under the %s cap", failures, window, testMaxBackoff)
	}
}

// A NULL backoff_until (none is written today) is judged by updated_at when its
// own key is written, so it restarts like any stale row. The sweep does not
// look for such rows: it serves the partial index on backoff_until.
func TestAStaleNullBackoffRowRestartsWhenItsOwnKeyIsWritten(t *testing.T) {
	h := newHarness(t, time.Now)
	ctx := context.Background()
	if _, err := h.tdb.Pool.Exec(ctx, `
		INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES ('ip:null-own', 9, NULL, ?1)`, h.now().Add(-(retentionOf() + time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := h.auth.RecordLoginFailureForTest(ctx, "ip:null-own", h.now()); err != nil {
		t.Fatal(err)
	}
	if failures, _ := h.rowOf(t, "ip:null-own"); failures != 1 {
		t.Errorf("a stale NULL-backoff row's own key is at %d, want 1", failures)
	}
}

// One sweep deletes at most a batch, so a backlog costs no request a long lock;
// the next failure takes the next batch.
func TestSweepIsBounded(t *testing.T) {
	h := newHarness(t, time.Now)
	ctx := context.Background()
	batch := auth.LoginSweepBatchForTest()
	total := 2*batch + 7
	if _, err := h.tdb.Pool.Exec(ctx, `
		INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at)
		WITH RECURSIVE n(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM n WHERE n < ?3)
		SELECT 'ip:backlog-' || n, 3, ?1, ?2 FROM n`, h.now().Add(-(retentionOf() + time.Minute)), h.now(), total); err != nil {
		t.Fatal(err)
	}

	for want := total - batch; want > 0; want -= batch {
		deleted, err := h.tdb.Queries.SweepLoginAttempts(ctx, h.sweepParams(t))
		if err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if int(deleted) != batch {
			t.Fatalf("a sweep deleted %d rows, want the batch of %d", deleted, batch)
		}
		if left := h.loginAttemptRows(t); left != want {
			t.Fatalf("%d rows left, want %d", left, want)
		}
	}
	deleted, err := h.tdb.Queries.SweepLoginAttempts(ctx, h.sweepParams(t))
	if err != nil || int(deleted) != 7 {
		t.Fatalf("last sweep deleted %d rows (%v), want 7", deleted, err)
	}
}

// Failure-writes and sweeps in flight together neither deadlock nor lose a
// row: every stale row goes exactly once, and the keys being recorded, which
// the sweeps are also racing for, end with a count that makes sense.
func TestConcurrentFailureWritesDoNotDeadlock(t *testing.T) {
	h := newHarness(t, time.Now)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const stale = 400
	if _, err := h.tdb.Pool.Exec(ctx, `
		INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at)
		WITH RECURSIVE n(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM n WHERE n < ?3)
		SELECT 'ip:stale-' || n, 3, ?1, ?2 FROM n`, h.now().Add(-(retentionOf() + time.Minute)), h.now(), stale); err != nil {
		t.Fatal(err)
	}

	sweep := h.sweepParams(t)
	const workers = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		deleted int64
		errs    []error
	)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 30 {
				// Half the writes land on a key a sweep is about to delete.
				key := fmt.Sprintf("ip:stale-%d", 1+(w*30+i)%stale)
				if i%2 == 1 {
					key = fmt.Sprintf("ip:live-%d", w)
				}
				if err := h.auth.RecordLoginFailureForTest(ctx, key, h.now()); err != nil {
					mu.Lock()
					errs = append(errs, fmt.Errorf("record %s: %w", key, err))
					mu.Unlock()
					return
				}
				n, err := h.tdb.Queries.SweepLoginAttempts(ctx, sweep)
				mu.Lock()
				if err != nil {
					errs = append(errs, fmt.Errorf("sweep: %w", err))
				}
				deleted += n
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d failures, the first: %v", len(errs), errs[0])
	}

	// Nothing stale is left once the sweeps have drained, and nothing was
	// deleted twice or deleted that was not stale: what remains is the live
	// keys and the stale keys a failure-write restarted (count 1, current).
	for {
		n, err := h.tdb.Queries.SweepLoginAttempts(ctx, h.sweepParams(t))
		if err != nil {
			t.Fatal(err)
		}
		deleted += n
		if n == 0 {
			break
		}
	}
	var staleLeft int
	if err := h.tdb.Pool.QueryRow(ctx, `
		SELECT count(*) FROM login_attempts WHERE backoff_until < ?1`,
		h.now().Add(-retentionOf())).Scan(&staleLeft); err != nil {
		t.Fatal(err)
	}
	if staleLeft != 0 {
		t.Errorf("%d stale rows left after the sweeps drained", staleLeft)
	}
	if left := int64(h.loginAttemptRows(t)); deleted+left < stale {
		t.Errorf("%d deleted and %d left of %d stale rows: rows vanished", deleted, left, stale)
	}
	var tooHigh int
	if err := h.tdb.Pool.QueryRow(ctx, `SELECT count(*) FROM login_attempts WHERE key LIKE 'ip:stale-%' AND failure_count <> 1`).Scan(&tooHigh); err != nil {
		t.Fatal(err)
	}
	if tooHigh != 0 {
		t.Errorf("%d restarted keys were incremented from their stale count instead of restarting at 1", tooHigh)
	}
}

// A sweep that waits on a stale row a concurrent failure is arming keeps the
// row: the DELETE re-checks staleness against the version it waited for. With
// the predicate only in the subselect, the subselect's snapshot still saw the
// row stale and the armed failure was deleted (#249 review).
func TestASweepKeepsARowAConcurrentFailureArmedWhileItWaited(t *testing.T) {
	h := newHarness(t, time.Now)
	ctx := context.Background()
	const key = "ip:armed-mid-sweep"
	h.seedAttempt(t, key, 4, retentionOf()+time.Minute)

	tx, err := h.tdb.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE login_attempts SET failure_count = 1, backoff_until = ?2, updated_at = ?3 WHERE key = ?1`,
		key, sqlite.FormatInstant(h.now().Add(time.Minute)), sqlite.FormatInstant(h.now())); err != nil {
		t.Fatal(err)
	}

	sweep := h.sweepParams(t)
	swept := make(chan error, 1)
	go func() {
		_, err := h.tdb.Queries.SweepLoginAttempts(ctx, sweep)
		swept <- err
	}()

	// Commit only once the sweep is queued for the connection this holds.
	h.tdb.WaitForConnectionWaiter(t)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-swept; err != nil {
		t.Fatal(err)
	}
	if !h.hasAttempt(t, key) {
		t.Fatal("the sweep deleted a row armed while it waited")
	}
}
