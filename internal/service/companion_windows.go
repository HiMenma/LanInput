//go:build windows

package service

import (
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"laninput/internal/logging"
)

// companionChannel owns the ACL-protected local companion pipe used by the
// Windows tray companion (a normal-user GUI process). Its DACL names only
// LocalSystem and the user of the active console session, and the listener is
// recreated whenever that user changes so the previous user loses access.
// go-winio creates the pipe with FILE_PIPE_REJECT_REMOTE_CLIENTS, so remote
// (SMB) clients are rejected by the kernel.
type companionChannel struct {
	backend CompanionBackend
	log     *logging.Logger

	mu      sync.Mutex
	ln      net.Listener
	sid     string
	conns   map[net.Conn]struct{}
	lastErr string
}

func newCompanionChannel(backend CompanionBackend, log *logging.Logger) *companionChannel {
	return &companionChannel{backend: backend, log: log}
}

// Reconcile aligns the companion pipe with the active console session user.
// It is called from the supervisor tick and is safe to call repeatedly.
func (c *companionChannel) Reconcile() {
	active := windows.WTSGetActiveConsoleSessionId()
	if active == sessionNone || active == 0 {
		c.stop("no active console session")
		return
	}
	sid, err := sessionUserSID(active)
	if err != nil {
		c.setErr(fmt.Sprintf("companion pipe: resolve console user (session %d): %v", active, err))
		c.stop("")
		return
	}

	c.mu.Lock()
	if c.ln != nil && c.sid == sid {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	c.stop("console user changed")

	sddl, err := CompanionPipeSDDL(sid)
	if err != nil {
		c.setErr(fmt.Sprintf("companion pipe: %v", err))
		return
	}
	ln, err := winio.ListenPipe(CompanionPipeName, &winio.PipeConfig{SecurityDescriptor: sddl})
	if err != nil {
		c.setErr(fmt.Sprintf("companion pipe: listen for user %s: %v", sid, err))
		return
	}
	c.mu.Lock()
	c.ln = ln
	c.sid = sid
	c.conns = make(map[net.Conn]struct{})
	c.lastErr = ""
	c.mu.Unlock()
	if c.log != nil {
		c.log.Infof("companion pipe listening for console user sid=%s", sid)
	}
	go c.acceptLoop(ln)
}

// Close stops the companion pipe and drops any in-flight requests.
func (c *companionChannel) Close() {
	c.stop("service stopping")
}

func (c *companionChannel) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		c.mu.Lock()
		if c.ln != ln {
			c.mu.Unlock()
			_ = conn.Close()
			continue
		}
		c.conns[conn] = struct{}{}
		c.mu.Unlock()
		go func() {
			defer func() {
				c.mu.Lock()
				if c.conns != nil {
					delete(c.conns, conn)
				}
				c.mu.Unlock()
			}()
			HandleCompanionControlConn(conn, c.backend, c.log)
		}()
	}
}

func (c *companionChannel) stop(reason string) {
	c.mu.Lock()
	ln := c.ln
	sid := c.sid
	conns := c.conns
	c.ln = nil
	c.sid = ""
	c.conns = nil
	c.mu.Unlock()
	if ln == nil {
		return
	}
	_ = ln.Close()
	for conn := range conns {
		_ = conn.Close()
	}
	if c.log != nil {
		if reason != "" {
			c.log.Infof("companion pipe stopped (%s): user sid=%s", reason, sid)
		} else {
			c.log.Infof("companion pipe stopped: user sid=%s", sid)
		}
	}
}

func (c *companionChannel) setErr(msg string) {
	c.mu.Lock()
	changed := c.lastErr != msg
	c.lastErr = msg
	c.mu.Unlock()
	if changed && c.log != nil {
		c.log.Warnf("%s", msg)
	}
}

// SendCompanionControl sends one request over the local companion pipe and
// waits for the reply. The pipe ACL names only the active console user (and
// SYSTEM), so the tray companion does not need Administrator privileges.
func SendCompanionControl(req CompanionControlRequest, timeout time.Duration) (CompanionControlResponse, error) {
	var resp CompanionControlResponse
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	conn, err := winio.DialPipe(CompanionPipeName, &timeout)
	if err != nil {
		return resp, fmt.Errorf("connect companion pipe (is the LanInput service running for the logged-in console user?): %w", err)
	}
	if err := exchangePipeFrame(conn, req, &resp, timeout); err != nil {
		return resp, err
	}
	return resp, nil
}
