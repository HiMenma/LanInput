//go:build windows

package service

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceDescription = "Receives authenticated LAN keyboard/mouse input and injects it on the active Windows desktop, including before logon."

// InstallOptions configures InstallLanInput.
type InstallOptions struct {
	// ServiceExe is the absolute path of lan-input-service.exe.
	ServiceExe string
	// TraySource is an optional path to lan-input-tray.exe. When set and
	// different from the tray executable next to ServiceExe, install copies
	// it into the install directory before applying the ACL.
	TraySource string
}

// InstallReport carries human-readable progress lines and non-fatal warnings
// produced by install/uninstall.
type InstallReport struct {
	Lines    []string
	Warnings []string
}

// IsElevated reports whether the current process runs with an elevated
// Administrator token.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// InstallLanInput is the single install entry point. It registers or updates
// the LocalSystem service, applies the least-privilege service DACL and
// failure recovery actions, ensures lan-input-tray.exe exists with a
// BUILTIN\Users RX ACL, writes the tray logon autostart Run value, clears the
// clean-stop marker and starts the service when it is not running.
func InstallLanInput(opts InstallOptions) (InstallReport, error) {
	var rep InstallReport
	add := func(format string, args ...any) {
		rep.Lines = append(rep.Lines, fmt.Sprintf(format, args...))
	}
	if !IsElevated() {
		return rep, errors.New("install requires an elevated Administrator prompt")
	}
	serviceExe, err := filepath.Abs(opts.ServiceExe)
	if err != nil {
		return rep, err
	}
	if st, err := os.Stat(serviceExe); err != nil || st.IsDir() {
		return rep, fmt.Errorf("service executable %s not found", serviceExe)
	}
	installDir := filepath.Dir(serviceExe)
	trayExe := filepath.Join(installDir, TrayExeName)
	if src := strings.TrimSpace(opts.TraySource); src != "" {
		absSrc, err := filepath.Abs(src)
		if err != nil {
			return rep, err
		}
		if !strings.EqualFold(absSrc, trayExe) {
			if err := copyFileReplace(absSrc, trayExe); err != nil {
				return rep, fmt.Errorf("copy tray executable %s -> %s (exit the tray companion first if it is running): %w", absSrc, trayExe, err)
			}
			add("tray executable copied: %s -> %s", absSrc, trayExe)
		}
	}
	if st, err := os.Stat(trayExe); err != nil || st.IsDir() {
		return rep, fmt.Errorf("%s not found next to %s; copy lan-input-tray.exe into %s or pass -tray <path>", TrayExeName, serviceExe, installDir)
	}

	created, updated, err := registerOrUpdateService(serviceExe)
	if err != nil {
		return rep, err
	}
	switch {
	case created:
		add("service registered: %s -> %s (automatic, LocalSystem)", ServiceName, serviceExe)
	case updated:
		add("service updated: %s -> %s (automatic, LocalSystem)", ServiceName, serviceExe)
	default:
		add("service already registered: %s -> %s", ServiceName, serviceExe)
	}

	if err := applyServiceHardening(); err != nil {
		return rep, err
	}
	add("service DACL applied: interactive users may start %s only (no stop/delete/config)", ServiceName)
	add("service recovery configured: restart on failure (5s, 10s, 30s)")

	if err := EnsureTrayExeACL(trayExe); err != nil {
		return rep, fmt.Errorf("repair tray executable ACL: %w", err)
	}
	add("tray executable ACL applied: BUILTIN\\Users RX on %s", trayExe)

	entries, warnings, err := installTrayAutostartEntries(trayExe)
	if err != nil {
		return rep, err
	}
	for _, e := range entries {
		add("tray autostart: %s", e)
	}
	rep.Warnings = append(rep.Warnings, warnings...)

	if err := ClearServiceCleanStop(); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("clear clean-stop marker: %v", err))
	}
	state, pid, err := QueryServiceState()
	if err != nil {
		return rep, fmt.Errorf("query service state: %w", err)
	}
	if state == ServiceStateRunning {
		add("service already running (pid %d); restart it to load a new binary: %s stop && %s start", pid, ServiceExeName, ServiceExeName)
	} else {
		if err := StartService(); err != nil {
			return rep, fmt.Errorf("setup completed, but starting the service failed: %w", err)
		}
		pidText := ""
		if _, pid, err := QueryServiceState(); err == nil && pid != 0 {
			pidText = fmt.Sprintf(" (pid %d)", pid)
		}
		add("service started%s", pidText)
	}

	// Launch the tray companion immediately in the active console session
	// with the logged-in user's non-elevated token, so the tray appears right
	// after install without a manual start or a new logon. When nobody is
	// logged on the Run key written above starts it at next logon.
	launchRes, launchErr := LaunchTrayInConsoleSession(trayExe)
	switch {
	case launchErr != nil:
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("launch tray companion in the active console session: %v (it will start at next logon)", launchErr))
	case launchRes.Started:
		if launchRes.PID != 0 {
			add("tray companion started in the active console session (pid %d)", launchRes.PID)
		} else {
			add("tray companion started in the active console session")
		}
	case launchRes.AlreadyRunning:
		add("%s", launchRes.Note)
	default:
		add("%s", launchRes.Note)
	}
	return rep, nil
}

