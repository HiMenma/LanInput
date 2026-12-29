package protocol

import (
	"encoding/json"
	"math"
	"testing"
)

func TestDisplayTopologyRoundTrip(t *testing.T) {
	topo := DisplayTopology{Displays: []Display{
		{ID: "1", X: 0, Y: 0, Width: 1728, Height: 1117, Scale: 2, Primary: true},
		{ID: "2", X: 1728, Y: 0, Width: 1920, Height: 1080, Scale: 1},
	}}
	if err := topo.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	raw, err := json.Marshal(topo)
	if err != nil {
		t.Fatal(err)
	}
	var got DisplayTopology
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Displays) != 2 || got.Displays[0] != topo.Displays[0] || got.Displays[1] != topo.Displays[1] {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	clone := topo.Clone()
	clone.Displays[0].Width = 1
	if topo.Displays[0].Width == 1 {
		t.Fatal("Clone shares the backing slice")
	}
}

func TestDisplayTopologyValidation(t *testing.T) {
	if err := (DisplayTopology{}).Validate(); err != nil {
		t.Fatalf("empty topology should be valid: %v", err)
	}
	bad := []DisplayTopology{
		{Displays: []Display{{X: 0, Y: 0, Width: 0, Height: 1080}}},
		{Displays: []Display{{X: 0, Y: 0, Width: 1920, Height: -1}}},
		{Displays: []Display{{X: 0, Y: 0, Width: 70000, Height: 1080}}},
		{Displays: []Display{{X: 0, Y: 0, Width: 100, Height: 100, Scale: -1}}},
		{Displays: []Display{{X: 0, Y: 0, Width: 100, Height: 100, Scale: 100}}},
		{Displays: []Display{{X: 0, Y: 0, Width: 100, Height: 100, Scale: math.NaN()}}},
	}
	many := make([]Display, MaxDisplays+1)
	for i := range many {
		many[i] = Display{X: i * 100, Width: 100, Height: 100}
	}
	bad = append(bad, DisplayTopology{Displays: many})
	for i, topo := range bad {
		if err := topo.Validate(); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, topo)
		}
	}
}

func TestAbsoluteMouseEventRoundTrip(t *testing.T) {
	ev := InputEvent{Kind: KindMouseMoveAbs, X: 0.25, Y: 1, Seq: 3}
	b, err := ev.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, err := DecodeInputEvent(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Kind != KindMouseMoveAbs || got.X != 0.25 || got.Y != 1 || got.Seq != 3 {
		t.Fatalf("roundtrip = %+v", got)
	}
	for _, bad := range []InputEvent{
		{Kind: KindMouseMoveAbs, X: -0.01, Y: 0.5},
		{Kind: KindMouseMoveAbs, X: 0.5, Y: 1.01},
		{Kind: KindMouseMoveAbs, X: float32(math.NaN()), Y: 0.5},
		{Kind: KindMouseMoveAbs, X: 0.5, Y: float32(math.Inf(1))},
		{Kind: KindMouseMoveAbs, X: 0.5, Y: 0.5, Text: "x"},
	} {
		if _, err := bad.Encode(); err == nil {
			t.Errorf("expected error for %+v", bad)
		}
	}
}

func TestDisplayTopologyFrameTypeIsDistinct(t *testing.T) {
	seen := map[FrameType]string{
		FramePairRequest: "PairRequest", FramePairChallenge: "PairChallenge",
		FramePairConfirm: "PairConfirm", FramePairResult: "PairResult",
		FrameClientHello: "ClientHello", FrameSessionAccept: "SessionAccept",
		FrameSessionReject: "SessionReject", FrameControl: "Control",
		FramePing: "Ping", FramePong: "Pong", FrameClipboard: "Clipboard",
		FrameDisplayTopology: "DisplayTopology", FrameInput: "Input",
		FrameIPCRelease: "IPCRelease",
	}
	if len(seen) != 14 {
		t.Fatalf("frame type collision: %v", seen)
	}
}
