//go:build windows

package clipboard

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"laninput/internal/protocol"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	desktopReadObjects  = 0x0001
	desktopWriteObjects = 0x0080
	desktopSwitch       = 0x0100
	desktopGenericAll   = 0x10000000

	uoiName = 2

	// interactiveDesktopName is the desktop where the logged-in user works.
	// Winlogon (lock screen, UAC secure desktop) has no usable clipboard.
	interactiveDesktopName = "Default"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOpenClipboard              = user32.NewProc("OpenClipboard")
	procCloseClipboard             = user32.NewProc("CloseClipboard")
	procEmptyClipboard             = user32.NewProc("EmptyClipboard")
	procGetClipboardData           = user32.NewProc("GetClipboardData")
	procSetClipboardData           = user32.NewProc("SetClipboardData")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procOpenInputDesktop           = user32.NewProc("OpenInputDesktop")
	procGetThreadDesktop           = user32.NewProc("GetThreadDesktop")
	procSetThreadDesktop           = user32.NewProc("SetThreadDesktop")
	procGetUserObjectInfoW         = user32.NewProc("GetUserObjectInformationW")
	procCloseDesktop               = user32.NewProc("CloseDesktop")
	procGlobalAlloc                = kernel32.NewProc("GlobalAlloc")
	procGlobalLock                 = kernel32.NewProc("GlobalLock")
	procGlobalUnlock               = kernel32.NewProc("GlobalUnlock")
	procGlobalSize                 = kernel32.NewProc("GlobalSize")
	procGlobalFree                 = kernel32.NewProc("GlobalFree")
)

type systemClipboard struct{}

// New returns the Windows clipboard backend backed by OpenClipboard,
// GetClipboardData and SetClipboardData with CF_UNICODETEXT.
func New() Backend { return systemClipboard{} }

type clipboardRequest struct {
	write bool
	text  string
	reply chan clipboardResult
}

type clipboardResult struct {
	text string
	err  error
}

var (
	workerOnce sync.Once
	workerReqs = make(chan clipboardRequest)
)

// clipboardThread holds the state of the single OS thread that touches the
// Win32 clipboard.
type clipboardThread struct {
	deskHandle windows.Handle
}

// runClipboardWorker owns the only OS thread that calls the clipboard APIs.
// The agent is launched on winsta0\Winlogon, so its threads start attached to
// the Winlogon desktop. The Win32 clipboard is per-desktop and OpenClipboard
// fails with access denied on Winlogon; locking this thread and moving it onto
// the active input desktop with SetThreadDesktop (the same approach wininject
// uses for SendInput) makes clipboard access follow the user between the lock
// screen and the interactive desktop. Every OpenClipboard/Get/Set/Close must
// happen on this one thread because a Go goroutine may otherwise migrate
// between OS threads mid-operation.
func runClipboardWorker() {
	runtime.LockOSThread()
	w := &clipboardThread{}
	for req := range workerReqs {
		req.reply <- w.handle(req)
	}
}

func callClipboardWorker(req clipboardRequest) clipboardResult {
	workerOnce.Do(func() { go runClipboardWorker() })
	req.reply = make(chan clipboardResult, 1)
	workerReqs <- req
	return <-req.reply
}

func (w *clipboardThread) handle(req clipboardRequest) clipboardResult {
	if err := w.attachInteractiveDesktop(); err != nil {
		return clipboardResult{err: err}
	}
	if req.write {
		return clipboardResult{err: writeText(req.text)}
	}
	text, err := readText()
	return clipboardResult{text: text, err: err}
}

func winCallErr(op string, err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		return fmt.Errorf("clipboard: %s failed", op)
	}
	return fmt.Errorf("clipboard: %s: %w", op, err)
}

