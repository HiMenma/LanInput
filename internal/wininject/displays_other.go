//go:build !windows

package wininject

import "laninput/internal/protocol"

// Displays returns no displays on platforms without a Windows desktop.
func Displays() []protocol.Display { return nil }
