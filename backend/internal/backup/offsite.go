package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
)

// The per-Household layer over internal/offsite (ADR 0007, Off-site storage):
// each Household's settings in the one file beside the database, the uploader
// that catches the destination up with the Backups on the volume, and what the
// list says about both. internal/offsite is only the transport; the names, the
// Households and the state are here.

// Dialer builds the client for one destination. `serve` hands the real one
// (offsite.New); a test hands a fake behind the same Store seam, so no test and
// no conformance case ever connects anywhere.
type Dialer func(offsite.Config) (offsite.Store, error)

// DialS3 is the real Dialer.
func DialS3(cfg offsite.Config) (offsite.Store, error) {
	c, err := offsite.New(cfg)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// ErrOffsiteNeedsAttention is the settings file being there and not usable
// (unreadable, not valid JSON of the expected shape, or holding a setting that
// fails its checks). Off-site is then off for every Household until someone
// looks, and nothing else about the app changes.
var ErrOffsiteNeedsAttention = errors.New("backup: the off-site settings file needs attention")

// ErrOffsiteNotSet is an operation on a Household that has no off-site settings
// (a destination; a Backup passphrase alone is not off-site storage).
var ErrOffsiteNotSet = errors.New("backup: the Household has no off-site storage")

// ErrOffsiteTestRunning is a connection test while another of the same
// Household's is running.
var ErrOffsiteTestRunning = errors.New("backup: a connection test is already running for the Household")

// ErrPassphraseNotSet is a save of off-site storage while the Household has no
// Backup passphrase: there is never a destination without one (#377, R4).
var ErrPassphraseNotSet = errors.New("backup: the Household has no Backup passphrase")

// ErrPassphraseUsedByMail is a clear of the Backup passphrase while any Member
// of the Household has Backups by mail on (ADR 0009, M17).
var ErrPassphraseUsedByMail = errors.New("backup: the Backup passphrase is used by Backups by mail")

// ErrPassphraseUsedByOffsite is a clear of the Backup passphrase while off-site
// storage is set (ADR 0009, M17). The Member removes off-site storage first.
var ErrPassphraseUsedByOffsite = errors.New("backup: the Backup passphrase is used by off-site storage")

// ErrOffsiteGenerationTooHigh is a save that lists a destination holding objects
// under a key generation that would push N past MaxKeyGeneration (#389, K1).
var ErrOffsiteGenerationTooHigh = errors.New("backup: the destination holds a key generation too high to use")

// UnreachableError is a call that could not use the destination: a save refused
// because the one listing it makes, to choose the key generation, failed, or a
// read of the destination. Reason is one of the ten categories of internal/offsite
// and never the provider's words (the contract's OffsiteCategory).
type UnreachableError struct {
	Reason offsite.Category
}

func (e *UnreachableError) Error() string {
	return "backup: off-site storage unreachable: " + string(e.Reason)
}

// OffsiteState is what the status line says (the contract's OffsiteState).
type OffsiteState string

const (
	OffsiteNotSet         OffsiteState = "not_set"
	OffsiteSet            OffsiteState = "set"
	OffsiteFailing        OffsiteState = "failing"
	OffsiteNeedsAttention OffsiteState = "needs_attention"
)

// OffsiteStatus is what the list reads of one Household's off-site state: the
// label's state and which Backups the destination holds. The instant and the
// failure's detail are Live's (the status route's).
type OffsiteStatus struct {
	State OffsiteState
	// held is the file names of the Backups the destination was seen to hold
	// under the current key generation. It is nil until this process has listed
	// the destination, so until then no Backup is claimed to be off-site.
	held map[string]struct{}
}

// Holds reports whether the destination is known to hold the Backup: the
// listing succeeded and carried it, or this process uploaded it. A pre-restore
// Backup never does.
func (s OffsiteStatus) Holds(e Entry) bool {
	if e.Name.Kind == KindPreRestore {
		return false
	}
	_, ok := s.held[e.FileName()]
	return ok
}

// destination is one Household's state about one destination. It is replaced,
// never edited across destinations: the fingerprint is what tells them apart.
type destination struct {
	fingerprint string
	listed      bool
	held        map[string]struct{}
	// lastOffsite is the taken_at of the newest Backup the destination is known to
	// hold under the current key generation, from the run's listing and from what
	// it uploaded; zero until then. A name dated after the application's clock is
	// not counted (ADR 0007, S3).
	lastOffsite time.Time
	// failure is the streak the destination's runs are in, nil after a clean run.
	// Its Since is the streak file's, which outlives this memory.
	failure *OffsiteFailure
}

// encryptFunc is offsite.Encrypt's shape.
type encryptFunc func(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error

// OffsiteDeps is what Offsite is built from.
type OffsiteDeps struct {
	// Dir is the settings directory, beside the database (offsite.DirFor).
	Dir   string
	Store *Store
	// Querier reads and clears the Members' mail marks (ADR 0009, M16 and M17).
	Querier db.Querier
	// Now is the application's clock, passed in and never read from the system.
	Now  func() time.Time
	Dial Dialer
}

// Offsite is the per-Household layer: settings, status and the uploader. It is
// safe for concurrent use; the uploader's runs are serial.
type Offsite struct {
	settings *offsite.SettingsFile
	store    *Store
	q        db.Querier
	now      func() time.Time
	dial     Dialer
	// encrypt is offsite.Encrypt, for what is uploaded and what is mailed. It has
	// no option or setting: only a test of this package replaces it, with a
	// cheaper work factor in the same format, and encrypt_test.go holds the
	// default. The connection test's probe is internal/offsite's own.
	encrypt encryptFunc

	// streaks is the failure streaks kept on disk, and alerts who sends their
	// mails; nil sends none.
	streaks *streaks
	alerts  offsiteAlerts

	// cfg makes "read the settings and register the run" one step against "write
	// the settings and cancel the run": a run that read the old destination is
	// registered before the change that replaces it is made, so that change
	// cancels it, and a run that starts after sees the new one. Held only for a
	// file read or write, never across the network.
	cfg sync.Mutex
	// changeListTimeout is passphraseListTimeout; only a test of this package
	// replaces it.
	changeListTimeout time.Duration
	// afterRegister is a test's seam: it runs once a run has read its settings and
	// registered its cancel, which is where a Remove or a Save must find it.
	afterRegister func(householdID uuid.UUID)

	// attention is NeedsAttention's last answer.
	attention attentionVerdict

	mu      sync.Mutex
	dests   map[uuid.UUID]*destination
	running map[uuid.UUID]context.CancelFunc
	locks   map[uuid.UUID]*sync.Mutex
	pending map[uuid.UUID]struct{}
	testing map[uuid.UUID]struct{} // the Households whose connection test is running
	all     bool
	wake    chan struct{}

	// presses is each Household's press of Take a Backup now, and runSeq the
	// number of the last run to start for it: a press is answered by a run
	// numbered above runSeq as it stood at the press, so one already in flight
	// never answers it. Both are under mu. They belong to the Household and not to
	// the destination, so a change of destination cannot lose a press.
	presses map[uuid.UUID]*press
	runSeq  map[uuid.UUID]uint64
}

// NewOffsite is the layer over d.
func NewOffsite(d OffsiteDeps) *Offsite {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	dial := d.Dial
	if dial == nil {
		dial = DialS3
	}
	return &Offsite{
		settings: offsite.NewSettingsFile(d.Dir),
		streaks:  loadStreaks(d.Dir),
		store:    d.Store,
		q:        d.Querier,
		now:      now,
		dial:     dial,
		encrypt:  offsite.Encrypt,
		dests:    map[uuid.UUID]*destination{},
		running:  map[uuid.UUID]context.CancelFunc{},
		locks:    map[uuid.UUID]*sync.Mutex{},
		pending:  map[uuid.UUID]struct{}{},
		testing:  map[uuid.UUID]struct{}{},
		presses:  map[uuid.UUID]*press{},
		runSeq:   map[uuid.UUID]uint64{},
		wake:     make(chan struct{}, 1),

		changeListTimeout: passphraseListTimeout,
	}
}

// fingerprint is a hash of what makes one destination: the endpoint, bucket,
// region, path style, access key and key generation (the passphrase is in it
// through N). The secret key is not, and nothing here is held in the clear.
func fingerprint(s offsite.Settings) string {
	h := sha256.New()
	for _, part := range []string{s.Endpoint, s.Bucket, s.Region, strconv.FormatBool(s.PathStyle), s.AccessKey, strconv.Itoa(s.KeyGeneration)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (o *Offsite) lock(id uuid.UUID) func() {
	o.mu.Lock()
	l, ok := o.locks[id]
	if !ok {
		l = new(sync.Mutex)
		o.locks[id] = l
	}
	o.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Settings is a Household's stored settings, or the zero Settings. The error is
// ErrOffsiteNeedsAttention when the file cannot be used. Callers hand the result
// to a Member only through the wire's booleans.
func (o *Offsite) Settings(householdID uuid.UUID) (offsite.Settings, error) {
	s, err := o.settings.Get(householdID.String())
	if err != nil {
		return offsite.Settings{}, fmt.Errorf("%w: %w", ErrOffsiteNeedsAttention, err)
	}
	return s, nil
}

// NeedsAttention is ErrOffsiteNeedsAttention's condition for the instance and no
// Household: the settings file is there, or cannot be checked, and cannot be
// used. GET /health calls it on every probe with nobody signed in, so the file
// is read at most once per attentionFor, by one caller while the others wait.
func (o *Offsite) NeedsAttention() bool {
	v := &o.attention
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.readAt.IsZero() || time.Since(v.readAt) >= attentionFor {
		_, err := offsite.LoadAll(o.settings.Dir())
		v.needed, v.readAt = err != nil, time.Now()
	}
	return v.needed
}

// ForgetAttention drops NeedsAttention's kept answer, as a restart does. The
// conformance suite calls it, which changes the file under a running server.
func (o *Offsite) ForgetAttention() {
	o.attention.mu.Lock()
	defer o.attention.mu.Unlock()
	o.attention.readAt = time.Time{}
}

// attentionFor is how long NeedsAttention's answer is kept.
const attentionFor = 5 * time.Second

// attentionVerdict is a kept answer. readAt is the real clock's and not the
// application's: it measures an age, on the monotonic reading, and names no date.
type attentionVerdict struct {
	mu     sync.Mutex
	needed bool
	readAt time.Time
}

// Status is what the list says of one Household's off-site storage. Until the
// uploader has listed the destination in this process, nothing is claimed.
func (o *Offsite) Status(householdID uuid.UUID) OffsiteStatus {
	s, err := o.settings.Get(householdID.String())
	if err != nil {
		return OffsiteStatus{State: OffsiteNeedsAttention}
	}
	if !s.HasDestination() {
		return OffsiteStatus{State: OffsiteNotSet}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	d := o.dests[householdID]
	if d == nil || d.fingerprint != fingerprint(s) {
		return OffsiteStatus{State: OffsiteSet}
	}
	st := OffsiteStatus{State: OffsiteSet}
	if d.failure != nil {
		st.State = OffsiteFailing
	}
	if d.listed {
		st.held = make(map[string]struct{}, len(d.held))
		for k := range d.held {
			st.held[k] = struct{}{}
		}
	}
	return st
}

// SaveInput is a save as the Household's Member made it. A nil key keeps the
// stored one. The passphrase is not part of it: it is the Household's Backup
// passphrase, set on its own (SetPassphrase).
type SaveInput struct {
	Endpoint, Bucket, Region string
	PathStyle                bool
	AccessKey, SecretKey     *string
}

// Save sets or changes the Household's off-site storage and returns the entry as
// it now stands. The password has been checked by the caller. In this order: an
// unreadable settings file (ErrOffsiteNeedsAttention), no Backup passphrase
// (ErrPassphraseNotSet), then the shape (an *offsite.FieldError). It makes no
// network call except one listing, to choose the key generation, when this is a
// first save, or a save after a removal, or one that changes the endpoint or the
// bucket; if that listing fails nothing is stored (*UnreachableError).
//
// A save that lists sets the key generation N to max(stored N, highest N found
// plus one) (ADR 0009, M15): a destination may already hold `.k<N>.` objects
// written under another passphrase, which the catch-up would otherwise take for
// uploaded, while a Remove followed by a new destination under the same
// passphrase keeps N. A save that does not list leaves N alone. The passphrase
// never changes here. A listing that would push N past MaxKeyGeneration refuses
// the save (ErrOffsiteGenerationTooHigh, #389, K1) before anything is stored or
// the uploader is touched.
func (o *Offsite) Save(ctx context.Context, householdID uuid.UUID, in SaveInput, onChange ...func()) (offsite.Settings, error) {
	defer o.lock(householdID)()
	stored, err := o.Settings(householdID)
	if err != nil {
		return offsite.Settings{}, err
	}
	if stored.Passphrase == "" {
		return offsite.Settings{}, ErrPassphraseNotSet
	}

	next := offsite.Settings{
		Endpoint: in.Endpoint, Bucket: in.Bucket, Region: in.Region, PathStyle: in.PathStyle,
		AccessKey: keep(in.AccessKey, stored.AccessKey), SecretKey: keep(in.SecretKey, stored.SecretKey),
		Passphrase: stored.Passphrase, KeyGeneration: stored.KeyGeneration,
	}
	if err := next.RequireComplete(); err != nil {
		return offsite.Settings{}, err
	}

	if !stored.HasDestination() || next.Endpoint != stored.Endpoint || next.Bucket != stored.Bucket {
		highest, err := o.highestGeneration(ctx, householdID, next)
		if err != nil {
			if ctx.Err() != nil {
				return offsite.Settings{}, ctx.Err()
			}
			logRemoteFailure("save", householdID, "", err)
			return offsite.Settings{}, &UnreachableError{Reason: offsite.CategoryOf(err)}
		}
		// Past the ceiling and past what is stored: a Household above it by its
		// own changes of passphrase may still save a destination that holds only
		// older generations. One holding its own newest is refused (K1).
		if highest+1 > MaxKeyGeneration && highest+1 > stored.KeyGeneration {
			return offsite.Settings{}, ErrOffsiteGenerationTooHigh
		}
		next.KeyGeneration = max(stored.KeyGeneration, highest+1)
	}

	o.cfg.Lock()
	err = o.settings.Set(householdID.String(), next)
	if err == nil || errors.Is(err, offsite.ErrNotDurable) {
		if fingerprint(stored) != fingerprint(next) {
			o.replaceDestination(householdID)
		}
	}
	o.cfg.Unlock()
	if err != nil {
		if !errors.Is(err, offsite.ErrNotDurable) {
			return offsite.Settings{}, fmt.Errorf("backup: save the off-site settings: %w", err)
		}
		// The file is in place; only its durability across a power loss is unproven.
		slog.Warn("backup: the off-site settings were written but not proven durable", "household_id", householdID)
	}
	// The same settings saved again are written and change nothing.
	if next != stored {
		changed(onChange)
	}
	o.Kick(householdID)
	return next, nil
}

// highestGeneration lists the destination once and returns the highest key
// generation found among this Household's objects, 0 when there are none. The
// error is the transport's, for the caller to word and to log.
func (o *Offsite) highestGeneration(ctx context.Context, householdID uuid.UUID, s offsite.Settings) (int, error) {
	client, err := o.dial(s.Config())
	if err != nil {
		return 0, &offsite.Error{Category: offsite.CategoryOther}
	}
	highest := 0
	_, err = client.List(ctx, offsite.ListOptions{
		Prefix: ObjectPrefix(householdID),
		Accept: func(obj offsite.ObjectInfo) bool {
			if name, gen, ok := ParseObjectKey(obj.Key); ok && name.HouseholdID == householdID {
				highest = max(highest, gen)
			}
			return false // only the number is wanted, so no key is held
		},
	})
	if err != nil {
		return 0, err
	}
	return highest, nil
}

func keep(given *string, stored string) string {
	if given != nil {
		return *given
	}
	return stored
}

// Remove forgets the Household's destination (endpoint, bucket, region,
// path-style flag and keys) and stops its uploads. The Backup passphrase and its
// key generation stay (#377, R1): Backups by mail use them, and a destination set
// later under the same passphrase keeps N unless its listing finds objects at it
// or above (M15). Nothing at the destination is touched. Removing what is not set
// changes nothing.
func (o *Offsite) Remove(householdID uuid.UUID, onChange ...func()) error {
	defer o.lock(householdID)()
	stored, err := o.Settings(householdID)
	if err != nil {
		return err
	}
	if !stored.HasDestination() {
		return nil
	}
	o.cfg.Lock()
	err = o.settings.Set(householdID.String(), offsite.Settings{Passphrase: stored.Passphrase, KeyGeneration: stored.KeyGeneration})
	if err == nil || errors.Is(err, offsite.ErrNotDurable) {
		o.forget(householdID)
		o.forgetPress(householdID)
		// The streak ends with no mail, and a run or a send in flight cannot put
		// it back: nothing is configured, so nothing failed or recovered.
		o.streaks.drop(householdID)
	}
	o.cfg.Unlock()
	o.streaks.save()
	if err != nil {
		if !errors.Is(err, offsite.ErrNotDurable) {
			return fmt.Errorf("backup: remove the off-site settings: %w", err)
		}
		slog.Warn("backup: the off-site settings were removed but not proven durable", "household_id", householdID)
	}
	changed(onChange)
	return nil
}

// Test proves put, get and list against the saved settings and changes nothing
// but the one probe object. ErrOffsiteNotSet when there are none. A Household has
// one test at a time, ErrOffsiteTestRunning for a second: each derives two keys
// in the scrypt slot that uploads and Restores share, so tests sent together
// would queue ahead of them (#356).
func (o *Offsite) Test(ctx context.Context, householdID uuid.UUID) (offsite.Check, error) {
	s, err := o.active(householdID)
	if err != nil {
		return offsite.Check{}, err
	}
	if !o.beginTest(householdID) {
		return offsite.Check{}, ErrOffsiteTestRunning
	}
	defer o.endTest(householdID)
	client, err := o.dial(s.Config())
	if err != nil {
		failed := offsite.Check{Put: err, List: err, Get: err}
		return failed, nil
	}
	return offsite.CheckConnection(ctx, client, offsite.ProbeKey(householdID.String()), s.Passphrase), nil
}

// beginTest claims the Household's one connection test, and reports whether it
// was free.
func (o *Offsite) beginTest(householdID uuid.UUID) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, busy := o.testing[householdID]; busy {
		return false
	}
	o.testing[householdID] = struct{}{}
	return true
}

func (o *Offsite) endTest(householdID uuid.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.testing, householdID)
}

// active is the Household's settings when it has some it can use: ErrOffsiteNotSet
// when it has none, ErrOffsiteNeedsAttention when the file cannot be read. The
// connection test and the two reads of the destination (the list and the pick)
// all begin here, and all answer the two the same way (IsOff).
func (o *Offsite) active(householdID uuid.UUID) (offsite.Settings, error) {
	s, err := o.Settings(householdID)
	if err != nil {
		return offsite.Settings{}, err
	}
	if !s.HasDestination() {
		return offsite.Settings{}, ErrOffsiteNotSet
	}
	return s, nil
}

// IsOff reports whether err says off-site storage is off for the Household: none
// is set, or the file that holds it cannot be used. With the file unusable
// off-site is off for every Household (ADR 0007, Off-site storage), so a Member
// reading the destination is told what a Member with none set is told, `409
// BACKUP_OFFSITE_NOT_SET`, and the status line says why.
func IsOff(err error) bool {
	return errors.Is(err, ErrOffsiteNotSet) || errors.Is(err, ErrOffsiteNeedsAttention)
}

// forget drops what is remembered about a Household's destination and stops a
// run that is using the old one, so the status line never answers from it and
// the run cannot upload to where the Member no longer wants Backups to go.
func (o *Offsite) forget(householdID uuid.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.forgetLocked(householdID)
}

// replaceDestination is forget for a change of destination, key or passphrase:
// it settles the press first, in one step under mu. A run stopped before that
// could end and answer the press itself, and the answer would then be dropped as
// one about the old destination, leaving the Member no result at all. The caller
// holds cfg.
func (o *Offsite) replaceDestination(householdID uuid.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.settleLocked(householdID)
	o.forgetLocked(householdID)
}

// forgetLocked is forget with mu held.
func (o *Offsite) forgetLocked(householdID uuid.UUID) {
	delete(o.dests, householdID)
	if cancel := o.running[householdID]; cancel != nil {
		cancel()
	}
}

// ---- the uploader ----

// Kick asks the uploader to look at one Household. It never waits.
func (o *Offsite) Kick(householdID uuid.UUID) {
	o.mu.Lock()
	o.pending[householdID] = struct{}{}
	o.mu.Unlock()
	o.signal()
}

// KickAll asks it to look at every Household that has settings: what the
// scheduler does after each of its passes, so a failed run is retried on the
// next tick and a Backup the scheduler just wrote is uploaded now.
func (o *Offsite) KickAll() {
	o.mu.Lock()
	o.all = true
	o.mu.Unlock()
	o.signal()
}

func (o *Offsite) signal() {
	select {
	case o.wake <- struct{}{}:
	default: // one is already waiting, and it will see everything asked so far
	}
}

// Run is the uploader: one goroutine, one run at a time across Households, until
// ctx is done. It begins with the boot listing (ListPass), which uploads nothing:
// the uploads wait for the scheduler's pass at its minute, which kicks it, and
// for a member's own kicks (ADR 0009, M24). It reads the finished files on the
// volume and never the database, so it holds no connection. It returns only once
// the run in progress has ended, which a cancelled ctx makes prompt: the request
// in flight is cancelled with it, and an interrupted PUT stores nothing.
func (o *Offsite) Run(ctx context.Context) {
	o.ListPass(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-o.wake:
			o.Pass(ctx)
		}
	}
}

// Pass does the work asked of the uploader since the last one: the Households
// kicked, or every Household with settings. A request that arrives while it runs
// is remembered and the next Pass handles it.
func (o *Offsite) Pass(ctx context.Context) {
	o.pass(ctx, false)
}

// ListPass is the boot run: every Household with settings is listed, so the
// status label and last_offsite_at are right within seconds of a boot (ADR 0007,
// S3 and G7), and nothing is uploaded, encrypted or refreshed, because a boot
// must not spend the memory the scheduler's minute is spaced for (ADR 0009,
// M24). It takes no number from the run sequence, so a press made before the
// first full run waits for a run that can upload; only an unreadable settings
// file fails a pending press, as it does at every pass, since off-site is then
// off for every Household. The requests already made stay for the next Pass.
func (o *Offsite) ListPass(ctx context.Context) {
	o.pass(ctx, true)
}

func (o *Offsite) pass(ctx context.Context, listOnly bool) {
	all := listOnly
	var ids []uuid.UUID
	if !listOnly {
		o.mu.Lock()
		all = o.all
		ids = make([]uuid.UUID, 0, len(o.pending))
		for id := range o.pending {
			ids = append(ids, id)
		}
		o.all = false
		clear(o.pending)
		o.mu.Unlock()
	}

	if all {
		entries, err := offsite.LoadAll(o.settings.Dir())
		if err != nil {
			// Every run says so: without it a broken file reads exactly like
			// off-site never set up.
			slog.Warn("backup: off-site is off, the settings file needs attention", "err", err)
			o.failPresses()
			return
		}
		// A kicked Household whose entry is gone is still visited, so a press it has
		// pending is settled by the run that finds nothing set.
		for key := range entries {
			if id, err := uuid.Parse(key); err == nil {
				ids = append(ids, id)
			}
		}
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	for _, id := range slices.Compact(ids) {
		if ctx.Err() != nil {
			return
		}
		o.visit(ctx, id, listOnly)
	}
}

func (o *Offsite) visit(ctx context.Context, id uuid.UUID, listOnly bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("backup: off-site run panicked", "household_id", id, "panic", r)
		}
	}()
	o.runHousehold(ctx, id, listOnly)
}

// RefreshAfter is how old the newest Backup's copy at the destination may get
// before a run puts it again under the same name (ADR 0007, S3). Destinations
// prune with a lifecycle rule and the app never deletes, so a Household that has
// not changed for longer than the rule's age would otherwise lose its last copy
// off-site; SELF-HOSTING.md asks for a rule of at least 30 days, which this
// leaves four weeks of retries before a copy can expire.
const RefreshAfter = 7 * 24 * time.Hour

// runResult is what one run knows of how it ended, for the finaliser that
// answers a press with it. A run that ends in any way but a clean one, a panic
// and a cancellation included, is not clean.
type runResult struct {
	// n is the run's number: the press it answers is one made before it started.
	n        uint64
	d        *destination
	clean    bool
	failed   bool
	category offsite.Category
	// uploaded counts the Backups the run put that the destination lacked. A
	// refresh is not one: it is a copy already there, put again.
	uploaded int
}

// runHousehold is one Household's run: list the destination, then upload every
// Backup it lacks under the current key generation, newest first, so an outage
// heals itself and, if time runs out, the most valuable one has landed. A
// failure of the network or the provider ends the run (one object failing is
// almost never specific to it) and the next tick is the retry. Last, the newest
// Backup's copy is put again if it has grown old (RefreshAfter).
//
// A listOnly run is the boot's: it stops after the listing has been recorded, and
// has no number in the run sequence, so it answers no press of its own.
func (o *Offsite) runHousehold(ctx context.Context, id uuid.UUID, listOnly bool) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Read the settings and register the cancel as one step (see cfg): a Remove or
	// a Save that replaces the destination from here on cancels this run, so it
	// cannot send a Backup to where the Member no longer wants them.
	o.cfg.Lock()
	s, err := o.settings.Get(id.String())
	if err != nil || !s.HasDestination() {
		// Off-site is off for the Household, so nothing is remembered of a
		// destination it no longer has (the status route is then the blank answer),
		// and a press waiting for this run is answered if the file cannot be read
		// (pending never sticks) or forgotten if nothing is set any more.
		o.answerUnstarted(id, err != nil)
		// A file that reads and holds no destination has none to have been
		// failing. One that cannot be read says nothing, and the streak stays.
		if err == nil && !listOnly {
			o.streaks.drop(id)
		}
		o.cfg.Unlock()
		o.streaks.save()
		if err != nil {
			slog.Warn("backup: off-site is off, the settings file needs attention", "household_id", id, "err", err)
		}
		return
	}
	fp := fingerprint(s)
	o.mu.Lock()
	d := o.dests[id]
	if d == nil || d.fingerprint != fp {
		d = &destination{fingerprint: fp}
		o.dests[id] = d
	}
	o.running[id] = cancel
	res := &runResult{d: d, category: offsite.CategoryOther}
	if !listOnly {
		o.runSeq[id]++
		res.n = o.runSeq[id]
	}
	o.mu.Unlock()
	o.cfg.Unlock()
	// After the press is answered: the streak file, and the Alert when one is due.
	defer func() {
		if !listOnly {
			o.alertAfterRun(id, res)
		}
		o.streaks.save()
	}()
	// Whatever ends the run, its answer to a press and its place in running are
	// settled in one step: a clean end, a failure, a cancelled run and a panic that
	// unwinds through here all leave the press answered and nothing pending.
	defer o.finish(id, res)
	if o.afterRegister != nil {
		o.afterRegister(id)
	}

	// Every write of the run to its state goes through here, and lands only while
	// the state is still the one this run started with: a run whose destination
	// was replaced meanwhile discards what it learned.
	update := func(fn func(*destination)) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.dests[id] == d {
			fn(d)
		}
	}
	interrupted := func() bool { return runCtx.Err() != nil }
	fail := func(name string, err error) {
		if interrupted() {
			return
		}
		logRemoteFailure("upload run", id, name, err)
		category := offsite.CategoryOf(err)
		res.failed, res.category = true, category
		update(func(d *destination) {
			now := o.now()
			since := o.streaks.failed(id, fp, category, now)
			d.failure = &OffsiteFailure{Category: category, Since: since, At: now}
		})
	}

	client, err := o.dial(s.Config())
	if err != nil {
		fail("", err)
		return
	}
	objs, err := client.List(runCtx, offsite.ListOptions{Prefix: ObjectPrefix(id)})
	if err != nil {
		fail("", err)
		return
	}
	held := map[string]struct{}{}
	// What the listing says about when each held copy was last written. A Backup
	// uploaded later in this run is not in it, and so is not refreshed.
	modifiedAt := map[string]time.Time{}
	newest := newestHeld{}
	listedAt := o.now()
	for _, obj := range objs {
		if name, gen, ok := ParseObjectKey(obj.Key); ok && name.HouseholdID == id && gen == s.KeyGeneration {
			held[name.String()] = struct{}{}
			modifiedAt[name.String()] = obj.LastModified
			newest.consider(name, listedAt)
		}
	}
	update(func(d *destination) {
		d.listed, d.held, d.lastOffsite = true, maps.Clone(held), newest.name.TakenAt
	})
	if listOnly {
		return
	}

	entries, err := o.store.List(id)
	if err != nil {
		fail("", err)
		return
	}
	// A damaged Backup is no failure of the destination, and no proof that it
	// takes uploads again either: such a run leaves the failure and its streak as
	// they were.
	skippedDamaged := false
	for _, e := range entries {
		if interrupted() {
			return
		}
		if e.Name.Kind == KindPreRestore {
			continue
		}
		if _, ok := held[e.FileName()]; ok {
			continue
		}
		start := o.now()
		err := o.upload(runCtx, client, e, s)
		switch {
		case errors.Is(err, ErrNotFound):
			continue // retention took it between the listing and the open
		case errors.Is(err, errDamaged):
			skippedDamaged = true
			continue
		case err != nil:
			fail(e.FileName(), err)
			return
		}
		held[e.FileName()] = struct{}{}
		res.uploaded++
		done := o.now()
		newest.consider(e.Name, done)
		update(func(d *destination) {
			d.held[e.FileName()] = struct{}{}
			d.lastOffsite = newest.name.TakenAt
			if p := o.presses[id]; p != nil && p.pending {
				p.uploaded = true
			}
		})
		slog.Info("backup: uploaded off-site", "household_id", id, "name", e.FileName(), "bytes", e.Size, "took", done.Sub(start))
	}
	if interrupted() {
		return
	}

	// The newest local Backup (never pre-restore, never dated after the application's
	// clock), put again once its held copy is old enough that a lifecycle rule may be
	// about to take it: the newest copy this server can re-put, whatever else the
	// destination holds (ADR 0007 G8; Uruni's rule). It is the same Backup under the
	// same name (age's fresh file key makes the bytes differ), so nothing new is
	// claimed. A copy with no known age is left alone.
	refreshAt := o.now()
	if target, ok := newestPresent(entries, refreshAt); ok {
		if modified, ok := modifiedAt[target.FileName()]; ok && !modified.IsZero() && refreshAt.Sub(modified) > RefreshAfter {
			err := o.upload(runCtx, client, target, s)
			switch {
			case errors.Is(err, ErrNotFound):
				// Retention took it from this server meanwhile: nothing to put.
			case errors.Is(err, errDamaged):
				// The destination's copy stays as it is.
				skippedDamaged = true
			case err != nil:
				fail(target.FileName(), err)
				return
			default:
				slog.Info("backup: refreshed the newest local off-site copy", "household_id", id, "name", target.FileName())
			}
		}
	}
	if !skippedDamaged || res.uploaded > 0 {
		update(func(d *destination) {
			d.failure = nil
			o.streaks.succeeded(id, o.now())
		})
	}
	res.clean = true
	if res.uploaded > 0 {
		slog.Info("backup: off-site run finished", "household_id", id, "uploaded", res.uploaded)
	}
}

