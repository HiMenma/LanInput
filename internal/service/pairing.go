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

// PairingControlRequest is one request sent over the local pairing pipe.
// The pairing pipe only accepts the pairing operations: "pairings" (list
// pending requests with their 6-digit SAS codes), "approve" and "reject".
type PairingControlRequest struct {
	Op string `json:"op"`
	ID string `json:"id,omitempty"`
}

// PairingControlResponse is the reply to a PairingControlRequest. Pending is a
// snapshot of the pairing requests still awaiting a local decision.
type PairingControlResponse struct {
	OK      bool                      `json:"ok"`
	Error   string                    `json:"error,omitempty"`
	Message string                    `json:"message,omitempty"`
	Pending []receiver.PairingRequest `json:"pending,omitempty"`
}

// PairingBackend is the subset of receiver.Server exposed on the local pairing
// pipe. It deliberately has no method that pauses or resumes input injection
// or changes pairing acceptance; those remain admin-only on the control pipe.
type PairingBackend interface {
	PendingPairings() []receiver.PairingRequest
	ApprovePairing(id string, approve bool) error
}

// HandlePairingControl interprets a pairing-channel request against the
// backend. It only lists pending pairing requests and submits the local
// approve/reject decision; every admin control operation is refused.
func HandlePairingControl(b PairingBackend, req PairingControlRequest) PairingControlResponse {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	fail := func(err error) PairingControlResponse {
		return PairingControlResponse{OK: false, Error: err.Error()}
	}
	switch op {
	case "pairings":
		return PairingControlResponse{OK: true, Pending: b.PendingPairings()}
	case "approve", "reject":
		if req.ID == "" {
			return fail(errors.New("pairing request id is required"))
		}
		approve := op == "approve"
		if err := b.ApprovePairing(req.ID, approve); err != nil {
			return fail(err)
		}
		msg := fmt.Sprintf("pairing %s rejected", req.ID)
		if approve {
			msg = fmt.Sprintf("pairing %s approved", req.ID)
		}
		return PairingControlResponse{OK: true, Message: msg, Pending: b.PendingPairings()}
	default:
		return fail(fmt.Errorf("op %q is not available on the local pairing channel; use the admin control pipe", req.Op))
	}
}

// HandlePairingControlConn serves a single request on one accepted pairing
// pipe connection and closes it.
func HandlePairingControlConn(conn net.Conn, backend PairingBackend, log *logging.Logger) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := protocol.ReadFrame(conn)
	if err != nil {
		if log != nil {
			log.Warnf("pairing pipe: read: %v", err)
		}
		return
	}
	if typ != protocol.FrameControl {
		if log != nil {
			log.Warnf("pairing pipe: unexpected frame 0x%02x", byte(typ))
		}
		return
	}
	var req PairingControlRequest
	var resp PairingControlResponse
	if err := json.Unmarshal(payload, &req); err != nil {
		resp = PairingControlResponse{Error: "invalid request: " + err.Error()}
	} else {
		resp = HandlePairingControl(backend, req)
		if log != nil {
			if resp.OK {
				log.Infof("pairing control: %s %s", req.Op, req.ID)
			} else {
				log.Warnf("pairing control: %s %s failed: %s", req.Op, req.ID, resp.Error)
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
