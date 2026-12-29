package wininject

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"laninput/internal/protocol"
)

type fakeSink struct {
	mu           sync.Mutex
	ops          []string
	batches      [][]scanInput
	ticks        int
	numLock      bool
	numLockCalls int
	failScanUp   bool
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

func (f *fakeSink) scanKey(scan uint16, extended bool, up bool) error {
	if up && f.failScanUp {
		return errors.New("scan key up failed")
	}
	f.add(fmt.Sprintf("scan:%04x:%t:%t", scan, extended, up))
	return nil
}

// scanKeys records one SendInput batch submission and expands its events into
// ops so existing sequence assertions stay expressive.
func (f *fakeSink) scanKeys(events []scanInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, append([]scanInput(nil), events...))
	for _, e := range events {
		if e.up && f.failScanUp {
			return errors.New("scan key up failed")
		}
		f.ops = append(f.ops, fmt.Sprintf("scan:%04x:%t:%t", e.scan, e.extended, e.up))
	}
	return nil
}

func (f *fakeSink) unicodeKeys(units []uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range units {
		f.ops = append(f.ops, fmt.Sprintf("uni:%04x", u))
	}
	return nil
}

func (f *fakeSink) numLockOn() bool {
	f.mu.Lock()
	f.numLockCalls++
	f.mu.Unlock()
	return f.numLock
}

func (f *fakeSink) takeBatches() [][]scanInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.batches
	f.batches = nil
	return out
}

func (f *fakeSink) mouseMove(dx, dy int32) error {
	f.add(fmt.Sprintf("move:%d:%d", dx, dy))
	return nil
}

func (f *fakeSink) mouseMoveAbs(dx, dy int32) error {
	f.add(fmt.Sprintf("abs:%d:%d", dx, dy))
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
	sk := &fakeSink{numLock: true}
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

// assertPairedScans verifies that every scan-code down has a matching up (in
// LIFO order, allowing modifiers such as Shift/Alt to remain held across a
// character key), so the IME never sees a dangling key press.
func assertPairedScans(t *testing.T, ops []string) {
	t.Helper()
	var held []string
	for _, op := range ops {
		if !strings.HasPrefix(op, "scan:") {
			t.Fatalf("unexpected non-scan op %q in %v", op, ops)
		}
		if strings.HasSuffix(op, ":false") {
			held = append(held, strings.TrimSuffix(op, ":false"))
			continue
		}
		if len(held) == 0 || held[len(held)-1] != strings.TrimSuffix(op, ":true") {
			t.Fatalf("unpaired scan up %q (held %v) in %v", op, held, ops)
		}
		held = held[:len(held)-1]
	}
	if len(held) != 0 {
		t.Fatalf("unreleased scan keys %v in %v", held, ops)
	}
}

func assertPairedScanInputs(t *testing.T, events []scanInput) {
	t.Helper()
	var held []physKey
	for _, e := range events {
		k := physKey{scan: e.scan, extended: e.extended}
		if !e.up {
			held = append(held, k)
			continue
		}
		if len(held) == 0 || held[len(held)-1] != k {
			t.Fatalf("unpaired scan up %+v (held %v) in %v", e, held, events)
		}
		held = held[:len(held)-1]
	}
	if len(held) != 0 {
		t.Fatalf("unreleased scan keys %v in %v", held, events)
	}
}

func typeText(t *testing.T, inj *Injector, text string) {
	t.Helper()
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Text: text}))
}

