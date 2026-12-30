//go:build windows

package companion

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 constants used by the tray companion.
const (
	wsOverlapped   = 0x00000000
	wsPopup        = 0x80000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsChild        = 0x40000000
	wsVisible      = 0x10000000
	wsTabStop      = 0x00010000
	wsVScroll      = 0x00200000
	wsBorder       = 0x00800000
	wsClipChildren = 0x02000000
	wsExClientEdge = 0x00000200

	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	csVRedraw = 0x0001
	csHRedraw = 0x0002

	ssLeft     = 0x00000000
	ssNoprefix = 0x00000080

	bsPushButton    = 0x00000000
	bsDefPushButton = 0x00000001
	bsOwnerDraw     = 0x0000000B

	lbsNotify           = 0x00000001
	lbsOwnerDrawFixed   = 0x00000010
	lbsHasStrings       = 0x00000040
	lbsNoIntegralHeight = 0x00000100

	odsSelected = 0x0001
	odsDisabled = 0x0004

	odtListbox = 2
	odtButton  = 4

	cwUseDefault = 0x80000000

	wmNull            = 0x0000
	wmCreate          = 0x0001
	wmDestroy         = 0x0002
	wmSize            = 0x0005
	wmSetText         = 0x000C
	wmPaint           = 0x000F
	wmClose           = 0x0010
	wmQuit            = 0x0012
	wmEraseBkgnd      = 0x0014
	wmDrawItem        = 0x002B
	wmMeasureItem     = 0x002C
	wmMouseActivate   = 0x0021
	wmSetFont         = 0x0030
	wmContextMenu     = 0x007B
	wmNcDestroy       = 0x0082
	wmNcHitTest       = 0x0084
	wmCommand         = 0x0111
	wmTimer           = 0x0113
	wmCtlColorListbox = 0x0134
	wmMouseMove       = 0x0200
	wmLButtonUp       = 0x0202
	wmLButtonDblClk   = 0x0203
	wmRButtonUp       = 0x0205
	wmMouseLeave      = 0x02A3
	wmApp             = 0x8000

	tmeLeave   = 0x00000002
	gwlWndProc = ^uintptr(3)
	ulwAlpha   = 0x00000002
	srcCopy    = 0x00CC0020

	maNoActivate  = 3
	htTransparent = ^uintptr(0)

	lbAddString    = 0x0180
	lbResetContent = 0x0184
	lbSetCurSel    = 0x0186
	lbGetCurSel    = 0x0188
	lbGetText      = 0x0189
	lbGetTextLen   = 0x018A
	lbErr          = -1

	mfString       = 0x00000000
	mfGrayed       = 0x00000001
	mfChecked      = 0x00000008
	mfSeparator    = 0x00000800
	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	nimAdd     = 0
	nimModify  = 1
	nimDelete  = 2
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010
	niifInfo   = 0x00000001

	swHide    = 0
	swShow    = 5
	swRestore = 9

	swpNoActivate = 0x0010
	swpShowWindow = 0x0040
	hwndTopmost   = ^uintptr(0)

	spiGetWorkArea = 0x0030
	smCxScreen     = 0

	transparentBkMode = 1
	dtLeft            = 0x00000000
	dtCenter          = 0x00000001
	dtVCenter         = 0x00000004
	dtWordBreak       = 0x00000010
	dtSingleLine      = 0x00000020
	dtCalcRect        = 0x00000400
	dtNoPrefix        = 0x00000800
	dtEndEllipsis     = 0x00008000

	dibRGBColors   = 0
	defaultGUIFont = 17
	idcArrow       = 32512
	idiApplication = 32512
	colorWindow    = 5
)

// Win32 structures. Layouts match the 64-bit Windows SDK headers.
type point struct {
	x int32
	y int32
}

type rect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       point
	lPrivate uint32
}

