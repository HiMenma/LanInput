// Package hotkey implements the macOS sender's global hotkeys.
//
// Two independent paths deliver a press to the manager:
//
//   - Carbon RegisterEventHotKey on the application event target. It needs no
//     TCC permission but macOS silently withholds matching chords from it when
//     another component (for example an enabled symbolic hotkey such as the
//     input-source switcher on Ctrl+Option+Space) claims the same combination.
//   - A session-level CGEventTap that watches raw key-down events for exactly
//     the registered chords in every foreground application. It needs the
//     Accessibility (active tap) or Input Monitoring (listen-only tap)
//     permission the sender already requests for capture, and sees chords even
//     when the system swallows them before Carbon dispatch. Only matched chord
//     events are suppressed; every other key passes through untouched.
//
// Both paths feed the same callback, so callers must deduplicate (the
// Controller's shortcut debounce does). The manager is safe for concurrent use
// and keeps the OS-specific code behind small platform hooks so the package
// builds and tests without the macOS backend.
package hotkey

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"laninput/internal/shortcuts"
)

// ErrUnsupported is returned when the platform hotkey backend is not built.
var ErrUnsupported = errors.New("hotkey: global hotkeys are only supported on macOS with cgo")

// Logger is the logging subset used by the manager.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

type chordKey struct {
	code uint16
	mods chordMods
}

type tapTable map[chordKey]func()
type carbonTable map[uint32]func()

type entry struct {
	acc   string
	chord shortcuts.Chord
	fn    func()
	id    uint32
	ref   uintptr
	// ready is set once the Carbon registration succeeded and the entry is
	// published in the callback tables. Entries still waiting for the OS
	// registration round trip stay unready and never match callbacks.
	ready bool
	// done is closed by the owner once the OS registration attempt finishes
	// (success, failure or cancellation). Concurrent Register callers for
	// the same chord wait on it and inspect err. Immutable after close.
	done chan struct{}
	err  error
}

// activeManager receives callbacks from the C event handlers. There is one
// manager per process in production; tests that never touch the OS backend
// leave it nil.
var activeManager atomic.Pointer[Manager]

// Platform hooks, replaceable in tests.
var (
	osInstallHandler = osInstallCarbonHandler
	osRegister       = osCarbonRegister
	osUnregister     = osCarbonUnregister
	osWatchTap       = osTapRun
	osSecureInput    = osSecureInputEnabled
)

// Manager owns registered global hotkeys for one application process.
type Manager struct {
	mu               sync.Mutex
	entries          map[string]*entry
	byID             map[uint32]*entry
	nextID           uint32
	log              Logger
	started          bool
	closed           bool
	handlerInstalled bool

	tapStop chan struct{}
	tapDone chan struct{}
	tapMode string

	tapTable    atomic.Pointer[tapTable]
	carbonTable atomic.Pointer[carbonTable]
}

// New creates a manager and makes it the target of OS hotkey callbacks.
func New(log Logger) *Manager {
	m := &Manager{
		entries: make(map[string]*entry),
		byID:    make(map[uint32]*entry),
		nextID:  1,
		log:     log,
	}
	tt := tapTable{}
	ct := carbonTable{}
	m.tapTable.Store(&tt)
	m.carbonTable.Store(&ct)
	activeManager.Store(m)
	return m
}

func (m *Manager) infof(format string, args ...any) {
	if m != nil && m.log != nil {
		m.log.Infof(format, args...)
	}
}

func (m *Manager) warnf(format string, args ...any) {
	if m != nil && m.log != nil {
		m.log.Warnf(format, args...)
	}
}

