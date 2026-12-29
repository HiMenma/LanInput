package wininject

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"time"
	"unicode/utf16"

	"laninput/internal/protocol"
)

// ErrUnsupported is returned on platforms without a Windows injection sink.
var ErrUnsupported = errors.New("wininject: not supported on this platform")

// ErrClosed is returned after Close has been called.
var ErrClosed = errors.New("wininject: injector closed")

// ErrNotActive is returned when an event is injected while the injector is
// inactive. Input events arriving in that state are dropped, not queued.
var ErrNotActive = errors.New("wininject: not active")

// Config controls injection behaviour.
type Config struct {
	// MetaAsCtrl maps Command (Meta) to the Windows Control key. When false,
	// Command drives the Windows key instead.
	MetaAsCtrl bool
	// Logf receives operational messages such as desktop switches. May be nil.
	Logf func(format string, args ...any)
}

// Topology returns the current display layout as a protocol topology.
func Topology() protocol.DisplayTopology {
	return protocol.DisplayTopology{Displays: Displays()}
}

// scanInput is one hardware scan-code key event in a batch submitted to
// SendInput. Order is preserved so down/up pairs reach the IME intact.
type scanInput struct {
	scan     uint16
	extended bool
	up       bool
}

// sink is the platform-specific backend. All methods are called on the
// dedicated worker goroutine, which is locked to one OS thread.
type sink interface {
	key(vk uint16, extended bool, up bool) error
	scanKey(scan uint16, extended bool, up bool) error
	scanKeys(events []scanInput) error
	unicodeKeys(units []uint16) error
	numLockOn() bool
	mouseMove(dx, dy int32) error
	// mouseMoveAbs moves the pointer to absolute virtual-desktop coordinates
	// normalized to [0, 65535] (MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK).
	mouseMoveAbs(dx, dy int32) error
	mouseButton(button uint16, down bool) error
	scroll(dx, dy int32) error
	// tick re-checks the input desktop and switches this thread onto it.
	tick()
}

