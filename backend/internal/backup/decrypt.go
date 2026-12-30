package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// Decrypting an encrypted Backup (docs/adr/go/0007-backups.md, Off-site storage:
// D9, O7). The three places an encrypted Backup comes from, an uploaded `.age`
// file, an object picked from the destination and the operator's
// `afloat restore`, all come here: the ciphertext is read through a cap, the
// plaintext is written to a 0600 file and counted as it is written, and the file
// is handed back only when the stream has ended cleanly. A file this returns an
// error for is gone, so nothing can reach the decoder from a stream that did not
// end cleanly.

// ageMagic is the first line of every age file in its binary form. A source is
// told to be one by it and not by its name (a plain Backup begins with gzip's own
// two bytes).
const ageMagic = "age-encryption.org/v1\n"

// IsEncrypted reports whether head, the first bytes of a file, begin an age file.
// It needs at least len(ageMagic) bytes to say yes.
func IsEncrypted(head []byte) bool { return bytes.HasPrefix(head, []byte(ageMagic)) }

// EncryptedHeadLen is how many leading bytes IsEncrypted needs to see.
const EncryptedHeadLen = len(ageMagic)

var (
	// ErrPassphraseRequired is BACKUP_PASSPHRASE_REQUIRED: there is no typed
	// passphrase to open the file with. None was given, or the Household's stored
	// one, tried on its behalf, does not open an off-site object. It does not wrap
	// ErrWrongPassphrase: the two are different answers.
	ErrPassphraseRequired = errors.New("backup: the encrypted file needs a passphrase")

	// ErrWrongPassphrase is BACKUP_WRONG_PASSPHRASE: a well-formed age file the
	// passphrase does not open. A file whose header was altered looks the same,
	// which the format cannot tell apart; a file whose body was cut or changed is
	// ErrDamaged, because the passphrase did open it.
	ErrWrongPassphrase = errors.New("backup: the passphrase does not open the encrypted file")

	// ErrWorkFactor is BACKUP_WORK_FACTOR_TOO_HIGH: the file asks for more scrypt
	// memory than Afloat spends (a file made with `age -p` does). Decrypt it with
	// `age -d`. Refused from the header alone, before any memory is spent.
	ErrWorkFactor = errors.New("backup: the encrypted file asks for more memory than Afloat will spend to open it (it was probably made with `age -p`); decrypt it with `age -d` first")

	// ErrDamaged is an encrypted file that is not an age passphrase file, was cut
	// short or had a byte changed. It is a BACKUP_UNREADABLE, and says so by
	// wrapping ErrUnreadable, so that an answer that has no word for it still has
	// the right one.
	ErrDamaged = fmt.Errorf("%w: the encrypted file is damaged or incomplete", ErrUnreadable)
)

// DecryptToFile decrypts the age passphrase file src into a new file in dir (mode
// 0600, named from pattern as os.CreateTemp does) and returns its path. At most
// UploadMaxBytes of ciphertext are read and at most UploadMaxBytes written, each
// failing as soon as it is crossed, and a cancelled ctx stops it between reads.
//
// The returned path exists only when the whole stream was read and every chunk of
// it authenticated; on any error nothing is left behind. The caller owns the file
// from then on. The errors it answers are ErrPassphraseRequired (an empty
// passphrase), ErrWrongPassphrase, ErrWorkFactor, ErrDamaged, *TooLargeError (the
// upload cap), *SourceError (the bytes src gave failed, not the file), the
// context's own error, or ErrWriteFailed (the volume failed). None carries the
// passphrase.
//
// It takes the process's one scrypt slot while the key is derived, so a second
// call waits for the first, bounded by ctx.
func DecryptToFile(ctx context.Context, dir, pattern string, src io.Reader, passphrase string) (path string, err error) {
	if passphrase == "" {
		// None was given: refused without a file made or a scrypt slot taken (age
		// refuses an empty passphrase before it reads).
		return "", ErrPassphraseRequired
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("%w: create a decrypted staging file: %w", ErrWriteFailed, err)
	}
	made := f.Name()
	defer func() {
		// Not path: a return statement has already set it to "" by now.
		if err != nil {
			_ = f.Close()
			_ = os.Remove(made)
		}
	}()

	if err := decryptTo(ctx, f, src, passphrase); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("%w: close the decrypted staging file: %w", ErrWriteFailed, err)
	}
	return made, nil
}

// decryptTo decrypts src into dst, within the caps, and says whose the failure is.
func decryptTo(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error {
	in := &sourceReader{r: &cappedSource{r: src, left: UploadMaxBytes}}
	out := &sinkWriter{w: dst}
	err := offsite.Decrypt(ctx, out, in, passphrase, UploadMaxBytes)
	switch {
	case err == nil:
		return nil
	case out.err != nil:
		return fmt.Errorf("%w: write the decrypted staging file: %w", ErrWriteFailed, out.err)
	}
	return decryptFailure(err, in)
}

// decryptFailure is what offsite.Decrypt refused, as this package says it.
func decryptFailure(err error, in *sourceReader) error {
	switch {
	case errors.Is(err, offsite.ErrWrongPassphrase):
		return ErrWrongPassphrase
	case errors.Is(err, offsite.ErrWorkFactor):
		return ErrWorkFactor
	case errors.Is(err, offsite.ErrCiphertextTooLarge), errors.Is(err, offsite.ErrPlaintextTooLarge):
		return &TooLargeError{Limit: LimitUploadBytes, Max: UploadMaxBytes}
	case errors.Is(err, offsite.ErrDamaged):
		return ErrDamaged
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("backup: decrypting: %w", err)
	case in.err != nil:
		// The bytes failed, not the file: a client that went away, a body the
		// request's cap cut, an object's stream that broke.
		return &SourceError{Err: in.err}
	}
	return fmt.Errorf("backup: decrypt a Backup: %w", err)
}

// sinkWriter remembers that a write to the staging file failed, which tells the
// volume's failure from the stream's.
type sinkWriter struct {
	w   io.Writer
	err error
}

func (s *sinkWriter) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	if err != nil {
		s.err = err
	}
	return n, err
}

// cappedSource fails with offsite.ErrCiphertextTooLarge on the first byte past
// left, and never asks its source for more than that one byte over, so a stream
// that does not stop is read to the cap and not beyond it. The cap is the
// contract's 32 MiB of ciphertext, which offsite.Decrypt's own (the plaintext
// cap and a framing allowance) would let through by the allowance.
type cappedSource struct {
	r    io.Reader
	left int64
}

func (c *cappedSource) Read(p []byte) (int, error) {
	if c.left < 0 {
		return 0, offsite.ErrCiphertextTooLarge
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return 0, offsite.ErrCiphertextTooLarge
	}
	return n, err
}
