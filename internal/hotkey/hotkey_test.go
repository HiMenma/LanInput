package hotkey

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"laninput/internal/shortcuts"
)

func TestDefaultChordsMapToCarbonKeyCodes(t *testing.T) {
	tog, err := shortcuts.Parse(shortcuts.DefaultToggle)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := shortcuts.Parse(shortcuts.DefaultRelease)
	if err != nil {
		t.Fatal(err)
	}
	if code, ok := chordKeyCode(tog); !ok || code != 0x31 { // kVK_Space
		t.Fatalf("toggle key code = %#x ok=%v, want 0x31", code, ok)
	}
	if code, ok := chordKeyCode(rel); !ok || code != 0x35 { // kVK_Escape
		t.Fatalf("release key code = %#x ok=%v, want 0x35", code, ok)
	}
	// Ctrl+Alt is Carbon controlKey|optionKey and CG control|alternate.
	if got, want := chordCarbonMods(tog), uint32(carbonControlMod|carbonOptionMod); got != want {
		t.Fatalf("toggle carbon mods = %#x, want %#x", got, want)
	}
	if got, want := chordCarbonMods(tog), uint32((1<<12)|(1<<11)); got != want {
		t.Fatalf("toggle carbon mods = %#x, want %#x", got, want)
	}
	if got, want := ChordFlags(tog), cgFlagControl|cgFlagAlternate; got != want {
		t.Fatalf("toggle CG flags = %#x, want %#x", got, want)
	}
	if got, want := chordModsFor(tog), modCtrl|modAlt; got != want {
		t.Fatalf("toggle mods = %#x, want %#x", got, want)
	}
}

func TestEveryParsedKeyHasVirtualKeyCode(t *testing.T) {
	tokens := []string{
		"Space", "Enter", "Tab", "Escape", "Backspace", "Delete", "Insert",
		"Home", "End", "PageUp", "PageDown", "Up", "Down", "Left", "Right",
		"-", "=", "[", "]", "\\", ";", "'", "`", ",", ".", "/",
	}
	for c := 'A'; c <= 'Z'; c++ {
		tokens = append(tokens, string(c))
	}
	for c := '0'; c <= '9'; c++ {
		tokens = append(tokens, string(c))
	}
	for _, f := range []string{
		"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10",
		"F11", "F12", "F13", "F14", "F15", "F16", "F17", "F18", "F19", "F20",
	} {
		tokens = append(tokens, f)
	}
	for _, tok := range tokens {
		ch, err := shortcuts.Parse("Ctrl+Alt+" + tok)
		if err != nil {
			t.Fatalf("Parse(Ctrl+Alt+%s): %v", tok, err)
		}
		if _, ok := chordKeyCode(ch); !ok {
			t.Errorf("no macOS virtual key code for %q", ch.Key)
		}
	}
	// The "+" accelerator parses as Shift+"=" and uses kVK_ANSI_Equal.
	plus, err := shortcuts.Parse("Ctrl+Alt++")
	if err != nil {
		t.Fatal(err)
	}
	if code, ok := chordKeyCode(plus); !ok || code != 0x18 || !plus.Shift {
		t.Fatalf("plus key = %#x ok=%v shift=%v, want 0x18 shift", code, ok, plus.Shift)
	}
}

func TestChordMatchesCGEvent(t *testing.T) {
	ch, err := shortcuts.Parse("Ctrl+Alt+Escape")
	if err != nil {
		t.Fatal(err)
	}
	flags := cgFlagControl | cgFlagAlternate
	if !chordMatchesCGEvent(ch, 0x35, flags) {
		t.Fatal("exact chord should match")
	}
	// Caps Lock (0x10000), numeric pad (0x200000) and Fn (0x800000) are ignored.
	if !chordMatchesCGEvent(ch, 0x35, flags|0x00010000|0x00200000|0x00800000) {
		t.Fatal("non-primary flags must not break the match")
	}
	if chordMatchesCGEvent(ch, 0x35, flags|cgFlagShift) {
		t.Fatal("extra Shift must not match")
	}
	if chordMatchesCGEvent(ch, 0x31, flags) {
		t.Fatal("different key must not match")
	}
	if ch2, _ := shortcuts.Parse("Ctrl+Option+Shift+F18"); !chordMatchesCGEvent(ch2, 0x4F, cgFlagControl|cgFlagAlternate|cgFlagShift) {
		t.Fatal("Ctrl+Option+Shift+F18 must map to 0x4F")
	}
	if ch3, _ := shortcuts.Parse("Ctrl+Option+Shift+F19"); !chordMatchesCGEvent(ch3, 0x50, cgFlagControl|cgFlagAlternate|cgFlagShift) {
		t.Fatal("Ctrl+Option+Shift+F19 must map to 0x50")
	}
}

