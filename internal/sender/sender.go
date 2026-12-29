// Package sender implements the macOS-side TLS client: first-time pairing with
// a 6-digit SAS and normal pinned sessions with heartbeat and reconnect support.
package sender

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/secure"
	"laninput/internal/trust"
)

// Target is a receiver endpoint to dial.
type Target struct {
	Endpoint    string `json:"endpoint"`
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name,omitempty"`
}

// RejectedError is returned when a receiver refuses a session with SessionReject.
type RejectedError struct {
	Reason string
}

func (e *RejectedError) Error() string { return "receiver rejected session: " + e.Reason }

// ErrPairingRejected means the local user or the remote user declined pairing.
var ErrPairingRejected = errors.New("pairing rejected")

// PairCallbacks lets the UI present the 6-digit code and block until the user
// confirms or rejects. OnChallenge must return promptly when ctx is cancelled.
type PairCallbacks struct {
	OnChallenge func(ctx context.Context, code string, peer protocol.DeviceInfo) (approved bool, err error)
}

func cleanName(name string) string {
	r := []rune(strings.TrimSpace(name))
	if len(r) > 48 {
		r = r[:48]
	}
	out := make([]rune, 0, len(r))
	for _, c := range r {
		if c < 0x20 || c == 0x7f {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return "Unknown device"
	}
	return string(out)
}

func dialTLS(ctx context.Context, id *identity.Identity, endpoint, expectedFP string) (*tls.Conn, error) {
	raw, err := (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 10 * time.Second}).DialContext(ctx, "tcp", endpoint)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", endpoint, err)
	}
	if tc, ok := raw.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(10 * time.Second)
	}
	cert, err := id.TLSCertificate()
	if err != nil {
		raw.Close()
		return nil, err
	}
	conn := tls.Client(raw, secure.ClientTLSConfig(cert, expectedFP))
	hctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("tls handshake with %s: %w", endpoint, err)
	}
	return conn, nil
}

func writeJSON(conn net.Conn, typ protocol.FrameType, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return protocol.WriteFrame(conn, typ, payload)
}

