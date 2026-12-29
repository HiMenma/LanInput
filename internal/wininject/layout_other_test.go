//go:build !windows

package wininject

import "testing"

func TestStrokeForRuneAppliesCapsLock(t *testing.T) {
	st, ok := strokeForRune('a', false)
	if !ok || st.scan != 0x1e || st.shift {
		t.Fatalf("strokeForRune('a', false) = %+v, %t", st, ok)
	}
	st, ok = strokeForRune('a', true)
	if !ok || st.scan != 0x1e || !st.shift {
		t.Fatalf("strokeForRune('a', true) = %+v, %t", st, ok)
	}
	st, ok = strokeForRune('A', true)
	if !ok || st.scan != 0x1e || st.shift {
		t.Fatalf("strokeForRune('A', true) = %+v, %t", st, ok)
	}
	// CapsLock does not invert Shift for non-letter characters.
	st, ok = strokeForRune('!', true)
	if !ok || st.scan != 0x02 || !st.shift {
		t.Fatalf("strokeForRune('!', true) = %+v, %t", st, ok)
	}
}