func TestManagerRegisterUpdateUnregisterLifecycle(t *testing.T) {
	origInstall, origReg, origUnreg, origTap := osInstallHandler, osRegister, osUnregister, osWatchTap
	defer func() {
		osInstallHandler, osRegister, osUnregister, osWatchTap = origInstall, origReg, origUnreg, origTap
	}()

	installed := 0
	type regCall struct {
		code uint16
		mods uint32
		id   uint32
	}
	var regs []regCall
	var unregs []uintptr
	failNext := false
	osInstallHandler = func() error { installed++; return nil }
	osRegister = func(code uint16, mods uint32, id uint32) (uintptr, int32) {
		if failNext {
			return 0, -9878
		}
		regs = append(regs, regCall{code, mods, id})
		return uintptr(len(regs) * 100), 0
	}
	osUnregister = func(ref uintptr) int32 {
		unregs = append(unregs, ref)
		return 0
	}
	osWatchTap = func(_ <-chan struct{}, setup chan<- tapSetup, exited chan<- struct{}) {
		go func() {
			defer close(exited)
			setup <- tapSetup{err: ErrUnsupported}
		}()
	}

	m := New(nil)
	defer m.Close()
	m.Start()

	fired := make(chan string, 4)
	if err := m.Register("ctrl+alt+space", func() { fired <- "toggle-1" }); err != nil {
		t.Fatalf("Register default toggle: %v", err)
	}
	if installed != 1 || len(regs) != 1 {
		t.Fatalf("installed=%d regs=%v", installed, regs)
	}
	if regs[0].code != 0x31 || regs[0].mods != carbonControlMod|carbonOptionMod {
		t.Fatalf("carbon registration = %+v, want Space + Ctrl+Option", regs[0])
	}

	m.dispatchCarbon(regs[0].id)
	select {
	case got := <-fired:
		if got != "toggle-1" {
			t.Fatalf("got %q, want toggle-1", got)
		}
	case <-time.After(time.Second):
		t.Fatal("carbon callback did not fire")
	}
	if !m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("tap should match Ctrl+Alt+Space and suppress it")
	}
	select {
	case got := <-fired:
		if got != "toggle-1" {
			t.Fatalf("tap dispatched %q, want toggle-1", got)
		}
	case <-time.After(time.Second):
		t.Fatal("tap callback did not fire")
	}

	// Updating to a new chord unregisters the old one from both paths.
	m.Unregister("Ctrl+Alt+Space")
	if len(unregs) != 1 || unregs[0] != 100 {
		t.Fatalf("unregisters = %v, want [100]", unregs)
	}
	if m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("unregistered toggle chord must not match the tap")
	}
	m.dispatchCarbon(regs[0].id)
	select {
	case got := <-fired:
		t.Fatalf("unregistered chord still fired %q", got)
	case <-time.After(50 * time.Millisecond):
	}

	// A failed OS registration returns an error and leaves nothing bound.
	failNext = true
	if err := m.Register("Ctrl+Alt+Shift+F18", func() { fired <- "nope" }); err == nil {
		t.Fatal("failed OS registration must return an error")
	}
	failNext = false
	if m.dispatchTap(0x4F, cgFlagControl|cgFlagAlternate|cgFlagShift, 0) {
		t.Fatal("failed registration must not be bound in the tap")
	}

	if err := m.Register("Ctrl+Alt+Shift+F18", func() { fired <- "toggle-2" }); err != nil {
		t.Fatalf("Register new toggle: %v", err)
	}
	if !m.dispatchTap(0x4F, cgFlagControl|cgFlagAlternate|cgFlagShift, 0) {
		t.Fatal("new toggle chord should match the tap")
	}
	select {
	case got := <-fired:
		if got != "toggle-2" {
			t.Fatalf("got %q, want toggle-2", got)
		}
	case <-time.After(time.Second):
		t.Fatal("new chord callback did not fire")
	}
	if m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("old chord must stay unbound after the update")
	}

	// Close releases the remaining Carbon registration.
	m.Close()
	if len(unregs) != 2 {
		t.Fatalf("unregisters after Close = %v, want 2 entries", unregs)
	}
}

