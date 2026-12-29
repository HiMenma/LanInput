//go:build windows

package wininject

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"laninput/internal/protocol"
)

// Windows SendInput constants.
const (
	inputMouse = 0
	inputKeybd = 1

	keyEventExtended = 0x0001
	keyEventKeyUp    = 0x0002
	keyEventScanCode = 0x0008
	keyEventUnicode  = 0x0004

	mouseEventMove        = 0x0001
	mouseEventLeftDown    = 0x0002
	mouseEventLeftUp      = 0x0004
	mouseEventRightDn     = 0x0008
	mouseEventRightUp     = 0x0010
	mouseEventMidDown     = 0x0020
	mouseEventMidUp       = 0x0040
	mouseEventXDown       = 0x0080
	mouseEventXUp         = 0x0100
	mouseEventWheel       = 0x0800
	mouseEventHWheel      = 0x1000
	mouseEventVirtualDesk = 0x4000
	mouseEventAbsolute    = 0x8000
	xButton1              = 0x0001
	xButton2              = 0x0002

	desktopReadObjects  = 0x0001
	desktopWriteObjects = 0x0080
	desktopSwitch       = 0x0100
	desktopGenericAll   = 0x10000000

	uoiName = 2
)

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	procSendInput          = user32.NewProc("SendInput")
	procOpenInputDesktop   = user32.NewProc("OpenInputDesktop")
	procGetThreadDesktop   = user32.NewProc("GetThreadDesktop")
	procSetThreadDesktop   = user32.NewProc("SetThreadDesktop")
	procGetUserObjectInfoW = user32.NewProc("GetUserObjectInformationW")
	procCloseDesktop       = user32.NewProc("CloseDesktop")
	errSendInputNoEvents   = errors.New("wininject: SendInput sent no events")
)

// winInput mirrors the 64-bit Windows INPUT structure: a type tag followed by
// an 8-byte-aligned union whose largest member (MOUSEINPUT) is 32 bytes.
// Only 64-bit Windows (amd64/arm64) is supported.
type winInput struct {
	typ  uint32
	_    uint32
	data [32]byte
}

type winMouseInput struct {
	dx          int32
	dy          int32
	mouseData   uint32
	dwFlags     uint32
	time        uint32
	_           uint32
	dwExtraInfo uintptr
}

type winKeybdInput struct {
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	_           uint32
	dwExtraInfo uintptr
	_           [8]byte
}

type winSink struct {
	cfg         Config
	deskName    string
	deskHandle  windows.Handle
	lastErrText string
}

func newPlatformSink(cfg Config) sink {
	return &winSink{cfg: cfg}
}

func (s *winSink) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

// logOnce records an error text and reports only when it changes, so a locked
// or unavailable desktop does not flood the log at the polling rate.
func (s *winSink) logOnce(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if msg == s.lastErrText {
		return
	}
	s.lastErrText = msg
	s.logf("%s", msg)
}

var (
	checkArchOnce sync.Once
	checkArchErr  error
)

func checkInputArch() error {
	checkArchOnce.Do(func() {
		if unsafe.Sizeof(uintptr(0)) != 8 {
			checkArchErr = errors.New("wininject: only 64-bit Windows is supported")
			return
		}
		if unsafe.Sizeof(winInput{}) != 40 || unsafe.Sizeof(winMouseInput{}) != 32 || unsafe.Sizeof(winKeybdInput{}) != 32 {
			checkArchErr = errors.New("wininject: unexpected INPUT layout on this architecture")
			return
		}
	})
	return checkArchErr
}

// openInputDesktop opens the currently active input desktop (Default,
// Winlogon, or a secure desktop). Full access is requested first because
// SetThreadDesktop needs read/write rights; a narrower right set is tried as a
// fallback for locked-down configurations.
func openInputDesktop() (windows.Handle, error) {
	h, _, err := procOpenInputDesktop.Call(0, 0, desktopGenericAll)
	if h != 0 {
		return windows.Handle(h), nil
	}
	h2, _, err2 := procOpenInputDesktop.Call(0, 0, desktopReadObjects|desktopWriteObjects|desktopSwitch)
	if h2 != 0 {
		return windows.Handle(h2), nil
	}
	if err2 != nil {
		err = err2
	}
	return 0, err
}

