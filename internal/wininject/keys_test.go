package wininject

import (
	"testing"

	"laninput/internal/protocol"
)

func TestVirtualKeyMapping(t *testing.T) {
	cases := []struct {
		key      protocol.Key
		vk       uint16
		extended bool
	}{
		{protocol.KeyA, 'A', false},
		{protocol.KeyZ, 'Z', false},
		{protocol.Key1, '1', false},
		{protocol.Key9, '9', false},
		{protocol.Key0, '0', false},
		{protocol.KeyReturn, vkReturn, false},
		{protocol.KeyEscape, vkEscape, false},
		{protocol.KeyBackspace, vkBack, false},
		{protocol.KeyTab, vkTab, false},
		{protocol.KeySpace, vkSpace, false},
		{protocol.KeyMinus, vkOEMMinus, false},
		{protocol.KeyEqual, vkOEMPlus, false},
		{protocol.KeyLeftBracket, vkOEMOpen, false},
		{protocol.KeyRightBracket, vkOEMClose, false},
		{protocol.KeyBackslash, vkOEMPipe, false},
		{protocol.KeySemicolon, vkOEMSemi, false},
		{protocol.KeyQuote, vkOEMQuote, false},
		{protocol.KeyGrave, vkOEMTilde, false},
		{protocol.KeyComma, vkOEMComma, false},
		{protocol.KeyPeriod, vkOEMPeriod, false},
		{protocol.KeySlash, vkOEMSlash, false},
		{protocol.KeyCapsLock, vkCapital, false},
		{protocol.KeyInsert, vkInsert, true},
		{protocol.KeyHome, vkHome, true},
		{protocol.KeyPageUp, vkPageUp, true},
		{protocol.KeyDelete, vkDelete, true},
		{protocol.KeyEnd, vkEnd, true},
		{protocol.KeyPageDown, vkPageDown, true},
		{protocol.KeyRight, vkRight, true},
		{protocol.KeyLeft, vkLeft, true},
		{protocol.KeyDown, vkDown, true},
		{protocol.KeyUp, vkUp, true},
		{protocol.KeyF1, vkF1, false},
		{protocol.KeyF24, vkF24, false},
		{protocol.KeyPrintScreen, vkPrint, true},
		{protocol.KeyScrollLock, vkScroll, false},
		{protocol.KeyPause, vkPause, false},
		{protocol.KeyNumLock, vkNumLock, true},
		{protocol.KeyNumpadDivide, vkDivide, true},
		{protocol.KeyNumpadMultiply, vkMultiply, false},
		{protocol.KeyNumpadSubtract, vkSubtract, false},
		{protocol.KeyNumpadAdd, vkAdd, false},
		{protocol.KeyNumpadDecimal, vkDecimal, false},
		{protocol.KeyNumpad0, vkNumpad0, false},
		{protocol.KeyNumpad9, vkNumpad9, false},
		{protocol.KeyNumpadEnter, vkReturn, true},
		{protocol.KeyMenu, vkApps, true},
	}
	for _, tc := range cases {
		vk, ext, ok := virtualKey(tc.key)
		if !ok || vk != tc.vk || ext != tc.extended {
			t.Errorf("virtualKey(%d) = (%04x, %t, %t), want (%04x, %t, true)", tc.key, vk, ext, ok, tc.vk, tc.extended)
		}
	}
	if _, _, ok := virtualKey(protocol.KeyUnknown); ok {
		t.Fatal("KeyUnknown should not map to a virtual key")
	}
}

func TestModifierForMapping(t *testing.T) {
	cases := []struct {
		key        protocol.Key
		metaAsCtrl bool
		want       uint16
		ok         bool
	}{
		{protocol.KeyLeftShift, true, vkLShift, true},
		{protocol.KeyRightShift, true, vkRShift, true},
		{protocol.KeyLeftCtrl, true, vkLControl, true},
		{protocol.KeyRightCtrl, true, vkRControl, true},
		{protocol.KeyLeftAlt, true, vkLMenu, true},
		{protocol.KeyRightAlt, true, vkRMenu, true},
		{protocol.KeyLeftMeta, true, vkLControl, true},
		{protocol.KeyRightMeta, true, vkLControl, true},
		{protocol.KeyLeftMeta, false, vkLWin, true},
		{protocol.KeyRightMeta, false, vkLWin, true},
		{protocol.KeyFn, true, 0, false},
	}
	for _, tc := range cases {
		got, ok := modifierFor(tc.key, tc.metaAsCtrl)
		if ok != tc.ok || (ok && got.vk != tc.want) {
			t.Errorf("modifierFor(%d, %t) = (%+v, %t), want vk=%04x ok=%t", tc.key, tc.metaAsCtrl, got, ok, tc.want, tc.ok)
		}
	}
}

func TestModifierExtendedFlags(t *testing.T) {
	cases := []struct {
		vk   uint16
		want bool
	}{
		{vkLShift, false},
		{vkRShift, false},
		{vkLControl, false},
		{vkRControl, true},
		{vkLMenu, false},
		{vkRMenu, true},
		{vkLWin, true},
		{vkRWin, true},
	}
	for _, tc := range cases {
		if got := modifierExtended(tc.vk); got != tc.want {
			t.Errorf("modifierExtended(%04x) = %t, want %t", tc.vk, got, tc.want)
		}
	}
}

func TestHardwareStrokeMapping(t *testing.T) {
	cases := []struct {
		vk       uint16
		scan     uint16
		extended bool
	}{
		{vkLShift, 0x2a, false},
		{vkRShift, 0x36, false},
		{vkLMenu, 0x38, false},
		{vkRMenu, 0x38, true},
		{vkNumLock, 0x45, false},
		{vkNumpad0, 0x52, false},
		{vkNumpad1, 0x4f, false},
		{vkNumpad2, 0x50, false},
		{vkNumpad3, 0x51, false},
		{vkNumpad4, 0x4b, false},
		{vkNumpad5, 0x4c, false},
		{vkNumpad6, 0x4d, false},
		{vkNumpad7, 0x47, false},
		{vkNumpad8, 0x48, false},
		{vkNumpad9, 0x49, false},
	}
	for _, tc := range cases {
		st, ok := hardwareStroke(tc.vk)
		if !ok || st.scan != tc.scan || st.extended != tc.extended || st.shift {
			t.Errorf("hardwareStroke(%04x) = %+v, %t; want scan=%04x extended=%t", tc.vk, st, ok, tc.scan, tc.extended)
		}
	}
	if _, ok := hardwareStroke(vkReturn); ok {
		t.Fatal("hardwareStroke should not map non-physical keys")
	}
}
