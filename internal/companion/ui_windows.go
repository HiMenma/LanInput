//go:build windows

package companion

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	idcPairings = 101
	idcApprove  = 102
	idcReject   = 103
	idcRefresh  = 104
	idcPause    = 105
	idcAllow    = 106

	idmOpen    = 201
	idmRefresh = 202
	idmPause   = 203
	idmAllow   = 204
	idmQuit    = 205

	wmTrayCallback = wmApp + 1
	wmSnapshot     = wmApp + 2
)

// Main window layout in 96-DPI logical pixels. Every value goes through
// (*app).s before use, and the window height is derived from the scaled
// pieces so nothing clips at fractional scaling factors such as 175%.
const (
	uiClientW      = 680
	uiPadX         = 20
	uiPadTop       = 12
	uiPadBottom    = 12
	uiCardPadX     = 16
	uiCardPadY     = 12
	uiCardRadius   = 12
	uiCardGap      = 10
	uiHeaderH      = 16
	uiHeaderGap    = 6
	uiStatusRowH   = 22
	uiStatusRows   = 6
	uiStatusLabelW = 88
	uiCard2HeaderH = 18
	uiListRowH     = 36
	uiListRows     = 2
	uiDetailPad    = 10
	uiDetailRowH   = 21
	uiDetailRows   = 6
	uiDetailLabelW = 72
	uiDetailRadius = 10
	uiBtnH         = 34
	uiBtnRadius    = 8
	uiMsgH         = 16

	pendingHeaderText = "待配对请求（核对 6 位验证码后再批准或拒绝）"
	statusHeaderText  = "连接状态"
)

// Light theme palette (0xAARRGGBB).
const (
	colBg               = 0xFFF4F5F7
	colCard             = 0xFFFFFFFF
	colCardBorder       = 0xFFE4E4E7
	colInset            = 0xFFF9FAFB
	colInsetBorder      = 0xFFE4E4E7
	colTextPrimary      = 0xFF18181B
	colTextBody         = 0xFF27272A
	colTextSecondary    = 0xFF71717A
	colMonoText         = 0xFF3F3F46
	colAccent           = 0xFF2563EB
	colAccentHover      = 0xFF1D4ED8
	colAccentPress      = 0xFF1E40AF
	colAccentText       = 0xFF1D4ED8
	colAccentSoft       = 0xFFEFF6FF
	colAccentSoftBorder = 0xFFBFDBFE
	colDanger           = 0xFFDC2626
	colDangerSoft       = 0xFFFEF2F2
	colDangerSoftBorder = 0xFFFECACA
	colDangerPress      = 0xFFFEE2E2
	colSuccess          = 0xFF15803D
	colAmberText        = 0xFFB45309
	colAmberSoft        = 0xFFFFFBEB
	colAmberSoftBorder  = 0xFFFDE68A
	colAmberPress       = 0xFFFDE68A
	colAmberHover       = 0xFFFEF3C7
	colAmberBorder      = 0xFFFCD34D
	colGreenDot         = 0xFF22C55E
	colAmberDot         = 0xFFF59E0B
	colRedDot           = 0xFFEF4444
	colGrayDot          = 0xFFA1A1AA
	colWhite            = 0xFFFFFFFF
)

type btnRole int

const (
	btnPrimary btnRole = iota
	btnDanger
	btnSecondary
)

type buttonState struct {
	oldProc uintptr
	role    btnRole
	hover   bool
}

type uiFonts struct {
	header uintptr
	body   uintptr
	value  uintptr
	small  uintptr
	btn    uintptr
	mono   uintptr
	code   uintptr
}

type statusRow struct {
	label      string
	value      string
	dot        uint32
	para       bool
	errorValue bool
}

type statusRowDraw struct {
	row statusRow
	y   int
	h   int
}

type detailKind int

const (
	detailNormal detailKind = iota
	detailCode
	detailMono
	detailParagraph
)

type detailRow struct {
	label string
	value string
	kind  detailKind
}

type mainRects struct {
	card1   rect
	card2   rect
	detail  rect
	msg     rect
	listbox rect
	buttons [5]rect // approve, reject, refresh, pause, allow
	clientH int
}

type app struct {
	hwnd           uintptr
	taskbarCreated uint32
	hInstance      uintptr
	hIcon          uintptr
	font           uintptr
	ownIcon        bool
	trayAdded      bool
	mutex          windows.Handle
	dpi            int
	gdipToken      uintptr

	ctrl *Controller

	lstPending uintptr
	btnApprove uintptr
	btnReject  uintptr
	btnRefresh uintptr
	btnPause   uintptr
	btnAllow   uintptr
	buttons    map[uintptr]*buttonState

	fonts      uiFonts
	whiteBrush uintptr
	memDC      uintptr
	memBmp     uintptr
	memOld     uintptr
	memW       int
	memH       int

	statusText  string
	statusRows  []statusRow
	detailText  string
	detailRows  []detailRow
	messageText string
	pauseActive bool
	allowActive bool

	indHwnd    uintptr
	indVisible bool
	indTitle   string
	indDetail  string
	indSurf    *indicatorSurface

	pendingIDs []string
	busy       atomic.Bool
	watchdog   serviceWatchdogState
}

var (
	currentApp *app
	wndProcPtr = windows.NewCallback(wndProc)
	btnProcPtr = windows.NewCallback(buttonSubProc)
)

