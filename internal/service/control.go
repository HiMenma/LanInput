package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
)

// ControlRequest is one admin command sent over the control pipe.
type ControlRequest struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

// ControlResponse is the reply to a ControlRequest.
type ControlResponse struct {
	OK      bool             `json:"ok"`
	Error   string           `json:"error,omitempty"`
	Message string           `json:"message,omitempty"`
	Status  *receiver.Status `json:"status,omitempty"`
}

// ControlBackend is the subset of receiver.Server the admin pipe exposes.
type ControlBackend interface {
	Status() receiver.Status
	ApprovePairing(id string, approve bool) error
	SetAcceptInput(accept bool)
	SetAllowPairing(allow bool)
}

// HandleControl interprets a control request against the backend.
func HandleControl(b ControlBackend, req ControlRequest) ControlResponse {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	fail := func(err error) ControlResponse {
		return ControlResponse{OK: false, Error: err.Error()}
	}
	withStatus := func(msg string) ControlResponse {
		st := b.Status()
		return ControlResponse{OK: true, Message: msg, Status: &st}
	}
	switch op {
	case "status", "pairings":
		st := b.Status()
		return ControlResponse{OK: true, Status: &st}
	case "approve", "reject":
		if req.ID == "" {
			return fail(errors.New("pairing request id is required"))
		}
		approve := op == "approve"
		if err := b.ApprovePairing(req.ID, approve); err != nil {
			return fail(err)
		}
		if approve {
			return withStatus(fmt.Sprintf("pairing %s approved", req.ID))
		}
		return withStatus(fmt.Sprintf("pairing %s rejected", req.ID))
	case "pause":
		b.SetAcceptInput(false)
		return withStatus("input paused; all held keys were released")
	case "resume":
		b.SetAcceptInput(true)
		return withStatus("input resumed; the sender must activate control again")
	case "allow-pairing":
		b.SetAllowPairing(req.Enabled)
		return withStatus(fmt.Sprintf("pairing acceptance set to %v", req.Enabled))
	default:
		return fail(fmt.Errorf("unknown control op %q", req.Op))
	}
}

// HandleControlConn serves a single request on one accepted control pipe
// connection and closes it.
func HandleControlConn(conn net.Conn, backend ControlBackend, log *logging.Logger) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		if log != nil {
			log.Warnf("control pipe: read: %v", err)
		}
		return
	}
	if typ != protocol.FrameControl {
		if log != nil {
			log.Warnf("control pipe: unexpected frame 0x%02x", byte(typ))
		}
		return
	}
	var req ControlRequest
	var resp ControlResponse
	if err := json.Unmarshal(payload, &req); err != nil {
		resp = ControlResponse{Error: "invalid request: " + err.Error()}
	} else {
		resp = HandleControl(backend, req)
		if log != nil {
			if resp.OK {
				log.Infof("control: %s %s", req.Op, req.ID)
			} else {
				log.Warnf("control: %s %s failed: %s", req.Op, req.ID, resp.Error)
			}
		}
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = protocol.WriteFrame(conn, protocol.FrameControl, out)
}