func TestBatchSubmitReducesSendInputCalls(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Ten lowercase characters used to emit 20 separate SendInput calls;
	// they now go out in one batch of 20 ordered scan events.
	typeText(t, inj, "abcdefghij")
	batches := sk.takeBatches()
	if len(batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(batches))
	}
	want := []scanInput{
		{scan: 0x1e}, {scan: 0x1e, up: true}, // a
		{scan: 0x30}, {scan: 0x30, up: true}, // b
		{scan: 0x2e}, {scan: 0x2e, up: true}, // c
		{scan: 0x20}, {scan: 0x20, up: true}, // d
		{scan: 0x12}, {scan: 0x12, up: true}, // e
		{scan: 0x21}, {scan: 0x21, up: true}, // f
		{scan: 0x22}, {scan: 0x22, up: true}, // g
		{scan: 0x23}, {scan: 0x23, up: true}, // h
		{scan: 0x17}, {scan: 0x17, up: true}, // i
		{scan: 0x24}, {scan: 0x24, up: true}, // j
	}
	if !reflect.DeepEqual(batches[0], want) {
		t.Fatalf("batch events:\n got %v\nwant %v", batches[0], want)
	}
	assertPairedScanInputs(t, batches[0])

	// A shifted letter plus an Alt+numpad fallback character: NumLock is on by
	// default here, so both stay in one batch preserving Shift/Alt order.
	// When NumLock is off, the Alt+numpad sequence is isolated from the NumLock
	// toggle in separate batches (TestNumLockToggleIsolatedFromAltDigits).
	typeText(t, inj, "A你")
	assertPairedScans(t, sk.take())
	batches = sk.takeBatches()
	if len(batches) != 1 {
		t.Fatalf("mixed batches = %d, want 1", len(batches))
	}
	wantMixed := []scanInput{
		{scan: 0x2a}, {scan: 0x1e}, {scan: 0x1e, up: true}, {scan: 0x2a, up: true}, // Shift + A
		{scan: 0x38},                         // Alt down
		{scan: 0x52}, {scan: 0x52, up: true}, // 0
		{scan: 0x50}, {scan: 0x50, up: true}, // 2
		{scan: 0x52}, {scan: 0x52, up: true}, // 0
		{scan: 0x51}, {scan: 0x51, up: true}, // 3
		{scan: 0x50}, {scan: 0x50, up: true}, // 2
		{scan: 0x52}, {scan: 0x52, up: true}, // 0
		{scan: 0x38, up: true}, // Alt up
	}
	if !reflect.DeepEqual(batches[0], wantMixed) {
		t.Fatalf("mixed batch events:\n got %v\nwant %v", batches[0], wantMixed)
	}
	assertPairedScanInputs(t, batches[0])
}

func TestNumLockToggleIsolatedFromAltDigits(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	sk.numLock = false
	must(t, inj.SetActive(true))

	typeText(t, inj, "你")
	batches := sk.takeBatches()
	// Expect: [NumLock tap], [Alt+numpad], [NumLock tap] — three separate
	// submissions so GetKeyState(VK_NUMLOCK) reflects the toggle when digits run.
	if len(batches) != 3 {
		t.Fatalf("batches = %d, want 3 (numlock on, alt code, numlock off): %v", len(batches), batches)
	}
	nlBatch := []scanInput{{scan: 0x45}, {scan: 0x45, up: true}}
	if !reflect.DeepEqual(batches[0], nlBatch) || !reflect.DeepEqual(batches[2], nlBatch) {
		t.Fatalf("NumLock batches not isolated: %v", batches)
	}
	wantDigits := []scanInput{
		{scan: 0x38},
		{scan: 0x52}, {scan: 0x52, up: true},
		{scan: 0x50}, {scan: 0x50, up: true},
		{scan: 0x52}, {scan: 0x52, up: true},
		{scan: 0x51}, {scan: 0x51, up: true},
		{scan: 0x50}, {scan: 0x50, up: true},
		{scan: 0x52}, {scan: 0x52, up: true},
		{scan: 0x38, up: true},
	}
	if !reflect.DeepEqual(batches[1], wantDigits) {
		t.Fatalf("Alt-code batch:\n got %v\nwant %v", batches[1], wantDigits)
	}
	if sk.numLockCalls != 1 {
		t.Fatalf("numLockOn calls = %d, want 1", sk.numLockCalls)
	}
}

func TestNonBMPUsesUnicodeSurrogateFallback(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))
	typeText(t, inj, "😀")
	got := sk.take()
	want := []string{"uni:d83d", "uni:de00"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("emoji ops = %v, want %v", got, want)
	}
}

func TestBatchNumLockCheckedOncePerText(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	sk.numLock = false
	must(t, inj.SetActive(true))

	// Two unmappable runes in one text command share a single NumLock query;
	// NumLock is toggled on before and restored after each Alt-code sequence.
	typeText(t, inj, "éè")
	batches := sk.takeBatches()
	// Two unmappable runes in one text command share a single NumLock query;
	// NumLock toggles on/off are isolated from the Alt-digit batches.
	if len(batches) != 3 {
		t.Fatalf("batches = %d, want 3 (numlock on, alt codes, numlock off)", len(batches))
	}
	if sk.numLockCalls != 1 {
		t.Fatalf("numLockOn calls = %d, want 1", sk.numLockCalls)
	}
	for _, b := range batches {
		assertPairedScanInputs(t, b)
	}
}

