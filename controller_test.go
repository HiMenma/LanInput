//go:build darwin

package main

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"laninput/internal/discovery"
	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
	"laninput/internal/trust"
)

func TestNormalizeEndpoint(t *testing.T) {
	valid := []struct{ in, want string }{
		{"192.168.1.20", "192.168.1.20:42051"},
		{"192.168.1.20:43000", "192.168.1.20:43000"},
		{"tcp://192.168.1.20:42051", "192.168.1.20:42051"},
		{"win-pc.local", "win-pc.local:42051"},
		{"  win-pc.local  ", "win-pc.local:42051"},
		{"[fe80::1]:42051", "[fe80::1]:42051"},
		{"fe80::1", "[fe80::1]:42051"},
		{"192.168.1.20:", "192.168.1.20:42051"},
	}
	for _, tc := range valid {
		got, err := normalizeEndpoint(tc.in)
		if err != nil {
			t.Errorf("normalizeEndpoint(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeEndpoint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", "   ", ":42051", "http://host", "host/path", "host:abc", "host:70000", "host name", "host:-1"}
	for _, in := range invalid {
		if got, err := normalizeEndpoint(in); err == nil {
			t.Errorf("normalizeEndpoint(%q) = %q, want error", in, got)
		}
	}
}

func TestParseLogLine(t *testing.T) {
	line := "2026-12-28 18:58:46.559 [INFO] LanInput sender ready"
	got := parseLogLine(line)
	if got.Time != "2026-12-28 18:58:46.559" || got.Level != "INFO" || got.Message != "LanInput sender ready" {
		t.Fatalf("parseLogLine = %+v", got)
	}
	warn := parseLogLine("2026-12-28 18:58:46.559 [WARN] capture permissions incomplete")
	if warn.Level != "WARN" {
		t.Fatalf("warn level = %q", warn.Level)
	}
	raw := parseLogLine("plain message")
	if raw.Level != "INFO" || raw.Message != "plain message" || raw.Time != "" {
		t.Fatalf("fallback parse = %+v", raw)
	}
}

func TestIsReleaseChord(t *testing.T) {
	chord := protocol.InputEvent{
		Kind: protocol.KindKeyDown,
		Code: uint16(protocol.KeySpace),
		Mods: protocol.ModCtrl | protocol.ModAlt,
	}
	if !isReleaseChord(chord) {
		t.Fatal("ctrl+alt+space should release control")
	}
	escape := protocol.InputEvent{
		Kind: protocol.KindKeyDown,
		Code: uint16(protocol.KeyEscape),
		Mods: protocol.ModCtrl | protocol.ModAlt,
	}
	if !isReleaseChord(escape) {
		t.Fatal("ctrl+alt+escape should release control")
	}
	plain := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeySpace)}
	if isReleaseChord(plain) {
		t.Fatal("plain space must not release control")
	}
	up := protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeySpace), Mods: protocol.ModCtrl | protocol.ModAlt}
	if isReleaseChord(up) {
		t.Fatal("key up must not trigger release")
	}
}

