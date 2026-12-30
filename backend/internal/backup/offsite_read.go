package backup

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// The read side of off-site storage (ADR 0007, Off-site storage: D9 and O7): the
// destination's own Backups listed beside the local ones, and one picked and
// fetched to be restored. The destination is untrusted input throughout: whatever
// it lists or serves is held to the shape the app wrote, to this Household, and
// to the caps, and a name that is none of those is ignored as if it were not
// there.

// RemoteBackup is one Backup at the destination, at the highest key generation
// present: what the list shows of it, read from its object's key and size.
type RemoteBackup struct {
	Name Name
	// Size is the object's, as the destination listed it.
	Size int64
	// Generation is the key generation in its key.
	Generation int
	// CurrentPassphrase says whether it was written under the passphrase now
	// saved: the stored passphrase is of the stored key generation.
	CurrentPassphrase bool
}

// remoteFailure is what a failed call to the destination is to the caller: the
// caller's own cancellation as it is, anything else a category (*UnreachableError)
// and a log line that holds no key, secret or provider text.
func remoteFailure(ctx context.Context, what string, householdID uuid.UUID, name string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	logRemoteFailure(what, householdID, name, err)
	return &UnreachableError{Reason: offsite.CategoryOf(err)}
}

// reach is the Household's usable settings and a client for its destination. A
// client that cannot be built is a destination that cannot be reached, with the
// category the connection test gives it.
func (o *Offsite) reach(householdID uuid.UUID) (offsite.Settings, offsite.Store, error) {
	s, err := o.active(householdID)
	if err != nil {
		return offsite.Settings{}, nil, err
	}
	client, err := o.dial(s.Config())
	if err != nil {
		return offsite.Settings{}, nil, &UnreachableError{Reason: offsite.CategoryOther}
	}
	return s, client, nil
}

// fetchKeyLimit is the most keys a pick's listing may read. It asks for one
// Backup's own prefix, which holds a key for each generation it was written under
// and no more, so a destination that sends more than this is not answering the
// question (a listing that ignores the prefix is the case), and the pick fails
// as an unreachable destination does.
const fetchKeyLimit = 1000

// ours reads an object of the destination as one this app wrote for the
// Household: a key in the canonical form, the Household's own, with a size an
// object can have. Anything else is not there, as far as the app is concerned.
func ours(householdID uuid.UUID, obj offsite.ObjectInfo) (name Name, gen int, ok bool) {
	if !strings.HasPrefix(obj.Key, ObjectPrefix(householdID)) || obj.Size < 0 {
		return Name{}, 0, false
	}
	name, gen, ok = ParseObjectKey(obj.Key)
	if !ok || name.HouseholdID != householdID {
		return Name{}, 0, false
	}
	return name, gen, true
}

// ListBackups is the Backups the Household's destination holds: every page of the
// listing, narrowed to the Household's own prefix, keys that parse as an object
// this app wrote and carry this Household's id, and one row for each Backup, at
// the highest key generation present. Newest first, then by name. Errors are
// ErrOffsiteNotSet or ErrOffsiteNeedsAttention (IsOff), *UnreachableError, or
// the context's.
func (o *Offsite) ListBackups(ctx context.Context, householdID uuid.UUID) ([]RemoteBackup, error) {
	s, client, err := o.reach(householdID)
	if err != nil {
		return nil, err
	}
	// The client keeps only what is ours as the pages arrive: a destination that
	// ignores the prefix, or a bucket full of other keys, is not held in memory.
	objs, err := client.List(ctx, offsite.ListOptions{
		Prefix: ObjectPrefix(householdID),
		Accept: func(o offsite.ObjectInfo) bool { _, _, ok := ours(householdID, o); return ok },
	})
	if err != nil {
		return nil, remoteFailure(ctx, "list", householdID, "", err)
	}
	return newestGenerations(householdID, s.KeyGeneration, objs), nil
}

// newestGenerations reads a listing as a list of Backups. Only an object this
// app's names say it wrote for this Household counts, and its size must be one an
// object can have; two objects of one Backup are one row, the later generation.
func newestGenerations(householdID uuid.UUID, currentGen int, objs []offsite.ObjectInfo) []RemoteBackup {
	best := map[string]RemoteBackup{}
	for _, obj := range objs {
		name, gen, ok := ours(householdID, obj)
		if !ok {
			continue
		}
		key := name.String()
		if have, ok := best[key]; ok && have.Generation >= gen {
			continue
		}
		best[key] = RemoteBackup{Name: name, Size: obj.Size, Generation: gen, CurrentPassphrase: gen == currentGen}
	}
	out := make([]RemoteBackup, 0, len(best))
	for _, b := range best {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b RemoteBackup) int {
		if c := b.Name.TakenAt.Compare(a.Name.TakenAt); c != 0 {
			return c
		}
		return strings.Compare(b.Name.String(), a.Name.String())
	})
	return out
}

