// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/age_test.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	goldenPassphrase = "golden vector passphrase"
	testPassphrase   = "a perfectly fine passphrase"
	testCap          = int64(1 << 20)
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name) //nolint:gosec // name is a literal at every call site
	if err != nil {
		t.Fatalf("reading testdata/%s: %v", name, err)
	}
	return b
}

func encryptBytes(t *testing.T, plain []byte, passphrase string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Encrypt(context.Background(), &buf, bytes.NewReader(plain), passphrase); err != nil {
		t.Fatalf("Encrypt() = %v, want no error", err)
	}
	return buf.Bytes()
}

func decryptBytes(ct []byte, passphrase string, maxPlain int64) ([]byte, error) {
	var out bytes.Buffer
	err := Decrypt(context.Background(), &out, bytes.NewReader(ct), passphrase, maxPlain)
	return out.Bytes(), err
}

// The golden vector was made by the real age tool at work factor 17 (see
// testdata/README.md): Afloat must open it.
func TestDecryptOpensTheGoldenVectorMadeByTheRealAgeTool(t *testing.T) {
	got, err := decryptBytes(readTestdata(t, "golden-wf17.age"), goldenPassphrase, testCap)
	if err != nil {
		t.Fatalf("Decrypt(golden vector) = %v, want no error", err)
	}
	if want := readTestdata(t, "golden.txt"); !bytes.Equal(got, want) {
		t.Errorf("Decrypt(golden vector) = %q, want %q", got, want)
	}
}

// What `age -p` makes by default asks for factor 18. It is refused, with a pointer
// at age -d.
func TestDecryptRefusesAFileMadeWithAgeDefaults(t *testing.T) {
	_, err := decryptBytes(readTestdata(t, "cli-default-wf18.age"), goldenPassphrase, testCap)
	if !errors.Is(err, ErrWorkFactor) {
		t.Fatalf("Decrypt(factor 18) = %v, want ErrWorkFactor", err)
	}
	if !strings.Contains(err.Error(), "age -d") {
		t.Errorf("Decrypt(factor 18) = %q, want it to point at `age -d`", err)
	}
	if errors.Is(err, ErrDamaged) || errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Decrypt(factor 18) = %v, want it distinct from damaged and wrong-passphrase", err)
	}
}