func desktopName(h windows.Handle) (string, error) {
	if h == 0 {
		return "", errors.New("invalid desktop handle")
	}
	buf := make([]uint16, 256)
	var needed uint32
	r1, _, callErr := procGetUserObjectInfoW.Call(
		uintptr(h), uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("GetUserObjectInformationW: %w", callErr)
	}
	return windows.UTF16ToString(buf), nil
}

// tick moves the worker thread onto the currently active input desktop
// (Default, Winlogon, or the UAC secure desktop). SendInput always targets the
// desktop that the calling thread is attached to.
func (s *winSink) tick() {
	if err := checkInputArch(); err != nil {
		s.logOnce("%v", err)
		return
	}
	desk, openErr := openInputDesktop()
	if openErr != nil {
		s.logOnce("OpenInputDesktop failed: %v", openErr)
		return
	}
	name, err := desktopName(desk)
	if err != nil {
		_, _, _ = procCloseDesktop.Call(uintptr(desk))
		s.logOnce("desktop name lookup failed: %v", err)
		return
	}

	// Compare against the desktop this thread is actually attached to; the
	// thread may already be on the target desktop (for example when the helper
	// was launched on winsta0\\Winlogon).
	cur, _, _ := procGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	curName := ""
	if cur != 0 {
		curName, _ = desktopName(windows.Handle(cur))
	}
	if curName == name {
		_, _, _ = procCloseDesktop.Call(uintptr(desk))
		s.lastErrText = ""
		return
	}

	r1, _, setErr := procSetThreadDesktop.Call(uintptr(desk))
	if r1 == 0 {
		_, _, _ = procCloseDesktop.Call(uintptr(desk))
		s.logOnce("SetThreadDesktop(%q) failed: %v", name, setErr)
		return
	}
	// The thread is now attached to desk; the previous handle is no longer
	// needed. Keep the new handle open while the thread uses that desktop.
	if s.deskHandle != 0 {
		_, _, _ = procCloseDesktop.Call(uintptr(s.deskHandle))
	}
	s.deskHandle = desk
	previous := s.deskName
	s.deskName = name
	s.lastErrText = ""
	s.logf("input desktop switched %q -> %q", previous, name)
}

func makeKeyInput(vk, scan uint16, flags uint32) winInput {
	var in winInput
	in.typ = inputKeybd
	ki := (*winKeybdInput)(unsafe.Pointer(&in.data[0]))
	ki.wVk = vk
	ki.wScan = scan
	ki.dwFlags = flags
	return in
}

func makeMouseInput(dx, dy int32, data, flags uint32) winInput {
	var in winInput
	in.typ = inputMouse
	mi := (*winMouseInput)(unsafe.Pointer(&in.data[0]))
	mi.dx = dx
	mi.dy = dy
	mi.mouseData = data
	mi.dwFlags = flags
	return in
}

func sendInputs(inputs []winInput) error {
	if len(inputs) == 0 {
		return nil
	}
	if err := checkInputArch(); err != nil {
		return err
	}
	r1, _, callErr := procSendInput.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		unsafe.Sizeof(inputs[0]),
	)
	runtime.KeepAlive(inputs)
	if r1 == 0 {
		if callErr != nil && callErr.Error() != "The operation completed successfully." {
			return fmt.Errorf("wininject: SendInput failed: %w", callErr)
		}
		return fmt.Errorf("wininject: SendInput failed: %w", errSendInputNoEvents)
	}
	if uintptr(r1) != uintptr(len(inputs)) {
		return fmt.Errorf("wininject: SendInput injected %d of %d events (blocked by UIPI or secure desktop?)", r1, len(inputs))
	}
	return nil
}

func (s *winSink) key(vk uint16, extended bool, up bool) error {
	var flags uint32
	if extended {
		flags |= keyEventExtended
	}
	if up {
		flags |= keyEventKeyUp
	}
	return sendInputs([]winInput{makeKeyInput(vk, 0, flags)})
}

func scanKeyFlags(extended, up bool) uint32 {
	var flags uint32 = keyEventScanCode
	if extended {
		flags |= keyEventExtended
	}
	if up {
		flags |= keyEventKeyUp
	}
	return flags
}

// scanKey injects a hardware scan code with wVk=0 (KEYEVENTF_SCANCODE).
// Windows translates the scan code through the active keyboard layout and
// delivers real key messages to the foreground window's IME.
func (s *winSink) scanKey(scan uint16, extended bool, up bool) error {
	return sendInputs([]winInput{makeKeyInput(0, scan, scanKeyFlags(extended, up))})
}