type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bitmapInfo struct {
	header bitmapInfoHeader
	colors [1]uint32
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

// drawItemStruct matches DRAWITEMSTRUCT (64-bit layout).
type drawItemStruct struct {
	ctlType    uint32
	ctlID      uint32
	itemID     uint32
	itemAction uint32
	itemState  uint32
	_          uint32
	hwndItem   uintptr
	hdc        uintptr
	rcItem     rect
	itemData   uintptr
}

// measureItemStruct matches MEASUREITEMSTRUCT (64-bit layout).
type measureItemStruct struct {
	ctlType    uint32
	ctlID      uint32
	itemID     uint32
	itemWidth  uint32
	itemHeight uint32
	_          uint32
	itemData   uintptr
}

// trackMouseEvent matches TRACKMOUSEEVENT (64-bit layout).
type trackMouseEvent struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

// blendFunction matches BLENDFUNCTION.
type blendFunction struct {
	blendOp             byte
	blendFlags          byte
	sourceConstantAlpha byte
	alphaFormat         byte
}

// pointF matches GDI+ PointF.
type pointF struct {
	x float32
	y float32
}

// rectF matches GDI+ RectF.
type rectF struct {
	x      float32
	y      float32
	width  float32
	height float32
}

// logFont matches LOGFONTW (92 bytes).
type logFont struct {
	height         int32
	width          int32
	escapement     int32
	orientation    int32
	weight         int32
	italic         uint8
	underline      uint8
	strikeOut      uint8
	charSet        uint8
	outPrecision   uint8
	clipPrecision  uint8
	quality        uint8
	pitchAndFamily uint8
	faceName       [32]uint16
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procRegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procLoadIconW                     = user32.NewProc("LoadIconW")
	procCreatePopupMenu               = user32.NewProc("CreatePopupMenu")
	procAppendMenuW                   = user32.NewProc("AppendMenuW")
	procTrackPopupMenu                = user32.NewProc("TrackPopupMenu")
	procDestroyMenu                   = user32.NewProc("DestroyMenu")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procUpdateWindow                  = user32.NewProc("UpdateWindow")
	procSetWindowTextW                = user32.NewProc("SetWindowTextW")
	procEnableWindow                  = user32.NewProc("EnableWindow")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procIsIconic                      = user32.NewProc("IsIconic")
	procCreateIconIndirect            = user32.NewProc("CreateIconIndirect")
	procDestroyIcon                   = user32.NewProc("DestroyIcon")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procInvalidateRect                = user32.NewProc("InvalidateRect")
	procSystemParametersInfoW         = user32.NewProc("SystemParametersInfoW")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procBeginPaint                    = user32.NewProc("BeginPaint")
	procEndPaint                      = user32.NewProc("EndPaint")
	procFillRect                      = user32.NewProc("FillRect")
	procDrawTextW                     = user32.NewProc("DrawTextW")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procGetWindowTextW                = user32.NewProc("GetWindowTextW")
	procAdjustWindowRectEx            = user32.NewProc("AdjustWindowRectEx")
	procUpdateLayeredWindow           = user32.NewProc("UpdateLayeredWindow")
	procSetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW               = user32.NewProc("CallWindowProcW")
	procTrackMouseEvent               = user32.NewProc("TrackMouseEvent")
	procIsWindowEnabled               = user32.NewProc("IsWindowEnabled")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procGetDpiForSystem               = user32.NewProc("GetDpiForSystem")

	procGetStockObject         = gdi32.NewProc("GetStockObject")
	procCreateDIBSection       = gdi32.NewProc("CreateDIBSection")
	procCreateBitmap           = gdi32.NewProc("CreateBitmap")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	procCreateFontW            = gdi32.NewProc("CreateFontW")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procSetBkMode              = gdi32.NewProc("SetBkMode")
	procSetBkColor             = gdi32.NewProc("SetBkColor")
	procSetTextColor           = gdi32.NewProc("SetTextColor")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDeviceCaps          = gdi32.NewProc("GetDeviceCaps")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")

	procDwmSetWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

func loword(v uintptr) uint16 { return uint16(v & 0xffff) }
func hiword(v uintptr) uint16 { return uint16((v >> 16) & 0xffff) }

// colorRef builds a Win32 COLORREF (0x00BBGGRR).
func colorRef(r, g, b byte) uintptr {
	return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16
}

// negInt converts a negative Go int to the uintptr bits of the 32-bit int
// Windows expects (for example a negative font height).
func negInt(v int) uintptr {
	n := int32(v)
	return uintptr(n)
}

func utf16Ptr(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p, _ = windows.UTF16PtrFromString("")
	}
	return p
}

// copyUTF16 copies s into dst as a NUL-terminated UTF-16 string, truncating
// to fit.
func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u, err := windows.UTF16FromString(s)
	if err != nil {
		dst[0] = 0
		return
	}
	if len(u) > len(dst) {
		u = u[:len(dst)]
	}
	copy(dst, u)
	dst[len(dst)-1] = 0
}

func setWindowText(hwnd uintptr, text string) {
	if hwnd == 0 {
		return
	}
	p := utf16Ptr(text)
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(p)))
}

func (a *app) createControl(class, text string, style, exStyle uint32, x, y, w, h int, id uintptr) uintptr {
	cls := utf16Ptr(class)
	txt := utf16Ptr(text)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(txt)),
		uintptr(style),
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		a.hwnd, id, a.hInstance, 0,
	)
	if hwnd != 0 && a.font != 0 {
		procSendMessageW.Call(hwnd, wmSetFont, a.font, 1)
	}
	return hwnd
}

func (a *app) enable(hwnd uintptr, on bool) {
	if hwnd == 0 {
		return
	}
	v := uintptr(0)
	if on {
		v = 1
	}
	procEnableWindow.Call(hwnd, v)
}

func registerWindowMessage(name string) uint32 {
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16Ptr(name))))
	return uint32(r)
}
