//go:build darwin && cgo

// Package capture reads keyboard, mouse and trackpad events on macOS with a
// CGEventTap and offers the permission checks and cursor locking that go with
// it. It only builds on macOS with cgo enabled.
package capture

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation -framework CoreGraphics
#include "tap_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"laninput/internal/protocol"
)

// Permissions is the macOS TCC state relevant to event capture.
type Permissions struct {
	// Accessibility allows creating an active event tap that can suppress
	// and modify events.
	Accessibility bool `json:"accessibility"`
	// ListenEvents is Input Monitoring: permission to observe keyboard input.
	ListenEvents bool `json:"listenEvents"`
	// PostEvents is permission to synthesize events (not required for capture).
	PostEvents bool `json:"postEvents"`
}

// Ready reports whether both permissions required for an active tap are set.
func (p Permissions) Ready() bool { return p.Accessibility && p.ListenEvents }

// CheckPermissions reads the current TCC state without prompting.
func CheckPermissions() Permissions {
	return Permissions{
		Accessibility: C.li_ax_trusted() != 0,
		ListenEvents:  C.li_listen_preflight() != 0,
		PostEvents:    C.li_post_preflight() != 0,
	}
}

// PromptAccessibility asks macOS to show the Accessibility prompt (when not
// already granted) and returns the resulting permission state.
func PromptAccessibility() Permissions {
	C.li_ax_prompt()
	return CheckPermissions()
}

// RequestListenEvents asks macOS for Input Monitoring access and returns the
// resulting permission state.
func RequestListenEvents() Permissions {
	C.li_listen_request()
	return CheckPermissions()
}

// SettingsURL returns the System Settings deep link for a permission pane.
// which is "accessibility", "listen" or "" for the Privacy root.
func SettingsURL(which string) string {
	switch which {
	case "accessibility":
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	case "listen":
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent"
	default:
		return "x-apple.systempreferences:com.apple.preference.security?Privacy"
	}
}

// Displays returns the active displays in global display coordinates (points,
// origin at the main display's top-left corner). Scale is the backing pixel
// ratio (2 for Retina displays).
func Displays() []protocol.Display {
	var raw [protocol.MaxDisplays]C.li_display
	n := int(C.li_displays(&raw[0], C.int(len(raw))))
	if n <= 0 {
		return nil
	}
	out := make([]protocol.Display, 0, n)
	for i := 0; i < n; i++ {
		d := raw[i]
		scale := 0.0
		if d.width > 0 && d.pixel_width > 0 {
			scale = float64(d.pixel_width) / float64(d.width)
		}
		out = append(out, protocol.Display{
			ID:      strconv.FormatUint(uint64(d.display_id), 10),
			X:       int(d.x),
			Y:       int(d.y),
			Width:   int(d.width),
			Height:  int(d.height),
			Scale:   scale,
			Primary: d.is_main != 0,
		})
	}
	return out
}

// activeDisplayCount returns CGGetActiveDisplayList's display count, or -1 when
// the Quartz call itself fails. It returns 0 on a sleeping display or headless
// session even though a physical panel may still be attached.
func activeDisplayCount() int {
	var count C.uint32_t
	if C.CGGetActiveDisplayList(32, nil, &count) != C.kCGErrorSuccess {
		return -1
	}
	return int(count)
}

// CursorLocation returns the pointer position in global display coordinates.
// ok is false when macOS did not provide a location.
func CursorLocation() (x, y float64, ok bool) {
	var cx, cy C.double
	if C.li_cursor_location(&cx, &cy) == 0 {
		return 0, 0, false
	}
	return float64(cx), float64(cy), true
}

// WarpCursor moves the pointer to a global display coordinate without
// generating mouse events.
func WarpCursor(x, y float64) {
	C.li_cursor_warp(C.double(x), C.double(y))
}

// Event is one captured input event plus the pointer's position in global
// display coordinates for mouse events.
type Event struct {
	Input     protocol.InputEvent
	CursorX   float64
	CursorY   float64
	HasCursor bool
}

