//go:build darwin && cgo

package clipboard

/*
#cgo LDFLAGS: -framework AppKit -framework Foundation
#include <stdlib.h>
#include "pasteboard_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

type systemClipboard struct{}

// New returns the macOS NSPasteboard backend.
func New() Backend { return systemClipboard{} }

func (systemClipboard) ReadText() (string, error) {
	var n C.size_t
	ptr := C.li_pasteboard_read(&n)
	if ptr == nil {
		return "", nil
	}
	defer C.free(unsafe.Pointer(ptr))
	if n == 0 {
		return "", nil
	}
	if n > 1<<30 {
		return "", fmt.Errorf("clipboard: pasteboard text too large (%d bytes)", uint64(n))
	}
	return C.GoStringN(ptr, C.int(n)), nil
}

func (systemClipboard) WriteText(text string) error {
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	if C.li_pasteboard_write(cs, C.size_t(len(text))) == 0 {
		return errors.New("clipboard: NSPasteboard write failed")
	}
	return nil
}
