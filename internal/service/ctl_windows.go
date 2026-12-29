//go:build windows

package service

import (
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/Microsoft/go-winio"

	"laninput/internal/protocol"
)

// SendControl sends one admin request over the control pipe and waits for the
// reply. The pipe ACL restricts access to SYSTEM and Administrators, so the
// caller must be running elevated.
func SendControl(req ControlRequest, timeout time.Duration) (ControlResponse, error) {
	var resp ControlResponse
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	conn, err := winio.DialPipe(ControlPipeName, &timeout)
	if err != nil {
		return resp, fmt.Errorf("connect control pipe (run as Administrator; is the LanInput service running?): %w", err)
	}
	if err := exchangePipeFrame(conn, req, &resp, timeout); err != nil {
		return resp, err
	}
	return resp, nil
}

// exchangePipeFrame writes one FrameControl JSON request on conn, reads the
// FrameControl JSON reply into resp and closes conn.
func exchangePipeFrame(conn net.Conn, req, resp any, timeout time.Duration) error {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if err := protocol.WriteFrame(conn, protocol.FrameControl, payload); err != nil {
		return fmt.Errorf("write pipe request: %w", err)
	}
	typ, reply, err := protocol.ReadFrame(conn)
	if err != nil {
		return fmt.Errorf("read pipe reply: %w", err)
	}
	if typ != protocol.FrameControl {
		return fmt.Errorf("unexpected pipe reply frame 0x%02x", byte(typ))
	}
	if err := json.Unmarshal(reply, resp); err != nil {
		return fmt.Errorf("decode pipe reply: %w", err)
	}
	return nil
}
