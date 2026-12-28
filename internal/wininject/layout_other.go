//go:build !windows

package wininject

// On non-Windows platforms only the hardware-independent US-ASCII table is
// available. Unit tests use it to exercise the full physical-key state machine.
func beginTextLayout() bool { return false }

func strokeForRune(r rune, caps bool) (keyStroke, bool) { return ansiStroke(r) }
