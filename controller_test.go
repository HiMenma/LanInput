//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"laninput/internal/capture"
	"laninput/internal/discovery"
	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
	"laninput/internal/sender"
	"laninput/internal/shortcuts"
	"laninput/internal/trust"
)

// memClipboard isolates controller tests from the macOS general pasteboard so
// tests never read the developer's clipboard or overwrite its contents.
type memClipboard struct {
	mu   sync.Mutex
	text string
}

func (m *memClipboard) ReadText() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.text, nil
}

func (m *memClipboard) WriteText(text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.text = text
	return nil
}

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
	ctrl.clipBackend = &memClipboard{text: "local initial"}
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

func newTestControllerForShortcuts(t *testing.T) *Controller {
	t.Helper()
	dir := t.TempDir()
	log, err := logging.New(filepath.Join(dir, "test.log"), nil)
	if err != nil {
		t.Fatalf("logging.New: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	c := &Controller{
		log:           log,
		dataDir:       dir,
		shortcutsPath: filepath.Join(dir, "shortcuts.json"),
	}
	c.applyShortcutsConfig(shortcuts.DefaultConfig())
	return c
}

func TestUpdateShortcutsPersistsAndRollsBack(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	var registered []string
	var unregistered []string
	blocked := map[string]bool{}
	c.registerHotkey = func(acc string, _ func()) error {
		if blocked[acc] {
			return errors.New("already in use")
		}
		registered = append(registered, acc)
		return nil
	}
	c.unregisterHotkey = func(acc string) {
		unregistered = append(unregistered, acc)
	}

	if err := c.UpdateShortcuts("ctrl+alt+space", "Ctrl+Alt+F9"); err != nil {
		t.Fatalf("UpdateShortcuts valid: %v", err)
	}
	cfg, err := shortcuts.LoadFile(c.shortcutsPath)
	if err != nil || cfg.Toggle != "Ctrl+Alt+Space" || cfg.Release != "Ctrl+Alt+F9" {
		t.Fatalf("persisted cfg = %+v err=%v", cfg, err)
	}

	// Format validation failures do not touch OS registrations or disk.
	if err := c.UpdateShortcuts("Space", "Ctrl+Alt+F9"); err == nil {
		t.Fatal("modifierless shortcut must be rejected")
	}
	// Conflict between toggle and release must be rejected.
	if err := c.UpdateShortcuts("Ctrl+Alt+P", "Ctrl+Alt+P"); err == nil {
		t.Fatal("toggle/release conflict must be rejected")
	}

	// Release registration failure must roll back to the previous pair.
	blocked["Ctrl+Alt+F10"] = true
	if err := c.UpdateShortcuts("Ctrl+Alt+P", "Ctrl+Alt+F10"); err == nil {
		t.Fatal("blocked release hotkey must return error")
	}
	got := c.GetShortcuts()
	if got.Toggle != "Ctrl+Alt+Space" || got.Release != "Ctrl+Alt+F9" {
		t.Fatalf("shortcuts after rollback = %+v", got)
	}

	// Empty release disables the release hotkey.
	if err := c.UpdateShortcuts("Ctrl+Alt+P", ""); err != nil {
		t.Fatalf("disable release shortcut: %v", err)
	}
	got = c.GetShortcuts()
	if got.Toggle != "Ctrl+Alt+P" || got.Release != "" {
		t.Fatalf("shortcuts after disabling release = %+v", got)
	}
	t.Logf("registered=%v unregistered=%v", registered, unregistered)
}

func TestShortcutToggleDedupesAcrossPaths(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	now := time.Unix(1000, 0)
	c.now = func() time.Time { return now }
	fired := make(chan string, 8)
	c.toggleAction = func() error { fired <- "toggle"; return nil }

	// One physical press seen by the global callback and the captured event
	// stream must toggle exactly once.
	if !c.triggerToggleShortcut(shortcutSourceGlobal) {
		t.Fatal("first trigger rejected")
	}
	if c.triggerToggleShortcut(shortcutSourceCapture) {
		t.Fatal("same press from the capture path must be debounced")
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("toggle action did not run")
	}

	// A late duplicate callback from the same press inside the debounce window
	// is dropped too.
	now = now.Add(hotkeyDebounce - time.Millisecond)
	if c.triggerToggleShortcut(shortcutSourceGlobal) {
		t.Fatal("late duplicate inside the debounce window must be dropped")
	}

	// A new press after the debounce window toggles again.
	now = now.Add(2 * time.Millisecond)
	if !c.triggerToggleShortcut(shortcutSourceGlobal) {
		t.Fatal("new press after debounce rejected")
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("second toggle action did not run")
	}
	select {
	case <-fired:
		t.Fatal("unexpected extra toggle action")
	default:
	}
}

func TestShortcutReleaseDedupesAcrossPaths(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	now := time.Unix(2000, 0)
	c.now = func() time.Time { return now }
	fired := make(chan string, 8)
	c.stopAction = func() { fired <- "stop" }

	// Release does nothing outside capture and must not arm the debounce.
	if c.triggerReleaseShortcut(shortcutSourceGlobal) {
		t.Fatal("release while idle must be rejected")
	}

	c.mu.Lock()
	c.capturing = true
	c.mu.Unlock()

	if !c.triggerReleaseShortcut(shortcutSourceCapture) {
		t.Fatal("release while capturing rejected")
	}
	if c.triggerReleaseShortcut(shortcutSourceGlobal) {
		t.Fatal("same release press from the global path must be debounced")
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("stop action did not run")
	}

	now = now.Add(hotkeyDebounce - time.Millisecond)
	if c.triggerReleaseShortcut(shortcutSourceGlobal) {
		t.Fatal("repeat release inside the debounce window must be dropped")
	}
	now = now.Add(2 * time.Millisecond)
	if !c.triggerReleaseShortcut(shortcutSourceGlobal) {
		t.Fatal("release after debounce rejected")
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("second stop action did not run")
	}
}

func TestCaptureChordEventIgnoresAutoRepeat(t *testing.T) {
	tog, err := shortcuts.Parse(shortcuts.DefaultToggle)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := shortcuts.Parse(shortcuts.DefaultRelease)
	if err != nil {
		t.Fatal(err)
	}
	var st captureChordState
	toggleDown := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeySpace), Mods: protocol.ModCtrl | protocol.ModAlt}
	if got := captureChordEvent(toggleDown, tog, rel, &st); got != captureChordToggle {
		t.Fatalf("first toggle key-down = %v, want toggle", got)
	}
	for i := 0; i < 3; i++ {
		if got := captureChordEvent(toggleDown, tog, rel, &st); got != captureChordSwallow {
			t.Fatalf("auto-repeat key-down #%d = %v, want swallow", i, got)
		}
	}
	toggleUp := protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeySpace), Mods: protocol.ModCtrl | protocol.ModAlt}
	if got := captureChordEvent(toggleUp, tog, rel, &st); got != captureChordSwallow {
		t.Fatalf("held toggle key-up = %v, want swallow", got)
	}
	// A stray key-up without a held chord passes through.
	if got := captureChordEvent(toggleUp, tog, rel, &st); got != captureChordNone {
		t.Fatalf("unheld toggle key-up = %v, want none", got)
	}
	if got := captureChordEvent(toggleDown, tog, rel, &st); got != captureChordToggle {
		t.Fatalf("toggle key-down after release = %v, want toggle", got)
	}

	releaseDown := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyEscape), Mods: protocol.ModCtrl | protocol.ModAlt}
	if got := captureChordEvent(releaseDown, tog, rel, &st); got != captureChordRelease {
		t.Fatalf("release key-down = %v, want release", got)
	}
	if got := captureChordEvent(releaseDown, tog, rel, &st); got != captureChordSwallow {
		t.Fatalf("release auto-repeat = %v, want swallow", got)
	}
	releaseUp := protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyEscape), Mods: protocol.ModCtrl | protocol.ModAlt}
	if got := captureChordEvent(releaseUp, tog, rel, &st); got != captureChordSwallow {
		t.Fatalf("held release key-up = %v, want swallow", got)
	}
	if got := captureChordEvent(releaseDown, tog, rel, &st); got != captureChordRelease {
		t.Fatalf("release key-down after key-up = %v, want release", got)
	}

	if got := captureChordEvent(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA)}, tog, rel, &st); got != captureChordNone {
		t.Fatalf("plain key = %v, want none", got)
	}
	// A disabled release chord (empty accelerator) never matches.
	var disabled shortcuts.Chord
	if got := captureChordEvent(releaseDown, tog, disabled, &st); got != captureChordNone {
		t.Fatalf("disabled release chord = %v, want none", got)
	}
}