// Fetch opens the object that holds the Household's Backup requested (a Backup's
// own name, without a key generation): the highest generation the destination
// holds of it. It makes the size check before the GET, so an object that is over
// the upload cap is never fetched, and the caller must Close the body. stored is
// the passphrase saved for the Household, which the caller tries first.
//
// A name that is not one of this Household's, or that no object holds, is
// ErrNotFound, one answer, so a name cannot be used to probe another Household's.
// The other errors are as ListBackups's, and *TooLargeError.
func (o *Offsite) Fetch(ctx context.Context, householdID uuid.UUID, requested string) (body io.ReadCloser, stored string, err error) {
	s, client, err := o.reach(householdID)
	if err != nil {
		return nil, "", err
	}
	want, ok := ParseName(requested)
	if !ok || want.Kind == KindPreRestore || want.HouseholdID != householdID {
		return nil, "", ErrNotFound
	}
	objs, err := client.List(ctx, offsite.ListOptions{
		Prefix: strings.TrimSuffix(want.String(), backupSuffix) + ".k",
		Limit:  fetchKeyLimit,
		Accept: func(o offsite.ObjectInfo) bool {
			name, _, ok := ours(householdID, o)
			return ok && name.String() == want.String()
		},
	})
	if err != nil {
		return nil, "", remoteFailure(ctx, "list for a restore", householdID, want.String(), err)
	}
	var pick *offsite.ObjectInfo
	bestGen := 0
	for i, obj := range objs {
		name, gen, ok := ours(householdID, obj)
		if !ok || name.String() != want.String() {
			continue
		}
		if gen > bestGen {
			pick, bestGen = &objs[i], gen
		}
	}
	if pick == nil {
		return nil, "", ErrNotFound
	}
	if pick.Size > UploadMaxBytes {
		return nil, "", &TooLargeError{Limit: LimitUploadBytes, Max: UploadMaxBytes}
	}
	obj, err := client.Get(ctx, pick.Key)
	if err != nil {
		if offsite.CategoryOf(err) == offsite.CategoryNotFound {
			return nil, "", ErrNotFound // a lifecycle rule took it between the list and the pick
		}
		return nil, "", remoteFailure(ctx, "get for a restore", householdID, want.String(), err)
	}
	if obj.Size > UploadMaxBytes {
		_ = obj.Body.Close()
		return nil, "", &TooLargeError{Limit: LimitUploadBytes, Max: UploadMaxBytes}
	}
	return obj.Body, s.Passphrase, nil
}

// InspectOffsite stages the Household's Backup requested from the destination and
// answers what a Restore of it would change, as InspectUpload does for a file.
// The object is streamed through decryption into the staging file, with a cap on
// the ciphertext and on the plaintext, and nothing reaches the decoder until the
// stream has ended cleanly. The stored passphrase is tried unless the Member
// gave one, which is used once and kept nowhere (an object of an earlier key
// generation asks for it, with ErrPassphraseRequired).
func (s *Service) InspectOffsite(ctx context.Context, who Who, requested string, passphrase *string) (Inspected, error) {
	body, stored, err := s.offsite.Fetch(ctx, who.Household, requested)
	if err != nil {
		return Inspected{}, err
	}
	defer func() { _ = body.Close() }()
	use := stored
	if passphrase != nil {
		use = *passphrase
	}
	path, err := s.stager.createDecrypted(ctx, body, use)
	if err != nil {
		// The bytes of the object failed, which is the destination's and not the
		// caller's: a category, like every other failure of the destination.
		var source *SourceError
		if errors.As(err, &source) {
			return Inspected{}, remoteFailure(ctx, "read for a restore", who.Household, requested, source.Err)
		}
		// The stored one was tried for a Member who typed none, so to them it is
		// not wrong: theirs is still to be asked for.
		if passphrase == nil && errors.Is(err, ErrWrongPassphrase) {
			return Inspected{}, ErrPassphraseRequired
		}
		return Inspected{}, err
	}
	// The name's hash is checked against the decrypted rows, as a stored Backup's
	// is (ruled 23 Dec 2026, T1): the name is the one this Member picked and it was
	// parsed above, so a valid object copied under another Backup's name is refused.
	// An upload has no name to keep.
	want, _ := ParseName(requested)
	return s.inspect(ctx, who, path, &want)
}
