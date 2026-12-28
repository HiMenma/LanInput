package trust

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	fp1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fp2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestStoreAddGetListRemovePersist(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.List()) != 0 || s.IsTrusted(fp1) {
		t.Fatal("new store should be empty")
	}
	if err := s.Add(Peer{Fingerprint: fp1, Name: "Windows PC", Endpoint: "192.168.1.20:42051", PairedAt: time.Unix(100, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Peer{Fingerprint: fp2, Name: "Laptop", PairedAt: time.Unix(50, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	if !s.IsTrusted(fp1) || !s.IsTrusted(fp2) || s.IsTrusted("cccc") {
		t.Fatal("IsTrusted mismatch")
	}
	p, ok := s.Get(fp1)
	if !ok || p.Name != "Windows PC" || p.DeviceID != fp1[:16] {
		t.Fatalf("Get = %+v, %v", p, ok)
	}
	list := s.List()
	if len(list) != 2 || list[0].Fingerprint != fp2 || list[1].Fingerprint != fp1 {
		t.Fatalf("List order = %+v", list)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("peers.json stat = %v, %v", st, err)
	}
	if err := s.Add(Peer{Fingerprint: fp1, Name: "Renamed", Endpoint: "192.168.1.21:42051", PairedAt: time.Unix(100, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(fp1); p.Name != "Renamed" {
		t.Fatalf("update failed: %+v", p)
	}
	if err := s.Touch(fp1, "Renamed Again", "192.168.1.22:42051", time.Unix(200, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	// Reload from disk and verify persistence.
	s2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p, ok = s2.Get(fp1)
	if !ok || p.Name != "Renamed Again" || p.Endpoint != "192.168.1.22:42051" || p.LastSeen.Unix() != 200 {
		t.Fatalf("reloaded peer = %+v, %v", p, ok)
	}
	removed, err := s2.Remove(fp1)
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if removed, _ := s2.Remove(fp1); removed {
		t.Fatal("second Remove should report false")
	}
}

func TestStoreRejectsCorruptionAndBadFingerprints(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("corrupt peers.json should be an error, not an empty trust list")
	}
	s, _ := Load(filepath.Join(dir, "other.json"))
	if err := s.Add(Peer{Fingerprint: "nope", Name: "x"}); err == nil {
		t.Fatal("bad fingerprint should be rejected")
	}
	if err := s.Touch(fp1, "x", "", time.Now()); err == nil {
		t.Fatal("touch of unknown peer should fail")
	}
}
