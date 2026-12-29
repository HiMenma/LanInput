package service

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"laninput/internal/protocol"
	"laninput/internal/receiver"
)

func waitUntil(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func writeAgentInit(t *testing.T, conn net.Conn, init AgentInit) {
	t.Helper()
	b, err := json.Marshal(init)
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteFrame(conn, FrameAgentInit, b); err != nil {
		t.Fatal(err)
	}
}

func readFrameSoon(t *testing.T, conn net.Conn) (protocol.FrameType, []byte) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	typ, p, err := protocol.ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	return typ, p
}

type clientFrame struct {
	typ protocol.FrameType
	p   []byte
	err error
}

// startFrameReader reads frames from an agent pipe client. A goroutine is
// required because net.Pipe writes are synchronous: the hub blocks until the
// agent reads. Real Windows named pipes have a buffer, so this only matters
// for the test transport.
func startFrameReader(conn net.Conn) <-chan clientFrame {
	ch := make(chan clientFrame, 16)
	go func() {
		for {
			typ, p, err := protocol.ReadFrame(conn)
			ch <- clientFrame{typ, p, err}
			if err != nil {
				return
			}
		}
	}()
	return ch
}

func nextFrame(t *testing.T, ch <-chan clientFrame) (protocol.FrameType, []byte) {
	t.Helper()
	select {
	case f := <-ch:
		if f.err != nil {
			t.Fatalf("agent read: %v", f.err)
		}
		return f.typ, f.p
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame from hub")
		return 0, nil
	}
}

func expectClosed(t *testing.T, what string, ch <-chan clientFrame) {
	t.Helper()
	select {
	case f := <-ch:
		if f.err == nil {
			t.Fatalf("%s: expected connection close, got frame 0x%02x", what, byte(f.typ))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: timed out waiting for connection close", what)
	}
}

func TestAgentHubForwardingAndSessionSwitch(t *testing.T) {
	hub := NewAgentHub(nil)
	hub.Expect("tok1", 2)
	server, client := net.Pipe()
	defer client.Close()
	frames := startFrameReader(client)
	go hub.HandleConn(server)

	writeAgentInit(t, client, AgentInit{Token: "tok1", SessionID: 2, PID: 1234, Desktop: "Winlogon"})
	waitUntil(t, "agent connected", time.Second, hub.AgentConnected)
	if hub.AgentSession() != 2 {
		t.Fatalf("agent session = %d", hub.AgentSession())
	}

	// SetActive(true) -> FrameControl{Active:true}
	if err := hub.SetActive(true); err != nil {
		t.Fatal(err)
	}
	typ, p := nextFrame(t, frames)
	var ctrl protocol.Control
	if typ != protocol.FrameControl || json.Unmarshal(p, &ctrl) != nil || !ctrl.Active {
		t.Fatalf("active control frame = %x %s", byte(typ), p)
	}

	// Inject -> FrameInput with the same event.
	ev := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Mods: protocol.ModShift, Text: "A", Seq: 9, TimestampUs: 42}
	if err := hub.Inject(ev); err != nil {
		t.Fatal(err)
	}
	typ, p = nextFrame(t, frames)
	if typ != protocol.FrameInput {
		t.Fatalf("frame type = %x, want input", byte(typ))
	}
	got, err := protocol.DecodeInputEvent(p)
	if err != nil || got != ev {
		t.Fatalf("forwarded event = %+v, %v; want %+v", got, err, ev)
	}

	// ReleaseAll -> FrameIPCRelease
	if err := hub.ReleaseAll(); err != nil {
		t.Fatal(err)
	}
	typ, p = nextFrame(t, frames)
	if typ != protocol.FrameIPCRelease || len(p) != 0 {
		t.Fatalf("release frame = %x len %d", byte(typ), len(p))
	}

	// SetActive(false) -> FrameControl{Active:false}
	if err := hub.SetActive(false); err != nil {
		t.Fatal(err)
	}
	typ, p = nextFrame(t, frames)
	if typ != protocol.FrameControl || json.Unmarshal(p, &ctrl) != nil || ctrl.Active {
		t.Fatalf("inactive control frame = %x %s", byte(typ), p)
	}

	// A new console session expects a fresh token and closes the old agent.
	hub.Expect("tok2", 3)
	expectClosed(t, "old agent after session switch", frames)
	waitUntil(t, "old agent rejected", time.Second, func() bool { return !hub.AgentConnected() })
	if err := hub.SetActive(true); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("SetActive(true) without agent = %v", err)
	}
	if err := hub.Inject(ev); !errors.Is(err, ErrNoAgent) {
		t.Fatalf("Inject without agent = %v", err)
	}
	// Releasing with no agent attached is a harmless no-op.
	if err := hub.ReleaseAll(); err != nil {
		t.Fatalf("ReleaseAll without agent = %v", err)
	}
	if err := hub.SetActive(false); err != nil {
		t.Fatalf("SetActive(false) without agent = %v", err)
	}

	// The old token is no longer accepted.
	oldServer, oldClient := net.Pipe()
	defer oldClient.Close()
	oldFrames := startFrameReader(oldClient)
	go hub.HandleConn(oldServer)
	writeAgentInit(t, oldClient, AgentInit{Token: "tok1", SessionID: 3})
	expectClosed(t, "stale token connection", oldFrames)
	waitUntil(t, "stale agent rejected", time.Second, func() bool { return !hub.AgentConnected() })

	// New token + session connects and receives input again.
	server2, client2 := net.Pipe()
	defer client2.Close()
	frames2 := startFrameReader(client2)
	go hub.HandleConn(server2)
	writeAgentInit(t, client2, AgentInit{Token: "tok2", SessionID: 3, PID: 77})
	waitUntil(t, "second agent connected", time.Second, hub.AgentConnected)
	if hub.AgentSession() != 3 {
		t.Fatalf("second agent session = %d", hub.AgentSession())
	}
	if err := hub.SetActive(true); err != nil {
		t.Fatal(err)
	}
	if typ, _ := nextFrame(t, frames2); typ != protocol.FrameControl {
		t.Fatalf("second agent got frame %x", byte(typ))
	}
	hub.Close()
	expectClosed(t, "agent after hub close", frames2)
	waitUntil(t, "hub close disconnects agent", time.Second, func() bool { return !hub.AgentConnected() })
}

