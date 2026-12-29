//go:build windows

package wininject

import (
	"sort"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"laninput/internal/protocol"
)

const monitorInfoFlagPrimary = 0x00000001

type winRect struct {
	left, top, right, bottom int32
}

// monitorInfoExW mirrors MONITORINFOEXW.
type monitorInfoExW struct {
	cbSize    uint32
	rcMonitor winRect
	rcWork    winRect
	dwFlags   uint32
	szDevice  [32]uint16
}

var (
	procEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
)

// Displays enumerates the monitors of the current desktop session in virtual
// screen coordinates (the same coordinate space as the pointer). Monitor
// device names are reported as display IDs.
func Displays() []protocol.Display {
	var out []protocol.Display
	cb := syscall.NewCallback(func(hmon uintptr, hdc uintptr, lprc uintptr, data uintptr) uintptr {
		var mi monitorInfoExW
		mi.cbSize = uint32(unsafe.Sizeof(mi))
		r, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
		if r == 0 {
			return 1
		}
		width := int(mi.rcMonitor.right - mi.rcMonitor.left)
		height := int(mi.rcMonitor.bottom - mi.rcMonitor.top)
		if width <= 0 || height <= 0 {
			return 1
		}
		out = append(out, protocol.Display{
			ID:      windows.UTF16ToString(mi.szDevice[:]),
			X:       int(mi.rcMonitor.left),
			Y:       int(mi.rcMonitor.top),
			Width:   width,
			Height:  height,
			Primary: mi.dwFlags&monitorInfoFlagPrimary != 0,
		})
		return 1
	})
	if r, _, _ := procEnumDisplayMonitors.Call(0, 0, cb, 0); r == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Primary != out[j].Primary {
			return out[i].Primary
		}
		if out[i].X != out[j].X {
			return out[i].X < out[j].X
		}
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		return out[i].ID < out[j].ID
	})
	return out
}