// Run starts the tray companion and blocks until the user quits it.
func Run() error {
	runtime.LockOSThread()
	enableDPIAwareness()

	a := &app{
		ctrl:    NewController(PipeClient{}),
		dpi:     systemDPI(),
		buttons: make(map[uintptr]*buttonState),
	}
	a.gdipToken = gdipStartup()
	// Explorer broadcasts "TaskbarCreated" to top-level windows after it
	// restarts and has rebuilt the notification area; re-add the tray icon then.
	a.taskbarCreated = registerWindowMessage("TaskbarCreated")
	currentApp = a

	h, _, _ := procGetModuleHandleW.Call(0)
	if h == 0 {
		return errors.New("GetModuleHandleW failed")
	}
	a.hInstance = h

	// Keep a single tray companion per session.
	mutexName := utf16Ptr(`Local\LanInputCompanion`)
	if mh, err := windows.CreateMutex(nil, false, mutexName); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil
		}
		return fmt.Errorf("CreateMutexW: %w", err)
	} else {
		a.mutex = mh
	}

	if hicon, err := iconFromPNG(trayPNG); err == nil {
		a.hIcon = hicon
		a.ownIcon = true
	} else if stock, _, _ := procLoadIconW.Call(0, idiApplication); stock != 0 {
		a.hIcon = stock
	}

	className := utf16Ptr("LanInputCompanionWindow")
	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		style:         csHRedraw | csVRedraw,
		lpfnWndProc:   wndProcPtr,
		hInstance:     a.hInstance,
		hIcon:         a.hIcon,
		hCursor:       loadCursor(idcArrow),
		lpszClassName: className,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("RegisterClassExW: %w", err)
	}

	style := uint32(wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren)
	clientW := a.s(uiClientW)
	clientH := a.mainRects().clientH
	wr := rect{left: 0, top: 0, right: int32(clientW), bottom: int32(clientH)}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&wr)), uintptr(style), 0, 0)
	winW := int(wr.right - wr.left)
	winH := int(wr.bottom - wr.top)

	title := utf16Ptr("LanInput 托盘伴侣")
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(style),
		cwUseDefault, cwUseDefault, uintptr(winW), uintptr(winH),
		0, 0, a.hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", err)
	}
	a.hwnd = hwnd
	a.font, _, _ = procGetStockObject.Call(defaultGUIFont)
	setLightTitleBar(hwnd)
	a.createControls()
	a.addTray()
	a.createIndicator()
	a.refreshUI()
	a.showWindow()

	go a.pollLoop()
	a.messageLoop()

	a.removeTray()
	a.destroyIndicator()
	a.destroyMainResources()
	if a.ownIcon && a.hIcon != 0 {
		procDestroyIcon.Call(a.hIcon)
	}
	gdipShutdown(a.gdipToken)
	currentApp = nil
	return nil
}

func loadCursor(id uintptr) uintptr {
	c, _, _ := procLoadCursorW.Call(0, id)
	return c
}

func callIfFound(p *windows.LazyProc, args ...uintptr) (uintptr, bool) {
	if err := p.Find(); err != nil {
		return 0, false
	}
	r, _, _ := p.Call(args...)
	return r, true
}

// enableDPIAwareness opts the process into per-monitor DPI awareness so the
// companion renders crisply at display scaling factors above 100%.
func enableDPIAwareness() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (HANDLE)-4
	if r, ok := callIfFound(procSetProcessDpiAwarenessContext, ^uintptr(3)); ok && r != 0 {
		return
	}
	callIfFound(procSetProcessDPIAware)
}

func systemDPI() int {
	if r, ok := callIfFound(procGetDpiForSystem); ok && r != 0 {
		return int(r)
	}
	if hdc, _, _ := procGetDC.Call(0); hdc != 0 {
		defer procReleaseDC.Call(0, hdc)
		if r, _, _ := procGetDeviceCaps.Call(hdc, 88); r != 0 { // LOGPIXELSX
			return int(r)
		}
	}
	return 96
}

// setLightTitleBar asks DWM to keep the caption light so the window matches
// the light client area even when Windows is in dark mode.
func setLightTitleBar(hwnd uintptr) {
	if err := procDwmSetWindowAttribute.Find(); err != nil {
		return
	}
	v := int32(0)
	procDwmSetWindowAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&v)), 4)
	procDwmSetWindowAttribute.Call(hwnd, 19, uintptr(unsafe.Pointer(&v)), 4)
	runtime.KeepAlive(&v)
}

// s scales a 96-DPI logical pixel value to physical pixels.
func (a *app) s(v int) int {
	dpi := a.dpi
	if dpi <= 0 {
		dpi = 96
	}
	return (v*dpi + 48) / 96
}

// mainRects computes the physical-pixel layout of the main window. Heights are
// summed from the scaled pieces so the scaled cards always fit their rows.
func (a *app) mainRects() mainRects {
	s := a.s
	x := s(uiPadX)
	w := s(uiClientW) - 2*x
	right := x + w
	y := s(uiPadTop)

	card1H := s(uiCardPadY) + s(uiHeaderH) + s(uiHeaderGap) + uiStatusRows*s(uiStatusRowH) + s(uiCardPadY)
	card1 := rect{left: int32(x), top: int32(y), right: int32(right), bottom: int32(y + card1H)}
	y += card1H + s(uiCardGap)

	listH := uiListRows * s(uiListRowH)
	detailH := s(uiDetailPad)*2 + uiDetailRows*s(uiDetailRowH)
	card2H := s(uiCardPadY) + s(uiCard2HeaderH) + s(8) + listH + s(8) + detailH + s(uiCardPadY)
	card2 := rect{left: int32(x), top: int32(y), right: int32(right), bottom: int32(y + card2H)}

	lx := x + s(12)
	ly := y + s(uiCardPadY) + s(uiCard2HeaderH) + s(8)
	lb := rect{left: int32(lx), top: int32(ly), right: int32(lx + w - s(24)), bottom: int32(ly + listH)}

	dx := x + s(uiCardPadX)
	dy := ly + listH + s(8)
	det := rect{left: int32(dx), top: int32(dy), right: int32(right - s(uiCardPadX)), bottom: int32(dy + detailH)}

	by := y + card2H + s(12)
	bh := s(uiBtnH)
	mkBtn := func(bx, bw int) rect {
		return rect{left: int32(bx), top: int32(by), right: int32(bx + bw), bottom: int32(by + bh)}
	}
	approveX := x
	rejectX := approveX + s(84) + s(8)
	pauseX := rejectX + s(84) + s(16)
	allowX := pauseX + s(104) + s(8)
	buttons := [5]rect{
		mkBtn(approveX, s(84)),
		mkBtn(rejectX, s(84)),
		mkBtn(right-s(84), s(84)),
		mkBtn(pauseX, s(104)),
		mkBtn(allowX, s(148)),
	}

	my := by + bh + s(8)
	msg := rect{left: int32(x + 2), top: int32(my), right: int32(right - 2), bottom: int32(my + s(uiMsgH))}
	return mainRects{
		card1:   card1,
		card2:   card2,
		detail:  det,
		msg:     msg,
		listbox: lb,
		buttons: buttons,
		clientH: int(msg.bottom) + s(uiPadBottom),
	}
}