// UninstallLanInput stops and removes the service, deletes the tray logon
// autostart value from every loaded user hive, terminates running tray
// companion processes and removes the clean-stop marker. The ProgramData
// data directory is left untouched.
func UninstallLanInput() (InstallReport, error) {
	var rep InstallReport
	add := func(format string, args ...any) {
		rep.Lines = append(rep.Lines, fmt.Sprintf(format, args...))
	}
	if !IsElevated() {
		return rep, errors.New("uninstall requires an elevated Administrator prompt")
	}
	removed, err := removeService()
	if err != nil {
		return rep, err
	}
	if removed {
		add("service %s stopped and removed", ServiceName)
	} else {
		add("service %s was not installed", ServiceName)
	}

	entries, warnings := removeTrayAutostartEntries()
	for _, e := range entries {
		add("tray autostart removed: %s", e)
	}
	if len(entries) == 0 {
		add("tray autostart: no entry found")
	}
	rep.Warnings = append(rep.Warnings, warnings...)

	if n := terminateTrayProcesses(); n > 0 {
		add("stopped %d running tray companion process(es)", n)
	}
	if err := RemoveServiceStateKey(); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("remove service state key: %v", err))
	}
	return rep, nil
}

// LanInputStatus returns a human-readable status report for the status
// command: SCM service state and the tray autostart entry for the current
// user.
func LanInputStatus() ([]string, error) {
	var lines []string
	state, pid, err := QueryServiceState()
	if err != nil {
		lines = append(lines, fmt.Sprintf("service: query failed: %v", err))
	} else if state == ServiceStateNotInstalled {
		lines = append(lines, fmt.Sprintf("service: %s is not installed", ServiceName))
	} else {
		lines = append(lines, fmt.Sprintf("service: %s (pid %d)", state.String(), pid))
	}
	if store, err := OpenCurrentUserRunStore(); err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			lines = append(lines, "tray autostart: not configured (run lan-input-service.exe install as Administrator)")
		} else {
			lines = append(lines, fmt.Sprintf("tray autostart: %v", err))
		}
	} else {
		defer store.Close()
		if v, ok, err := TrayAutostartValue(store); err != nil {
			lines = append(lines, fmt.Sprintf("tray autostart: %v", err))
		} else if ok {
			lines = append(lines, fmt.Sprintf("tray autostart: HKCU\\%s\\%s = %s", AutostartRunKeyPath, AutostartValueName, v))
		} else {
			lines = append(lines, "tray autostart: not configured (run lan-input-service.exe install as Administrator)")
		}
	}
	return lines, nil
}

func registerOrUpdateService(exePath string) (created, updated bool, err error) {
	m, err := mgr.Connect()
	if err != nil {
		return false, false, fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return false, false, fmt.Errorf("open service %s: %w", ServiceName, err)
		}
		s, err = m.CreateService(ServiceName, exePath, mgr.Config{
			DisplayName:      "LanInput Input Service",
			Description:      serviceDescription,
			StartType:        mgr.StartAutomatic,
			ServiceStartName: "LocalSystem",
		})
		if err != nil {
			return false, false, fmt.Errorf("create service: %w", err)
		}
		s.Close()
		return true, false, nil
	}
	defer s.Close()
	cfg, err := s.Config()
	if err != nil {
		return false, false, fmt.Errorf("read service config: %w", err)
	}
	want := cfg
	changed := false
	wantBin := syscall.EscapeArg(exePath)
	if cfg.BinaryPathName != wantBin {
		want.BinaryPathName = wantBin
		changed = true
	}
	if cfg.StartType != mgr.StartAutomatic {
		want.StartType = mgr.StartAutomatic
		changed = true
	}
	if !strings.EqualFold(cfg.ServiceStartName, "LocalSystem") {
		want.ServiceStartName = "LocalSystem"
		changed = true
	}
	if cfg.DisplayName != "LanInput Input Service" {
		want.DisplayName = "LanInput Input Service"
		changed = true
	}
	if cfg.Description != serviceDescription {
		want.Description = serviceDescription
		changed = true
	}
	if changed {
		if err := s.UpdateConfig(want); err != nil {
			return false, false, fmt.Errorf("update service config: %w", err)
		}
	}
	return false, changed, nil
}

