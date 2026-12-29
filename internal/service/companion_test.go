package service

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"laninput/internal/protocol"
	"laninput/internal/receiver"
)

func TestCompanionPipeSDDL(t *testing.T) {
	const userSID = "S-1-5-21-3623811015-3361044348-30300820-1013"
	sddl, err := CompanionPipeSDDL(userSID)
	if err != nil {
		t.Fatal(err)
	}
	want := "D:P(A;;GA;;;SY)(A;;GRGW;;;" + userSID + ")"
	if sddl != want {
		t.Fatalf("CompanionPipeSDDL = %q, want %q", sddl, want)
	}
	if strings.Count(sddl, "GA") != 1 {
		t.Fatalf("companion SDDL %q should grant full access to SYSTEM only", sddl)
	}
	for _, alias := range []string{";;;BA)", ";;;WD)", ";;;AU)", ";;;IU)", ";;;BU)", ";;;AN)", ";;;CO)", ";;;LS)"} {
		if strings.Contains(sddl, alias) {
			t.Fatalf("companion SDDL %q must not contain %q", sddl, alias)
		}
	}
	if PipeSDDL != "D:P(A;;GA;;;SY)(A;;GA;;;BA)" {
		t.Fatalf("PipeSDDL changed: %q", PipeSDDL)
	}
	if CompanionPipeName == ControlPipeName || CompanionPipeName == AgentPipeName || CompanionPipeName == PairingPipeName {
		t.Fatal("companion pipe must be distinct from the control, agent and pairing pipes")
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
		if _, err := CompanionPipeSDDL(bad); err == nil {
			t.Fatalf("CompanionPipeSDDL(%q) should fail", bad)
		}
	}
}

func TestHandleCompanionControlOps(t *testing.T) {
	b := &fakeBackend{
		status: receiver.Status{Running: true, TrustedPeers: 3, Pending: []receiver.PairingRequest{
			{ID: "r1", Code: "123456", PeerName: "MacBook"},
		}},
		accept: true,
		allow:  true,
	}

	resp := HandleCompanionControl(b, CompanionControlRequest{Op: "status"})
	if !resp.OK || resp.Status == nil || !resp.Status.Running || resp.Status.TrustedPeers != 3 || len(resp.Status.Pending) != 1 {
		t.Fatalf("status = %+v", resp)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "pairings"}); !resp.OK || resp.Status == nil || len(resp.Status.Pending) != 1 || resp.Status.Pending[0].Code != "123456" {
		t.Fatalf("pairings = %+v", resp)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "approve", ID: "r1"}); !resp.OK || len(b.approved) != 1 || b.approved[0] != "r1" || resp.Status == nil || !strings.Contains(resp.Message, "approved") {
		t.Fatalf("approve = %+v, approved %v", resp, b.approved)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "reject", ID: "r2"}); !resp.OK || len(b.rejected) != 1 || b.rejected[0] != "r2" || resp.Status == nil || !strings.Contains(resp.Message, "rejected") {
		t.Fatalf("reject = %+v, rejected %v", resp, b.rejected)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "approve"}); resp.OK || !strings.Contains(resp.Error, "required") {
		t.Fatalf("approve without id = %+v", resp)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "pause"}); !resp.OK || b.accept || resp.Status == nil {
		t.Fatalf("pause = %+v accept=%v", resp, b.accept)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "resume"}); !resp.OK || !b.accept || resp.Status == nil {
		t.Fatalf("resume = %+v accept=%v", resp, b.accept)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "allow-pairing", Enabled: false}); !resp.OK || b.allow || resp.Status == nil {
		t.Fatalf("allow-pairing off = %+v allow=%v", resp, b.allow)
	}
	if resp := HandleCompanionControl(b, CompanionControlRequest{Op: "allow-pairing", Enabled: true}); !resp.OK || !b.allow || resp.Status == nil {
		t.Fatalf("allow-pairing on = %+v allow=%v", resp, b.allow)
	}
	for _, op := range []string{"bogus", ""} {
		if resp := HandleCompanionControl(b, CompanionControlRequest{Op: op}); resp.OK || !strings.Contains(resp.Error, "unknown") {
			t.Fatalf("%q = %+v, want unknown-op error", op, resp)
		}
	}
}

func TestHandleCompanionControlConnRoundTrip(t *testing.T) {
	b := &fakeBackend{status: receiver.Status{Running: true, Pending: []receiver.PairingRequest{
		{ID: "p1", Code: "654321"},
	}}}
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		HandleCompanionControlConn(server, b, nil)
		close(done)
	}()
	defer client.Close()

	req, _ := json.Marshal(CompanionControlRequest{Op: "status"})
	if err := protocol.WriteFrame(client, protocol.FrameControl, req); err != nil {
		t.Fatal(err)
	}
	typ, p := readFrameSoon(t, client)
	if typ != protocol.FrameControl {
		t.Fatalf("response frame = %x", byte(typ))
	}
	var resp CompanionControlResponse
	if err := json.Unmarshal(p, &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Status == nil || !resp.Status.Running || len(resp.Status.Pending) != 1 || resp.Status.Pending[0].Code != "654321" {
		t.Fatalf("response = %+v", resp)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not close connection")
	}

	server2, client2 := net.Pipe()
	done2 := make(chan struct{})
	go func() {
		HandleCompanionControlConn(server2, b, nil)
		close(done2)
	}()
	defer client2.Close()
	req2, _ := json.Marshal(CompanionControlRequest{Op: "pause"})
	if err := protocol.WriteFrame(client2, protocol.FrameControl, req2); err != nil {
		t.Fatal(err)
	}
	typ, p = readFrameSoon(t, client2)
	if typ != protocol.FrameControl {
		t.Fatalf("response frame = %x", byte(typ))
	}
	var resp2 CompanionControlResponse
	if err := json.Unmarshal(p, &resp2); err != nil {
		t.Fatal(err)
	}
	if !resp2.OK || b.accept {
		t.Fatalf("pause over companion pipe = %+v accept=%v", resp2, b.accept)
	}
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("handler did not close connection")
	}
}
