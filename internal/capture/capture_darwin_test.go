//go:build darwin && cgo

package capture

import (
	"math"
	"strings"
	"testing"

	"laninput/internal/protocol"
)

func TestPortableKeyMapping(t *testing.T) {
	cases := map[uint16]protocol.Key{
		kVK_ANSI_A:           protocol.KeyA,
		kVK_ANSI_Z:           protocol.KeyZ,
		kVK_ANSI_0:           protocol.Key0,
		kVK_ANSI_9:           protocol.Key9,
		kVK_ANSI_Return:      protocol.KeyReturn,
		kVK_Escape:           protocol.KeyEscape,
		kVK_Delete:           protocol.KeyBackspace,
		kVK_ForwardDelete:    protocol.KeyDelete,
		kVK_ANSI_LeftBracket: protocol.KeyLeftBracket,
		kVK_ANSI_Grave:       protocol.KeyGrave,
		kVK_ANSI_KeypadEnter: protocol.KeyNumpadEnter,
		kVK_ANSI_Keypad5:     protocol.KeyNumpad5,
		kVK_F1:               protocol.KeyF1,
		kVK_F20:              protocol.KeyF20,
		kVK_LeftArrow:        protocol.KeyLeft,
		kVK_RightArrow:       protocol.KeyRight,
		kVK_UpArrow:          protocol.KeyUp,
		kVK_DownArrow:        protocol.KeyDown,
		kVK_Home:             protocol.KeyHome,
		kVK_PageDown:         protocol.KeyPageDown,
		kVK_Space:            protocol.KeySpace,
		kVK_Tab:              protocol.KeyTab,
		0xFF:                 protocol.KeyUnknown,
	}
	for code, want := range cases {
		if got := portableKey(code); got != want {
			t.Errorf("portableKey(0x%02x) = %d, want %d", code, got, want)
		}
	}
}

func TestModifierMappingAndFlags(t *testing.T) {
	if modifierKey(kVK_Command) != protocol.KeyLeftMeta || modifierKey(kVK_RightCommand) != protocol.KeyRightMeta {
		t.Fatal("command keycodes should map to Meta")
	}
	if modifierKey(kVK_Option) != protocol.KeyLeftAlt || modifierKey(kVK_Function) != protocol.KeyFn || modifierKey(kVK_CapsLock) != protocol.KeyCapsLock {
		t.Fatal("modifier keycode mismatch")
	}
	if modifierKey(kVK_ANSI_A) != protocol.KeyUnknown {
		t.Fatal("letter keycode is not a modifier")
	}

	flags := uint64(cgFlagShift | cgFlagControl | cgFlagAlternate | cgFlagCommand | cgFlagAlphaShift | cgFlagNumericPad)
	m := modsFromFlags(flags)
	for _, bit := range []protocol.Mods{protocol.ModShift, protocol.ModCtrl, protocol.ModAlt, protocol.ModMeta, protocol.ModCapsLock, protocol.ModNumpad} {
		if !m.Has(bit) {
			t.Errorf("mods %b missing bit %d", m, bit)
		}
	}
	if m.Has(protocol.ModFn) {
		t.Error("Fn should not be set")
	}
	if modsFromFlags(cgFlagSecondaryFn).Has(protocol.ModFn) == false {
		t.Error("Fn flag should set ModFn")
	}
}

func TestMouseButtonMapping(t *testing.T) {
	if b, ok := mouseButtonFromEvent(cgEventLeftMouseDown, 0); !ok || b != protocol.ButtonLeft {
		t.Fatalf("left = %d %v", b, ok)
	}
	if b, ok := mouseButtonFromEvent(cgEventRightMouseUp, 1); !ok || b != protocol.ButtonRight {
		t.Fatalf("right = %d %v", b, ok)
	}
	if b, ok := mouseButtonFromEvent(cgEventOtherMouseDown, 2); !ok || b != protocol.ButtonMiddle {
		t.Fatalf("middle = %d %v", b, ok)
	}
	if b, ok := mouseButtonFromEvent(cgEventOtherMouseDown, 3); !ok || b != protocol.ButtonBack {
		t.Fatalf("back = %d %v", b, ok)
	}
	if b, ok := mouseButtonFromEvent(cgEventOtherMouseUp, 4); !ok || b != protocol.ButtonForward {
		t.Fatalf("forward = %d %v", b, ok)
	}
	if _, ok := mouseButtonFromEvent(cgEventOtherMouseDown, 9); ok {
		t.Fatal("unknown button number should be ignored")
	}
}

