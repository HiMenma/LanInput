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

// EventHandler receives captured input events.
type EventHandler func(protocol.InputEvent)

// Tap is a stub off macOS.
type Tap struct{}

// StartTap always fails off macOS.
func StartTap(EventHandler) (*Tap, error) { return nil, ErrUnsupported }

// Stop is a no-op.
func (t *Tap) Stop() {}

// LockCursor is a no-op.
func (t *Tap) LockCursor() {}

// UnlockCursor is a no-op.
func (t *Tap) UnlockCursor() {}
