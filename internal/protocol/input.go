package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"
)

const (
	// InputVersion is the first byte of every encoded InputEvent.
	InputVersion = 1
	// MaxTextBytes limits the UTF-8 text carried by one key event.
	MaxTextBytes = 32
	inputHeader  = 33
)

// EventKind identifies an input event type.
type EventKind uint8

const (
	KindKeyDown   EventKind = 1
	KindKeyUp     EventKind = 2
	KindMouseMove EventKind = 3
	KindMouseDown EventKind = 4
	KindMouseUp   EventKind = 5
	KindScroll    EventKind = 6
	KindZoom      EventKind = 7
	// KindMouseMoveAbs moves the remote pointer to an absolute position on
	// the receiver's virtual desktop. X and Y are normalized to [0,1] across
	// the receiver's reported DisplayTopology bounds.
	KindMouseMoveAbs EventKind = 8
)

// IsValid reports whether k is a known event kind.
func (k EventKind) IsValid() bool { return k >= KindKeyDown && k <= KindMouseMoveAbs }

// MaxZoomDelta bounds the magnification delta carried by one KindZoom event.
// macOS reports trackpad pinch as an incremental scale change (0.1 = 10%);
// one event is normally far smaller, so ±0.5 keeps a single event from
// producing an unbounded zoom burst while leaving headroom for fast pinches.
const MaxZoomDelta = 0.5

// ClampZoomDelta bounds a zoom delta to ±MaxZoomDelta and maps NaN to zero.
func ClampZoomDelta(delta float32) float32 {
	if math.IsNaN(float64(delta)) {
		return 0
	}
	if delta > MaxZoomDelta {
		return MaxZoomDelta
	}
	if delta < -MaxZoomDelta {
		return -MaxZoomDelta
	}
	return delta
}

// EventFlags carries event-specific metadata.
type EventFlags uint16

// FlagPreciseScroll marks a continuous (trackpad) scroll event.
const FlagPreciseScroll EventFlags = 1 << 0

// Mods is a snapshot of the modifier keys held when the event was captured.
type Mods uint16

const (
	ModShift Mods = 1 << iota
	ModCtrl
	ModAlt
	ModMeta
	ModCapsLock
	ModFn
	ModNumpad
)

// Has reports whether all bits in m are set.
func (m Mods) Has(flag Mods) bool { return m&flag == flag }

// Mouse button identifiers stored in InputEvent.Code for mouse down/up.
const (
	ButtonLeft    uint16 = 0
	ButtonRight   uint16 = 1
	ButtonMiddle  uint16 = 2
	ButtonBack    uint16 = 3
	ButtonForward uint16 = 4
)

// Key is a portable keyboard key identifier. Layout-dependent characters travel
// separately in InputEvent.Text; Key is used for shortcuts and non-text keys.
type Key uint16

const (
	KeyUnknown Key = 0
)

const (
	KeyA Key = 4 + iota // 4
	KeyB
	KeyC
	KeyD
	KeyE
	KeyF
	KeyG
	KeyH
	KeyI
	KeyJ
	KeyK
	KeyL
	KeyM
	KeyN
	KeyO
	KeyP
	KeyQ
	KeyR
	KeyS
	KeyT
	KeyU
	KeyV
	KeyW
	KeyX
	KeyY
	KeyZ

	Key1
	Key2
	Key3
	Key4
	Key5
	Key6
	Key7
	Key8
	Key9
	Key0

	KeyReturn
	KeyEscape
	KeyBackspace
	KeyTab
	KeySpace
	KeyMinus
	KeyEqual
	KeyLeftBracket
	KeyRightBracket
	KeyBackslash
	KeySemicolon
	KeyQuote
	KeyGrave
	KeyComma
	KeyPeriod
	KeySlash
	KeyCapsLock
	KeyInsert
	KeyHome
	KeyPageUp
	KeyDelete
	KeyEnd
	KeyPageDown
	KeyRight
	KeyLeft
	KeyDown
	KeyUp

	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
	KeyF13
	KeyF14
	KeyF15
	KeyF16
	KeyF17
	KeyF18
	KeyF19
	KeyF20
	KeyF21
	KeyF22
	KeyF23
	KeyF24

	KeyPrintScreen
	KeyScrollLock
	KeyPause
	KeyNumLock
	KeyNumpadDivide
	KeyNumpadMultiply
	KeyNumpadSubtract
	KeyNumpadAdd
	KeyNumpadDecimal
	KeyNumpad0
	KeyNumpad1
	KeyNumpad2
	KeyNumpad3
	KeyNumpad4
	KeyNumpad5
	KeyNumpad6
	KeyNumpad7
	KeyNumpad8
	KeyNumpad9
	KeyNumpadEnter
	KeyMenu
)

const (
	// Modifier keys. Each side reports a physical key so the receiver can
	// inject the matching Windows modifier without inferring it from text.
	KeyLeftShift Key = 200 + iota
	KeyRightShift
	KeyLeftCtrl
	KeyRightCtrl
	KeyLeftAlt
	KeyRightAlt
	KeyLeftMeta
	KeyRightMeta
	KeyFn
)

