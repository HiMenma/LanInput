package service

import (
	"errors"
	"strings"
	"testing"
)

type fakeAutostartStore struct {
	values    map[string]string
	getErr    error
	setErr    error
	deleteErr error
}

func newFakeAutostartStore() *fakeAutostartStore {
	return &fakeAutostartStore{values: map[string]string{}}
}

func (f *fakeAutostartStore) Get(name string) (string, bool, error) {
	if f.getErr != nil {
		return "", false, f.getErr
	}
	v, ok := f.values[name]
	return v, ok, nil
}

func (f *fakeAutostartStore) Set(name, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.values[name] = value
	return nil
}

func (f *fakeAutostartStore) Delete(name string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.values[name]; !ok {
		return errors.New("missing")
	}
	delete(f.values, name)
	return nil
}

func TestAutostartConstants(t *testing.T) {
	if AutostartRunKeyPath != `Software\Microsoft\Windows\CurrentVersion\Run` {
		t.Fatalf("AutostartRunKeyPath = %q", AutostartRunKeyPath)
	}
	if AutostartValueName != "LanInputTray" {
		t.Fatalf("AutostartValueName = %q", AutostartValueName)
	}
	if TrayExeName != "lan-input-tray.exe" || ServiceExeName != "lan-input-service.exe" {
		t.Fatalf("exe names = %q, %q", ServiceExeName, TrayExeName)
	}
}

func TestTrayAutostartCommand(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{`C:\Program Files\LanInput\lan-input-tray.exe`, `"C:\Program Files\LanInput\lan-input-tray.exe"`},
		{`C:\LanInput\lan-input-tray.exe`, `"C:\LanInput\lan-input-tray.exe"`},
		{`\\server\share\LanInput\lan-input-tray.exe`, `"\\server\share\LanInput\lan-input-tray.exe"`},
		{`/opt/LanInput/lan-input-tray.exe`, `"/opt/LanInput/lan-input-tray.exe"`},
	}
	for _, tc := range cases {
		got, err := TrayAutostartCommand(tc.path)
		if err != nil {
			t.Fatalf("TrayAutostartCommand(%q): %v", tc.path, err)
		}
		if got != tc.want {
			t.Fatalf("TrayAutostartCommand(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
	bad := []string{"", "   ", "lan-input-tray.exe", `relative\lan-input-tray.exe`, `C:relative.exe`, `C:\bad"path.exe`}
	for _, p := range bad {
		if got, err := TrayAutostartCommand(p); err == nil {
			t.Fatalf("TrayAutostartCommand(%q) = %q, want error", p, got)
		}
	}
}

func TestInstallAndRemoveTrayAutostart(t *testing.T) {
	store := newFakeAutostartStore()
	tray := `C:\Program Files\LanInput\lan-input-tray.exe`
	cmd, err := InstallTrayAutostart(store, tray)
	if err != nil {
		t.Fatal(err)
	}
	if cmd != `"C:\Program Files\LanInput\lan-input-tray.exe"` {
		t.Fatalf("cmd = %q", cmd)
	}
	v, ok, err := TrayAutostartValue(store)
	if err != nil || !ok || v != cmd {
		t.Fatalf("value = %q ok=%v err=%v", v, ok, err)
	}
	if len(store.values) != 1 {
		t.Fatalf("store values = %v", store.values)
	}

	removed, err := RemoveTrayAutostart(store)
	if err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	if _, ok, _ := TrayAutostartValue(store); ok {
		t.Fatal("value still present after removal")
	}
	removed, err = RemoveTrayAutostart(store)
	if err != nil || removed {
		t.Fatalf("second removal removed=%v err=%v", removed, err)
	}
}

func TestTrayAutostartErrors(t *testing.T) {
	store := newFakeAutostartStore()
	store.setErr = errors.New("denied")
	if _, err := InstallTrayAutostart(store, `C:\Program Files\LanInput\lan-input-tray.exe`); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("set error = %v", err)
	}
	if _, err := InstallTrayAutostart(nil, `C:\x\lan-input-tray.exe`); err == nil {
		t.Fatal("nil store should fail")
	}
	if _, err := RemoveTrayAutostart(nil); err == nil {
		t.Fatal("nil store should fail")
	}
	if _, _, err := TrayAutostartValue(nil); err == nil {
		t.Fatal("nil store should fail")
	}

	store = newFakeAutostartStore()
	store.values[AutostartValueName] = `"C:\x\lan-input-tray.exe"`
	store.deleteErr = errors.New("boom")
	if _, err := RemoveTrayAutostart(store); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("delete error = %v", err)
	}
	store = newFakeAutostartStore()
	store.getErr = errors.New("read failed")
	if _, err := RemoveTrayAutostart(store); err == nil || !strings.Contains(err.Error(), "read failed") {
		t.Fatalf("get error = %v", err)
	}
}
