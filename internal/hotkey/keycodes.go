package hotkey

import (
	"laninput/internal/shortcuts"
)

// macOS virtual key codes (HIToolbox Events.h / Actions.h) for the keys
// accepted by the shortcuts package.
var virtualKeyCodes = map[string]uint16{
	"A": 0x00, "S": 0x01, "D": 0x02, "F": 0x03, "H": 0x04, "G": 0x05,
	"Z": 0x06, "X": 0x07, "C": 0x08, "V": 0x09, "B": 0x0B, "Q": 0x0C,
	"W": 0x0D, "E": 0x0E, "R": 0x0F, "Y": 0x10, "T": 0x11, "1": 0x12,
	"2": 0x13, "3": 0x14, "4": 0x15, "6": 0x16, "5": 0x17, "=": 0x18,
	"9": 0x19, "7": 0x1A, "-": 0x1B, "8": 0x1C, "0": 0x1D, "]": 0x1E,
	"O": 0x1F, "U": 0x20, "[": 0x21, "I": 0x22, "P": 0x23, "Enter": 0x24,
	"L": 0x25, "J": 0x26, "'": 0x27, "K": 0x28, ";": 0x29, "\\": 0x2A,
	",": 0x2B, "/": 0x2C, "N": 0x2D, "M": 0x2E, ".": 0x2F, "Tab": 0x30,
	"Space": 0x31, "`": 0x32, "Backspace": 0x33, "Escape": 0x35,
	"Delete": 0x75, "Insert": 0x72, "Home": 0x73, "End": 0x77,
	"PageUp": 0x74, "PageDown": 0x79,
	"Left": 0x7B, "Right": 0x7C, "Down": 0x7D, "Up": 0x7E,
	"F1": 0x7A, "F2": 0x78, "F3": 0x63, "F4": 0x76, "F5": 0x60,
	"F6": 0x61, "F7": 0x62, "F8": 0x64, "F9": 0x65, "F10": 0x6D,
	"F11": 0x67, "F12": 0x6F, "F13": 0x69, "F14": 0x6B, "F15": 0x71,
	"F16": 0x6A, "F17": 0x40, "F18": 0x4F, "F19": 0x50, "F20": 0x5A,
}

// chordMods is the normalized modifier mask used to match CGEvent flags.
type chordMods uint8

const (
	modShift chordMods = 1 << iota
	modCtrl
	modAlt
	modCmd
)

// CGEventFlags modifier bits.
const (
	cgFlagShift     uint64 = 0x00020000
	cgFlagControl   uint64 = 0x00040000
	cgFlagAlternate uint64 = 0x00080000
	cgFlagCommand   uint64 = 0x00100000
)

// Carbon modifier masks (Events.h) for RegisterEventHotKey.
const (
	carbonCmdMod     uint32 = 1 << 8
	carbonShiftMod   uint32 = 1 << 9
	carbonOptionMod  uint32 = 1 << 11
	carbonControlMod uint32 = 1 << 12
)

// chordKeyCode returns the macOS virtual key code for a parsed chord.
func chordKeyCode(ch shortcuts.Chord) (uint16, bool) {
	code, ok := virtualKeyCodes[ch.Key]
	return code, ok
}

// chordModsFor returns the normalized modifier mask of a parsed chord.
func chordModsFor(ch shortcuts.Chord) chordMods {
	var m chordMods
	if ch.Shift {
		m |= modShift
	}
	if ch.Ctrl {
		m |= modCtrl
	}
	if ch.Alt {
		m |= modAlt
	}
	if ch.Cmd {
		m |= modCmd
	}
	return m
}

// chordCarbonMods returns the Carbon modifier mask for RegisterEventHotKey.
func chordCarbonMods(ch shortcuts.Chord) uint32 {
	var m uint32
	if ch.Shift {
		m |= carbonShiftMod
	}
	if ch.Ctrl {
		m |= carbonControlMod
	}
	if ch.Alt {
		m |= carbonOptionMod
	}
	if ch.Cmd {
		m |= carbonCmdMod
	}
	return m
}

// modsFromCGFlags extracts the primary modifiers from CGEventFlags. Caps Lock,
// Fn and numeric-pad flags are ignored, matching shortcuts.Chord.Matches.
func modsFromCGFlags(flags uint64) chordMods {
	var m chordMods
	if flags&cgFlagShift != 0 {
		m |= modShift
	}
	if flags&cgFlagControl != 0 {
		m |= modCtrl
	}
	if flags&cgFlagAlternate != 0 {
		m |= modAlt
	}
	if flags&cgFlagCommand != 0 {
		m |= modCmd
	}
	return m
}

// ChordFlags is the CGEventFlags modifier mask of a chord, exposed for
// diagnostics and tests.
func ChordFlags(ch shortcuts.Chord) uint64 {
	var f uint64
	if ch.Shift {
		f |= cgFlagShift
	}
	if ch.Ctrl {
		f |= cgFlagControl
	}
	if ch.Alt {
		f |= cgFlagAlternate
	}
	if ch.Cmd {
		f |= cgFlagCommand
	}
	return f
}

// chordMatchesCGEvent reports whether a key-down CGEvent (virtual key code and
// modifier flags) presses exactly ch. Extra non-primary flags are ignored.
func chordMatchesCGEvent(ch shortcuts.Chord, code uint16, flags uint64) bool {
	kc, ok := chordKeyCode(ch)
	if !ok || kc != code {
		return false
	}
	return modsFromCGFlags(flags) == chordModsFor(ch)
}
