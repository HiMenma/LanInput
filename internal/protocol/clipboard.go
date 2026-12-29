package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

const (
	// ClipboardVersion is the first byte of every encoded Clipboard payload.
	ClipboardVersion = 1
	// clipboardHeader is version(1) + SHA-256 text hash(32) + text length(4).
	clipboardHeader = 1 + sha256.Size + 4
	// MaxClipboardTextSize bounds the UTF-8 text carried by one Clipboard
	// frame. The encoded payload is clipboardHeader + len(text), so the
	// largest accepted text still fits in a single MaxFrameSize frame.
	MaxClipboardTextSize = MaxFrameSize - clipboardHeader
)

var (
	// ErrClipboardTooLarge is returned when clipboard text exceeds MaxClipboardTextSize.
	ErrClipboardTooLarge = errors.New("protocol: clipboard text too large")
	// ErrClipboardInvalid is returned for malformed clipboard payloads.
	ErrClipboardInvalid = errors.New("protocol: invalid clipboard payload")
	// ErrClipboardHashMismatch is returned when a payload hash does not match its text.
	ErrClipboardHashMismatch = errors.New("protocol: clipboard hash mismatch")
)

// HashText returns the SHA-256 digest of text used for clipboard dedupe.
func HashText(text string) [sha256.Size]byte {
	return sha256.Sum256([]byte(text))
}

// Clipboard carries plain-text clipboard content. The wire payload also stores
// the SHA-256 hash of the text so both peers can detect duplicate or echoed
// updates without comparing full strings.
type Clipboard struct {
	Text string
}

// Encode serializes c into the payload of a FrameClipboard frame.
func (c Clipboard) Encode() ([]byte, error) {
	if len(c.Text) > MaxClipboardTextSize {
		return nil, ErrClipboardTooLarge
	}
	if !utf8.ValidString(c.Text) {
		return nil, ErrClipboardInvalid
	}
	buf := make([]byte, clipboardHeader+len(c.Text))
	buf[0] = ClipboardVersion
	hash := HashText(c.Text)
	copy(buf[1:1+sha256.Size], hash[:])
	binary.LittleEndian.PutUint32(buf[1+sha256.Size:clipboardHeader], uint32(len(c.Text)))
	copy(buf[clipboardHeader:], c.Text)
	return buf, nil
}

// DecodeClipboard parses and validates a FrameClipboard payload.
func DecodeClipboard(payload []byte) (Clipboard, error) {
	if len(payload) < clipboardHeader || payload[0] != ClipboardVersion {
		return Clipboard{}, ErrClipboardInvalid
	}
	n32 := binary.LittleEndian.Uint32(payload[1+sha256.Size : clipboardHeader])
	if n32 > uint32(MaxClipboardTextSize) {
		return Clipboard{}, ErrClipboardTooLarge
	}
	if len(payload) != clipboardHeader+int(n32) {
		return Clipboard{}, ErrClipboardInvalid
	}
	text := string(payload[clipboardHeader:])
	if !utf8.ValidString(text) {
		return Clipboard{}, ErrClipboardInvalid
	}
	var want [sha256.Size]byte
	copy(want[:], payload[1:1+sha256.Size])
	if HashText(text) != want {
		return Clipboard{}, ErrClipboardHashMismatch
	}
	return Clipboard{Text: text}, nil
}
