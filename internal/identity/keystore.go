package identity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// errKeyNotFound reports that the platform secure store has no key for the
// identity path. Other errors mean the store exists but could not be used.
var errKeyNotFound = errors.New("identity: key not found in secure storage")

const (
	keyStoreFile     = "file"
	keyStoreKeychain = "keychain"
	keyStoreDPAPI    = "dpapi"
)

// keyStoreEnv overrides the private-key storage backend:
//
//	"file" / "none" / "off"     explicitly opt into the 0600 plaintext file backend
//	"os" / "keychain" / "dpapi"  force the platform secure store, even in tests
//
// When unset the platform store is used (and its failure is returned as an
// error, never silently downgraded to plaintext). Only inside `go test` binaries
// does an unset value fall back to the file backend to keep tests hermetic and
// away from the user's real Keychain or DPAPI data.
const keyStoreEnv = "LANINPUT_IDENTITY_KEY_STORE"

// seedProtector stores or protects the 32-byte Ed25519 seed.
type seedProtector interface {
	// Name identifies the backend ("keychain" or "dpapi").
	Name() string
	// Seal persists seed for the identity at path. External stores such as
	// the macOS Keychain persist it themselves and return a nil blob; DPAPI
	// returns the encrypted blob to persist in identity.json.
	Seal(path string, seed []byte) (blob []byte, err error)
	// Open recovers the seed for the identity at path. blob is the persisted
	// protected key, if any.
	Open(path string, blob []byte) (seed []byte, err error)
}

// platformProtectorFactory is replaced in tests with an in-memory fake.
var platformProtectorFactory = platformProtector

func activeProtector() seedProtector {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(keyStoreEnv))) {
	case "file", "none", "off":
		return nil
	case "os", "system", "keychain", "dpapi":
		return platformProtectorFactory()
	}
	if isTestBinary() {
		return nil
	}
	return platformProtectorFactory()
}

// fileBackendAllowed reports whether plaintext on-disk storage was explicitly
// requested (or is the implicit test-binary backend). On a real darwin/windows
// run with OS storage enabled, a nil protector or a failed Seal must return an
// error rather than silently writing the private key in plaintext.
func fileBackendAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(keyStoreEnv))) {
	case "file", "none", "off":
		return true
	case "os", "system", "keychain", "dpapi":
		return false
	}
	return isTestBinary()
}

// isTestBinary reports whether this process is a `go test` binary. Tests use
// the file backend unless they explicitly opt into the OS store so they never
// touch the developer's real Keychain or DPAPI data.
func isTestBinary() bool {
	base := filepath.Base(os.Args[0])
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}
