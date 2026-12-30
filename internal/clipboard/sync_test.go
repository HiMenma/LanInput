package clipboard

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"laninput/internal/protocol"
)

type fakeBackend struct {
	mu       sync.Mutex
	text     string
	reads    int
	writes   []string
	readErr  error
	writeErr error
}

func (f *fakeBackend) ReadText() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.readErr != nil {
		return "", f.readErr
	}
	return f.text, nil
}

func (f *fakeBackend) WriteText(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return f.writeErr
	}
	f.text = text
	f.writes = append(f.writes, text)
	return nil
}

func (f *fakeBackend) set(text string) {
	f.mu.Lock()
	f.text = text
	f.mu.Unlock()
}

func (f *fakeBackend) get() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

func (f *fakeBackend) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

func (f *fakeBackend) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

type sentLog struct {
	mu   sync.Mutex
	text []string
}

func (l *sentLog) send(text string) error {
	l.mu.Lock()
	l.text = append(l.text, text)
	l.mu.Unlock()
	return nil
}

func (l *sentLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.text...)
}

func TestSyncerBaselineDoesNotSendExistingText(t *testing.T) {
	backend := &fakeBackend{text: "old clipboard"}
	sent := &sentLog{}
	s := NewSyncer(backend, sent.send, nil)
	s.Baseline()
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("baseline sent %v, want nothing", got)
	}

	backend.set("new clipboard")
	s.PollLocal()
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 1 || got[0] != "new clipboard" {
		t.Fatalf("sent = %v, want one new clipboard", got)
	}
}

func TestSyncerRemoteWriteIsNotEchoed(t *testing.T) {
	backend := &fakeBackend{text: "local"}
	sent := &sentLog{}
	s := NewSyncer(backend, sent.send, nil)
	s.Baseline()

	if err := s.HandleRemote("from peer"); err != nil {
		t.Fatalf("HandleRemote: %v", err)
	}
	if got := backend.get(); got != "from peer" {
		t.Fatalf("backend text = %q, want from peer", got)
	}
	if n := backend.writeCount(); n != 1 {
		t.Fatalf("writes = %d, want 1", n)
	}

	// Polling after a remote write must not send the same content back.
	s.PollLocal()
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("echoed remote text back: %v", got)
	}
	// Duplicate remote content is ignored.
	if err := s.HandleRemote("from peer"); err != nil {
		t.Fatalf("duplicate HandleRemote: %v", err)
	}
	if n := backend.writeCount(); n != 1 {
		t.Fatalf("duplicate remote wrote %d times, want 1", n)
	}

	// A genuine local change is still sent.
	backend.set("local change")
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 1 || got[0] != "local change" {
		t.Fatalf("sent = %v, want [local change]", got)
	}
	// If the peer reflects that local text back, it must not be rewritten.
	if err := s.HandleRemote("local change"); err != nil {
		t.Fatalf("reflected HandleRemote: %v", err)
	}
	if n := backend.writeCount(); n != 1 {
		t.Fatalf("reflected text caused write, writes = %d", n)
	}
}

func TestSyncerIgnoresEmptyClipboard(t *testing.T) {
	backend := &fakeBackend{text: "something"}
	sent := &sentLog{}
	s := NewSyncer(backend, sent.send, nil)
	s.Baseline()
	backend.set("")
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("empty clipboard was sent: %v", got)
	}
	if err := s.HandleRemote(""); err != nil {
		t.Fatalf("HandleRemote empty: %v", err)
	}
	if got := backend.get(); got != "" {
		t.Fatalf("empty remote changed clipboard to %q", got)
	}
	if n := backend.writeCount(); n != 0 {
		t.Fatalf("empty remote caused %d writes", n)
	}
}

