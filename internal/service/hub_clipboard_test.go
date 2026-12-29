package service

import (
	"net"
	"testing"
	"time"

	"laninput/internal/protocol"
)

func TestAgentHubClipboardForwarding(t *testing.T) {
	hub := NewAgentHub(nil)
	hub.Expect("tok-clip", 1)
	server, client := net.Pipe()
	defer client.Close()
	frames := startFrameReader(client)
	go hub.HandleConn(server)

	writeAgentInit(t, client, AgentInit{Token: "tok-clip", SessionID: 1, PID: 42})
	waitUntil(t, "agent connected", time.Second, hub.AgentConnected)

	// Service -> agent: WriteText sends a FrameClipboard frame.
	if err := hub.WriteText("from service"); err != nil {
		t.Fatal(err)
	}
	typ, p := nextFrame(t, frames)
	if typ != protocol.FrameClipboard {
		t.Fatalf("frame type = 0x%02x, want clipboard", byte(typ))
	}
	msg, err := protocol.DecodeClipboard(p)
	if err != nil || msg.Text != "from service" {
		t.Fatalf("forwarded clipboard = %q, %v", msg.Text, err)
	}

	// Agent -> service: a FrameClipboard frame updates ReadText.
	payload, err := (protocol.Clipboard{Text: "from agent"}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteFrame(client, protocol.FrameClipboard, payload); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "hub clipboard cache", time.Second, func() bool {
		text, err := hub.ReadText()
		return err == nil && text == "from agent"
	})

	// An invalid clipboard frame is ignored and does not break the pipe.
	if err := protocol.WriteFrame(client, protocol.FrameClipboard, []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteFrame(client, protocol.FrameClipboard, payload); err != nil {
		t.Fatal(err)
	}
	// The agent stays connected after a malformed frame.
	time.Sleep(20 * time.Millisecond)
	if !hub.AgentConnected() {
		t.Fatal("agent disconnected after invalid clipboard frame")
	}

	// Replacing the agent resets the cached clipboard.
	hub.Expect("tok-clip-2", 2)
	waitUntil(t, "old agent disconnected", time.Second, func() bool { return !hub.AgentConnected() })
	if text, err := hub.ReadText(); err != nil || text != "" {
		t.Fatalf("clipboard cache after reset = %q, %v; want empty", text, err)
	}
	if err := hub.WriteText("no agent"); err == nil {
		t.Fatal("WriteText without an agent should fail")
	}
}
