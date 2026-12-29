// Package multiscreen implements multi-display coordinate mapping and the
// cross-screen edge switching state machine shared by the macOS sender and the
// Windows receiver.
//
// The machine models two desktops: the local desktop (the macOS machine the
// user is sitting at) and the remote desktop (the Windows machine). Each side
// may have one or more displays; their union is a bounding rectangle in that
// side's global pointer coordinates. When edge switching is enabled (at least
// one side has more than one display), crossing the configured seam edge of
// the local desktop moves control to the remote desktop at the mapped position
// on the remote seam edge, and crossing the opposite edge of the remote desktop
// returns control to the local desktop. Single-display configurations on both
// sides keep Enabled false so the caller can preserve the original relative
// pointer behavior unchanged.
package multiscreen

import (
	"math"

	"laninput/internal/protocol"
)

// Side identifies a side of a desktop bounding rectangle.
type Side uint8

const (
	SideNone Side = iota
	SideLeft
	SideRight
	SideTop
	SideBottom
)

func (s Side) valid() bool {
	return s == SideLeft || s == SideRight || s == SideTop || s == SideBottom
}

// Config positions the remote (Windows) desktop relative to the local (macOS)
// desktop. The zero value places the remote desktop to the right of the local
// one, the common left-macOS / right-Windows arrangement.
type Config struct {
	RemoteSide Side
}

// State is the side of the seam that currently owns pointer control.
type State uint8

const (
	// StateLocal means the pointer is on the local desktop and events pass
	// through to local applications.
	StateLocal State = iota
	// StateRemote means the pointer is on the remote desktop and pointer input
	// is forwarded as absolute coordinates.
	StateRemote
)

// Transition describes a state change caused by a pointer movement.
type Transition struct {
	From State
	To   State
	// Side is the local desktop side that carries the seam (Config.RemoteSide).
	Side Side
	// RemoteX/RemoteY are the normalized [0,1] coordinates to send to the
	// remote machine when entering the remote state.
	RemoteX, RemoteY float64
	// LocalX/LocalY are global local-desktop coordinates where the local
	// cursor should be placed when returning to the local state.
	LocalX, LocalY float64
}

// Result is returned by MoveLocal and MoveRemote.
type Result struct {
	// Transition is non-nil when the state machine changed state.
	Transition *Transition
	// RemoteX/RemoteY are normalized [0,1] coordinates on the remote desktop
	// to forward to the receiver when SendRemote is true.
	RemoteX, RemoteY float64
	// SendRemote reports whether the caller should send an absolute pointer
	// move (protocol.KindMouseMoveAbs) to the remote machine.
	SendRemote bool
}

type bounds struct {
	minX, minY float64
	maxX, maxY float64 // exclusive edges
}

func (b bounds) width() float64  { return b.maxX - b.minX }
func (b bounds) height() float64 { return b.maxY - b.minY }

func boundsOf(displays []protocol.Display) (bounds, bool) {
	if len(displays) == 0 {
		return bounds{}, false
	}
	b := bounds{
		minX: float64(displays[0].X),
		minY: float64(displays[0].Y),
		maxX: float64(displays[0].Right()),
		maxY: float64(displays[0].Bottom()),
	}
	for _, d := range displays[1:] {
		b.minX = math.Min(b.minX, float64(d.X))
		b.minY = math.Min(b.minY, float64(d.Y))
		b.maxX = math.Max(b.maxX, float64(d.Right()))
		b.maxY = math.Max(b.maxY, float64(d.Bottom()))
	}
	if b.width() <= 0 || b.height() <= 0 {
		return bounds{}, false
	}
	return b, true
}

// Machine is the edge-switching state machine. It is not safe for concurrent
// use; the controller owns one instance on its input pump goroutine.
type Machine struct {
	cfg     Config
	local   bounds
	remote  bounds
	enabled bool
	state   State

	localX, localY   float64
	remoteX, remoteY float64 // pixel coordinates on the remote desktop
}

