package wininject

import "sync"

// maxLayoutCacheEntries bounds memory when many distinct runes or layouts are
// seen over a long-running session.
const maxLayoutCacheEntries = 512

type layoutCacheKey struct {
	hkl uintptr
	r   rune
}

// strokeEntry is a layout lookup result before CapsLock adjustment. VkKeyScanExW
// ignores CapsLock, so the base shift state is stored as-is and flipped for
// letters at lookup time. ok=false is also cached for runes with no physical
// key so repeated unmappable runes do not re-query Win32.
type strokeEntry struct {
	scan     uint16
	extended bool
	shift    bool
	capsSens bool // CapsLock flips Shift for A..Z virtual keys
	ok       bool
}

// layoutCache caches stroke entries by (HKL keyboard layout, rune) and tracks
// the foreground window/thread to invalidate entries when the layout changes.
// It is safe for concurrent use, though production calls all happen on the
// locked worker goroutine.
type layoutCache struct {
	mu      sync.Mutex
	hwnd    uintptr
	tid     uint32
	hkl     uintptr
	entries map[layoutCacheKey]strokeEntry
}

// foregroundThread returns the thread id cached by the last updateLayout call.
func (c *layoutCache) foregroundThread() (hwnd uintptr, tid uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hwnd, c.tid
}

// updateLayout records the foreground window/thread and invalidates cached
// strokes whenever the active keyboard layout (HKL) changes.
func (c *layoutCache) updateLayout(hwnd uintptr, tid uint32, hkl uintptr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hwnd, c.tid = hwnd, tid
	if hkl != c.hkl {
		c.hkl = hkl
		c.entries = make(map[layoutCacheKey]strokeEntry)
	}
}

// resolve returns the physical stroke for r under the cached layout and the
// current CapsLock state. resolveMiss runs only on a cache miss and receives
// the active HKL; it performs the Win32 layout queries.
func (c *layoutCache) resolve(r rune, caps bool, resolveMiss func(r rune, hkl uintptr) strokeEntry) (keyStroke, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[layoutCacheKey]strokeEntry)
	}
	key := layoutCacheKey{hkl: c.hkl, r: r}
	e, ok := c.entries[key]
	if !ok {
		e = resolveMiss(r, c.hkl)
		if len(c.entries) >= maxLayoutCacheEntries {
			c.entries = make(map[layoutCacheKey]strokeEntry)
		}
		c.entries[key] = e
	}
	if !e.ok {
		return keyStroke{}, false
	}
	shift := e.shift
	if caps && e.capsSens {
		shift = !shift
	}
	return keyStroke{scan: e.scan, shift: shift, extended: e.extended}, true
}