// fakePumpSession records what inputPump forwards and signals each sent event
// so tests can synchronize on processing instead of sleeping.
type fakePumpSession struct {
	mu     sync.Mutex
	sent   []protocol.InputEvent
	active []bool
	notify chan protocol.InputEvent
}

func newFakePumpSession() *fakePumpSession {
	return &fakePumpSession{notify: make(chan protocol.InputEvent, 64)}
}

func (f *fakePumpSession) SetActive(on bool) error {
	f.mu.Lock()
	f.active = append(f.active, on)
	f.mu.Unlock()
	return nil
}

func (f *fakePumpSession) SendInput(ev protocol.InputEvent) error {
	f.mu.Lock()
	f.sent = append(f.sent, ev)
	f.mu.Unlock()
	f.notify <- ev
	return nil
}

func (f *fakePumpSession) snapshot() []protocol.InputEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]protocol.InputEvent, len(f.sent))
	copy(out, f.sent)
	return out
}

func (f *fakePumpSession) waitEvent(t *testing.T, kind protocol.EventKind, code protocol.Key) protocol.InputEvent {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-f.notify:
			if ev.Kind == kind && protocol.Key(ev.Code) == code {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event kind=%d code=%d; sent=%v", kind, code, f.snapshot())
		}
	}
}