// New builds a machine from the local and remote display topologies. Invalid
// or empty topologies disable edge switching. The machine starts in
// StateRemote, matching the sender's "start control" action, with the remote
// pointer at the center of the remote desktop.
func New(local, remote protocol.DisplayTopology, cfg Config) *Machine {
	if !cfg.RemoteSide.valid() {
		cfg.RemoteSide = SideRight
	}
	m := &Machine{cfg: cfg, state: StateRemote}
	lb, lok := boundsOf(local.Displays)
	rb, rok := boundsOf(remote.Displays)
	if local.Validate() != nil || remote.Validate() != nil || !lok || !rok {
		return m
	}
	m.local, m.remote = lb, rb
	// Single-display on both sides keeps the original relative pointer path.
	m.enabled = len(local.Displays) > 1 || len(remote.Displays) > 1
	m.localX = lb.minX + lb.width()/2
	m.localY = lb.minY + lb.height()/2
	m.remoteX = rb.minX + rb.width()/2
	m.remoteY = rb.minY + rb.height()/2
	return m
}

// Enabled reports whether multi-display edge switching is active. When false,
// callers must keep the single-screen relative-movement behavior.
func (m *Machine) Enabled() bool { return m != nil && m.enabled }

// State returns the current control state.
func (m *Machine) State() State {
	if m == nil {
		return StateRemote
	}
	return m.state
}

// SetLocalCursor seeds the local pointer position, for example from the macOS
// cursor location when control starts.
func (m *Machine) SetLocalCursor(x, y float64) {
	if m == nil || !m.enabled {
		return
	}
	m.localX = clamp(x, m.local.minX, m.local.maxX-1)
	m.localY = clamp(y, m.local.minY, m.local.maxY-1)
}

// LocalCursor returns the tracked local pointer position.
func (m *Machine) LocalCursor() (x, y float64) {
	if m == nil {
		return 0, 0
	}
	return m.localX, m.localY
}

// RemoteNormalized returns the current remote pointer position normalized to
// [0,1] across the remote desktop bounds.
func (m *Machine) RemoteNormalized() (nx, ny float64) {
	if m == nil || !m.enabled {
		return 0, 0
	}
	return m.normalizedRemote(m.remoteX, m.remoteY)
}

func (m *Machine) normalizedRemote(x, y float64) (float64, float64) {
	nx := clamp((x-m.remote.minX)/m.remote.width(), 0, 1)
	ny := clamp((y-m.remote.minY)/m.remote.height(), 0, 1)
	return nx, ny
}

// MoveLocal applies a pointer delta while the local desktop owns control. It
// reports a transition when the pointer crosses the seam edge into the remote
// desktop.
func (m *Machine) MoveLocal(dx, dy float64) Result {
	if m == nil || !m.enabled || m.state != StateLocal {
		return Result{}
	}
	return m.moveLocalTo(m.localX+dx, m.localY+dy)
}

// SyncLocalCursor updates the local pointer to an absolute global-display
// position (for example from the macOS event tap) while the local desktop owns
// control, and reports a transition when the position is across the seam edge
// on the remote desktop.
func (m *Machine) SyncLocalCursor(x, y float64) Result {
	if m == nil || !m.enabled || m.state != StateLocal {
		return Result{}
	}
	return m.moveLocalTo(x, y)
}

