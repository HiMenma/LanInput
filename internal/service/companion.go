package service

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
)

// CompanionControlRequest is one request sent over the local per-user
// companion pipe used by the Windows tray companion. The companion pipe
// accepts the same operations as the admin control pipe: status, pairings,
// approve, reject, pause, resume and allow-pairing.
type CompanionControlRequest struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

// CompanionControlResponse is the reply to a CompanionControlRequest. Status
// is a full receiver snapshot (including pending pairing requests) whenever
// the operation succeeded.
type CompanionControlResponse struct {
	OK      bool             `json:"ok"`
	Error   string           `json:"error,omitempty"`
	Message string           `json:"message,omitempty"`
	Status  *receiver.Status `json:"status,omitempty"`
}

// CompanionBackend is the subset of receiver.Server exposed on the local
// companion pipe. receiver.Server implements all of it.
type CompanionBackend interface {
	Status() receiver.Status
	PendingPairings() []receiver.PairingRequest
	ApprovePairing(id string, approve bool) error
	SetAcceptInput(accept bool)
	SetAllowPairing(allow bool)
}

// HandleCompanionControl interprets a companion-channel request against the
// backend. It reuses HandleControl semantics so the tray companion sees the
// same status, pairing approval and pause/resume/allow-pairing behaviour as
// the admin ctl commands. The operation set is explicitly whitelisted so new
// admin-only control operations are not exposed here by accident.
func HandleCompanionControl(b CompanionBackend, req CompanionControlRequest) CompanionControlResponse {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "status", "pairings", "approve", "reject", "pause", "resume", "allow-pairing":
	default:
		return CompanionControlResponse{OK: false, Error: fmt.Sprintf("unknown companion control op %q", req.Op)}
	}
	ctrlResp := HandleControl(b, ControlRequest{Op: op, ID: req.ID, Enabled: req.Enabled})
	return CompanionControlResponse{
		OK:      ctrlResp.OK,
		Error:   ctrlResp.Error,
		Message: ctrlResp.Message,
		Status:  ctrlResp.Status,
	}
}

// HandleCompanionControlConn serves a single request on one accepted
// companion pipe connection and closes it.
func HandleCompanionControlConn(conn net.Conn, backend CompanionBackend, log *logging.Logger) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		if log != nil {
			log.Warnf("companion pipe: read: %v", err)
		}
		return
	}
	if typ != protocol.FrameControl {
		if log != nil {
			log.Warnf("companion pipe: unexpected frame 0x%02x", byte(typ))
		}
		return
	}
	var req CompanionControlRequest
	var resp CompanionControlResponse
	if err := json.Unmarshal(payload, &req); err != nil {
		resp = CompanionControlResponse{Error: "invalid request: " + err.Error()}
	} else {
		resp = HandleCompanionControl(backend, req)
		if log != nil {
			if resp.OK {
				log.Infof("companion control: %s %s", req.Op, req.ID)
			} else {
				log.Warnf("companion control: %s %s failed: %s", req.Op, req.ID, resp.Error)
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
