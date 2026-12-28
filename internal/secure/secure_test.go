package secure_test

import (
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"laninput/internal/identity"
	"laninput/internal/secure"
)

func newID(t *testing.T, name string) *identity.Identity {
	t.Helper()
	id, err := identity.Generate(name)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func handshake(t *testing.T, clientID, serverID *identity.Identity, pinned string) (*tls.Conn, *tls.Conn, error, error) {
	t.Helper()
	serverCert, err := serverID.TLSCertificate()
	if err != nil {
		t.Fatal(err)
	}
	clientCert, err := clientID.TLSCertificate()
	if err != nil {
		t.Fatal(err)
	}
	c, s := net.Pipe()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	tlsClient := tls.Client(c, secure.ClientTLSConfig(clientCert, pinned))
	tlsServer := tls.Server(s, secure.ServerTLSConfig(serverCert))
	clientErr := make(chan error, 1)
	serverErr := make(chan error, 1)
	go func() { clientErr <- tlsClient.Handshake() }()
	go func() { serverErr <- tlsServer.Handshake() }()
	ce := <-clientErr
	se := <-serverErr
	return tlsClient, tlsServer, ce, se
}

func TestIdentitySaveLoadAndFingerprint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "identity.json")
	id, err := identity.LoadOrCreate(path, "Test Mac")
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := identity.LoadOrCreate(path, "Ignored")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Fingerprint() != id.Fingerprint() || loaded.DeviceID != id.DeviceID || loaded.Name != "Test Mac" {
		t.Fatalf("loaded identity differs: %+v vs %+v", loaded, id)
	}
	if len(id.Fingerprint()) != 64 {
		t.Fatalf("fingerprint length = %d", len(id.Fingerprint()))
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("identity mode = %o, want 600", st.Mode().Perm())
	}
	fp, err := identity.NormalizeFingerprint(strings.ToUpper(identity.FormatFingerprint(id.Fingerprint())))
	if err != nil || fp != id.Fingerprint() {
		t.Fatalf("NormalizeFingerprint(format(fp)) = %q, %v", fp, err)
	}
	if _, err := identity.NormalizeFingerprint("SHA256:abcd"); err == nil {
		t.Fatal("short fingerprint should be rejected")
	}
	if _, err := identity.NormalizeFingerprint(strings.Repeat("z", 64)); err == nil {
		t.Fatal("non-hex fingerprint should be rejected")
	}
}

func TestIdentityCorruptionIsRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.json")
	id, _ := identity.Generate("A")
	if err := id.Save(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	tampered := strings.Replace(string(data), id.DeviceID, "0000000000000000", 1)
	if tampered == string(data) {
		t.Fatal("tamper setup failed")
	}
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Load(path); err == nil {
		t.Fatal("mismatched device ID should fail to load")
	}
}

func TestTLSPinningAndExporter(t *testing.T) {
	clientID := newID(t, "Mac")
	serverID := newID(t, "Win")

	t.Run("pinned success", func(t *testing.T) {
		c, s, ce, se := handshake(t, clientID, serverID, serverID.Fingerprint())
		if ce != nil || se != nil {
			t.Fatalf("handshake client=%v server=%v", ce, se)
		}
		defer c.Close()
		defer s.Close()
		if c.ConnectionState().Version != tls.VersionTLS13 {
			t.Fatalf("client version = %x", c.ConnectionState().Version)
		}
		if c.ConnectionState().NegotiatedProtocol != "laninput/1" {
			t.Fatalf("ALPN = %q", c.ConnectionState().NegotiatedProtocol)
		}
		ck, err := secure.ExportPairingMaterial(c.ConnectionState())
		if err != nil {
			t.Fatal(err)
		}
		sk, err := secure.ExportPairingMaterial(s.ConnectionState())
		if err != nil {
			t.Fatal(err)
		}
		if string(ck) != string(sk) || len(ck) != 32 {
			t.Fatal("client and server exporter secrets differ")
		}
		cfp, err := secure.PeerFingerprint(s.ConnectionState())
		if err != nil || cfp != clientID.Fingerprint() {
			t.Fatalf("server sees client fp %q, %v", cfp, err)
		}
		sfp, err := secure.PeerFingerprint(c.ConnectionState())
		if err != nil || sfp != serverID.Fingerprint() {
			t.Fatalf("client sees server fp %q, %v", sfp, err)
		}
	})

	t.Run("wrong pin fails", func(t *testing.T) {
		other := newID(t, "Other")
		c, s, ce, se := handshake(t, clientID, serverID, other.Fingerprint())
		if ce == nil {
			c.Close()
			t.Fatal("client should reject mismatched fingerprint")
		}
		if se == nil {
			s.Close()
			t.Fatal("server handshake should fail when client aborts")
		}
	})
}

func TestPairingSAS(t *testing.T) {
	exp := []byte("0123456789abcdef0123456789abcdef")
	code := secure.PairingSAS(exp, "aa", "bb", "n1", "n2", "req1")
	if len(code) != 6 {
		t.Fatalf("code = %q", code)
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			t.Fatalf("non-digit code %q", code)
		}
	}
	if again := secure.PairingSAS(exp, "aa", "bb", "n1", "n2", "req1"); again != code {
		t.Fatalf("not deterministic: %q vs %q", code, again)
	}
	// Any change to the channel key or transcript must change the code in at
	// least one of these variants (with overwhelming probability).
	variants := []string{
		secure.PairingSAS([]byte("1123456789abcdef0123456789abcdef"), "aa", "bb", "n1", "n2", "req1"),
		secure.PairingSAS(exp, "ab", "bb", "n1", "n2", "req1"),
		secure.PairingSAS(exp, "aa", "bc", "n1", "n2", "req1"),
		secure.PairingSAS(exp, "aa", "bb", "n9", "n2", "req1"),
		secure.PairingSAS(exp, "aa", "bb", "n1", "n9", "req1"),
		secure.PairingSAS(exp, "aa", "bb", "n1", "n2", "req2"),
	}
	same := 0
	for _, v := range variants {
		if v == code {
			same++
		}
	}
	if same == len(variants) {
		t.Fatal("SAS ignores all transcript inputs")
	}
	// Ensure field boundaries are length-prefixed: splitting the same bytes at a
	// different boundary must yield a different code.
	if secure.PairingSAS(exp, "aab", "b", "n1", "n2", "req1") == code {
		t.Fatal("field boundaries are not length-prefixed")
	}
}

func TestRandomHelpers(t *testing.T) {
	a, err := secure.RandomHex(8)
	if err != nil || len(a) != 16 {
		t.Fatalf("RandomHex = %q, %v", a, err)
	}
	b, _ := secure.RandomHex(8)
	if a == b {
		t.Fatal("RandomHex repeated")
	}
	tok, err := secure.RandomToken(24)
	if err != nil || len(tok) != 32 {
		t.Fatalf("RandomToken = %q, %v", tok, err)
	}
}
