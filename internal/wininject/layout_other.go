//go:build !windows

package wininject

// On non-Windows platforms only the hardware-independent US-ASCII table is
// available. Unit tests use it to exercise the full physical-key state machine.
func beginTextLayout() bool { return false }

func strokeForRune(r rune, caps bool) (keyStroke, bool) {
	st, ok := ansiStroke(r)
	if !ok {
		return keyStroke{}, false
	}
	// Mirror the Windows layout path: CapsLock inverts Shift for letters.
	if caps && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
		st.shift = !st.shift
	}
	return st, true
}
