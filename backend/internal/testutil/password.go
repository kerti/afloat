package testutil

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"testing"

	"golang.org/x/crypto/argon2"
)

// The cheapest cost Argon2id allows (memory below 8 KiB per lane is raised to
// that floor by the library, and the verifier refuses such a string). Verifying
// honours the cost recorded in the stored hash, so a credential seeded at this
// cost verifies at this cost: a fixture that only needs *a* valid credential
// does not pay the production cost, which is ~10x higher again under -race.
const (
	cheapMemoryKiB = 8
	cheapTime      = 1
	cheapThreads   = 1
	cheapKeyLen    = 32
	cheapSaltLen   = 16
)

var (
	cheapMu     sync.Mutex
	cheapHashes = map[string]string{}
)

// PasswordHash returns a PHC string for password at the cheapest cost
// Argon2id allows, in the same format auth.HashPassword writes. It is for
// tests that SEED a credential and then log in, change a password or compare
// a stored row. A test whose subject is hashing itself (the pinned
// parameters, the fixtures, the concurrency cap, what a handler writes as a
// hash) must use auth.HashPassword: that is the real cost, on purpose.
//
// The hash is computed once per password and cached for the process, so every
// credential for one password shares one salt. Nothing under test depends on
// two credentials' hashes differing.
func PasswordHash(t testing.TB, password string) string {
	t.Helper()
	cheapMu.Lock()
	defer cheapMu.Unlock()
	if phc, ok := cheapHashes[password]; ok {
		return phc
	}
	salt := make([]byte, cheapSaltLen)
	if _, err := rand.Read(salt); err != nil {
		t.Fatalf("testutil: generate salt: %v", err)
	}
	sum := argon2.IDKey([]byte(password), salt, cheapTime, cheapMemoryKiB, cheapThreads, cheapKeyLen)
	phc := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, cheapMemoryKiB, cheapTime, cheapThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum),
	)
	cheapHashes[password] = phc
	return phc
}
