package multiscreen

import (
	"math"
	"testing"

	"laninput/internal/protocol"
)

func topo(displays ...protocol.Display) protocol.DisplayTopology {
	return protocol.DisplayTopology{Displays: displays}
}

func disp(id string, x, y, w, h int, primary bool) protocol.Display {
	return protocol.Display{ID: id, X: x, Y: y, Width: w, Height: h, Primary: primary}
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestSingleDisplayKeepsLegacyBehavior(t *testing.T) {
	m := New(
		topo(disp("mac", 0, 0, 1440, 900, true)),
		topo(disp("win", 0, 0, 1920, 1080, true)),
		Config{},
	)
	if m.Enabled() {
		t.Fatal("single display on both sides must not enable edge switching")
	}
	if m.State() != StateRemote {
		t.Fatalf("initial state = %v, want remote", m.State())
	}
	if res := m.MoveRemote(10, 10); res.SendRemote || res.Transition != nil {
		t.Fatalf("disabled MoveRemote = %+v", res)
	}
	if res := m.MoveLocal(10, 10); res.SendRemote || res.Transition != nil {
		t.Fatalf("disabled MoveLocal = %+v", res)
	}
}

func TestInvalidOrEmptyTopologyDisables(t *testing.T) {
	m := New(
		topo(disp("mac", 0, 0, 1440, 900, true)),
		protocol.DisplayTopology{},
		Config{},
	)
	if m.Enabled() {
		t.Fatal("missing remote topology must disable edge switching")
	}
	m = New(
		protocol.DisplayTopology{},
		topo(disp("w1", 0, 0, 1920, 1080, true), disp("w2", 1920, 0, 1920, 1080, false)),
		Config{},
	)
	if m.Enabled() {
		t.Fatal("missing local topology must disable edge switching")
	}
}

func TestRemoteMultiDisplayMovementAndReturn(t *testing.T) {
	m := New(
		topo(disp("mac", 0, 0, 1440, 900, true)),
		topo(
			disp("w1", 0, 0, 1920, 1080, true),
			disp("w2", 1920, 0, 1920, 1080, false),
		),
		Config{RemoteSide: SideRight},
	)
	if !m.Enabled() {
		t.Fatal("multi-display remote should enable edge switching")
	}
	// Starts centered on the 3840x1080 remote virtual desktop.
	nx, ny := m.RemoteNormalized()
	if !approx(nx, 0.5) || !approx(ny, 0.5) {
		t.Fatalf("initial normalized = (%v,%v), want (0.5,0.5)", nx, ny)
	}

	// Deltas scale from the 1440px local desktop to the 3840px remote desktop.
	res := m.MoveRemote(144, 0)
	if !res.SendRemote || res.Transition != nil {
		t.Fatalf("MoveRemote = %+v", res)
	}
	wantNX := (1920 + 144*(3840.0/1440.0)) / 3840.0
	if !approx(float64(res.RemoteX), wantNX) || !approx(float64(res.RemoteY), 0.5) {
		t.Fatalf("normalized = (%v,%v), want (%v,0.5)", res.RemoteX, res.RemoteY, wantNX)
	}

	// Moving past the left edge returns control to the local desktop at its
	// right edge with the vertical position mapped back.
	res = m.MoveRemote(-5000, 0)
	if res.Transition == nil {
		t.Fatalf("expected remote -> local transition, got %+v", res)
	}
	tr := res.Transition
	if tr.From != StateRemote || tr.To != StateLocal || tr.Side != SideRight {
		t.Fatalf("transition = %+v", tr)
	}
	if tr.LocalX != 1439 || !approx(tr.LocalY, 450) {
		t.Fatalf("local entry = (%v,%v), want (1439,450)", tr.LocalX, tr.LocalY)
	}
	if m.State() != StateLocal {
		t.Fatalf("state = %v, want local", m.State())
	}
	if x, y := m.LocalCursor(); x != 1439 || y != 450 {
		t.Fatalf("local cursor = (%v,%v)", x, y)
	}

	// Movement inside the local desktop stays local and emits nothing.
	if res := m.MoveLocal(-10, 5); res.SendRemote || res.Transition != nil {
		t.Fatalf("local move = %+v", res)
	}
	if x, y := m.LocalCursor(); x != 1429 || y != 455 {
		t.Fatalf("local cursor after move = (%v,%v)", x, y)
	}
}

func TestLocalMultiDisplaySeamMapping(t *testing.T) {
	// Mac has a 1440x900 primary and a 1920x1080 display to its right; Windows
	// has a single 1920x1080 display.
	m := New(
		topo(
			disp("m1", 0, 0, 1440, 900, true),
			disp("m2", 1440, 0, 1920, 1080, false),
		),
		topo(disp("w1", 0, 0, 1920, 1080, true)),
		Config{RemoteSide: SideRight},
	)
	if !m.Enabled() {
		t.Fatal("multi-display local should enable edge switching")
	}
	// Return to local first by moving off the remote left edge.
	if res := m.MoveRemote(-100000, 0); res.Transition == nil {
		t.Fatalf("expected transition, got %+v", res)
	}
	// The local union bounds are 3360x1080; returning lands at the right edge.
	if x, y := m.LocalCursor(); x != 3359 || y != 540 {
		t.Fatalf("local cursor = (%v,%v), want (3359,540)", x, y)
	}
	// Crossing the seam maps the vertical position onto the remote display.
	res := m.MoveLocal(1, 0)
	if res.Transition == nil || res.Transition.To != StateRemote {
		t.Fatalf("expected local -> remote transition, got %+v", res)
	}
	if !res.SendRemote || res.RemoteX != 0 {
		t.Fatalf("entry = %+v, want normalized x=0", res)
	}
	if !approx(res.RemoteY, 540.0/1080.0) {
		t.Fatalf("entry y = %v, want %v", res.RemoteY, 540.0/1080.0)
	}
	// Moving back across the seam returns to local at its right edge.
	res = m.MoveRemote(-100000, 0)
	if res.Transition == nil || res.Transition.To != StateLocal {
		t.Fatalf("expected remote -> local transition, got %+v", res)
	}
	if res.Transition.LocalX != 3359 {
		t.Fatalf("local x = %v, want 3359", res.Transition.LocalX)
	}
}

func TestRemoteLeftOfLocal(t *testing.T) {
	m := New(
		topo(disp("mac", 0, 0, 1440, 900, true)),
		topo(
			disp("w1", 0, 0, 1920, 1080, true),
			disp("w2", 1920, 0, 1920, 1080, false),
		),
		Config{RemoteSide: SideLeft},
	)
	if !m.Enabled() {
		t.Fatal("expected enabled")
	}
	// Leave the remote desktop through its right edge -> local left edge.
	res := m.MoveRemote(100000, 0)
	if res.Transition == nil || res.Transition.To != StateLocal || res.Transition.Side != SideLeft {
		t.Fatalf("remote -> local = %+v", res)
	}
	if res.Transition.LocalX != 0 || !approx(res.Transition.LocalY, 450) {
		t.Fatalf("local entry = (%v,%v), want (0,450)", res.Transition.LocalX, res.Transition.LocalY)
	}
	// Cross the local left edge -> remote right edge (x=3839).
	res = m.MoveLocal(-1, 0)
	if res.Transition == nil || res.Transition.To != StateRemote {
		t.Fatalf("local -> remote = %+v", res)
	}
	if !res.SendRemote || !approx(float64(res.RemoteX), 3839.0/3840.0) {
		t.Fatalf("remote entry x = %v, want %v", res.RemoteX, 3839.0/3840.0)
	}
}

func TestVerticalSeamBottom(t *testing.T) {
	m := New(
		topo(disp("mac", 0, 0, 1440, 900, true)),
		topo(
			disp("w1", 0, 0, 1920, 1080, true),
			disp("w2", 1920, 0, 1920, 1080, false),
		),
		Config{RemoteSide: SideBottom},
	)
	if !m.Enabled() {
		t.Fatal("expected enabled")
	}
	// Remote is below local: returning crosses the remote top edge (y < 0) and
	// lands on the local bottom edge.
	res := m.MoveRemote(0, -100000)
	if res.Transition == nil || res.Transition.To != StateLocal {
		t.Fatalf("remote -> local = %+v", res)
	}
	if !approx(res.Transition.LocalY, 899) {
		t.Fatalf("local y = %v, want 899", res.Transition.LocalY)
	}
	// Crossing the local bottom edge enters the remote at its top edge (y=0).
	res = m.MoveLocal(0, 1)
	if res.Transition == nil || res.Transition.To != StateRemote {
		t.Fatalf("local -> remote = %+v", res)
	}
	if res.RemoteY != 0 || res.Transition.RemoteY != 0 {
		t.Fatalf("remote entry = %+v, want y=0", res)
	}
}

func TestSyncLocalCursorDetectsEdge(t *testing.T) {
	m := New(
		topo(
			disp("m1", 0, 0, 1440, 900, true),
			disp("m2", 1440, 0, 1920, 1080, false),
		),
		topo(disp("w1", 0, 0, 1920, 1080, true)),
		Config{RemoteSide: SideRight},
	)
	if res := m.MoveRemote(-100000, 0); res.Transition == nil {
		t.Fatalf("expected transition to local, got %+v", res)
	}
	// A captured global coordinate inside the local desktop only updates the
	// tracked cursor position.
	if res := m.SyncLocalCursor(2000, 100); res.Transition != nil || res.SendRemote {
		t.Fatalf("inside sync = %+v", res)
	}
	if x, y := m.LocalCursor(); x != 2000 || y != 100 {
		t.Fatalf("local cursor = (%v,%v), want (2000,100)", x, y)
	}
	// A coordinate past the union right edge crosses into the remote desktop.
	res := m.SyncLocalCursor(3360, 540)
	if res.Transition == nil || res.Transition.To != StateRemote || !res.SendRemote {
		t.Fatalf("edge sync = %+v", res)
	}
	if res.RemoteX != 0 || !approx(res.RemoteY, 0.5) {
		t.Fatalf("remote entry = (%v,%v), want (0,0.5)", res.RemoteX, res.RemoteY)
	}
}

func TestRemoteMovementClampsToBounds(t *testing.T) {
	m := New(
		topo(disp("mac", 0, 0, 1440, 900, true)),
		topo(
			disp("w1", 0, 0, 1920, 1080, true),
			disp("w2", 1920, 0, 1920, 1080, false),
		),
		Config{RemoteSide: SideRight},
	)
	// Move far right and down: stays on the remote desktop, clamped to edges.
	res := m.MoveRemote(100000, 100000)
	if res.Transition != nil || !res.SendRemote {
		t.Fatalf("MoveRemote = %+v", res)
	}
	if !approx(float64(res.RemoteX), 3839.0/3840.0) || !approx(float64(res.RemoteY), 1079.0/1080.0) {
		t.Fatalf("clamped = (%v,%v)", res.RemoteX, res.RemoteY)
	}
}