// Injector serializes input injection onto one OS thread so key state,
// modifiers and the thread desktop stay consistent.
type Injector struct {
	cmds      chan command
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

type cmdKind uint8

const (
	cmdInject cmdKind = iota
	cmdSetActive
	cmdReleaseAll
	cmdDesktopTopology
)

type command struct {
	kind   cmdKind
	ev     protocol.InputEvent
	active bool
	reply  chan error
	topo   chan protocol.DisplayTopology
}

// New creates and starts an injector backed by the platform sink. On
// non-Windows platforms the injector starts but every injection call returns
// ErrUnsupported.
func New(cfg Config) (*Injector, error) {
	return newWithSink(cfg, newPlatformSink(cfg)), nil
}

func newWithSink(cfg Config, sk sink) *Injector {
	inj := &Injector{
		cmds: make(chan command),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go inj.worker(cfg, sk)
	return inj
}

func (inj *Injector) worker(cfg Config, sk sink) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(inj.done)

	st := newState(cfg, sk)
	sk.tick()
	ticker := time.NewTicker(desktopPollInterval)
	defer ticker.Stop()

	for {
		// Re-check the desktop between commands even under continuous input.
		select {
		case <-ticker.C:
			sk.tick()
		default:
		}
		select {
		case c := <-inj.cmds:
			var err error
			switch c.kind {
			case cmdInject:
				err = st.inject(c.ev)
			case cmdSetActive:
				err = st.setActive(c.active)
			case cmdReleaseAll:
				err = st.releaseAll()
			case cmdDesktopTopology:
				// Query monitors on the worker's OS thread after attaching it
				// to the current input desktop: EnumDisplayMonitors is scoped to
				// the thread's desktop and returns nothing on Winlogon.
				sk.tick()
				topo := Topology()
				c.topo <- topo
			}
			c.reply <- err
		case <-ticker.C:
			sk.tick()
		case <-inj.stop:
			// Let go of every key and button before the process/helper exits.
			_ = st.releaseAll()
			return
		}
	}
}

func (inj *Injector) call(c command) error {
	if c.reply == nil {
		c.reply = make(chan error, 1)
	}
	select {
	case inj.cmds <- c:
	case <-inj.stop:
		return ErrClosed
	}
	select {
	case err := <-c.reply:
		return err
	case <-inj.stop:
		return ErrClosed
	}
}

// Inject sends one input event to the active desktop. Events received while
// the injector is inactive are ignored.
func (inj *Injector) Inject(ev protocol.InputEvent) error {
	return inj.call(command{kind: cmdInject, ev: ev})
}

// SetActive controls whether events are injected. Deactivating releases all
// held keys, modifiers and mouse buttons immediately.
func (inj *Injector) SetActive(active bool) error {
	return inj.call(command{kind: cmdSetActive, active: active})
}

// ReleaseAll releases every key, modifier and mouse button the injector may
// still be holding.
func (inj *Injector) ReleaseAll() error {
	return inj.call(command{kind: cmdReleaseAll})
}

// DesktopTopology returns the display layout of the active input desktop,
// enumerated from the injector's own OS thread. Unlike the package-level
// Topology, this attaches the calling thread to the input desktop first so a
// helper started on winsta0\Winlogon still reports the user desktop's monitors.
func (inj *Injector) DesktopTopology() (protocol.DisplayTopology, error) {
	topoCh := make(chan protocol.DisplayTopology, 1)
	cmd := command{kind: cmdDesktopTopology, topo: topoCh}
	if err := inj.call(cmd); err != nil {
		return protocol.DisplayTopology{}, err
	}
	return <-topoCh, nil
}

// Close releases held input, stops the worker and waits for it to exit.
// Close is idempotent.
func (inj *Injector) Close() error {
	inj.closeOnce.Do(func() { close(inj.stop) })
	<-inj.done
	return nil
}

// state is owned exclusively by the worker goroutine.
type state struct {
	cfg    Config
	sk     sink
	active bool

	// modsHeld counts how many source keys currently hold each Windows
	// modifier virtual key. Command and Control can collapse onto the same
	// Windows key, so the key is released only when the count returns to zero.
	modsHeld map[uint16]int
	// keysHeld remembers non-modifier virtual keys pressed through the
	// shortcut/physical path and whether they need the extended flag.
	keysHeld map[uint16]bool
	// physHeld remembers hardware scan-code keys pressed by the IME-aware
	// text path. Text taps press and release within one command, so this map
	// is normally empty; releaseAll uses it to clean up after a failed up.
	physHeld map[physKey]bool
	// buttonsHeld is a bitmask indexed by protocol button id.
	buttonsHeld uint8

	moveX, moveY     float64
	scrollX, scrollY float64
	// zoomDetents accumulates fractional wheel notches from pinch zoom events.
	zoomDetents float64
}

func newState(cfg Config, sk sink) *state {
	return &state{
		cfg:      cfg,
		sk:       sk,
		modsHeld: make(map[uint16]int),
		keysHeld: make(map[uint16]bool),
		physHeld: make(map[physKey]bool),
	}
}

func (s *state) inject(e protocol.InputEvent) error {
	if !s.active {
		return nil
	}
	switch e.Kind {
	case protocol.KindKeyDown:
		return s.keyDown(e)
	case protocol.KindKeyUp:
		return s.keyUp(e)
	case protocol.KindMouseMove:
		return s.mouseMove(e)
	case protocol.KindMouseMoveAbs:
		return s.mouseMoveAbs(e)
	case protocol.KindMouseDown:
		return s.mouseButton(e.Code, true)
	case protocol.KindMouseUp:
		return s.mouseButton(e.Code, false)
	case protocol.KindScroll:
		return s.scroll(e)
	case protocol.KindZoom:
		return s.zoom(e)
	default:
		return nil
	}
}

func (s *state) setActive(active bool) error {
	if active {
		s.active = true
		return nil
	}
	s.active = false
	return s.releaseAll()
}

func (s *state) releaseAll() error {
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// Order: ordinary keys, transient physical keys, then modifiers, then
	// mouse buttons. Physical keys are released in scan order for determinism.
	for vk, ext := range s.keysHeld {
		keep(s.sk.key(vk, ext, true))
	}
	clear(s.keysHeld)
	phys := make([]physKey, 0, len(s.physHeld))
	for k := range s.physHeld {
		phys = append(phys, k)
	}
	sort.Slice(phys, func(i, j int) bool {
		if phys[i].scan != phys[j].scan {
			return phys[i].scan < phys[j].scan
		}
		return !phys[i].extended && phys[j].extended
	})
	for _, k := range phys {
		keep(s.sk.scanKey(k.scan, k.extended, true))
	}
	clear(s.physHeld)
	for vk := range s.modsHeld {
		keep(s.sk.key(vk, modifierExtended(vk), true))
	}
	clear(s.modsHeld)
	for btn := uint16(0); btn <= protocol.ButtonForward; btn++ {
		if s.buttonsHeld&(1<<btn) != 0 {
			keep(s.sk.mouseButton(btn, false))
		}
	}
	s.buttonsHeld = 0
	s.moveX, s.moveY = 0, 0
	s.scrollX, s.scrollY = 0, 0
	s.zoomDetents = 0
	return firstErr
}

// modifierExtended reports whether a Windows modifier virtual key needs the
// extended-key flag when injected. Right Ctrl, right Alt and the Windows keys
// are extended keys (E0-prefixed scan codes); left modifiers are not.
func modifierExtended(vk uint16) bool {
	return vk == vkRControl || vk == vkRMenu || vk == vkLWin || vk == vkRWin
}

func (s *state) keyDown(e protocol.InputEvent) error {
	k := protocol.Key(e.Code)
	if k.IsModifier() {
		m, ok := modifierFor(k, s.cfg.MetaAsCtrl)
		if !ok {
			return nil // Fn has no Windows equivalent.
		}
		if s.modsHeld[m.vk] == 0 {
			if err := s.sk.key(m.vk, modifierExtended(m.vk), false); err != nil {
				return err
			}
		}
		s.modsHeld[m.vk]++
		return nil
	}

	shortcut := e.Mods.Has(protocol.ModCtrl) || e.Mods.Has(protocol.ModAlt) || e.Mods.Has(protocol.ModMeta)
	if !shortcut && e.Text != "" {
		return s.typeText(e.Text)
	}

	// Shortcuts stay on the virtual-key path so Ctrl/Alt/Meta chords reach the
	// application rather than being consumed as text by a Chinese IME.
	vk, ext, ok := virtualKey(k)
	if !ok {
		return nil
	}
	s.keysHeld[vk] = ext
	return s.sk.key(vk, ext, false)
}

// scanBatch accumulates the scan-code events of one text command so they can
// be submitted to SendInput in a single call, keeping the IME's key sequence
// contiguous.
type scanBatch struct {
	events         []scanInput
	numLockChecked bool
	numLock        bool
}

func (b *scanBatch) down(k physKey) {
	b.events = append(b.events, scanInput{scan: k.scan, extended: k.extended})
}

func (b *scanBatch) up(k physKey) {
	b.events = append(b.events, scanInput{scan: k.scan, extended: k.extended, up: true})
}

func (b *scanBatch) tap(k physKey) {
	b.down(k)
	b.up(k)
}

func (b *scanBatch) numLockOn(sk sink) bool {
	if !b.numLockChecked {
		b.numLock = sk.numLockOn()
		b.numLockChecked = true
	}
	return b.numLock
}

// typeText converts printable text into paired hardware scan-code key presses.
// Unlike KEYEVENTF_UNICODE, these events pass through the Windows keyboard
// layout and IME, allowing Chinese IMEs to enter pinyin composition.
func (s *state) typeText(text string) error {
	var b scanBatch
	caps := beginTextLayout()
	numLockToggled := false
	nl, _ := hardwareStroke(vkNumLock)
	// NumLock taps must never share a SendInput batch with Alt+numpad digits:
	// within one batch the toggle is not reflected in GetKeyState when the
	// foreground app processes the digits, turning Alt+0xxxx into Insert/Home.
	toggleNumLock := func() error {
		if nl.scan == 0 {
			return nil
		}
		if err := s.flushScanBatch(&b); err != nil {
			return err
		}
		if err := s.sk.scanKeys([]scanInput{
			{scan: nl.scan, extended: nl.extended},
			{scan: nl.scan, extended: nl.extended, up: true},
		}); err != nil {
			s.markBatchHeld(b.events)
			return err
		}
		time.Sleep(numLockSettleDelay)
		return nil
	}
	restoreNumLock := func() error {
		if !numLockToggled {
			return s.flushScanBatch(&b)
		}
		if err := s.flushScanBatch(&b); err != nil {
			return err
		}
		if err := toggleNumLock(); err != nil {
			return err
		}
		numLockToggled = false
		return nil
	}
	for _, r := range text {
		if r > 0xffff {
			// Outside the BMP (e.g. emoji): Alt+numpad cannot encode it, so flush
			// pending physical keys and emit KEYEVENTF_UNICODE surrogate pairs.
			if err := s.flushScanBatch(&b); err != nil {
				return err
			}
			if err := restoreNumLock(); err != nil {
				return err
			}
			if err := s.sk.unicodeKeys(utf16.Encode([]rune{r})); err != nil {
				return err
			}
			continue
		}
		st, ok := strokeForRune(r, caps)
		if ok {
			s.appendStroke(&b, st)
			continue
		}
		if !numLockToggled && !b.numLockOn(s.sk) {
			if err := s.flushScanBatch(&b); err != nil {
				return err
			}
			if err := toggleNumLock(); err != nil {
				return err
			}
			numLockToggled = true
		}
		s.appendUnmappableDigits(&b, r)
	}
	return restoreNumLock()
}

const numLockSettleDelay = 15 * time.Millisecond

func (s *state) markBatchHeld(events []scanInput) {
	for _, e := range events {
		s.physHeld[physKey{scan: e.scan, extended: e.extended}] = true
	}
}

// flushScanBatch submits all events in one call. If submission fails, every
// key in the batch is marked as potentially held so releaseAll can let go of
// any dangling press (SendInput may have injected part of the batch).
func (s *state) flushScanBatch(b *scanBatch) error {
	if len(b.events) == 0 {
		return nil
	}
	events := b.events
	b.events = nil
	if err := s.sk.scanKeys(events); err != nil {
		// ErrUnsupported means no events were injected at all; any other
		// failure may have injected part of the batch, so keep every key as
		// potentially held for releaseAll.
		if !errors.Is(err, ErrUnsupported) {
			s.markBatchHeld(events)
		}
		return err
	}
	return nil
}

func (s *state) shiftHeld() bool {
	return s.modsHeld[vkLShift] > 0 || s.modsHeld[vkRShift] > 0
}

// appendStroke presses and releases one physical character key. Shift is pressed
// only when the character needs it and the user is not already holding Shift;
// extra Shift taps would toggle Chinese/English IME mode or break composition.
func (s *state) appendStroke(b *scanBatch, st keyStroke) {
	var shift physKey
	needShift := st.shift && !s.shiftHeld()
	if needShift {
		sk, ok := hardwareStroke(vkLShift)
		if !ok {
			return
		}
		shift = physKey{scan: sk.scan, extended: sk.extended}
		b.down(shift)
	}
	b.tap(physKey{scan: st.scan, extended: st.extended})
	if needShift {
		b.up(shift)
	}
}

// appendUnmappableDigits appends an Alt + numpad decimal sequence for a BMP
// character (Alt down, decimal digits, Alt up) into b. NumLock must already be
// on and is managed separately by typeText in its own SendInput calls.
func (s *state) appendUnmappableDigits(b *scanBatch, r rune) {
	altStroke, ok := hardwareStroke(vkLMenu)
	if !ok {
		return
	}
	alt := physKey{scan: altStroke.scan, extended: altStroke.extended}
	b.down(alt)
	for _, d := range altCodeDigits(uint16(r)) {
		if st, ok := hardwareStroke(vkNumpad0 + uint16(d-'0')); ok {
			b.tap(physKey{scan: st.scan, extended: st.extended})
		}
	}
	b.up(alt)
}

// altCodeDigits returns the decimal Alt-code digits for a UTF-16 code unit.
// A leading zero prevents Windows from interpreting values above 32767 as a
// signed 16-bit number.
func altCodeDigits(code uint16) []byte {
	return strconv.AppendUint([]byte{'0'}, uint64(code), 10)
}

func (s *state) keyUp(e protocol.InputEvent) error {
	k := protocol.Key(e.Code)
	if k.IsModifier() {
		m, ok := modifierFor(k, s.cfg.MetaAsCtrl)
		if !ok {
			return nil
		}
		n := s.modsHeld[m.vk]
		if n == 0 {
			return nil
		}
		if n > 1 {
			s.modsHeld[m.vk] = n - 1
			return nil
		}
		delete(s.modsHeld, m.vk)
		return s.sk.key(m.vk, modifierExtended(m.vk), true)
	}
	vk, _, ok := virtualKey(k)
	if !ok {
		return nil
	}
	ext, held := s.keysHeld[vk]
	if !held {
		// The key was delivered as text (or never pressed); nothing to release.
		return nil
	}
	delete(s.keysHeld, vk)
	return s.sk.key(vk, ext, true)
}

func (s *state) mouseMove(e protocol.InputEvent) error {
	s.moveX += float64(e.X)
	s.moveY += float64(e.Y)
	dxf, dyf := math.Trunc(s.moveX), math.Trunc(s.moveY)
	if dxf == 0 && dyf == 0 {
		return nil
	}
	s.moveX -= dxf
	s.moveY -= dyf
	dx, dy := clampInt32(dxf), clampInt32(dyf)
	if dx == 0 && dy == 0 {
		return nil
	}
	return s.sk.mouseMove(dx, dy)
}

// mouseMoveAbs injects an absolute pointer move. e.X and e.Y are normalized
// to [0,1] across the receiver's virtual desktop; Windows maps
// MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK coordinates in [0,65535]
// onto all monitors of the virtual desktop.
func (s *state) mouseMoveAbs(e protocol.InputEvent) error {
	dx := absoluteMouseCoord(float64(e.X))
	dy := absoluteMouseCoord(float64(e.Y))
	// Drop any fractional relative motion so it cannot leak into a later
	// relative move after switching back.
	s.moveX, s.moveY = 0, 0
	return s.sk.mouseMoveAbs(dx, dy)
}

// absoluteMouseCoord maps a normalized [0,1] position to the 0..65535 range
// used by MOUSEEVENTF_ABSOLUTE. Out-of-range and NaN inputs clamp to the
// nearest edge.
func absoluteMouseCoord(normalized float64) int32 {
	if math.IsNaN(normalized) || normalized <= 0 {
		return 0
	}
	if normalized >= 1 {
		return 65535
	}
	return int32(math.Round(normalized * 65535))
}

func (s *state) mouseButton(button uint16, down bool) error {
	if button > protocol.ButtonForward {
		return fmt.Errorf("wininject: invalid mouse button %d", button)
	}
	bit := uint8(1) << button
	if down {
		s.buttonsHeld |= bit
	} else {
		s.buttonsHeld &^= bit
	}
	return s.sk.mouseButton(button, down)
}

func (s *state) scroll(e protocol.InputEvent) error {
	// Scroll deltas arrive in detents (one notch of a mouse wheel; trackpads
	// produce fractional detents). Windows expects 120 units per detent.
	s.scrollX += float64(e.X)
	s.scrollY += float64(e.Y)
	dxf := math.Round(s.scrollX * windowsWheelDelta)
	dyf := math.Round(s.scrollY * windowsWheelDelta)
	dx, dy := clampInt32(dxf), clampInt32(dyf)
	if dx == 0 && dy == 0 {
		return nil
	}
	s.scrollX -= float64(dxf) / windowsWheelDelta
	s.scrollY -= float64(dyf) / windowsWheelDelta
	return s.sk.scroll(dx, dy)
}

// zoom converts trackpad pinch magnification into Ctrl+wheel, which is how
// Windows applications implement zoom. Deltas accumulate until a whole wheel
// notch is reached so small trackpad samples do not flood the input queue.
func (s *state) zoom(e protocol.InputEvent) error {
	delta := protocol.ClampZoomDelta(e.Y)
	if delta == 0 {
		return nil
	}
	s.zoomDetents += float64(delta) * zoomDetentsPerMagnification
	if math.Abs(s.zoomDetents) < 1 {
		return nil
	}
	detents := math.Trunc(s.zoomDetents)
	s.zoomDetents -= detents
	dy := clampInt32(detents * windowsWheelDelta)
	if dy == 0 {
		return nil
	}

	// Ctrl may already be held by the remote user; only synthesize it around
	// the wheel event when it is not, so a held Ctrl is never released here.
	if s.modsHeld[vkLControl] > 0 || s.modsHeld[vkRControl] > 0 {
		return s.sk.scroll(0, dy)
	}
	if err := s.sk.key(vkLControl, false, false); err != nil {
		return err
	}
	scrollErr := s.sk.scroll(0, dy)
	if upErr := s.sk.key(vkLControl, false, true); upErr != nil {
		// Ctrl may still be down; let keyUp/releaseAll clean it up.
		s.keysHeld[vkLControl] = false
		if scrollErr == nil {
			scrollErr = upErr
		}
	}
	return scrollErr
}

const (
	windowsWheelDelta = 120.0
	// zoomDetentsPerMagnification maps a pinch magnification delta to wheel
	// detents: 0.125 (12.5% scale change) is one notch, so a typical pinch
	// yields a handful of zoom steps instead of a jump.
	zoomDetentsPerMagnification = 8.0
	desktopPollInterval         = 250 * time.Millisecond
)

func clampInt32(f float64) int32 {
	if math.IsNaN(f) {
		return 0
	}
	if f > math.MaxInt32 {
		return math.MaxInt32
	}
	if f < math.MinInt32 {
		return math.MinInt32
	}
	return int32(f)
}
