// Package identity manages the long-term Ed25519 device key, its fingerprint
// and the self-signed X.509 certificate presented during TLS handshakes.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"laninput/internal/protocol"
)

const (
	// FingerprintLen is the number of lowercase hex characters in a fingerprint.
	FingerprintLen  = sha256.Size * 2
	identityVersion = 2
)

// Identity is the in-memory device identity.
type Identity struct {
	DeviceID   string
	Name       string
	PrivateKey ed25519.PrivateKey
	PublicKey  ed25519.PublicKey
	CreatedAt  time.Time
}

// storedIdentity is the on-disk representation of a device identity. The
// Ed25519 seed normally lives in OS secure storage (macOS Keychain) or is
// sealed with DPAPI in ProtectedKey (Windows); only public metadata is kept in
// the clear. PrivateKey is the legacy 0600 file format, read for migration (or
// used when the plaintext file backend is explicitly selected).
type storedIdentity struct {
	Version      int       `json:"version"`
	DeviceID     string    `json:"deviceId"`
	Name         string    `json:"name"`
	KeyStore     string    `json:"keyStore,omitempty"`     // "keychain", "dpapi" or "file"
	PrivateKey   string    `json:"privateKey,omitempty"`   // base64 of the 32-byte Ed25519 seed (legacy or explicit file mode)
	ProtectedKey string    `json:"protectedKey,omitempty"` // base64 of the OS-protected seed (Windows DPAPI)
	CreatedAt    time.Time `json:"createdAt"`
}

// FingerprintFromPublicKey returns the lowercase hex SHA-256 of an Ed25519
// public key. This is the value pinned by peers.
func FingerprintFromPublicKey(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

// DeviceIDFromPublicKey returns the first 8 bytes of the fingerprint as a short
// stable identifier ("li-" prefix is added by callers in UI only).
func DeviceIDFromPublicKey(pub ed25519.PublicKey) string {
	fp := FingerprintFromPublicKey(pub)
	return fp[:16]
}

// NormalizeFingerprint accepts fingerprints with a "SHA256:" prefix and common
// separators (spaces, colons, dashes) and returns the canonical 64-char lower
// case hex form.
func NormalizeFingerprint(s string) (string, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "sha256:")
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', ':', '-':
			continue
		}
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return "", fmt.Errorf("identity: invalid fingerprint character %q", r)
		}
		b.WriteRune(r)
	}
	out := b.String()
	if len(out) != FingerprintLen {
		return "", fmt.Errorf("identity: fingerprint must have %d hex characters, got %d", FingerprintLen, len(out))
	}
	return out, nil
}

// FormatFingerprint groups a canonical fingerprint in blocks of four for display.
func FormatFingerprint(fp string) string {
	var parts []string
	for i := 0; i < len(fp); i += 4 {
		end := min(i+4, len(fp))
		parts = append(parts, fp[i:end])
	}
	return strings.Join(parts, " ")
}

// Generate creates a new random Ed25519 identity.
func Generate(name string) (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Identity{
		DeviceID:   DeviceIDFromPublicKey(pub),
		Name:       name,
		PrivateKey: priv,
		PublicKey:  pub,
		CreatedAt:  time.Now().UTC(),
	}, nil
}

// Load reads an identity from path. The private key seed is recovered from the
// platform secure store (macOS Keychain or Windows DPAPI). Legacy identity
// files that still hold a plaintext privateKey are migrated transparently:
// the seed is moved into secure storage and scrubbed from the file, keeping
// the device ID and fingerprint (and therefore every trust decision) intact.
func Load(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st storedIdentity
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("identity: parse %s: %w", path, err)
	}

	p := activeProtector()
	var (
		seed          []byte
		pub           ed25519.PublicKey
		fromProtected bool
		protectedErr  error
		plainErr      error
	)

	// Prefer the OS-protected copy of the seed.
	if p != nil {
		blob, derr := base64.StdEncoding.DecodeString(st.ProtectedKey)
		switch {
		case st.ProtectedKey != "" && derr != nil:
			protectedErr = errors.New("identity: stored protected key is invalid")
		default:
			cand, oerr := p.Open(path, blob)
			if oerr != nil {
				if !errors.Is(oerr, errKeyNotFound) {
					protectedErr = oerr
				}
			} else if pk, ok := seedForDevice(cand, st.DeviceID); ok {
				seed, pub, fromProtected = cand, pk, true
			} else {
				protectedErr = errors.New("identity: stored device ID does not match private key")
			}
		}
	}

	// Read the legacy plaintext key (or the explicit file-only backend) so it
	// can be migrated below, or loaded directly in explicit file mode.
	if seed == nil && st.PrivateKey != "" {
		cand, derr := base64.StdEncoding.DecodeString(st.PrivateKey)
		if derr != nil || len(cand) != ed25519.SeedSize {
			plainErr = errors.New("identity: stored private key is invalid")
		} else if pk, ok := seedForDevice(cand, st.DeviceID); ok {
			seed, pub = cand, pk
		} else {
			plainErr = errors.New("identity: stored device ID does not match private key")
		}
	}

	if seed == nil {
		switch {
		case plainErr != nil:
			return nil, plainErr
		case protectedErr != nil:
			return nil, fmt.Errorf("identity: open protected private key: %w", protectedErr)
		case st.PrivateKey != "":
			return nil, errors.New("identity: stored private key is invalid")
		case st.ProtectedKey != "" && p == nil:
			return nil, errors.New("identity: private key is protected by the operating system and cannot be read on this platform")
		case p == nil:
			return nil, errors.New("identity: stored private key is missing")
		default:
			return nil, fmt.Errorf("identity: private key not found in %s", p.Name())
		}
	}

	// Migrate a legacy plaintext key into OS secure storage, or scrub a
	// plaintext copy left behind by an interrupted migration. If OS protection
	// is active and sealing fails, return an error rather than keep using the
	// plaintext copy; plaintext is only allowed in explicit file backend mode.
	if st.PrivateKey != "" {
		migrated := fromProtected
		if !migrated && p != nil {
			blob, serr := p.Seal(path, seed)
			if serr != nil {
				return nil, fmt.Errorf("identity: migrate private key to %s: %w", p.Name(), serr)
			}
			st.ProtectedKey = encodeProtectedKey(blob)
			migrated = true
		}
		if migrated {
			st.PrivateKey = ""
			st.KeyStore = p.Name()
			st.Version = identityVersion
			// The seed is already safe in OS secure storage; the metadata file
			// rewrite scrubs the plaintext copy (retried on next load if needed).
			if werr := writeStoredIdentity(path, st); werr != nil {
				return nil, fmt.Errorf("identity: scrub migrated private key: %w", werr)
			}
		} else if !fileBackendAllowed() {
			return nil, errors.New("identity: OS secure storage is unavailable and plaintext private key storage is disabled")
		}
	}

	name := strings.TrimSpace(st.Name)
	if name == "" {
		name = "LanInput Device"
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return &Identity{
		DeviceID:   DeviceIDFromPublicKey(pub),
		Name:       name,
		PrivateKey: priv,
		PublicKey:  pub,
		CreatedAt:  st.CreatedAt,
	}, nil
}