func (a *app) createControls() {
	a.createFonts()
	a.whiteBrush, _, _ = procCreateSolidBrush.Call(colorRef(255, 255, 255))
	r := a.mainRects()

	a.lstPending = a.createControl("LISTBOX", "",
		wsChild|wsVisible|wsVScroll|wsTabStop|lbsNotify|lbsOwnerDrawFixed|lbsHasStrings|lbsNoIntegralHeight,
		0,
		int(r.listbox.left), int(r.listbox.top),
		int(r.listbox.right-r.listbox.left), int(r.listbox.bottom-r.listbox.top),
		idcPairings)

	a.btnApprove = a.createButton("批准", r.buttons[0], idcApprove, btnPrimary)
	a.btnReject = a.createButton("拒绝", r.buttons[1], idcReject, btnDanger)
	a.btnRefresh = a.createButton("刷新", r.buttons[2], idcRefresh, btnSecondary)
	a.btnPause = a.createButton("暂停输入", r.buttons[3], idcPause, btnSecondary)
	a.btnAllow = a.createButton("允许新配对：开", r.buttons[4], idcAllow, btnSecondary)
}

func (a *app) createButton(text string, rc rect, id uintptr, role btnRole) uintptr {
	hwnd := a.createControl("BUTTON", text, wsChild|wsVisible|wsTabStop|bsOwnerDraw, 0,
		int(rc.left), int(rc.top), int(rc.right-rc.left), int(rc.bottom-rc.top), id)
	if hwnd != 0 {
		old, _, _ := procSetWindowLongPtrW.Call(hwnd, gwlWndProc, btnProcPtr)
		if old != 0 {
			a.buttons[hwnd] = &buttonState{oldProc: old, role: role}
		}
	}
	return hwnd
}

func (a *app) createFonts() {
	face := "Microsoft YaHei UI"
	a.fonts.header = a.createFont(12, 700, face)
	a.fonts.body = a.createFont(13, 400, face)
	a.fonts.value = a.createFont(13, 600, face)
	a.fonts.small = a.createFont(12, 400, face)
	a.fonts.btn = a.createFont(13, 600, face)
	a.fonts.mono = a.createFont(11, 400, "Consolas")
	a.fonts.code = a.createFont(14, 700, face)
}

func (a *app) createFont(px, weight int, face string) uintptr {
	fp := utf16Ptr(face)
	h, _, _ := procCreateFontW.Call(
		negInt(-a.s(px)), 0, 0, 0, uintptr(weight), 0, 0, 0,
		1, 0, 0, 5, 0, uintptr(unsafe.Pointer(fp)),
	)
	runtime.KeepAlive(fp)
	return h
}

func (a *app) destroyMainResources() {
	if a.memDC != 0 {
		if a.memOld != 0 {
			procSelectObject.Call(a.memDC, a.memOld)
		}
		if a.memBmp != 0 {
			procDeleteObject.Call(a.memBmp)
		}
		procDeleteDC.Call(a.memDC)
		a.memDC, a.memBmp, a.memOld = 0, 0, 0
		a.memW, a.memH = 0, 0
	}
	for _, f := range []uintptr{a.fonts.header, a.fonts.body, a.fonts.value, a.fonts.small, a.fonts.btn, a.fonts.mono, a.fonts.code} {
		if f != 0 {
			procDeleteObject.Call(f)
		}
	}
	a.fonts = uiFonts{}
	if a.whiteBrush != 0 {
		procDeleteObject.Call(a.whiteBrush)
		a.whiteBrush = 0
	}
}

func (a *app) pollLoop() {
	a.ctrl.Refresh()
	a.serviceTick()
	if r, _, _ := procPostMessageW.Call(a.hwnd, wmSnapshot, 0, 0); r == 0 {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		a.ctrl.Refresh()
		a.serviceTick()
		if r, _, _ := procPostMessageW.Call(a.hwnd, wmSnapshot, 0, 0); r == 0 {
			return
		}
	}
}