// Start begins watching for registered chords through a CGEventTap. Carbon
// registration happens lazily in Register, which may be called before or
// after Start.
func (m *Manager) Start() {
	m.mu.Lock()
	if m.started || m.closed {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()
	m.EnsureTap()
}

// EnsureTap starts the CGEventTap watcher when it is not running yet. It is
// safe to call repeatedly, for example after macOS permissions are granted.
func (m *Manager) EnsureTap() bool {
	m.mu.Lock()
	if m.closed || !m.started || m.tapStop != nil {
		m.mu.Unlock()
		return false
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	m.tapStop, m.tapDone = stop, done
	m.mu.Unlock()
	go m.runTap(stop, done)
	return true
}

func (m *Manager) runTap(stop <-chan struct{}, done chan struct{}) {
	defer close(done)
	setup := make(chan tapSetup, 1)
	exited := make(chan struct{})
	osWatchTap(stop, setup, exited)
	res := <-setup
	if res.err != nil {
		m.mu.Lock()
		if m.tapStop == stop {
			m.tapStop, m.tapDone, m.tapMode = nil, nil, ""
		}
		m.mu.Unlock()
		m.warnf("global hotkey watcher unavailable: %v; relying on Carbon hotkey registration only", res.err)
		return
	}
	m.mu.Lock()
	m.tapMode = res.mode
	m.mu.Unlock()
	m.infof("global hotkey watcher active (CGEventTap %s)", res.mode)
	<-stop
	<-exited
}

// TapMode reports how the CGEventTap watcher is running ("active",
// "listen-only") or "" when it is not running.
func (m *Manager) TapMode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tapMode
}

// Register binds accelerator acc to fn. The accelerator uses the shortcuts
// package syntax (for example "Ctrl+Alt+Space"). Registration with Carbon is
// attempted first; an OS error is returned so the caller can roll back.
//
// The OS registration runs without holding m.mu: on macOS it dispatches
// synchronously to the main thread, and a Carbon callback or another caller
// on the main thread waiting for m.mu would otherwise deadlock.
func (m *Manager) Register(acc string, fn func()) error {
	ch, err := shortcuts.Parse(acc)
	if err != nil {
		return err
	}
	if fn == nil {
		return errors.New("hotkey: nil callback")
	}
	if _, ok := chordKeyCode(ch); !ok {
		return fmt.Errorf("hotkey: key %q cannot be used in a global shortcut", ch.Key)
	}
	canon := ch.String()

	for {
		// Reserve the accelerator under the lock. A concurrent Register for
		// the same pending accelerator waits for the owner's OS round trip to
		// finish instead of reporting success for an unregistered chord.
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return errors.New("hotkey: manager closed")
		}
		if cur, ok := m.entries[canon]; ok {
			if cur.ready {
				cur.fn = fn
				m.rebuildTablesLocked()
				m.mu.Unlock()
				return nil
			}
			done := cur.done
			m.mu.Unlock()
			<-done
			if cur.err != nil {
				return cur.err
			}
			continue
		}
		needInstall := !m.handlerInstalled
		id := m.nextID
		m.nextID++
		e := &entry{acc: canon, chord: ch, fn: fn, id: id, done: make(chan struct{})}
		m.entries[canon] = e
		m.byID[id] = e
		m.mu.Unlock()

		err := m.osRegisterEntry(e, needInstall)
		m.mu.Lock()
		if err == nil && !m.closed && m.entries[canon] == e {
			e.ready = true
			m.rebuildTablesLocked()
			close(e.done)
			m.mu.Unlock()
			return nil
		}
		// Failed, manager closed, or unregistered while in flight: roll back
		// our reservation and report an error so callers do not record a
		// registration that is not active.
		if err == nil {
			if m.closed {
				err = errors.New("hotkey: manager closed")
			} else {
				err = fmt.Errorf("hotkey: registration of %s was canceled", canon)
			}
		}
		if m.entries[canon] == e {
			delete(m.entries, canon)
			delete(m.byID, id)
			m.rebuildTablesLocked()
		}
		e.err = err
		close(e.done)
		m.mu.Unlock()
		if e.ref != 0 {
			osUnregister(e.ref)
		}
		return err
	}
}

// osRegisterEntry performs the OS Carbon handler install and registration
// outside m.mu. It stores ref on e when registration succeeded so the caller
// can clean up after closing e.done bookkeeping.
func (m *Manager) osRegisterEntry(e *entry, needInstall bool) error {
	if needInstall {
		if err := osInstallHandler(); err != nil {
			return fmt.Errorf("hotkey: install event handler: %w", err)
		}
		m.mu.Lock()
		m.handlerInstalled = true
		m.mu.Unlock()
	}
	code, _ := chordKeyCode(e.chord)
	ref, status := osRegister(code, chordCarbonMods(e.chord), e.id)
	if status != 0 {
		return fmt.Errorf("hotkey: register %s failed (OSStatus %d)", e.acc, status)
	}
	m.mu.Lock()
	if m.closed || m.entries[e.acc] != e {
		m.mu.Unlock()
		osUnregister(ref)
		return fmt.Errorf("hotkey: registration of %s was canceled", e.acc)
	}
	e.ref = ref
	m.mu.Unlock()
	return nil
}

