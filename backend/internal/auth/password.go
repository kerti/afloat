package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters, fixed by BOOTSTRAP.md §5.1 and identical to Balances, so
// a household running both apps gets the same password handling.
//
// The values are encoded into every PHC string stored, so they can be retuned
// later with no migration and old hashes keep verifying against their own
// recorded cost.
const (
	argonMemoryKiB = 19 * 1024 // 19 MiB, OWASP's current floor
	argonTime      = 2
	argonThreads   = 1
	argonKeyLen    = 32
	argonSaltLen   = 16
	argonAlgo      = "argon2id"
)

// argonConcurrencyCap bounds how many Argon2id hashes run at once, process-wide
// (#33, BOOTSTRAP.md §5.1). Each holds argonMemoryKiB for its duration,
// allocated per call, so without a bound an unauthenticated caller chooses the
// process's peak memory. At this cap, 4 × 19 MiB ≈ 76 MiB. A constant by
// ruling, not an operator knob: retuning Argon2 must be checked against it.
const argonConcurrencyCap = 4

// Every Argon2id call holds a permit, the dummy hash included. A caller beyond
// the cap queues rather than answering 429, which would leak that the server
// is busy.
var argonSem = make(chan struct{}, argonConcurrencyCap)

// Exact, updated as each call takes a permit, so a test asserts the bound
// itself rather than inferring it from memory or wall-clock time. argonWaiting
// counts callers queued for one, so a test can act once a caller is queued
// rather than after a guessed delay.
var (
	argonInFlight     atomic.Int32
	argonPeakInFlight atomic.Int32
	argonWaiting      atomic.Int32
)

