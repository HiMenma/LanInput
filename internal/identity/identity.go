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
	identityVersion = 1
)

// Identity is the in-memory device identity.
type Identity struct {
	DeviceID   string
	Name       string
	PrivateKey ed25519.PrivateKey
	PublicKey  ed25519.PublicKey
	CreatedAt  time.Time
}

type storedIdentity struct {
	Version    int       `json:"version"`
	DeviceID   string    `json:"deviceId"`
	Name       string    `json:"name"`
	PrivateKey string    `json:"privateKey"` // base64 of the 32-byte Ed25519 seed
	CreatedAt  time.Time `json:"createdAt"`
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

// Load reads an identity from path.
func Load(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st storedIdentity
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("identity: parse %s: %w", path, err)
	}
	seed, err := base64.StdEncoding.DecodeString(st.PrivateKey)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("identity: stored private key is invalid")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	derivedID := DeviceIDFromPublicKey(pub)
	if st.DeviceID != "" && st.DeviceID != derivedID {
		return nil, errors.New("identity: stored device ID does not match private key")
	}
	name := strings.TrimSpace(st.Name)
	if name == "" {
		name = "LanInput Device"
	}
	return &Identity{
		DeviceID:   derivedID,
		Name:       name,
		PrivateKey: priv,
		PublicKey:  pub,
		CreatedAt:  st.CreatedAt,
	}, nil
}

// Save writes the identity atomically with 0600 permissions.
func (id *Identity) Save(path string) error {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return errors.New("identity: invalid private key")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	st := storedIdentity{
		Version:    identityVersion,
		DeviceID:   id.DeviceID,
		Name:       id.Name,
		PrivateKey: base64.StdEncoding.EncodeToString(id.PrivateKey.Seed()),
		CreatedAt:  id.CreatedAt,
	}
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