func TestTextUsesPhysicalKeyPath(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Plain lowercase characters go through paired hardware scan codes, not
	// KEYEVENTF_UNICODE. "nihao" is the pinyin sequence a Chinese IME composes.
	typeText(t, inj, "nihao")
	expectOps(t, sk,
		"scan:0031:false:false", "scan:0031:false:true", // n
		"scan:0017:false:false", "scan:0017:false:true", // i
		"scan:0023:false:false", "scan:0023:false:true", // h
		"scan:001e:false:false", "scan:001e:false:true", // a
		"scan:0018:false:false", "scan:0018:false:true", // o
	)

	// Uppercase letters press Shift around the character and release it again.
	typeText(t, inj, "A")
	expectOps(t, sk,
		"scan:002a:false:false", "scan:001e:false:false",
		"scan:001e:false:true", "scan:002a:false:true",
	)

	// Shifted and unshifted punctuation, including space.
	typeText(t, inj, "!?:_- ")
	expectOps(t, sk,
		"scan:002a:false:false", "scan:0002:false:false", "scan:0002:false:true", "scan:002a:false:true",
		"scan:002a:false:false", "scan:0035:false:false", "scan:0035:false:true", "scan:002a:false:true",
		"scan:002a:false:false", "scan:0027:false:false", "scan:0027:false:true", "scan:002a:false:true",
		"scan:002a:false:false", "scan:000c:false:false", "scan:000c:false:true", "scan:002a:false:true",
		"scan:000c:false:false", "scan:000c:false:true",
		"scan:0039:false:false", "scan:0039:false:true",
	)

	// KeyUp for a text key has nothing left to release (the down/up pair was
	// already emitted on KeyDown).
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyA), Text: "a"}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyA)}))
	got := sk.take()
	expectOps(t, sk)
	assertPairedScans(t, got)
}

func TestShiftHeldDoesNotSendExtraShift(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// A user-held Shift modifier supplies Shift for uppercase text without
	// injecting a second Shift tap (which could toggle IME mode).
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftShift)}))
	typeText(t, inj, "A")
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftShift)}))
	expectOps(t, sk,
		"key:00a0:false:false",
		"scan:001e:false:false", "scan:001e:false:true",
		"key:00a0:false:true",
	)
}

func TestShortcutsStillUseVirtualKeys(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Command maps to Control; the shortcut key uses its virtual key even if
	// the sender attached text, so a Chinese IME cannot swallow Ctrl+C.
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

func TestRightModifiersUseExtendedFlag(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Right Ctrl and right Alt are extended keys on Windows.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyRightCtrl)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyRightCtrl)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyRightAlt)}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyRightAlt)}))
	expectOps(t, sk,
		"key:00a3:true:false", "key:00a3:true:true",
		"key:00a5:true:false", "key:00a5:true:true",
	)
}

func TestTextPunctuationUsesCorrectScanCodes(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Regression test for parentheses, backslash and pipe scan codes.
	typeText(t, inj, "()\\|")
	expectOps(t, sk,
		"scan:002a:false:false", "scan:000a:false:false", "scan:000a:false:true", "scan:002a:false:true", // (
		"scan:002a:false:false", "scan:000b:false:false", "scan:000b:false:true", "scan:002a:false:true", // )
		"scan:002b:false:false", "scan:002b:false:true", // \
		"scan:002a:false:false", "scan:002b:false:false", "scan:002b:false:true", "scan:002a:false:true", // |
	)
}

func TestUnmappableRuneFallback(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// "你" (U+4F60 = 20320) has no key on a US layout: Alt + numpad decimal
	// "020320" is emitted as physical keys, all paired down/up.
	typeText(t, inj, "你")
	got := sk.take()
	want := []string{
		"scan:0038:false:false",                         // Alt down
		"scan:0052:false:false", "scan:0052:false:true", // 0
		"scan:0050:false:false", "scan:0050:false:true", // 2
		"scan:0052:false:false", "scan:0052:false:true", // 0
		"scan:0051:false:false", "scan:0051:false:true", // 3
		"scan:0050:false:false", "scan:0050:false:true", // 2
		"scan:0052:false:false", "scan:0052:false:true", // 0
		"scan:0038:false:true", // Alt up
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fallback ops:\n got %v\nwant %v", got, want)
	}
	assertPairedScans(t, got)

	// Characters outside the BMP cannot be entered via Alt+numpad and use
	// KEYEVENTF_UNICODE surrogate pairs instead.
	typeText(t, inj, "😀")
	expectOps(t, sk, "uni:d83d", "uni:de00")
}