// IsModifier reports whether k is a modifier key.
func (k Key) IsModifier() bool { return k >= KeyLeftShift && k <= KeyFn }

// InputEvent is one keyboard, mouse, scroll or zoom sample.
type InputEvent struct {
	Kind        EventKind
	Flags       EventFlags
	Code        uint16 // Key for keyboard events, button ID for mouse button events
	Mods        Mods
	X           float32 // mouse dx, or horizontal scroll in detents
	Y           float32 // mouse dy, vertical scroll in detents (positive = up), or zoom delta for KindZoom (positive = zoom in)
	Seq         uint64
	TimestampUs int64
	Text        string
}

// Validate checks field invariants before encoding or after decoding.
func (e InputEvent) Validate() error {
	if !e.Kind.IsValid() {
		return fmt.Errorf("protocol: invalid event kind %d", e.Kind)
	}
	if len(e.Text) > MaxTextBytes {
		return fmt.Errorf("protocol: text too long (%d bytes)", len(e.Text))
	}
	if !utf8.ValidString(e.Text) {
		return errors.New("protocol: text is not valid UTF-8")
	}
	if e.Flags & ^FlagPreciseScroll != 0 {
		return fmt.Errorf("protocol: unknown event flags 0x%x", uint16(e.Flags))
	}
	switch e.Kind {
	case KindKeyDown, KindKeyUp:
		if e.Text != "" {
			if len(e.Text) > 0 && !isPrintable(e.Text) {
				return errors.New("protocol: key event text must be printable")
			}
		}
	case KindMouseMove, KindMouseDown, KindMouseUp, KindScroll, KindZoom:
		if e.Text != "" {
			return errors.New("protocol: non-key event must not carry text")
		}
	case KindMouseMoveAbs:
		if e.Text != "" {
			return errors.New("protocol: non-key event must not carry text")
		}
		if math.IsNaN(float64(e.X)) || math.IsInf(float64(e.X), 0) || e.X < 0 || e.X > 1 ||
			math.IsNaN(float64(e.Y)) || math.IsInf(float64(e.Y), 0) || e.Y < 0 || e.Y > 1 {
			return fmt.Errorf("protocol: absolute mouse position out of range (%v,%v)", e.X, e.Y)
		}
	}
	return nil
}

// isPrintable rejects control characters (C0, DEL, C1) and macOS function-key
// private-use sentinels while still permitting printable Unicode scalar values.
func isPrintable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r >= 0xf700 && r <= 0xf8ff) {
			return false
		}
	}
	return true
}

// Encode serializes e into its compact binary representation.
func (e InputEvent) Encode() ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	buf := make([]byte, inputHeader+len(e.Text))
	buf[0] = InputVersion
	buf[1] = byte(e.Kind)
	binary.LittleEndian.PutUint16(buf[2:4], uint16(e.Flags))
	binary.LittleEndian.PutUint16(buf[4:6], e.Code)
	binary.LittleEndian.PutUint16(buf[6:8], uint16(e.Mods))
	binary.LittleEndian.PutUint32(buf[8:12], math.Float32bits(e.X))
	binary.LittleEndian.PutUint32(buf[12:16], math.Float32bits(e.Y))
	binary.LittleEndian.PutUint64(buf[16:24], e.Seq)
	binary.LittleEndian.PutUint64(buf[24:32], uint64(e.TimestampUs))
	buf[32] = byte(len(e.Text))
	copy(buf[33:], e.Text)
	return buf, nil
}

// DecodeInputEvent parses a binary InputEvent payload.
func DecodeInputEvent(b []byte) (InputEvent, error) {
	var e InputEvent
	if len(b) < inputHeader {
		return e, fmt.Errorf("protocol: input event too short (%d bytes)", len(b))
	}
	if b[0] != InputVersion {
		return e, fmt.Errorf("protocol: unsupported input event version %d", b[0])
	}
	textLen := int(b[32])
	if len(b) != inputHeader+textLen {
		return e, fmt.Errorf("protocol: input event length mismatch: have %d, want %d", len(b), inputHeader+textLen)
	}
	e.Kind = EventKind(b[1])
	e.Flags = EventFlags(binary.LittleEndian.Uint16(b[2:4]))
	e.Code = binary.LittleEndian.Uint16(b[4:6])
	e.Mods = Mods(binary.LittleEndian.Uint16(b[6:8]))
	e.X = math.Float32frombits(binary.LittleEndian.Uint32(b[8:12]))
	e.Y = math.Float32frombits(binary.LittleEndian.Uint32(b[12:16]))
	e.Seq = binary.LittleEndian.Uint64(b[16:24])
	e.TimestampUs = int64(binary.LittleEndian.Uint64(b[24:32]))
	if textLen > 0 {
		e.Text = string(b[33 : 33+textLen])
	}
	if err := e.Validate(); err != nil {
		return InputEvent{}, err
	}
	return e, nil
}