func TestAgentHubRejectsBadHandshakeAndDetectsDisconnect(t *testing.T) {
	hub := NewAgentHub(nil)
	hub.Expect("secret", 1)

	// Wrong token.
	s, c := net.Pipe()
	go hub.HandleConn(s)
	writeAgentInit(t, c, AgentInit{Token: "wrong", SessionID: 1})
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := protocol.ReadFrame(c); err == nil {
		t.Fatal("connection with wrong token should be closed")
	}
	c.Close()
	if hub.AgentConnected() {
		t.Fatal("wrong token must not connect")
	}

	// Wrong frame type.
	s, c = net.Pipe()
	go hub.HandleConn(s)
	_ = protocol.WriteFrame(c, protocol.FramePing, []byte(`{}`))
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := protocol.ReadFrame(c); err == nil {
		t.Fatal("non-init frame should close the connection")
	}
	c.Close()

	// Wrong session.
	s, c = net.Pipe()
	go hub.HandleConn(s)
	writeAgentInit(t, c, AgentInit{Token: "secret", SessionID: 9})
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, _, _ = protocol.ReadFrame(c)
	c.Close()
	if hub.AgentConnected() {
		t.Fatal("wrong session must not connect")
	}

	// Valid connection then abrupt disconnect clears the hub.
	s, c = net.Pipe()
	go hub.HandleConn(s)
	writeAgentInit(t, c, AgentInit{Token: "secret", SessionID: 1, PID: 5})
	waitUntil(t, "valid agent", time.Second, hub.AgentConnected)
	c.Close()
	waitUntil(t, "disconnect detected", time.Second, func() bool { return !hub.AgentConnected() })
}

type fakeBackend struct {
	mu         sync.Mutex
	status     receiver.Status
	approved   []string
	rejected   []string
	approveErr error
	accept     bool
	allow      bool
}

func (f *fakeBackend) Status() receiver.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeBackend) PendingPairings() []receiver.PairingRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]receiver.PairingRequest(nil), f.status.Pending...)
}

