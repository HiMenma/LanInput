package wininject

import (
	"sync"
	"testing"
)

func TestLayoutCacheCachesByHKLAndRune(t *testing.T) {
	var c layoutCache
	c.updateLayout(0x1000, 7, 0x0409)

	calls := 0
	resolve := func(r rune, hkl uintptr) strokeEntry {
		calls++
		if hkl != 0x0409 {
			t.Fatalf("resolve got hkl=%04x, want 0409", hkl)
		}
		switch r {
		case 'a', 'A':
			return strokeEntry{scan: 0x1e, shift: r == 'A', capsSens: true, ok: true}
		case 'é':
			return strokeEntry{} // no physical key on this layout
		default:
			return strokeEntry{}
		}
	}

	// Repeated resolutions for the same (HKL, rune) hit the cache, including
	// negative lookups; CapsLock is applied to cached entries without re-query.
	for i := 0; i < 5; i++ {
		st, ok := c.resolve('a', false, resolve)
		if !ok || st.scan != 0x1e || st.shift {
			t.Fatalf("resolve('a', caps=false) = %+v, %t", st, ok)
		}
		st, ok = c.resolve('A', true, resolve)
		if !ok || st.scan != 0x1e || st.shift {
			t.Fatalf("resolve('A', caps=true) = %+v, %t", st, ok)
		}
		st, ok = c.resolve('A', false, resolve)
		if !ok || st.scan != 0x1e || !st.shift {
			t.Fatalf("resolve('A', caps=false) = %+v, %t", st, ok)
		}
		st, ok = c.resolve('a', true, resolve)
		if !ok || st.scan != 0x1e || !st.shift {
			t.Fatalf("resolve('a', caps=true) = %+v, %t", st, ok)
		}
		if _, ok := c.resolve('é', false, resolve); ok {
			t.Fatal("é should not resolve on this layout")
		}
	}
	if calls != 3 {
		t.Fatalf("Win32-equivalent lookups = %d, want 3", calls)
	}

	// A different HKL (layout switch) invalidates the cache and re-resolves.
	c.updateLayout(0x1000, 7, 0x0804)
	resolveOther := func(r rune, hkl uintptr) strokeEntry {
		calls++
		if hkl != 0x0804 {
			t.Fatalf("resolve got hkl=%04x, want 0804", hkl)
		}
		return strokeEntry{scan: 0x11, ok: true}
	}
	st, ok := c.resolve('a', true, resolveOther)
	if !ok || st.scan != 0x11 || st.shift {
		t.Fatalf("resolve after HKL change = %+v, %t", st, ok)
	}
	if calls != 4 {
		t.Fatalf("lookups after HKL change = %d, want 4", calls)
	}
	// Foreground thread change without HKL change keeps the cache intact.
	c.updateLayout(0x2000, 9, 0x0804)
	if _, ok := c.resolve('a', true, resolveOther); !ok {
		t.Fatal("resolve failed after foreground window change")
	}
	if calls != 4 {
		t.Fatalf("lookups after same-HKL window change = %d, want 4", calls)
	}
}

func TestLayoutCapsInversionMatchesPhysicalShift(t *testing.T) {
	var c layoutCache
	c.updateLayout(0, 0, 0x0409)
	resolve := func(r rune, hkl uintptr) strokeEntry {
		return strokeEntry{scan: 0x1e, shift: false, capsSens: true, ok: true}
	}
	for _, caps := range []bool{false, true} {
		st, ok := c.resolve('a', caps, resolve)
		if !ok || st.shift != caps {
			t.Fatalf("caps=%t: shift=%t, want %t", caps, st.shift, caps)
		}
	}
}

func TestLayoutCacheEvictsWhenFull(t *testing.T) {
	var c layoutCache
	c.updateLayout(0, 0, 0x0409)

	calls := 0
	resolve := func(r rune, hkl uintptr) strokeEntry {
		calls++
		return strokeEntry{scan: uint16(r), ok: true}
	}
	for i := 0; i < maxLayoutCacheEntries; i++ {
		if _, ok := c.resolve(rune(0x100+i), false, resolve); !ok {
			t.Fatalf("resolve(%d) failed", i)
		}
	}
	if calls != maxLayoutCacheEntries {
		t.Fatalf("lookups = %d, want %d", calls, maxLayoutCacheEntries)
	}

	// One more distinct rune evicts the cache but keeps the new entry.
	if _, ok := c.resolve(rune(0x100+maxLayoutCacheEntries), false, resolve); !ok {
		t.Fatal("resolve after eviction failed")
	}
	if calls != maxLayoutCacheEntries+1 {
		t.Fatalf("lookups after eviction = %d, want %d", calls, maxLayoutCacheEntries+1)
	}
	if len(c.entries) != 1 {
		t.Fatalf("entries after eviction = %d, want 1", len(c.entries))
	}
	if _, ok := c.resolve(rune(0x100+maxLayoutCacheEntries), false, resolve); !ok {
		t.Fatal("resolve of cached entry after eviction failed")
	}
	if calls != maxLayoutCacheEntries+1 {
		t.Fatalf("cached lookup after eviction re-resolved: calls=%d", calls)
	}
}

func TestLayoutCacheConcurrentAccess(t *testing.T) {
	var c layoutCache
	c.updateLayout(0, 0, 0x0409)
	resolve := func(r rune, hkl uintptr) strokeEntry {
		return strokeEntry{scan: uint16(r), capsSens: true, ok: true}
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if id%4 == 0 {
					c.updateLayout(0, 0, uintptr(0x0409+j%2))
				}
				_, _ = c.resolve(rune('a'+j%10), j%2 == 0, resolve)
			}
		}(i)
	}
	wg.Wait()
}