func (a *app) messageLoop() {
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	a := currentApp
	if a != nil && a.taskbarCreated != 0 && uint32(message) == a.taskbarCreated {
		a.trayAdded = false
		a.addTray()
		return 0
	}
	if a != nil {
		if hwnd == a.hwnd {
			switch uint32(message) {
			case wmCommand:
				a.onCommand(uint32(loword(wParam)), hiword(wParam), lParam)
				return 0
			case wmTrayCallback:
				switch lParam {
				case wmLButtonUp, wmLButtonDblClk:
					a.showWindow()
				case wmRButtonUp, wmContextMenu:
					a.showTrayMenu()
				}
				return 0
			case wmSnapshot:
				a.refreshUI()
				return 0
			case wmClose:
				a.hideWindow()
				return 0
			case wmDestroy:
				a.removeTray()
				procPostQuitMessage.Call(0)
				return 0
			case wmPaint:
				a.paintMainWindow()
				return 0
			case wmEraseBkgnd:
				return 1
			case wmSize:
				procInvalidateRect.Call(a.hwnd, 0, 0)
				return 0
			case wmDrawItem:
				a.onDrawItem((*drawItemStruct)(unsafe.Pointer(lParam)))
				return 1
			case wmMeasureItem:
				a.onMeasureItem((*measureItemStruct)(unsafe.Pointer(lParam)))
				return 1
			case wmCtlColorListbox:
				procSetBkColor.Call(wParam, colorRef(255, 255, 255))
				return a.whiteBrush
			}
		} else if a.indHwnd != 0 && hwnd == a.indHwnd {
			switch uint32(message) {
			case wmPaint:
				a.paintIndicator()
				return 0
			case wmEraseBkgnd:
				return 1
			case wmMouseActivate:
				return maNoActivate
			case wmNcHitTest:
				return htTransparent
			}
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
}

// buttonSubProc tracks mouse hover for the owner-drawn buttons (and lets the
// original button procedure handle everything else).
func buttonSubProc(hwnd, message, wParam, lParam uintptr) uintptr {
	a := currentApp
	if a != nil {
		if st, ok := a.buttons[hwnd]; ok {
			switch uint32(message) {
			case wmMouseMove:
				if !st.hover {
					st.hover = true
					tme := trackMouseEvent{
						cbSize:    uint32(unsafe.Sizeof(trackMouseEvent{})),
						dwFlags:   tmeLeave,
						hwndTrack: hwnd,
					}
					procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
					procInvalidateRect.Call(hwnd, 0, 0)
				}
			case wmMouseLeave:
				if st.hover {
					st.hover = false
					procInvalidateRect.Call(hwnd, 0, 0)
				}
			case wmNcDestroy:
				delete(a.buttons, hwnd)
			}
			if st.oldProc != 0 {
				r, _, _ := procCallWindowProcW.Call(st.oldProc, hwnd, message, wParam, lParam)
				return r
			}
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
}

func (a *app) onCommand(id uint32, code uint16, lParam uintptr) {
	switch id {
	case idcPairings:
		if lParam != 0 {
			a.updateDetail()
		}
	case idcApprove:
		a.actOnSelection(true)
	case idcReject:
		a.actOnSelection(false)
	case idcRefresh, idmRefresh:
		a.startAction(func() error {
			a.ctrl.Refresh()
			return nil
		})
	case idcPause, idmPause:
		a.startAction(a.ctrl.TogglePause)
	case idcAllow, idmAllow:
		a.startAction(a.ctrl.ToggleAllowPairing)
	case idmOpen:
		a.showWindow()
	case idmQuit:
		procDestroyWindow.Call(a.hwnd)
	}
}

func (a *app) startAction(fn func() error) {
	if !a.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.busy.Store(false)
		_ = fn()
		procPostMessageW.Call(a.hwnd, wmSnapshot, 0, 0)
	}()
}

func (a *app) actOnSelection(approve bool) {
	idx := a.selectedIndex()
	if idx < 0 || idx >= len(a.pendingIDs) {
		return
	}
	id := a.pendingIDs[idx]
	if approve {
		a.startAction(func() error { return a.ctrl.Approve(id) })
		return
	}
	a.startAction(func() error { return a.ctrl.Reject(id) })
}

func (a *app) selectedIndex() int {
	if a.lstPending == 0 {
		return -1
	}
	r, _, _ := procSendMessageW.Call(a.lstPending, lbGetCurSel, 0, 0)
	idx := int(int32(r))
	if idx < 0 {
		return -1
	}
	return idx
}

func (a *app) selectedID() string {
	idx := a.selectedIndex()
	if idx >= 0 && idx < len(a.pendingIDs) {
		return a.pendingIDs[idx]
	}
	return ""
}

func (a *app) refreshUI() {
	snap := a.ctrl.Snapshot()
	a.setStatusText(StatusLines(snap))
	a.setMessageText(a.ctrl.Message())
	setWindowText(a.btnPause, PauseButtonLabel(snap))
	setWindowText(a.btnAllow, AllowButtonLabel(snap))
	a.pauseActive = snap.HasStatus && !snap.Status.AcceptInput
	a.allowActive = snap.HasStatus && snap.Status.AllowPairing

	var pending []string
	if snap.HasStatus {
		pending = PendingItems(snap.Status.Pending, time.Now())
	}
	selID := a.selectedID()
	a.pendingIDs = a.pendingIDs[:0]
	if snap.HasStatus {
		for _, p := range snap.Status.Pending {
			a.pendingIDs = append(a.pendingIDs, p.ID)
		}
	}
	a.setListItems(pending)

	newSel := -1
	if selID != "" && snap.HasStatus {
		for i, p := range snap.Status.Pending {
			if p.ID == selID {
				newSel = i
				break
			}
		}
	}
	if newSel < 0 && len(pending) > 0 {
		newSel = 0
	}
	if newSel >= 0 {
		procSendMessageW.Call(a.lstPending, lbSetCurSel, uintptr(newSel), 0)
	}
	a.updateDetail()

	a.enable(a.btnPause, snap.HasStatus)
	a.enable(a.btnAllow, snap.HasStatus)
	hasSel := len(pending) > 0 && a.selectedIndex() >= 0
	a.enable(a.btnApprove, hasSel)
	a.enable(a.btnReject, hasSel)
	a.clearDisabledHover()

	procInvalidateRect.Call(a.hwnd, 0, 0)
	for hwnd := range a.buttons {
		procInvalidateRect.Call(hwnd, 0, 0)
	}
	a.updateTrayTooltip(TooltipText(snap))
	a.updateControlIndicator(snap)
}

// clearDisabledHover drops stale hover state from buttons that were just
// disabled so they do not keep their hover colour once re-enabled.
func (a *app) clearDisabledHover() {
	for hwnd, st := range a.buttons {
		if !st.hover {
			continue
		}
		if en, _, _ := procIsWindowEnabled.Call(hwnd); en == 0 {
			st.hover = false
		}
	}
}

func (a *app) resetButtonHover() {
	for hwnd, st := range a.buttons {
		if st.hover {
			st.hover = false
			procInvalidateRect.Call(hwnd, 0, 0)
		}
	}
}

func (a *app) setListItems(items []string) {
	procSendMessageW.Call(a.lstPending, lbResetContent, 0, 0)
	for _, item := range items {
		p := utf16Ptr(item)
		procSendMessageW.Call(a.lstPending, lbAddString, 0, uintptr(unsafe.Pointer(p)))
	}
}

func (a *app) updateDetail() {
	snap := a.ctrl.Snapshot()
	if !snap.HasStatus {
		a.setDetailText("服务未连接时无法查看配对请求。")
		return
	}
	pending := snap.Status.Pending
	idx := a.selectedIndex()
	if idx >= 0 && idx < len(pending) {
		a.setDetailText(PendingDetail(pending[idx], time.Now()))
		return
	}
	if len(pending) == 0 {
		a.setDetailText("当前没有待配对请求。\r\nMac 端发起配对后，这里会显示请求与 6 位验证码。")
		return
	}
	a.setDetailText("选择上方请求查看详情，核对 6 位验证码后批准或拒绝。")
}

// ---- Status / detail text presentation ----

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var out []string
	for _, ln := range strings.Split(text, "\n") {
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// parseKV splits a "label：value" line produced by state.go into its label
// and value parts. Lines without a colon are paragraphs.
func parseKV(line string) (label, value string, ok bool) {
	idx := strings.Index(line, "：")
	if idx <= 0 {
		return "", "", false
	}
	return line[:idx], line[idx+len("："):], true
}

func statusDotFor(label, value string) uint32 {
	switch label {
	case "服务状态":
		switch {
		case strings.HasPrefix(value, "运行中"):
			return colGreenDot
		case strings.HasPrefix(value, "未运行"):
			return colRedDot
		}
		return colGrayDot
	case "输入接收":
		switch {
		case strings.HasPrefix(value, "已开启"):
			return colGreenDot
		case strings.HasPrefix(value, "已暂停"):
			return colAmberDot
		}
		return colGrayDot
	case "新配对":
		if strings.HasPrefix(value, "允许") {
			return colGreenDot
		}
		return colGrayDot
	case "当前会话":
		switch {
		case strings.Contains(value, "控制中"):
			return colGreenDot
		case strings.Contains(value, "已连接"):
			return colAmberDot
		}
		return colGrayDot
	}
	return 0
}

func (a *app) setStatusText(text string) {
	a.statusText = text
	var rows []statusRow
	for _, ln := range splitLines(text) {
		if label, value, ok := parseKV(ln); ok {
			rows = append(rows, statusRow{
				label:      label,
				value:      value,
				dot:        statusDotFor(label, value),
				errorValue: label == "错误",
			})
		} else {
			rows = append(rows, statusRow{value: ln, para: true})
		}
	}
	a.statusRows = rows
}

func (a *app) setDetailText(text string) {
	a.detailText = text
	var rows []detailRow
	for _, ln := range splitLines(text) {
		if label, value, ok := parseKV(ln); ok {
			kind := detailNormal
			switch label {
			case "验证码":
				kind = detailCode
			case "指纹":
				kind = detailMono
			}
			rows = append(rows, detailRow{label: label, value: value, kind: kind})
		} else {
			rows = append(rows, detailRow{value: ln, kind: detailParagraph})
		}
	}
	a.detailRows = rows
}

func (a *app) setMessageText(text string) {
	a.messageText = text
}

func messageColor(msg string) uint32 {
	if msg == "" {
		return 0
	}
	if strings.HasPrefix(msg, "操作失败") {
		return colDanger
	}
	return colSuccess
}

// splitCode separates the 6-digit verification code from the trailing hint in
// the "验证码" detail value so the code can be drawn with emphasis.
func splitCode(value string) (code, rest string) {
	if i := strings.Index(value, "（"); i > 0 {
		return value[:i], value[i:]
	}
	return value, ""
}

func splitPendingHeader(text string) (title, suffix string) {
	if i := strings.Index(text, "（"); i > 0 {
		return text[:i], text[i:]
	}
	return text, ""
}

// ---- GDI text helpers ----

func (a *app) drawText(hdc, font uintptr, text string, x, y, w, h int, argb uint32, flags uint32) int {
	if hdc == 0 || font == 0 || text == "" {
		return 0
	}
	old, _, _ := procSelectObject.Call(hdc, font)
	procSetBkMode.Call(hdc, transparentBkMode)
	procSetTextColor.Call(hdc, colorRef(byte(argb>>16), byte(argb>>8), byte(argb)))
	rc := rect{left: int32(x), top: int32(y), right: int32(x + w), bottom: int32(y + h)}
	p := utf16Ptr(text)
	r, _, _ := procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(flags))
	runtime.KeepAlive(p)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
	return int(int32(r))
}

func (a *app) measureText(hdc, font uintptr, text string, width int, flags uint32) (int, int) {
	if hdc == 0 || font == 0 || text == "" {
		return 0, 0
	}
	old, _, _ := procSelectObject.Call(hdc, font)
	rc := rect{left: 0, top: 0, right: int32(width), bottom: 0}
	p := utf16Ptr(text)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtCalcRect))
	runtime.KeepAlive(p)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
	return int(rc.right - rc.left), int(rc.bottom - rc.top)
}

func (a *app) fillRectGDI(hdc uintptr, x, y, w, h int, argb uint32) {
	if hdc == 0 {
		return
	}
	br, _, _ := procCreateSolidBrush.Call(colorRef(byte(argb>>16), byte(argb>>8), byte(argb)))
	if br == 0 {
		return
	}
	rc := rect{left: int32(x), top: int32(y), right: int32(x + w), bottom: int32(y + h)}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), br)
	procDeleteObject.Call(br)
}