func (f *fakeBackend) ApprovePairing(id string, approve bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.approveErr != nil {
		return f.approveErr
	}
	if approve {
		f.approved = append(f.approved, id)
	} else {
		f.rejected = append(f.rejected, id)
	}
	return nil
}

func (f *fakeBackend) SetAcceptInput(accept bool) { f.accept = accept }
func (f *fakeBackend) SetAllowPairing(allow bool) { f.allow = allow }

func TestHandleControlOps(t *testing.T) {
	b := &fakeBackend{status: receiver.Status{Running: true, TrustedPeers: 2}}

	resp := HandleControl(b, ControlRequest{Op: "status"})
	if !resp.OK || resp.Status == nil || !resp.Status.Running || resp.Status.TrustedPeers != 2 {
		t.Fatalf("status response = %+v", resp)
	}
	if resp := HandleControl(b, ControlRequest{Op: "approve", ID: "r1"}); !resp.OK || len(b.approved) != 1 || b.approved[0] != "r1" {
		t.Fatalf("approve = %+v, approved %v", resp, b.approved)
	}
	if resp := HandleControl(b, ControlRequest{Op: "reject", ID: "r2"}); !resp.OK || len(b.rejected) != 1 || b.rejected[0] != "r2" {
		t.Fatalf("reject = %+v, rejected %v", resp, b.rejected)
	}
	if resp := HandleControl(b, ControlRequest{Op: "approve"}); resp.OK || !strings.Contains(resp.Error, "required") {
		t.Fatalf("approve without id = %+v", resp)
	}
	if resp := HandleControl(b, ControlRequest{Op: "pause"}); !resp.OK || b.accept {
		t.Fatalf("pause = %+v accept=%v", resp, b.accept)
	}
	if resp := HandleControl(b, ControlRequest{Op: "resume"}); !resp.OK || !b.accept {
		t.Fatalf("resume = %+v accept=%v", resp, b.accept)
	}
	if resp := HandleControl(b, ControlRequest{Op: "allow-pairing", Enabled: true}); !resp.OK || !b.allow {
		t.Fatalf("allow-pairing = %+v allow=%v", resp, b.allow)
	}
	if resp := HandleControl(b, ControlRequest{Op: "bogus"}); resp.OK || !strings.Contains(resp.Error, "unknown") {
		t.Fatalf("unknown op = %+v", resp)
	}
	b.approveErr = errors.New("pairing request not found")
	if resp := HandleControl(b, ControlRequest{Op: "approve", ID: "missing"}); resp.OK || resp.Error != "pairing request not found" {
		t.Fatalf("approve error = %+v", resp)
	}
}

func TestHandleControlConnRoundTrip(t *testing.T) {
	b := &fakeBackend{status: receiver.Status{Running: true, ListenAddr: "0.0.0.0:42051"}}
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		HandleControlConn(server, b, nil)
		close(done)
	}()
	defer client.Close()

	req, _ := json.Marshal(ControlRequest{Op: "status"})
	if err := protocol.WriteFrame(client, protocol.FrameControl, req); err != nil {
		t.Fatal(err)
	}
	typ, p := readFrameSoon(t, client)
	if typ != protocol.FrameControl {
		t.Fatalf("response frame = %x", byte(typ))
	}
	var resp ControlResponse
	if err := json.Unmarshal(p, &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Status == nil || resp.Status.ListenAddr != "0.0.0.0:42051" {
		t.Fatalf("response = %+v", resp)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not close connection")
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != protocol.DefaultPort || !cfg.MetaAsCtrl || !cfg.AllowPairing || !cfg.AcceptOnStart {
		t.Fatalf("defaults = %+v", cfg)
	}

	// Partial JSON keeps defaults for omitted fields.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"port":43000,"metaAsCtrl":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 43000 || cfg.MetaAsCtrl || !cfg.AllowPairing || cfg.Host != "0.0.0.0" {
		t.Fatalf("overlay = %+v", cfg)
	}

	for name, body := range map[string]string{
		"bad port":      `{"port":70000}`,
		"bad heartbeat": `{"heartbeatMs":10}`,
		"bad json":      `{`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(dir); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}
