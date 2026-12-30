package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// The Household's Backup passphrase, apart from off-site storage (ADR 0009,
// #377). It is the one passphrase every Backup that leaves the server is
// encrypted under, kept in the Household's entry of the off-site settings file
// beside the destination, never in the database, so it never rides inside the
// Backups it protects. The entry is flat (R1): `{passphrase, key_generation}`
// with no destination, and the destination's fields beside them with one.

// PassphraseState is what the API says of the passphrase: whether it is set, and
// the key generation, N in the `k<N>` of an encrypted file's name. Never the
// passphrase.
type PassphraseState struct {
	Set           bool
	KeyGeneration int
}

// changed runs what a caller asked to have run once its write has taken effect.
// A call that refuses, fails or finds nothing to write runs nothing, which its
// answer alone does not tell apart from a write.
func changed(onChange []func()) {
	for _, f := range onChange {
		f()
	}
}

func passphraseState(s offsite.Settings) PassphraseState {
	return PassphraseState{Set: s.Passphrase != "", KeyGeneration: s.KeyGeneration}
}

// Passphrase is the Household's state, or ErrOffsiteNeedsAttention when the
// settings file cannot be used.
func (o *Offsite) Passphrase(householdID uuid.UUID) (PassphraseState, error) {
	s, err := o.Settings(householdID)
	if err != nil {
		return PassphraseState{}, err
	}
	return passphraseState(s), nil
}

// SetPassphrase sets or changes the Household's Backup passphrase. The password
// has been checked by the caller. In this order: an unreadable settings file
// (ErrOffsiteNeedsAttention), then the passphrase's shape (an
// *offsite.FieldError), so a file nobody can read is never judged against it.
//
// A different passphrase raises the key generation and, with a
// destination set, stops the uploader's current run (as a change of destination
// does) so the next one uploads under the new N. With a destination set the
// change also lists it (#389, K2), and N is past the highest it holds too: an N
// lost with a write that was not durable, or used by another writer, is then not
// given to a second passphrase. The listing is best effort, so an outage or a
// hostile destination never blocks changing a leaked passphrase; only the end of
// the caller's own context does. The same passphrase changes nothing and writes
// nothing. Setting one after a clear is a change, since only the current
// passphrase is stored and objects may exist under the earlier one.
func (o *Offsite) SetPassphrase(ctx context.Context, householdID uuid.UUID, passphrase string, onChange ...func()) (PassphraseState, error) {
	defer o.lock(householdID)()
	stored, err := o.Settings(householdID)
	if err != nil {
		return PassphraseState{}, err
	}
	if err := offsite.CheckPassphrase(passphrase); err != nil {
		return PassphraseState{}, err
	}
	if stored.Passphrase == passphrase {
		return passphraseState(stored), nil
	}
	next := stored
	next.Passphrase = passphrase
	next.KeyGeneration = stored.KeyGeneration + 1
	// Before the marks are cleared and outside o.cfg, which is never held across
	// the network.
	if stored.HasDestination() {
		highest := o.highestForChange(ctx, householdID, stored)
		if err := ctx.Err(); err != nil {
			return PassphraseState{}, fmt.Errorf("backup: set the Backup passphrase: %w", err)
		}
		// One past what is there, unless that would pass the ceiling (K1).
		if highest < MaxKeyGeneration {
			next.KeyGeneration = max(next.KeyGeneration, highest+1)
		}
	}

	// M16: a different passphrase clears both last-mailed marks of every Member of
	// the Household, so the next pass mails each Member with Backups by mail on the
	// newest Backup under the new one. The passphrase is in a file and the marks
	// are in the database, so the two cannot be one act, and the marks go FIRST.
	// If clearing them fails nothing has changed and the caller is told, and the
	// same value later is still a change, so a retry clears them. If the file
	// write fails after it, the marks are cleared against a passphrase that did
	// not change: the next pass mails once more under the old one, which is
	// correctly encrypted and costs one mail. The other order has a worse
	// failure: a new passphrase with the old marks, so a Member is mailed
	// nothing until the data changes, and a retry finds the passphrase already
	// set and clears nothing. A send does not hold the Household's lock while it
	// is mailing (P1 on #380): it takes it to write its marks, and writes them
	// only if the passphrase is still the one it began with. The lock is held
	// here from the clear to the file write, so that check cannot fall between
	// them.
	if err := o.q.ClearMailedMarksForHousehold(ctx, householdID); err != nil {
		return PassphraseState{}, fmt.Errorf("backup: clear the last-mailed marks: %w", err)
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
			return PassphraseState{}, fmt.Errorf("backup: set the Backup passphrase: %w", err)
		}
		slog.Warn("backup: the Backup passphrase was written but not proven durable", "household_id", householdID)
	}
	changed(onChange)
	if next.HasDestination() {
		o.Kick(householdID)
	}
	return passphraseState(next), nil
}

