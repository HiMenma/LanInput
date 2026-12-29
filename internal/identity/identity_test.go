package identity

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// fakeExternalProtector mimics the macOS Keychain: seeds live in memory keyed
// by identity path and no key material is written to identity.json.
type fakeExternalProtector struct {
	mu      sync.Mutex
	name    string
	seeds   map[string][]byte
	failSet bool
	failGet error
}

func (f *fakeExternalProtector) Name() string {
	if f.name == "" {
		return keyStoreKeychain
	}
	return f.name
}

func (f *fakeExternalProtector) Seal(path string, seed []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSet {
		return nil, errors.New("secure store unavailable")
	}
	if f.seeds == nil {
		f.seeds = map[string][]byte{}
	}
	f.seeds[path] = append([]byte(nil), seed...)
	return nil, nil
}

func (f *fakeExternalProtector) Open(path string, _ []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failGet != nil {
		return nil, f.failGet
	}
	seed, ok := f.seeds[path]
	if !ok {
		return nil, errKeyNotFound
	}
	return append([]byte(nil), seed...), nil
}

func (f *fakeExternalProtector) seed(path string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.seeds[path]...)
}

// fakeBlobProtector mimics Windows DPAPI: Seal returns an encrypted blob that
// is persisted in identity.json and Open decrypts it.
type fakeBlobProtector struct {
	mu   sync.Mutex
	fail bool
}

func (f *fakeBlobProtector) Name() string { return keyStoreDPAPI }

func (f *fakeBlobProtector) Seal(_ string, seed []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("dpapi unavailable")
	}
	blob := make([]byte, len(seed))
	for i := range seed {
		blob[i] = seed[i] ^ 0xA5
	}
	return blob, nil
}

func (f *fakeBlobProtector) Open(_ string, blob []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("dpapi unavailable")
	}
	if len(blob) == 0 {
		return nil, errKeyNotFound
	}
	seed := make([]byte, len(blob))
	for i := range blob {
		seed[i] = blob[i] ^ 0xA5
	}
	return seed, nil
}

func useProtector(t *testing.T, p seedProtector) {
	t.Helper()
	old := platformProtectorFactory
	platformProtectorFactory = func() seedProtector { return p }
	t.Cleanup(func() { platformProtectorFactory = old })
	t.Setenv(keyStoreEnv, "os")
}

func readStored(t *testing.T, path string) storedIdentity {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st storedIdentity
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return st
}

func writeLegacyIdentity(t *testing.T, path string, id *Identity) storedIdentity {
	t.Helper()
	st := storedIdentity{
		Version:    1,
		DeviceID:   id.DeviceID,
		Name:       id.Name,
		KeyStore:   keyStoreFile,
		PrivateKey: base64.StdEncoding.EncodeToString(id.PrivateKey.Seed()),
		CreatedAt:  id.CreatedAt,
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return st
}

func checkFileMode(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("identity file mode = %o, want 600", perm)
	}
}