func toggleDownEvent() capture.Event {
	return capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeySpace), Mods: protocol.ModCtrl | protocol.ModAlt}}
}

func toggleUpEvent() capture.Event {
	return capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeySpace), Mods: protocol.ModCtrl | protocol.ModAlt}}
}

func plainKeyDown(code protocol.Key) capture.Event {
	return capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(code)}}
}

func startInputPump(t *testing.T, c *Controller, sess pumpSession) (ch chan capture.Event, cancel context.CancelFunc, done chan struct{}) {
	t.Helper()
	ch = make(chan capture.Event, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() {
		defer close(done)
		c.inputPump(ctx, sess, ch, nil, nil, nil)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("inputPump did not exit")
		}
	})
	return ch, cancel, done
}

func waitToggle(t *testing.T, toggles <-chan struct{}, want int) {
	t.Helper()
	for i := 0; i < want; i++ {
		select {
		case <-toggles:
		case <-time.After(2 * time.Second):
			t.Fatalf("toggle #%d did not trigger", i+1)
		}
	}
}

func TestInputPumpDebouncedChordDoesNotStall(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	clock := time.Unix(3000, 0)
	c.now = func() time.Time { return clock }
	toggles := make(chan struct{}, 8)
	c.toggleAction = func() error { toggles <- struct{}{}; return nil }

	sess := newFakePumpSession()
	ch, cancel, done := startInputPump(t, c, sess)

	// Pre-arm the debounce: a toggle 100ms ago suppresses the next press.
	c.mu.Lock()
	c.lastToggleKey = clock.Add(-100 * time.Millisecond)
	c.mu.Unlock()

	ch <- toggleDownEvent()
	ch <- toggleUpEvent()
	ch <- capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftCtrl), Mods: protocol.ModCtrl}}
	ch <- plainKeyDown(protocol.KeyA)

	// The rejected chord key-down is swallowed; the plain key that follows is
	// forwarded normally, proving the pump did not enter an endless drain.
	sess.waitEvent(t, protocol.KindKeyDown, protocol.KeyA)
	select {
	case <-toggles:
		t.Fatal("debounced toggle must not trigger")
	case <-time.After(100 * time.Millisecond):
	}
	for _, ev := range sess.snapshot() {
		if ev.Kind == protocol.KindKeyDown && protocol.Key(ev.Code) == protocol.KeySpace {
			t.Fatalf("chord key-down must be swallowed, sent=%v", sess.snapshot())
		}
	}

	// Advancing past the debounce window allows the next press to trigger.
	clock = clock.Add(hotkeyDebounce + time.Millisecond)
	ch <- toggleDownEvent()
	waitToggle(t, toggles, 1)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("inputPump did not exit after cancel")
	}
}