// EventHandler receives every captured event. It runs on the event tap thread
// and must return quickly (enqueue, do not perform network I/O). It returns
// true to suppress local delivery of the event and false to pass it through to
// local applications.
type EventHandler func(Event) bool

// Tap is a running CGEventTap that suppresses local event delivery unless
// pass-through is enabled.
type Tap struct {
	handler     EventHandler
	stopFlag    atomic.Bool
	passThrough atomic.Bool
	done        chan struct{}

	mu           sync.Mutex
	tap          C.CFMachPortRef
	source       C.CFRunLoopSourceRef
	runLoop      C.CFRunLoopRef
	cursorLocked bool
	cursorMu     sync.Mutex

	prevFlags uint64 // only touched on the tap thread
}

var (
	activeMu  sync.RWMutex
	activeTap *Tap
)

// macOS virtual key codes (from HIToolbox Events.h).
const (
	kVK_ANSI_A              = 0x00
	kVK_ANSI_S              = 0x01
	kVK_ANSI_D              = 0x02
	kVK_ANSI_F              = 0x03
	kVK_ANSI_H              = 0x04
	kVK_ANSI_G              = 0x05
	kVK_ANSI_Z              = 0x06
	kVK_ANSI_X              = 0x07
	kVK_ANSI_C              = 0x08
	kVK_ANSI_V              = 0x09
	kVK_ANSI_B              = 0x0B
	kVK_ANSI_Q              = 0x0C
	kVK_ANSI_W              = 0x0D
	kVK_ANSI_E              = 0x0E
	kVK_ANSI_R              = 0x0F
	kVK_ANSI_Y              = 0x10
	kVK_ANSI_T              = 0x11
	kVK_ANSI_1              = 0x12
	kVK_ANSI_2              = 0x13
	kVK_ANSI_3              = 0x14
	kVK_ANSI_4              = 0x15
	kVK_ANSI_6              = 0x16
	kVK_ANSI_5              = 0x17
	kVK_ANSI_Equal          = 0x18
	kVK_ANSI_9              = 0x19
	kVK_ANSI_7              = 0x1A
	kVK_ANSI_Minus          = 0x1B
	kVK_ANSI_8              = 0x1C
	kVK_ANSI_0              = 0x1D
	kVK_ANSI_RightBracket   = 0x1E
	kVK_ANSI_O              = 0x1F
	kVK_ANSI_U              = 0x20
	kVK_ANSI_LeftBracket    = 0x21
	kVK_ANSI_I              = 0x22
	kVK_ANSI_P              = 0x23
	kVK_ANSI_Return         = 0x24
	kVK_ANSI_L              = 0x25
	kVK_ANSI_J              = 0x26
	kVK_ANSI_Quote          = 0x27
	kVK_ANSI_K              = 0x28
	kVK_ANSI_Semicolon      = 0x29
	kVK_ANSI_Backslash      = 0x2A
	kVK_ANSI_Comma          = 0x2B
	kVK_ANSI_Slash          = 0x2C
	kVK_ANSI_N              = 0x2D
	kVK_ANSI_M              = 0x2E
	kVK_ANSI_Period         = 0x2F
	kVK_ANSI_Grave          = 0x32
	kVK_ANSI_KeypadDecimal  = 0x41
	kVK_ANSI_KeypadMultiply = 0x43
	kVK_ANSI_KeypadPlus     = 0x45
	kVK_ANSI_KeypadClear    = 0x47
	kVK_ANSI_KeypadDivide   = 0x4B
	kVK_ANSI_KeypadEnter    = 0x4C
	kVK_ANSI_KeypadMinus    = 0x4E
	kVK_ANSI_KeypadEquals   = 0x51
	kVK_ANSI_Keypad0        = 0x52
	kVK_ANSI_Keypad1        = 0x53
	kVK_ANSI_Keypad2        = 0x54
	kVK_ANSI_Keypad3        = 0x55
	kVK_ANSI_Keypad4        = 0x56
	kVK_ANSI_Keypad5        = 0x57
	kVK_ANSI_Keypad6        = 0x58
	kVK_ANSI_Keypad7        = 0x59
	kVK_ANSI_Keypad8        = 0x5B
	kVK_ANSI_Keypad9        = 0x5C
	kVK_F1                  = 0x7A
	kVK_F2                  = 0x78
	kVK_F3                  = 0x63
	kVK_F4                  = 0x76
	kVK_F5                  = 0x60
	kVK_F6                  = 0x61
	kVK_F7                  = 0x62
	kVK_F8                  = 0x64
	kVK_F9                  = 0x65
	kVK_F10                 = 0x6D
	kVK_F11                 = 0x67
	kVK_F12                 = 0x6F
	kVK_F13                 = 0x69
	kVK_F14                 = 0x6B
	kVK_F15                 = 0x71
	kVK_F16                 = 0x6A
	kVK_F17                 = 0x40
	kVK_F18                 = 0x4F
	kVK_F19                 = 0x50
	kVK_F20                 = 0x5A
	kVK_Help                = 0x72
	kVK_Home                = 0x73
	kVK_PageUp              = 0x74
	kVK_ForwardDelete       = 0x75
	kVK_End                 = 0x77
	kVK_PageDown            = 0x79
	kVK_LeftArrow           = 0x7B
	kVK_RightArrow          = 0x7C
	kVK_DownArrow           = 0x7D
	kVK_UpArrow             = 0x7E
	kVK_Tab                 = 0x30
	kVK_Space               = 0x31
	kVK_Delete              = 0x33
	kVK_Escape              = 0x35
	kVK_RightCommand        = 0x36
	kVK_Command             = 0x37
	kVK_Shift               = 0x38
	kVK_CapsLock            = 0x39
	kVK_Option              = 0x3A
	kVK_Control             = 0x3B
	kVK_RightShift          = 0x3C
	kVK_RightOption         = 0x3D
	kVK_RightControl        = 0x3E
	kVK_Function            = 0x3F
	kVK_ANSI_Insert         = 0x72 // Help key position; best-effort Insert
)

