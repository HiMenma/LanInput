//go:build windows

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	logonWithProfile = 0x00000001

	tokenElevationTypeFull = 2
)

var procCreateProcessWithTokenW = advapi32.NewProc("CreateProcessWithTokenW")

// TrayLaunchResult reports the outcome of LaunchTrayInConsoleSession.
type TrayLaunchResult struct {
	Started        bool
	AlreadyRunning bool
	PID            uint32
	Note           string
}

// LaunchTrayInConsoleSession starts trayExe in the active console session on
// the interactive desktop (winsta0\Default) using a primary token duplicated
// from a non-elevated process of the logged-in console user (preferring
// explorer.exe). The tray therefore never inherits the elevated token of the
// install process. When the caller cannot create a process in the console
// session directly, an interactive Limited scheduled task is used as a
// fallback (see launchExeInSession). When there is no active console session
// (logon screen or nobody logged on) it returns a no-session note without
// error; when a tray companion is already running in that session it skips
// the launch.
func LaunchTrayInConsoleSession(trayExe string) (TrayLaunchResult, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	sessionValid := session != 0 && session != sessionNone
	var userSID, account string
	if sessionValid {
		var err error
		account, err = sessionUserAccount(session)
		if err != nil {
			return TrayLaunchResult{}, fmt.Errorf("resolve console session user: %w", err)
		}
		if account != "" {
			userSID, err = sessionUserNameSID(session)
			if err != nil {
				return TrayLaunchResult{}, fmt.Errorf("resolve console session user SID: %w", err)
			}
		}
	}
	if !sessionValid || userSID == "" {
		_, note := DecideTrayLaunch(false, false, 0)
		return TrayLaunchResult{Note: note}, nil
	}
	procs, err := sessionProcesses(session)
	if err != nil {
		return TrayLaunchResult{}, err
	}
	if pid, ok := FindRunningTray(procs, session); ok {
		_, note := DecideTrayLaunch(true, true, pid)
		return TrayLaunchResult{AlreadyRunning: true, PID: pid, Note: note}, nil
	}
	action, note := DecideTrayLaunch(true, true, 0)
	if action != TrayLaunchActionStart {
		return TrayLaunchResult{Note: note}, nil
	}
	pid, err := launchExeInSession(session, userSID, account, procs, trayExe, nil)
	if err != nil {
		return TrayLaunchResult{}, err
	}
	return TrayLaunchResult{Started: true, PID: pid}, nil
}

// launchExeInSession starts exePath with args in sessionID on the interactive
// desktop using a token duplicated from a non-elevated process of userSID.
// When the caller cannot create the process in the console session directly
// (elevated Administrator in another session), it falls back to a one-shot
// interactive Limited scheduled task for the console user.
func launchExeInSession(sessionID uint32, userSID, account string, procs []ProcessCandidate, exePath string, args []string) (uint32, error) {
	var tokenErr error
	launcher, ok := SelectNonElevatedProcess(procs, sessionID, func(c ProcessCandidate) bool {
		if c.PID == uint32(os.Getpid()) {
			return false
		}
		sid, elevated, err := processUserElevation(c.PID)
		if err != nil {
			return false
		}
		return strings.EqualFold(sid, userSID) && !elevated
	})
	if ok {
		pid, err := launchWithTokenFromProcess(launcher.PID, sessionID, exePath, args)
		if err == nil {
			return pid, nil
		}
		tokenErr = fmt.Errorf("token launch from process %d (%s): %w", launcher.PID, launcher.Name, err)
	} else {
		tokenErr = fmt.Errorf("no non-elevated process of the console user found in session %d", sessionID)
	}
	pid, err := launchViaInteractiveTask(sessionID, account, exePath, args)
	if err != nil {
		return 0, fmt.Errorf("%v; scheduled task fallback: %w", tokenErr, err)
	}
	return pid, nil
}

// sessionProcesses lists the processes currently running in sessionID.
func sessionProcesses(sessionID uint32) ([]ProcessCandidate, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, fmt.Errorf("process snapshot first: %w", err)
	}
	var out []ProcessCandidate
	for {
		var sid uint32
		if err := windows.ProcessIdToSessionId(entry.ProcessID, &sid); err == nil && sid == sessionID {
			out = append(out, ProcessCandidate{
				Name:      windows.UTF16ToString(entry.ExeFile[:]),
				PID:       entry.ProcessID,
				SessionID: sid,
			})
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out, nil
}

func currentSessionID() (uint32, error) {
	var sid uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &sid); err != nil {
		return 0, fmt.Errorf("current session: %w", err)
	}
	return sid, nil
}

