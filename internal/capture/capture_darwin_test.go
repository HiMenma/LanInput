//go:build darwin && cgo

package capture

import (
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

func TestEventTapErrorMentionsMissingPermissions(t *testing.T) {
	err := eventTapError(Permissions{})
	if err == nil || !strings.Contains(err.Error(), "Accessibility") || !strings.Contains(err.Error(), "Input Monitoring") {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(eventTapError(Permissions{Accessibility: true, ListenEvents: true}).Error(), "CGEventTapCreate") {
		t.Fatal("generic tap failure message expected")
	}
}
