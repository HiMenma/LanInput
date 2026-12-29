//go:build !darwin || !cgo

// Package capture: this build does not include the macOS CGEventTap backend.
// The stubs keep the sender UI compiling and report ErrUnsupported.
package capture

import (
	"errors"
	"laninput/internal/protocol"
)

// Permissions mirrors the macOS TCC state.
type Permissions struct {
	Accessibility bool `json:"accessibility"`
	ListenEvents  bool `json:"listenEvents"`
	PostEvents    bool `json:"postEvents"`
}

// Ready reports whether capture permissions are sufficient.
func (p Permissions) Ready() bool { return false }

// ErrUnsupported is returned by StartTap on non-macOS or non-cgo builds.
var ErrUnsupported = errors.New("capture: CGEventTap is only available on macOS with cgo")

// CheckPermissions returns an empty permission state.
func CheckPermissions() Permissions { return Permissions{} }

// PromptAccessibility is a no-op off macOS.
func PromptAccessibility() Permissions { return Permissions{} }

// RequestListenEvents is a no-op off macOS.
func RequestListenEvents() Permissions { return Permissions{} }

// SettingsURL returns an empty URL off macOS.
func SettingsURL(string) string { return "" }

// Event is one captured input event plus pointer coordinates.
type Event struct {
	Input     protocol.InputEvent
	CursorX   float64
	CursorY   float64
	HasCursor bool
}

// EventHandler receives captured input events.
type EventHandler func(Event) bool

// Tap is a stub off macOS.
type Tap struct{}

// StartTap always fails off macOS.
func StartTap(EventHandler) (*Tap, error) { return nil, ErrUnsupported }

// Displays returns no displays off macOS.
func Displays() []protocol.Display { return nil }

// CursorLocation returns no location off macOS.
func CursorLocation() (x, y float64, ok bool) { return 0, 0, false }

// WarpCursor is a no-op off macOS.
func WarpCursor(x, y float64) {}

// Stop is a no-op.
func (t *Tap) Stop() {}

// SetPassThrough is a no-op.
func (t *Tap) SetPassThrough(bool) {}

// LockCursor is a no-op.
func (t *Tap) LockCursor() {}

// UnlockCursor is a no-op.
func (t *Tap) UnlockCursor() {}