func TestSaveLoadWithExternalStore(t *testing.T) {
	fp := &fakeExternalProtector{}
	useProtector(t, fp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Mac Keychain")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}

	st := readStored(t, path)
	if st.PrivateKey != "" {
		t.Fatalf("plaintext privateKey persisted: %q", st.PrivateKey)
	}
	if st.ProtectedKey != "" {
		t.Fatalf("external store should not persist a protectedKey blob, got %q", st.ProtectedKey)
	}
	if st.KeyStore != keyStoreKeychain {
		t.Fatalf("keyStore = %q, want %q", st.KeyStore, keyStoreKeychain)
	}
	if st.DeviceID != id.DeviceID {
		t.Fatalf("stored deviceId = %q, want %q", st.DeviceID, id.DeviceID)
	}
	if got := fp.seed(path); !bytes.Equal(got, id.PrivateKey.Seed()) {
		t.Fatal("external store seed does not match generated key")
	}
	checkFileMode(t, path)

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || loaded.DeviceID != id.DeviceID || loaded.Name != id.Name {
		t.Fatalf("loaded identity differs: %+v vs %+v", loaded, id)
	}
	if !bytes.Equal(loaded.PrivateKey, id.PrivateKey) {
		t.Fatal("private key changed after load")
	}
}

func TestLoadMigratesLegacyPlaintextToExternalStore(t *testing.T) {
	fp := &fakeExternalProtector{}
	useProtector(t, fp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Legacy Mac")
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyIdentity(t, path, id)

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || loaded.DeviceID != id.DeviceID || loaded.Name != id.Name {
		t.Fatalf("migration changed identity: %+v vs %+v", loaded, id)
	}
	if !bytes.Equal(loaded.PrivateKey, id.PrivateKey) {
		t.Fatal("migration changed private key")
	}

	st := readStored(t, path)
	if st.PrivateKey != "" {
		t.Fatal("legacy plaintext privateKey was not scrubbed")
	}
	if st.KeyStore != keyStoreKeychain {
		t.Fatalf("keyStore = %q, want %q", st.KeyStore, keyStoreKeychain)
	}
	if st.Version != identityVersion {
		t.Fatalf("version = %d, want %d", st.Version, identityVersion)
	}
	if got := fp.seed(path); !bytes.Equal(got, id.PrivateKey.Seed()) {
		t.Fatal("migrated seed missing from external store")
	}
	checkFileMode(t, path)

	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Fingerprint() != id.Fingerprint() {
		t.Fatal("fingerprint changed after migration")
	}
}

func TestLoadMigratesLegacyPlaintextToBlobStore(t *testing.T) {
	bp := &fakeBlobProtector{}
	useProtector(t, bp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Legacy Windows")
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyIdentity(t, path, id)

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || loaded.DeviceID != id.DeviceID {
		t.Fatal("migration changed identity")
	}

	st := readStored(t, path)
	if st.PrivateKey != "" {
		t.Fatal("legacy plaintext privateKey was not scrubbed")
	}
	if st.ProtectedKey == "" || st.KeyStore != keyStoreDPAPI {
		t.Fatalf("protected key not written: keyStore=%q protectedKey=%q", st.KeyStore, st.ProtectedKey)
	}
	blob, err := base64.StdEncoding.DecodeString(st.ProtectedKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, id.PrivateKey.Seed()) {
		t.Fatal("protected blob contains the raw seed")
	}
	checkFileMode(t, path)

	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Fingerprint() != id.Fingerprint() || !bytes.Equal(again.PrivateKey, id.PrivateKey) {
		t.Fatal("reload from protected blob failed")
	}
}

func TestSaveLoadWithBlobStore(t *testing.T) {
	bp := &fakeBlobProtector{}
	useProtector(t, bp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Windows Blob")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	st := readStored(t, path)
	if st.PrivateKey != "" {
		t.Fatal("plaintext privateKey persisted with blob store")
	}
	if st.ProtectedKey == "" || st.KeyStore != keyStoreDPAPI {
		t.Fatalf("protected key not written: keyStore=%q protectedKey=%q", st.KeyStore, st.ProtectedKey)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || !bytes.Equal(loaded.PrivateKey, id.PrivateKey) {
		t.Fatal("loaded identity differs")
	}
}

func TestFallbackToPlaintextFileWhenSealFails(t *testing.T) {
	fp := &fakeExternalProtector{failSet: true}
	useProtector(t, fp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Fallback")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	st := readStored(t, path)
	if st.PrivateKey != base64.StdEncoding.EncodeToString(id.PrivateKey.Seed()) {
		t.Fatal("fallback did not persist the plaintext seed")
	}
	if st.KeyStore != keyStoreFile {
		t.Fatalf("keyStore = %q, want %q", st.KeyStore, keyStoreFile)
	}
	checkFileMode(t, path)

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || !bytes.Equal(loaded.PrivateKey, id.PrivateKey) {
		t.Fatal("fallback load failed")
	}
}

func TestLoadFallsBackToPlaintextWhenSecureStoreUnavailable(t *testing.T) {
	fp := &fakeExternalProtector{failSet: true, failGet: errors.New("keychain locked")}
	useProtector(t, fp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Locked Keychain")
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyIdentity(t, path, id)

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() {
		t.Fatal("fallback load changed identity")
	}
	if st := readStored(t, path); st.PrivateKey == "" {
		t.Fatal("plaintext key should remain when secure store is unavailable")
	}
}

func TestFileBackendExplicit(t *testing.T) {
	t.Setenv(keyStoreEnv, "file")

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("File Backend")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	st := readStored(t, path)
	if st.PrivateKey == "" || st.KeyStore != keyStoreFile {
		t.Fatalf("file backend did not store plaintext key: %+v", st)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() {
		t.Fatal("file backend load changed identity")
	}
}

func TestLoadErrorsWhenPrivateKeyMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Missing Key")
	if err != nil {
		t.Fatal(err)
	}
	writeMetadataOnly := func(t *testing.T, protected string) {
		t.Helper()
		st := storedIdentity{
			Version:      identityVersion,
			DeviceID:     id.DeviceID,
			Name:         id.Name,
			ProtectedKey: protected,
			CreatedAt:    id.CreatedAt,
		}
		data, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("missing from external store", func(t *testing.T) {
		useProtector(t, &fakeExternalProtector{})
		writeMetadataOnly(t, "")
		if _, err := Load(path); err == nil {
			t.Fatal("load should fail when the secure store has no key")
		}
	})

	t.Run("secure store unavailable", func(t *testing.T) {
		useProtector(t, &fakeExternalProtector{failGet: errors.New("keychain locked")})
		writeMetadataOnly(t, "")
		_, err := Load(path)
		if err == nil || !bytes.Contains([]byte(err.Error()), []byte("keychain locked")) {
			t.Fatalf("load error = %v, want keychain failure", err)
		}
	})

	t.Run("protected key on file backend", func(t *testing.T) {
		t.Setenv(keyStoreEnv, "file")
		writeMetadataOnly(t, base64.StdEncoding.EncodeToString([]byte("opaque")))
		if _, err := Load(path); err == nil {
			t.Fatal("load should fail when OS protection cannot be used")
		}
	})

	t.Run("file backend without key", func(t *testing.T) {
		t.Setenv(keyStoreEnv, "file")
		writeMetadataOnly(t, "")
		if _, err := Load(path); err == nil {
			t.Fatal("load should fail when no key is stored")
		}
	})
}

func TestDeviceIDMismatchRejectedWithProtectedKey(t *testing.T) {
	useProtector(t, &fakeExternalProtector{})

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, err := Generate("Tampered")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	st := readStored(t, path)
	st.DeviceID = "0000000000000000"
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("mismatched device ID should fail to load")
	}
}

func TestStaleSecureStoreKeyFallsBackToLegacyPlaintext(t *testing.T) {
	fp := &fakeExternalProtector{}
	useProtector(t, fp)

	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	oldID, err := Generate("Old Keychain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fp.Seal(path, oldID.PrivateKey.Seed()); err != nil {
		t.Fatal(err)
	}

	newID, err := Generate("Current Plaintext")
	if err != nil {
		t.Fatal(err)
	}
	writeLegacyIdentity(t, path, newID)

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != newID.Fingerprint() {
		t.Fatal("stale secure-store key overrode the matching plaintext key")
	}
	if got := fp.seed(path); !bytes.Equal(got, newID.PrivateKey.Seed()) {
		t.Fatal("secure store was not updated to the matching key")
	}
	if st := readStored(t, path); st.PrivateKey != "" {
		t.Fatal("plaintext key was not scrubbed after re-sealing")
	}
}