// Refused before memory is spent: a header that asks for 2^30 (a terabyte or so)
// is turned away while another goroutine holds the one scrypt slot. Had the
// refusal come after queueing for the slot, this would time out instead.
func TestDecryptRefusesAHostileWorkFactorBeforeTakingTheSlot(t *testing.T) {
	salt := strings.Repeat("A", 22)
	body := strings.Repeat("A", 43)
	hostile := "age-encryption.org/v1\n-> scrypt " + salt + " 30\n" + body + "\n--- " + body + "\n" + strings.Repeat("x", 64)

	release, err := acquireSlot(context.Background())
	if err != nil {
		t.Fatalf("acquireSlot() = %v", err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	var out bytes.Buffer
	err = Decrypt(ctx, &out, strings.NewReader(hostile), testPassphrase, testCap)
	if !errors.Is(err, ErrWorkFactor) {
		t.Fatalf("Decrypt(factor 30) = %v, want ErrWorkFactor", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Decrypt(factor 30) took %v, want an immediate refusal", d)
	}
	if out.Len() != 0 {
		t.Errorf("Decrypt(factor 30) wrote %d bytes, want none", out.Len())
	}
}

// Afloat's output is exactly one scrypt stanza at factor 17, binary (no armor).
func TestEncryptWritesOneScryptStanzaAtFactor17(t *testing.T) {
	ct := encryptBytes(t, []byte("hello"), testPassphrase)
	if !bytes.HasPrefix(ct, []byte("age-encryption.org/v1\n")) {
		t.Fatalf("Encrypt() starts %q, want the binary age header (no armor)", ct[:30])
	}
	header, _, ok := bytes.Cut(ct, []byte("\n--- "))
	if !ok {
		t.Fatalf("Encrypt() has no header MAC line")
	}
	var stanzas [][]string
	for _, line := range strings.Split(string(header), "\n") {
		if strings.HasPrefix(line, "-> ") {
			stanzas = append(stanzas, strings.Fields(line))
		}
	}
	if len(stanzas) != 1 {
		t.Fatalf("Encrypt() wrote %d stanzas %v, want exactly one", len(stanzas), stanzas)
	}
	s := stanzas[0]
	if len(s) != 4 || s[1] != "scrypt" || s[3] != "17" {
		t.Errorf("Encrypt() stanza = %v, want [-> scrypt <salt> 17]", s)
	}
}

func TestEncryptIsNotDeterministicAndRoundTrips(t *testing.T) {
	plain := make([]byte, 200_000) // several age chunks
	if _, err := rand.Read(plain); err != nil {
		t.Fatal(err)
	}
	a := encryptBytes(t, plain, testPassphrase)
	b := encryptBytes(t, plain, testPassphrase)
	if bytes.Equal(a, b) {
		t.Errorf("two encryptions of one input are byte-identical, want a fresh key and salt each time")
	}
	got, err := decryptBytes(a, testPassphrase, testCap)
	if err != nil || !bytes.Equal(got, plain) {
		t.Errorf("round trip = (%d bytes, %v), want the %d input bytes and no error", len(got), err, len(plain))
	}
}

// The passphrase is used exactly as typed: no trimming, no case folding, no
// Unicode normalisation (a precomposed and a decomposed e are different).
func TestPassphraseIsUsedExactlyAsTyped(t *testing.T) {
	ct := encryptBytes(t, []byte("x"), "caf\u00e9 au lait 42")
	for _, other := range []string{"cafe\u0301 au lait 42", "caf\u00e9 au lait 42 ", "CAF\u00c9 au lait 42"} {
		if _, err := decryptBytes(ct, other, testCap); !errors.Is(err, ErrWrongPassphrase) {
			t.Errorf("Decrypt(passphrase %q) = %v, want ErrWrongPassphrase", other, err)
		}
	}
	if _, err := decryptBytes(ct, "caf\u00e9 au lait 42", testCap); err != nil {
		t.Errorf("Decrypt(the same passphrase) = %v, want no error", err)
	}
}

func TestDecryptWrongPassphraseIsNotDamaged(t *testing.T) {
	ct := encryptBytes(t, []byte("secret"), testPassphrase)
	out, err := decryptBytes(ct, "not the passphrase", testCap)
	if !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Decrypt(wrong passphrase) = %v, want ErrWrongPassphrase", err)
	}
	if errors.Is(err, ErrDamaged) {
		t.Errorf("Decrypt(wrong passphrase) also matches ErrDamaged, want them distinct")
	}
	if len(out) != 0 {
		t.Errorf("Decrypt(wrong passphrase) wrote %d bytes, want none", len(out))
	}
}

func TestDecryptDamagedFiles(t *testing.T) {
	plain := make([]byte, 150_000) // three chunks: 64 KiB, 64 KiB, the rest
	if _, err := rand.Read(plain); err != nil {
		t.Fatal(err)
	}
	ct := encryptBytes(t, plain, testPassphrase)
	hdrEnd := bytes.Index(ct, []byte("\n--- ")) + len("\n--- ") + 43 + 1 // MAC line, then the nonce and payload
	flip := func(i int) []byte {
		c := bytes.Clone(ct)
		c[i] ^= 0x01
		return c
	}
	const chunk = 64<<10 + 16

	cases := map[string][]byte{
		"empty":                     {},
		"not age at all":            []byte("PK\x03\x04 this is a zip, not an age file"),
		"header cut short":          ct[:20],
		"cut inside the last chunk": ct[:len(ct)-10],
		"cut after the last byte of a middle chunk": ct[:hdrEnd+16+chunk],
		"last chunk dropped, previous kept whole":   ct[:hdrEnd+16+2*chunk],
		"payload byte changed":                      flip(hdrEnd + 16 + 100),
		"final byte changed":                        flip(len(ct) - 1),
		"nonce changed":                             flip(hdrEnd + 3),
		"header MAC changed":                        flip(hdrEnd - 5),
		"trailing bytes added":                      append(bytes.Clone(ct), 'x'),
	}
	for name, file := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := decryptBytes(file, testPassphrase, testCap)
			if err == nil {
				t.Fatalf("Decrypt(%s) = nil, want an error", name)
			}
			if !errors.Is(err, ErrDamaged) || errors.Is(err, ErrWrongPassphrase) {
				t.Errorf("Decrypt(%s) = %v, want ErrDamaged and not a wrong passphrase", name, err)
			}
		})
	}

	t.Run("a stanza that is not scrypt", func(t *testing.T) {
		x25519 := "age-encryption.org/v1\n-> X25519 " + strings.Repeat("A", 43) + "\n" + strings.Repeat("B", 43) + "\n--- " + strings.Repeat("C", 43) + "\n"
		_, err := decryptBytes([]byte(x25519), testPassphrase, testCap)
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("Decrypt(a public-key file) = %v, want ErrDamaged", err)
		}
	})
}

