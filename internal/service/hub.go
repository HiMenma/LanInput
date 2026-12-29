package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
)

// AgentHub owns the pipe connection to the one active session agent. It
// implements receiver.Injector: the receiver running in Session 0 hands input
// to the hub, which forwards it to the agent running on the active input
// desktop in the console session.
type AgentHub struct {
	log *logging.Logger

	mu        sync.Mutex
	token     string
	sessionID uint32
	conn      net.Conn
	clipText  string
	topology  protocol.DisplayTopology
}

// NewAgentHub creates a hub with no agent connected.
func NewAgentHub(log *logging.Logger) *AgentHub {
	return &AgentHub{log: log}
}

func (h *AgentHub) logf(level, format string, args ...any) {
	if h.log == nil {
		return
	}
	switch level {
	case "warn":
		h.log.Warnf(format, args...)
	case "info":
		h.log.Infof(format, args...)
	default:
		h.log.Errorf(format, args...)
	}
}

// Expect installs the credentials the next agent must present. Any existing
// agent connection is closed, so a stale helper can never keep injecting after
// the active console session changed.
func (h *AgentHub) Expect(token string, sessionID uint32) {
	h.mu.Lock()
	old := h.conn
	h.conn = nil
	h.token = token
	h.sessionID = sessionID
	h.clipText = ""
	h.topology = protocol.DisplayTopology{}
	h.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// Close disconnects the current agent and forgets its credentials.
func (h *AgentHub) Close() {
	h.Expect("", 0)
}

// HandleConn authenticates one accepted agent pipe connection, then holds it
// until the agent disconnects. Callers should run it in its own goroutine.
// The agent sends nothing after AgentInit; reads only detect disconnection.
func (h *AgentHub) HandleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		h.logf("warn", "agent pipe: handshake read: %v", err)
		return
	}
	if typ != FrameAgentInit {
		h.logf("warn", "agent pipe: expected init frame, got 0x%02x", byte(typ))
		return
	}
	var init AgentInit
	if err := json.Unmarshal(payload, &init); err != nil || init.Token == "" {
		h.logf("warn", "agent pipe: invalid init message")
		return
	}

	h.mu.Lock()
	// Constant-time comparison is unnecessary here: the token is not a
	// long-term secret and the pipe is already restricted to SYSTEM/Admins,
	// but reject any mismatch before touching hub state.
	if h.token == "" || init.Token != h.token || init.SessionID != h.sessionID {
		h.mu.Unlock()
		h.logf("warn", "agent pipe: rejected agent pid=%d session=%d (bad token or stale session)", init.PID, init.SessionID)
		return
	}
	old := h.conn
	h.conn = conn
	h.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	_ = conn.SetReadDeadline(time.Time{})
	h.logf("info", "session agent connected: session=%d pid=%d desktop=%q", init.SessionID, init.PID, init.Desktop)

	// The agent pushes local clipboard changes as FrameClipboard frames and
	// its display layout as FrameDisplayTopology after AgentInit; anything else
	// is ignored for forward compatibility.
	for {
		typ, payload, err := protocol.ReadFrame(conn)
		if err != nil {
			break
		}
		switch typ {
		case protocol.FrameClipboard:
			msg, err := protocol.DecodeClipboard(payload)
			if err != nil {
				h.logf("warn", "agent pipe: invalid clipboard frame: %v", err)
				continue
			}
			h.mu.Lock()
			if h.conn == conn {
				h.clipText = msg.Text
			}
			h.mu.Unlock()
		case protocol.FrameDisplayTopology:
			var topo protocol.DisplayTopology
			if err := json.Unmarshal(payload, &topo); err != nil || topo.Validate() != nil {
				h.logf("warn", "agent pipe: invalid display topology frame")
				continue
			}
			h.mu.Lock()
			if h.conn == conn {
				h.topology = topo.Clone()
			}
			h.mu.Unlock()
		}
	}
	h.mu.Lock()
	if h.conn == conn {
		h.conn = nil
		h.topology = protocol.DisplayTopology{}
	}
	h.mu.Unlock()
	h.logf("warn", "session agent disconnected: session=%d pid=%d", init.SessionID, init.PID)
}

// AgentConnected reports whether an authenticated agent is attached.
func (h *AgentHub) AgentConnected() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conn != nil
}

// AgentSession returns the console session of the connected agent, or 0.
func (h *AgentHub) AgentSession() uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == nil {
		return 0
	}
	return h.sessionID
}

// send writes one frame to the connected agent. A failed write drops the
// connection so the supervisor can replace the helper.
func (h *AgentHub) send(typ protocol.FrameType, payload []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == nil {
		return ErrNoAgent
	}
	_ = h.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := protocol.WriteFrame(h.conn, typ, payload); err != nil {
		_ = h.conn.Close()
		h.conn = nil
		return fmt.Errorf("agent pipe write: %w", err)
	}
	return nil
}

// SetActive implements receiver.Injector. Activating without a connected
// agent fails loudly so the receiver reports control as unavailable; releasing
// is always safe.
func (h *AgentHub) SetActive(active bool) error {
	payload, err := json.Marshal(protocol.Control{Active: active})
	if err != nil {
		return err
	}
	err = h.send(protocol.FrameControl, payload)
	if errors.Is(err, ErrNoAgent) && !active {
		return nil
	}
	return err
}

// Inject implements receiver.Injector by forwarding an encoded input event.
func (h *AgentHub) Inject(ev protocol.InputEvent) error {
	payload, err := ev.Encode()
	if err != nil {
		return err
	}
	return h.send(protocol.FrameInput, payload)
}

// ReleaseAll implements receiver.Injector.
func (h *AgentHub) ReleaseAll() error {
	err := h.send(protocol.FrameIPCRelease, nil)
	if errors.Is(err, ErrNoAgent) {
		return nil
	}
	return err
}

// Topology returns the display layout last reported by the connected session
// agent, or an empty topology when no agent is connected.
func (h *AgentHub) Topology() protocol.DisplayTopology {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == nil {
		return protocol.DisplayTopology{}
	}
	return h.topology.Clone()
}

// ReadText implements receiver.Clipboard by returning the latest clipboard
// text pushed by the session agent. Without an agent there is no clipboard.
func (h *AgentHub) ReadText() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == nil {
		return "", nil
	}
	return h.clipText, nil
}

// WriteText implements receiver.Clipboard by forwarding the text to the
// session agent, which writes it to the interactive clipboard.
func (h *AgentHub) WriteText(text string) error {
	payload, err := (protocol.Clipboard{Text: text}).Encode()
	if err != nil {
		return err
	}
	if err := h.send(protocol.FrameClipboard, payload); err != nil {
		return err
	}
	h.mu.Lock()
	h.clipText = text
	h.mu.Unlock()
	return nil
}

var (
	_ receiver.Injector  = (*AgentHub)(nil)
	_ receiver.Clipboard = (*AgentHub)(nil)
)

// DecodeAgentInit parses the first agent frame. Used by tests and tooling.
func DecodeAgentInit(typ protocol.FrameType, payload []byte) (AgentInit, error) {
	if typ != FrameAgentInit {
		return AgentInit{}, fmt.Errorf("expected agent init frame, got 0x%02x", byte(typ))
	}
	var init AgentInit
	if err := json.Unmarshal(payload, &init); err != nil {
		return AgentInit{}, err
	}
	return init, nil
}