// offsiteAlerts sends the mails of a failure streak (the Service). Both run on
// an Alert's own goroutine, never the uploader's: the uploader takes no database
// connection and waits on no mail.
type offsiteAlerts interface {
	alertMailer() email.Mailer
	goAlert(name string, fn func(context.Context)) bool
	offsiteFailing(ctx context.Context, householdID uuid.UUID, since time.Time, category offsite.Category, first func()) (accepted bool)
	offsiteRecovered(ctx context.Context, householdID uuid.UUID, at time.Time, first func()) (done bool)
}

// alertAfterRun sends what a finished full run leaves due: the Alert of a streak
// old enough after a failure, or the recovery mail still owed after a clean one.
// A run whose destination was replaced meanwhile says nothing.
func (o *Offsite) alertAfterRun(householdID uuid.UUID, res *runResult) {
	o.mu.Lock()
	current := o.dests[householdID] == res.d
	o.mu.Unlock()
	if !current || o.alerts == nil || o.alerts.alertMailer() == nil {
		return
	}
	switch {
	case res.failed:
		e, since, category, ok := o.streaks.claimFailing(householdID, o.now())
		if !ok {
			return
		}
		if !o.alerts.goAlert("offsite_failing", func(ctx context.Context) {
			o.sendFailing(ctx, householdID, e, since, category)
		}) {
			o.streaks.failingSent(householdID, e, false)
		}
	case res.clean:
		e, at, ok := o.streaks.claimRecovery(householdID)
		if !ok {
			return
		}
		if !o.alerts.goAlert("offsite_recovered", func(ctx context.Context) {
			o.sendRecovered(ctx, householdID, e, at)
		}) {
			o.streaks.recoverySent(householdID, e, false)
		}
	}
}