func TestRebuildDevicesMergesSources(t *testing.T) {
	dir := t.TempDir()
	st, err := trust.Load(filepath.Join(dir, "peers.json"))
	if err != nil {
		t.Fatalf("trust.Load: %v", err)
	}
	trustedFP := strings.Repeat("a", 64)
	otherFP := strings.Repeat("b", 64)
	if err := st.Add(trust.Peer{
		Fingerprint: trustedFP,
		DeviceID:    trustedFP[:16],
		Name:        "Old Name",
		Role:        protocol.RoleReceiver,
		Endpoint:    "10.0.0.5:42051",
		PairedAt:    time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("trust.Add: %v", err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	c := &Controller{
		store: st,
		manual: []string{
			"10.0.0.9:42051",
			"10.0.0.5:42051", // same endpoint as trusted: must not duplicate
		},
		discovered: map[string]discovery.Device{
			"dev-trusted": {
				Name:        "Receiver Live",
				DeviceID:    trustedFP[:16],
				Fingerprint: trustedFP,
				Role:        protocol.RoleReceiver,
				Endpoint:    "10.0.0.5:42051",
				LastSeen:    now,
			},
			"dev-manual": {
				Name:        "Manual Live",
				DeviceID:    otherFP[:16],
				Fingerprint: otherFP,
				Role:        protocol.RoleReceiver,
				Endpoint:    "10.0.0.9:42051",
				LastSeen:    now,
			},
			"dev-mdns": {
				Name:        "Found Receiver",
				DeviceID:    strings.Repeat("c", 16),
				Fingerprint: strings.Repeat("c", 64),
				Role:        protocol.RoleReceiver,
				Endpoint:    "10.0.0.12:42051",
				LastSeen:    now,
			},
			"dev-sender": {
				Name:        "Another Mac",
				DeviceID:    strings.Repeat("d", 16),
				Fingerprint: strings.Repeat("d", 64),
				Role:        protocol.RoleSender,
				Endpoint:    "10.0.0.13:42051",
				LastSeen:    now,
			},
		},
	}
	c.rebuildDevicesLocked()
	if len(c.devices) != 3 {
		t.Fatalf("devices = %+v, want 3 rows", c.devices)
	}
	bySource := map[string]DeviceView{}
	for _, d := range c.devices {
		bySource[d.Source] = d
	}
	trusted, ok := bySource["trusted"]
	if !ok {
		t.Fatalf("missing trusted row: %+v", c.devices)
	}
	if trusted.Key != trustedFP || !trusted.Online || trusted.Name != "Receiver Live" || trusted.Endpoint != "10.0.0.5:42051" {
		t.Fatalf("trusted row = %+v", trusted)
	}
	manual, ok := bySource["manual"]
	if !ok {
		t.Fatalf("missing manual row: %+v", c.devices)
	}
	if manual.Key != "manual:10.0.0.9:42051" || manual.Name != "Manual Live" || manual.Fingerprint != otherFP || !manual.Online {
		t.Fatalf("manual row = %+v", manual)
	}
	mdns, ok := bySource["mdns"]
	if !ok {
		t.Fatalf("missing mdns row: %+v", c.devices)
	}
	if mdns.Name != "Found Receiver" || mdns.Trusted || mdns.Endpoint != "10.0.0.12:42051" {
		t.Fatalf("mdns row = %+v", mdns)
	}
	for _, d := range c.devices {
		if d.Role == protocol.RoleSender {
			t.Fatalf("sender-only device leaked into roster: %+v", d)
		}
	}
}

type recordedInput struct {
	seq  uint64
	kind protocol.EventKind
	code uint16
	text string
}

type testInjector struct {
	mu       sync.Mutex
	active   bool
	events   []recordedInput
	releases int
}

func (i *testInjector) SetActive(active bool) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.active = active
	if !active {
		i.releases++
	}
	return nil
}

func (i *testInjector) Inject(ev protocol.InputEvent) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.active {
		return nil
	}
	i.events = append(i.events, recordedInput{seq: ev.Seq, kind: ev.Kind, code: ev.Code, text: ev.Text})
	return nil
}

func (i *testInjector) ReleaseAll() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.releases++
	return nil
}