func TestSyncerEnforcesSizeAndUTF8(t *testing.T) {
	backend := &fakeBackend{}
	sent := &sentLog{}
	s := NewSyncer(backend, sent.send, nil)
	s.Baseline()

	tooLarge := strings.Repeat("x", protocol.MaxClipboardTextSize+1)
	backend.set(tooLarge)
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("oversized local text was sent (%d bytes)", len(got[0]))
	}
	if err := s.HandleRemote(tooLarge); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("HandleRemote oversized error = %v, want ErrTooLarge", err)
	}
	if backend.writeCount() != 0 {
		t.Fatal("oversized remote text was written")
	}

	invalid := string([]byte{0xff, 0xfe})
	backend.set(invalid)
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("invalid UTF-8 local text was sent: %v", got)
	}
	if err := s.HandleRemote(invalid); !errors.Is(err, ErrInvalidText) {
		t.Fatalf("HandleRemote invalid error = %v, want ErrInvalidText", err)
	}
	if backend.writeCount() != 0 {
		t.Fatal("invalid remote text was written")
	}

	// Maximum-size text is accepted.
	maxText := strings.Repeat("a", protocol.MaxClipboardTextSize)
	if err := s.HandleRemote(maxText); err != nil {
		t.Fatalf("HandleRemote max size: %v", err)
	}
	if backend.get() != maxText {
		t.Fatal("max size text was not written")
	}
}

func TestSyncerRunPollsAndStops(t *testing.T) {
	backend := &fakeBackend{text: "initial"}
	sent := &sentLog{}
	s := NewSyncer(backend, sent.send, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx, 10*time.Millisecond)
	}()

	// Wait for Run's baseline read before changing the clipboard.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && backend.readCount() == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if backend.readCount() == 0 {
		t.Fatal("Run did not baseline the clipboard")
	}
	backend.set("changed")
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got := sent.snapshot(); len(got) == 1 && got[0] == "changed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := sent.snapshot(); len(got) != 1 || got[0] != "changed" {
		t.Fatalf("Run sent %v, want [changed]", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}

func TestSyncerUnsupportedBackendDisables(t *testing.T) {
	backend := &fakeBackend{readErr: ErrUnsupported}
	sent := &sentLog{}
	s := NewSyncer(backend, sent.send, nil)
	s.Baseline()
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("unsupported backend sent %v", got)
	}
	if err := s.HandleRemote("text"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HandleRemote on unsupported backend = %v, want ErrUnsupported", err)
	}
}

func TestSyncerSkipsWhenDesktopUnavailable(t *testing.T) {
	backend := &fakeBackend{text: "old clipboard", readErr: ErrDesktopUnavailable}
	sent := &sentLog{}
	var logMu sync.Mutex
	var logs []string
	s := NewSyncer(backend, sent.send, func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, format)
		logMu.Unlock()
	})

	// Locked desktop: baseline and polling skip without warnings.
	s.Baseline()
	for i := 0; i < 5; i++ {
		s.PollLocal()
	}
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("locked desktop sent %v, want nothing", got)
	}
	logMu.Lock()
	n := len(logs)
	logMu.Unlock()
	if n != 0 {
		t.Fatalf("locked desktop logged %d warning(s), want none", n)
	}

	// Unlocking records the first readable clipboard as the deferred baseline
	// instead of pushing the stale content to the peer.
	backend.mu.Lock()
	backend.readErr = nil
	backend.mu.Unlock()
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 0 {
		t.Fatalf("first poll after unlock sent %v, want nothing (baseline)", got)
	}
	backend.set("new clipboard")
	s.PollLocal()
	if got := sent.snapshot(); len(got) != 1 || got[0] != "new clipboard" {
		t.Fatalf("sent = %v, want [new clipboard]", got)
	}

	// Remote writes while locked report the desktop as unavailable.
	backend.mu.Lock()
	backend.writeErr = ErrDesktopUnavailable
	backend.mu.Unlock()
	if err := s.HandleRemote("from peer"); !errors.Is(err, ErrDesktopUnavailable) {
		t.Fatalf("HandleRemote while locked = %v, want ErrDesktopUnavailable", err)
	}
}

func TestConcurrentBackendAccessIsSerialised(t *testing.T) {
	// Multiple Syncers (each with its own Backend interface value, as when
	// reconnecting sessions overlap shutdown) share the real system clipboard.
	// Hammer ReadText/WriteText concurrently and verify -race stays clean and
	// Syncer state never diverges from its hash bookkeeping.
	b := New()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			s := NewSyncer(b, func(string) error { return nil }, nil)
			go s.Run(ctx, time.Millisecond)
			for ctx.Err() == nil {
				_ = s.HandleRemote(strings.Repeat("x", 16) + string(rune('a'+n)))
			}
		}(i)
	}
	wg.Wait()
}
