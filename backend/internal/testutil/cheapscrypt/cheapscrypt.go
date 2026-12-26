// Package cheapscrypt encrypts for tests at a scrypt work factor that costs next
// to nothing. It is a package of its own, with no init and no database, so that
// every test package can import it (the conformance harness cannot import
// testutil, which registers SQL functions of the same names). Nothing outside a
// _test.go file imports it, so no production binary holds it.
package cheapscrypt

import (
	"context"
	"io"

	"filippo.io/age"
)

// workFactor is log2 N: far below the production factor of 17, at which one
// derivation costs over a second under -race. The file records its own factor,
// so what is encrypted here opens with the production decrypt, which accepts any
// factor up to 17.
const workFactor = 10

// Encrypt writes the age passphrase format offsite.Encrypt writes, at the cheap
// factor. For tests that ask what is sent, stored or marked, never how strong
// the encryption is. It takes no part in the scrypt slot, so it is not for a
// test about the slot either.
func Encrypt(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rec, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return err
	}
	rec.SetWorkFactor(workFactor)
	w, err := age.Encrypt(dst, rec)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, src); err != nil {
		return err
	}
	return w.Close()
}