func TestPrintableText(t *testing.T) {
	// Control characters such as Return (\r) and Tab (\t) are dropped.
	units := []uint16{'a', '\r', 'B', 0x4F60, 0x0001}
	if got := printableText(units); got != "aB你" {
		t.Fatalf("printableText = %q", got)
	}
	// macOS function-key private-use sentinels (arrows, F-keys, navigation)
	// are dropped so the key falls through to the virtual-key path.
	funcKeys := []uint16{0xF700, 0xF704, 0xF728, 'x'}
	if got := printableText(funcKeys); got != "x" {
		t.Fatalf("function-key text = %q, want %q", got, "x")
	}
	// Surrogate pair for U+1F600 (😀) survives.
	emoji := []uint16{0xD83D, 0xDE00}
	if got := printableText(emoji); got != "😀" {
		t.Fatalf("emoji = %q", got)
	}
	// Long input is capped at MaxTextBytes without splitting a rune.
	many := make([]uint16, 0, 20)
	for i := 0; i < 20; i++ {
		many = append(many, 0x4F60) // 3 bytes each in UTF-8
	}
	got := printableText(many)
	if len(got) > protocol.MaxTextBytes || !strings.HasPrefix(got, "你") {
		t.Fatalf("capped text len=%d valid=%q", len(got), got)
	}
	if len(got)%3 != 0 {
		t.Fatalf("text should be cut on a rune boundary, got %q", got)
	}
	if printableText(nil) != "" {
		t.Fatal("empty input should yield empty text")
	}
}

func TestFlagsChangedCapsLockEmitsTap(t *testing.T) {
	// macOS reports CapsLock as a toggled flag: both turning on and turning
	// off are physical presses, so each emits a complete down/up tap.
	for _, tc := range []struct {
		name    string
		nowDown bool
		wasDown bool
		mods    protocol.Mods
	}{
		{"caps on", true, false, protocol.ModCapsLock},
		{"caps off", false, true, 0},
	} {
		evs := flagsChangedEvents(protocol.KeyCapsLock, tc.nowDown, tc.wasDown, tc.mods, 42)
		if len(evs) != 2 {
			t.Fatalf("%s: events = %d, want 2", tc.name, len(evs))
		}
		if evs[0].Kind != protocol.KindKeyDown || evs[1].Kind != protocol.KindKeyUp {
			t.Fatalf("%s: kinds = %v, %v; want key down/up", tc.name, evs[0].Kind, evs[1].Kind)
		}
		for _, ev := range evs {
			if protocol.Key(ev.Code) != protocol.KeyCapsLock || ev.TimestampUs != 42 {
				t.Fatalf("%s: unexpected event %+v", tc.name, ev)
			}
		}
	}
	if evs := flagsChangedEvents(protocol.KeyCapsLock, true, true, protocol.ModCapsLock, 1); len(evs) != 0 {
		t.Fatalf("unchanged CapsLock flag emitted %v", evs)
	}

	// Ordinary modifiers still follow hold/release state.
	evs := flagsChangedEvents(protocol.KeyLeftShift, true, false, protocol.ModShift, 7)
	if len(evs) != 1 || evs[0].Kind != protocol.KindKeyDown || evs[0].Code != uint16(protocol.KeyLeftShift) {
		t.Fatalf("shift down = %+v", evs)
	}
	evs = flagsChangedEvents(protocol.KeyLeftShift, false, true, 0, 8)
	if len(evs) != 1 || evs[0].Kind != protocol.KindKeyUp || evs[0].Code != uint16(protocol.KeyLeftShift) {
		t.Fatalf("shift up = %+v", evs)
	}
	if evs := flagsChangedEvents(protocol.KeyUnknown, true, false, 0, 9); len(evs) != 0 {
		t.Fatalf("unknown modifier emitted %v", evs)
	}
}

