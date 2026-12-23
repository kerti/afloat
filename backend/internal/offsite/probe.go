// Adapted from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/probe.go).
// Afloat: the probe's key is per Household and passed in (ProbeKey), and the
// test answers the outcome of each of the three calls on its own
// (CheckConnection returns a Check, where Uruni's returned the first error),
// because the contract's OffsiteTestResult has one category each for put, get
// and list. Uruni is not changed by this copy; a fix there is ported by hand
// (ADR 0007, Q9).

package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// ProbeKey is the object the connection test writes for one Household: a fixed
// key, overwritten every time, since nothing is ever deleted (ADR 0007, S2). It
// carries the Household's id so two Households that share a bucket cannot
// overwrite each other's probe, and it never parses as a Backup's object name,
// so the catch-up and the key-generation listing ignore it.
func ProbeKey(householdID string) string {
	return "afloat-" + householdID + "-connection-test.age"
}

// probeMaxPlain bounds what the test reads back: the probe is a few dozen bytes.
const probeMaxPlain = 4096

// ErrNotTried is the Get outcome of a test whose Put failed: there was no probe
// to read back, so nothing was asked of the destination.
var ErrNotTried = errors.New("offsite: not tried, the probe was not written")

// Check is what the connection test found for each of the three permissions the
// credentials need. A nil field passed. Each non-nil one is an error CategoryOf
// maps to what the Member is told; none carries a provider's message or body.
type Check struct {
	Put, List, Get error
}

// Passed reports whether all three did.
func (c Check) Passed() bool { return c.Put == nil && c.List == nil && c.Get == nil }

// CheckConnection proves the three permissions the credentials need, not one
// (ADR-053): it writes a small age-encrypted probe at key, lists with a one-key
// page under the same prefix, then reads the probe back and decrypts it with
// passphrase, checking that what came back is what went in. The listing does not
// depend on the write, so it is made either way; the read-back is made only once
// the write passed. It uses the shared scrypt slot twice.
func CheckConnection(ctx context.Context, store Store, key, passphrase string) Check {
	if err := ctx.Err(); err != nil {
		return Check{Put: err, List: err, Get: err}
	}
	var c Check
	plain, err := put(ctx, store, key, passphrase)
	c.Put = err

	_, c.List = store.List(ctx, ListOptions{Prefix: key, MaxKeys: 1})

	if c.Put != nil {
		c.Get = ErrNotTried
		return c
	}
	c.Get = readBack(ctx, store, key, passphrase, plain)
	return c
}

func put(ctx context.Context, store Store, key, passphrase string) ([]byte, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("offsite: reading randomness: %w", err)
	}
	plain := []byte("afloat connection test " + hex.EncodeToString(nonce[:]))

	var sealed bytes.Buffer
	if err := Encrypt(ctx, &sealed, bytes.NewReader(plain), passphrase); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(sealed.Bytes())
	if err := store.Put(ctx, key, bytes.NewReader(sealed.Bytes()), int64(sealed.Len()), hex.EncodeToString(sum[:])); err != nil {
		return nil, err
	}
	return plain, nil
}

func readBack(ctx context.Context, store Store, key, passphrase string, plain []byte) error {
	obj, err := store.Get(ctx, key)
	if err != nil {
		return err
	}
	defer func() { _ = obj.Body.Close() }()
	var back bytes.Buffer
	if err := Decrypt(ctx, &back, obj.Body, passphrase, probeMaxPlain); err != nil {
		return err
	}
	if !bytes.Equal(back.Bytes(), plain) {
		return errors.New("offsite: the probe came back different from what was written")
	}
	return nil
}