// processUserElevation returns the user SID of pid and whether its primary
// token is elevated. TokenElevationTypeFull (UAC elevated) counts as elevated.
func processUserElevation(pid uint32) (sid string, elevated bool, err error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false, err
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return "", false, err
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil || u.User.Sid == nil {
		return "", false, fmt.Errorf("token user: %w", err)
	}
	elevated, err = tokenElevated(tok)
	if err != nil {
		return "", false, err
	}
	return u.User.Sid.String(), elevated, nil
}

// tokenElevated reports whether tok is an elevated token: TokenElevation is
// nonzero or TokenElevationType is TokenElevationTypeFull. A standard user
// (Default) and a UAC-filtered administrator (Limited) are non-elevated.
func tokenElevated(tok windows.Token) (bool, error) {
	var elev, etype uint32
	var n uint32
	if err := windows.GetTokenInformation(tok, windows.TokenElevation, (*byte)(unsafe.Pointer(&elev)), uint32(unsafe.Sizeof(elev)), &n); err != nil {
		return false, err
	}
	if err := windows.GetTokenInformation(tok, windows.TokenElevationType, (*byte)(unsafe.Pointer(&etype)), uint32(unsafe.Sizeof(etype)), &n); err != nil {
		return false, err
	}
	return elev != 0 || etype == tokenElevationTypeFull, nil
}

// enableLaunchPrivileges enables the privileges needed to create a process
// with another user's token: SeAssignPrimaryTokenPrivilege and
// SeIncreaseQuotaPrivilege for CreateProcessAsUser, SeImpersonatePrivilege for
// CreateProcessWithTokenW.
func enableLaunchPrivileges() error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("open own token: %w", err)
	}
	defer tok.Close()
	var firstErr error
	for _, name := range []string{"SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege", "SeImpersonatePrivilege"} {
		luid, err := lookupPrivilege(name)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", name, err)
			}
			continue
		}
		tp := windows.Tokenprivileges{
			PrivilegeCount: 1,
			Privileges:     [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}},
		}
		if err := windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("enable %s: %w", name, err)
			}
		}
	}
	return firstErr
}

// launchWithTokenFromProcess duplicates the primary token of launcherPID,
// builds the user environment block and starts exePath on winsta0\Default.
// CreateProcessAsUser creates the process in the token's session and is tried
// first (it works for LocalSystem, which holds SeAssignPrimaryTokenPrivilege).
// Elevated Administrators do not hold that privilege, so when the caller is
// already in targetSession, CreateProcessWithTokenW with LOGON_WITH_PROFILE
// is used instead (it always creates in the caller's session, which is the
// console session in that case). The child process handles are closed without
// terminating the child.
func launchWithTokenFromProcess(launcherPID, targetSession uint32, exePath string, args []string) (uint32, error) {
	privErr := enableLaunchPrivileges()
	callerSession, sessErr := currentSessionID()
	if sessErr != nil {
		return 0, sessErr
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, launcherPID)
	if err != nil {
		return 0, fmt.Errorf("open launcher process %d: %w", launcherPID, err)
	}
	defer windows.CloseHandle(proc)
	var srcTok windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &srcTok); err != nil {
		return 0, fmt.Errorf("open token of process %d: %w", launcherPID, err)
	}
	defer srcTok.Close()
	var primary windows.Token
	if err := windows.DuplicateTokenEx(srcTok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &primary); err != nil {
		return 0, fmt.Errorf("duplicate token of process %d: %w", launcherPID, err)
	}
	defer primary.Close()
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, primary, false); err != nil {
		return 0, fmt.Errorf("create environment block: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env)

	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return 0, err
	}
	exePtr, err := windows.UTF16PtrFromString(absExe)
	if err != nil {
		return 0, err
	}
	cmdLine := syscall.EscapeArg(absExe)
	for _, a := range args {
		cmdLine += " " + syscall.EscapeArg(a)
	}
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 0, err
	}
	deskPtr, err := windows.UTF16PtrFromString(`winsta0\Default`)
	if err != nil {
		return 0, err
	}
	dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(absExe))
	if err != nil {
		return 0, err
	}
	si := windows.StartupInfo{
		Cb:         uint32(unsafe.Sizeof(windows.StartupInfo{})),
		Desktop:    deskPtr,
		Flags:      windows.STARTF_USESHOWWINDOW,
		ShowWindow: windows.SW_HIDE,
	}
	// CREATE_NO_WINDOW keeps a console subsystem child (for example a tray exe
	// built without -H=windowsgui) from allocating a console window; the tray
	// itself is a GUI subsystem binary.
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP)
	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(primary, exePtr, cmdPtr, nil, nil, false, flags, env, dirPtr, &si, &pi)
	if err != nil {
		if callerSession != targetSession {
			return 0, fmt.Errorf("CreateProcessAsUser: %w (caller session %d differs from console session %d; CreateProcessWithTokenW always creates in the caller session)", err, callerSession, targetSession)
		}
		if err2 := createProcessWithTokenW(primary, logonWithProfile, exePtr, cmdPtr, flags, env, dirPtr, &si, &pi); err2 != nil {
			return 0, fmt.Errorf("CreateProcessAsUser: %v; CreateProcessWithTokenW: %v; privileges: %v", err, err2, privErr)
		}
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return pi.ProcessId, nil
}