func TestDisplaysReportValidTopology(t *testing.T) {
	displays := Displays()
	if len(displays) == 0 {
		// macOS reports zero active displays when the display is asleep or the
		// lid is closed (and on headless CI runners without a console session).
		// Only skip in that exact state; an API error or a conversion drop in
		// Displays() while displays are active must still fail.
		activeCount := activeDisplayCount()
		if activeCount == 0 {
			t.Skip("no active displays (display asleep or headless session)")
		}
		t.Fatalf("expected %d active display(s) from CGGetActiveDisplayList, got 0 from Displays()", activeCount)
	}
	primary := 0
	for _, d := range displays {
		if d.ID == "" || d.Width <= 0 || d.Height <= 0 {
			t.Fatalf("invalid display %+v", d)
		}
		if d.Primary {
			primary++
		}
	}
	if primary != 1 {
		t.Fatalf("primary displays = %d, want 1", primary)
	}
	topo := protocol.DisplayTopology{Displays: displays}
	if err := topo.Validate(); err != nil {
		t.Fatalf("topology validation: %v", err)
	}
	x, y, ok := CursorLocation()
	if !ok {
		t.Fatal("CursorLocation failed")
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		t.Fatalf("cursor location = (%v,%v)", x, y)
	}
}

func TestEventTapErrorMentionsMissingPermissions(t *testing.T) {
	err := eventTapError(Permissions{})
	if err == nil || !strings.Contains(err.Error(), "Accessibility") || !strings.Contains(err.Error(), "Input Monitoring") {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(eventTapError(Permissions{Accessibility: true, ListenEvents: true}).Error(), "CGEventTapCreate") {
		t.Fatal("generic tap failure message expected")
	}
}

func TestZoomEventConversion(t *testing.T) {
	ev, ok := zoomEvent(cgGestureHIDZoom, 0.125, protocol.ModShift, 42)
	if !ok {
		t.Fatal("zoom gesture should produce an event")
	}
	if ev.Kind != protocol.KindZoom || ev.Y != 0.125 || ev.Mods != protocol.ModShift || ev.TimestampUs != 42 {
		t.Fatalf("zoom event = %+v", ev)
	}
	ev, ok = zoomEvent(cgGestureHIDZoom, -0.05, 0, 43)
	if !ok || ev.Y != -0.05 {
		t.Fatalf("zoom out event = %+v, %v", ev, ok)
	}
	// Deltas are clamped to MaxZoomDelta in both directions.
	ev, ok = zoomEvent(cgGestureHIDZoom, 9.0, 0, 44)
	if !ok || ev.Y != protocol.MaxZoomDelta {
		t.Fatalf("clamped zoom in = %+v, %v", ev, ok)
	}
	ev, ok = zoomEvent(cgGestureHIDZoom, -9.0, 0, 45)
	if !ok || ev.Y != -protocol.MaxZoomDelta {
		t.Fatalf("clamped zoom out = %+v, %v", ev, ok)
	}
	// Rotate gestures (subtype 5) and empty or NaN deltas are ignored.
	if _, ok := zoomEvent(5, 0.2, 0, 46); ok {
		t.Fatal("rotate gesture should be ignored")
	}
	if _, ok := zoomEvent(cgGestureHIDZoom, 0, 0, 47); ok {
		t.Fatal("zero delta should be ignored")
	}
	if _, ok := zoomEvent(cgGestureHIDZoom, math.NaN(), 0, 48); ok {
		t.Fatal("NaN delta should be ignored")
	}
}