func TestDecryptPlaintextOverTheCapFailsAtOnce(t *testing.T) {
	ct := encryptBytes(t, make([]byte, 200_000), testPassphrase)
	out, err := decryptBytes(ct, testPassphrase, 100_000)
	if !errors.Is(err, ErrPlaintextTooLarge) {
		t.Fatalf("Decrypt(200000 bytes, cap 100000) = %v, want ErrPlaintextTooLarge", err)
	}
	if int64(len(out)) > 100_000 {
		t.Errorf("Decrypt wrote %d bytes past a cap of 100000, want none beyond it", len(out))
	}
	// Exactly at the cap is fine.
	if _, err := decryptBytes(ct, testPassphrase, 200_000); err != nil {
		t.Errorf("Decrypt(200000 bytes, cap 200000) = %v, want no error", err)
	}
	if _, err := decryptBytes(ct, testPassphrase, 199_999); !errors.Is(err, ErrPlaintextTooLarge) {
		t.Errorf("Decrypt(200000 bytes, cap 199999) = %v, want ErrPlaintextTooLarge", err)
	}
}

// endlessHeader is an age header that never ends: a valid first line and stanza,
// then body lines forever.
type endlessHeader struct {
	prefix *strings.Reader
	body   int64 // body bytes produced so far
	read   int64 // all bytes produced so far
}

func (e *endlessHeader) Read(p []byte) (int, error) {
	var n int
	if e.prefix.Len() > 0 {
		n, _ = e.prefix.Read(p)
	}
	for ; n < len(p); n++ {
		if e.body%65 == 64 {
			p[n] = '\n'
		} else {
			p[n] = 'A'
		}
		e.body++
	}
	e.read += int64(len(p))
	return len(p), nil
}

func TestDecryptCiphertextOverTheCapFailsAtOnce(t *testing.T) {
	const maxPlain = 1000
	src := &endlessHeader{prefix: strings.NewReader("age-encryption.org/v1\n-> scrypt " + strings.Repeat("A", 22) + " 17\n")}
	done := make(chan error, 1)
	go func() { done <- Decrypt(context.Background(), io.Discard, src, testPassphrase, maxPlain) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCiphertextTooLarge) {
			t.Fatalf("Decrypt(endless header) = %v, want ErrCiphertextTooLarge", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Decrypt(endless header) did not stop, want it cut off at the ciphertext limit")
	}
	if limit := CiphertextLimit(maxPlain); src.read > limit+8192 {
		t.Errorf("Decrypt read %d bytes of a stream with a limit of %d, want it stopped at once", src.read, limit)
	}
}

func TestCapReaderBoundary(t *testing.T) {
	for _, tc := range []struct {
		size int
		ok   bool
	}{{9, true}, {10, true}, {11, false}} {
		c := &capReader{ctx: context.Background(), r: bytes.NewReader(make([]byte, tc.size)), n: 10}
		_, err := io.Copy(io.Discard, c)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrCiphertextTooLarge)) {
			t.Errorf("capReader(limit 10) over %d bytes = %v, want ok=%v", tc.size, err, tc.ok)
		}
	}
}