// CGEventType values.
const (
	cgEventLeftMouseDown     = 1
	cgEventLeftMouseUp       = 2
	cgEventRightMouseDown    = 3
	cgEventRightMouseUp      = 4
	cgEventMouseMoved        = 5
	cgEventLeftMouseDragged  = 6
	cgEventRightMouseDragged = 7
	cgEventKeyDown           = 10
	cgEventKeyUp             = 11
	cgEventFlagsChanged      = 12
	cgEventScrollWheel       = 22
	cgEventOtherMouseDown    = 25
	cgEventOtherMouseUp      = 26
	cgEventOtherMouseDragged = 27
	cgEventGesture           = 29 // undocumented gesture event (pinch/rotate)
)

// HID subtypes carried in a gesture event's subtype field.
const (
	cgGestureHIDZoom = 8 // kIOHIDEventTypeZoom (pinch)
)

// CGEventFlags bits used by the capture layer.
const (
	cgFlagAlphaShift  = 0x00010000 // Caps Lock
	cgFlagShift       = 0x00020000
	cgFlagControl     = 0x00040000
	cgFlagAlternate   = 0x00080000
	cgFlagCommand     = 0x00100000
	cgFlagNumericPad  = 0x00200000
	cgFlagSecondaryFn = 0x00800000
)

// pixelsPerDetent converts trackpad pixel scrolling to wheel detents. Windows
// expects 120 units per detent; the injector multiplies detents by 120.
const pixelsPerDetent = 24.0