// ptrFromUintptr converts an address returned by a Win32 call into an
// unsafe.Pointer. The indirect conversion keeps go vet's unsafeptr check happy
// for syscall results that arrive as uintptr.
func ptrFromUintptr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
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
	if err2 != nil && !errors.Is(err2, syscall.Errno(0)) {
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

// attachInteractiveDesktop attaches the locked worker thread to the active
// input desktop when that is the interactive "Default" desktop. While the
// session is locked or a secure desktop is active it returns
// ErrDesktopUnavailable so the syncer skips quietly instead of logging access
// denied on every tick; once the user unlocks, the next request re-attaches.
func (w *clipboardThread) attachInteractiveDesktop() error {
	desk, err := openInputDesktop()
	if err != nil {
		return fmt.Errorf("%w: OpenInputDesktop: %v", ErrDesktopUnavailable, err)
	}
	name, err := desktopName(desk)
	if err != nil {
		_, _, _ = procCloseDesktop.Call(uintptr(desk))
		return fmt.Errorf("%w: desktop name: %v", ErrDesktopUnavailable, err)
	}
	if !strings.EqualFold(name, interactiveDesktopName) {
		_, _, _ = procCloseDesktop.Call(uintptr(desk))
		return fmt.Errorf("%w: active desktop is %q", ErrDesktopUnavailable, name)
	}

	cur, _, _ := procGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	if cur != 0 {
		if curName, err := desktopName(windows.Handle(cur)); err == nil && strings.EqualFold(curName, interactiveDesktopName) {
			_, _, _ = procCloseDesktop.Call(uintptr(desk))
			return nil
		}
	}
	r1, _, setErr := procSetThreadDesktop.Call(uintptr(desk))
	if r1 == 0 {
		_, _, _ = procCloseDesktop.Call(uintptr(desk))
		return fmt.Errorf("clipboard: SetThreadDesktop(%q) failed: %w", name, setErr)
	}
	// Keep the new handle open while the thread is attached to that desktop;
	// the previous handle is no longer needed.
	if w.deskHandle != 0 {
		_, _, _ = procCloseDesktop.Call(uintptr(w.deskHandle))
	}
	w.deskHandle = desk
	return nil
}

func openClipboard() error {
	var lastErr error
	for attempt := 0; attempt < 10; attempt++ {
		r, _, err := procOpenClipboard.Call(0)
		if r != 0 {
			return nil
		}
		lastErr = err
		time.Sleep(10 * time.Millisecond)
	}
	return winCallErr("OpenClipboard", lastErr)
}

func readText() (string, error) {
	if err := openClipboard(); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()

	avail, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText)
	if avail == 0 {
		return "", nil
	}
	h, _, err := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", winCallErr("GetClipboardData", err)
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", winCallErr("GlobalLock", err)
	}
	defer procGlobalUnlock.Call(h)
	size, _, _ := procGlobalSize.Call(h)
	if size < 2 {
		return "", nil
	}
	units := unsafe.Slice((*uint16)(ptrFromUintptr(ptr)), int(size/2))
	return windows.UTF16ToString(units), nil
}

func writeText(text string) error {
	u16, err := windows.UTF16FromString(text)
	if err != nil {
		return fmt.Errorf("clipboard: encode text: %w", err)
	}
	size := uintptr(len(u16) * 2)
	h, _, err := procGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return winCallErr("GlobalAlloc", err)
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		procGlobalFree.Call(h)
		return winCallErr("GlobalLock", err)
	}
	dst := unsafe.Slice((*uint16)(ptrFromUintptr(ptr)), len(u16))
	copy(dst, u16)
	procGlobalUnlock.Call(h)

	if err := openClipboard(); err != nil {
		procGlobalFree.Call(h)
		return err
	}
	defer procCloseClipboard.Call()
	if r, _, err := procEmptyClipboard.Call(); r == 0 {
		procGlobalFree.Call(h)
		return winCallErr("EmptyClipboard", err)
	}
	if r, _, err := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return winCallErr("SetClipboardData", err)
	}
	// The system owns h after SetClipboardData succeeds.
	return nil
}

func (systemClipboard) ReadText() (string, error) {
	res := callClipboardWorker(clipboardRequest{})
	return res.text, res.err
}

func (systemClipboard) WriteText(text string) error {
	if len(text) > protocol.MaxClipboardTextSize {
		return ErrTooLarge
	}
	return callClipboardWorker(clipboardRequest{write: true, text: text}).err
}