func TestInputPumpDrainTimeoutResumesForwarding(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	clock := time.Unix(4000, 0)
	c.now = func() time.Time { return clock }
	c.drainTimeout = 30 * time.Millisecond
	// Accepted trigger whose action does not cancel the pump context (like
	// ToggleControl returning an error).
	c.toggleAction = func() error { return nil }

	sess := newFakePumpSession()
	ch, cancel, done := startInputPump(t, c, sess)

	ch <- toggleDownEvent()
	// Queued while the pump is draining after the accepted trigger.
	ch <- toggleUpEvent()
	ch <- plainKeyDown(protocol.KeyA)
	// Let the fallback drain timeout expire, then send another key: it must be
	// forwarded, proving the pump resumed instead of swallowing forever.
	time.Sleep(150 * time.Millisecond)
	ch <- plainKeyDown(protocol.KeyB)
	sess.waitEvent(t, protocol.KindKeyDown, protocol.KeyB)

	for _, ev := range sess.snapshot() {
		if ev.Kind == protocol.KindKeyDown && protocol.Key(ev.Code) == protocol.KeyA {
			t.Fatalf("key queued during drain must be discarded, sent=%v", sess.snapshot())
		}
		if ev.Kind == protocol.KindKeyDown && protocol.Key(ev.Code) == protocol.KeySpace {
			t.Fatalf("chord key-down must be swallowed, sent=%v", sess.snapshot())
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("inputPump did not exit after cancel")
	}
}

func TestInputPumpAcceptedToggleStopsOnContextCancel(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	clock := time.Unix(5000, 0)
	c.now = func() time.Time { return clock }
	toggles := make(chan struct{}, 4)
	sess := newFakePumpSession()
	ch := make(chan capture.Event, 16)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.toggleAction = func() error {
		toggles <- struct{}{}
		cancel() // simulates StopControl cancelling the pump context
		return nil
	}
	go func() {
		defer close(done)
		c.inputPump(ctx, sess, ch, nil, nil, nil)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("inputPump did not exit")
		}
	})

	ch <- toggleDownEvent()
	waitToggle(t, toggles, 1)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("inputPump did not exit after the accepted trigger cancelled its context")
	}
	if sent := sess.snapshot(); len(sent) != 0 {
		t.Fatalf("accepted chord press must not forward anything, sent=%v", sent)
	}
}

func TestInputPumpLatchIgnoresAutoRepeat(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	clock := time.Unix(6000, 0)
	c.now = func() time.Time { return clock }
	c.drainTimeout = 30 * time.Millisecond
	toggles := make(chan struct{}, 8)
	c.toggleAction = func() error { toggles <- struct{}{}; return nil }

	sess := newFakePumpSession()
	ch, cancel, done := startInputPump(t, c, sess)

	// First press triggers and drains briefly (the action does not stop the
	// pump). Wait for the drain window to end.
	ch <- toggleDownEvent()
	waitToggle(t, toggles, 1)
	time.Sleep(120 * time.Millisecond)

	// Auto-repeat key-downs of the held chord are swallowed even after the
	// debounce window, and never forwarded to the remote.
	clock = clock.Add(hotkeyDebounce + time.Millisecond)
	ch <- toggleDownEvent()
	ch <- plainKeyDown(protocol.KeyA)
	sess.waitEvent(t, protocol.KindKeyDown, protocol.KeyA)
	select {
	case <-toggles:
		t.Fatal("auto-repeat key-down must not trigger a second toggle")
	case <-time.After(100 * time.Millisecond):
	}
	for _, ev := range sess.snapshot() {
		if ev.Kind == protocol.KindKeyDown && protocol.Key(ev.Code) == protocol.KeySpace {
			t.Fatalf("auto-repeat chord key-down must be swallowed, sent=%v", sess.snapshot())
		}
	}

	// Releasing the chord clears the latch; a later press triggers again.
	ch <- toggleUpEvent()
	ch <- plainKeyDown(protocol.KeyB)
	sess.waitEvent(t, protocol.KindKeyDown, protocol.KeyB)
	clock = clock.Add(hotkeyDebounce + time.Millisecond)
	ch <- toggleDownEvent()
	waitToggle(t, toggles, 1)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("inputPump did not exit after cancel")
	}
}

