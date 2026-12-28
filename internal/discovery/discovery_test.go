package discovery

import (
	"net"
	"testing"

	"github.com/grandcat/zeroconf"
)

func TestParseTXT(t *testing.T) {
	m := ParseTXT([]string{"id=abc123", "FP=DEADBEEF", "name=My PC", "bad", "=empty", "role=receiver", "ver=1"})
	if m["id"] != "abc123" || m["fp"] != "DEADBEEF" || m["name"] != "My PC" || m["ver"] != "1" {
		t.Fatalf("ParseTXT = %+v", m)
	}
}

func TestDeviceFromEntry(t *testing.T) {
	entry := &zeroconf.ServiceEntry{
		ServiceRecord: *zeroconf.NewServiceRecord("REVISION-PC", "_laninput._tcp", "local."),
		Port:          42051,
		Text:          []string{"id=0123456789abcdef", "fp=" + "ab", "name=REVISION-PC", "role=receiver", "ver=1"},
		AddrIPv4:      []net.IP{net.ParseIP("192.168.1.20")},
		HostName:      "revision-pc.local.",
	}
	dev, ok := DeviceFromEntry(entry)
	if !ok {
		t.Fatal("expected valid device")
	}
	if dev.Name != "REVISION-PC" || dev.DeviceID != "0123456789abcdef" || dev.Endpoint != "192.168.1.20:42051" || dev.Role != "receiver" {
		t.Fatalf("device = %+v", dev)
	}

	entry.Text[4] = "ver=2"
	if _, ok := DeviceFromEntry(entry); ok {
		t.Fatal("unknown protocol version should be skipped")
	}
	entry.Text[4] = "ver=1"
	entry.AddrIPv4 = nil
	if _, ok := DeviceFromEntry(entry); ok {
		t.Fatal("entry without an address should be skipped")
	}
	entry.AddrIPv4 = []net.IP{net.ParseIP("192.168.1.20")}
	entry.Text = []string{"fp=ab"}
	if _, ok := DeviceFromEntry(entry); ok {
		t.Fatal("entry without id should be skipped")
	}
}
