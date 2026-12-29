//go:build windows

package clipboard

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"laninput/internal/protocol"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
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

func (systemClipboard) ReadText() (string, error) {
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

func (systemClipboard) WriteText(text string) error {
	if len(text) > protocol.MaxClipboardTextSize {
		return ErrTooLarge
	}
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
