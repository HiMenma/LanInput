//go:build windows

package companion

import (
	"runtime"
	"unsafe"
)

// Floating "being remotely controlled" indicator.
//
// While a trusted sender is actively controlling this computer the companion
// shows a small always-on-top banner created with WS_EX_LAYERED |
// WS_EX_TRANSPARENT | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TOPMOST. It
// is shown with SWP_NOACTIVATE | SWP_SHOWWINDOW, never calls
// SetForegroundWindow or SetFocus, and answers WM_MOUSEACTIVATE with
// MA_NOACTIVATE and WM_NCHITTEST with HTTRANSPARENT. It therefore never takes
// keyboard focus, never becomes the foreground window, and lets mouse input
// pass through to the window underneath, so it does not interfere with the
// session helper's SendInput injection into the current input desktop.
const (
	indicatorClass   = "LanInputControlIndicatorWindow"
	indicatorWidth   = 560
	indicatorHeight  = 64
	indicatorMarginY = 16
	indicatorAlpha   = 235
)

func (a *app) createIndicator() {
	if a.hInstance == 0 {
		return
	}
	className := utf16Ptr(indicatorClass)
	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		style:         csHRedraw | csVRedraw,
		lpfnWndProc:   wndProcPtr,
		hInstance:     a.hInstance,
		hCursor:       loadCursor(idcArrow),
		lpszClassName: className,
	}
	atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return
	}
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExNoActivate|wsExLayered|wsExTransparent),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(""))),
		uintptr(wsPopup),
		0, 0, indicatorWidth, indicatorHeight,
		0, 0, a.hInstance, 0,
	)
	if hwnd == 0 {
		return
	}
	a.indHwnd = hwnd
	procSetLayeredWindowAttributes.Call(hwnd, 0, indicatorAlpha, lwaAlpha)

	a.indBgBrush, _, _ = procCreateSolidBrush.Call(colorRef(26, 26, 30))
	a.indAccentBrush, _, _ = procCreateSolidBrush.Call(colorRef(220, 38, 38))
	titleFace := utf16Ptr("Microsoft YaHei UI")
	a.indTitleFont, _, _ = procCreateFontW.Call(
		negInt(-20), 0, 0, 0, 600, 0, 0, 0,
		1, 0, 0, 5, 0, uintptr(unsafe.Pointer(titleFace)),
	)
	runtime.KeepAlive(titleFace)
	detailFace := utf16Ptr("Microsoft YaHei UI")
	a.indDetailFont, _, _ = procCreateFontW.Call(
		negInt(-14), 0, 0, 0, 400, 0, 0, 0,
		1, 0, 0, 5, 0, uintptr(unsafe.Pointer(detailFace)),
	)
	runtime.KeepAlive(detailFace)
}

func (a *app) destroyIndicator() {
	if a.indHwnd != 0 {
		hwnd := a.indHwnd
		a.indHwnd = 0
		procDestroyWindow.Call(hwnd)
	}
	for _, h := range []uintptr{a.indBgBrush, a.indAccentBrush, a.indTitleFont, a.indDetailFont} {
		if h != 0 {
			procDeleteObject.Call(h)
		}
	}
	a.indBgBrush, a.indAccentBrush, a.indTitleFont, a.indDetailFont = 0, 0, 0, 0
	a.indVisible = false
}

// updateControlIndicator shows or hides the floating banner and the
// start-of-control tray balloon from the latest snapshot. Pausing input,
// releasing control, disconnecting, stopping the service or losing the
// companion pipe all hide the banner on the next poll.
func (a *app) updateControlIndicator(snap Snapshot) {
	ind := ControlIndicatorFor(snap)
	if !ind.Visible {
		if a.indVisible {
			a.indVisible = false
			a.hideIndicator()
			a.notifyBalloon("", "")
		}
		return
	}
	if ind.Title != a.indTitle || ind.Detail != a.indDetail {
		a.indTitle = ind.Title
		a.indDetail = ind.Detail
		if a.indHwnd != 0 {
			procInvalidateRect.Call(a.indHwnd, 0, 1)
		}
	}
	if !a.indVisible {
		a.indVisible = true
		a.showIndicator()
		a.notifyBalloon("LanInput", ind.Title)
	}
}

func (a *app) showIndicator() {
	if a.indHwnd == 0 {
		return
	}
	x, y, w, h := indicatorPlacement()
	procSetWindowPos.Call(
		a.indHwnd, hwndTopmost,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		swpNoActivate|swpShowWindow,
	)
	procInvalidateRect.Call(a.indHwnd, 0, 1)
}

func (a *app) hideIndicator() {
	if a.indHwnd != 0 {
		procShowWindow.Call(a.indHwnd, swHide)
	}
}

// indicatorPlacement centers the banner near the top of the primary monitor's
// work area so it does not cover the taskbar.
func indicatorPlacement() (int, int, int, int) {
	var wa rect
	ok, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	var left, top, right int
	if ok != 0 && wa.right > wa.left && wa.bottom > wa.top {
		left, top, right = int(wa.left), int(wa.top), int(wa.right)
	} else {
		cx, _, _ := procGetSystemMetrics.Call(smCxScreen)
		right = int(cx)
	}
	x := left + (right-left-indicatorWidth)/2
	if x < left {
		x = left
	}
	return x, top + indicatorMarginY, indicatorWidth, indicatorHeight
}

func (a *app) paintIndicator() {
	if a.indHwnd == 0 {
		return
	}
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(a.indHwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(a.indHwnd, uintptr(unsafe.Pointer(&ps)))

	rc := rect{left: 0, top: 0, right: indicatorWidth, bottom: indicatorHeight}
	if a.indBgBrush != 0 {
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), a.indBgBrush)
	}
	if a.indAccentBrush != 0 {
		strip := rect{left: 0, top: 0, right: 6, bottom: indicatorHeight}
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&strip)), a.indAccentBrush)
	}
	procSetBkMode.Call(hdc, transparentBkMode)

	old, _, _ := procSelectObject.Call(hdc, a.indTitleFont)
	procSetTextColor.Call(hdc, colorRef(255, 255, 255))
	title := utf16Ptr(a.indTitle)
	titleRect := rect{left: 22, top: 7, right: indicatorWidth - 16, bottom: 37}
	procDrawTextW.Call(
		hdc, uintptr(unsafe.Pointer(title)), ^uintptr(0),
		uintptr(unsafe.Pointer(&titleRect)),
		dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis,
	)

	procSelectObject.Call(hdc, a.indDetailFont)
	procSetTextColor.Call(hdc, colorRef(208, 212, 220))
	detail := utf16Ptr(a.indDetail)
	detailRect := rect{left: 22, top: 35, right: indicatorWidth - 16, bottom: 59}
	procDrawTextW.Call(
		hdc, uintptr(unsafe.Pointer(detail)), ^uintptr(0),
		uintptr(unsafe.Pointer(&detailRect)),
		dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis,
	)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
}