func applyServiceHardening() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("open service %s: %w", ServiceName, err)
	}
	defer s.Close()
	if err := ApplyServiceDACL(s.Handle); err != nil {
		return err
	}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 86400); err != nil {
		return fmt.Errorf("set service recovery actions: %w", err)
	}
	// A supervisor fatal error makes Execute return a non-zero exit code; the
	// SCM only runs recovery actions for that case when this flag is set. A
	// clean stop returns 0 and is not restarted.
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("set service recovery flag: %w", err)
	}
	return nil
}

func removeService() (bool, error) {
	m, err := mgr.Connect()
	if err != nil {
		return false, fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return false, nil
		}
		return false, fmt.Errorf("open service %s: %w", ServiceName, err)
	}
	defer s.Close()
	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
		if !waitForState(s, svc.Stopped, 15*time.Second) {
			return false, fmt.Errorf("service %s did not stop within 15s; refusing to delete it while it is still running", ServiceName)
		}
	}
	if err := s.Delete(); err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return true, nil
		}
		return false, fmt.Errorf("delete service: %w", err)
	}
	return true, nil
}

func installTrayAutostartEntries(trayExe string) (entries, warnings []string, err error) {
	curSID, sidErr := currentUserSID()
	store, err := CurrentUserRunStore()
	if err != nil {
		return nil, nil, err
	}
	defer store.Close()
	cmd, err := InstallTrayAutostart(store, trayExe)
	if err != nil {
		return nil, nil, err
	}
	entries = append(entries, `HKCU\`+AutostartRunKeyPath+`\`+AutostartValueName+` = `+cmd)
	if sidErr != nil {
		warnings = append(warnings, fmt.Sprintf("resolve current user SID: %v", sidErr))
		return entries, warnings, nil
	}
	consoleSID, err := activeConsoleUserSID()
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("resolve active console user: %v", err))
		return entries, warnings, nil
	}
	if consoleSID == "" || strings.EqualFold(consoleSID, curSID) {
		return entries, warnings, nil
	}
	store2, err := UserRunStore(consoleSID)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("write tray autostart for active console user %s: %v (run install elevated from that user's account)", consoleSID, err))
		return entries, warnings, nil
	}
	defer store2.Close()
	cmd2, err := InstallTrayAutostart(store2, trayExe)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("write tray autostart for active console user %s: %v", consoleSID, err))
		return entries, warnings, nil
	}
	entries = append(entries, `HKU\`+consoleSID+`\`+AutostartRunKeyPath+`\`+AutostartValueName+` = `+cmd2)
	return entries, warnings, nil
}

func removeTrayAutostartEntries() (removed, warnings []string) {
	if store, err := OpenCurrentUserRunStore(); err != nil {
		if !errors.Is(err, registry.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("open HKCU Run key: %v", err))
		}
	} else {
		ok, err := RemoveTrayAutostart(store)
		store.Close()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("remove HKCU Run value: %v", err))
		} else if ok {
			removed = append(removed, `HKCU\`+AutostartRunKeyPath+`\`+AutostartValueName)
		}
	}
	names, err := registry.USERS.ReadSubKeyNames(-1)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("enumerate HKEY_USERS: %v", err))
		return removed, warnings
	}
	for _, sid := range names {
		if !validUserSID(sid) {
			continue
		}
		store, err := openUserRunStore(sid)
		if err != nil {
			continue
		}
		ok, err := RemoveTrayAutostart(store)
		store.Close()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("remove Run value for %s: %v", sid, err))
		} else if ok {
			removed = append(removed, `HKU\`+sid+`\`+AutostartRunKeyPath+`\`+AutostartValueName)
		}
	}
	return removed, warnings
}

// terminateTrayProcesses stops running lan-input-tray.exe processes so
// uninstall leaves no orphan tray icon behind.
func terminateTrayProcesses() int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return 0
	}
	count := 0
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, TrayExeName) {
			if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, entry.ProcessID); err == nil {
				if err := windows.TerminateProcess(h, 1); err == nil {
					_, _ = windows.WaitForSingleObject(h, 2000)
					count++
				}
				windows.CloseHandle(h)
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return count
}

// copyFileReplace copies src to dst, overwriting dst in place. The explicit
// copy avoids Move-Item semantics that can carry the source file's ACL into
// the install directory; EnsureTrayExeACL then applies the final ACL.
func copyFileReplace(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("%s is a directory", src)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
