//go:build windows

package wininject

import (
	"reflect"
	"testing"
	"unsafe"
)

// TestAbsoluteMouseInputFlags verifies that absolute pointer moves use
// MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK with the
// normalized coordinates in dx/dy.
func TestAbsoluteMouseInputFlags(t *testing.T) {
	in := absoluteMouseMoveInput(32768, 16384)
	mi := (*winMouseInput)(unsafe.Pointer(&in.data[0]))
	wantFlags := uint32(mouseEventMove | mouseEventAbsolute | mouseEventVirtualDesk)
	if wantFlags != 0xC001 {
		t.Fatalf("absolute flags = %#x, want 0xc001", wantFlags)
	}
	if in.typ != inputMouse || mi.dx != 32768 || mi.dy != 16384 || mi.dwFlags != wantFlags {
		t.Fatalf("unexpected absolute INPUT %+v / %+v", in, *mi)
	}
}

// TestScanKeyInputFlags verifies that hardware scan-code injection uses
// wVk=0 with KEYEVENTF_SCANCODE, never KEYEVENTF_UNICODE.
func TestScanKeyInputFlags(t *testing.T) {
	cases := []struct {
		name      string
		scan      uint16
		extended  bool
		up        bool
		wantFlags uint32
	}{
		{"down", 0x1e, false, false, 0x0008},
		{"up", 0x1e, false, true, 0x000a},
		{"extended down", 0x1c, true, false, 0x0009},
		{"extended up", 0x1c, true, true, 0x000b},
	}
	for _, tc := range cases {
		flags := scanKeyFlags(tc.extended, tc.up)
		if flags != tc.wantFlags {
			t.Fatalf("%s: flags = %04x, want %04x", tc.name, flags, tc.wantFlags)
		}
		in := makeKeyInput(0, tc.scan, flags)
		ki := (*winKeybdInput)(unsafe.Pointer(&in.data[0]))
		if in.typ != inputKeybd || ki.wVk != 0 || ki.wScan != tc.scan || ki.dwFlags != flags {
			t.Fatalf("%s: unexpected INPUT %+v / %+v", tc.name, in, *ki)
		}
	}
}

// TestScanKeyBatchChunks verifies that a long scan-code batch is split into
// SendInput-sized chunks on down/up boundaries without reordering events.
func TestScanKeyBatchChunks(t *testing.T) {
	events := make([]scanInput, 0, 300)
	for i := 0; i < 150; i++ {
		events = append(events, scanInput{scan: 0x1e}, scanInput{scan: 0x1e, up: true})
	}
	chunks := chunkScanInputs(events)
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want >= 2", len(chunks))
	}
	var flat []scanInput
	for _, c := range chunks {
		if len(c) > 2*sendInputChunkSize {
			t.Fatalf("chunk too large: %d", len(c))
		}
		assertPairedScanInputs(t, c)
		flat = append(flat, c...)
	}
	if !reflect.DeepEqual(flat, events) {
		t.Fatalf("flattened chunks differ from input sequence")
	}

	// Verify every built winInput keeps wVk=0 and KEYEVENTF_SCANCODE.
	var ins []winInput
	for _, e := range events[:4] {
		ins = append(ins, makeKeyInput(0, e.scan, scanKeyFlags(e.extended, e.up)))
	}
	for _, in := range ins {
		ki := (*winKeybdInput)(unsafe.Pointer(&in.data[0]))
		if in.typ != inputKeybd || ki.wVk != 0 || ki.dwFlags&keyEventScanCode == 0 {
			t.Fatalf("unexpected batch INPUT %+v / %+v", in, *ki)
		}
	}
}