// seedForDevice validates seed length and checks it matches deviceID when one
// is recorded.
func seedForDevice(seed []byte, deviceID string) (ed25519.PublicKey, bool) {
	if len(seed) != ed25519.SeedSize {
		return nil, false
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	if deviceID != "" && DeviceIDFromPublicKey(pub) != deviceID {
		return nil, false
	}
	return pub, true
}

// Save persists the identity. On platforms with OS secure storage the seed is
// kept in the macOS Keychain or sealed with Windows DPAPI and only public
// metadata is written to path. If sealing into OS secure storage fails, Save
// returns the error and never writes a plaintext privateKey to disk. Plaintext
// 0600 file storage is used only when explicitly selected via
// LANINPUT_IDENTITY_KEY_STORE=file (or by default inside `go test` binaries).
func (id *Identity) Save(path string) error {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return errors.New("identity: invalid private key")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	seed := id.PrivateKey.Seed()
	st := storedIdentity{
		Version:   identityVersion,
		DeviceID:  id.DeviceID,
		Name:      id.Name,
		CreatedAt: id.CreatedAt,
	}
	if p := activeProtector(); p != nil {
		blob, err := p.Seal(path, seed)
		if err != nil {
			return fmt.Errorf("identity: seal private key in %s: %w", p.Name(), err)
		}
		st.KeyStore = p.Name()
		st.ProtectedKey = encodeProtectedKey(blob)
		return writeStoredIdentity(path, st)
	}
	if !fileBackendAllowed() {
		return errors.New("identity: OS secure storage is unavailable; refusing to write plaintext private key (set LANINPUT_IDENTITY_KEY_STORE=file to explicitly opt in)")
	}
	st.KeyStore = keyStoreFile
	st.PrivateKey = base64.StdEncoding.EncodeToString(seed)
	return writeStoredIdentity(path, st)
}

func encodeProtectedKey(blob []byte) string {
	if len(blob) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(blob)
}

func writeStoredIdentity(path string, st storedIdentity) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
}

// LoadOrCreate loads an identity, creating and persisting a new one if path
// does not exist.
func LoadOrCreate(path, defaultName string) (*Identity, error) {
	id, err := Load(path)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if strings.TrimSpace(defaultName) == "" {
		defaultName = "LanInput Device"
	}
	id, err = Generate(defaultName)
	if err != nil {
		return nil, err
	}
	if err := id.Save(path); err != nil {
		return nil, err
	}
	return id, nil
}

// Fingerprint returns this identity's canonical fingerprint.
func (id *Identity) Fingerprint() string {
	return FingerprintFromPublicKey(id.PublicKey)
}

// DeviceInfo returns the wire representation shown to peers.
func (id *Identity) DeviceInfo(role string) protocol.DeviceInfo {
	return protocol.DeviceInfo{
		DeviceID:    id.DeviceID,
		Name:        id.Name,
		Fingerprint: id.Fingerprint(),
		Role:        role,
		AppVersion:  protocol.AppVersion,
	}
}

// TLSCertificate builds a fresh self-signed certificate around the identity key.
// The fingerprint is derived from the public key, so a new certificate never
// breaks pinning.
func (id *Identity) TLSCertificate() (tls.Certificate, error) {
	serialMax := new(big.Int).Lsh(big.NewInt(1), 127)
	serial, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "laninput-" + id.DeviceID,
			Organization: []string{"LanInput"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		DNSNames:              []string{"laninput-" + id.DeviceID + ".invalid"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, id.PublicKey, id.PrivateKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  id.PrivateKey,
		Leaf:        leaf,
	}, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