// portableKey maps a macOS virtual key code to a portable protocol key.
func portableKey(code uint16) protocol.Key {
	switch code {
	case kVK_ANSI_A:
		return protocol.KeyA
	case kVK_ANSI_S:
		return protocol.KeyS
	case kVK_ANSI_D:
		return protocol.KeyD
	case kVK_ANSI_F:
		return protocol.KeyF
	case kVK_ANSI_H:
		return protocol.KeyH
	case kVK_ANSI_G:
		return protocol.KeyG
	case kVK_ANSI_Z:
		return protocol.KeyZ
	case kVK_ANSI_X:
		return protocol.KeyX
	case kVK_ANSI_C:
		return protocol.KeyC
	case kVK_ANSI_V:
		return protocol.KeyV
	case kVK_ANSI_B:
		return protocol.KeyB
	case kVK_ANSI_Q:
		return protocol.KeyQ
	case kVK_ANSI_W:
		return protocol.KeyW
	case kVK_ANSI_E:
		return protocol.KeyE
	case kVK_ANSI_R:
		return protocol.KeyR
	case kVK_ANSI_Y:
		return protocol.KeyY
	case kVK_ANSI_T:
		return protocol.KeyT
	case kVK_ANSI_1:
		return protocol.Key1
	case kVK_ANSI_2:
		return protocol.Key2
	case kVK_ANSI_3:
		return protocol.Key3
	case kVK_ANSI_4:
		return protocol.Key4
	case kVK_ANSI_5:
		return protocol.Key5
	case kVK_ANSI_6:
		return protocol.Key6
	case kVK_ANSI_7:
		return protocol.Key7
	case kVK_ANSI_8:
		return protocol.Key8
	case kVK_ANSI_9:
		return protocol.Key9
	case kVK_ANSI_0:
		return protocol.Key0
	case kVK_ANSI_O:
		return protocol.KeyO
	case kVK_ANSI_U:
		return protocol.KeyU
	case kVK_ANSI_I:
		return protocol.KeyI
	case kVK_ANSI_P:
		return protocol.KeyP
	case kVK_ANSI_L:
		return protocol.KeyL
	case kVK_ANSI_J:
		return protocol.KeyJ
	case kVK_ANSI_K:
		return protocol.KeyK
	case kVK_ANSI_N:
		return protocol.KeyN
	case kVK_ANSI_M:
		return protocol.KeyM
	case kVK_ANSI_Return:
		return protocol.KeyReturn
	case kVK_ANSI_Equal:
		return protocol.KeyEqual
	case kVK_ANSI_Minus:
		return protocol.KeyMinus
	case kVK_ANSI_RightBracket:
		return protocol.KeyRightBracket
	case kVK_ANSI_LeftBracket:
		return protocol.KeyLeftBracket
	case kVK_ANSI_Quote:
		return protocol.KeyQuote
	case kVK_ANSI_Semicolon:
		return protocol.KeySemicolon
	case kVK_ANSI_Backslash:
		return protocol.KeyBackslash
	case kVK_ANSI_Comma:
		return protocol.KeyComma
	case kVK_ANSI_Slash:
		return protocol.KeySlash
	case kVK_ANSI_Period:
		return protocol.KeyPeriod
	case kVK_ANSI_Grave:
		return protocol.KeyGrave
	case kVK_ANSI_KeypadDecimal:
		return protocol.KeyNumpadDecimal
	case kVK_ANSI_KeypadMultiply:
		return protocol.KeyNumpadMultiply
	case kVK_ANSI_KeypadPlus:
		return protocol.KeyNumpadAdd
	case kVK_ANSI_KeypadDivide:
		return protocol.KeyNumpadDivide
	case kVK_ANSI_KeypadEnter:
		return protocol.KeyNumpadEnter
	case kVK_ANSI_KeypadMinus:
		return protocol.KeyNumpadSubtract
	case kVK_ANSI_KeypadEquals:
		return protocol.KeyEqual
	case kVK_ANSI_Keypad0:
		return protocol.KeyNumpad0
	case kVK_ANSI_Keypad1:
		return protocol.KeyNumpad1
	case kVK_ANSI_Keypad2:
		return protocol.KeyNumpad2
	case kVK_ANSI_Keypad3:
		return protocol.KeyNumpad3
	case kVK_ANSI_Keypad4:
		return protocol.KeyNumpad4
	case kVK_ANSI_Keypad5:
		return protocol.KeyNumpad5
	case kVK_ANSI_Keypad6:
		return protocol.KeyNumpad6
	case kVK_ANSI_Keypad7:
		return protocol.KeyNumpad7
	case kVK_ANSI_Keypad8:
		return protocol.KeyNumpad8
	case kVK_ANSI_Keypad9:
		return protocol.KeyNumpad9
	case kVK_F1:
		return protocol.KeyF1
	case kVK_F2:
		return protocol.KeyF2
	case kVK_F3:
		return protocol.KeyF3
	case kVK_F4:
		return protocol.KeyF4
	case kVK_F5:
		return protocol.KeyF5
	case kVK_F6:
		return protocol.KeyF6
	case kVK_F7:
		return protocol.KeyF7
	case kVK_F8:
		return protocol.KeyF8
	case kVK_F9:
		return protocol.KeyF9
	case kVK_F10:
		return protocol.KeyF10
	case kVK_F11:
		return protocol.KeyF11
	case kVK_F12:
		return protocol.KeyF12
	case kVK_F13:
		return protocol.KeyF13
	case kVK_F14:
		return protocol.KeyF14
	case kVK_F15:
		return protocol.KeyF15
	case kVK_F16:
		return protocol.KeyF16
	case kVK_F17:
		return protocol.KeyF17
	case kVK_F18:
		return protocol.KeyF18
	case kVK_F19:
		return protocol.KeyF19
	case kVK_F20:
		return protocol.KeyF20
	case kVK_Help:
		return protocol.KeyInsert
	case kVK_Home:
		return protocol.KeyHome
	case kVK_PageUp:
		return protocol.KeyPageUp
	case kVK_ForwardDelete:
		return protocol.KeyDelete
	case kVK_End:
		return protocol.KeyEnd
	case kVK_PageDown:
		return protocol.KeyPageDown
	case kVK_LeftArrow:
		return protocol.KeyLeft
	case kVK_RightArrow:
		return protocol.KeyRight
	case kVK_DownArrow:
		return protocol.KeyDown
	case kVK_UpArrow:
		return protocol.KeyUp
	case kVK_Tab:
		return protocol.KeyTab
	case kVK_Space:
		return protocol.KeySpace
	case kVK_Delete:
		return protocol.KeyBackspace
	case kVK_Escape:
		return protocol.KeyEscape
	}
	return protocol.KeyUnknown
}

