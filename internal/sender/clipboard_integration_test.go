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

type fakeClipboard struct {
	mu     sync.Mutex
	text   string
	writes []string
}

func (f *fakeClipboard) ReadText() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, nil
}

func (f *fakeClipboard) WriteText(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.text = text
	f.writes = append(f.writes, text)
	return nil
}

func (f *fakeClipboard) set(text string) {
	f.mu.Lock()
	f.text = text
	f.mu.Unlock()
}

func (f *fakeClipboard) get() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

func (f *fakeClipboard) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

func newClipboardServer(t *testing.T, clip receiver.Clipboard) (*receiver.Server, *identity.Identity, *trust.Store) {
	t.Helper()
	dir := t.TempDir()
	serverID, err := identity.LoadOrCreate(filepath.Join(dir, "receiver-identity.json"), "Clipboard Windows")
	if err != nil {
		t.Fatal(err)
	}
	serverTrust, err := trust.Load(filepath.Join(dir, "receiver-peers.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := receiver.New(serverID, serverTrust, nil, receiver.Config{
		Host:                  "127.0.0.1",
		Port:                  -1,
		Clipboard:             clip,
		ClipboardPollInterval: 15 * time.Millisecond,
	}, logging.NewMemory(nil))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, serverID, serverTrust
}

func TestClipboardSyncBothDirections(t *testing.T) {
	clip := &fakeClipboard{text: "initial windows clipboard"}
	srv, serverID, serverTrust := newClipboardServer(t, clip)
	senderID, err := identity.Generate("Clipboard Mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := serverTrust.Add(trust.Peer{Fingerprint: senderID.Fingerprint(), Name: "Clipboard Mac", Role: protocol.RoleSender}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: srv.Addr(), Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	received := make(chan string, 8)
	sess.SetClipboardHandler(func(text string) {
		received <- text
	})

	// Let the receiver baseline the existing clipboard; it must not push the
	// stale initial content to the sender.
	time.Sleep(80 * time.Millisecond)
	select {
	case got := <-received:
		t.Fatalf("receiver pushed initial clipboard on connect: %q", got)
	default:
	}
	if clip.writeCount() != 0 {
		t.Fatalf("initial clipboard was overwritten (%d writes)", clip.writeCount())
	}

	// macOS -> Windows.
	if err := sess.SendClipboard("hello from mac"); err != nil {
		t.Fatalf("SendClipboard: %v", err)
	}
	waitFor(t, "receiver clipboard update", 2*time.Second, func() bool {
		return clip.get() == "hello from mac"
	})
	time.Sleep(80 * time.Millisecond)
	if n := clip.writeCount(); n != 1 {
		t.Fatalf("receiver clipboard writes = %d, want 1", n)
	}
	select {
	case got := <-received:
		t.Fatalf("sender echoed its own clipboard text back: %q", got)
	default:
	}

	// Windows -> macOS.
	clip.set("hello from windows")
	select {
	case got := <-received:
		if got != "hello from windows" {
			t.Fatalf("sender received %q, want hello from windows", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Windows clipboard to reach sender")
	}
	time.Sleep(80 * time.Millisecond)
	if n := clip.writeCount(); n != 1 {
		t.Fatalf("Windows clipboard was echoed back (%d writes)", n)
	}
	select {
	case got := <-received:
		t.Fatalf("duplicate clipboard update delivered: %q", got)
	default:
	}

	// A second local change on macOS still flows through.
	if err := sess.SendClipboard("second from mac"); err != nil {
		t.Fatalf("second SendClipboard: %v", err)
	}
	waitFor(t, "second receiver clipboard update", 2*time.Second, func() bool {
		return clip.get() == "second from mac"
	})

	// Oversized text is rejected before it reaches the wire.
	tooLarge := strings.Repeat("x", protocol.MaxClipboardTextSize+1)
	if err := sess.SendClipboard(tooLarge); !errors.Is(err, protocol.ErrClipboardTooLarge) {
		t.Fatalf("oversized SendClipboard error = %v, want ErrClipboardTooLarge", err)
	}
	if clip.get() != "second from mac" {
		t.Fatalf("oversized clipboard changed receiver clipboard to %d bytes", len(clip.get()))
	}
}

func TestClipboardDisabledWhenReceiverHasNoBackend(t *testing.T) {
	srv, serverID, serverTrust := newClipboardServer(t, nil)
	senderID, err := identity.Generate("No Clipboard Mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := serverTrust.Add(trust.Peer{Fingerprint: senderID.Fingerprint(), Name: "No Clipboard Mac"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := sender.Dial(ctx, senderID, sender.Target{Endpoint: srv.Addr(), Fingerprint: serverID.Fingerprint()}, logging.NewMemory(nil))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()
	// Clipboard frames are accepted and ignored when no backend is configured;
	// the session stays healthy.
	if err := sess.SendClipboard("ignored"); err != nil {
		t.Fatalf("SendClipboard: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	select {
	case <-sess.Done():
		t.Fatalf("session ended after clipboard frame: %v", sess.Err())
	default:
	}
}
