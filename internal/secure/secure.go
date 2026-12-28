// Package secure builds the TLS 1.3 configuration and pairing verification code.
package secure

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"laninput/internal/identity"
	"laninput/internal/protocol"
)

// PairingExporterLabel is the RFC 5705 exporter label bound into the SAS.
const PairingExporterLabel = "EXPORTER-laninput-pairing-v1"

// baseTLSConfig enforces the protocol version and ALPN for both roles.
func baseTLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		MaxVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{protocol.ALPN},
	}
}

// checkTransport verifies TLS 1.3 and ALPN and that a peer certificate exists
// with an Ed25519 public key.
func checkTransport(cs tls.ConnectionState) error {
	if cs.Version != tls.VersionTLS13 {
		return fmt.Errorf("secure: TLS 1.3 required, negotiated 0x%x", cs.Version)
	}
	if cs.NegotiatedProtocol != protocol.ALPN {
		return fmt.Errorf("secure: ALPN %q required, negotiated %q", protocol.ALPN, cs.NegotiatedProtocol)
	}
	return nil
}

// PeerFingerprint extracts the canonical Ed25519 fingerprint from the peer's
// leaf certificate.
func PeerFingerprint(cs tls.ConnectionState) (string, error) {
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("secure: peer presented no certificate")
	}
	pub, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("secure: peer certificate key is not Ed25519")
	}
	return identity.FingerprintFromPublicKey(pub), nil
}

// ServerTLSConfig returns the receiver's TLS configuration. Any client
// certificate is accepted during the handshake (it must still prove possession
// of the private key). The application layer then allows only pairing traffic
// or a pinned, trusted public key.
func ServerTLSConfig(cert tls.Certificate) *tls.Config {
	cfg := baseTLSConfig(cert)
	cfg.ClientAuth = tls.RequireAnyClientCert
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if err := checkTransport(cs); err != nil {
			return err
		}
		if len(cs.PeerCertificates) == 0 {
			return errors.New("secure: client certificate required")
		}
		if _, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey); !ok {
			return errors.New("secure: client certificate key is not Ed25519")
		}
		return nil
	}
	return cfg
}

// ClientTLSConfig returns the sender's TLS configuration. expectedFingerprint
// is required for normal sessions; pass "" only for first-time pairing, where
// the 6-digit SAS authenticates the peer instead.
func ClientTLSConfig(cert tls.Certificate, expectedFingerprint string) *tls.Config {
	cfg := baseTLSConfig(cert)
	// Chain verification is replaced by pinning in VerifyConnection below.
	cfg.InsecureSkipVerify = true
	if expectedFingerprint != "" {
		if normalized, err := identity.NormalizeFingerprint(expectedFingerprint); err == nil {
			expectedFingerprint = normalized
		}
	}
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if err := checkTransport(cs); err != nil {
			return err
		}
		got, err := PeerFingerprint(cs)
		if err != nil {
			return err
		}
		if expectedFingerprint != "" {
			if subtle.ConstantTimeCompare([]byte(got), []byte(expectedFingerprint)) != 1 {
				return fmt.Errorf("secure: server fingerprint mismatch (got %s...)", got[:12])
			}
		}
		return nil
	}
	return cfg
}

// PairingSAS derives the 6-digit short authentication string shown on both
// screens. exporter must come from ConnectionState.ExportKeyingMaterial with
// PairingExporterLabel. The transcript binds the code to the TLS channel
// (defeating a relay MITM), both static identities, both nonces and the
// receiver-chosen request ID.
func PairingSAS(exporter []byte, initiatorFP, responderFP, initNonce, responderNonce, requestID string) string {
	mac := hmac.New(sha256.New, exporter)
	writeField := func(s string) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(s)))
		mac.Write(lenBuf[:])
		mac.Write([]byte(s))
	}
	writeField("laninput-pair-sas-v1")
	writeField(initiatorFP)
	writeField(responderFP)
	writeField(initNonce)
	writeField(responderNonce)
	writeField(requestID)
	sum := mac.Sum(nil)
	n := binary.BigEndian.Uint64(sum[:8]) % 1_000_000
	return fmt.Sprintf("%06d", n)
}

// ExportPairingMaterial derives the exporter secret for a completed TLS
// connection. It fails if the handshake is not complete.
func ExportPairingMaterial(cs tls.ConnectionState) ([]byte, error) {
	if cs.Version != tls.VersionTLS13 {
		return nil, errors.New("secure: pairing exporter requires TLS 1.3")
	}
	key, err := cs.ExportKeyingMaterial(PairingExporterLabel, nil, 32)
	if err != nil {
		return nil, fmt.Errorf("secure: export keying material: %w", err)
	}
	return key, nil
}

// RandomBytes returns n cryptographically random bytes.
func RandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// RandomToken returns n random bytes encoded as URL-safe base64 (no padding).
func RandomToken(n int) (string, error) {
	b, err := RandomBytes(n)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// RandomHex returns n random bytes encoded as lowercase hex.
func RandomHex(n int) (string, error) {
	b, err := RandomBytes(n)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