// sendFailing sends the Alert, unless the streak was ended meanwhile, and marks
// it if it went. A recovery that happened while it was sending follows it, so
// the two arrive in order. The mark is on disk as soon as one Member's mail is
// accepted, so a restart during the others' does not alert twice.
func (o *Offsite) sendFailing(ctx context.Context, householdID uuid.UUID, e *streak, since time.Time, category offsite.Category) {
	accepted := false
	func() {
		defer func() {
			o.streaks.failingSent(householdID, e, accepted)
			o.streaks.save()
		}()
		accepted = o.streaks.current(householdID, e) && o.alerts.offsiteFailing(ctx, householdID, since, category, func() {
			o.streaks.markAlerted(householdID, e)
			o.streaks.save()
		})
	}()
	if !accepted {
		return
	}
	if next, at, ok := o.streaks.claimRecovery(householdID); ok {
		o.sendRecovered(ctx, householdID, next, at)
	}
}

func (o *Offsite) sendRecovered(ctx context.Context, householdID uuid.UUID, e *streak, at time.Time) {
	done := false
	defer func() {
		o.streaks.recoverySent(householdID, e, done)
		o.streaks.save()
	}()
	done = o.streaks.owesRecovery(householdID, e) && o.alerts.offsiteRecovered(ctx, householdID, at, func() {
		o.streaks.recoverySent(householdID, e, true)
		o.streaks.save()
	})
}

