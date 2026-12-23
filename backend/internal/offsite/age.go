// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/age.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"unicode"
	"unicode/utf8"

	"filippo.io/age"
)

// Encryption (ADR 0007 and Uruni's ADR-053, "Encryption is required, client-side, and is the age
// format"). Afloat carries no crypto code of its own: this file only fixes the
// recipient kind (a passphrase, scrypt, binary output), the work factor, and
// the limits, and maps age's errors onto the few a caller acts on.

const (
	// ScryptWorkFactor is the work factor (log2 N) Afloat encrypts at and the most it
	// will decrypt: N = 2^17, r = 8, p = 1, about 128 MiB for roughly half a
	// second. The factor travels in each file's header, so a later release can
	// raise both together and still read old files.
	ScryptWorkFactor = 17

	// FramingAllowance is what an age file adds to its plaintext: a header of a
	// few hundred bytes, a 16-byte nonce and 16 bytes of tag per 64 KiB chunk
	// (64 KiB for a plaintext of 256 MiB). One MiB covers it with room to spare.
	FramingAllowance int64 = 1 << 20

	// MinPassphraseLength is counted in characters, not bytes.
	MinPassphraseLength = 12
)

var (
	// ErrWrongPassphrase means the file is a well-formed age passphrase file and the
	// passphrase does not open it. A header whose scrypt stanza was altered looks
	// the same, which the format cannot tell apart.
	ErrWrongPassphrase = errors.New("offsite: wrong passphrase")
	// ErrDamaged means the file is not an age passphrase file, or it was cut short, or
	// a byte of it was changed. Nothing it held may be used.
	ErrDamaged = errors.New("offsite: the encrypted file is damaged or incomplete")
	// ErrWorkFactor means the file asks for a larger scrypt work factor than Afloat
	// spends. Any file made with `age -p` does (the command's default is 18).
	// Refused from the header alone, before any memory is spent.
	ErrWorkFactor = errors.New("offsite: the file asks for more memory than Afloat will spend to open it " +
		"(it was probably made with `age -p`); open it outside Afloat with `age -d`")
	// ErrCiphertextTooLarge fires as soon as the ciphertext limit is crossed, so a
	// runaway stream is cut off, not read to its end. It is a backstop: at a real
	// cap age's own 2 MiB header limit stops an endless header first (ErrDamaged),
	// and a file that opens hits ErrPlaintextTooLarge first. An object too large
	// to be a backup is refused from its listed size before it is fetched.
	ErrCiphertextTooLarge = errors.New("offsite: the encrypted file is larger than a backup ever should be")
	// ErrPlaintextTooLarge is the same for the decrypted bytes.
	ErrPlaintextTooLarge = errors.New("offsite: the decrypted file is larger than a backup ever should be")

	// ErrPassphraseWhitespace is ValidatePassphrase's refusal of a passphrase that
	// starts or ends with whitespace.
	ErrPassphraseWhitespace = errors.New("offsite: the passphrase must not start or end with a space")
	// ErrPassphraseTooShort is its refusal of one under MinPassphraseLength characters.
	ErrPassphraseTooShort = errors.New("offsite: the passphrase must be at least 12 characters")

	errNotPassphraseFile = errors.New("offsite: not a passphrase-encrypted age file")
	errMalformedStanza   = errors.New("offsite: malformed scrypt stanza")
)

// ValidatePassphrase is the rule for choosing a passphrase: no leading or
// trailing whitespace (invisible, and the likeliest paste slip) and at least
// MinPassphraseLength characters. The passphrase is otherwise used exactly as
// typed, with no normalisation, so the same text opens the file in `age -d`.
// Decrypt does not call it: an older file, or one made by hand, may sit under a
// shorter one.
func ValidatePassphrase(p string) error {
	if p != "" {
		first, _ := utf8.DecodeRuneInString(p)
		last, _ := utf8.DecodeLastRuneInString(p)
		if unicode.IsSpace(first) || unicode.IsSpace(last) {
			return ErrPassphraseWhitespace
		}
	}
	if utf8.RuneCountInString(p) < MinPassphraseLength {
		return ErrPassphraseTooShort
	}
	return nil
}

// CiphertextLimit is the most ciphertext Decrypt reads for a plaintext of at most
// maxPlain bytes. Callers that cap an upload in front of Decrypt use it too.
func CiphertextLimit(maxPlain int64) int64 { return maxPlain + FramingAllowance }

// The scrypt slot: one derivation in the whole process at a time (a semaphore of
// one), shared by Encrypt and Decrypt, and so by an upload run, a restore and a
// connection test. It is held only while scrypt runs, never while waiting on a
// network read or a disk write. Logins keep their own gate.
var scryptSlot = make(chan struct{}, 1)

