package wininject

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"laninput/internal/protocol"
)

type fakeSink struct {
	mu    sync.Mutex
	ops   []string
	ticks int
}

func (f *fakeSink) add(op string) {
	f.mu.Lock()
	f.ops = append(f.ops, op)
	f.mu.Unlock()
}

func (f *fakeSink) key(vk uint16, extended bool, up bool) error {
	f.add(fmt.Sprintf("key:%04x:%t:%t", vk, extended, up))
	return nil
}

func (f *fakeSink) unicode(units []uint16, up bool) error {
	parts := make([]string, len(units))
	for i, u := range units {
		parts[i] = fmt.Sprintf("%04x", u)
	}
	f.add("uni:" + strings.Join(parts, "+") + fmt.Sprintf(":%t", up))
	return nil
}

func (f *fakeSink) mouseMove(dx, dy int32) error {
	f.add(fmt.Sprintf("move:%d:%d", dx, dy))
	return nil
}

func (f *fakeSink) mouseButton(button uint16, down bool) error {
	f.add(fmt.Sprintf("btn:%d:%t", button, down))
	return nil
}

func (f *fakeSink) scroll(dx, dy int32) error {
	f.add(fmt.Sprintf("scroll:%d:%d", dx, dy))
	return nil
}

func (f *fakeSink) tick() {
	f.mu.Lock()
	f.ticks++
	f.mu.Unlock()
}

func (f *fakeSink) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.ops
	f.ops = nil
	return out
}

func newTestInjector(t *testing.T, cfg Config) (*Injector, *fakeSink) {
	t.Helper()
	sk := &fakeSink{}
	inj := newWithSink(cfg, sk)
	t.Cleanup(func() { _ = inj.Close() })
	return inj, sk
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectOps(t *testing.T, sk *fakeSink, want ...string) {
	t.Helper()
	got := sk.take()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ops:\n got %v\nwant %v", got, want)
	}
}

func TestUnicodeAndShortcutKeys(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Plain text travels as UTF-16 code units, never as virtual keys.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyA)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Text: "你"}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Text: "😀"})) // U+1F600 -> D83D DE00
	expectOps(t, sk, "uni:0061:false", "uni:0061:true", "uni:4f60:false", "uni:4f60:true", "uni:d83d+de00:false", "uni:d83d+de00:true")

	// Shift is not a shortcut modifier: shifted text still uses Unicode.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftShift)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Mods: protocol.ModShift, Text: "A"}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyA), Mods: protocol.ModShift}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftShift)}))
	expectOps(t, sk, "key:00a0:false:false", "uni:0041:false", "uni:0041:true", "key:00a0:false:true")

	// Command maps to Control; the shortcut key uses its virtual key.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftMeta)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyC), Mods: protocol.ModMeta, Text: "c"}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyC), Mods: protocol.ModMeta, Text: "c"}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftMeta)}))
	expectOps(t, sk, "key:00a2:false:false", "key:0043:false:false", "key:0043:false:true", "key:00a2:false:true")

	// Control and Command share one Windows Control key; refcounts keep it
	// held until both source keys are released.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftCtrl)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftMeta)}))
	expectOps(t, sk, "key:00a2:false:false")
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftCtrl)}))
	expectOps(t, sk)
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftMeta)}))
	expectOps(t, sk, "key:00a2:false:true")

	// Fn has no Windows equivalent and is dropped.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyFn)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyFn)}))
	expectOps(t, sk)

	// Extended navigation keys keep their extended flag on press and release.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyUp)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyUp)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyF1)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyF1)}))
	expectOps(t, sk, "key:0026:true:false", "key:0026:true:true", "key:0070:false:false", "key:0070:false:true")
}

func TestMetaAsWindowsKey(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: false})
	must(t, inj.SetActive(true))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftMeta)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyR), Mods: protocol.ModMeta}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyR), Mods: protocol.ModMeta}))
	must(t, inj.ReleaseAll())
	expectOps(t, sk, "key:005b:true:false", "key:0052:false:false", "key:0052:false:true", "key:005b:true:true")
}

