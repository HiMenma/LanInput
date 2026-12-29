//go:build windows

package companion

import (
	"errors"
	"fmt"
	"runtime"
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

type app struct {
	hwnd           uintptr
	taskbarCreated uint32
	hInstance      uintptr
	hIcon          uintptr
	font           uintptr
	ownIcon        bool
	trayAdded      bool
	mutex          windows.Handle

	ctrl *Controller

	lblStatus  uintptr
	lblPending uintptr
	lstPending uintptr
	lblDetail  uintptr
	btnApprove uintptr
	btnReject  uintptr
	btnRefresh uintptr
	btnPause   uintptr
	btnAllow   uintptr
	lblMessage uintptr

	indHwnd        uintptr
	indVisible     bool
	indTitle       string
	indDetail      string
	indBgBrush     uintptr
	indAccentBrush uintptr
	indTitleFont   uintptr
	indDetailFont  uintptr

	pendingIDs []string
	busy       atomic.Bool
}

var (
	currentApp *app
	wndProcPtr = windows.NewCallback(wndProc)
)

// Run starts the tray companion and blocks until the user quits it.
func Run() error {
	runtime.LockOSThread()

	a := &app{ctrl: NewController(PipeClient{})}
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
		hbrBackground: colorWindow + 1,
		lpszClassName: className,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("RegisterClassExW: %w", err)
	}

	title := utf16Ptr("LanInput 托盘伴侣")
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsCaption|wsSysMenu|wsMinimizeBox,
		cwUseDefault, cwUseDefault, 600, 600,
		0, 0, a.hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", err)
	}
	a.hwnd = hwnd
	a.font, _, _ = procGetStockObject.Call(defaultGUIFont)
	a.createControls()
	a.addTray()
	a.createIndicator()
	a.refreshUI()
	a.showWindow()

	go a.pollLoop()
	a.messageLoop()

	a.removeTray()
	a.destroyIndicator()
	if a.ownIcon && a.hIcon != 0 {
		procDestroyIcon.Call(a.hIcon)
	}
	currentApp = nil
	return nil
}

func loadCursor(id uintptr) uintptr {
	c, _, _ := procLoadCursorW.Call(0, id)
	return c
}

func (a *app) createControls() {
	const left = 16
	const width = 552

	a.createControl("STATIC", "连接状态", wsChild|wsVisible|ssLeft|ssNoprefix, 0, left, 12, 300, 18, 0)
	a.lblStatus = a.createControl("STATIC", "", wsChild|wsVisible|ssLeft|ssNoprefix, 0, left, 32, width, 112, 0)

	a.lblPending = a.createControl("STATIC", "待配对请求（核对 6 位验证码后再批准或拒绝）", wsChild|wsVisible|ssLeft|ssNoprefix, 0, left, 152, width, 18, 0)
	a.lstPending = a.createControl("LISTBOX", "", wsChild|wsVisible|wsBorder|wsVScroll|lbsNotify|lbsNoIntegralHeight|wsTabStop, 0, left, 174, width, 110, idcPairings)
	a.lblDetail = a.createControl("STATIC", "", wsChild|wsVisible|ssLeft|ssNoprefix, 0, left, 290, width, 112, 0)

	a.btnApprove = a.createControl("BUTTON", "批准", wsChild|wsVisible|wsTabStop|bsDefPushButton, 0, left, 408, 110, 30, idcApprove)
	a.btnReject = a.createControl("BUTTON", "拒绝", wsChild|wsVisible|wsTabStop|bsPushButton, 0, left+118, 408, 110, 30, idcReject)
	a.btnRefresh = a.createControl("BUTTON", "刷新", wsChild|wsVisible|wsTabStop|bsPushButton, 0, left+236, 408, 110, 30, idcRefresh)

	a.btnPause = a.createControl("BUTTON", "暂停输入", wsChild|wsVisible|wsTabStop|bsPushButton, 0, left, 446, 170, 30, idcPause)
	a.btnAllow = a.createControl("BUTTON", "允许新配对：开", wsChild|wsVisible|wsTabStop|bsPushButton, 0, left+178, 446, 180, 30, idcAllow)

	a.lblMessage = a.createControl("STATIC", "", wsChild|wsVisible|ssLeft|ssNoprefix, 0, left, 484, width, 40, 0)
}

func (a *app) pollLoop() {
	a.ctrl.Refresh()
	if r, _, _ := procPostMessageW.Call(a.hwnd, wmSnapshot, 0, 0); r == 0 {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		a.ctrl.Refresh()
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
	setWindowText(a.lblStatus, StatusLines(snap))
	setWindowText(a.lblMessage, a.ctrl.Message())
	setWindowText(a.btnPause, PauseButtonLabel(snap))
	setWindowText(a.btnAllow, AllowButtonLabel(snap))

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

	a.updateTrayTooltip(TooltipText(snap))
	a.updateControlIndicator(snap)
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
		setWindowText(a.lblDetail, "服务未连接时无法查看配对请求。")
		return
	}
	pending := snap.Status.Pending
	idx := a.selectedIndex()
	if idx >= 0 && idx < len(pending) {
		setWindowText(a.lblDetail, PendingDetail(pending[idx], time.Now()))
		return
	}
	if len(pending) == 0 {
		setWindowText(a.lblDetail, "当前没有待配对请求。\r\nMac 端发起配对后，这里会显示请求与 6 位验证码。")
		return
	}
	setWindowText(a.lblDetail, "选择上方请求查看详情，核对 6 位验证码后批准或拒绝。")
}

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
