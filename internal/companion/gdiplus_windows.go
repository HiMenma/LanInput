//go:build windows

package companion

import (
	"math"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Minimal GDI+ flat API bindings used for anti-aliased rounded shapes and,
// for the layered indicator, anti-aliased text on a premultiplied ARGB DIB.
//
// Only functions whose parameters are integers or pointers are called: float
// parameters would have to travel in XMM registers, which syscall.SyscallN
// does not populate. Float data is passed through memory instead (PointF
// arrays for polygons, RectF for text layout, LOGFONTW for font creation).
var gdiplus = windows.NewLazySystemDLL("gdiplus.dll")

var (
	procGdiplusStartup               = gdiplus.NewProc("GdiplusStartup")
	procGdiplusShutdown              = gdiplus.NewProc("GdiplusShutdown")
	procGdipCreateFromHDC            = gdiplus.NewProc("GdipCreateFromHDC")
	procGdipDeleteGraphics           = gdiplus.NewProc("GdipDeleteGraphics")
	procGdipSetSmoothingMode         = gdiplus.NewProc("GdipSetSmoothingMode")
	procGdipSetPixelOffsetMode       = gdiplus.NewProc("GdipSetPixelOffsetMode")
	procGdipSetPageUnit              = gdiplus.NewProc("GdipSetPageUnit")
	procGdipSetTextRenderingHint     = gdiplus.NewProc("GdipSetTextRenderingHint")
	procGdipCreateSolidFill          = gdiplus.NewProc("GdipCreateSolidFill")
	procGdipDeleteBrush              = gdiplus.NewProc("GdipDeleteBrush")
	procGdipFillPolygon              = gdiplus.NewProc("GdipFillPolygon")
	procGdipFillEllipseI             = gdiplus.NewProc("GdipFillEllipseI")
	procGdipCreateBitmapFromScan0    = gdiplus.NewProc("GdipCreateBitmapFromScan0")
	procGdipGetImageGraphicsContext  = gdiplus.NewProc("GdipGetImageGraphicsContext")
	procGdipDisposeImage             = gdiplus.NewProc("GdipDisposeImage")
	procGdipCreateFontFromLogfontW   = gdiplus.NewProc("GdipCreateFontFromLogfontW")
	procGdipDeleteFont               = gdiplus.NewProc("GdipDeleteFont")
	procGdipCreateStringFormat       = gdiplus.NewProc("GdipCreateStringFormat")
	procGdipDeleteStringFormat       = gdiplus.NewProc("GdipDeleteStringFormat")
	procGdipSetStringFormatAlign     = gdiplus.NewProc("GdipSetStringFormatAlign")
	procGdipSetStringFormatLineAlign = gdiplus.NewProc("GdipSetStringFormatLineAlign")
	procGdipSetStringFormatTrimming  = gdiplus.NewProc("GdipSetStringFormatTrimming")
	procGdipDrawString               = gdiplus.NewProc("GdipDrawString")
)

const (
	pixelFormat32bppPARGB = 0x000E200B
	fillModeAlternate     = 0

	smoothingModeAntiAlias            = 4
	pixelOffsetModeHighQuality        = 2
	textRenderingHintAntiAliasGridFit = 3
	unitPixel                         = 2

	stringFormatFlagsNoWrap         = 0x00001000
	stringAlignmentNear             = 0
	stringAlignmentCenter           = 1
	stringTrimmingEllipsisCharacter = 3
)

type gdiplusStartupInput struct {
	gdiplusVersion           uint32
	debugEventCallback       uintptr
	suppressBackgroundThread int32
	suppressExternalCodecs   int32
}

// gdipStartup initializes GDI+ and returns its token, or 0 if GDI+ could not
// be started (callers then fall back to plain GDI drawing).
func gdipStartup() uintptr {
	var input gdiplusStartupInput
	input.gdiplusVersion = 1
	var token uintptr
	r, _, _ := procGdiplusStartup.Call(uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&input)), 0)
	if r != 0 {
		return 0
	}
	return token
}

func gdipShutdown(token uintptr) {
	if token != 0 {
		procGdiplusShutdown.Call(token)
	}
}

// gfx wraps a GpGraphics used for anti-aliased filled shapes.
type gfx struct {
	g uintptr
}

func newGfxFromHDC(hdc uintptr) *gfx {
	if hdc == 0 {
		return nil
	}
	var g uintptr
	if r, _, _ := procGdipCreateFromHDC.Call(hdc, uintptr(unsafe.Pointer(&g))); r != 0 || g == 0 {
		return nil
	}
	return initGfx(g)
}

func newGfxFromBitmap(bmp uintptr) *gfx {
	if bmp == 0 {
		return nil
	}
	var g uintptr
	if r, _, _ := procGdipGetImageGraphicsContext.Call(bmp, uintptr(unsafe.Pointer(&g))); r != 0 || g == 0 {
		return nil
	}
	return initGfx(g)
}

func initGfx(g uintptr) *gfx {
	procGdipSetSmoothingMode.Call(g, smoothingModeAntiAlias)
	procGdipSetPixelOffsetMode.Call(g, pixelOffsetModeHighQuality)
	procGdipSetPageUnit.Call(g, unitPixel)
	return &gfx{g: g}
}

