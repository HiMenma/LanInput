//go:build windows

package companion

import (
	"bytes"
	_ "embed"
	"errors"
	"image/png"
	"runtime"
	"unsafe"
)

//go:embed tray.png
var trayPNG []byte

// iconFromPNG decodes a PNG and builds an HICON with a 32-bit BGRA colour
// bitmap plus a 1-bit transparency mask.
func iconFromPNG(data []byte) (uintptr, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 || w > 256 || h > 256 {
		return 0, errors.New("icon: unsupported size")
	}

	bi := bitmapInfo{header: bitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		biWidth:       int32(w),
		biHeight:      -int32(h), // top-down
		biPlanes:      1,
		biBitCount:    32,
		biCompression: 0, // BI_RGB
	}}
	var bits unsafe.Pointer
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 0, errors.New("icon: GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)
	hbmColor, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmColor == 0 || bits == nil {
		return 0, errors.New("icon: CreateDIBSection failed")
	}
	defer procDeleteObject.Call(hbmColor)

	pix := unsafe.Slice((*byte)(bits), w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, a := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			o := (y*w + x) * 4
			pix[o+0] = byte(b >> 8)
			pix[o+1] = byte(g >> 8)
			pix[o+2] = byte(r >> 8)
			pix[o+3] = byte(a >> 8)
		}
	}

	stride := ((w + 15) / 16) * 2
	mask := make([]byte, stride*h)
	for y := 0; y < h; y++ {
		row := h - 1 - y // bottom-up
		for x := 0; x < w; x++ {
			_, _, _, a := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			if a == 0 {
				mask[row*stride+x/8] |= 1 << uint(7-x%8)
			}
		}
	}
	var maskPtr uintptr
	if len(mask) > 0 {
		maskPtr = uintptr(unsafe.Pointer(&mask[0]))
	}
	hbmMask, _, _ := procCreateBitmap.Call(uintptr(w), uintptr(h), 1, 1, maskPtr)
	runtime.KeepAlive(mask)
	if hbmMask == 0 {
		return 0, errors.New("icon: CreateBitmap failed")
	}
	defer procDeleteObject.Call(hbmMask)

	ii := iconInfo{fIcon: 1, hbmMask: hbmMask, hbmColor: hbmColor}
	hicon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	if hicon == 0 {
		return 0, errors.New("icon: CreateIconIndirect failed")
	}
	return hicon, nil
}
