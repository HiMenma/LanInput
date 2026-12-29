//go:build windows

package wininject

import "golang.org/x/sys/windows"

const (
	mapVKToVSC   = 0
	mapVKToVSCEx = 4
)

var (
	procVkKeyScanExW     = user32.NewProc("VkKeyScanExW")
	procMapVirtualKeyExW = user32.NewProc("MapVirtualKeyExW")
	procGetKeyState      = user32.NewProc("GetKeyState")

	strokeCache layoutCache
)

// beginTextLayout refreshes the active layout once per text command and
// returns the current CapsLock state. GetKeyboardLayout(tid) is checked on
// every batch so a layout switch on the same foreground window invalidates
// cached strokes; GetWindowThreadProcessId runs only when the window changes.
func beginTextLayout() bool {
	cachedHwnd, cachedTid := strokeCache.foregroundThread()

	hwnd := windows.GetForegroundWindow()
	tid := cachedTid
	if uintptr(hwnd) != cachedHwnd || tid == 0 {
		tid = 0
		if hwnd != 0 {
			if t, err := windows.GetWindowThreadProcessId(hwnd, nil); err == nil {
				tid = t
			}
		}
	}
	var hkl windows.Handle
	if tid != 0 {
		hkl = windows.GetKeyboardLayout(tid)
	}
	if hkl == 0 {
		hkl = windows.GetKeyboardLayout(0)
	}
	strokeCache.updateLayout(uintptr(hwnd), tid, uintptr(hkl))
	return capsLockOn()
}

func capsLockOn() bool { return keyState(windows.VK_CAPITAL)&1 != 0 }

func keyState(vk uint16) int16 {
	r, _, _ := procGetKeyState.Call(uintptr(vk))
	return int16(r)
}

// strokeForRune resolves a printable rune to a physical key on the active
// Windows keyboard layout, using the (HKL, rune) cache. VkKeyScanExW supplies
// the virtual key and Shift state; MapVirtualKeyExW supplies the hardware scan
// code. Keys requiring Ctrl/Alt (AltGr) are rejected so text injection never
// injects shortcut modifiers that would break IME composition.
func strokeForRune(r rune, caps bool) (keyStroke, bool) {
	if r < 0 || r > 0xffff {
		return keyStroke{}, false
	}
	return strokeCache.resolve(r, caps, resolveStrokeOnWindows)
}

func resolveStrokeOnWindows(r rune, hkl uintptr) strokeEntry {
	res, _, _ := procVkKeyScanExW.Call(uintptr(uint16(r)), hkl)
	code := int16(res)
	if code != -1 {
		vk := byte(code)
		shiftState := byte(uint16(code) >> 8)
		// Reject Ctrl/Alt (AltGr) combinations: injecting shortcut modifiers
		// as text would disturb IME state. Let the Alt-code fallback type them.
		if shiftState&^1 != 0 {
			return strokeEntry{}
		}
		vsc, _, _ := procMapVirtualKeyExW.Call(uintptr(vk), mapVKToVSC, hkl)
		if scan := uint16(vsc) & 0xff; scan != 0 {
			extRes, _, _ := procMapVirtualKeyExW.Call(uintptr(vk), mapVKToVSCEx, hkl)
			return strokeEntry{
				scan:     scan,
				extended: uint16(extRes)&0xff00 == 0xe000,
				shift:    shiftState&1 != 0,
				// VkKeyScanEx ignores CapsLock; Windows flips letter case when
				// CapsLock is on, so invert Shift for letters at lookup time.
				capsSens: vk >= 'A' && vk <= 'Z',
				ok:       true,
			}
		}
		return strokeEntry{}
	}
	// Layout has no key for this rune; US-ASCII still has a fixed hardware
	// position that IMEs on US-style layouts can consume.
	if a, ok := ansiStroke(r); ok {
		return strokeEntry{
			scan:     a.scan,
			shift:    a.shift,
			extended: a.extended,
			capsSens: (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'),
			ok:       true,
		}
	}
	return strokeEntry{}
}