func TestUnmappableRuneRestoresNumLock(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	sk.numLock = false
	must(t, inj.SetActive(true))

	typeText(t, inj, "é") // U+00E9 = 233 -> Alt+00233
	got := sk.take()
	want := []string{
		"scan:0045:false:false", "scan:0045:false:true", // NumLock on
		"scan:0038:false:false",                         // Alt down
		"scan:0052:false:false", "scan:0052:false:true", // 0
		"scan:0050:false:false", "scan:0050:false:true", // 2
		"scan:0051:false:false", "scan:0051:false:true", // 3
		"scan:0051:false:false", "scan:0051:false:true", // 3
		"scan:0038:false:true",                          // Alt up
		"scan:0045:false:false", "scan:0045:false:true", // NumLock restored
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NumLock fallback ops:\n got %v\nwant %v", got, want)
	}
	assertPairedScans(t, got)
}

func TestANSIStrokeTableAndAltCodes(t *testing.T) {
	for r := rune(0x20); r <= 0x7e; r++ {
		st, ok := ansiStroke(r)
		if !ok || st.scan == 0 || st.extended {
			t.Fatalf("ansiStroke(%q) = %+v, %t", r, st, ok)
		}
	}
	// Canonical US Set 1 scan codes: every printable ASCII character must map
	// to the physical key and Shift state that produces it.
	usLayout := map[uint16][2]rune{
		0x29: {'`', '~'},
		0x02: {'1', '!'}, 0x03: {'2', '@'}, 0x04: {'3', '#'}, 0x05: {'4', '$'},
		0x06: {'5', '%'}, 0x07: {'6', '^'}, 0x08: {'7', '&'}, 0x09: {'8', '*'},
		0x0a: {'9', '('}, 0x0b: {'0', ')'}, 0x0c: {'-', '_'}, 0x0d: {'=', '+'},
		0x10: {'q', 'Q'}, 0x11: {'w', 'W'}, 0x12: {'e', 'E'}, 0x13: {'r', 'R'},
		0x14: {'t', 'T'}, 0x15: {'y', 'Y'}, 0x16: {'u', 'U'}, 0x17: {'i', 'I'},
		0x18: {'o', 'O'}, 0x19: {'p', 'P'}, 0x1a: {'[', '{'}, 0x1b: {']', '}'},
		0x1e: {'a', 'A'}, 0x1f: {'s', 'S'}, 0x20: {'d', 'D'}, 0x21: {'f', 'F'},
		0x22: {'g', 'G'}, 0x23: {'h', 'H'}, 0x24: {'j', 'J'}, 0x25: {'k', 'K'},
		0x26: {'l', 'L'}, 0x27: {';', ':'}, 0x28: {'\'', '"'}, 0x2b: {'\\', '|'},
		0x2c: {'z', 'Z'}, 0x2d: {'x', 'X'}, 0x2e: {'c', 'C'}, 0x2f: {'v', 'V'},
		0x30: {'b', 'B'}, 0x31: {'n', 'N'}, 0x32: {'m', 'M'}, 0x33: {',', '<'},
		0x34: {'.', '>'}, 0x35: {'/', '?'}, 0x39: {' ', ' '},
	}
	checked := 0
	for scan, pair := range usLayout {
		st, ok := ansiStroke(pair[0])
		if !ok || st.scan != scan || st.shift || st.extended {
			t.Fatalf("ansiStroke(%q) = %+v, %t; want scan=%04x shift=false", pair[0], st, ok, scan)
		}
		checked++
		if pair[1] != pair[0] {
			st, ok := ansiStroke(pair[1])
			if !ok || st.scan != scan || !st.shift || st.extended {
				t.Fatalf("ansiStroke(%q) = %+v, %t; want scan=%04x shift=true", pair[1], st, ok, scan)
			}
			checked++
		}
	}
	if checked != 95 {
		t.Fatalf("checked %d ASCII characters, want 95", checked)
	}
	if _, ok := ansiStroke('你'); ok {
		t.Fatal("non-ASCII rune should not resolve via ANSI table")
	}
	for vk := uint16(vkNumpad0); vk <= vkNumpad9; vk++ {
		if _, ok := hardwareStroke(vk); !ok {
			t.Fatalf("hardwareStroke(%04x) missing", vk)
		}
	}
	if got := string(altCodeDigits(20320)); got != "020320" {
		t.Fatalf("altCodeDigits(20320) = %q", got)
	}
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

func TestAbsoluteMouseMapping(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Normalized coordinates map onto the 0..65535 range used by
	// MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: 0, Y: 0}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: 0.5, Y: 0.25}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: 1, Y: 1}))
	expectOps(t, sk, "abs:0:0", "abs:32768:16384", "abs:65535:65535")

	// Out-of-range and NaN values clamp to the nearest edge.
	for _, tc := range []struct {
		in   float64
		want int32
	}{
		{-1, 0}, {0, 0}, {0.5, 32768}, {1, 65535}, {2, 65535}, {math.NaN(), 0},
	} {
		if got := absoluteMouseCoord(tc.in); got != tc.want {
			t.Errorf("absoluteMouseCoord(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestAbsoluteMoveClearsRelativeAccumulator(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// Leave 0.6 px of relative motion pending, then switch to absolute.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMove, X: 0.6, Y: 0.6}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: 0.25, Y: 0.75}))
	expectOps(t, sk, "abs:16384:49151")
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindMouseMove, X: 0.6, Y: 0.6}))
	expectOps(t, sk)
}

func TestZoomInjectsCtrlWheel(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	// 0.125 magnification is one wheel notch; Ctrl wraps the wheel event.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.125}))
	expectOps(t, sk, "key:00a2:false:false", "scroll:0:120", "key:00a2:false:true")
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: -0.125}))
	expectOps(t, sk, "key:00a2:false:false", "scroll:0:-120", "key:00a2:false:true")

	// Small deltas accumulate until a full notch is reached: 0.05 * 8 = 0.4
	// detents each, so the third event crosses 1 and leaves 0.2 carried.
	for i := 0; i < 2; i++ {
		must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.05}))
	}
	expectOps(t, sk)
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.05}))
	expectOps(t, sk, "key:00a2:false:false", "scroll:0:120", "key:00a2:false:true")

	// Out-of-range deltas are clamped to MaxZoomDelta (4 notches per event).
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 99}))
	expectOps(t, sk, "key:00a2:false:false", "scroll:0:480", "key:00a2:false:true")
}

