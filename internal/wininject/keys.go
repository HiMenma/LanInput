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
// layout positions for letters/digits/shortcut keys; character text is sent
// separately through KEYEVENTF_UNICODE.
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