func (i *testInjector) snapshot() []recordedInput {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]recordedInput(nil), i.events...)
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestControllerPairConnectSendAndForget(t *testing.T) {
	t.Setenv("LANINPUT_DATA_DIR", filepath.Join(t.TempDir(), "sender"))
	rid, err := identity.Generate("WinReceiver")
	if err != nil {
		t.Fatalf("receiver identity: %v", err)
	}
	rstore, err := trust.Load(filepath.Join(t.TempDir(), "peers.json"))
	if err != nil {
		t.Fatalf("receiver trust: %v", err)
	}
	inj := &testInjector{}
	recvLog := logging.NewMemory(nil)
	recvCtx, recvCancel := context.WithCancel(context.Background())
	defer recvCancel()
	srv := receiver.New(rid, rstore, inj, receiver.Config{
		Host:             "127.0.0.1",
		Port:             -1,
		AllowPairing:     true,
		HeartbeatTimeout: 5 * time.Second,
	}, recvLog)
	if err := srv.Start(recvCtx); err != nil {
		t.Fatalf("receiver start: %v", err)
	}
	defer srv.Close()
	endpoint := srv.Addr()

	ctrl, err := NewController()
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	ctrlCtx, ctrlCancel := context.WithCancel(context.Background())
	ctrl.ctx = ctrlCtx
	ctrl.cancel = ctrlCancel
	defer ctrl.shutdown()

	if err := ctrl.AddManualDevice(endpoint); err != nil {
		t.Fatalf("AddManualDevice: %v", err)
	}
	st := ctrl.GetState()
	if len(st.Devices) != 1 || st.Devices[0].Source != "manual" || st.Devices[0].Endpoint != endpoint {
		t.Fatalf("manual device state = %+v", st.Devices)
	}
	key := st.Devices[0].Key
	if err := ctrl.AddManualDevice(endpoint); err == nil {
		t.Fatal("adding the same manual endpoint twice should fail")
	}

	if err := ctrl.PairDevice(key); err != nil {
		t.Fatalf("PairDevice: %v", err)
	}
	waitFor(t, 5*time.Second, "pairing challenge", func() bool {
		s := ctrl.GetState()
		return s.Pairing.Active && s.Pairing.State == "awaiting" && len(s.Pairing.Code) == 6
	})
	pairState := ctrl.GetState().Pairing
	if pairState.Fingerprint != rid.Fingerprint() {
		t.Fatalf("pairing fingerprint = %q, want %q", pairState.Fingerprint, rid.Fingerprint())
	}
	pending := srv.Status().Pending
	if len(pending) != 1 {
		t.Fatalf("receiver pending pairings = %d, want 1", len(pending))
	}
	if pending[0].Code != pairState.Code {
		t.Fatalf("codes differ: receiver %q sender %q", pending[0].Code, pairState.Code)
	}
	if err := ctrl.RespondPairing(true); err != nil {
		t.Fatalf("RespondPairing: %v", err)
	}
	if err := srv.ApprovePairing(pending[0].ID, true); err != nil {
		t.Fatalf("ApprovePairing: %v", err)
	}
	waitFor(t, 8*time.Second, "auto connection after pairing", func() bool {
		return ctrl.GetState().Connection.State == "connected"
	})

	st = ctrl.GetState()
	if st.Pairing.Active {
		t.Fatalf("pairing prompt still active after success: %+v", st.Pairing)
	}
	if len(st.Devices) != 1 || !st.Devices[0].Trusted || st.Devices[0].Key != rid.Fingerprint() {
		t.Fatalf("devices after pairing = %+v", st.Devices)
	}
	if !ctrl.store.IsTrusted(rid.Fingerprint()) {
		t.Fatal("receiver fingerprint was not persisted to sender trust store")
	}
	if st.Connection.DeviceName != "WinReceiver" || st.Connection.SessionID == "" {
		t.Fatalf("connection state = %+v", st.Connection)
	}
	recvStatus := srv.Status()
	if recvStatus.Session == nil || recvStatus.Session.PeerFingerprint != ctrl.fingerprint {
		t.Fatalf("receiver session = %+v", recvStatus.Session)
	}

	ctrl.mu.Lock()
	sess := ctrl.sess
	ctrl.mu.Unlock()
	if sess == nil {
		t.Fatal("controller has no active session")
	}
	if err := sess.SetActive(true); err != nil {
		t.Fatalf("SetActive(true): %v", err)
	}
	ev := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}
	if err := sess.SendInput(ev); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	waitFor(t, 3*time.Second, "input to reach receiver injector", func() bool {
		return len(inj.snapshot()) >= 1
	})
	got := inj.snapshot()[0]
	if got.seq != 1 || got.kind != protocol.KindKeyDown || got.code != uint16(protocol.KeyA) || got.text != "a" {
		t.Fatalf("injected event = %+v", got)
	}
	if err := sess.SetActive(false); err != nil {
		t.Fatalf("SetActive(false): %v", err)
	}

	if err := ctrl.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	st = ctrl.GetState()
	if st.Connection.State != "disconnected" {
		t.Fatalf("state after Disconnect = %q", st.Connection.State)
	}
	if err := ctrl.ConnectDevice(rid.Fingerprint()); err != nil {
		t.Fatalf("ConnectDevice after disconnect: %v", err)
	}
	waitFor(t, 8*time.Second, "reconnect to receiver", func() bool {
		return ctrl.GetState().Connection.State == "connected"
	})

	if err := ctrl.ForgetDevice(rid.Fingerprint()); err != nil {
		t.Fatalf("ForgetDevice: %v", err)
	}
	waitFor(t, 5*time.Second, "disconnect and removal after forget", func() bool {
		s := ctrl.GetState()
		return s.Connection.State == "disconnected" && len(s.Devices) == 0
	})
	if ctrl.store.IsTrusted(rid.Fingerprint()) {
		t.Fatal("forgotten device is still trusted")
	}
}
