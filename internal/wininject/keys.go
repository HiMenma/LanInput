// Package wininject turns protocol input events into Windows input on the
// active input desktop. The state machine is platform neutral so it can be
// unit tested anywhere; only the sink that calls SendInput is Windows-specific.
package wininject

import "laninput/internal/protocol"

// Windows virtual-key codes used by the injector.
const (
	vkBack      = 0x08
	vkTab       = 0x09
	vkReturn    = 0x0D
	vkShift     = 0x10
	vkControl   = 0x11
	vkMenu      = 0x12
	vkPause     = 0x13
	vkCapital   = 0x14
	vkEscape    = 0x1B
	vkSpace     = 0x20
	vkPageUp    = 0x21
	vkPageDown  = 0x22
	vkEnd       = 0x23
	vkHome      = 0x24
	vkLeft      = 0x25
	vkUp        = 0x26
	vkRight     = 0x27
	vkDown      = 0x28
	vkPrint     = 0x2C
	vkInsert    = 0x2D
	vkDelete    = 0x2E
	vkLWin      = 0x5B
	vkRWin      = 0x5C
	vkApps      = 0x5D
	vkNumpad0   = 0x60
	vkNumpad1   = 0x61
	vkNumpad2   = 0x62
	vkNumpad3   = 0x63
	vkNumpad4   = 0x64
	vkNumpad5   = 0x65
	vkNumpad6   = 0x66
	vkNumpad7   = 0x67
	vkNumpad8   = 0x68
	vkNumpad9   = 0x69
	vkMultiply  = 0x6A
	vkAdd       = 0x6B
	vkSeparator = 0x6C
	vkSubtract  = 0x6D
	vkDecimal   = 0x6E
	vkDivide    = 0x6F
	vkF1        = 0x70
	vkF24       = 0x87
	vkNumLock   = 0x90
	vkScroll    = 0x91
	vkLShift    = 0xA0
	vkRShift    = 0xA1
	vkLControl  = 0xA2
	vkRControl  = 0xA3
	vkLMenu     = 0xA4
	vkRMenu     = 0xA5
	vkOEMSemi   = 0xBA
	vkOEMPlus   = 0xBB
	vkOEMComma  = 0xBC
	vkOEMMinus  = 0xBD
	vkOEMPeriod = 0xBE
	vkOEMSlash  = 0xBF
	vkOEMTilde  = 0xC0
	vkOEMOpen   = 0xDB
	vkOEMClose  = 0xDD
	vkOEMPipe   = 0xDC
	vkOEMQuote  = 0xDE
)

// winMod is the Windows modifier produced by a portable modifier key.
type winMod struct {
	vk uint16
}

// modifierFor maps a portable modifier key to the Windows key it drives.
// Command and Control both drive Control by default (metaAsCtrl) so macOS
// shortcuts such as Command+C work on Windows; with metaAsCtrl disabled,
// Command drives the Windows key instead. Fn has no Windows equivalent and
// returns ok=false.
func modifierFor(k protocol.Key, metaAsCtrl bool) (winMod, bool) {
	switch k {
	case protocol.KeyLeftShift:
		return winMod{vk: vkLShift}, true
	case protocol.KeyRightShift:
		return winMod{vk: vkRShift}, true
	case protocol.KeyLeftCtrl:
		return winMod{vk: vkLControl}, true
	case protocol.KeyRightCtrl:
		return winMod{vk: vkRControl}, true
	case protocol.KeyLeftAlt:
		return winMod{vk: vkLMenu}, true
	case protocol.KeyRightAlt:
		return winMod{vk: vkRMenu}, true
	case protocol.KeyLeftMeta, protocol.KeyRightMeta:
		if metaAsCtrl {
			return winMod{vk: vkLControl}, true
		}
		return winMod{vk: vkLWin}, true
	default:
		return winMod{}, false
	}
}

