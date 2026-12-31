//go:build darwin && cgo

package hotkey

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation -framework Carbon
#include "hotkey_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
)

// osInstallCarbonHandler installs the Carbon event handler that receives
// kEventHotKeyPressed for every hotkey registered by this process.
func osInstallCarbonHandler() error {
	if st := int(C.li_hotkey_install_handler()); st != 0 {
		return fmt.Errorf("InstallEventHandler failed (OSStatus %d)", st)
	}
	return nil
}

func osCarbonRegister(code uint16, mods uint32, id uint32) (uintptr, int32) {
	var ref C.uintptr_t
	st := C.li_hotkey_register(C.uint32_t(code), C.uint32_t(mods), C.uint32_t(id), &ref)
	return uintptr(ref), int32(st)
}

func osCarbonUnregister(ref uintptr) int32 {
	return int32(C.li_hotkey_unregister(C.uintptr_t(ref)))
}

func osSecureInputEnabled() bool {
	return C.li_hotkey_secure_input() != 0
}

// osTapRun creates the session-level CGEventTap (active first so matched
// chords can be suppressed, then listen-only when Accessibility is missing)
// and pumps its run loop until stop is closed. setup receives exactly one
// tapSetup; exited is closed once the tap has been torn down.
func osTapRun(stop <-chan struct{}, setup chan<- tapSetup, exited chan<- struct{}) {
	go func() {
		defer close(exited)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		tap := C.li_hotkey_tap_create(0)
		mode := "active"
		if tap == 0 {
			tap = C.li_hotkey_tap_create(1)
			mode = "listen-only"
		}
		if tap == 0 {
			setup <- tapSetup{err: errors.New("CGEventTapCreate failed (Accessibility or Input Monitoring permission missing)")}
			return
		}
		source := C.li_hotkey_tap_source(tap)
		if source == 0 {
			C.li_hotkey_tap_dispose(tap)
			setup <- tapSetup{err: errors.New("CFMachPortCreateRunLoopSource failed")}
			return
		}
		rl := C.li_hotkey_runloop_add_source(source)
		C.li_hotkey_tap_enable(tap, 1)
		setup <- tapSetup{mode: mode}

	loop:
		for {
			select {
			case <-stop:
				break loop
			default:
			}
			C.li_hotkey_runloop_run_step(0.05)
		}
		C.li_hotkey_tap_enable(tap, 0)
		C.li_hotkey_runloop_remove_source(rl, source)
		C.li_hotkey_source_dispose(source)
		C.li_hotkey_tap_dispose(tap)
	}()
}

//export goHotkeyCarbon
func goHotkeyCarbon(id C.uint32_t) {
	m := activeManager.Load()
	if m == nil {
		return
	}
	m.dispatchCarbon(uint32(id))
}

//export goHotkeyTapKey
func goHotkeyTapKey(code C.uint32_t, flags C.uint64_t, autorepeat C.uint32_t) C.int32_t {
	m := activeManager.Load()
	if m == nil {
		return 0
	}
	if m.dispatchTap(uint16(code), uint64(flags), uint32(autorepeat)) {
		return 1
	}
	return 0
}

//export goHotkeyTapDisabled
func goHotkeyTapDisabled(typ C.uint32_t) {
	m := activeManager.Load()
	if m == nil {
		return
	}
	m.tapDisabled(uint32(typ))
}
