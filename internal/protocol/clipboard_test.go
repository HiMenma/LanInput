package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

func TestClipboardRoundTrip(t *testing.T) {
	cases := []string{
		"",
		"hello",
		"多行文本\nwith\ttabs and emoji 🚀",
		strings.Repeat("x", MaxClipboardTextSize),
	}
	for i, text := range cases {
		payload, err := (Clipboard{Text: text}).Encode()
		if err != nil {
			t.Fatalf("case %d Encode: %v", i, err)
		}
		if len(payload) > MaxFrameSize {
			t.Fatalf("case %d payload is %d bytes, exceeds MaxFrameSize %d", i, len(payload), MaxFrameSize)
		}
		got, err := DecodeClipboard(payload)
		if err != nil {
			t.Fatalf("case %d Decode: %v", i, err)
		}
		if got.Text != text {
			t.Fatalf("case %d round trip mismatch: got %d bytes, want %d", i, len(got.Text), len(text))
		}
	}
}

func TestClipboardMaxSizeFitsOneFrame(t *testing.T) {
	payload, err := (Clipboard{Text: strings.Repeat("a", MaxClipboardTextSize)}).Encode()
	if err != nil {
		t.Fatalf("Encode max: %v", err)
	}
	if len(payload) != MaxFrameSize {
		t.Fatalf("encoded max payload = %d bytes, want %d", len(payload), MaxFrameSize)
	}
	var buf bytes.Buffer
	if err := WriteFrame(&buf, FrameClipboard, payload); err != nil {
		t.Fatalf("WriteFrame max clipboard: %v", err)
	}
	typ, got, err := ReadFrame(&buf)
	if err != nil || typ != FrameClipboard {
		t.Fatalf("ReadFrame = (0x%02x, %v)", byte(typ), err)
	}
	msg, err := DecodeClipboard(got)
	if err != nil || len(msg.Text) != MaxClipboardTextSize {
		t.Fatalf("Decode max frame = (%d bytes, %v)", len(msg.Text), err)
	}
}

func TestClipboardRejectsOversize(t *testing.T) {
	if _, err := (Clipboard{Text: strings.Repeat("a", MaxClipboardTextSize+1)}).Encode(); !errors.Is(err, ErrClipboardTooLarge) {
		t.Fatalf("Encode oversize error = %v, want ErrClipboardTooLarge", err)
	}
	// A header that claims more text than the limit is rejected even if the
	// payload length matches the claimed size.
	payload := make([]byte, clipboardHeader)
	payload[0] = ClipboardVersion
	binary.LittleEndian.PutUint32(payload[1+32:clipboardHeader], uint32(MaxClipboardTextSize+1))
	if _, err := DecodeClipboard(payload); !errors.Is(err, ErrClipboardTooLarge) {
		t.Fatalf("Decode oversize error = %v, want ErrClipboardTooLarge", err)
	}
}

func TestClipboardRejectsMalformedPayloads(t *testing.T) {
	valid, err := (Clipboard{Text: "hello"}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeClipboard(nil); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("empty payload error = %v", err)
	}
	short := append([]byte(nil), valid[:clipboardHeader-1]...)
	if _, err := DecodeClipboard(short); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("short payload error = %v", err)
	}
	wrongVersion := append([]byte(nil), valid...)
	wrongVersion[0] = 2
	if _, err := DecodeClipboard(wrongVersion); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("wrong version error = %v", err)
	}
	trailing := append(append([]byte(nil), valid...), '!')
	if _, err := DecodeClipboard(trailing); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("trailing bytes error = %v", err)
	}
	truncated := valid[:len(valid)-1]
	if _, err := DecodeClipboard(truncated); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("truncated payload error = %v", err)
	}
}

func TestClipboardRejectsHashMismatch(t *testing.T) {
	valid, err := (Clipboard{Text: "hello"}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	badHash := append([]byte(nil), valid...)
	badHash[1] ^= 0xff
	if _, err := DecodeClipboard(badHash); !errors.Is(err, ErrClipboardHashMismatch) {
		t.Fatalf("tampered hash error = %v", err)
	}
	badText := append([]byte(nil), valid...)
	badText[len(badText)-1] = '!'
	if _, err := DecodeClipboard(badText); !errors.Is(err, ErrClipboardHashMismatch) {
		t.Fatalf("tampered text error = %v", err)
	}
}

func TestClipboardRejectsInvalidUTF8(t *testing.T) {
	if _, err := (Clipboard{Text: string([]byte{0xff, 0xfe})}).Encode(); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("Encode invalid UTF-8 error = %v", err)
	}
	payload := make([]byte, clipboardHeader+2)
	payload[0] = ClipboardVersion
	binary.LittleEndian.PutUint32(payload[1+32:clipboardHeader], 2)
	payload[clipboardHeader] = 0xff
	payload[clipboardHeader+1] = 0xfe
	hash := HashText(string([]byte{0xff, 0xfe}))
	copy(payload[1:1+32], hash[:])
	if _, err := DecodeClipboard(payload); !errors.Is(err, ErrClipboardInvalid) {
		t.Fatalf("Decode invalid UTF-8 error = %v", err)
	}
}

func TestClipboardFrameTypeIsDistinct(t *testing.T) {
	seen := map[FrameType]string{
		FramePairRequest:   "PairRequest",
		FramePairChallenge: "PairChallenge",
		FramePairConfirm:   "PairConfirm",
		FramePairResult:    "PairResult",
		FrameClientHello:   "ClientHello",
		FrameSessionAccept: "SessionAccept",
		FrameSessionReject: "SessionReject",
		FrameControl:       "Control",
		FramePing:          "Ping",
		FramePong:          "Pong",
		FrameClipboard:     "Clipboard",
		FrameInput:         "Input",
		FrameIPCRelease:    "IPCRelease",
	}
	if len(seen) != 13 {
		t.Fatalf("frame type collision: %v", seen)
	}
	if FrameClipboard == 0 {
		t.Fatal("FrameClipboard must be non-zero")
	}
}