// modifierKey maps a macOS modifier keycode to its portable modifier key.
func modifierKey(code uint16) protocol.Key {
	switch code {
	case kVK_Shift:
		return protocol.KeyLeftShift
	case kVK_RightShift:
		return protocol.KeyRightShift
	case kVK_Control:
		return protocol.KeyLeftCtrl
	case kVK_RightControl:
		return protocol.KeyRightCtrl
	case kVK_Option:
		return protocol.KeyLeftAlt
	case kVK_RightOption:
		return protocol.KeyRightAlt
	case kVK_Command:
		return protocol.KeyLeftMeta
	case kVK_RightCommand:
		return protocol.KeyRightMeta
	case kVK_Function:
		return protocol.KeyFn
	case kVK_CapsLock:
		return protocol.KeyCapsLock
	}
	return protocol.KeyUnknown
}

// modifierFlag returns the CGEventFlags bit that tracks a portable modifier.
func modifierFlag(k protocol.Key) uint64 {
	switch k {
	case protocol.KeyLeftShift, protocol.KeyRightShift:
		return cgFlagShift
	case protocol.KeyLeftCtrl, protocol.KeyRightCtrl:
		return cgFlagControl
	case protocol.KeyLeftAlt, protocol.KeyRightAlt:
		return cgFlagAlternate
	case protocol.KeyLeftMeta, protocol.KeyRightMeta:
		return cgFlagCommand
	case protocol.KeyFn:
		return cgFlagSecondaryFn
	case protocol.KeyCapsLock:
		return cgFlagAlphaShift
	}
	return 0
}