// virtualKey maps a non-modifier portable key to its Windows virtual-key code
// and whether the extended-key flag is required. Windows virtual keys are
// layout positions for letters/digits/shortcut keys; printable text is sent as
// paired hardware scan-code presses so the keyboard layout and IME see it.
func virtualKey(k protocol.Key) (vk uint16, extended bool, ok bool) {
	switch {
	case k >= protocol.KeyA && k <= protocol.KeyZ:
		return uint16('A' + (k - protocol.KeyA)), false, true
	case k >= protocol.Key1 && k <= protocol.Key9:
		return uint16('1' + (k - protocol.Key1)), false, true
	case k == protocol.Key0:
		return '0', false, true
	case k >= protocol.KeyF1 && k <= protocol.KeyF24:
		return vkF1 + uint16(k-protocol.KeyF1), false, true
	case k >= protocol.KeyNumpad0 && k <= protocol.KeyNumpad9:
		return vkNumpad0 + uint16(k-protocol.KeyNumpad0), false, true
	}
	switch k {
	case protocol.KeyReturn:
		return vkReturn, false, true
	case protocol.KeyEscape:
		return vkEscape, false, true
	case protocol.KeyBackspace:
		return vkBack, false, true
	case protocol.KeyTab:
		return vkTab, false, true
	case protocol.KeySpace:
		return vkSpace, false, true
	case protocol.KeyMinus:
		return vkOEMMinus, false, true
	case protocol.KeyEqual:
		return vkOEMPlus, false, true
	case protocol.KeyLeftBracket:
		return vkOEMOpen, false, true
	case protocol.KeyRightBracket:
		return vkOEMClose, false, true
	case protocol.KeyBackslash:
		return vkOEMPipe, false, true
	case protocol.KeySemicolon:
		return vkOEMSemi, false, true
	case protocol.KeyQuote:
		return vkOEMQuote, false, true
	case protocol.KeyGrave:
		return vkOEMTilde, false, true
	case protocol.KeyComma:
		return vkOEMComma, false, true
	case protocol.KeyPeriod:
		return vkOEMPeriod, false, true
	case protocol.KeySlash:
		return vkOEMSlash, false, true
	case protocol.KeyCapsLock:
		return vkCapital, false, true
	case protocol.KeyInsert:
		return vkInsert, true, true
	case protocol.KeyHome:
		return vkHome, true, true
	case protocol.KeyPageUp:
		return vkPageUp, true, true
	case protocol.KeyDelete:
		return vkDelete, true, true
	case protocol.KeyEnd:
		return vkEnd, true, true
	case protocol.KeyPageDown:
		return vkPageDown, true, true
	case protocol.KeyRight:
		return vkRight, true, true
	case protocol.KeyLeft:
		return vkLeft, true, true
	case protocol.KeyDown:
		return vkDown, true, true
	case protocol.KeyUp:
		return vkUp, true, true
	case protocol.KeyPrintScreen:
		return vkPrint, true, true
	case protocol.KeyScrollLock:
		return vkScroll, false, true
	case protocol.KeyPause:
		return vkPause, false, true
	case protocol.KeyNumLock:
		return vkNumLock, true, true
	case protocol.KeyNumpadDivide:
		return vkDivide, true, true
	case protocol.KeyNumpadMultiply:
		return vkMultiply, false, true
	case protocol.KeyNumpadSubtract:
		return vkSubtract, false, true
	case protocol.KeyNumpadAdd:
		return vkAdd, false, true
	case protocol.KeyNumpadDecimal:
		return vkDecimal, false, true
	case protocol.KeyNumpadEnter:
		return vkReturn, true, true
	case protocol.KeyMenu:
		return vkApps, true, true
	}
	return 0, false, false
}

// keyStroke describes one physical key on a Windows keyboard: its hardware
// scan code (Set 1 make code), whether Shift is required to produce the
// intended character, and whether KEYEVENTF_EXTENDEDKEY is required.
type keyStroke struct {
	scan     uint16
	shift    bool
	extended bool
}

// physKey identifies a physical key currently held down on the text path.
type physKey struct {
	scan     uint16
	extended bool
}

