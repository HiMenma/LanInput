//go:build windows

package companion

import "unsafe"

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
//
// Visually it is a dark translucent capsule with a soft drop shadow, a green
// status dot and two levels of text. The capsule is composed into a 32-bit
// premultiplied-alpha DIB section with GDI+ and pushed to the layered window
// with UpdateLayeredWindow, which keeps the rounded corners and translucency
// per-pixel without changing the window styles or message handling above.
const (
	indicatorClass   = "LanInputControlIndicatorWindow"
	indicatorWidth   = 560 // capsule width in 96-DPI pixels
	indicatorHeight  = 64  // capsule height in 96-DPI pixels
	indicatorShadow  = 10  // transparent padding around the capsule for the shadow
	indicatorMarginY = 16  // gap between the work-area top and the capsule top
	indicatorBgColor = 0xEB18181B
	indicatorFace    = "Microsoft YaHei UI"
)

type indicatorSurface struct {
	dc   uintptr
	bmp  uintptr
	old  uintptr
	bits unsafe.Pointer
	w    int
	h    int
}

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
	w, h := a.indicatorSize()
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExNoActivate|wsExLayered|wsExTransparent),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(""))),
		uintptr(wsPopup),
		0, 0, uintptr(w), uintptr(h),
		0, 0, a.hInstance, 0,
	)
	if hwnd == 0 {
		return
	}
	a.indHwnd = hwnd
}

func (a *app) destroyIndicator() {
	if a.indHwnd != 0 {
		hwnd := a.indHwnd
		a.indHwnd = 0
		procDestroyWindow.Call(hwnd)
	}
	a.freeIndicatorSurface()
	a.indVisible = false
	a.indTitle = ""
	a.indDetail = ""
}

func (a *app) indicatorSize() (int, int) {
	pad := a.s(indicatorShadow)
	return a.s(indicatorWidth) + 2*pad, a.s(indicatorHeight) + 2*pad
}

func (a *app) freeIndicatorSurface() {
	s := a.indSurf
	if s == nil {
		return
	}
	if s.dc != 0 {
		if s.old != 0 {
			procSelectObject.Call(s.dc, s.old)
		}
		procDeleteDC.Call(s.dc)
	}
	if s.bmp != 0 {
		procDeleteObject.Call(s.bmp)
	}
	a.indSurf = nil
}

func (a *app) ensureIndicatorSurface(w, h int) *indicatorSurface {
	if s := a.indSurf; s != nil && s.w == w && s.h == h {
		return s
	}
	a.freeIndicatorSurface()
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return nil
	}
	defer procReleaseDC.Call(0, screen)

	bi := bitmapInfo{header: bitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		biWidth:       int32(w),
		biHeight:      -int32(h), // top-down
		biPlanes:      1,
		biBitCount:    32,
		biCompression: 0, // BI_RGB
	}}
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(screen, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil
	}
	dc, _, _ := procCreateCompatibleDC.Call(screen)
	if dc == 0 {
		procDeleteObject.Call(bmp)
		return nil
	}
	old, _, _ := procSelectObject.Call(dc, bmp)
	a.indSurf = &indicatorSurface{dc: dc, bmp: bmp, old: old, bits: bits, w: w, h: h}
	return a.indSurf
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
		if a.indHwnd != 0 && a.indVisible {
			a.renderIndicator()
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
	x, y, w, h := a.indicatorPlacement()
	a.renderIndicator()
	procSetWindowPos.Call(
		a.indHwnd, hwndTopmost,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		swpNoActivate|swpShowWindow,
	)
}

func (a *app) hideIndicator() {
	if a.indHwnd != 0 {
		procShowWindow.Call(a.indHwnd, swHide)
	}
}

// indicatorPlacement centers the capsule near the top of the primary monitor's
// work area so it does not cover the taskbar.
func (a *app) indicatorPlacement() (int, int, int, int) {
	w, h := a.indicatorSize()
	var wa rect
	ok, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	var left, top, right int
	if ok != 0 && wa.right > wa.left && wa.bottom > wa.top {
		left, top, right = int(wa.left), int(wa.top), int(wa.right)
	} else {
		cx, _, _ := procGetSystemMetrics.Call(smCxScreen)
		right = int(cx)
	}
	x := left + (right-left-w)/2
	if x < left {
		x = left
	}
	// The capsule itself starts indicatorMarginY below the work-area top; the
	// window includes transparent shadow padding above it.
	y := top + a.s(indicatorMarginY) - a.s(indicatorShadow)
	return x, y, w, h
}