// Unregister removes the hotkey bound to acc from both callback paths. The OS
// unregistration runs without holding m.mu.
func (m *Manager) Unregister(acc string) {
	ch, err := shortcuts.Parse(acc)
	if err != nil {
		return
	}
	canon := ch.String()
	m.mu.Lock()
	e := m.entries[canon]
	if e != nil {
		delete(m.entries, canon)
		delete(m.byID, e.id)
		m.rebuildTablesLocked()
	}
	m.mu.Unlock()
	if e != nil && e.ready && e.ref != 0 {
		osUnregister(e.ref)
	}
}

// Close stops the watcher and releases every hotkey still registered. The OS
// unregistrations run without holding m.mu.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	stop, done := m.tapStop, m.tapDone
	m.tapStop, m.tapDone, m.tapMode = nil, nil, ""
	var refs []uintptr
	for _, e := range m.entries {
		if e.ready && e.ref != 0 {
			refs = append(refs, e.ref)
		}
	}
	m.entries = make(map[string]*entry)
	m.byID = make(map[uint32]*entry)
	m.rebuildTablesLocked()
	m.mu.Unlock()

	if stop != nil {
		close(stop)
		if done != nil {
			<-done
		}
	}
	for _, ref := range refs {
		osUnregister(ref)
	}
	if activeManager.Load() == m {
		activeManager.Store(nil)
	}
}

// rebuildTablesLocked publishes immutable lookup tables for the C callbacks.
// Only entries whose Carbon registration has completed are published.
// Callers must hold m.mu.
func (m *Manager) rebuildTablesLocked() {
	tt := make(tapTable, len(m.entries))
	ct := make(carbonTable, len(m.entries))
	for _, e := range m.entries {
		if !e.ready {
			continue
		}
		code, ok := chordKeyCode(e.chord)
		if !ok {
			continue
		}
		tt[chordKey{code: code, mods: chordModsFor(e.chord)}] = e.fn
		ct[e.id] = e.fn
	}
	m.tapTable.Store(&tt)
	m.carbonTable.Store(&ct)
}

// dispatchTap matches a raw key-down event against the table and runs the
// callback asynchronously. It reports whether the event belongs to a
// registered chord (and should be suppressed).
func (m *Manager) dispatchTap(code uint16, flags uint64, autorepeat uint32) bool {
	if m == nil {
		return false
	}
	t := m.tapTable.Load()
	if t == nil {
		return false
	}
	fn := (*t)[chordKey{code: code, mods: modsFromCGFlags(flags)}]
	if fn == nil {
		return false
	}
	// Key auto-repeat while the chord is held is part of the same press.
	if autorepeat == 0 {
		go fn()
	}
	return true
}

// dispatchCarbon runs the callback registered under a Carbon hotkey ID.
func (m *Manager) dispatchCarbon(id uint32) {
	if m == nil {
		return
	}
	t := m.carbonTable.Load()
	if t == nil {
		return
	}
	if fn := (*t)[id]; fn != nil {
		go fn()
	}
}

func (m *Manager) tapDisabled(typ uint32) {
	reason := "timeout"
	if typ == 0xFFFFFFFF {
		reason = "user input (secure event input)"
	}
	m.warnf("global hotkey watcher was disabled by macOS (%s); re-enabled", reason)
}

// SecureInputEnabled reports whether macOS Secure Event Input is active.
// While it is enabled macOS withholds keyboard events from event taps and
// hotkeys, so global hotkeys cannot fire.
func SecureInputEnabled() bool {
	return osSecureInput()
}

// tapSetup reports the outcome of starting the OS event tap watcher.
type tapSetup struct {
	mode string
	err  error
}
