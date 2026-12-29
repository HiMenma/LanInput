package shortcuts

import (
	"os"
	"path/filepath"
	"testing"

	"laninput/internal/protocol"
)

func TestParseCanonical(t *testing.T) {
	valid := []struct{ in, want string }{
		{"Ctrl+Alt+Space", "Ctrl+Alt+Space"},
		{"Control+Option+Esc", "Ctrl+Alt+Escape"},
		{"cmd+shift+k", "Shift+Cmd+K"},
		{"Shift+Ctrl+F5", "Ctrl+Shift+F5"},
		{"Ctrl+Alt++", "Ctrl+Shift+Alt+="},
		{"Alt+Return", "Alt+Enter"},
	}
	for _, tc := range valid {
		ch, err := Parse(tc.in)
		if err != nil {
			t.Errorf("Parse(%q) error: %v", tc.in, err)
			continue
		}
		if got := ch.String(); got != tc.want {
			t.Errorf("Parse(%q).String() = %q, want %q", tc.in, got, tc.want)
		}
	}
	invalid := []string{
		"", "   ", "Space", "a", "Ctrl+", "Ctrl+Alt", "Ctrl+Foo+Q",
		"Ctrl+Space+Extra", "F21+Ctrl", "Ctrl+F21", "Ctrl+Alt+Plus",
	}
	for _, in := range invalid {
		if ch, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %+v, want error", in, ch)
		}
	}
}

func TestValidateConflicts(t *testing.T) {
	if _, err := Validate("Ctrl+Alt+Space", "Ctrl+Alt+Space"); err == nil {
		t.Fatal("identical toggle and release must conflict")
	}
	if _, err := Validate("Cmd+Space", "Ctrl+Alt+Esc"); err == nil {
		t.Fatal("macOS Spotlight shortcut must be rejected")
	}
	cfg, err := Validate("ctrl+alt+p", "")
	if err != nil {
		t.Fatalf("optional release empty should be allowed: %v", err)
	}
	if cfg.Toggle != "Ctrl+Alt+P" || cfg.Release != "" {
		t.Fatalf("unexpected normalized cfg: %+v", cfg)
	}
}

func TestChordMatches(t *testing.T) {
	ch, err := Parse("Ctrl+Alt+Escape")
	if err != nil {
		t.Fatal(err)
	}
	base := protocol.InputEvent{Kind: protocol.KindKeyDown, Code: uint16(protocol.KeyEscape), Mods: protocol.ModCtrl | protocol.ModAlt}
	if !ch.Matches(base) {
		t.Fatal("exact chord should match")
	}
	extraShift := base
	extraShift.Mods |= protocol.ModShift
	if ch.Matches(extraShift) {
		t.Fatal("extra Shift must not match")
	}
	caps := base
	caps.Mods |= protocol.ModCapsLock
	if !ch.Matches(caps) {
		t.Fatal("CapsLock flag must not break release match")
	}
	up := base
	up.Kind = protocol.KindKeyUp
	if ch.Matches(up) {
		t.Fatal("key up must not match")
	}
}

func TestLoadSaveFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shortcuts.json")
	def, err := LoadFile(path)
	if err != nil || def != DefaultConfig() {
		t.Fatalf("missing file should load defaults, got %+v err=%v", def, err)
	}
	want := Config{Toggle: "Shift+Cmd+K", Release: "Ctrl+Alt+F12"}
	if err := SaveFile(path, want); err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	got, err := LoadFile(path)
	if err != nil || got != want {
		t.Fatalf("LoadFile = %+v, %v; want %+v", got, err, want)
	}
	if err := os.WriteFile(path, []byte(`{"toggle":"Space"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("invalid persisted toggle must return error")
	}
}