func getWindowText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [256]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func listItemText(hwnd uintptr, itemID uint32) string {
	n, _, _ := procSendMessageW.Call(hwnd, lbGetTextLen, uintptr(itemID), 0)
	if int32(n) <= 0 {
		return ""
	}
	buf := make([]uint16, int(n)+1)
	procSendMessageW.Call(hwnd, lbGetText, uintptr(itemID), uintptr(unsafe.Pointer(&buf[0])))
	return windows.UTF16ToString(buf)
}

// ---- Main window painting ----

func (a *app) paintMainWindow() {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	var rc rect
	procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := int(rc.right-rc.left), int(rc.bottom-rc.top)
	if w <= 0 || h <= 0 {
		return
	}
	mem := a.ensureBackBuffer(hdc, w, h)
	if mem == 0 {
		a.paintMain(hdc, w, h)
		return
	}
	a.paintMain(mem, w, h)
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), mem, 0, 0, srcCopy)
}

func (a *app) ensureBackBuffer(ref uintptr, w, h int) uintptr {
	if a.memDC != 0 && a.memW == w && a.memH == h {
		return a.memDC
	}
	if a.memDC != 0 {
		if a.memOld != 0 {
			procSelectObject.Call(a.memDC, a.memOld)
		}
		if a.memBmp != 0 {
			procDeleteObject.Call(a.memBmp)
		}
		procDeleteDC.Call(a.memDC)
		a.memDC, a.memBmp, a.memOld = 0, 0, 0
	}
	dc, _, _ := procCreateCompatibleDC.Call(ref)
	if dc == 0 {
		return 0
	}
	bmp, _, _ := procCreateCompatibleBitmap.Call(ref, uintptr(w), uintptr(h))
	if bmp == 0 {
		procDeleteDC.Call(dc)
		return 0
	}
	old, _, _ := procSelectObject.Call(dc, bmp)
	a.memDC, a.memBmp, a.memOld = dc, bmp, old
	a.memW, a.memH = w, h
	return dc
}

