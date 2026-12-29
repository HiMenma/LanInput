//go:build darwin && cgo

package identity

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestKeychainIntegration exercises the real macOS Keychain. It is opt-in so
// normal `go test ./...` runs never touch the developer's keychain.
func TestKeychainIntegration(t *testing.T) {
	if os.Getenv("LANINPUT_KEYCHAIN_TEST") == "" {
		t.Skip("set LANINPUT_KEYCHAIN_TEST=1 to run against the real macOS Keychain")
	}
	t.Setenv(keyStoreEnv, "os")
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	t.Cleanup(func() { _ = deleteKeychainSeed(path) })

	id, err := Generate("Keychain Integration")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), base64.StdEncoding.EncodeToString(id.PrivateKey.Seed())) {
		t.Fatal("private key seed leaked into identity.json")
	}
	var st storedIdentity
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if st.PrivateKey != "" || st.KeyStore != keyStoreKeychain {
		t.Fatalf("unexpected stored identity: %+v", st)
	}
	seed, err := keychainProtector{}.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(seed, id.PrivateKey.Seed()) {
		t.Fatal("keychain seed mismatch")
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || loaded.DeviceID != id.DeviceID {
		t.Fatal("loaded identity differs")
	}

	// A legacy plaintext identity.json migrates into the keychain without
	// changing the device ID or fingerprint.
	if err := deleteKeychainSeed(path); err != nil {
		t.Fatal(err)
	}
	legacyID, err := Generate("Legacy Keychain")
	if err != nil {
		t.Fatal(err)
	}
	legacy := storedIdentity{
		Version:    1,
		DeviceID:   legacyID.DeviceID,
		Name:       legacyID.Name,
		KeyStore:   keyStoreFile,
		PrivateKey: base64.StdEncoding.EncodeToString(legacyID.PrivateKey.Seed()),
		CreatedAt:  legacyID.CreatedAt,
	}
	data, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	migrated, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Fingerprint() != legacyID.Fingerprint() || migrated.DeviceID != legacyID.DeviceID {
		t.Fatal("migration changed identity")
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), legacy.PrivateKey) {
		t.Fatal("legacy plaintext key was not scrubbed")
	}
	seed, err = keychainProtector{}.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(seed, legacyID.PrivateKey.Seed()) {
		t.Fatal("migrated keychain seed mismatch")
	}
}

// TestKeychainPersistsAcrossProcesses verifies that a key saved by one
// process is readable by a fresh process (an app relaunch), which is the
// normal path for the macOS Keychain backend. It is opt-in like the test
// above.
func TestKeychainPersistsAcrossProcesses(t *testing.T) {
	if os.Getenv("LANINPUT_KEYCHAIN_TEST") == "" {
		t.Skip("set LANINPUT_KEYCHAIN_TEST=1 to run against the real macOS Keychain")
	}
	if os.Getenv("LANINPUT_KEYCHAIN_STAGE") == "load" {
		t.Setenv(keyStoreEnv, "os")
		loaded, err := Load(os.Getenv("LANINPUT_KEYCHAIN_PATH"))
		if err != nil {
			t.Fatalf("child load: %v", err)
		}
		if loaded.Fingerprint() != os.Getenv("LANINPUT_KEYCHAIN_FP") {
			t.Fatalf("child fingerprint = %s, want %s", loaded.Fingerprint(), os.Getenv("LANINPUT_KEYCHAIN_FP"))
		}
		return
	}

	t.Setenv(keyStoreEnv, "os")
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	t.Cleanup(func() { _ = deleteKeychainSeed(path) })
	id, err := Generate("Keychain Cross Process")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run", "^TestKeychainPersistsAcrossProcesses$")
	cmd.Env = append(os.Environ(),
		"LANINPUT_KEYCHAIN_STAGE=load",
		"LANINPUT_KEYCHAIN_PATH="+path,
		"LANINPUT_KEYCHAIN_FP="+id.Fingerprint(),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child process load failed: %v\n%s", err, out)
	}
}