// ansiStrokes maps every printable US-ASCII character (0x20..0x7E) to its
// hardware scan code and Shift state. Scan codes describe physical key
// positions and are independent of the active Windows keyboard layout, so
// this table also serves as a fallback when a layout cannot resolve a rune.
// Entries are {scan, shift, extended}.
var ansiStrokes = [95]keyStroke{
	// 0x20..0x2F: ' ' ! " # $ % & ' ( ) * + , - . /
	{0x39, false, false}, {0x02, true, false}, {0x28, true, false}, {0x04, true, false},
	{0x05, true, false}, {0x06, true, false}, {0x08, true, false}, {0x28, false, false},
	{0x0A, true, false}, {0x0B, true, false}, {0x09, true, false}, {0x0D, true, false},
	{0x33, false, false}, {0x0C, false, false}, {0x34, false, false}, {0x35, false, false},
	// 0x30..0x3F: 0..9 : ; < = > ?
	{0x0B, false, false}, {0x02, false, false}, {0x03, false, false}, {0x04, false, false},
	{0x05, false, false}, {0x06, false, false}, {0x07, false, false}, {0x08, false, false},
	{0x09, false, false}, {0x0A, false, false}, {0x27, true, false}, {0x27, false, false},
	{0x33, true, false}, {0x0D, false, false}, {0x34, true, false}, {0x35, true, false},
	// 0x40..0x4F: @ A..O
	{0x03, true, false}, {0x1E, true, false}, {0x30, true, false}, {0x2E, true, false},
	{0x20, true, false}, {0x12, true, false}, {0x21, true, false}, {0x22, true, false},
	{0x23, true, false}, {0x17, true, false}, {0x24, true, false}, {0x25, true, false},
	{0x26, true, false}, {0x32, true, false}, {0x31, true, false}, {0x18, true, false},
	// 0x50..0x5F: P..Z [ \ ] ^ _
	{0x19, true, false}, {0x10, true, false}, {0x13, true, false}, {0x1F, true, false},
	{0x14, true, false}, {0x16, true, false}, {0x2F, true, false}, {0x11, true, false},
	{0x2D, true, false}, {0x15, true, false}, {0x2C, true, false}, {0x1A, false, false},
	{0x2B, false, false}, {0x1B, false, false}, {0x07, true, false}, {0x0C, true, false},
	// 0x60..0x6F: ` a..o
	{0x29, false, false}, {0x1E, false, false}, {0x30, false, false}, {0x2E, false, false},
	{0x20, false, false}, {0x12, false, false}, {0x21, false, false}, {0x22, false, false},
	{0x23, false, false}, {0x17, false, false}, {0x24, false, false}, {0x25, false, false},
	{0x26, false, false}, {0x32, false, false}, {0x31, false, false}, {0x18, false, false},
	// 0x70..0x7E: p..z { | } ~
	{0x19, false, false}, {0x10, false, false}, {0x13, false, false}, {0x1F, false, false},
	{0x14, false, false}, {0x16, false, false}, {0x2F, false, false}, {0x11, false, false},
	{0x2D, false, false}, {0x15, false, false}, {0x2C, false, false}, {0x1A, true, false},
	{0x2B, true, false}, {0x1B, true, false}, {0x29, true, false},
}

// ansiStroke resolves a printable US-ASCII character using the fixed hardware
// scan codes. Characters outside US-ASCII are not covered here; on Windows the
// active keyboard layout is queried first (see layout_windows.go).
func ansiStroke(r rune) (keyStroke, bool) {
	if r < 0x20 || r > 0x7e {
		return keyStroke{}, false
	}
	return ansiStrokes[r-0x20], true
}

// hardwareStroke returns the hardware scan code for a Windows virtual key
// needed by the physical key path (Shift, Alt, NumLock, numpad digits).
// These are fixed Set 1 scan codes, independent of the keyboard layout.
func hardwareStroke(vk uint16) (keyStroke, bool) {
	switch vk {
	case vkShift, vkLShift:
		return keyStroke{scan: 0x2a}, true
	case vkRShift:
		return keyStroke{scan: 0x36}, true
	case vkMenu, vkLMenu:
		return keyStroke{scan: 0x38}, true
	case vkRMenu:
		return keyStroke{scan: 0x38, extended: true}, true
	case vkNumLock:
		return keyStroke{scan: 0x45}, true
	case vkNumpad0:
		return keyStroke{scan: 0x52}, true
	case vkNumpad1:
		return keyStroke{scan: 0x4f}, true
	case vkNumpad2:
		return keyStroke{scan: 0x50}, true
	case vkNumpad3:
		return keyStroke{scan: 0x51}, true
	case vkNumpad4:
		return keyStroke{scan: 0x4b}, true
	case vkNumpad5:
		return keyStroke{scan: 0x4c}, true
	case vkNumpad6:
		return keyStroke{scan: 0x4d}, true
	case vkNumpad7:
		return keyStroke{scan: 0x47}, true
	case vkNumpad8:
		return keyStroke{scan: 0x48}, true
	case vkNumpad9:
		return keyStroke{scan: 0x49}, true
	}
	return keyStroke{}, false
}