func acquireSlot(ctx context.Context) (release func(), err error) {
	// select picks at random between ready cases, so a cancelled context would
	// sometimes still win a free slot and run scrypt for nothing.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case scryptSlot <- struct{}{}:
		// Afloat: #358, the fix Uruni #989 makes too. scrypt's 128 MiB buffer is
		// dead once the derive returns, but the collection that ran during the
		// derive saw it live and set the next goal at twice that, so without this
		// the next derive allocates beside it and the process holds 2x. Collecting
		// before the slot is freed lets the next holder start from a collected heap.
		return func() { runtime.GC(); <-scryptSlot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// slotRecipient takes the slot around the one scrypt derivation encrypting needs.
type slotRecipient struct {
	ctx   context.Context
	inner *age.ScryptRecipient
}

func (r slotRecipient) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	release, err := acquireSlot(r.ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.inner.Wrap(fileKey)
}

// slotIdentity vets the header before it spends anything: no scrypt stanza, or one
// asking for a factor above ScryptWorkFactor, is refused without touching the
// slot. Only then does it queue for the slot and derive the key.
type slotIdentity struct {
	ctx   context.Context
	inner *age.ScryptIdentity
}

func (i slotIdentity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	found := false
	for _, s := range stanzas {
		if s.Type != "scrypt" {
			continue
		}
		found = true
		// Refuse a stanza age would refuse anyway here, so it never queues
		// behind a real derivation for the slot.
		if len(s.Args) != 2 {
			return nil, errMalformedStanza
		}
		n, err := strconv.Atoi(s.Args[1])
		if err != nil || n <= 0 {
			return nil, errMalformedStanza
		}
		if n > ScryptWorkFactor {
			return nil, ErrWorkFactor
		}
	}
	if !found {
		return nil, errNotPassphraseFile
	}
	release, err := acquireSlot(i.ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return i.inner.Unwrap(stanzas)
}

// Encrypt reads src to its end and writes it to dst as a binary age file with one
// scrypt recipient at ScryptWorkFactor. The output differs on every run (random
// file key and salt). It does not validate the passphrase's shape; settings do.
// On error dst may hold a partial file, which must be thrown away. A cancelled ctx
// stops it between reads of src and comes back as that cause.
func Encrypt(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error {
	rec, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return fmt.Errorf("offsite: %w", err)
	}
	rec.SetWorkFactor(ScryptWorkFactor)
	w, err := age.Encrypt(dst, slotRecipient{ctx: ctx, inner: rec})
	if err != nil {
		return fmt.Errorf("offsite: encrypting: %w", err)
	}
	if _, err := io.Copy(w, ctxReader{ctx: ctx, r: src}); err != nil {
		return fmt.Errorf("offsite: encrypting: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("offsite: encrypting: %w", err)
	}
	return nil
}

// Decrypt reads an age passphrase file from src and writes its plaintext to dst.
// It reads at most CiphertextLimit(maxPlain) bytes and writes at most maxPlain,
// each failing as soon as it is crossed.
//
// age authenticates its stream in chunks and marks the last one, so a cut or
// altered file is an error only when it is read: dst may already hold plaintext
// when Decrypt fails, and a nil error is the only sign it holds the whole file.
// A caller must therefore write somewhere it can throw away, as the Restore's staging
// does, never straight into anything that acts on it.
//
// The errors a caller acts on are ErrWrongPassphrase, ErrDamaged, ErrWorkFactor,
// ErrCiphertextTooLarge and ErrPlaintextTooLarge, matched with errors.Is. A
// failure of src or dst themselves, or a cancelled ctx, comes back as that
// cause, not as ErrDamaged.
func Decrypt(ctx context.Context, dst io.Writer, src io.Reader, passphrase string, maxPlain int64) error {
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return fmt.Errorf("offsite: %w", err)
	}
	id.SetMaxWorkFactor(ScryptWorkFactor)

	in := &capReader{ctx: ctx, r: src, n: CiphertextLimit(maxPlain)}
	out := &capWriter{w: dst, n: maxPlain}

	r, err := age.Decrypt(in, slotIdentity{ctx: ctx, inner: id})
	if err == nil {
		_, err = io.Copy(out, r)
	}
	if err == nil {
		return nil
	}
	return classify(err, in, out)
}

func classify(err error, in *capReader, out *capWriter) error {
	var noMatch *age.NoIdentityMatchError
	switch {
	case errors.Is(err, ErrWorkFactor), errors.Is(err, ErrCiphertextTooLarge), errors.Is(err, ErrPlaintextTooLarge),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case out.err != nil:
		return fmt.Errorf("offsite: writing the decrypted file: %w", out.err)
	case in.err != nil:
		return fmt.Errorf("offsite: reading the encrypted file: %w", in.err)
	case errors.Is(err, errNotPassphraseFile):
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	case errors.As(err, &noMatch):
		return ErrWrongPassphrase
	default:
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
}

// ctxReader stops between reads once ctx is done, so a cancelled caller is not
// held to the end of a slow or endless source.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// capReader fails with ErrCiphertextTooLarge on the first byte past n, stops once
// ctx is done, and keeps the first error the source itself returned (never
// io.EOF) in err.
type capReader struct {
	ctx context.Context
	r   io.Reader
	n   int64
	err error
}

func (c *capReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if c.n < 0 {
		return 0, ErrCiphertextTooLarge
	}
	if int64(len(p)) > c.n+1 {
		p = p[:c.n+1]
	}
	n, err := c.r.Read(p)
	c.n -= int64(n)
	if c.n < 0 {
		return 0, ErrCiphertextTooLarge
	}
	if err != nil && err != io.EOF && c.err == nil { //nolint:errorlint // io.EOF is the sentinel, never wrapped by a Reader
		c.err = err
	}
	return n, err
}

// capWriter fails with ErrPlaintextTooLarge before writing the chunk that would
// cross n, and keeps the first error dst itself returned in err.
type capWriter struct {
	w   io.Writer
	n   int64
	err error
}

func (c *capWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > c.n {
		c.n = -1
		return 0, ErrPlaintextTooLarge
	}
	n, err := c.w.Write(p)
	c.n -= int64(n)
	if err != nil && c.err == nil {
		c.err = err
	}
	return n, err
}
