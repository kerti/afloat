package backup

import (
	"errors"
	"fmt"
	"log/slog"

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
// A different passphrase raises the key generation by one and, with a
// destination set, stops the uploader's current run (as a change of destination
// does) so the next one uploads under the new N. The same passphrase changes
// nothing and writes nothing. Setting one after a clear is a change, since only
// the current passphrase is stored and objects may exist under the earlier one.
func (o *Offsite) SetPassphrase(householdID uuid.UUID, passphrase string) (PassphraseState, error) {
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

	// TODO(#378): clear every Member's last-mailed marks here (ADR 0009, M16), so
	// the next pass mails each Member with Backups by mail on the newest Backup
	// under the new passphrase. The marks do not exist until #378.

	o.cfg.Lock()
	err = o.settings.Set(householdID.String(), next)
	if err == nil || errors.Is(err, offsite.ErrNotDurable) {
		if fingerprint(stored) != fingerprint(next) {
			o.forget(householdID)
			o.settleOnNewDestination(householdID)
		}
	}
	o.cfg.Unlock()
	if err != nil {
		if !errors.Is(err, offsite.ErrNotDurable) {
			return PassphraseState{}, fmt.Errorf("backup: set the Backup passphrase: %w", err)
		}
		slog.Warn("backup: the Backup passphrase was written but not proven durable", "household_id", householdID)
	}
	if next.HasDestination() {
		o.Kick(householdID)
	}
	return passphraseState(next), nil
}

// ClearPassphrase forgets the Household's Backup passphrase and keeps its key
// generation, so the entry is left at `{key_generation: N}`. The password has
// been checked by the caller. In this order (R3): an unreadable settings file
// (ErrOffsiteNeedsAttention), off-site storage set (ErrPassphraseUsedByOffsite),
// nothing to clear (nil, nothing written), then the refusal while any Member has
// Backups by mail on (#378). It is never one act that clears and removes.
func (o *Offsite) ClearPassphrase(householdID uuid.UUID) error {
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

	// TODO(#378): refuse with ErrPassphraseUsedByMail (BACKUP_PASSPHRASE_USED_BY_MAIL,
	// ADR 0009, M17) while any Member of the Household has Backups by mail on. The
	// setting that can trigger it does not exist until #378, so there is no check
	// here and none is faked.

	o.cfg.Lock()
	err = o.settings.Set(householdID.String(), offsite.Settings{KeyGeneration: stored.KeyGeneration})
	o.cfg.Unlock()
	if err != nil {
		if !errors.Is(err, offsite.ErrNotDurable) {
			return fmt.Errorf("backup: clear the Backup passphrase: %w", err)
		}
		slog.Warn("backup: the Backup passphrase was cleared but not proven durable", "household_id", householdID)
	}
	return nil
}