func (a *app) statusRowLayout(hdc uintptr, r mainRects) []statusRowDraw {
	contentW := int(r.card1.right-r.card1.left) - 2*a.s(uiCardPadX)
	startY := int(r.card1.top) + a.s(uiCardPadY) + a.s(uiHeaderH) + a.s(uiHeaderGap)
	limit := int(r.card1.bottom) - a.s(uiCardPadY)
	rowH := a.s(uiStatusRowH)
	if avail := limit - startY; avail > 0 && uiStatusRows*rowH > avail {
		rowH = avail / uiStatusRows
	}
	y := startY
	out := make([]statusRowDraw, 0, len(a.statusRows))
	for _, row := range a.statusRows {
		h := rowH
		if row.para {
			_, mh := a.measureText(hdc, a.fonts.body, row.value, contentW, dtLeft|dtWordBreak|dtNoPrefix)
			h = mh + a.s(4)
			if h < rowH {
				h = rowH
			}
		}
		if y+h > limit {
			break
		}
		out = append(out, statusRowDraw{row: row, y: y, h: h})
		y += h
	}
	return out
}

func (a *app) drawCardShape(g *gfx, r rect) {
	bw := float32(a.s(1))
	rad := float32(a.s(uiCardRadius))
	x, y := float32(r.left), float32(r.top)
	w, h := float32(r.right-r.left), float32(r.bottom-r.top)
	g.fillRoundRect(x, y, w, h, rad, colCardBorder)
	g.fillRoundRect(x+bw, y+bw, w-2*bw, h-2*bw, maxFloat(rad-bw, 0), colCard)
}

func (a *app) drawPanelShape(g *gfx, r rect) {
	bw := float32(a.s(1))
	rad := float32(a.s(uiDetailRadius))
	x, y := float32(r.left), float32(r.top)
	w, h := float32(r.right-r.left), float32(r.bottom-r.top)
	g.fillRoundRect(x, y, w, h, rad, colInsetBorder)
	g.fillRoundRect(x+bw, y+bw, w-2*bw, h-2*bw, maxFloat(rad-bw, 0), colInset)
}

func (a *app) paintMain(hdc uintptr, w, h int) {
	r := a.mainRects()
	rows := a.statusRowLayout(hdc, r)

	if g := newGfxFromHDC(hdc); g != nil {
		g.fillRect(0, 0, float32(w), float32(h), colBg)
		a.drawCardShape(g, r.card1)
		a.drawCardShape(g, r.card2)
		a.drawPanelShape(g, r.detail)
		valueX := float32(r.card1.left) + float32(a.s(uiCardPadX)+a.s(uiStatusLabelW))
		for _, sr := range rows {
			if sr.row.para || sr.row.dot == 0 {
				continue
			}
			cy := float32(sr.y) + float32(sr.h)/2
			rad := float32(a.s(4))
			g.fillEllipse(valueX+float32(a.s(4)), cy, rad, rad, sr.row.dot)
		}
		g.close()
	} else {
		a.fillRectGDI(hdc, 0, 0, w, h, colBg)
	}
	a.drawMainText(hdc, r, rows)
}