func (m *Machine) moveLocalTo(nx, ny float64) Result {
	crossed := false
	switch m.cfg.RemoteSide {
	case SideRight:
		crossed = nx >= m.local.maxX
	case SideLeft:
		crossed = nx < m.local.minX
	case SideTop:
		crossed = ny < m.local.minY
	case SideBottom:
		crossed = ny >= m.local.maxY
	}
	if !crossed {
		m.localX = clamp(nx, m.local.minX, m.local.maxX-1)
		m.localY = clamp(ny, m.local.minY, m.local.maxY-1)
		return Result{}
	}

	// Map the perpendicular coordinate proportionally onto the remote desktop
	// and enter at the remote edge that faces the local desktop.
	var rx, ry float64
	switch m.cfg.RemoteSide {
	case SideRight:
		rx = m.remote.minX
		ry = m.remote.minY + clamp((ny-m.local.minY)/m.local.height(), 0, 1)*m.remote.height()
	case SideLeft:
		rx = m.remote.maxX - 1
		ry = m.remote.minY + clamp((ny-m.local.minY)/m.local.height(), 0, 1)*m.remote.height()
	case SideTop:
		ry = m.remote.maxY - 1
		rx = m.remote.minX + clamp((nx-m.local.minX)/m.local.width(), 0, 1)*m.remote.width()
	case SideBottom:
		ry = m.remote.minY
		rx = m.remote.minX + clamp((nx-m.local.minX)/m.local.width(), 0, 1)*m.remote.width()
	}
	m.state = StateRemote
	m.remoteX = clamp(rx, m.remote.minX, m.remote.maxX-1)
	m.remoteY = clamp(ry, m.remote.minY, m.remote.maxY-1)
	rnx, rny := m.normalizedRemote(m.remoteX, m.remoteY)
	tr := &Transition{
		From: StateLocal, To: StateRemote, Side: m.cfg.RemoteSide,
		RemoteX: rnx, RemoteY: rny,
	}
	return Result{Transition: tr, RemoteX: rnx, RemoteY: rny, SendRemote: true}
}

// MoveRemote applies a local pointer delta while the remote desktop owns
// control. Deltas are scaled from the local desktop size to the remote desktop
// size so proportional movement is preserved across different resolutions. It
// reports a transition when the remote pointer crosses the seam edge back to
// the local desktop; otherwise SendRemote is true with the new normalized
// position to forward to the receiver.
func (m *Machine) MoveRemote(dx, dy float64) Result {
	if m == nil || !m.enabled || m.state != StateRemote {
		return Result{}
	}
	scaleX := m.remote.width() / m.local.width()
	scaleY := m.remote.height() / m.local.height()
	nx := m.remoteX + dx*scaleX
	ny := m.remoteY + dy*scaleY

	returned := false
	switch m.cfg.RemoteSide {
	case SideRight:
		returned = nx < m.remote.minX
	case SideLeft:
		returned = nx >= m.remote.maxX
	case SideTop:
		returned = ny >= m.remote.maxY
	case SideBottom:
		returned = ny < m.remote.minY
	}
	if returned {
		return m.returnToLocal(nx, ny)
	}

	m.remoteX = clamp(nx, m.remote.minX, m.remote.maxX-1)
	m.remoteY = clamp(ny, m.remote.minY, m.remote.maxY-1)
	rnx, rny := m.normalizedRemote(m.remoteX, m.remoteY)
	return Result{RemoteX: rnx, RemoteY: rny, SendRemote: true}
}

func (m *Machine) returnToLocal(rx, ry float64) Result {
	var lx, ly float64
	switch m.cfg.RemoteSide {
	case SideRight:
		lx = m.local.maxX - 1
		ly = m.local.minY + clamp((ry-m.remote.minY)/m.remote.height(), 0, 1)*m.local.height()
	case SideLeft:
		lx = m.local.minX
		ly = m.local.minY + clamp((ry-m.remote.minY)/m.remote.height(), 0, 1)*m.local.height()
	case SideTop:
		ly = m.local.minY
		lx = m.local.minX + clamp((rx-m.remote.minX)/m.remote.width(), 0, 1)*m.local.width()
	case SideBottom:
		ly = m.local.maxY - 1
		lx = m.local.minX + clamp((rx-m.remote.minX)/m.remote.width(), 0, 1)*m.local.width()
	}
	m.state = StateLocal
	m.localX = clamp(lx, m.local.minX, m.local.maxX-1)
	m.localY = clamp(ly, m.local.minY, m.local.maxY-1)
	return Result{Transition: &Transition{
		From: StateRemote, To: StateLocal, Side: m.cfg.RemoteSide,
		LocalX: m.localX, LocalY: m.localY,
	}}
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