// modsFromFlags converts a CGEventFlags snapshot into protocol.Mods.
func modsFromFlags(flags uint64) protocol.Mods {
	var m protocol.Mods
	if flags&cgFlagShift != 0 {
		m |= protocol.ModShift
	}
	if flags&cgFlagControl != 0 {
		m |= protocol.ModCtrl
	}
	if flags&cgFlagAlternate != 0 {
		m |= protocol.ModAlt
	}
	if flags&cgFlagCommand != 0 {
		m |= protocol.ModMeta
	}
	if flags&cgFlagAlphaShift != 0 {
		m |= protocol.ModCapsLock
	}
	if flags&cgFlagSecondaryFn != 0 {
		m |= protocol.ModFn
	}
	if flags&cgFlagNumericPad != 0 {
		m |= protocol.ModNumpad
	}
	return m
}

// mouseButtonFromEvent maps macOS button numbers to protocol mouse buttons.
// Button 0 is left, 1 right, 2 middle, 3 and 4 the extra side buttons.
func mouseButtonFromEvent(cgType uint32, button uint16) (uint16, bool) {
	switch cgType {
	case cgEventLeftMouseDown, cgEventLeftMouseUp:
		return protocol.ButtonLeft, true
	case cgEventRightMouseDown, cgEventRightMouseUp:
		return protocol.ButtonRight, true
	case cgEventOtherMouseDown, cgEventOtherMouseUp:
		switch button {
		case 2:
			return protocol.ButtonMiddle, true
		case 3:
			return protocol.ButtonBack, true
		case 4:
			return protocol.ButtonForward, true
		}
	}
	return 0, false
}

