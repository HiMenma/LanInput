//go:build windows

package service

import (
	"encoding/json"
	"fmt"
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
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	payload, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	if err := protocol.WriteFrame(conn, protocol.FrameControl, payload); err != nil {
		return resp, fmt.Errorf("write control request: %w", err)
	}
	typ, reply, err := protocol.ReadFrame(conn)
	if err != nil {
		return resp, fmt.Errorf("read control reply: %w", err)
	}
	if typ != protocol.FrameControl {
		return resp, fmt.Errorf("unexpected control reply frame 0x%02x", byte(typ))
	}
	if err := json.Unmarshal(reply, &resp); err != nil {
		return resp, fmt.Errorf("decode control reply: %w", err)
	}
	return resp, nil
}