// acquireArgonPermit waits for a permit until ctx ends. The request's own
// context bounds the wait: its deadline is the handler timeout
// (AFLOAT_HTTP_WRITE_TIMEOUT), not a second timeout for this one step.
func acquireArgonPermit(ctx context.Context) error {
	// With ctx already ended and a permit free, the select below picks either
	// case at random, and would hash for a caller that is no longer there.
	if err := ctx.Err(); err != nil {
		return err
	}
	argonWaiting.Add(1)
	defer argonWaiting.Add(-1)
	select {
	case argonSem <- struct{}{}:
		n := argonInFlight.Add(1)
		for {
			peak := argonPeakInFlight.Load()
			if n <= peak || argonPeakInFlight.CompareAndSwap(peak, n) {
				break
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseArgonPermit() {
	argonInFlight.Add(-1)
	<-argonSem
}

// A floor and a denylist, no composition rules: forced symbols push people
// towards predictable substitutions, and length is what actually helps.
const (
	minPasswordLen = 10
	// Argon2id's cost does not grow with password length, so this is not about
	// hashing time — it bounds what gets read and held in memory.
	maxPasswordLen = 1024
)

var (
	ErrPasswordTooShort = errors.New("password is shorter than the minimum")
	ErrPasswordTooLong  = errors.New("password is longer than the maximum")
	ErrPasswordCommon   = errors.New("password is among commonly-breached passwords")
)

// ValidatePasswordPolicy reports whether a password may be set. Length is
// counted in runes: a passphrase in Indonesian or any non-ASCII script must not
// be penalised for encoding to more bytes.
func ValidatePasswordPolicy(password string) error {
	if utf8.RuneCountInString(password) < minPasswordLen {
		return ErrPasswordTooShort
	}
	if utf8.RuneCountInString(password) > maxPasswordLen {
		return ErrPasswordTooLong
	}
	if isCommonPassword(password) {
		return ErrPasswordCommon
	}
	return nil
}

// HashPassword returns a PHC string: $argon2id$v=19$m=...,t=...,p=...$salt$hash.
// It waits for an Argon2 permit under ctx.
func HashPassword(ctx context.Context, password string) (string, error) {
	if err := acquireArgonPermit(ctx); err != nil {
		return "", fmt.Errorf("wait for argon2 permit: %w", err)
	}
	defer releaseArgonPermit()
	return hashHoldingPermit(password)
}

// hashHoldingPermit is HashPassword for a caller that already holds an Argon2
// permit and means to go on holding it past the hash: registration keeps its
// permit until its backoff attempt is recorded (register.go), as login does
// (verifyHoldingPermit). Never call it without one.
func hashHoldingPermit(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	sum := argon2.IDKey([]byte(password), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
	return buildPHC(argonMemoryKiB, argonTime, argonThreads, salt, sum), nil
}

// verifyHoldingPermit checks a password against a stored PHC string, using
// that string's own recorded cost parameters rather than the constants above —
// so a retune does not invalidate existing hashes.
//
// The caller must already hold an Argon2 permit, and may go on holding it past
// the hash: login keeps its permit until a failure is recorded (login.go).
// Never call it without one.
//
// Returns false for a hash it cannot parse: a corrupt row must fail the login,
// not crash the handler, and the caller has no different action to take
// either way.
func verifyHoldingPermit(password, phc string) bool {
	params, salt, want, err := parsePHC(phc)
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, params.time, params.memory, params.threads, uint32(len(want)))
	// Constant time: a byte-wise comparison leaks how much of the hash matched.
	return subtle.ConstantTimeCompare(got, want) == 1
}

type argonParams struct {
	memory  uint32
	time    uint32
	threads uint8
}

// phcShape is the one PHC spelling accepted (contract/testdata/argon2.json,
// #16): argon2id, version 19, the three parameters in that order, unpadded
// standard base64, a hash of at least 4 bytes. Anything looser verified
// strings that do not say what they mean: Sscanf read "v=19x" as 19 and
// ignored text after the parameters, and Atoi read "v=019" as 19.
// argonMaxMemory and argonMaxTime are the accepted ceiling for a STORED
// hash's m and t parameters (#68, BOOTSTRAP.md §5.1) - headroom over the
// operating cost (m=19456, t=2), not the absence of one in x/crypto. A cost increase past either ceiling means
// raising the ceiling first, deliberately, rather than silently accepting
// whatever a stored string names: an unbounded m or t lets a single verify
// allocate or spend as much as the string says, worse once #33's concurrency
// cap admits several such verifies at once.
const (
	argonMaxMemory = 65536 // KiB; 64 MiB.
	argonMaxTime   = 10
)

var phcShape = regexp.MustCompile(`^\$argon2id\$v=19\$m=(\d+),t=(\d+),p=(\d+)\$([A-Za-z0-9+/]+)\$([A-Za-z0-9+/]{6,})$`)

func parsePHC(phc string) (argonParams, []byte, []byte, error) {
	m := phcShape.FindStringSubmatch(phc)
	if m == nil {
		return argonParams{}, nil, nil, errors.New("not an argon2id PHC string")
	}
	memory, errM := strconv.ParseUint(m[1], 10, 32)
	iterations, errT := strconv.ParseUint(m[2], 10, 32)
	threads, errP := strconv.ParseUint(m[3], 10, 8)
	// argon2.IDKey panics on zero iterations or zero parallelism, so a
	// malformed stored string would crash a login into the recoverer's 500
	// rather than answer "does not verify". Below 8 KiB per lane the library
	// quietly raises memory to that floor, so the string no longer states the
	// work done.
	if err := errors.Join(errM, errT, errP); err != nil ||
		iterations < 1 || iterations > argonMaxTime ||
		threads < 1 || memory < 8*threads || memory > argonMaxMemory {
		return argonParams{}, nil, nil, errors.New("argon2 parameters out of range")
	}

	salt, err := base64.RawStdEncoding.DecodeString(m[4])
	if err != nil {
		return argonParams{}, nil, nil, fmt.Errorf("decode salt: %w", err)
	}
	hash, err := base64.RawStdEncoding.DecodeString(m[5])
	if err != nil {
		return argonParams{}, nil, nil, fmt.Errorf("decode hash: %w", err)
	}
	return argonParams{memory: uint32(memory), time: uint32(iterations), threads: uint8(threads)}, salt, hash, nil
}

func buildPHC(memory, time uint32, threads uint8, salt, sum []byte) string {
	return fmt.Sprintf("$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argonAlgo, argon2.Version, memory, time, threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum),
	)
}