// launchViaInteractiveTask registers and starts a one-shot interactive
// Limited scheduled task for the console user, which runs exePath in that
// user's session with the non-elevated token, then removes the task again.
func launchViaInteractiveTask(sessionID uint32, account, exePath string, args []string) (uint32, error) {
	if account == "" {
		var err error
		account, err = sessionUserAccount(sessionID)
		if err != nil {
			return 0, err
		}
		if account == "" {
			return 0, fmt.Errorf("no user logged on to session %d", sessionID)
		}
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return 0, err
	}
	taskName := fmt.Sprintf("LanInputTrayLaunch-%d-%d", os.Getpid(), time.Now().UnixNano())
	script := BuildInteractiveTaskScript(taskName, account, absExe, args)
	psExe := "powershell.exe"
	if sysDir, err := windows.GetSystemDirectory(); err == nil {
		candidate := filepath.Join(sysDir, "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(candidate); err == nil {
			psExe = candidate
		}
	}
	cmd := hiddenPowerShellCommand(psExe, script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("run interactive scheduled task: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return waitForSessionProcess(sessionID, filepath.Base(absExe), 10*time.Second), nil
}

// hiddenPowerShellCommand builds a PowerShell invocation whose console window
// is suppressed. The install process is a console-subsystem binary, so without
// CREATE_NO_WINDOW and HideWindow the child powershell.exe would flash a black
// console window while the scheduled-task fallback runs.
func hiddenPowerShellCommand(psExe, script string) *exec.Cmd {
	cmd := exec.Command(psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	return cmd
}

// waitForSessionProcess polls sessionID for a process named exeName until
// timeout and returns its PID (0 when it never appeared, for example because
// the process exited quickly).
func waitForSessionProcess(sessionID uint32, exeName string, timeout time.Duration) uint32 {
	deadline := time.Now().Add(timeout)
	for {
		if procs, err := sessionProcesses(sessionID); err == nil {
			for _, p := range procs {
				if strings.EqualFold(p.Name, exeName) {
					return p.PID
				}
			}
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func createProcessWithTokenW(token windows.Token, logonFlags uint32, appName, cmdLine *uint16, flags uint32, env *uint16, currentDir *uint16, si *windows.StartupInfo, pi *windows.ProcessInformation) error {
	var envPtr uintptr
	if env != nil {
		envPtr = uintptr(unsafe.Pointer(env))
	}
	r, _, callErr := procCreateProcessWithTokenW.Call(
		uintptr(token), uintptr(logonFlags),
		uintptr(unsafe.Pointer(appName)), uintptr(unsafe.Pointer(cmdLine)),
		uintptr(flags), envPtr,
		uintptr(unsafe.Pointer(currentDir)),
		uintptr(unsafe.Pointer(si)), uintptr(unsafe.Pointer(pi)),
	)
	if r == 0 {
		return callErr
	}
	return nil
}
