package service

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"laninput/internal/protocol"
	"laninput/internal/receiver"
)

func TestPairingPipeSDDL(t *testing.T) {
	const userSID = "S-1-5-21-3623811015-3361044348-30300820-1013"
	sddl, err := PairingPipeSDDL(userSID)
	if err != nil {
		t.Fatal(err)
	}
	want := "D:P(A;;GA;;;SY)(A;;GRGW;;;" + userSID + ")"
	if sddl != want {
		t.Fatalf("PairingPipeSDDL = %q, want %q", sddl, want)
	}
	if strings.Count(sddl, "GA") != 1 {
		t.Fatalf("pairing SDDL %q should grant full access to SYSTEM only", sddl)
	}
	// The pairing pipe must not grant Administrators, Everyone, Authenticated
	// Users, Interactive Users or any other broad group.
	for _, alias := range []string{";;;BA)", ";;;WD)", ";;;AU)", ";;;IU)", ";;;BU)", ";;;AN)", ";;;CO)", ";;;LS)"} {
		if strings.Contains(sddl, alias) {
			t.Fatalf("pairing SDDL %q must not contain %q", sddl, alias)
		}
	}
	// The admin control/agent pipe ACL stays admin-only, and the pairing pipe
	// is a distinct object.
	if PipeSDDL != "D:P(A;;GA;;;SY)(A;;GA;;;BA)" {
		t.Fatalf("PipeSDDL changed: %q", PipeSDDL)
	}
	if PairingPipeName == ControlPipeName || PairingPipeName == AgentPipeName {
		t.Fatal("pairing pipe must be distinct from the control and agent pipes")
	}
	for _, bad := range []string{
		"",
		"BA",
		"S-1-5-21-1)(A;;GA;;;WD",
		"S-1-5-21-1)(A;;GA;;;BA",
		"S-1-5-21-1 ",
		"S-1-5-21-1\n",
		"S-1-5-21-abc",
		"S-1-",
		"S-2-5-21-1",
		"s-1-5-21-1",
	} {
		if _, err := PairingPipeSDDL(bad); err == nil {
			t.Fatalf("PairingPipeSDDL(%q) should fail", bad)
		}
	}
}

func TestHandlePairingControlOps(t *testing.T) {
	b := &fakeBackend{
		status: receiver.Status{Pending: []receiver.PairingRequest{
			{ID: "r1", Code: "123456", PeerName: "MacBook"},
		}},
		accept: true,
		allow:  true,
	}

	resp := HandlePairingControl(b, PairingControlRequest{Op: "pairings"})
	if !resp.OK || len(resp.Pending) != 1 || resp.Pending[0].ID != "r1" || resp.Pending[0].Code != "123456" {
		t.Fatalf("pairings = %+v", resp)
	}
	if resp := HandlePairingControl(b, PairingControlRequest{Op: "approve", ID: "r1"}); !resp.OK || len(b.approved) != 1 || b.approved[0] != "r1" || !strings.Contains(resp.Message, "approved") {
		t.Fatalf("approve = %+v, approved %v", resp, b.approved)
	}
	if resp := HandlePairingControl(b, PairingControlRequest{Op: "reject", ID: "r2"}); !resp.OK || len(b.rejected) != 1 || b.rejected[0] != "r2" || !strings.Contains(resp.Message, "rejected") {
		t.Fatalf("reject = %+v, rejected %v", resp, b.rejected)
	}
	if resp := HandlePairingControl(b, PairingControlRequest{Op: "approve"}); resp.OK || !strings.Contains(resp.Error, "required") {
		t.Fatalf("approve without id = %+v", resp)
	}
	b.approveErr = errors.New("receiver: no pending pairing")
	if resp := HandlePairingControl(b, PairingControlRequest{Op: "approve", ID: "missing"}); resp.OK || resp.Error != "receiver: no pending pairing" {
		t.Fatalf("approve error = %+v", resp)
	}

	// Admin-only operations must be refused on the pairing channel and must
	// never reach the backend.
	for _, op := range []string{"pause", "resume", "allow-pairing", "status", "bogus", ""} {
		resp := HandlePairingControl(b, PairingControlRequest{Op: op, ID: "r1"})
		if resp.OK {
			t.Fatalf("%q accepted on pairing channel: %+v", op, resp)
		}
		if !strings.Contains(resp.Error, "admin") {
			t.Fatalf("%q error = %q, want admin-only explanation", op, resp.Error)
		}
	}
	if !b.accept || !b.allow {
		t.Fatalf("pairing channel changed input/pairing state: accept=%v allow=%v", b.accept, b.allow)
	}
}

func TestHandlePairingControlConnRoundTrip(t *testing.T) {
	b := &fakeBackend{status: receiver.Status{Pending: []receiver.PairingRequest{
		{ID: "p1", Code: "654321"},
	}}}
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		HandlePairingControlConn(server, b, nil)
		close(done)
	}()
	defer client.Close()

	req, _ := json.Marshal(PairingControlRequest{Op: "pairings"})
	if err := protocol.WriteFrame(client, protocol.FrameControl, req); err != nil {
		t.Fatal(err)
	}
	typ, p := readFrameSoon(t, client)
	if typ != protocol.FrameControl {
		t.Fatalf("response frame = %x", byte(typ))
	}
	var resp PairingControlResponse
	if err := json.Unmarshal(p, &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || len(resp.Pending) != 1 || resp.Pending[0].Code != "654321" {
		t.Fatalf("response = %+v", resp)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not close connection")
	}

	// An admin-only op sent over the wire is refused without touching state.
	server2, client2 := net.Pipe()
	done2 := make(chan struct{})
	go func() {
		HandlePairingControlConn(server2, b, nil)
		close(done2)
	}()
	defer client2.Close()
	req2, _ := json.Marshal(PairingControlRequest{Op: "pause"})
	if err := protocol.WriteFrame(client2, protocol.FrameControl, req2); err != nil {
		t.Fatal(err)
	}
	typ, p = readFrameSoon(t, client2)
	if typ != protocol.FrameControl {
		t.Fatalf("response frame = %x", byte(typ))
	}
	var resp2 PairingControlResponse
	if err := json.Unmarshal(p, &resp2); err != nil {
		t.Fatal(err)
	}
	if resp2.OK || !strings.Contains(resp2.Error, "admin") {
		t.Fatalf("pause over pairing pipe = %+v", resp2)
	}
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("handler did not close connection")
	}
}
