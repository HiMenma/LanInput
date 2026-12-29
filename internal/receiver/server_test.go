package receiver_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
	"laninput/internal/secure"
	"laninput/internal/trust"
)

type recordingInjector struct {
	mu       sync.Mutex
	active   bool
	releases int
	events   int
}

func (r *recordingInjector) SetActive(active bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active = active
	return nil
}

func (r *recordingInjector) Inject(protocol.InputEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active {
		return nil
	}
	r.events++
	return nil
}

func (r *recordingInjector) ReleaseAll() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releases++
	r.active = false
	return nil
}

func (r *recordingInjector) snapshot() (releases, events int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.releases, r.events
}

type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (c *logCapture) add(line string) {
	c.mu.Lock()
	c.lines = append(c.lines, line)
	c.mu.Unlock()
}

func (c *logCapture) contains(sub string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, line := range c.lines {
		if strings.Contains(line, sub) {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestHeartbeatTimeoutEndsSessionAndReleases verifies that a sender that stops
// sending heartbeats is dropped after the receiver's read timeout, with a
// clear log line and a ReleaseAll so no key stays stuck.
func TestHeartbeatTimeoutEndsSessionAndReleases(t *testing.T) {
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver.json"), "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := identity.Generate("Silent Mac")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := trust.Load(filepath.Join(dir, "peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Add(trust.Peer{Fingerprint: clientID.Fingerprint(), Name: "Silent Mac"}); err != nil {
		t.Fatal(err)
	}
	inj := &recordingInjector{}
	capture := &logCapture{}
	srv := receiver.New(serverID, tr, inj, receiver.Config{
		Host:             "127.0.0.1",
		Port:             -1,
		HeartbeatMS:      50,
		HeartbeatTimeout: 100 * time.Millisecond, // effective timeout: 3 * 50ms = 150ms
	}, logging.NewMemory(capture.add))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	raw, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := clientID.TLSCertificate()
	if err != nil {
		t.Fatal(err)
	}
	conn := tls.Client(raw, secure.ClientTLSConfig(cert, serverID.Fingerprint()))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(ctx); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	hello := protocol.ClientHello{
		Protocol: protocol.ProtocolVersion,
		Device:   clientID.DeviceInfo(protocol.RoleSender),
		Nonce:    "test-nonce",
	}
	payload, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteFrame(conn, protocol.FrameClientHello, payload); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	typ, _, err := protocol.ReadFrame(conn)
	if err != nil || typ != protocol.FrameSessionAccept {
		t.Fatalf("SessionAccept: typ=0x%02x err=%v", byte(typ), err)
	}
	if st := srv.Status(); st.Session == nil {
		t.Fatal("session not registered after SessionAccept")
	}

	// Stay silent: no Ping, so the receiver must hit its heartbeat timeout.
	waitFor(t, "heartbeat timeout log", 2*time.Second, func() bool {
		return capture.contains("heartbeat timeout")
	})
	waitFor(t, "session cleanup", 2*time.Second, func() bool {
		return srv.Status().Session == nil && capture.contains("ended after")
	})
	releases, _ := inj.snapshot()
	if releases == 0 {
		t.Fatal("ReleaseAll was not called after heartbeat timeout")
	}
	if !capture.contains("closed") && !capture.contains("heartbeat timeout") {
		t.Fatal("missing session end reason in log")
	}
}

// TestCloseUnblocksPendingHandshake verifies that Close returns promptly even
// when a client opened a TCP connection and stalled during the TLS handshake.
func TestCloseUnblocksPendingHandshake(t *testing.T) {
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver.json"), "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := trust.Load(filepath.Join(dir, "peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := receiver.New(serverID, tr, nil, receiver.Config{Host: "127.0.0.1", Port: -1}, logging.NewMemory(nil))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := net.DialTimeout("tcp", srv.Addr(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	// Let the accept loop hand the connection to handleConn.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close took %v with a stalled handshake connection; want prompt shutdown", elapsed)
	}
}