// newestHeld is the newest Backup a run knows the destination holds under the
// current key generation: the source of last_offsite_at only. A name dated after
// the application's clock is not counted: a destination whose clock, or whose
// operator, is wrong would otherwise say a copy was made in the future. It stays
// held, listed and restorable.
type newestHeld struct {
	have bool
	name Name
}

func (n *newestHeld) consider(name Name, now time.Time) {
	if name.TakenAt.After(now) {
		return
	}
	if n.have && (name.TakenAt.Before(n.name.TakenAt) || (name.TakenAt.Equal(n.name.TakenAt) && name.String() <= n.name.String())) {
		return
	}
	n.have, n.name = true, name
}

// upload proves one Backup and encrypts the very bytes it proved into a 0600 temp
// file in the Backup directory (not /tmp, a tmpfs in the compose stack, which is
// memory), hashing as it writes, because the payload hash and the length must be known before the first byte is
// sent and age's output differs on every run. It PUTs that file and removes it on
// every path; the boot sweep covers a crash.
func (o *Offsite) upload(ctx context.Context, client offsite.Store, e Entry, s offsite.Settings) error {
	src, err := o.store.prove(ctx, e)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(o.store.Dir(), TempPrefix+"offsite-*") // created 0600
	if err != nil {
		return fmt.Errorf("backup: create an off-site temporary file: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()

	sum := sha256.New()
	counted := &countingWriter{w: io.MultiWriter(tmp, sum)}
	if err := o.encrypt(ctx, counted, bytes.NewReader(src.raw), s.Passphrase); err != nil {
		return err
	}
	return client.Put(ctx, ObjectKey(e.Name, s.KeyGeneration), tmp, counted.n, hex.EncodeToString(sum.Sum(nil)))
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// logRemoteFailure logs what is safe to log about a failed call: the Household,
// the Backup's name, the operation, the category, the numeric status and the S3
// error Code. Never the keys, the passphrase, a signed header, or the provider's
// message or body (offsite.Error holds none of them).
func logRemoteFailure(what string, householdID uuid.UUID, name string, err error) {
	attrs := []any{"household_id", householdID, "category", offsite.CategoryOf(err)}
	if name != "" {
		attrs = append(attrs, "name", name)
	}
	var e *offsite.Error
	if errors.As(err, &e) {
		attrs = append(attrs, "op", e.Op, "status", e.Status, "code", e.Code)
	} else {
		// A local failure (the volume, the encryption): its text names a path or a
		// step and holds no secret.
		attrs = append(attrs, "err", err)
	}
	slog.Warn("backup: off-site "+what+" failed", attrs...)
}
