// Package receiver implements the Windows-side network service: TLS listener,
// pairing state machine, trusted allow-list enforcement, single active input
// session and ordered delivery to an Injector.
package receiver

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/secure"
	"laninput/internal/trust"
)

// Injector is implemented by the Windows input injector and by test doubles.
type Injector interface {
	SetActive(active bool) error
	Inject(ev protocol.InputEvent) error
	ReleaseAll() error
}

// Config configures a Server. Zero values pick sensible defaults.
type Config struct {
	Host               string        // listen host, default "0.0.0.0"
	Port               int           // default protocol.DefaultPort
	AllowPairing       bool          // accept new pairing requests
	Paused             bool          // start with input injection paused
	PairTimeout        time.Duration // default 120s
	HeartbeatMS        int           // session heartbeat interval sent to sender, default 2000ms
	HeartbeatTimeout   time.Duration // default 12s
	MaxPendingPairings int           // default 8
}

// PairingRequest is a pending pairing shown to the local user/administrator.
type PairingRequest struct {
	ID              string    `json:"id"`
	Code            string    `json:"code"`
	PeerName        string    `json:"peerName"`
	PeerDeviceID    string    `json:"peerDeviceId"`
	PeerFingerprint string    `json:"peerFingerprint"`
	PeerAddr        string    `json:"peerAddr"`
	CreatedAt       time.Time `json:"createdAt"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

// SessionInfo describes the current trusted input session.
type SessionInfo struct {
	SessionID       string    `json:"sessionId"`
	PeerName        string    `json:"peerName"`
	PeerDeviceID    string    `json:"peerDeviceId"`
	PeerFingerprint string    `json:"peerFingerprint"`
	Addr            string    `json:"addr"`
	ConnectedAt     time.Time `json:"connectedAt"`
	ControlActive   bool      `json:"controlActive"`
	EventsInjected  uint64    `json:"eventsInjected"`
	LastSeq         uint64    `json:"lastSeq"`
	SequenceGaps    uint64    `json:"sequenceGaps"`
}

// Status is a snapshot for the UI and the service control channel.
type Status struct {
	Running         bool             `json:"running"`
	ListenAddr      string           `json:"listenAddr"`
	AllowPairing    bool             `json:"allowPairing"`
	AcceptInput     bool             `json:"acceptInput"`
	Pending         []PairingRequest `json:"pending"`
	Session         *SessionInfo     `json:"session,omitempty"`
	EventsInjected  uint64           `json:"eventsInjected"`
	LastError       string           `json:"lastError,omitempty"`
	TrustedPeers    int              `json:"trustedPeers"`
	ActivePairingID string           `json:"activePairingId,omitempty"`
}

type pendingPairing struct {
	req        PairingRequest
	decision   chan bool
	decisionAt bool // set under Server.mu once a local decision was queued
}

type activeSession struct {
	info             SessionInfo
	conn             *tls.Conn
	controlRequested atomic.Bool
	lastSeq          uint64
	gaps             uint64
	injected         uint64
	lastInjectLog    time.Time
}

// Server is the receiver core. It is safe for concurrent use.
type Server struct {
	id     *identity.Identity
	trust  *trust.Store
	inj    Injector
	cfg    Config
	log    *logging.Logger
	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex
	listener     net.Listener
	running      bool
	listenAddr   string
	lastError    string
	allowPairing bool
	acceptInput  bool
	pending      map[string]*pendingPairing
	active       *activeSession
	eventsTotal  uint64
	wg           sync.WaitGroup
}

// New creates a Server. Call Start to listen.
func New(id *identity.Identity, tr *trust.Store, inj Injector, cfg Config, log *logging.Logger) *Server {
	if cfg.Host == "" {
		cfg.Host = "0.0.0.0"
	}
	if cfg.Port == 0 {
		cfg.Port = protocol.DefaultPort
	} else if cfg.Port < 0 {
		cfg.Port = 0 // ephemeral port (tests)
	}
	if cfg.PairTimeout <= 0 {
		cfg.PairTimeout = 120 * time.Second
	}
	if cfg.HeartbeatMS <= 0 {
		cfg.HeartbeatMS = 2000
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = 12 * time.Second
	}
	if cfg.MaxPendingPairings <= 0 {
		cfg.MaxPendingPairings = 8
	}
	if log == nil {
		log = logging.NewMemory(nil)
	}
	if inj == nil {
		inj = nopInjector{}
	}
	return &Server{
		id:           id,
		trust:        tr,
		inj:          inj,
		cfg:          cfg,
		log:          log,
		allowPairing: cfg.AllowPairing,
		acceptInput:  !cfg.Paused,
		pending:      map[string]*pendingPairing{},
	}
}

type nopInjector struct{}

func (nopInjector) SetActive(bool) error             { return nil }
func (nopInjector) Inject(protocol.InputEvent) error { return nil }
func (nopInjector) ReleaseAll() error                { return nil }

// Start binds the TCP listener and begins accepting connections.
func (s *Server) Start(parent context.Context) error {
	cert, err := s.id.TLSCertificate()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)))
	if err != nil {
		s.setLastError(err)
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	s.ctx = ctx
	s.cancel = cancel
	s.listener = ln
	s.running = true
	s.listenAddr = ln.Addr().String()
	s.lastError = ""
	s.mu.Unlock()
	s.log.Infof("receiver listening on %s (device %s)", ln.Addr().String(), s.id.DeviceID)
	s.wg.Add(1)
	go s.acceptLoop(ln, secure.ServerTLSConfig(cert))
	return nil
}

// Addr returns the bound address after Start, or "".
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listenAddr
}

// Close stops the listener, rejects pending pairings and tears down any active
// session. Safe to call multiple times.
func (s *Server) Close() error {
	s.mu.Lock()
	cancel := s.cancel
	ln := s.listener
	active := s.active
	s.running = false
	s.listener = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if active != nil {
		_ = active.conn.Close()
	}
	// Unblock pairing handlers waiting on local decisions.
	s.mu.Lock()
	for _, p := range s.pending {
		select {
		case p.decision <- false:
		default:
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
	_ = s.inj.ReleaseAll()
	s.log.Infof("receiver stopped")
	return nil
}

func (s *Server) setLastError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	s.lastError = err.Error()
	s.mu.Unlock()
}

func (s *Server) acceptLoop(ln net.Listener, tlsCfg *tls.Config) {
	defer s.wg.Done()
	var delay time.Duration
	for {
		raw, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			running := s.running
			ctx := s.ctx
			s.mu.Unlock()
			if !running || (ctx != nil && ctx.Err() != nil) {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				delay = min(max(delay*2, 5*time.Millisecond), time.Second)
				time.Sleep(delay)
				continue
			}
			s.log.Errorf("accept failed: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		delay = 0
		if tc, ok := raw.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(10 * time.Second)
		}
		s.wg.Add(1)
		go s.handleConn(tls.Server(raw, tlsCfg))
	}
}

func setConnDeadline(conn net.Conn, d time.Duration) {
	if d > 0 {
		_ = conn.SetDeadline(time.Now().Add(d))
	} else {
		_ = conn.SetDeadline(time.Time{})
	}
}

func writeJSON(conn net.Conn, typ protocol.FrameType, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return protocol.WriteFrame(conn, typ, payload)
}

func (s *Server) handleConn(conn *tls.Conn) {
	defer s.wg.Done()
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := conn.HandshakeContext(ctx)
	cancel()
	if err != nil {
		s.log.Warnf("TLS handshake with %s failed: %v", conn.RemoteAddr(), err)
		return
	}
	cs := conn.ConnectionState()
	peerFP, err := secure.PeerFingerprint(cs)
	if err != nil {
		s.log.Warnf("peer %s certificate rejected: %v", conn.RemoteAddr(), err)
		return
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	switch typ {
	case protocol.FramePairRequest:
		s.handlePair(conn, cs, peerFP, payload)
	case protocol.FrameClientHello:
		s.handleSession(conn, peerFP, payload)
	default:
		s.log.Warnf("unexpected first frame 0x%02x from %s", byte(typ), conn.RemoteAddr())
	}
}

func peerHost(addr net.Addr) string {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}

type pairReadResult struct {
	confirm protocol.PairConfirm
	err     error
}

func (s *Server) handlePair(conn *tls.Conn, cs tls.ConnectionState, peerFP string, payload []byte) {
	var req protocol.PairRequest
	if err := json.Unmarshal(payload, &req); err != nil || req.Protocol != protocol.ProtocolVersion || req.Nonce == "" {
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "invalid pair request"})
		return
	}
	peerFPFromMsg, err := identity.NormalizeFingerprint(req.Device.Fingerprint)
	if err != nil || subtle.ConstantTimeCompare([]byte(peerFPFromMsg), []byte(peerFP)) != 1 {
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "fingerprint does not match certificate"})
		return
	}
	peerName := sanitizeName(req.Device.Name)
	peerDeviceID := peerFP[:16]

	s.mu.Lock()
	allow := s.allowPairing
	tooMany := len(s.pending) >= s.cfg.MaxPendingPairings
	ctx := s.ctx
	s.mu.Unlock()
	if !allow {
		s.log.Warnf("pairing request from %s (%s) rejected: pairing disabled", peerName, peerHost(conn.RemoteAddr()))
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "pairing disabled on receiver"})
		return
	}
	if tooMany {
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "too many pending pairing requests"})
		return
	}

	exporter, err := secure.ExportPairingMaterial(cs)
	if err != nil {
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "channel binding unavailable"})
		return
	}
	requestID, err1 := secure.RandomHex(8)
	serverNonce, err2 := secure.RandomToken(24)
	if err1 != nil || err2 != nil {
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "internal error"})
		return
	}
	code := secure.PairingSAS(exporter, peerFP, s.id.Fingerprint(), req.Nonce, serverNonce, requestID)
	now := time.Now()
	expires := now.Add(s.cfg.PairTimeout)
	pp := &pendingPairing{
		req: PairingRequest{
			ID:              requestID,
			Code:            code,
			PeerName:        peerName,
			PeerDeviceID:    peerDeviceID,
			PeerFingerprint: peerFP,
			PeerAddr:        peerHost(conn.RemoteAddr()),
			CreatedAt:       now,
			ExpiresAt:       expires,
		},
		decision: make(chan bool, 1),
	}
	s.mu.Lock()
	if !s.allowPairing {
		s.mu.Unlock()
		_ = writeJSON(conn, protocol.FramePairResult, protocol.PairResult{OK: false, Reason: "pairing disabled on receiver"})
		return
	}
	s.pending[requestID] = pp
	s.mu.Unlock()
	defer s.removePending(requestID)

	s.log.Infof("pairing request %s from %q (%s, %s): code %s; waiting for local approval", requestID, peerName, peerHost(conn.RemoteAddr()), shortFP(peerFP), code)
	challenge := protocol.PairChallenge{
		RequestID:    requestID,
		Device:       s.id.DeviceInfo(protocol.RoleReceiver),
		Nonce:        serverNonce,
		ExpiresInSec: int(s.cfg.PairTimeout.Seconds()),
	}
	if err := writeJSON(conn, protocol.FramePairChallenge, challenge); err != nil {
		return
	}

	// Read the sender's decision concurrently so a local rejection resolves promptly.
	readCh := make(chan pairReadResult, 1)
	go func() {
		_ = conn.SetReadDeadline(expires.Add(5 * time.Second))
		var res pairReadResult
		typ, p, err := protocol.ReadFrame(conn)
		if err != nil {
			res.err = err
		} else if typ != protocol.FramePairConfirm {
			res.err = fmt.Errorf("expected PairConfirm, got frame 0x%02x", byte(typ))
		} else if err := json.Unmarshal(p, &res.confirm); err != nil {
			res.err = err
		} else if res.confirm.RequestID != requestID {
			res.err = errors.New("pairing request ID mismatch")
		}
		readCh <- res
	}()

	timer := time.NewTimer(time.Until(expires))
	defer timer.Stop()
	var (
		senderDecision *bool
		localDecision  *bool
	)
	resultReason := ""
	ok := false
	for senderDecision == nil || localDecision == nil {
		select {
		case d := <-pp.decision:
			localDecision = &d
			if !d {
				resultReason = "rejected on receiver"
			}
		case res := <-readCh:
			if res.err != nil {
				resultReason = "pairing cancelled by sender"
				// Stop waiting for local decision.
				localDecision = new(bool)
				senderDecision = new(bool)
				break
			}
			d := res.confirm.Approved
			senderDecision = &d
			if !d {
				resultReason = "rejected by sender"
			}
		case <-timer.C:
			resultReason = "pairing timed out"
			localDecision = new(bool)
			senderDecision = new(bool)
		case <-ctx.Done():
			resultReason = "receiver shutting down"
			localDecision = new(bool)
			senderDecision = new(bool)
		}
		if resultReason != "" {
			break
		}
	}
	if senderDecision != nil && localDecision != nil && *senderDecision && *localDecision {
		peer := trust.Peer{
			Fingerprint: peerFP,
			DeviceID:    peerDeviceID,
			Name:        peerName,
			Role:        protocol.RoleSender,
			PairedAt:    time.Now().UTC(),
			LastSeen:    time.Now().UTC(),
		}
		if err := s.trust.Add(peer); err != nil {
			resultReason = "failed to save trusted peer"
			s.log.Errorf("pairing %s: save trust: %v", requestID, err)
		} else {
			ok = true
		}
	}
	res := protocol.PairResult{OK: ok, Reason: resultReason}
	if ok {
		s.log.Infof("pairing %s approved: %q (%s) is now trusted", requestID, peerName, shortFP(peerFP))
	} else {
		s.log.Warnf("pairing %s rejected: %s", requestID, resultReason)
	}
	_ = writeJSON(conn, protocol.FramePairResult, res)
}

func (s *Server) removePending(id string) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}

func shortFP(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}

func sanitizeName(name string) string {
	// Keep device names short and printable for logs and UI. Device names are
	// untrusted display strings and are never used for authorization.
	r := []rune(name)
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

func (s *Server) handleSession(conn *tls.Conn, peerFP string, payload []byte) {
	var hello protocol.ClientHello
	if err := json.Unmarshal(payload, &hello); err != nil || hello.Protocol != protocol.ProtocolVersion || hello.Nonce == "" {
		_ = writeJSON(conn, protocol.FrameSessionReject, protocol.SessionReject{Reason: "invalid hello"})
		return
	}
	msgFP, err := identity.NormalizeFingerprint(hello.Device.Fingerprint)
	if err != nil || subtle.ConstantTimeCompare([]byte(msgFP), []byte(peerFP)) != 1 {
		_ = writeJSON(conn, protocol.FrameSessionReject, protocol.SessionReject{Reason: "fingerprint does not match certificate"})
		return
	}
	if !s.trust.IsTrusted(peerFP) {
		s.log.Warnf("untrusted client %s (%s) rejected", hello.Device.Name, shortFP(peerFP))
		_ = writeJSON(conn, protocol.FrameSessionReject, protocol.SessionReject{Reason: "untrusted device"})
		return
	}
	sessionID, err := secure.RandomHex(8)
	if err != nil {
		_ = writeJSON(conn, protocol.FrameSessionReject, protocol.SessionReject{Reason: "internal error"})
		return
	}
	serverNonce, err := secure.RandomToken(12)
	if err != nil {
		_ = writeJSON(conn, protocol.FrameSessionReject, protocol.SessionReject{Reason: "internal error"})
		return
	}
	now := time.Now()
	ses := &activeSession{
		info: SessionInfo{
			SessionID:       sessionID,
			PeerName:        sanitizeName(hello.Device.Name),
			PeerDeviceID:    peerFP[:16],
			PeerFingerprint: peerFP,
			Addr:            conn.RemoteAddr().String(),
			ConnectedAt:     now,
		},
		conn: conn,
	}
	s.mu.Lock()
	if s.active != nil {
		s.mu.Unlock()
		_ = writeJSON(conn, protocol.FrameSessionReject, protocol.SessionReject{Reason: "busy: another control session is active"})
		return
	}
	s.active = ses
	s.mu.Unlock()
	s.log.Infof("session %s started for %q (%s) from %s", sessionID, ses.info.PeerName, shortFP(peerFP), ses.info.Addr)

	// Update endpoint-independent peer metadata; failures are not fatal.
	if err := s.trust.Touch(peerFP, ses.info.PeerName, "", now); err != nil {
		s.log.Warnf("trust touch failed: %v", err)
	}

	defer func() {
		s.mu.Lock()
		if s.active == ses {
			s.active = nil
		}
		s.mu.Unlock()
		ses.controlRequested.Store(false)
		if err := s.inj.ReleaseAll(); err != nil {
			s.log.Warnf("release all after session %s: %v", sessionID, err)
		}
		_ = conn.Close()
		s.log.Infof("session %s ended (%d events injected)", sessionID, ses.injected)
	}()

	accept := protocol.SessionAccept{
		SessionID:   sessionID,
		ServerNonce: serverNonce,
		Device:      s.id.DeviceInfo(protocol.RoleReceiver),
		HeartbeatMS: s.cfg.HeartbeatMS,
	}
	if err := writeJSON(conn, protocol.FrameSessionAccept, accept); err != nil {
		return
	}

	for {
		_ = conn.SetReadDeadline(time.Now().Add(s.cfg.HeartbeatTimeout))
		typ, p, err := protocol.ReadFrame(conn)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				s.log.Infof("session %s read: %v", sessionID, err)
			}
			return
		}
		switch typ {
		case protocol.FrameInput:
			ev, err := protocol.DecodeInputEvent(p)
			if err != nil {
				s.log.Warnf("session %s invalid input frame: %v", sessionID, err)
				continue
			}
			s.handleInput(ses, ev)
		case protocol.FrameControl:
			var c protocol.Control
			if err := json.Unmarshal(p, &c); err != nil {
				continue
			}
			s.setControl(ses, c.Active)
		case protocol.FramePing:
			var ping protocol.Ping
			if err := json.Unmarshal(p, &ping); err != nil {
				continue
			}
			_ = writeJSON(conn, protocol.FramePong, protocol.Pong{ID: ping.ID, TS: ping.TS})
		default:
			// Unknown frames are ignored for forward compatibility.
		}
	}
}

func (s *Server) setControl(ses *activeSession, active bool) {
	s.mu.Lock()
	accept := s.acceptInput
	isActive := s.active == ses
	s.mu.Unlock()
	want := active && accept && isActive
	if active && !accept {
		s.log.Warnf("session %s requested control while input is paused; ignoring", ses.info.SessionID)
	}
	ses.controlRequested.Store(want)
	if err := s.inj.SetActive(want); err != nil {
		s.log.Warnf("injector set active %v: %v", want, err)
	}
	s.mu.Lock()
	if s.active == ses {
		ses.info.ControlActive = want
	}
	s.mu.Unlock()
}

func (s *Server) handleInput(ses *activeSession, ev protocol.InputEvent) {
	if ev.Seq != 0 {
		if ses.lastSeq != 0 && ev.Seq <= ses.lastSeq {
			s.log.Warnf("session %s dropped non-monotonic seq %d (last %d)", ses.info.SessionID, ev.Seq, ses.lastSeq)
			return
		}
		if ses.lastSeq != 0 && ev.Seq > ses.lastSeq+1 {
			ses.gaps += ev.Seq - ses.lastSeq - 1
		}
		ses.lastSeq = ev.Seq
	}
	s.mu.Lock()
	accept := s.acceptInput
	s.mu.Unlock()
	if !accept || ses.controlRequested.Load() == false {
		return
	}
	if err := s.inj.Inject(ev); err != nil {
		if time.Since(ses.lastInjectLog) > 3*time.Second {
			ses.lastInjectLog = time.Now()
			s.log.Warnf("session %s inject failed: %v", ses.info.SessionID, err)
		}
		return
	}
	ses.injected++
	s.mu.Lock()
	ses.info.EventsInjected = ses.injected
	ses.info.LastSeq = ses.lastSeq
	ses.info.SequenceGaps = ses.gaps
	s.eventsTotal++
	s.mu.Unlock()
}

// SetAllowPairing enables or disables accepting new pairing requests.
func (s *Server) SetAllowPairing(allow bool) {
	s.mu.Lock()
	s.allowPairing = allow
	s.mu.Unlock()
	s.log.Infof("pairing acceptance set to %v", allow)
}

// SetAcceptInput controls the local input pause switch. Pausing immediately
// releases all held keys/buttons and clears the active session's control state;
// the sender must activate control again after resuming.
func (s *Server) SetAcceptInput(accept bool) {
	s.mu.Lock()
	prev := s.acceptInput
	s.acceptInput = accept
	active := s.active
	s.mu.Unlock()
	if prev != accept {
		s.log.Infof("input acceptance set to %v", accept)
	}
	if active != nil {
		active.controlRequested.Store(false)
		s.mu.Lock()
		active.info.ControlActive = false
		s.mu.Unlock()
	}
	if err := s.inj.SetActive(false); err != nil {
		s.log.Warnf("injector deactivate: %v", err)
	}
	if err := s.inj.ReleaseAll(); err != nil {
		s.log.Warnf("injector release: %v", err)
	}
}

// ApprovePairing resolves a pending pairing request on the receiver side.
func (s *Server) ApprovePairing(id string, approve bool) error {
	s.mu.Lock()
	pp, ok := s.pending[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("receiver: no pending pairing %q", id)
	}
	if pp.decisionAt {
		s.mu.Unlock()
		return fmt.Errorf("receiver: pairing %q already resolved", id)
	}
	pp.decisionAt = true
	s.mu.Unlock()
	pp.decision <- approve
	s.log.Infof("local decision for pairing %s: %v", id, approve)
	return nil
}

// Status returns a snapshot for UI and CLI.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{
		Running:        s.running,
		ListenAddr:     s.listenAddr,
		AllowPairing:   s.allowPairing,
		AcceptInput:    s.acceptInput,
		EventsInjected: s.eventsTotal,
		LastError:      s.lastError,
	}
	if s.trust != nil {
		st.TrustedPeers = len(s.trust.List())
	}
	st.Pending = make([]PairingRequest, 0, len(s.pending))
	for _, p := range s.pending {
		st.Pending = append(st.Pending, p.req)
	}
	sort.Slice(st.Pending, func(i, j int) bool { return st.Pending[i].CreatedAt.Before(st.Pending[j].CreatedAt) })
	if s.active != nil {
		info := s.active.info
		info.ControlActive = s.active.controlRequested.Load() && s.acceptInput
		info.EventsInjected = s.active.injected
		info.LastSeq = s.active.lastSeq
		info.SequenceGaps = s.active.gaps
		st.Session = &info
	}
	return st
}