func TestNextBackoffCaps(t *testing.T) {
	got := []time.Duration{initialBackoff}
	for i := 0; i < 6; i++ {
		got = append(got, nextBackoff(got[len(got)-1]))
	}
	want := []time.Duration{
		500 * time.Millisecond,
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		5 * time.Second,
		5 * time.Second,
		5 * time.Second,
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff[%d] = %v, want %v (full schedule %v)", i, got[i], want[i], got)
		}
	}
}

func TestFatalDialError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"untrusted", &sender.RejectedError{Reason: "untrusted device"}, true},
		{"busy", &sender.RejectedError{Reason: "busy: another control session is active"}, false},
		{"fingerprint mismatch", errors.New("tls handshake with 192.168.2.106:42051: secure: server fingerprint mismatch (got abc...)"), true},
		{"timeout", errors.New("dial 192.168.2.106:42051: i/o timeout"), false},
	}
	for _, tc := range cases {
		if got := fatalDialError(tc.err); got != tc.want {
			t.Errorf("%s: fatalDialError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestControllerReconnectBackoffAndRecovery(t *testing.T) {
	t.Setenv("LANINPUT_DATA_DIR", filepath.Join(t.TempDir(), "sender"))
	rid, err := identity.Generate("WinReconnect")
	if err != nil {
		t.Fatalf("receiver identity: %v", err)
	}
	rstore, err := trust.Load(filepath.Join(t.TempDir(), "peers.json"))
	if err != nil {
		t.Fatalf("receiver trust: %v", err)
	}
	inj := &testInjector{}
	recvLog := logging.NewMemory(nil)

	// Reserve a local port and release it so the first dial fails fast.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", port)

	ctrl, err := NewController()
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	ctrl.clipBackend = &memClipboard{text: "local initial"}
	ctrlCtx, ctrlCancel := context.WithCancel(context.Background())
	ctrl.ctx = ctrlCtx
	ctrl.cancel = ctrlCancel
	defer ctrl.shutdown()

	if err := rstore.Add(trust.Peer{Fingerprint: ctrl.fingerprint, Name: ctrl.deviceName, Role: protocol.RoleSender}); err != nil {
		t.Fatalf("receiver trust add: %v", err)
	}

	var logMu sync.Mutex
	var logLines []string
	ctrl.log.SetHook(func(line string) {
		logMu.Lock()
		logLines = append(logLines, line)
		logMu.Unlock()
		ctrl.onLogLine(line)
	})
	hasLog := func(sub string) bool {
		logMu.Lock()
		defer logMu.Unlock()
		for _, line := range logLines {
			if strings.Contains(line, sub) {
				return true
			}
		}
		return false
	}

	if err := ctrl.store.Add(trust.Peer{
		Fingerprint: rid.Fingerprint(),
		Name:        "WinReconnect",
		Role:        protocol.RoleReceiver,
		Endpoint:    endpoint,
	}); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	ctrl.rebuildDevicesLocked()
	ctrl.mu.Unlock()

	if err := ctrl.ConnectDevice(rid.Fingerprint()); err != nil {
		t.Fatalf("ConnectDevice: %v", err)
	}
	waitFor(t, 3*time.Second, "failed dial and backoff log", func() bool {
		return ctrl.GetState().Connection.State == "reconnecting" && hasLog("connect attempt 1") && hasLog("reconnecting to")
	})

	recvCtx, recvCancel := context.WithCancel(context.Background())
	defer recvCancel()
	srv := receiver.New(rid, rstore, inj, receiver.Config{Host: "127.0.0.1", Port: port}, recvLog)
	if err := srv.Start(recvCtx); err != nil {
		t.Fatalf("receiver start: %v", err)
	}
	defer srv.Close()
	waitFor(t, 8*time.Second, "controller connected after receiver starts", func() bool {
		return ctrl.GetState().Connection.State == "connected"
	})
	firstSession := ctrl.GetState().Connection.SessionID

	// Drop the session from the receiver side; the controller must reconnect
	// automatically once the receiver listens again.
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "controller notices dropped session", func() bool {
		return ctrl.GetState().Connection.State == "reconnecting" && hasLog("session with") && hasLog("ended")
	})
	srv2 := receiver.New(rid, rstore, inj, receiver.Config{Host: "127.0.0.1", Port: port}, recvLog)
	if err := srv2.Start(recvCtx); err != nil {
		t.Fatalf("receiver restart: %v", err)
	}
	defer srv2.Close()
	waitFor(t, 8*time.Second, "controller reconnected", func() bool {
		st := ctrl.GetState()
		return st.Connection.State == "connected" && st.Connection.SessionID != "" && st.Connection.SessionID != firstSession
	})
	if !hasLog("reconnecting to") {
		t.Fatal("missing reconnect backoff log")
	}
}

// TestControllerReceiverPauseRequiresConfirmation verifies the full
// pause -> resume flow on the sender side:
//  1. receiver pause notifies Mac and stops capture (ReceiverPaused + ResumeRequired);
//  2. StartControl is refused while the receiver is still paused;
//  3. after the receiver resumes, injection does NOT restart automatically
//     (ResumeRequired stays true until the user confirms);
//  4. repeated pause notifications stay idempotent and Disconnect resets the gate.
func TestControllerReceiverPauseRequiresConfirmation(t *testing.T) {
	t.Setenv("LANINPUT_DATA_DIR", filepath.Join(t.TempDir(), "sender"))
	rid, err := identity.Generate("WinPauseReceiver")
	if err != nil {
		t.Fatal(err)
	}
	rstore, err := trust.Load(filepath.Join(t.TempDir(), "peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	inj := &testInjector{}
	recvCtx, recvCancel := context.WithCancel(context.Background())
	defer recvCancel()
	srv := receiver.New(rid, rstore, inj, receiver.Config{
		Host:             "127.0.0.1",
		Port:             -1,
		AllowPairing:     true,
		HeartbeatTimeout: 5 * time.Second,
	}, logging.NewMemory(nil))
	if err := srv.Start(recvCtx); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	endpoint := srv.Addr()

	ctrl, err := NewController()
	if err != nil {
		t.Fatal(err)
	}
	ctrl.clipBackend = &memClipboard{text: "local initial"}
	ctrlCtx, ctrlCancel := context.WithCancel(context.Background())
	ctrl.ctx = ctrlCtx
	ctrl.cancel = ctrlCancel
	defer ctrl.shutdown()

	if err := ctrl.store.Add(trust.Peer{
		Fingerprint: rid.Fingerprint(),
		Name:        "WinPauseReceiver",
		Role:        protocol.RoleReceiver,
		Endpoint:    endpoint,
	}); err != nil {
		t.Fatal(err)
	}
	if err := rstore.Add(trust.Peer{Fingerprint: ctrl.fingerprint, Name: ctrl.deviceName, Role: protocol.RoleSender}); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	ctrl.rebuildDevicesLocked()
	ctrl.mu.Unlock()

	if err := ctrl.ConnectDevice(rid.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "controller connected", func() bool {
		return ctrl.GetState().Connection.State == "connected"
	})

	// Without a real CGEventTap (no TCC prompt in unit tests), simulate active
	// capture state; stopControlForPause clears it without touching a tap.
	ctrl.mu.Lock()
	ctrl.capturing = true
	ctrl.conn.State = "controlling"
	ctrl.mu.Unlock()

	srv.SetAcceptInput(false)
	waitFor(t, 5*time.Second, "Mac receives pause and stops control", func() bool {
		st := ctrl.GetState()
		return st.Connection.ReceiverPaused && st.Connection.ResumeRequired && st.Connection.State == "connected"
	})
	ctrl.mu.Lock()
	capturingAfterPause := ctrl.capturing
	ctrl.mu.Unlock()
	if capturingAfterPause {
		t.Fatal("capture still running after receiver pause")
	}
	if err := ctrl.StartControl(); err == nil || !strings.Contains(err.Error(), "接收端已暂停输入") {
		t.Fatalf("StartControl while receiver paused error = %v", err)
	}

	// Resume on Windows: Mac must NOT auto-resume control; it keeps the
	// confirmation gate armed until the user clicks 继续控制 / presses toggle.
	srv.SetAcceptInput(true)
	waitFor(t, 5*time.Second, "Mac learns receiver resumed", func() bool {
		return !ctrl.GetState().Connection.ReceiverPaused
	})
	if st := ctrl.GetState(); !st.Connection.ResumeRequired || st.Connection.State != "connected" {
		t.Fatalf("state after receiver resume = %+v, want connected with resumeRequired=true", st.Connection)
	}
	time.Sleep(120 * time.Millisecond)
	if st := ctrl.GetState(); st.Connection.State != "connected" || !st.Connection.ResumeRequired {
		t.Fatalf("control restarted without user confirmation: %+v", st.Connection)
	}
	if st := srv.Status(); st.Session == nil || st.Session.ControlActive {
		t.Fatalf("receiver control active without confirmation: %+v", st.Session)
	}

	// Repeated pause notification is idempotent and never clears the gate.
	sess := ctrl.sess
	ctrl.onReceiverPause(sess, true)
	ctrl.onReceiverPause(sess, true)
	if st := ctrl.GetState(); !st.Connection.ReceiverPaused || !st.Connection.ResumeRequired {
		t.Fatalf("repeated pause state = %+v", st.Connection)
	}
	ctrl.onReceiverPause(sess, false)

	// Disconnect clears the confirmation gate for a fresh session.
	if err := ctrl.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if st := ctrl.GetState(); st.Connection.ReceiverPaused || st.Connection.ResumeRequired {
		t.Fatalf("disconnect should reset pause flags: %+v", st.Connection)
	}
}

func TestInputPumpDrainTimeoutResetsRemoteHeldModifiers(t *testing.T) {
	c := newTestControllerForShortcuts(t)
	clock := time.Unix(7000, 0)
	c.now = func() time.Time { return clock }
	c.drainTimeout = 30 * time.Millisecond
	// Accepted trigger whose action never stops capture (simulating a failed
	// ToggleControl/StopControl or an action that leaves capture running).
	c.toggleAction = func() error { return nil }

	sess := newFakePumpSession()
	ch, cancel, done := startInputPump(t, c, sess)

	// User holds Ctrl and Alt (both forwarded to Windows), then presses Space.
	ch <- capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftCtrl), Mods: protocol.ModCtrl}}
	ch <- capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftAlt), Mods: protocol.ModCtrl | protocol.ModAlt}}
	sess.waitEvent(t, protocol.KindKeyDown, protocol.KeyLeftAlt)

	ch <- toggleDownEvent()
	// Modifier key-ups and the Space key-up arrive inside the drain window and
	// are discarded there, while the latch is released from the Space key-up.
	ch <- capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftCtrl), Mods: protocol.ModAlt}}
	ch <- capture.Event{Input: protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftAlt)}}
	ch <- toggleUpEvent()

	// After the drain timeout expires, inputPump must reset remote held keys
	// via SetActive(false) + SetActive(true) before forwarding new events.
	sess.mu.Lock()
	deadline := time.Now().Add(2 * time.Second)
	found := false
	for {
		for i := 0; i+1 < len(sess.active); i++ {
			if !sess.active[i] && sess.active[i+1] {
				found = true
			}
		}
		if found || time.Now().After(deadline) {
			break
		}
		sess.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		sess.mu.Lock()
	}
	sess.mu.Unlock()
	if !found {
		t.Fatalf("drain timeout did not reset receiver held modifiers via SetActive(false)->SetActive(true); active=%v", sess.active)
	}

	// A subsequent press+release of plain keys forwards cleanly after reset.
	clock = clock.Add(hotkeyDebounce + time.Millisecond)
	ch <- plainKeyDown(protocol.KeyB)
	sess.waitEvent(t, protocol.KindKeyDown, protocol.KeyB)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("inputPump did not exit after cancel")
	}
}