// A failure of the source or the sink is theirs, not a damaged file.
func TestDecryptReportsSourceAndSinkFailuresAsThemselves(t *testing.T) {
	ct := encryptBytes(t, make([]byte, 100_000), testPassphrase)
	boom := errors.New("connection reset")

	err := Decrypt(context.Background(), io.Discard, io.MultiReader(bytes.NewReader(ct[:len(ct)/2]), errReader{boom}), testPassphrase, testCap)
	if !errors.Is(err, boom) || errors.Is(err, ErrDamaged) {
		t.Errorf("Decrypt(source fails) = %v, want the source's error and not ErrDamaged", err)
	}

	full := errors.New("no space left on device")
	err = Decrypt(context.Background(), errWriter{full}, bytes.NewReader(ct), testPassphrase, testCap)
	if !errors.Is(err, full) || errors.Is(err, ErrDamaged) {
		t.Errorf("Decrypt(sink fails) = %v, want the sink's error and not ErrDamaged", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type errWriter struct{ err error }

func (e errWriter) Write([]byte) (int, error) { return 0, e.err }

// One scrypt derivation at a time: while the slot is held, Encrypt and Decrypt
// wait, and give up with the context's error rather than running a second one.
func TestScryptSlotIsSharedByEncryptAndDecrypt(t *testing.T) {
	ct := encryptBytes(t, []byte("x"), testPassphrase)

	release, err := acquireSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	if err := Encrypt(ctx, io.Discard, strings.NewReader("x"), testPassphrase); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Encrypt with the slot held = %v, want context.DeadlineExceeded", err)
	}
	if err := Decrypt(ctx, io.Discard, bytes.NewReader(ct), testPassphrase, testCap); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Decrypt with the slot held = %v, want context.DeadlineExceeded", err)
	}
	release()

	if _, err := decryptBytes(ct, testPassphrase, testCap); err != nil {
		t.Errorf("Decrypt after the slot was released = %v, want no error", err)
	}
}

func TestEncryptRefusesAnEmptyPassphrase(t *testing.T) {
	if err := Encrypt(context.Background(), io.Discard, strings.NewReader("x"), ""); err == nil {
		t.Errorf("Encrypt(empty passphrase) = nil, want an error")
	}
}

func TestValidatePassphrase(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want error
	}{
		{"empty", "", ErrPassphraseTooShort},
		{"eleven characters", "elevenchars", ErrPassphraseTooShort},
		{"twelve characters", "twelve chars", nil},
		{"twelve characters, multibyte", "\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9", nil},
		{"eleven characters, multibyte (22 bytes)", "\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9", ErrPassphraseTooShort},
		{"leading space", " twelve chars", ErrPassphraseWhitespace},
		{"trailing space", "twelve chars ", ErrPassphraseWhitespace},
		{"trailing newline", "twelve chars\n", ErrPassphraseWhitespace},
		{"leading tab", "\ttwelve chars", ErrPassphraseWhitespace},
		{"trailing no-break space", "twelve chars\u00a0", ErrPassphraseWhitespace},
		{"inner spaces are fine", "a b c d e f g h", nil},
		{"twelve spaces", strings.Repeat(" ", 12), ErrPassphraseWhitespace},
		{"short and padded", " short ", ErrPassphraseWhitespace},
	} {
		if got := ValidatePassphrase(tc.in); !errors.Is(got, tc.want) && got != tc.want {
			t.Errorf("ValidatePassphrase(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A cancelled context never wins a free slot: no scrypt runs for a caller that
// has gone.
func TestScryptSlotRefusesACancelledContextEvenWhenFree(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		release, err := acquireSlot(ctx)
		if err == nil {
			release()
			t.Fatalf("acquireSlot(cancelled) = nil, want context.Canceled")
		}
	}
}

// A scrypt stanza age would refuse anyway (a factor that is not a small positive
// number, or the wrong argument count) is refused before the slot, not queued.
func TestDecryptRefusesAMalformedStanzaBeforeTakingTheSlot(t *testing.T) {
	salt := strings.Repeat("A", 22)
	body := strings.Repeat("A", 43)
	for _, args := range []string{salt + " 99999999999999999999", salt + " x", salt + " 0", salt} {
		hostile := "age-encryption.org/v1\n-> scrypt " + args + "\n" + body + "\n--- " + body + "\n" + strings.Repeat("x", 64)

		release, err := acquireSlot(context.Background())
		if err != nil {
			t.Fatalf("acquireSlot() = %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		start := time.Now()
		err = Decrypt(ctx, io.Discard, strings.NewReader(hostile), testPassphrase, testCap)
		cancel()
		release()
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("Decrypt(scrypt %q) = %v, want ErrDamaged", args, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("Decrypt(scrypt %q) took %v, want an immediate refusal", args, d)
		}
	}
}

// cancelAfter serves its bytes, then cancels its context and stalls: every later
// Read returns nothing and no error, as a slow source that never ends would.
type cancelAfter struct {
	r      io.Reader
	cancel context.CancelFunc
}

func (c *cancelAfter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err == io.EOF { //nolint:errorlint // io.EOF is the sentinel
		c.cancel()
		return 0, nil
	}
	return n, err
}

// A cancelled ctx stops Decrypt and Encrypt mid-stream, not only at the slot.
func TestCancelledContextStopsTheStream(t *testing.T) {
	ct := encryptBytes(t, make([]byte, 200_000), testPassphrase)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := &cancelAfter{r: bytes.NewReader(ct[:len(ct)/2]), cancel: cancel}
	err := Decrypt(ctx, io.Discard, src, testPassphrase, 1<<30)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Decrypt(cancelled mid-stream) = %v, want context.Canceled", err)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	src2 := &cancelAfter{r: bytes.NewReader(make([]byte, 100_000)), cancel: cancel2}
	err = Encrypt(ctx2, io.Discard, io.LimitReader(src2, 1<<30), testPassphrase)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Encrypt(cancelled mid-stream) = %v, want context.Canceled", err)
	}
}