// unicodeKeys injects UTF-16 code units (including surrogate pairs for
// characters outside the BMP) via KEYEVENTF_UNICODE. It is only used for
// characters that have neither a physical layout key nor an Alt+numpad code.
func (s *winSink) unicodeKeys(units []uint16) error {
	if len(units) == 0 {
		return nil
	}
	inputs := make([]winInput, 0, len(units)*2)
	for _, u := range units {
		inputs = append(inputs, makeKeyInput(0, u, keyEventUnicode))
	}
	for _, u := range units {
		inputs = append(inputs, makeKeyInput(0, u, keyEventUnicode|keyEventKeyUp))
	}
	return sendInputs(inputs)
}

// sendInputChunkSize caps the number of INPUT structures in one SendInput call.
// Cutting on a key-up boundary keeps down/up pairs together within a call.
const sendInputChunkSize = 128

// chunkScanInputs splits an ordered scan-code sequence into SendInput-sized
// chunks without reordering any event.
func chunkScanInputs(events []scanInput) [][]scanInput {
	if len(events) == 0 {
		return nil
	}
	var chunks [][]scanInput
	start := 0
	for i, e := range events {
		n := i - start + 1
		if (n >= sendInputChunkSize && e.up) || n >= 2*sendInputChunkSize {
			chunks = append(chunks, events[start:i+1])
			start = i + 1
		}
	}
	if start < len(events) {
		chunks = append(chunks, events[start:])
	}
	return chunks
}

// scanKeys submits a whole text input as one (or a few, for very long text)
// SendInput calls, keeping the scan-code down/up order intact for the IME.
func (s *winSink) scanKeys(events []scanInput) error {
	for _, chunk := range chunkScanInputs(events) {
		inputs := make([]winInput, 0, len(chunk))
		for _, e := range chunk {
			inputs = append(inputs, makeKeyInput(0, e.scan, scanKeyFlags(e.extended, e.up)))
		}
		if err := sendInputs(inputs); err != nil {
			return err
		}
	}
	return nil
}

func (s *winSink) numLockOn() bool { return keyState(windows.VK_NUMLOCK)&1 != 0 }

func (s *winSink) mouseMove(dx, dy int32) error {
	return sendInputs([]winInput{makeMouseInput(dx, dy, 0, mouseEventMove)})
}

// absoluteMouseMoveInput builds the MOUSEINPUT for an absolute pointer move
// across the whole virtual desktop. dx and dy are normalized to [0,65535];
// MOUSEEVENTF_VIRTUALDESK makes Windows map them onto all monitors instead of
// only the primary display.
func absoluteMouseMoveInput(dx, dy int32) winInput {
	return makeMouseInput(dx, dy, 0, mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk)
}

func (s *winSink) mouseMoveAbs(dx, dy int32) error {
	if dx < 0 {
		dx = 0
	} else if dx > 65535 {
		dx = 65535
	}
	if dy < 0 {
		dy = 0
	} else if dy > 65535 {
		dy = 65535
	}
	return sendInputs([]winInput{absoluteMouseMoveInput(dx, dy)})
}

func (s *winSink) mouseButton(button uint16, down bool) error {
	var flags, data uint32
	switch button {
	case protocol.ButtonLeft:
		flags = mouseEventLeftDown
		if !down {
			flags = mouseEventLeftUp
		}
	case protocol.ButtonRight:
		flags = mouseEventRightDn
		if !down {
			flags = mouseEventRightUp
		}
	case protocol.ButtonMiddle:
		flags = mouseEventMidDown
		if !down {
			flags = mouseEventMidUp
		}
	case protocol.ButtonBack:
		flags, data = mouseEventXDown, xButton1
		if !down {
			flags = mouseEventXUp
		}
	case protocol.ButtonForward:
		flags, data = mouseEventXDown, xButton2
		if !down {
			flags = mouseEventXUp
		}
	default:
		return fmt.Errorf("wininject: invalid mouse button %d", button)
	}
	return sendInputs([]winInput{makeMouseInput(0, 0, data, flags)})
}

func (s *winSink) scroll(dx, dy int32) error {
	var inputs []winInput
	if dy != 0 {
		inputs = append(inputs, makeMouseInput(0, 0, uint32(int32(dy)), mouseEventWheel))
	}
	if dx != 0 {
		inputs = append(inputs, makeMouseInput(0, 0, uint32(int32(dx)), mouseEventHWheel))
	}
	return sendInputs(inputs)
}
