package service

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// AutostartRunKeyPath is the per-user Run key (under HKCU or
	// HKEY_USERS\<SID>) that starts the tray companion when the user logs on
	// to Windows.
	AutostartRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	// AutostartValueName is the Run value written by install and removed by
	// uninstall.
	AutostartValueName = "LanInputTray"
	// ServiceExeName and TrayExeName are the two Windows executables that
	// live next to each other in the install directory.
	ServiceExeName = "lan-input-service.exe"
	TrayExeName    = "lan-input-tray.exe"
)

// AutostartStore abstracts the per-user Run registry key so autostart entry
// generation and removal can be unit-tested without Windows.
type AutostartStore interface {
	Get(name string) (value string, ok bool, err error)
	Set(name, value string) error
	Delete(name string) error
}

// TrayAutostartCommand returns the Run value data for trayExePath. The path
// is always quoted so paths containing spaces (for example C:\Program
// Files\LanInput\...) work, and the value is stored as REG_SZ.
func TrayAutostartCommand(trayExePath string) (string, error) {
	p := strings.TrimSpace(trayExePath)
	if p == "" {
		return "", errors.New("service: empty tray executable path")
	}
	if !isAbsPath(p) {
		return "", fmt.Errorf("service: tray executable path %q is not absolute", trayExePath)
	}
	if strings.Contains(p, `"`) {
		return "", fmt.Errorf("service: tray executable path %q contains a quote", trayExePath)
	}
	return `"` + p + `"`, nil
}

// isAbsPath reports whether p is an absolute path on Windows or Unix. It is
// platform-neutral so the pure autostart logic can be tested on macOS with
// Windows paths such as C:\Program Files\LanInput\lan-input-tray.exe.
func isAbsPath(p string) bool {
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "/") {
		return true
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		c := p[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	return false
}

// InstallTrayAutostart writes the Run value that starts the tray companion at
// logon and returns the command stored.
func InstallTrayAutostart(store AutostartStore, trayExePath string) (string, error) {
	if store == nil {
		return "", errors.New("service: nil autostart store")
	}
	cmd, err := TrayAutostartCommand(trayExePath)
	if err != nil {
		return "", err
	}
	if err := store.Set(AutostartValueName, cmd); err != nil {
		return "", fmt.Errorf("write autostart value %s: %w", AutostartValueName, err)
	}
	return cmd, nil
}

// RemoveTrayAutostart deletes the Run value if present. It reports whether a
// value was removed; a missing value is not an error.
func RemoveTrayAutostart(store AutostartStore) (bool, error) {
	if store == nil {
		return false, errors.New("service: nil autostart store")
	}
	_, ok, err := store.Get(AutostartValueName)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	if err := store.Delete(AutostartValueName); err != nil {
		return false, fmt.Errorf("delete autostart value %s: %w", AutostartValueName, err)
	}
	return true, nil
}

// TrayAutostartValue returns the current Run value, if any.
func TrayAutostartValue(store AutostartStore) (string, bool, error) {
	if store == nil {
		return "", false, errors.New("service: nil autostart store")
	}
	return store.Get(AutostartValueName)
}