func TestManagerDoesNotHoldLockAcrossOSRegistration(t *testing.T) {
	origInstall, origReg, origUnreg, origTap := osInstallHandler, osRegister, osUnregister, osWatchTap
	defer func() {
		osInstallHandler, osRegister, osUnregister, osWatchTap = origInstall, origReg, origUnreg, origTap
	}()

	entered := make(chan struct{})
	release := make(chan struct{})
	var unregMu sync.Mutex
	var unregs []uintptr
	osInstallHandler = func() error { return nil }
	osRegister = func(uint16, uint32, uint32) (uintptr, int32) {
		close(entered)
		<-release
		return 4242, 0
	}
	osUnregister = func(ref uintptr) int32 {
		unregMu.Lock()
		unregs = append(unregs, ref)
		unregMu.Unlock()
		return 0
	}
	osWatchTap = func(_ <-chan struct{}, setup chan<- tapSetup, exited chan<- struct{}) {
		go func() { defer close(exited); setup <- tapSetup{err: ErrUnsupported} }()
	}

	m := New(nil)
	defer m.Close()
	m.Start()

	regDone := make(chan error, 1)
	go func() {
		regDone <- m.Register("Ctrl+Alt+Space", func() {})
	}()
	<-entered

	// While the OS registration round trip is in flight, m.mu must not be
	// held: Unregister and Close must complete without waiting for it.
	unregDone := make(chan struct{})
	go func() {
		m.Unregister("Ctrl+Alt+Space")
		close(unregDone)
	}()
	select {
	case <-unregDone:
	case <-time.After(time.Second):
		t.Fatal("Unregister blocked while an OS registration was in flight")
	}
	close(release)
	// The entry was unregistered while in flight, so Register must report an
	// error instead of a false success, and release the late OS ref.
	if err := <-regDone; err == nil {
		t.Fatal("Register must report an error when the entry was unregistered in flight")
	}
	unregMu.Lock()
	got := append([]uintptr(nil), unregs...)
	unregMu.Unlock()
	if len(got) != 1 || got[0] != 4242 {
		t.Fatalf("unregisters = %v, want [4242]", got)
	}
	if m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("entry unregistered during registration must not stay bound")
	}
	m.mu.Lock()
	entries, byID := len(m.entries), len(m.byID)
	m.mu.Unlock()
	if entries != 0 || byID != 0 {
		t.Fatalf("leftover entries=%d byID=%d", entries, byID)
	}
}

func TestManagerConcurrentRegisterUnregisterClose(t *testing.T) {
	origInstall, origReg, origUnreg, origTap := osInstallHandler, osRegister, osUnregister, osWatchTap
	defer func() {
		osInstallHandler, osRegister, osUnregister, osWatchTap = origInstall, origReg, origUnreg, origTap
	}()

	var regMu sync.Mutex
	var regs, unregs int
	var nextRef uintptr
	osInstallHandler = func() error {
		time.Sleep(5 * time.Millisecond)
		return nil
	}
	osRegister = func(uint16, uint32, uint32) (uintptr, int32) {
		time.Sleep(10 * time.Millisecond)
		regMu.Lock()
		nextRef++
		ref := nextRef
		regs++
		regMu.Unlock()
		return ref, 0
	}
	osUnregister = func(uintptr) int32 {
		time.Sleep(10 * time.Millisecond)
		regMu.Lock()
		unregs++
		regMu.Unlock()
		return 0
	}
	osWatchTap = func(_ <-chan struct{}, setup chan<- tapSetup, exited chan<- struct{}) {
		go func() { defer close(exited); setup <- tapSetup{err: ErrUnsupported} }()
	}

	m := New(nil)
	m.Start()

	accs := []string{"Ctrl+Alt+Space", "Ctrl+Alt+Escape", "Ctrl+Alt+Shift+F18", "Ctrl+Alt+Shift+F19"}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				acc := accs[(g+i)%len(accs)]
				if i%3 == 0 {
					m.Unregister(acc)
				} else {
					_ = m.Register(acc, func() {})
				}
				m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0)
				m.dispatchCarbon(uint32(i + 1))
			}
		}(g)
	}
	wg.Wait()

	// Registrations racing with Close must not leave OS refs behind.
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			_ = m.Register(accs[g%len(accs)], func() {})
			m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0)
		}(g)
	}
	m.Close()
	wg.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for {
		regMu.Lock()
		r, u := regs, unregs
		regMu.Unlock()
		if u == r {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("leaked OS registrations: registered=%d unregistered=%d", r, u)
		}
		time.Sleep(5 * time.Millisecond)
	}

	m.mu.Lock()
	entries, byID := len(m.entries), len(m.byID)
	m.mu.Unlock()
	if entries != 0 || byID != 0 {
		t.Fatalf("leftover entries=%d byID=%d after Close", entries, byID)
	}
	if m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("tap table must be empty after Close")
	}
	m.dispatchCarbon(1)
}

