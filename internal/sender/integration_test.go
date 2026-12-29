package sender_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
	"laninput/internal/sender"
	"laninput/internal/trust"
)

type recInjector struct {
	mu           sync.Mutex
	active       bool
	activeLog    []bool
	events       []protocol.InputEvent
	releases     int
	injectCall   int
	failActivate bool
}

func (r *recInjector) SetActive(active bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if active && r.failActivate {
		return errors.New("no session agent connected")
	}
	r.active = active
	r.activeLog = append(r.activeLog, active)
	return nil
}

func (r *recInjector) setFailActivate(fail bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failActivate = fail
}

func (r *recInjector) Inject(ev protocol.InputEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.injectCall++
	if !r.active {
		return errors.New("inject called while inactive")
	}
	r.events = append(r.events, ev)
	return nil
}

func (r *recInjector) ReleaseAll() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releases++
	r.active = false
	return nil
}

func (r *recInjector) snapshot() (events []protocol.InputEvent, active bool, releases, injectCalls int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]protocol.InputEvent(nil), r.events...), r.active, r.releases, r.injectCall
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

func newTestServer(t *testing.T, allowPairing bool) (*receiver.Server, *trust.Store, *recInjector, *identity.Identity, string) {
	t.Helper()
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver-identity.json"), "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	serverTrust, err := trust.Load(filepath.Join(dir, "receiver-peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recInjector{}
	srv := receiver.New(serverID, serverTrust, rec, receiver.Config{
		Host:         "127.0.0.1",
		Port:         -1,
		AllowPairing: allowPairing,
	}, logging.NewMemory(nil))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, serverTrust, rec, serverID, srv.Addr()
}

type pairOutcome struct {
	peer trust.Peer
	err  error
}

// runPair starts sender.Pair in a goroutine and returns the sender-side code
// channel, a channel to deliver the sender's decision, and the result channel.
func runPair(t *testing.T, sid *identity.Identity, endpoint string) (codeCh chan string, decideCh chan bool, resultCh chan pairOutcome, cancel context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	codeCh = make(chan string, 1)
	decideCh = make(chan bool, 1)
	resultCh = make(chan pairOutcome, 1)
	go func() {
		peer, err := sender.Pair(ctx, sid, endpoint, sender.PairCallbacks{
			OnChallenge: func(ctx context.Context, code string, peer protocol.DeviceInfo) (bool, error) {
				codeCh <- code
				select {
				case ok := <-decideCh:
					return ok, nil
				case <-ctx.Done():
					return false, ctx.Err()
				}
			},
		}, logging.NewMemory(nil))
		resultCh <- pairOutcome{peer: peer, err: err}
	}()
	return codeCh, decideCh, resultCh, cancel
}

func TestPairTrustAndInputSession(t *testing.T) {
	srv, serverTrust, rec, serverID, endpoint := newTestServer(t, true)
	dir := t.TempDir()
	senderID, _ := identity.LoadOrCreate(filepath.Join(dir, "sender-identity.json"), "Test Mac")
	senderTrust, _ := trust.Load(filepath.Join(dir, "sender-peers.json"))

	// --- Pairing: both sides must see the same 6-digit code and approve. ---
	codeCh, decideCh, resultCh, cancel := runPair(t, senderID, endpoint)
	defer cancel()
	var senderCode string
	select {
	case senderCode = <-codeCh:
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not receive pairing challenge")
	}
	var pending receiver.PairingRequest
	waitFor(t, "receiver pending pairing", 3*time.Second, func() bool {
		st := srv.Status()
		if len(st.Pending) == 1 {
			pending = st.Pending[0]
			return true
		}
		return false
	})
	if pending.Code != senderCode || len(senderCode) != 6 {
		t.Fatalf("code mismatch: sender %q receiver %q", senderCode, pending.Code)
	}
	if pending.PeerFingerprint != senderID.Fingerprint() || pending.PeerName != "Test Mac" {
		t.Fatalf("pending = %+v", pending)
	}
	if err := srv.ApprovePairing(pending.ID, true); err != nil {
		t.Fatalf("ApprovePairing: %v", err)
	}
	decideCh <- true
	var out pairOutcome
	select {
	case out = <-resultCh:
	case <-time.After(5 * time.Second):
		t.Fatal("pairing did not complete")
	}
	if out.err != nil {
		t.Fatalf("Pair: %v", out.err)
	}
	if out.peer.Fingerprint != serverID.Fingerprint() || out.peer.Endpoint != endpoint || out.peer.Name != "Test Windows" {
		t.Fatalf("paired peer = %+v", out.peer)
	}
	if err := senderTrust.Add(out.peer); err != nil {
		t.Fatal(err)
	}
	if !serverTrust.IsTrusted(senderID.Fingerprint()) || !senderTrust.IsTrusted(serverID.Fingerprint()) {
		t.Fatal("trust stores were not updated on both sides")
	}
	waitFor(t, "pending cleared", time.Second, func() bool { return len(srv.Status().Pending) == 0 })

	// --- Session establishment with pinned certificate. ---
	ctx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: endpoint, Fingerprint: out.peer.Fingerprint}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()
	waitFor(t, "active receiver session", 2*time.Second, func() bool {
		st := srv.Status()
		return st.Session != nil && st.Session.SessionID == sess.SessionID()
	})

	// Events sent before Control{active:true} must be ignored.
	if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if events, _, _, _ := rec.snapshot(); len(events) != 0 {
		t.Fatalf("inactive session injected %d events", len(events))
	}

	if err := sess.SetActive(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "receiver control active", 2*time.Second, func() bool {
		st := srv.Status()
		return st.Session != nil && st.Session.ControlActive
	})

	// A second session from the same trusted identity is rejected as busy.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	_, busyErr := sender.Dial(ctx2, senderID, sender.Target{Endpoint: endpoint, Fingerprint: out.peer.Fingerprint}, logging.NewMemory(nil))
	cancel2()
	var rej *sender.RejectedError
	if !errors.As(busyErr, &rej) || !strings.Contains(rej.Reason, "busy") {
		t.Fatalf("second session error = %v, want busy rejection", busyErr)
	}

	// Ordered input delivery.
	want := []protocol.InputEvent{
		{Kind: protocol.KindMouseMove, X: 5.5, Y: -2.25},
		{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Mods: protocol.ModShift, Text: "A"},
		{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyA), Mods: protocol.ModShift, Text: "A"},
		{Kind: protocol.KindMouseDown, Code: protocol.ButtonLeft},
		{Kind: protocol.KindMouseUp, Code: protocol.ButtonLeft},
		{Kind: protocol.KindScroll, Flags: protocol.FlagPreciseScroll, X: 0.25, Y: -1.5},
	}
	for _, ev := range want {
		if err := sess.SendInput(ev); err != nil {
			t.Fatalf("SendInput: %v", err)
		}
	}
	waitFor(t, "six injected events", 2*time.Second, func() bool {
		events, _, _, _ := rec.snapshot()
		return len(events) == len(want)
	})
	events, _, _, _ := rec.snapshot()
	for i := range want {
		// Seq 1 was consumed by the ignored pre-activation event.
		if events[i].Seq != uint64(i+2) {
			t.Fatalf("event %d seq = %d, want %d", i, events[i].Seq, i+2)
		}
		if events[i].Kind != want[i].Kind || events[i].Code != want[i].Code || events[i].X != want[i].X || events[i].Y != want[i].Y || events[i].Text != want[i].Text || events[i].Flags != want[i].Flags || events[i].Mods != want[i].Mods {
			t.Fatalf("event %d = %+v, want %+v", i, events[i], want[i])
		}
	}
	st := srv.Status()
	if st.Session == nil || st.Session.EventsInjected != uint64(len(want)) || st.EventsInjected != uint64(len(want)) {
		t.Fatalf("status counters = %+v", st.Session)
	}

	// Local pause kills input immediately and releases held keys. After resume,
	// the sender must re-activate control.
	var pauseEvents []bool
	var pauseMu sync.Mutex
	pauseCh := make(chan bool, 8)
	sess.SetPauseHandler(func(paused bool) {
		pauseMu.Lock()
		pauseEvents = append(pauseEvents, paused)
		pauseMu.Unlock()
		pauseCh <- paused
	})
	if sess.Paused() {
		t.Fatal("initial sess.Paused() = true, want false")
	}
	srv.SetAcceptInput(false)
	select {
	case paused := <-pauseCh:
		if !paused || !sess.Paused() {
			t.Fatalf("pause notification = %v, sess.Paused() = %v", paused, sess.Paused())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sender did not receive pause notification")
	}
	if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyB), Text: "b"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if evs, active, releases, _ := rec.snapshot(); len(evs) != len(want) || active || releases == 0 {
		t.Fatalf("pause: events=%d active=%v releases=%d", len(evs), active, releases)
	}
	if st := srv.Status(); st.AcceptInput || st.Session == nil || st.Session.ControlActive {
		t.Fatalf("pause status = %+v", st)
	}
	// Even if the sender asks to activate while paused, the receiver ignores it.
	if err := sess.SetActive(true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if st := srv.Status(); st.Session == nil || st.Session.ControlActive {
		t.Fatalf("control became active while paused: %+v", st.Session)
	}
	srv.SetAcceptInput(true)
	select {
	case paused := <-pauseCh:
		if paused || sess.Paused() {
			t.Fatalf("resume notification = %v, sess.Paused() = %v", paused, sess.Paused())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sender did not receive resume notification")
	}
	pauseMu.Lock()
	if len(pauseEvents) < 2 || pauseEvents[len(pauseEvents)-2] != true || pauseEvents[len(pauseEvents)-1] != false {
		t.Fatalf("pause event sequence = %v", pauseEvents)
	}
	pauseMu.Unlock()
	if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyB), Text: "b"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if evs, _, _, _ := rec.snapshot(); len(evs) != len(want) {
		t.Fatalf("event injected after resume without new Control: %d", len(evs))
	}
	if err := sess.SetActive(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "control active again", 2*time.Second, func() bool {
		st := srv.Status()
		return st.Session != nil && st.Session.ControlActive
	})
	if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyB), Text: "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "post-resume event", 2*time.Second, func() bool {
		evs, _, _, _ := rec.snapshot()
		return len(evs) == len(want)+1
	})

	// Heartbeat: the sender's Ping must be answered and produce a latency sample.
	waitFor(t, "heartbeat latency sample", 4*time.Second, func() bool { return sess.Latency() > 0 })
	if sess.Latency() > 2*time.Second {
		t.Fatalf("unexpected latency %v", sess.Latency())
	}

	// Untrusted identity is rejected before any input can flow.
	stranger, _ := identity.Generate("Stranger")
	ctx3, cancel3 := context.WithTimeout(context.Background(), 5*time.Second)
	_, strangerErr := sender.Dial(ctx3, stranger, sender.Target{Endpoint: endpoint, Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	cancel3()
	if !errors.As(strangerErr, &rej) || !strings.Contains(rej.Reason, "untrusted") {
		t.Fatalf("untrusted dial error = %v", strangerErr)
	}

	// Closing the sender releases all keys on the receiver and frees the slot.
	_ = sess.Close()
	waitFor(t, "session cleanup and release", 2*time.Second, func() bool {
		_, active, releases, _ := rec.snapshot()
		return srv.Status().Session == nil && !active && releases >= 2
	})
}

// TestInitialPauseStateReportedToNewSession verifies a session established
// while the receiver is already paused immediately learns about the pause.
func TestInitialPauseStateReportedToNewSession(t *testing.T) {
	srv, serverTrust, _, serverID, endpoint := newTestServer(t, false)
	senderID, err := identity.Generate("Paused At Start Mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := serverTrust.Add(trust.Peer{Fingerprint: senderID.Fingerprint(), Name: "Paused At Start Mac", Role: protocol.RoleSender}); err != nil {
		t.Fatal(err)
	}
	srv.SetAcceptInput(false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: endpoint, Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	notifyCh := make(chan bool, 1)
	sess.SetPauseHandler(func(paused bool) {
		select {
		case notifyCh <- paused:
		default:
		}
	})
	// The initial FramePauseState was sent right after SessionAccept; it is
	// either still in flight (handler fires) or already applied (Paused()==true).
	waitFor(t, "initial paused state", 2*time.Second, func() bool {
		if sess.Paused() {
			select {
			case v := <-notifyCh:
				return v
			default:
				return true
			}
		}
		select {
		case v := <-notifyCh:
			return v
		default:
			return false
		}
	})
	if !sess.Paused() {
		t.Fatal("sess.Paused() should be true after initial pause frame")
	}
}

func TestPairingRejections(t *testing.T) {
	srv, serverTrust, _, _, endpoint := newTestServer(t, true)
	senderID, _ := identity.Generate("Rejected Mac")

	// Sender declines.
	_, decideCh, resultCh, cancel := runPair(t, senderID, endpoint)
	<-time.After(100 * time.Millisecond)
	decideCh <- false
	select {
	case out := <-resultCh:
		if !errors.Is(out.err, sender.ErrPairingRejected) {
			t.Fatalf("sender decline error = %v", out.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pairing did not end after sender decline")
	}
	cancel()
	waitFor(t, "pending cleared after decline", 2*time.Second, func() bool { return len(srv.Status().Pending) == 0 })
	if serverTrust.IsTrusted(senderID.Fingerprint()) {
		t.Fatal("declined sender became trusted")
	}

	// Receiver declines.
	codeCh, decideCh2, resultCh2, cancel2 := runPair(t, senderID, endpoint)
	<-codeCh
	var pending receiver.PairingRequest
	waitFor(t, "pending for receiver decline", 2*time.Second, func() bool {
		st := srv.Status()
		if len(st.Pending) == 1 {
			pending = st.Pending[0]
			return true
		}
		return false
	})
	if err := srv.ApprovePairing(pending.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := srv.ApprovePairing(pending.ID, false); err == nil {
		t.Fatal("double decision should fail")
	}
	decideCh2 <- true
	select {
	case out := <-resultCh2:
		if out.err == nil || !strings.Contains(out.err.Error(), "rejected on receiver") {
			t.Fatalf("receiver decline error = %v", out.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pairing did not end after receiver decline")
	}
	cancel2()
	if serverTrust.IsTrusted(senderID.Fingerprint()) {
		t.Fatal("sender became trusted after receiver decline")
	}

	// Pairing disabled.
	srv.SetAllowPairing(false)
	_, _, resultCh3, cancel3 := runPair(t, senderID, endpoint)
	select {
	case out := <-resultCh3:
		if out.err == nil || !strings.Contains(out.err.Error(), "pairing disabled") {
			t.Fatalf("disabled pairing error = %v", out.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pairing disabled did not return")
	}
	cancel3()
}

// TestSessionHeartbeatUsesConfiguredInterval verifies that receiver.Config's
// HeartbeatMS reaches the sender through SessionAccept and paces the heartbeat.
func TestSessionHeartbeatUsesConfiguredInterval(t *testing.T) {
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver-identity.json"), "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	serverTrust, err := trust.Load(filepath.Join(dir, "receiver-peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := receiver.New(serverID, serverTrust, nil, receiver.Config{
		Host:        "127.0.0.1",
		Port:        -1,
		HeartbeatMS: 500,
	}, logging.NewMemory(nil))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	senderID, err := identity.Generate("Fast Heartbeat Mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := serverTrust.Add(trust.Peer{Fingerprint: senderID.Fingerprint(), Name: "Fast Heartbeat Mac"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: srv.Addr(), Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	waitFor(t, "heartbeat latency sample", 1500*time.Millisecond, func() bool { return sess.Latency() > 0 })
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Fatalf("heartbeat arrived after %v, faster than the configured 500ms interval", elapsed)
	}
}

// TestPairingTimeoutRejects verifies that a pairing request that the receiver
// never approves ends with a clear timeout result, writes no trust entry and
// clears the pending list.
func TestPairingTimeoutRejects(t *testing.T) {
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver-identity.json"), "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	serverTrust, err := trust.Load(filepath.Join(dir, "receiver-peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := receiver.New(serverID, serverTrust, nil, receiver.Config{
		Host:         "127.0.0.1",
		Port:         -1,
		AllowPairing: true,
		PairTimeout:  250 * time.Millisecond,
	}, logging.NewMemory(nil))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	senderID, err := identity.Generate("Timeout Mac")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err = sender.Pair(ctx, senderID, srv.Addr(), sender.PairCallbacks{
		OnChallenge: func(ctx context.Context, code string, peer protocol.DeviceInfo) (bool, error) {
			// The sender approves; the receiver never answers.
			return true, nil
		},
	}, logging.NewMemory(nil))
	if err == nil || !strings.Contains(err.Error(), "pairing timed out") {
		t.Fatalf("Pair error = %v, want pairing timed out", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("pairing timeout took %v, want about 250ms", elapsed)
	}
	if serverTrust.IsTrusted(senderID.Fingerprint()) {
		t.Fatal("timed-out pairing wrote a trust entry")
	}
	waitFor(t, "pending cleared after timeout", time.Second, func() bool {
		return len(srv.Status().Pending) == 0
	})
}

// TestControlActivationFailureKeepsStatusHonest verifies that when the
// injector cannot be activated (for example the Windows service helper is not
// connected), the receiver does not report control as active and does not
// inject events until a later Control{active:true} succeeds.
func TestControlActivationFailureKeepsStatusHonest(t *testing.T) {
	srv, serverTrust, rec, serverID, endpoint := newTestServer(t, false)
	senderID, err := identity.Generate("No Agent Mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := serverTrust.Add(trust.Peer{Fingerprint: senderID.Fingerprint(), Name: "No Agent Mac", Role: protocol.RoleSender}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: endpoint, Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	rec.setFailActivate(true)
	if err := sess.SetActive(true); err != nil {
		t.Fatal(err)
	}
	if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if st := srv.Status(); st.Session == nil || st.Session.ControlActive {
		t.Fatalf("status after failed activation = %+v, want ControlActive=false", st.Session)
	}
	if _, _, _, calls := rec.snapshot(); calls != 0 {
		t.Fatalf("injector received %d calls while activation failed", calls)
	}

	// Once the helper is available, a new Control{active:true} succeeds.
	rec.setFailActivate(false)
	if err := sess.SetActive(true); err != nil {
		t.Fatal(err)
	}
	if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyB), Text: "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "injection after successful activation", 2*time.Second, func() bool {
		events, _, _, calls := rec.snapshot()
		st := srv.Status()
		return calls >= 1 && len(events) >= 1 && st.Session != nil && st.Session.ControlActive
	})
}

func TestDisplayTopologyExchange(t *testing.T) {
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver-identity.json"), "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	serverTrust, err := trust.Load(filepath.Join(dir, "receiver-peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	remoteTopo := protocol.DisplayTopology{Displays: []protocol.Display{
		{ID: "w1", X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true},
		{ID: "w2", X: 1920, Y: 0, Width: 1920, Height: 1080},
	}}
	srv := receiver.New(serverID, serverTrust, &recInjector{}, receiver.Config{
		Host:     "127.0.0.1",
		Port:     -1,
		Topology: func() protocol.DisplayTopology { return remoteTopo },
	}, logging.NewMemory(nil))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	senderID, err := identity.Generate("Test Mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := serverTrust.Add(trust.Peer{
		Fingerprint: senderID.Fingerprint(),
		DeviceID:    senderID.DeviceID,
		Name:        "Test Mac",
		Role:        protocol.RoleSender,
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: srv.Addr(), Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	// The receiver reports its layout right after SessionAccept.
	waitFor(t, "receiver display topology", 2*time.Second, func() bool {
		return len(sess.Topology().Displays) == 2
	})
	got := sess.Topology()
	if got.Displays[0] != remoteTopo.Displays[0] || got.Displays[1] != remoteTopo.Displays[1] {
		t.Fatalf("topology = %+v, want %+v", got, remoteTopo)
	}

	// The sender reports its layout and the receiver records it on the session.
	localTopo := protocol.DisplayTopology{Displays: []protocol.Display{
		{ID: "m1", X: 0, Y: 0, Width: 1440, Height: 900, Scale: 2, Primary: true},
	}}
	if err := sess.SendTopology(localTopo); err != nil {
		t.Fatalf("SendTopology: %v", err)
	}
	waitFor(t, "receiver sees sender displays", 2*time.Second, func() bool {
		st := srv.Status()
		return st.Session != nil && st.Session.PeerDisplays == 1
	})

	// Invalid topologies are rejected before hitting the wire.
	if err := sess.SendTopology(protocol.DisplayTopology{Displays: []protocol.Display{{Width: 0, Height: 10}}}); err == nil {
		t.Fatal("invalid topology should fail validation")
	}
}
