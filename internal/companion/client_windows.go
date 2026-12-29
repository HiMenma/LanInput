//go:build windows

package companion

import (
	"errors"
	"time"

	"laninput/internal/receiver"
	"laninput/internal/service"
)

const pipeTimeout = 3 * time.Second

// PipeClient implements Client over the ACL-protected local companion pipe.
type PipeClient struct{}

var _ Client = PipeClient{}

func sendCompanion(req service.CompanionControlRequest) (service.CompanionControlResponse, error) {
	resp, err := service.SendCompanionControl(req, pipeTimeout)
	if err != nil {
		return resp, err
	}
	if !resp.OK {
		if resp.Error == "" {
			return resp, errors.New("服务拒绝了请求")
		}
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// Status returns the receiver status snapshot.
func (PipeClient) Status() (receiver.Status, error) {
	var st receiver.Status
	resp, err := sendCompanion(service.CompanionControlRequest{Op: "status"})
	if err != nil {
		return st, err
	}
	if resp.Status == nil {
		return st, errors.New("服务未返回状态")
	}
	return *resp.Status, nil
}

// Approve approves a pending pairing request.
func (PipeClient) Approve(id string) error {
	_, err := sendCompanion(service.CompanionControlRequest{Op: "approve", ID: id})
	return err
}

// Reject rejects a pending pairing request.
func (PipeClient) Reject(id string) error {
	_, err := sendCompanion(service.CompanionControlRequest{Op: "reject", ID: id})
	return err
}

// Pause pauses input injection and releases held keys.
func (PipeClient) Pause() error {
	_, err := sendCompanion(service.CompanionControlRequest{Op: "pause"})
	return err
}

// Resume resumes input injection.
func (PipeClient) Resume() error {
	_, err := sendCompanion(service.CompanionControlRequest{Op: "resume"})
	return err
}

// SetAllowPairing enables or disables new pairing requests.
func (PipeClient) SetAllowPairing(enabled bool) error {
	_, err := sendCompanion(service.CompanionControlRequest{Op: "allow-pairing", Enabled: enabled})
	return err
}