func TestMouseAccumulationAndRelease(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// 0.4 + 0.4 + 0.4 = 1.2 -> one pixel, 0.2 carried; then -1.7 -> -1 (carry -0.5);
	// then -0.5 -> -1 (carry 0).
	for _, ev := range []protocol.InputEvent{
		{Kind: protocol.KindMouseMove, X: 0.4, Y: 0.4},
		{Kind: protocol.KindMouseMove, X: 0.4, Y: 0.4},
		{Kind: protocol.KindMouseMove, X: 0.4, Y: 0.4},
		{Kind: protocol.KindMouseMove, X: -1.7},
		{Kind: protocol.KindMouseMove, X: -0.5},
	} {
		must(t, inj.Inject(ev))
	}
	expectOps(t, sk, "move:1:1", "move:-1:0", "move:-1:0")

	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseDown, Code: protocol.ButtonLeft}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseDown, Code: protocol.ButtonRight}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseUp, Code: protocol.ButtonRight}))
	expectOps(t, sk, "btn:0:true", "btn:1:true", "btn:1:false")

	// Half a detent is 60 wheel units; horizontal scroll is negative.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindScroll, Y: 0.5}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindScroll, Y: 0.5}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindScroll, Flags: protocol.FlagPreciseScroll, X: -1}))
	expectOps(t, sk, "scroll:0:60", "scroll:0:60", "scroll:-120:0")

	// ReleaseAll lets go of the still-held left button.
	must(t, inj.ReleaseAll())
	expectOps(t, sk, "btn:0:false")
	// Unknown button ids are rejected before reaching the platform sink.
	if err := inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseDown, Code: 99}); err == nil {
		t.Fatal("invalid mouse button should fail")
	}
	expectOps(t, sk)
}

func TestInactiveDropsAndDeactivateReleasesEverything(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})

	// Inactive injector drops events instead of queueing them.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}))
	expectOps(t, sk)

	must(t, inj.SetActive(true))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftCtrl)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA)})) // VK path (no text)
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseDown, Code: protocol.ButtonMiddle}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMove, X: 0.7}))
	expectOps(t, sk, "key:00a2:false:false", "key:0041:false:false", "btn:2:true")

	// Deactivating releases keys, modifiers and buttons and clears leftovers.
	must(t, inj.SetActive(false))
	got := sk.take()
	wantSet := map[string]bool{"key:0041:false:true": true, "key:00a2:false:true": true, "btn:2:false": true}
	if len(got) != len(wantSet) {
		t.Fatalf("release ops = %v", got)
	}
	for _, op := range got {
		if !wantSet[op] {
			t.Fatalf("unexpected release op %q in %v", op, got)
		}
	}
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}))
	expectOps(t, sk)
}

func TestCloseIsIdempotentAndRejectsFurtherCalls(t *testing.T) {
	sk := &fakeSink{}
	inj := newWithSink(Config{}, sk)
	must(t, inj.SetActive(true))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftShift)}))
	expectOps(t, sk, "key:00a0:false:false")
	must(t, inj.Close())
	must(t, inj.Close())
	// Closing releases held modifiers.
	expectOps(t, sk, "key:00a0:false:true")
	if err := inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Text: "a"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Inject after Close = %v", err)
	}
	if err := inj.SetActive(true); !errors.Is(err, ErrClosed) {
		t.Fatalf("SetActive after Close = %v", err)
	}
	if err := inj.ReleaseAll(); !errors.Is(err, ErrClosed) {
		t.Fatalf("ReleaseAll after Close = %v", err)
	}
}

func TestPlatformSinkIsUnsupportedOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows behaviour")
	}
	inj, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer inj.Close()
	must(t, inj.SetActive(true))
	if err := inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Text: "a"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Inject on %s = %v, want ErrUnsupported", runtime.GOOS, err)
	}
	must(t, inj.ReleaseAll())
	must(t, inj.SetActive(false))
}