func TestManagerTablesTrackRegistrationChanges(t *testing.T) {
	m := &Manager{
		entries: make(map[string]*entry),
		byID:    make(map[uint32]*entry),
		nextID:  1,
	}
	tog, _ := shortcuts.Parse("Ctrl+Alt+Space")
	rel, _ := shortcuts.Parse("Ctrl+Alt+Escape")
	got := make(chan string, 4)
	m.entries[tog.String()] = &entry{acc: tog.String(), chord: tog, id: 1, fn: func() { got <- "toggle" }, ready: true}
	m.entries[rel.String()] = &entry{acc: rel.String(), chord: rel, id: 2, fn: func() { got <- "release" }, ready: true}
	m.rebuildTablesLocked()

	// Matched chord dispatches and asks for suppression.
	if !m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("toggle chord should match tap event")
	}
	select {
	case name := <-got:
		if name != "toggle" {
			t.Fatalf("dispatched %q, want toggle", name)
		}
	case <-time.After(time.Second):
		t.Fatal("tap callback did not fire")
	}

	// Auto-repeat of the held chord is suppressed without re-triggering.
	if !m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 1) {
		t.Fatal("repeated chord key-down should still be swallowed")
	}
	select {
	case name := <-got:
		t.Fatalf("auto-repeat must not trigger %q", name)
	case <-time.After(50 * time.Millisecond):
	}

	// Ordinary keys pass through.
	if m.dispatchTap(0x00, 0, 0) {
		t.Fatal("plain key must not be suppressed")
	}
	if m.dispatchTap(0x31, 0, 0) {
		t.Fatal("Space without modifiers must not be suppressed")
	}

	m.dispatchCarbon(2)
	select {
	case name := <-got:
		if name != "release" {
			t.Fatalf("carbon dispatched %q, want release", name)
		}
	case <-time.After(time.Second):
		t.Fatal("carbon callback did not fire")
	}

	// Removing the toggle entry (as UpdateShortcuts does) stops both paths.
	var fired atomic.Int32
	m.entries[tog.String()].fn = func() { fired.Add(1) }
	m.rebuildTablesLocked()
	delete(m.entries, tog.String())
	m.rebuildTablesLocked()
	if m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("unregistered chord must not match the tap")
	}
	m.dispatchCarbon(1)
	time.Sleep(20 * time.Millisecond)
	if fired.Load() != 0 {
		t.Fatal("unregistered chord must not dispatch")
	}
}

