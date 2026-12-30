// Package clipboard provides plain-text clipboard access and echo-free
// synchronisation between the macOS sender and the Windows receiver.
package clipboard

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"laninput/internal/protocol"
)

var (
	// ErrUnsupported is returned on platforms without a clipboard backend.
	ErrUnsupported = errors.New("clipboard: not supported on this platform")
	// ErrDesktopUnavailable is returned when the interactive desktop cannot be
	// reached, for example while the session is locked on the Winlogon secure
	// desktop. The clipboard belongs to the thread's desktop, so polling skips
	// quietly and resumes once the interactive desktop is active again.
	ErrDesktopUnavailable = errors.New("clipboard: interactive desktop unavailable")
	// ErrTooLarge is returned when clipboard text exceeds protocol.MaxClipboardTextSize.
	ErrTooLarge = protocol.ErrClipboardTooLarge
	// ErrInvalidText is returned when clipboard text is not valid UTF-8.
	ErrInvalidText = protocol.ErrClipboardInvalid
)

// Backend reads and writes the local system clipboard as UTF-8 text.
// Implementations must be safe for concurrent use.
type Backend interface {
	ReadText() (string, error)
	WriteText(text string) error
}

// DefaultPollInterval is how often the local clipboard is checked for changes.
const DefaultPollInterval = 400 * time.Millisecond

// Syncer exchanges clipboard text with a peer and suppresses echoes using a
// SHA-256 hash of the content. Text written from the remote side updates the
// hash before the local clipboard is polled again, so it is never sent back.
type Syncer struct {
	backend Backend
	send    func(text string) error
	logf    func(format string, args ...any)

	mu       sync.Mutex
	lastHash [32]byte
	hasHash  bool
	disabled bool
	// needsBaseline defers Baseline until the interactive desktop becomes
	// available, so the clipboard content that existed while locked is not
	// pushed to the peer on unlock.
	needsBaseline bool

	logMu   sync.Mutex
	lastLog time.Time
}

// NewSyncer creates a Syncer over backend. send transmits local changes to the
// peer; it may be nil to only accept remote updates. logf may be nil.
func NewSyncer(backend Backend, send func(text string) error, logf func(format string, args ...any)) *Syncer {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Syncer{backend: backend, send: send, logf: logf}
}

func (s *Syncer) warnf(format string, args ...any) {
	s.logMu.Lock()
	now := time.Now()
	if !s.lastLog.IsZero() && now.Sub(s.lastLog) < 3*time.Second {
		s.logMu.Unlock()
		return
	}
	s.lastLog = now
	s.logMu.Unlock()
	s.logf(format, args...)
}

// Baseline records the current local clipboard content as the last synced
// state without sending it. Call it when a sync period starts so stale local
// content is not pushed to the peer.
func (s *Syncer) Baseline() {
	if s.backend == nil {
		return
	}
	var logErr error
	s.mu.Lock()
	if !s.disabled {
		text, err := s.backend.ReadText()
		if err != nil {
			switch {
			case errors.Is(err, ErrUnsupported):
				s.disabled = true
				logErr = err
			case errors.Is(err, ErrDesktopUnavailable):
				s.needsBaseline = true
			default:
				logErr = err
			}
		} else {
			s.lastHash = protocol.HashText(text)
			s.hasHash = true
			s.needsBaseline = false
		}
	}
	s.mu.Unlock()
	if logErr != nil {
		s.warnf("clipboard: read local clipboard: %v", logErr)
	}
}

// PollLocal checks the local clipboard once and sends the text to the peer
// when it changed since the last synced state.
func (s *Syncer) PollLocal() {
	if s.backend == nil {
		return
	}
	s.mu.Lock()
	if s.disabled {
		s.mu.Unlock()
		return
	}
	text, err := s.backend.ReadText()
	if err != nil {
		switch {
		case errors.Is(err, ErrUnsupported):
			s.disabled = true
		case errors.Is(err, ErrDesktopUnavailable):
			// Locked or secure desktop: skip silently and retry next tick.
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		s.warnf("clipboard: read local clipboard: %v", err)
		return
	}
	hash := protocol.HashText(text)
	if s.needsBaseline {
		s.lastHash = hash
		s.hasHash = true
		s.needsBaseline = false
		s.mu.Unlock()
		return
	}
	if s.hasHash && hash == s.lastHash {
		s.mu.Unlock()
		return
	}
	s.lastHash = hash
	s.hasHash = true
	s.mu.Unlock()

	if text == "" {
		// Clearing the clipboard or copying non-text content is not synced.
		return
	}
	if len(text) > protocol.MaxClipboardTextSize {
		s.warnf("clipboard: local text is %d bytes (limit %d); not syncing", len(text), protocol.MaxClipboardTextSize)
		return
	}
	if !utf8.ValidString(text) {
		s.warnf("clipboard: local text is not valid UTF-8; not syncing")
		return
	}
	if s.send == nil {
		return
	}
	if err := s.send(text); err != nil {
		s.warnf("clipboard: send text: %v", err)
	}
}

// HandleRemote applies text received from the peer to the local clipboard.
// Duplicate or echoed content is ignored.
func (s *Syncer) HandleRemote(text string) error {
	if s.backend == nil {
		return ErrUnsupported
	}
	if len(text) > protocol.MaxClipboardTextSize {
		return ErrTooLarge
	}
	if !utf8.ValidString(text) {
		return ErrInvalidText
	}
	if text == "" {
		return nil
	}
	hash := protocol.HashText(text)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disabled {
		return ErrUnsupported
	}
	if s.hasHash && hash == s.lastHash {
		return nil
	}
	if err := s.backend.WriteText(text); err != nil {
		return fmt.Errorf("clipboard: write local clipboard: %w", err)
	}
	s.lastHash = hash
	s.hasHash = true
	return nil
}

// Run baselines the local clipboard and polls for local changes until ctx is
// done.
func (s *Syncer) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	s.Baseline()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.PollLocal()
		}
	}
}
