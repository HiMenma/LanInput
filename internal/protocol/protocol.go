// Package protocol defines the wire format shared by the macOS sender and the
// Windows receiver. It has no platform-specific dependencies.
package protocol

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	// ProtocolVersion is negotiated in pairing and session hello messages.
	ProtocolVersion = 1
	// DefaultPort is the TCP port used for pairing, control and input frames.
	DefaultPort = 42051
	// ServiceType is the DNS-SD service instance type advertised over mDNS.
	ServiceType = "_laninput._tcp"
	// Domain is the DNS-SD domain used by the discovery layer.
	Domain = "local."
	// ALPN is the TLS application protocol name.
	ALPN = "laninput/1"
	// MaxFrameSize bounds every frame payload accepted from the network.
	MaxFrameSize = 64 * 1024
	// AppVersion is reported in DeviceInfo and logs.
	AppVersion = "0.1.0"
)

// Role values reported in DeviceInfo and mDNS TXT records.
const (
	RoleSender   = "sender"
	RoleReceiver = "receiver"
)

// FrameType identifies the payload carried by a frame.
type FrameType byte

const (
	FramePairRequest   FrameType = 0x01
	FramePairChallenge FrameType = 0x02
	FramePairConfirm   FrameType = 0x03
	FramePairResult    FrameType = 0x04
	FrameClientHello   FrameType = 0x05
	FrameSessionAccept FrameType = 0x06
	FrameSessionReject FrameType = 0x07
	FrameControl       FrameType = 0x08
	FramePing          FrameType = 0x09
	FramePong          FrameType = 0x0A
	FrameClipboard     FrameType = 0x0B
	// FrameDisplayTopology carries a DisplayTopology JSON message in either
	// direction so both peers know each other's screen layout.
	FrameDisplayTopology FrameType = 0x0C
	// FramePauseState carries a PauseState JSON message from the receiver to
	// the sender: sent right after SessionAccept and whenever the receiver's
	// local pause switch changes, so the sender stops injecting while paused
	// and waits for explicit user confirmation before resuming.
	FramePauseState FrameType = 0x0D
	FrameInput      FrameType = 0x20
	// FrameIPCRelease is only used on the local Windows service-to-agent pipe.
	FrameIPCRelease FrameType = 0x30
)

// ErrFrameTooLarge is returned when a peer announces a frame larger than MaxFrameSize.
var ErrFrameTooLarge = fmt.Errorf("protocol: frame exceeds %d bytes", MaxFrameSize)

// DeviceInfo identifies a LanInput device to its peer. Fingerprint is always the
// SHA-256 hex digest of the device's Ed25519 public key and is checked against
// the TLS certificate by the receiver.
type DeviceInfo struct {
	DeviceID    string `json:"deviceId"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Role        string `json:"role"`
	AppVersion  string `json:"appVersion,omitempty"`
}

// PairRequest is sent by a sender that wants to pair with a receiver.
type PairRequest struct {
	Protocol int        `json:"protocol"`
	Device   DeviceInfo `json:"device"`
	Nonce    string     `json:"nonce"`
}

// PairChallenge is the receiver's response to a PairRequest.
type PairChallenge struct {
	RequestID    string     `json:"requestId"`
	Device       DeviceInfo `json:"device"`
	Nonce        string     `json:"nonce"`
	ExpiresInSec int        `json:"expiresInSec"`
}

// PairConfirm carries the sender's decision after comparing the 6-digit code.
type PairConfirm struct {
	RequestID string `json:"requestId"`
	Approved  bool   `json:"approved"`
}

// PairResult tells the sender whether both sides approved the pairing.
type PairResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// ClientHello starts a normal session on an already-trusted connection.
type ClientHello struct {
	Protocol int        `json:"protocol"`
	Device   DeviceInfo `json:"device"`
	Nonce    string     `json:"nonce"`
}

// SessionAccept is the receiver's acceptance of a ClientHello.
type SessionAccept struct {
	SessionID   string     `json:"sessionId"`
	ServerNonce string     `json:"serverNonce"`
	Device      DeviceInfo `json:"device"`
	HeartbeatMS int        `json:"heartbeatMs"`
}

// SessionReject explains why a session was refused.
type SessionReject struct {
	Reason string `json:"reason"`
}

// Control enables or disables input injection on the receiver.
type Control struct {
	Active bool `json:"active"`
}

// PauseState reports whether the receiver is currently accepting input. It is
// sent right after SessionAccept and whenever the local pause switch changes
// (tray/ctl pause or resume). A paused receiver releases held keys and ignores
// Control{active:true}; the sender must stop injecting and re-confirm with the
// user after the receiver resumes.
type PauseState struct {
	Paused bool `json:"paused"`
}

// Ping and Pong implement the application-level heartbeat. TS is the sender's
// Unix microsecond timestamp and is echoed unchanged.
type Ping struct {
	ID uint64 `json:"id"`
	TS int64  `json:"ts"`
}

// Pong echoes a Ping.
type Pong struct {
	ID uint64 `json:"id"`
	TS int64  `json:"ts"`
}

// WriteFrame writes one length-prefixed frame. The header and payload are
// combined into a single Write call so small input frames go out in one syscall.
func WriteFrame(w io.Writer, typ FrameType, payload []byte) error {
	if len(payload) > MaxFrameSize {
		return ErrFrameTooLarge
	}
	buf := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(payload)))
	buf[4] = byte(typ)
	copy(buf[5:], payload)
	_, err := w.Write(buf)
	return err
}

// ReadFrame reads one frame from r. It returns io.EOF only when the stream ends
// cleanly before a frame header starts.
func ReadFrame(r io.Reader) (FrameType, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(header[0:4])
	if n > MaxFrameSize {
		return 0, nil, ErrFrameTooLarge
	}
	payload := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return FrameType(header[4]), payload, nil
}
