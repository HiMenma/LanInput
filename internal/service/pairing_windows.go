//go:build windows

package service

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"laninput/internal/logging"
)

// pairingChannel owns the ACL-protected local pairing pipe. Its DACL names
// only LocalSystem and the user of the active console session, and the
// listener is recreated whenever that user changes so the previous user loses
// access. go-winio creates the pipe with FILE_PIPE_REJECT_REMOTE_CLIENTS, so
// remote (SMB) clients are rejected by the kernel.
type pairingChannel struct {
	backend PairingBackend
	log     *logging.Logger

	mu      sync.Mutex
	ln      net.Listener
	sid     string
	conns   map[net.Conn]struct{}
	lastErr string
}

func newPairingChannel(backend PairingBackend, log *logging.Logger) *pairingChannel {
	return &pairingChannel{backend: backend, log: log}
}

// Reconcile aligns the pairing pipe with the active console session user. It
// is called from the supervisor tick and is safe to call repeatedly.
func (p *pairingChannel) Reconcile() {
	active := windows.WTSGetActiveConsoleSessionId()
	if active == sessionNone || active == 0 {
		p.stop("no active console session")
		return
	}
	sid, err := sessionUserSID(active)
	if err != nil {
		p.setErr(fmt.Sprintf("pairing pipe: resolve console user (session %d): %v", active, err))
		p.stop("")
		return
	}

	p.mu.Lock()
	if p.ln != nil && p.sid == sid {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.stop("console user changed")

	sddl, err := PairingPipeSDDL(sid)
	if err != nil {
		p.setErr(fmt.Sprintf("pairing pipe: %v", err))
		return
	}
	ln, err := winio.ListenPipe(PairingPipeName, &winio.PipeConfig{SecurityDescriptor: sddl})
	if err != nil {
		p.setErr(fmt.Sprintf("pairing pipe: listen for user %s: %v", sid, err))
		return
	}
	p.mu.Lock()
	p.ln = ln
	p.sid = sid
	p.conns = make(map[net.Conn]struct{})
	p.lastErr = ""
	p.mu.Unlock()
	if p.log != nil {
		p.log.Infof("pairing pipe listening for console user sid=%s", sid)
	}
	go p.acceptLoop(ln)
}

// Close stops the pairing pipe and drops any in-flight requests.
func (p *pairingChannel) Close() {
	p.stop("service stopping")
}

func (p *pairingChannel) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		if p.ln != ln {
			p.mu.Unlock()
			_ = conn.Close()
			continue
		}
		p.conns[conn] = struct{}{}
		p.mu.Unlock()
		go func() {
			defer func() {
				p.mu.Lock()
				if p.conns != nil {
					delete(p.conns, conn)
				}
				p.mu.Unlock()
			}()
			HandlePairingControlConn(conn, p.backend, p.log)
		}()
	}
}

func (p *pairingChannel) stop(reason string) {
	p.mu.Lock()
	ln := p.ln
	sid := p.sid
	conns := p.conns
	p.ln = nil
	p.sid = ""
	p.conns = nil
	p.mu.Unlock()
	if ln == nil {
		return
	}
	_ = ln.Close()
	for c := range conns {
		_ = c.Close()
	}
	if p.log != nil {
		if reason != "" {
			p.log.Infof("pairing pipe stopped (%s): user sid=%s", reason, sid)
		} else {
			p.log.Infof("pairing pipe stopped: user sid=%s", sid)
		}
	}
}

func (p *pairingChannel) setErr(msg string) {
	p.mu.Lock()
	changed := p.lastErr != msg
	p.lastErr = msg
	p.mu.Unlock()
	if changed && p.log != nil {
		p.log.Warnf("%s", msg)
	}
}

// sessionUserSID returns the string SID of the user logged on to sessionID.
// The service runs as LocalSystem and enables SeTcbPrivilege in
// enableServicePrivileges, so WTSQueryUserToken succeeds.
func sessionUserSID(sessionID uint32) (string, error) {
	var tok windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &tok); err != nil {
		return "", fmt.Errorf("WTSQueryUserToken: %w", err)
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("token user: %w", err)
	}
	if u.User.Sid == nil {
		return "", errors.New("token has no user SID")
	}
	sid := u.User.Sid.String()
	if sid == "" {
		return "", errors.New("format user SID")
	}
	return sid, nil
}

// SendPairingControl sends one pairing request over the local pairing pipe and
// waits for the reply. The pipe ACL names only the active console user (and
// SYSTEM), so callers do not need Administrator privileges. Only the pairing
// operations (pairings, approve, reject) are accepted on this pipe.
func SendPairingControl(req PairingControlRequest, timeout time.Duration) (PairingControlResponse, error) {
	var resp PairingControlResponse
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	conn, err := winio.DialPipe(PairingPipeName, &timeout)
	if err != nil {
		return resp, fmt.Errorf("connect pairing pipe (run as the logged-in console user; is the LanInput service running?): %w", err)
	}
	if err := exchangePipeFrame(conn, req, &resp, timeout); err != nil {
		return resp, err
	}
	return resp, nil
}