// highestForChange is the one listing a change of passphrase makes (#389, K2),
// bounded by changeListTimeout, or by half the time the request has left when that
// is shorter, so a destination that hangs leaves time to write. It is 0 when the destination could not be listed,
// which is logged by code and nothing else: an error that is not the client's own
// may repeat what the destination or the settings file holds.
func (o *Offsite) highestForChange(ctx context.Context, householdID uuid.UUID, s offsite.Settings) int {
	limit := o.changeListTimeout
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)/2)
	}
	listing, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	highest, err := o.highestGeneration(listing, householdID, s)
	if err == nil {
		return highest
	}
	if ctx.Err() != nil {
		return 0 // the caller's request ended, which is not an outage
	}
	var coded *offsite.Error
	switch {
	case errors.Is(listing.Err(), context.DeadlineExceeded):
		err = &offsite.Error{Category: offsite.CategoryCannotConnect}
	case !errors.As(err, &coded):
		err = &offsite.Error{Category: offsite.CategoryOther}
	}
	logRemoteFailure("listing for a passphrase change", householdID, "", err)
	return 0
}

// ClearPassphrase forgets the Household's Backup passphrase and keeps its key
// generation, so the entry is left at `{key_generation: N}`. The password has
// been checked by the caller. In this order (R3): an unreadable settings file
// (ErrOffsiteNeedsAttention), off-site storage set (ErrPassphraseUsedByOffsite),
// nothing to clear (nil, nothing written), then the refusal while any live Member
// has Backups by mail on (ErrPassphraseUsedByMail, M17), counted only while the
// instance sends mail (mailEnabled): with mail off the setting can send nothing
// and cannot be turned off, so it must not hold the passphrase hostage (ruled
// 25 Dec 2026 on #378; a Member left on with no passphrase is refused at send
// time, and reads it as their last failure). It is never one act that clears and
// removes.
func (o *Offsite) ClearPassphrase(ctx context.Context, householdID uuid.UUID, mailEnabled bool, onChange ...func()) error {
	defer o.lock(householdID)()
	stored, err := o.Settings(householdID)
	if err != nil {
		return err
	}
	if stored.HasDestination() {
		return ErrPassphraseUsedByOffsite
	}
	if stored.Passphrase == "" {
		return nil
	}

	// M17: Backups by mail cannot work without a passphrase. The count and the
	// write are under the Household's lock, which a turn-on of Backups by mail
	// also holds while it checks for the passphrase.
	if mailEnabled {
		members, err := o.q.CountMembersWithBackupsByMail(ctx, householdID)
		if err != nil {
			return fmt.Errorf("backup: count the Members with Backups by mail on: %w", err)
		}
		if members > 0 {
			return ErrPassphraseUsedByMail
		}
	}

	o.cfg.Lock()
	err = o.settings.Set(householdID.String(), offsite.Settings{KeyGeneration: stored.KeyGeneration})
	o.cfg.Unlock()
	if err != nil {
		if !errors.Is(err, offsite.ErrNotDurable) {
			return fmt.Errorf("backup: clear the Backup passphrase: %w", err)
		}
		slog.Warn("backup: the Backup passphrase was cleared but not proven durable", "household_id", householdID)
	}
	changed(onChange)
	return nil
}