// Pair performs first-time pairing with endpoint. The peer is authenticated by
// comparing the 6-digit code shown by both applications. On success the caller
// should persist the returned trust.Peer and then dial with Dial.
func Pair(ctx context.Context, id *identity.Identity, endpoint string, cb PairCallbacks, log *logging.Logger) (trust.Peer, error) {
	if log == nil {
		log = logging.NewMemory(nil)
	}
	if cb.OnChallenge == nil {
		return trust.Peer{}, errors.New("sender: pairing callback is required")
	}
	conn, err := dialTLS(ctx, id, endpoint, "")
	if err != nil {
		return trust.Peer{}, err
	}
	defer conn.Close()
	// Closing the connection on cancellation unblocks reads after the local
	// user has approved while waiting for the receiver's administrator.
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	nonce, err := secure.RandomToken(24)
	if err != nil {
		return trust.Peer{}, err
	}
	req := protocol.PairRequest{
		Protocol: protocol.ProtocolVersion,
		Device:   id.DeviceInfo(protocol.RoleSender),
		Nonce:    nonce,
	}
	if err := writeJSON(conn, protocol.FramePairRequest, req); err != nil {
		return trust.Peer{}, fmt.Errorf("send PairRequest: %w", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		return trust.Peer{}, fmt.Errorf("read PairChallenge: %w", err)
	}
	if typ == protocol.FramePairResult {
		var res protocol.PairResult
		_ = json.Unmarshal(payload, &res)
		return trust.Peer{}, fmt.Errorf("receiver refused pairing: %s", res.Reason)
	}
	if typ != protocol.FramePairChallenge {
		return trust.Peer{}, fmt.Errorf("sender: expected PairChallenge, got frame 0x%02x", byte(typ))
	}
	var challenge protocol.PairChallenge
	if err := json.Unmarshal(payload, &challenge); err != nil {
		return trust.Peer{}, err
	}
	if challenge.RequestID == "" || challenge.Nonce == "" {
		return trust.Peer{}, errors.New("sender: incomplete PairChallenge")
	}
	cs := conn.ConnectionState()
	certFP, err := secure.PeerFingerprint(cs)
	if err != nil {
		return trust.Peer{}, err
	}
	msgFP, err := identity.NormalizeFingerprint(challenge.Device.Fingerprint)
	if err != nil || subtle.ConstantTimeCompare([]byte(msgFP), []byte(certFP)) != 1 {
		return trust.Peer{}, errors.New("sender: receiver fingerprint does not match its certificate")
	}
	exporter, err := secure.ExportPairingMaterial(cs)
	if err != nil {
		return trust.Peer{}, err
	}
	code := secure.PairingSAS(exporter, id.Fingerprint(), certFP, nonce, challenge.Nonce, challenge.RequestID)
	_ = conn.SetDeadline(time.Time{})

	approved, err := cb.OnChallenge(ctx, code, protocol.DeviceInfo{
		DeviceID:    certFP[:16],
		Name:        cleanName(challenge.Device.Name),
		Fingerprint: certFP,
		Role:        protocol.RoleReceiver,
		AppVersion:  challenge.Device.AppVersion,
	})
	if err != nil {
		return trust.Peer{}, fmt.Errorf("local pairing confirmation: %w", err)
	}
	confirm := protocol.PairConfirm{RequestID: challenge.RequestID, Approved: approved}
	if err := writeJSON(conn, protocol.FramePairConfirm, confirm); err != nil {
		return trust.Peer{}, fmt.Errorf("send PairConfirm: %w", err)
	}
	if !approved {
		return trust.Peer{}, ErrPairingRejected
	}
	wait := time.Duration(challenge.ExpiresInSec+15) * time.Second
	if wait < 150*time.Second {
		wait = 150 * time.Second
	}
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	typ, payload, err = protocol.ReadFrame(conn)
	if err != nil {
		return trust.Peer{}, fmt.Errorf("wait for PairResult: %w", err)
	}
	if typ != protocol.FramePairResult {
		return trust.Peer{}, fmt.Errorf("sender: expected PairResult, got frame 0x%02x", byte(typ))
	}
	var res protocol.PairResult
	if err := json.Unmarshal(payload, &res); err != nil {
		return trust.Peer{}, err
	}
	if !res.OK {
		reason := res.Reason
		if reason == "" {
			reason = "unknown reason"
		}
		return trust.Peer{}, fmt.Errorf("pairing was not approved: %s", reason)
	}
	now := time.Now().UTC()
	log.Infof("paired with %q (%s) at %s", cleanName(challenge.Device.Name), certFP[:12], endpoint)
	return trust.Peer{
		Fingerprint: certFP,
		DeviceID:    certFP[:16],
		Name:        cleanName(challenge.Device.Name),
		Role:        protocol.RoleReceiver,
		Endpoint:    endpoint,
		PairedAt:    now,
		LastSeen:    now,
	}, nil
}

// Session is an authenticated input session to one receiver.
type Session struct {
	conn   *tls.Conn
	id     *identity.Identity
	log    *logging.Logger
	accept protocol.SessionAccept

	writeMu sync.Mutex
	seq     atomic.Uint64
	pingSeq atomic.Uint64
	latency atomic.Int64
	done    chan struct{}

	clipMu      sync.Mutex
	clipHandler func(text string)

	topoMu      sync.Mutex
	topology    protocol.DisplayTopology
	topoHandler func(protocol.DisplayTopology)

	pauseMu      sync.Mutex
	paused       bool
	pauseHandler func(bool)

	closeOnce sync.Once
	errMu     sync.Mutex
	err       error

	pingMu sync.Mutex
	pings  map[uint64]time.Time
}

// Dial connects to target, pins the receiver's fingerprint, performs the
// ClientHello/SessionAccept exchange and starts heartbeat goroutines.
func Dial(ctx context.Context, id *identity.Identity, target Target, log *logging.Logger) (*Session, error) {
	if log == nil {
		log = logging.NewMemory(nil)
	}
	if target.Endpoint == "" {
		return nil, errors.New("sender: empty endpoint")
	}
	fp, err := identity.NormalizeFingerprint(target.Fingerprint)
	if err != nil {
		return nil, fmt.Errorf("sender: pinned fingerprint required: %w", err)
	}
	conn, err := dialTLS(ctx, id, target.Endpoint, fp)
	if err != nil {
		return nil, err
	}
	nonce, err := secure.RandomToken(16)
	if err != nil {
		conn.Close()
		return nil, err
	}
	hello := protocol.ClientHello{
		Protocol: protocol.ProtocolVersion,
		Device:   id.DeviceInfo(protocol.RoleSender),
		Nonce:    nonce,
	}
	if err := writeJSON(conn, protocol.FrameClientHello, hello); err != nil {
		conn.Close()
		return nil, fmt.Errorf("send ClientHello: %w", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read SessionAccept: %w", err)
	}
	if typ == protocol.FrameSessionReject {
		var rej protocol.SessionReject
		_ = json.Unmarshal(payload, &rej)
		conn.Close()
		if rej.Reason == "" {
			rej.Reason = "rejected"
		}
		return nil, &RejectedError{Reason: rej.Reason}
	}
	if typ != protocol.FrameSessionAccept {
		conn.Close()
		return nil, fmt.Errorf("sender: expected SessionAccept, got frame 0x%02x", byte(typ))
	}
	var accept protocol.SessionAccept
	if err := json.Unmarshal(payload, &accept); err != nil {
		conn.Close()
		return nil, err
	}
	if accept.SessionID == "" {
		conn.Close()
		return nil, errors.New("sender: SessionAccept missing session id")
	}
	if accept.Device.Fingerprint != "" {
		gotFP, err := identity.NormalizeFingerprint(accept.Device.Fingerprint)
		if err != nil || subtle.ConstantTimeCompare([]byte(gotFP), []byte(fp)) != 1 {
			conn.Close()
			return nil, errors.New("sender: SessionAccept device fingerprint mismatch")
		}
	}
	_ = conn.SetDeadline(time.Time{})
	s := &Session{
		conn:   conn,
		id:     id,
		log:    log,
		accept: accept,
		done:   make(chan struct{}),
		pings:  map[uint64]time.Time{},
	}
	go s.readLoop()
	go s.pingLoop()
	log.Infof("session %s established with %q at %s (heartbeat %dms)", accept.SessionID, cleanName(accept.Device.Name), target.Endpoint, accept.HeartbeatMS)
	return s, nil
}

// SessionID returns the receiver-assigned session identifier.
func (s *Session) SessionID() string { return s.accept.SessionID }

// Peer returns the receiver's DeviceInfo from SessionAccept.
func (s *Session) Peer() protocol.DeviceInfo { return s.accept.Device }

// Latency returns the most recent heartbeat round-trip time.
func (s *Session) Latency() time.Duration { return time.Duration(s.latency.Load()) }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns the reason the session ended, if any.
func (s *Session) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

func (s *Session) finish(err error) {
	s.closeOnce.Do(func() {
		if err == nil {
			err = errors.New("session closed")
		}
		s.errMu.Lock()
		s.err = err
		s.errMu.Unlock()
		close(s.done)
		_ = s.conn.Close()
	})
}

// Close ends the session and unblocks Dial/Send callers.
func (s *Session) Close() error {
	s.finish(errors.New("session closed by sender"))
	return nil
}

func (s *Session) writeFrame(typ protocol.FrameType, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := protocol.WriteFrame(s.conn, typ, payload); err != nil {
		s.finish(err)
		return err
	}
	return nil
}

// SetActive tells the receiver whether to inject subsequent input events.
func (s *Session) SetActive(active bool) error {
	payload, err := json.Marshal(protocol.Control{Active: active})
	if err != nil {
		return err
	}
	return s.writeFrame(protocol.FrameControl, payload)
}

// SendInput assigns the next sequence number and sends one input event.
func (s *Session) SendInput(ev protocol.InputEvent) error {
	ev.Seq = s.seq.Add(1)
	if ev.TimestampUs == 0 {
		ev.TimestampUs = time.Now().UnixMicro()
	}
	payload, err := ev.Encode()
	if err != nil {
		return err
	}
	return s.writeFrame(protocol.FrameInput, payload)
}

// SendClipboard sends clipboard text to the receiver.
func (s *Session) SendClipboard(text string) error {
	payload, err := (protocol.Clipboard{Text: text}).Encode()
	if err != nil {
		return err
	}
	return s.writeFrame(protocol.FrameClipboard, payload)
}

// SetClipboardHandler installs the callback invoked for clipboard text from
// the receiver. The handler runs on the session read loop and must return
// promptly; pass nil to remove it.
func (s *Session) SetClipboardHandler(fn func(text string)) {
	s.clipMu.Lock()
	s.clipHandler = fn
	s.clipMu.Unlock()
}

// SendTopology reports this machine's display layout to the receiver for
// multi-display coordinate mapping.
func (s *Session) SendTopology(t protocol.DisplayTopology) error {
	if err := t.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return s.writeFrame(protocol.FrameDisplayTopology, payload)
}

// Topology returns the most recent display layout reported by the receiver.
func (s *Session) Topology() protocol.DisplayTopology {
	s.topoMu.Lock()
	defer s.topoMu.Unlock()
	return s.topology.Clone()
}

// SetTopologyHandler installs the callback invoked when the receiver reports
// or updates its display layout. The handler runs on the session read loop and
// must return promptly; pass nil to remove it.
func (s *Session) SetTopologyHandler(fn func(protocol.DisplayTopology)) {
	s.topoMu.Lock()
	s.topoHandler = fn
	s.topoMu.Unlock()
}

// Paused reports whether the receiver last reported its local input as paused.
func (s *Session) Paused() bool {
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()
	return s.paused
}

// SetPauseHandler installs the callback invoked whenever the receiver reports
// a pause state change (including the initial state right after SessionAccept).
// The handler runs on the session read loop and must return promptly; pass nil
// to remove it.
func (s *Session) SetPauseHandler(fn func(paused bool)) {
	s.pauseMu.Lock()
	s.pauseHandler = fn
	s.pauseMu.Unlock()
}

// heartbeatReadTimeout returns how long the sender waits for any frame from
// the receiver before declaring the session dead. The receiver answers every
// Ping, so the window is three heartbeat intervals with an 8-second floor for
// the default 2-second interval and slower links.
func heartbeatReadTimeout(heartbeatMS int) time.Duration {
	timeout := 8 * time.Second
	if heartbeatMS > 0 {
		if hb := 3 * time.Duration(heartbeatMS) * time.Millisecond; hb > timeout {
			timeout = hb
		}
	}
	return timeout
}

func (s *Session) readLoop() {
	timeout := heartbeatReadTimeout(s.accept.HeartbeatMS)
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(timeout))
		typ, payload, err := protocol.ReadFrame(s.conn)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				err = fmt.Errorf("heartbeat timeout: no frames from receiver for %s", timeout)
			}
			s.finish(err)
			return
		}
		if typ == protocol.FramePong {
			var pong protocol.Pong
			if json.Unmarshal(payload, &pong) != nil {
				continue
			}
			s.pingMu.Lock()
			sent, ok := s.pings[pong.ID]
			if ok {
				delete(s.pings, pong.ID)
				// Remove very old entries so the map stays bounded if pongs are lost.
				for id := range s.pings {
					if pong.ID > id+64 {
						delete(s.pings, id)
					}
				}
			}
			s.pingMu.Unlock()
			if ok {
				s.latency.Store(int64(time.Since(sent)))
			}
		}
		if typ == protocol.FrameClipboard {
			msg, err := protocol.DecodeClipboard(payload)
			if err != nil {
				s.log.Warnf("session %s invalid clipboard frame: %v", s.accept.SessionID, err)
				continue
			}
			s.clipMu.Lock()
			handler := s.clipHandler
			s.clipMu.Unlock()
			if handler != nil {
				handler(msg.Text)
			}
		}
		if typ == protocol.FrameDisplayTopology {
			var topo protocol.DisplayTopology
			if err := json.Unmarshal(payload, &topo); err != nil || topo.Validate() != nil {
				s.log.Warnf("session %s invalid display topology frame", s.accept.SessionID)
				continue
			}
			s.topoMu.Lock()
			s.topology = topo.Clone()
			handler := s.topoHandler
			s.topoMu.Unlock()
			if handler != nil {
				handler(topo.Clone())
			}
		}
		if typ == protocol.FramePauseState {
			var msg protocol.PauseState
			if err := json.Unmarshal(payload, &msg); err != nil {
				s.log.Warnf("session %s invalid pause state frame: %v", s.accept.SessionID, err)
				continue
			}
			s.pauseMu.Lock()
			s.paused = msg.Paused
			handler := s.pauseHandler
			s.pauseMu.Unlock()
			if handler != nil {
				handler(msg.Paused)
			}
		}
	}
}

func (s *Session) pingLoop() {
	interval := time.Duration(s.accept.HeartbeatMS) * time.Millisecond
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			id := s.pingSeq.Add(1)
			now := time.Now()
			s.pingMu.Lock()
			s.pings[id] = now
			s.pingMu.Unlock()
			payload, _ := json.Marshal(protocol.Ping{ID: id, TS: now.UnixMicro()})
			if err := s.writeFrame(protocol.FramePing, payload); err != nil {
				return
			}
		}
	}
}