// printableText converts UTF-16 units from CGEventKeyboardGetUnicodeString to
// a printable string accepted by protocol.InputEvent. Control characters and
// macOS function-key private-use sentinels (U+F700..U+F8FF) are dropped, and
// length is capped at MaxTextBytes on a rune boundary.
func printableText(units []uint16) string {
	if len(units) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range utf16.Decode(units) {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0xfffd || (r >= 0xf700 && r <= 0xf8ff) {
			continue
		}
		n := len(string(r))
		if b.Len()+n > protocol.MaxTextBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func eventTapError(p Permissions) error {
	var missing []string
	if !p.Accessibility {
		missing = append(missing, "Accessibility (辅助功能)")
	}
	if !p.ListenEvents {
		missing = append(missing, "Input Monitoring (输入监控)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("capture: missing macOS permission: %s", strings.Join(missing, ", "))
	}
	return errors.New("capture: CGEventTapCreate failed (Accessibility/Input Monitoring denied by macOS?)")
}

// StartTap creates an active CGEventTap and starts its run loop on a dedicated
// OS thread. While running, matching events are suppressed locally and passed
// to handler. The caller must call Stop.
func StartTap(handler EventHandler) (*Tap, error) {
	if handler == nil {
		return nil, errors.New("capture: nil event handler")
	}
	if perms := CheckPermissions(); !perms.Ready() {
		return nil, eventTapError(perms)
	}
	t := &Tap{handler: handler, done: make(chan struct{})}
	setup := make(chan error, 1)
	go t.run(setup)
	if err := <-setup; err != nil {
		return nil, err
	}
	return t, nil
}

func (t *Tap) run(setup chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	tap := C.li_tap_create()
	if tap == 0 {
		setup <- eventTapError(CheckPermissions())
		return
	}
	source := C.li_tap_source(tap)
	if source == 0 {
		C.li_tap_dispose(tap)
		setup <- errors.New("capture: CFRunLoopSource creation failed")
		return
	}
	runLoop := C.li_runloop_add_source(source)

	t.mu.Lock()
	t.tap, t.source, t.runLoop = tap, source, runLoop
	t.mu.Unlock()
	activeMu.Lock()
	activeTap = t
	activeMu.Unlock()

	C.li_tap_enable(tap, 1)
	setup <- nil

	// Process events in short run-loop slices so Stop can be observed without
	// stopping the run loop from another thread.
	for !t.stopFlag.Load() {
		C.li_runloop_run_step(0.05)
	}

	C.li_tap_enable(tap, 0)
	activeMu.Lock()
	if activeTap == t {
		activeTap = nil
	}
	activeMu.Unlock()
	C.li_runloop_remove_source(runLoop, source)
	C.li_source_dispose(source)
	C.li_tap_dispose(tap)
	close(t.done)
}

// Stop disables the tap, restores the local cursor and waits for the tap
// thread to exit. Stop is idempotent.
func (t *Tap) Stop() {
	if t == nil {
		return
	}
	if t.stopFlag.CompareAndSwap(false, true) {
		<-t.done
	}
	t.UnlockCursor()
}

// LockCursor hides the local pointer and detaches it from mouse movement. Call
// it after the tap is running and events are being forwarded.
func (t *Tap) LockCursor() {
	if t == nil {
		return
	}
	t.cursorMu.Lock()
	defer t.cursorMu.Unlock()
	if t.cursorLocked {
		return
	}
	C.li_cursor_lock()
	t.cursorLocked = true
}

// UnlockCursor restores the pointer and cursor association. Idempotent.
func (t *Tap) UnlockCursor() {
	if t == nil {
		return
	}
	t.cursorMu.Lock()
	defer t.cursorMu.Unlock()
	if !t.cursorLocked {
		return
	}
	C.li_cursor_unlock()
	t.cursorLocked = false
}

// SetPassThrough controls whether captured events are delivered to local
// applications (true) or suppressed (false, the default). The edge-switching
// state machine enables pass-through while the pointer is on the local desktop.
func (t *Tap) SetPassThrough(pass bool) {
	if t == nil {
		return
	}
	t.passThrough.Store(pass)
}

//export goTapCallback
func goTapCallback(proxy C.uintptr_t, typ C.uint32_t, event C.uintptr_t, refcon C.uintptr_t) C.int {
	activeMu.RLock()
	t := activeTap
	activeMu.RUnlock()
	if t == nil || t.stopFlag.Load() {
		return 1
	}
	if t.handleRaw(uint32(typ), uintptr(event)) {
		return 1
	}
	return 0
}

// flagsChangedEvents converts a modifier flag transition into protocol key
// events. Ordinary modifiers track hold/release state. macOS reports CapsLock
// as a toggled flag rather than a held key, so each CapsLock flag change is a
// complete physical press: emit a down/up tap so Windows toggles CapsLock once
// per press in both directions.
func flagsChangedEvents(k protocol.Key, nowDown, wasDown bool, mods protocol.Mods, ts int64) []protocol.InputEvent {
	if k == protocol.KeyUnknown || nowDown == wasDown {
		return nil
	}
	ev := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(k), Mods: mods, TimestampUs: ts}
	if k == protocol.KeyCapsLock {
		up := ev
		up.Kind = protocol.KindKeyUp
		return []protocol.InputEvent{ev, up}
	}
	if !nowDown {
		ev.Kind = protocol.KindKeyUp
	}
	return []protocol.InputEvent{ev}
}

// zoomEvent converts a CGEvent gesture sample into a protocol zoom event.
// Only pinch (zoom) gestures are forwarded; rotate and smart-zoom gestures are
// ignored. The magnification delta is clamped so one event cannot produce an
// unbounded zoom burst.
func zoomEvent(subtype uint32, value float64, mods protocol.Mods, ts int64) (protocol.InputEvent, bool) {
	if subtype != cgGestureHIDZoom {
		return protocol.InputEvent{}, false
	}
	delta := protocol.ClampZoomDelta(float32(value))
	if delta == 0 {
		return protocol.InputEvent{}, false
	}
	return protocol.InputEvent{Kind: protocol.KindZoom, Mods: mods, Y: delta, TimestampUs: ts}, true
}

// handleRaw converts one raw CGEvent into protocol events and reports whether
// the underlying event should be suppressed (true) or passed through (false).
func (t *Tap) handleRaw(typ uint32, event uintptr) bool {
	var raw C.li_raw_event
	C.li_read_raw(C.uintptr_t(event), C.uint32_t(typ), &raw)
	cgType := uint32(raw.etype)
	flags := uint64(raw.flags)
	mods := modsFromFlags(flags)
	ts := time.Now().UnixMicro()
	keycode := uint16(raw.keycode)

	emit := func(ev protocol.InputEvent) bool {
		return t.handler(Event{
			Input:     ev,
			CursorX:   float64(raw.cursor_x),
			CursorY:   float64(raw.cursor_y),
			HasCursor: raw.has_cursor != 0,
		})
	}
	// Events that map to no protocol event are still suppressed while remote
	// control owns input, but pass through on the local desktop.
	drop := func() bool { return !t.passThrough.Load() }

	switch cgType {
	case cgEventKeyDown:
		k := portableKey(keycode)
		ev := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(k), Mods: mods, TimestampUs: ts}
		// Text is only attached when no shortcut modifier is held; with
		// Control/Alt/Command the physical key is sent so Windows shortcuts work.
		if !mods.Has(protocol.ModCtrl) && !mods.Has(protocol.ModAlt) && !mods.Has(protocol.ModMeta) {
			n := int(raw.text_len)
			if n > 8 {
				n = 8
			}
			var units [8]uint16
			for i := 0; i < n; i++ {
				units[i] = uint16(raw.text[i])
			}
			ev.Text = printableText(units[:n])
		}
		return emit(ev)

	case cgEventKeyUp:
		k := portableKey(keycode)
		ev := protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(k), Mods: mods, TimestampUs: ts}
		return emit(ev)

	case cgEventFlagsChanged:
		k := modifierKey(keycode)
		if k == protocol.KeyUnknown {
			t.prevFlags = flags
			return drop()
		}
		mask := modifierFlag(k)
		nowDown := flags&mask != 0
		wasDown := t.prevFlags&mask != 0
		t.prevFlags = flags
		evs := flagsChangedEvents(k, nowDown, wasDown, mods, ts)
		if len(evs) == 0 {
			return drop()
		}
		suppress := false
		for _, ev := range evs {
			if emit(ev) {
				suppress = true
			}
		}
		return suppress

	case cgEventMouseMoved, cgEventLeftMouseDragged, cgEventRightMouseDragged, cgEventOtherMouseDragged:
		dx, dy := float32(raw.delta_x), float32(raw.delta_y)
		if dx == 0 && dy == 0 {
			return drop()
		}
		return emit(protocol.InputEvent{Kind: protocol.KindMouseMove, Mods: mods, X: dx, Y: dy, TimestampUs: ts})

	case cgEventLeftMouseDown, cgEventRightMouseDown, cgEventOtherMouseDown:
		if btn, ok := mouseButtonFromEvent(cgType, uint16(raw.button)); ok {
			return emit(protocol.InputEvent{Kind: protocol.KindMouseDown, Code: btn, Mods: mods, TimestampUs: ts})
		}
		return drop()

	case cgEventLeftMouseUp, cgEventRightMouseUp, cgEventOtherMouseUp:
		if btn, ok := mouseButtonFromEvent(cgType, uint16(raw.button)); ok {
			return emit(protocol.InputEvent{Kind: protocol.KindMouseUp, Code: btn, Mods: mods, TimestampUs: ts})
		}
		return drop()

	case cgEventScrollWheel:
		ev := protocol.InputEvent{Kind: protocol.KindScroll, Mods: mods, TimestampUs: ts}
		if raw.continuous != 0 {
			ev.Flags = protocol.FlagPreciseScroll
			ev.X = float32(raw.point_x / pixelsPerDetent)
			ev.Y = float32(raw.point_y / pixelsPerDetent)
		} else {
			ev.X = float32(raw.line_x)
			ev.Y = float32(raw.line_y)
		}
		if ev.X != 0 || ev.Y != 0 {
			return emit(ev)
		}
		return drop()

	case cgEventGesture:
		if ev, ok := zoomEvent(uint32(raw.gesture_subtype), float64(raw.gesture_value), mods, ts); ok {
			return emit(ev)
		}
		return drop()
	}
	return drop()
}