func (c *gfx) close() {
	if c != nil && c.g != 0 {
		procGdipDeleteGraphics.Call(c.g)
		c.g = 0
	}
}

func (c *gfx) fillPoly(pts []pointF, argb uint32) {
	if c == nil || c.g == 0 || len(pts) < 3 {
		return
	}
	var brush uintptr
	if r, _, _ := procGdipCreateSolidFill.Call(uintptr(argb), uintptr(unsafe.Pointer(&brush))); r != 0 || brush == 0 {
		return
	}
	procGdipFillPolygon.Call(c.g, brush, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)), fillModeAlternate)
	runtime.KeepAlive(pts)
	procGdipDeleteBrush.Call(brush)
}

func (c *gfx) fillRect(x, y, w, h float32, argb uint32) {
	if w <= 0 || h <= 0 {
		return
	}
	c.fillPoly([]pointF{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}, argb)
}

func (c *gfx) fillRoundRect(x, y, w, h, rad float32, argb uint32) {
	if w <= 0 || h <= 0 {
		return
	}
	c.fillPoly(roundRectPoints(x, y, w, h, rad), argb)
}

func (c *gfx) fillEllipse(cx, cy, rx, ry float32, argb uint32) {
	if c == nil || c.g == 0 || rx <= 0 || ry <= 0 {
		return
	}
	var brush uintptr
	if r, _, _ := procGdipCreateSolidFill.Call(uintptr(argb), uintptr(unsafe.Pointer(&brush))); r != 0 || brush == 0 {
		return
	}
	procGdipFillEllipseI.Call(c.g, brush,
		uintptr(int32(math.Round(float64(cx-rx)))),
		uintptr(int32(math.Round(float64(cy-ry)))),
		uintptr(int32(math.Round(float64(2*rx)))),
		uintptr(int32(math.Round(float64(2*ry)))),
	)
	procGdipDeleteBrush.Call(brush)
}

// roundRectPoints returns a clockwise polygon approximating a rounded
// rectangle with radius rad.
func roundRectPoints(x, y, w, h, rad float32) []pointF {
	if rad <= 0 {
		return []pointF{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}
	}
	if rad > w/2 {
		rad = w / 2
	}
	if rad > h/2 {
		rad = h / 2
	}
	const seg = 8
	pts := make([]pointF, 0, 4*(seg+1))
	addArc := func(cx, cy, a0, a1 float32) {
		for i := 0; i <= seg; i++ {
			deg := float64(a0+(a1-a0)*float32(i)/seg) * math.Pi / 180
			pts = append(pts, pointF{
				float32(float64(cx) + float64(rad)*math.Cos(deg)),
				float32(float64(cy) + float64(rad)*math.Sin(deg)),
			})
		}
	}
	addArc(x+rad, y+rad, 180, 270)   // top-left
	addArc(x+w-rad, y+rad, 270, 360) // top-right
	addArc(x+w-rad, y+h-rad, 0, 90)  // bottom-right
	addArc(x+rad, y+h-rad, 90, 180)  // bottom-left
	return pts
}

func maxFloat(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// gdipDrawText draws one line of text with GDI+ (anti-aliased grayscale so it
// composites cleanly on a premultiplied alpha surface). hdc is only used to
// resolve the LOGFONTW height; heightPx is the desired character height in
// device pixels.
func gdipDrawText(g, hdc uintptr, text, face string, heightPx, weight, x, y, w, h int, argb uint32, align, lineAlign int32) {
	if g == 0 || hdc == 0 || text == "" || heightPx <= 0 || w <= 0 || h <= 0 {
		return
	}
	lf := logFont{
		height:  int32(-heightPx),
		weight:  int32(weight),
		charSet: 1,
		quality: 5,
	}
	copyUTF16(lf.faceName[:], face)
	var font uintptr
	if r, _, _ := procGdipCreateFontFromLogfontW.Call(hdc, uintptr(unsafe.Pointer(&lf)), uintptr(unsafe.Pointer(&font))); r != 0 || font == 0 {
		return
	}
	defer procGdipDeleteFont.Call(font)

	var format uintptr
	procGdipCreateStringFormat.Call(stringFormatFlagsNoWrap, 0, uintptr(unsafe.Pointer(&format)))
	if format != 0 {
		defer procGdipDeleteStringFormat.Call(format)
		procGdipSetStringFormatAlign.Call(format, uintptr(align))
		procGdipSetStringFormatLineAlign.Call(format, uintptr(lineAlign))
		procGdipSetStringFormatTrimming.Call(format, uintptr(stringTrimmingEllipsisCharacter))
	}
	var brush uintptr
	if r, _, _ := procGdipCreateSolidFill.Call(uintptr(argb), uintptr(unsafe.Pointer(&brush))); r != 0 || brush == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(brush)

	rf := rectF{float32(x), float32(y), float32(w), float32(h)}
	p := utf16Ptr(text)
	procGdipDrawString.Call(g, uintptr(unsafe.Pointer(p)), ^uintptr(0), font, uintptr(unsafe.Pointer(&rf)), format, brush)
	runtime.KeepAlive(p)
	runtime.KeepAlive(&rf)
}