func (a *app) drawMainText(hdc uintptr, r mainRects, rows []statusRowDraw) {
	padX := a.s(uiCardPadX)
	padY := a.s(uiCardPadY)

	// Card 1: connection status.
	cx := int(r.card1.left) + padX
	hy := int(r.card1.top) + padY
	a.drawText(hdc, a.fonts.header, statusHeaderText, cx, hy, a.s(240), a.s(uiHeaderH), colTextSecondary,
		dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)

	labelW := a.s(uiStatusLabelW)
	valueX := cx + labelW
	valueTextX := valueX + a.s(16)
	contentRight := int(r.card1.right) - padX
	for _, sr := range rows {
		if sr.row.para {
			a.drawText(hdc, a.fonts.body, sr.row.value, cx, sr.y, contentRight-cx, sr.h, colTextSecondary,
				dtLeft|dtWordBreak|dtNoPrefix)
			continue
		}
		a.drawText(hdc, a.fonts.body, sr.row.label, cx, sr.y, labelW-a.s(8), sr.h, colTextSecondary,
			dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
		color := uint32(colTextPrimary)
		if sr.row.errorValue {
			color = colDanger
		}
		a.drawText(hdc, a.fonts.value, sr.row.value, valueTextX, sr.y, contentRight-valueTextX, sr.h, color,
			dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
	}

	// Card 2: pending requests header.
	hx := int(r.card2.left) + padX
	hy2 := int(r.card2.top) + padY
	title, suffix := splitPendingHeader(pendingHeaderText)
	tw, _ := a.measureText(hdc, a.fonts.value, title, 0, dtLeft|dtSingleLine|dtNoPrefix)
	a.drawText(hdc, a.fonts.value, title, hx, hy2, tw+a.s(4), a.s(uiCard2HeaderH), colTextPrimary,
		dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
	if suffix != "" {
		sx := hx + tw + a.s(2)
		a.drawText(hdc, a.fonts.small, suffix, sx, hy2, int(r.card2.right)-padX-sx, a.s(uiCard2HeaderH), colTextSecondary,
			dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
	}

	a.drawDetailText(hdc, r.detail)

	if msg := a.messageText; msg != "" {
		a.drawText(hdc, a.fonts.small, msg, int(r.msg.left), int(r.msg.top), int(r.msg.right-r.msg.left), int(r.msg.bottom-r.msg.top),
			messageColor(msg), dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
	}
}

func (a *app) drawDetailText(hdc uintptr, panel rect) {
	pad := a.s(uiDetailPad)
	innerX := int(panel.left) + pad
	innerY := int(panel.top) + pad
	innerW := int(panel.right-panel.left) - 2*pad
	innerH := int(panel.bottom-panel.top) - 2*pad
	labelW := a.s(uiDetailLabelW)
	valueX := innerX + labelW
	valueW := innerX + innerW - valueX

	// A detail block made only of plain sentences (empty / unconnected /
	// prompt states) is drawn as a vertically centred paragraph block.
	allPara := len(a.detailRows) > 0
	for _, row := range a.detailRows {
		if row.kind != detailParagraph {
			allPara = false
			break
		}
	}
	if allPara {
		heights := make([]int, len(a.detailRows))
		total := 0
		for i, row := range a.detailRows {
			_, hh := a.measureText(hdc, a.fonts.body, row.value, innerW, dtLeft|dtWordBreak|dtNoPrefix)
			heights[i] = hh + a.s(4)
			total += heights[i]
		}
		y := innerY + (innerH-total)/2
		if y < innerY {
			y = innerY
		}
		for i, row := range a.detailRows {
			if y+heights[i] > innerY+innerH {
				break
			}
			a.drawText(hdc, a.fonts.body, row.value, innerX, y, innerW, heights[i], colTextSecondary,
				dtLeft|dtWordBreak|dtNoPrefix)
			y += heights[i]
		}
		return
	}

	rowH := a.s(uiDetailRowH)
	if n := len(a.detailRows); n > 0 && n*rowH > innerH {
		rowH = innerH / n
	}
	if minH := a.s(12); rowH < minH {
		rowH = minH
	}
	y := innerY
	for _, row := range a.detailRows {
		if y+rowH > innerY+innerH {
			break
		}
		if row.kind == detailParagraph {
			a.drawText(hdc, a.fonts.body, row.value, innerX, y, innerW, rowH, colTextSecondary,
				dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
			y += rowH
			continue
		}
		a.drawText(hdc, a.fonts.small, row.label, innerX, y, labelW-a.s(8), rowH, colTextSecondary,
			dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
		switch row.kind {
		case detailMono:
			a.drawText(hdc, a.fonts.mono, row.value, valueX, y, valueW, rowH, colMonoText,
				dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		case detailCode:
			code, rest := splitCode(row.value)
			a.drawText(hdc, a.fonts.code, code, valueX, y, valueW, rowH, colAccent,
				dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
			if rest != "" {
				cw, _ := a.measureText(hdc, a.fonts.code, code, 0, dtLeft|dtSingleLine|dtNoPrefix)
				rx := valueX + cw + a.s(4)
				a.drawText(hdc, a.fonts.small, rest, rx, y, valueX+valueW-rx, rowH, colTextSecondary,
					dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
			}
		default:
			a.drawText(hdc, a.fonts.body, row.value, valueX, y, valueW, rowH, colTextBody,
				dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		}
		y += rowH
	}
}

// ---- Owner-drawn controls ----

func (a *app) onMeasureItem(m *measureItemStruct) {
	if m == nil {
		return
	}
	if m.ctlType == odtListbox {
		m.itemHeight = uint32(a.s(uiListRowH))
	}
}

func (a *app) onDrawItem(d *drawItemStruct) {
	if d == nil {
		return
	}
	switch d.ctlType {
	case odtButton:
		a.drawButton(d)
	case odtListbox:
		a.drawListRow(d)
	}
}

func (a *app) drawButton(d *drawItemStruct) {
	rc := d.rcItem
	x, y, w, h := int(rc.left), int(rc.top), int(rc.right-rc.left), int(rc.bottom-rc.top)
	if w <= 0 || h <= 0 {
		return
	}
	role := btnSecondary
	hover := false
	if st := a.buttons[d.hwndItem]; st != nil {
		role = st.role
		hover = st.hover
	}
	pressed := d.itemState&odsSelected != 0
	disabled := d.itemState&odsDisabled != 0
	if !disabled {
		if en, _, _ := procIsWindowEnabled.Call(d.hwndItem); en == 0 {
			disabled = true
		}
	}
	bg, border, fg := a.buttonColors(d.ctlID, role, hover, pressed, disabled)
	if g := newGfxFromHDC(d.hdc); g != nil {
		rad := float32(a.s(uiBtnRadius))
		bw := float32(a.s(1))
		// Fill the corners outside the rounded shape with the window
		// background so no stale pixels show through on repaint.
		g.fillRect(float32(x), float32(y), float32(w), float32(h), colBg)
		g.fillRoundRect(float32(x), float32(y), float32(w), float32(h), rad, border)
		if float32(w) > 2*bw && float32(h) > 2*bw {
			g.fillRoundRect(float32(x)+bw, float32(y)+bw, float32(w)-2*bw, float32(h)-2*bw, maxFloat(rad-bw, 0), bg)
		}
		g.close()
	} else {
		a.fillRectGDI(d.hdc, x, y, w, h, bg)
	}
	label := getWindowText(d.hwndItem)
	a.drawText(d.hdc, a.fonts.btn, label, x, y, w, h, fg, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
}

func (a *app) buttonColors(ctlID uint32, role btnRole, hover, pressed, disabled bool) (bg, border, fg uint32) {
	if disabled {
		if role == btnPrimary {
			return colAccentSoftBorder, colAccentSoftBorder, colWhite
		}
		return colInset, colCardBorder, colGrayDot
	}
	switch role {
	case btnPrimary:
		switch {
		case pressed:
			return colAccentPress, colAccentPress, colWhite
		case hover:
			return colAccentHover, colAccentHover, colWhite
		default:
			return colAccent, colAccent, colWhite
		}
	case btnDanger:
		switch {
		case pressed:
			return colDangerPress, colDangerSoftBorder, colDanger
		case hover:
			return colDangerSoft, colDangerSoftBorder, colDanger
		default:
			return colCard, colDangerSoftBorder, colDanger
		}
	default:
		// Toggle buttons get a tinted style while their state is active.
		switch ctlID {
		case idcPause:
			if a.pauseActive {
				switch {
				case pressed:
					return colAmberPress, colAmberBorder, colAmberText
				case hover:
					return colAmberHover, colAmberBorder, colAmberText
				default:
					return colAmberSoft, colAmberSoftBorder, colAmberText
				}
			}
		case idcAllow:
			if a.allowActive {
				switch {
				case pressed:
					return colAccentSoftBorder, colAccentSoftBorder, colAccentText
				case hover:
					return 0xFFDBEAFE, colAccentSoftBorder, colAccentText
				default:
					return colAccentSoft, colAccentSoftBorder, colAccentText
				}
			}
		}
		switch {
		case pressed:
			return colCardBorder, colCardBorder, colTextBody
		case hover:
			return colInset, colCardBorder, colTextBody
		default:
			return colCard, 0xFFD4D4D8, colTextBody
		}
	}
}

func (a *app) drawListRow(d *drawItemStruct) {
	rc := d.rcItem
	x, y, w, h := int(rc.left), int(rc.top), int(rc.right-rc.left), int(rc.bottom-rc.top)
	if w <= 0 || h <= 0 {
		return
	}
	empty := int32(d.itemID) < 0
	selected := !empty && d.itemState&odsSelected != 0

	// White row background so the list box blends into the white card.
	if g := newGfxFromHDC(d.hdc); g != nil {
		g.fillRect(float32(x), float32(y), float32(w), float32(h), colCard)
		if selected {
			insetX := float32(a.s(4))
			insetY := float32(a.s(2))
			px, py := float32(x)+insetX, float32(y)+insetY
			pw, ph := float32(w)-2*insetX, float32(h)-2*insetY
			rad := float32(a.s(8))
			bw := float32(a.s(1))
			g.fillRoundRect(px, py, pw, ph, rad, colAccentSoftBorder)
			g.fillRoundRect(px+bw, py+bw, pw-2*bw, ph-2*bw, maxFloat(rad-bw, 0), colAccentSoft)
			barW := float32(a.s(3))
			barH := float32(a.s(14))
			barX := px + float32(a.s(6))
			barY := py + (ph-barH)/2
			g.fillRoundRect(barX, barY, barW, barH, barW/2, colAccent)
		}
		g.close()
	} else {
		a.fillRectGDI(d.hdc, x, y, w, h, colCard)
	}
	if empty {
		return
	}
	text := listItemText(d.hwndItem, d.itemID)
	font := a.fonts.body
	color := uint32(colTextBody)
	if selected {
		font = a.fonts.value
		color = colAccentText
	}
	tx := x + a.s(18)
	a.drawText(d.hdc, font, text, tx, y, w-(tx-x)-a.s(10), h, color, dtLeft|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
}

// ---- Window visibility / tray ----

func (a *app) showWindow() {
	if a.hwnd == 0 {
		return
	}
	if iconic, _, _ := procIsIconic.Call(a.hwnd); iconic != 0 {
		procShowWindow.Call(a.hwnd, swRestore)
	} else {
		procShowWindow.Call(a.hwnd, swShow)
	}
	procSetForegroundWindow.Call(a.hwnd)
	procUpdateWindow.Call(a.hwnd)
	a.resetButtonHover()
	a.refreshUI()
}

func (a *app) hideWindow() {
	if a.hwnd != 0 {
		procShowWindow.Call(a.hwnd, swHide)
	}
}

func (a *app) trayData(flags uint32, tip string) notifyIconData {
	var nid notifyIconData
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	nid.uFlags = flags
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = a.hIcon
	copyUTF16(nid.szTip[:], tip)
	return nid
}

func (a *app) addTray() {
	if a.hwnd == 0 {
		return
	}
	nid := a.trayData(nifMessage|nifIcon|nifTip, TooltipText(a.ctrl.Snapshot()))
	r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	a.trayAdded = r != 0
}

func (a *app) updateTrayTooltip(tip string) {
	if a.hwnd == 0 {
		return
	}
	if !a.trayAdded {
		a.addTray()
		return
	}
	nid := a.trayData(nifTip, tip)
	r, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		a.trayAdded = false
		a.addTray()
	}
}

func (a *app) removeTray() {
	if !a.trayAdded || a.hwnd == 0 {
		return
	}
	nid := a.trayData(0, "")
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	a.trayAdded = false
}

// notifyBalloon shows a tray balloon with title and text. An empty text clears
// the current balloon.
func (a *app) notifyBalloon(title, text string) {
	if a.hwnd == 0 || !a.trayAdded {
		return
	}
	nid := a.trayData(nifInfo, "")
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], text)
	nid.dwInfoFlags = niifInfo
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (a *app) showTrayMenu() {
	snap := a.ctrl.Snapshot()
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendItem := func(flags uintptr, id uintptr, text string) {
		if text == "" {
			procAppendMenuW.Call(menu, flags, id, 0)
			return
		}
		p := utf16Ptr(text)
		procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
	}

	appendItem(mfString|mfGrayed, 0, ConnectionSummary(snap))
	if snap.HasStatus && len(snap.Status.Pending) > 0 {
		appendItem(mfString|mfGrayed, 0, fmt.Sprintf("待配对请求：%d 个", len(snap.Status.Pending)))
	}
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, idmOpen, "打开配对审批窗口")
	appendItem(mfString, idmRefresh, "立即刷新")
	appendItem(mfSeparator, 0, "")

	pauseFlags := uintptr(mfString)
	allowFlags := uintptr(mfString)
	if !snap.HasStatus {
		pauseFlags |= mfGrayed
		allowFlags |= mfGrayed
	}
	appendItem(pauseFlags, idmPause, PauseButtonLabel(snap))
	if snap.HasStatus && snap.Status.AllowPairing {
		allowFlags |= mfChecked
	}
	appendItem(allowFlags, idmAllow, "允许新配对")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, idmQuit, "退出 LanInput 托盘")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(a.hwnd)
	procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmBottomAlign,
		uintptr(pt.x), uintptr(pt.y),
		0, a.hwnd, 0,
	)
	procPostMessageW.Call(a.hwnd, wmNull, 0, 0)
}