func TestZoomReusesHeldCtrl(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftCtrl)}))
	expectOps(t, sk, "key:00a2:false:false")
	// Ctrl is already down, so the zoom only adds the wheel event.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.125}))
	expectOps(t, sk, "scroll:0:120")
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyUp, Code: uint16(protocol.KeyLeftCtrl)}))
	expectOps(t, sk, "key:00a2:false:true")
}

func TestZoomAccumulatorClearedOnReleaseAll(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	must(t, inj.SetActive(true))

	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.05})) // 0.4 detent carried
	expectOps(t, sk)
	must(t, inj.ReleaseAll())
	expectOps(t, sk)
	// Without the reset the two events below would cross one notch (1.2);
	// after the reset they only reach 0.8.
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.05}))
	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindZoom, Y: 0.05}))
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

func TestReleaseAllCleansUpFailedPhysicalUp(t *testing.T) {
	sk := &fakeSink{numLock: true}
	inj := newWithSink(Config{MetaAsCtrl: true}, sk)
	t.Cleanup(func() { _ = inj.Close() })
	must(t, inj.SetActive(true))

	// A failed scan-key release leaves the physical key in physHeld so
	// ReleaseAll / deactivation can let go of it.
	sk.failScanUp = true
	if err := inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Text: "a"}); err == nil {
		t.Fatal("expected scan up failure")
	}
	expectOps(t, sk, "scan:001e:false:false")
	sk.failScanUp = false

	must(t, inj.Inject(protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyLeftCtrl)}))
	expectOps(t, sk, "key:00a2:false:false")

	must(t, inj.ReleaseAll())
	expectOps(t, sk, "scan:001e:false:true", "key:00a2:false:true")
	// A second ReleaseAll has nothing left to release.
	must(t, inj.ReleaseAll())
	expectOps(t, sk)
}

func TestCloseIsIdempotentAndRejectsFurtherCalls(t *testing.T) {
	sk := &fakeSink{numLock: true}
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

func TestDesktopTopologyRunsOnInjectorThread(t *testing.T) {
	inj, sk := newTestInjector(t, Config{MetaAsCtrl: true})
	if _, err := inj.DesktopTopology(); err != nil {
		t.Fatalf("DesktopTopology: %v", err)
	}
	sk.mu.Lock()
	ticks := sk.ticks
	sk.mu.Unlock()
	if ticks < 1 {
		t.Fatalf("DesktopTopology did not tick the worker desktop, ticks=%d", ticks)
	}
}
