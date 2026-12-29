package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	payload := []byte(`{"active":true}`)
	if err := WriteFrame(&buf, FrameControl, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if err := WriteFrame(&buf, FramePing, nil); err != nil {
		t.Fatalf("WriteFrame empty: %v", err)
	}
	if FramePauseState != 0x0D {
		t.Fatalf("FramePauseState = 0x%02x, want 0x0D", byte(FramePauseState))
	}
	var pb bytes.Buffer
	if err := WriteFrame(&pb, FramePauseState, []byte(`{"paused":true}`)); err != nil {
		t.Fatalf("WriteFrame pause: %v", err)
	}
	ptyp, pgot, err := ReadFrame(&pb)
	if err != nil || ptyp != FramePauseState || string(pgot) != `{"paused":true}` {
		t.Fatalf("ReadFrame pause = (%v, %q, %v)", ptyp, pgot, err)
	}
	typ, got, err := ReadFrame(&buf)
	if err != nil || typ != FrameControl || !bytes.Equal(got, payload) {
		t.Fatalf("ReadFrame = (%v, %q, %v)", typ, got, err)
	}
	typ, got, err = ReadFrame(&buf)
	if err != nil || typ != FramePing || len(got) != 0 {
		t.Fatalf("ReadFrame empty = (%v, %q, %v)", typ, got, err)
	}
	if _, _, err := ReadFrame(&buf); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestFrameRejectsOversize(t *testing.T) {
	var header [5]byte
	binary.BigEndian.PutUint32(header[:4], MaxFrameSize+1)
	_, _, err := ReadFrame(bytes.NewReader(header[:]))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge, got %v", err)
	}
	if err := WriteFrame(io.Discard, FrameInput, make([]byte, MaxFrameSize+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("WriteFrame oversize: %v", err)
	}
}

func TestKeyConstantsStartAtFour(t *testing.T) {
	if KeyA != 4 || KeyB != 5 || KeyZ != 29 || Key1 != 30 || Key0 != 39 || KeyReturn != 40 {
		t.Fatalf("unexpected key constants: A=%d B=%d Z=%d 1=%d 0=%d Return=%d", KeyA, KeyB, KeyZ, Key1, Key0, KeyReturn)
	}
	if KeyF1 != 67 || KeyLeftShift != 200 || KeyFn != 208 {
		t.Fatalf("unexpected later key constants: F1=%d LeftShift=%d Fn=%d", KeyF1, KeyLeftShift, KeyFn)
	}
	if !KeyLeftMeta.IsModifier() || KeyA.IsModifier() {
		t.Fatal("IsModifier mismatch")
	}
}

func TestInputEventRoundTrip(t *testing.T) {
	cases := []InputEvent{
		{Kind: KindKeyDown, Code: uint16(KeyA), Mods: ModShift | ModMeta, X: 0, Y: 0, Seq: 7, TimestampUs: 1700000000123456, Text: "A"},
		{Kind: KindKeyUp, Code: uint16(KeyLeftCtrl), Mods: 0, Seq: 8},
		{Kind: KindMouseMove, X: -12.5, Y: 3.25, Seq: 9},
		{Kind: KindMouseDown, Code: ButtonLeft, Seq: 10},
		{Kind: KindMouseUp, Code: ButtonForward, Seq: 11},
		{Kind: KindScroll, Flags: FlagPreciseScroll, X: -0.5, Y: 2.75, Seq: 12},
		{Kind: KindZoom, Y: 0.125, Seq: 14},
		{Kind: KindKeyDown, Code: uint16(KeyUnknown), Text: "你a", Seq: 13},
	}
	for i, want := range cases {
		b, err := want.Encode()
		if err != nil {
			t.Fatalf("case %d Encode: %v", i, err)
		}
		got, err := DecodeInputEvent(b)
		if err != nil {
			t.Fatalf("case %d Decode: %v", i, err)
		}
		want.Seq = got.Seq
		if got != want {
			t.Fatalf("case %d roundtrip mismatch:\n got %+v\nwant %+v", i, got, want)
		}
	}
}

func TestInputEventWireLayout(t *testing.T) {
	e := InputEvent{Kind: KindMouseMove, Flags: FlagPreciseScroll, Code: 3, Mods: ModCtrl, X: 1.5, Y: -2, Seq: 0x0102030405060708, TimestampUs: 42, Text: ""}
	b, err := e.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 33 {
		t.Fatalf("len = %d, want 33", len(b))
	}
	if b[0] != InputVersion || b[1] != byte(KindMouseMove) {
		t.Fatalf("header bytes = % x", b[:2])
	}
	if got := binary.LittleEndian.Uint16(b[2:4]); got != uint16(FlagPreciseScroll) {
		t.Fatalf("flags = %x", got)
	}
	if got := math.Float32frombits(binary.LittleEndian.Uint32(b[8:12])); got != 1.5 {
		t.Fatalf("x = %v", got)
	}
	if got := binary.LittleEndian.Uint64(b[16:24]); got != e.Seq {
		t.Fatalf("seq = %x", got)
	}
}

func TestInputEventRejectsInvalid(t *testing.T) {
	valid, _ := (InputEvent{Kind: KindKeyDown, Code: uint16(KeyA), Text: "a"}).Encode()

	if _, err := DecodeInputEvent(valid[:10]); err == nil {
		t.Fatal("short buffer should fail")
	}
	badVersion := append([]byte(nil), valid...)
	badVersion[0] = 2
	if _, err := DecodeInputEvent(badVersion); err == nil {
		t.Fatal("bad version should fail")
	}
	badKind := append([]byte(nil), valid...)
	badKind[1] = 99
	if _, err := DecodeInputEvent(badKind); err == nil {
		t.Fatal("bad kind should fail")
	}
	badLen := append([]byte(nil), valid...)
	badLen[32] = 2
	if _, err := DecodeInputEvent(badLen); err == nil {
		t.Fatal("length mismatch should fail")
	}
	badText := append([]byte(nil), valid...)
	badText = append(badText, 0x01) // control character, not printable
	badText[32] = 2
	if _, err := DecodeInputEvent(badText); err == nil {
		t.Fatal("non-printable text should fail")
	}
	if _, err := (InputEvent{Kind: KindScroll, Text: "x"}).Encode(); err == nil {
		t.Fatal("scroll with text should fail")
	}
	if _, err := (InputEvent{Kind: KindZoom, Text: "x"}).Encode(); err == nil {
		t.Fatal("zoom with text should fail")
	}
	if _, err := (InputEvent{Kind: KindKeyDown, Text: strings.Repeat("a", MaxTextBytes+1)}).Encode(); err == nil {
		t.Fatal("text over limit should fail")
	}
	for _, text := range []string{"\u0085", "\uF700", "\uF8FF"} {
		if _, err := (InputEvent{Kind: KindKeyDown, Text: text}).Encode(); err == nil {
			t.Fatalf("non-printable text %q should fail", text)
		}
	}
	badUTF8 := InputEvent{Kind: KindKeyDown, Text: string([]byte{0xff, 0xfe})}
	if _, err := badUTF8.Encode(); err == nil {
		t.Fatal("invalid UTF-8 should fail")
	}
	badFlags := InputEvent{Kind: KindMouseMove, Flags: 1 << 9}
	if _, err := badFlags.Encode(); err == nil {
		t.Fatal("unknown flags should fail")
	}
}

func TestClampZoomDelta(t *testing.T) {
	cases := []struct {
		in, want float32
	}{
		{0.1, 0.1},
		{-0.25, -0.25},
		{MaxZoomDelta, MaxZoomDelta},
		{-MaxZoomDelta, -MaxZoomDelta},
		{2, MaxZoomDelta},
		{-2, -MaxZoomDelta},
		{float32(math.NaN()), 0},
	}
	for _, tc := range cases {
		if got := ClampZoomDelta(tc.in); got != tc.want {
			t.Errorf("ClampZoomDelta(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