func (a *app) paintIndicator() {
	if a.indHwnd == 0 {
		return
	}
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(a.indHwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc != 0 {
		procEndPaint.Call(a.indHwnd, uintptr(unsafe.Pointer(&ps)))
	}
	a.renderIndicator()
}

// renderIndicator composes the capsule into the premultiplied-alpha surface
// and pushes it to the layered window with UpdateLayeredWindow.
func (a *app) renderIndicator() {
	if a.indHwnd == 0 || a.gdipToken == 0 {
		return
	}
	w, h := a.indicatorSize()
	surf := a.ensureIndicatorSurface(w, h)
	if surf == nil {
		return
	}
	pix := unsafe.Slice((*byte)(surf.bits), w*h*4)
	for i := range pix {
		pix[i] = 0
	}

	var bmp uintptr
	if r, _, _ := procGdipCreateBitmapFromScan0.Call(
		uintptr(w), uintptr(h), uintptr(w*4),
		pixelFormat32bppPARGB, uintptr(surf.bits), uintptr(unsafe.Pointer(&bmp)),
	); r != 0 || bmp == 0 {
		return
	}
	defer procGdipDisposeImage.Call(bmp)
	c := newGfxFromBitmap(bmp)
	if c == nil {
		return
	}
	procGdipSetTextRenderingHint.Call(c.g, textRenderingHintAntiAliasGridFit)

	pad := float32(a.s(indicatorShadow))
	capX, capY := pad, pad
	capW, capH := float32(a.s(indicatorWidth)), float32(a.s(indicatorHeight))
	rad := capH / 2

	// Soft drop shadow: two expanded rounded rects drawn beneath the capsule.
	sh1 := float32(a.s(3))
	c.fillRoundRect(capX-sh1, capY-sh1+float32(a.s(2)), capW+2*sh1, capH+2*sh1, rad+sh1, 0x14000000)
	sh2 := float32(a.s(1))
	c.fillRoundRect(capX-sh2, capY-sh2+float32(a.s(1)), capW+2*sh2, capH+2*sh2, rad+sh2, 0x1E000000)

	// Capsule body with a hairline light border.
	bw := float32(a.s(1))
	c.fillRoundRect(capX, capY, capW, capH, rad, 0x26FFFFFF)
	c.fillRoundRect(capX+bw, capY+bw, capW-2*bw, capH-2*bw, rad-bw, indicatorBgColor)

	// Status dot: green = controlling.
	cx := capX + float32(a.s(28))
	cy := capY + capH/2
	c.fillEllipse(cx, cy, float32(a.s(9)), float32(a.s(9)), 0x3322C55E)
	c.fillEllipse(cx, cy, float32(a.s(5)), float32(a.s(5)), 0xFF22C55E)

	textX := int(capX) + a.s(48)
	textW := int(capW) - a.s(48) - a.s(20)
	gdipDrawText(c.g, surf.dc, a.indTitle, indicatorFace, a.s(18), 700,
		textX, int(capY)+a.s(9), textW, a.s(24), 0xFFFFFFFF, stringAlignmentNear, stringAlignmentCenter)
	gdipDrawText(c.g, surf.dc, a.indDetail, indicatorFace, a.s(13), 400,
		textX, int(capY)+a.s(33), textW, a.s(22), 0xFFD4D4D8, stringAlignmentNear, stringAlignmentCenter)

	c.close()

	var src point
	blend := blendFunction{blendOp: 0, blendFlags: 0, sourceConstantAlpha: 255, alphaFormat: 1}
	procUpdateLayeredWindow.Call(
		a.indHwnd, 0, 0, 0,
		surf.dc, uintptr(unsafe.Pointer(&src)),
		0, uintptr(unsafe.Pointer(&blend)), ulwAlpha,
	)
}