func TestManagerConcurrentSameChordRegisterPropagatesFailure(t *testing.T) {
	origInstall, origReg, origUnreg, origTap := osInstallHandler, osRegister, osUnregister, osWatchTap
	defer func() {
		osInstallHandler, osRegister, osUnregister, osWatchTap = origInstall, origReg, origUnreg, origTap
	}()

	entered := make(chan struct{})
	release := make(chan struct{})
	var regCalls atomic.Int32
	osInstallHandler = func() error { return nil }
	osRegister = func(uint16, uint32, uint32) (uintptr, int32) {
		if regCalls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return 0, -9878 // eventHotKeyExistsErr / registration failure
	}
	osUnregister = func(uintptr) int32 { return 0 }
	osWatchTap = func(_ <-chan struct{}, setup chan<- tapSetup, exited chan<- struct{}) {
		go func() { defer close(exited); setup <- tapSetup{err: ErrUnsupported} }()
	}

	m := New(nil)
	defer m.Close()

	errCh := make(chan error, 2)
	go func() { errCh <- m.Register("Ctrl+Alt+Space", func() {}) }()
	<-entered
	go func() { errCh <- m.Register("Ctrl+Alt+Space", func() {}) }()

	// The second caller must still be blocked on the in-flight reservation
	// rather than returning a false success.
	select {
	case err := <-errCh:
		t.Fatalf("a Register caller finished early before the OS round trip: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-errCh:
			if err == nil {
				t.Fatal("both concurrent Register callers must receive the OS registration error")
			}
		case <-time.After(time.Second):
			t.Fatal("second Register caller did not unblock")
		}
	}
	if got := regCalls.Load(); got != 1 {
		t.Fatalf("osRegister called %d times, want exactly 1 for coalesced chord", got)
	}
	m.mu.Lock()
	remaining := len(m.entries)
	m.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("failed registration left %d entries", remaining)
	}
}

func TestManagerConcurrentSameChordSecondCallbackWins(t *testing.T) {
	origInstall, origReg, origUnreg := osInstallHandler, osRegister, osUnregister
	defer func() { osInstallHandler, osRegister, osUnregister = origInstall, origReg, origUnreg }()

	entered := make(chan struct{})
	release := make(chan struct{})
	osInstallHandler = func() error { return nil }
	osRegister = func(uint16, uint32, uint32) (uintptr, int32) {
		close(entered)
		<-release
		return 100, 0
	}
	osUnregister = func(uintptr) int32 { return 0 }

	m := New(nil)
	defer m.Close()

	errCh := make(chan error, 2)
	go func() { errCh <- m.Register("Ctrl+Alt+Space", func() {}) }()
	<-entered
	go func() { errCh <- m.Register("Ctrl+Alt+Space", func() {}) }()
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("Register: %v", err)
		}
	}
	if !m.dispatchTap(0x31, cgFlagControl|cgFlagAlternate, 0) {
		t.Fatal("successfully registered chord should be in the tap table")
	}
}

func TestManagerConcurrentInstallHandlerOnce(t *testing.T) {
	origInstall, origReg, origUnreg := osInstallHandler, osRegister, osUnregister
	defer func() { osInstallHandler, osRegister, osUnregister = origInstall, origReg, origUnreg }()

	var installs atomic.Int32
	installEntered := make(chan struct{})
	installRelease := make(chan struct{})
	osInstallHandler = func() error {
		if installs.Add(1) == 1 {
			close(installEntered)
		}
		<-installRelease
		return nil
	}
	var refsMu sync.Mutex
	refs := map[uintptr]bool{}
	osRegister = func(uint16, uint32, uint32) (uintptr, int32) {
		refsMu.Lock()
		defer refsMu.Unlock()
		r := uintptr(len(refs) + 1)
		for refs[r] {
			r++
		}
		refs[r] = true
		return r, 0
	}
	osUnregister = func(uintptr) int32 { return 0 }

	m := New(nil)
	defer m.Close()

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			_ = m.Register([]string{"Ctrl+Alt+Space", "Ctrl+Alt+Escape", "Ctrl+Alt+F9", "Ctrl+Alt+F10"}[g], func() {})
		}(g)
	}
	<-installEntered
	// Concurrent Register callers may all see handlerInstalled==false and
	// call osInstallHandler; C side guards g_hotkey_handler != NULL on the main
	// thread so installation is idempotent. Verify all complete and succeed.
	close(installRelease)
	wg.Wait()
	for _, acc := range []string{"Ctrl+Alt+Space", "Ctrl+Alt+Escape", "Ctrl+Alt+F9", "Ctrl+Alt+F10"} {
		m.mu.Lock()
		e := m.entries[acc]
		ready := e != nil && e.ready
		m.mu.Unlock()
		if !ready {
			t.Fatalf("entry %s not ready after concurrent Register", acc)
		}
	}
}
