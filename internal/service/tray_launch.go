package service

import (
	"fmt"
	"strings"
)

// ProcessCandidate is a minimal process description used to decide whether
// the tray companion is already running and which process can provide a
// non-elevated token for the active console user.
type ProcessCandidate struct {
	Name      string
	PID       uint32
	SessionID uint32
}

// TrayLaunchAction is the decision made before launching the tray companion
// at the end of install.
type TrayLaunchAction int

const (
	TrayLaunchActionStart TrayLaunchAction = iota
	TrayLaunchActionAlreadyRunning
	TrayLaunchActionNoSession
)

// DecideTrayLaunch decides whether install should start the tray companion in
// the active console session. sessionValid is false when there is no active
// console session (for example the logon screen); userLoggedIn is false when
// nobody is logged on to that session; runningPID is the PID of an existing
// lan-input-tray.exe in that session (0 when none).
func DecideTrayLaunch(sessionValid, userLoggedIn bool, runningPID uint32) (TrayLaunchAction, string) {
	if !sessionValid || !userLoggedIn {
		return TrayLaunchActionNoSession, "no active console session; tray companion will start at next logon"
	}
	if runningPID != 0 {
		return TrayLaunchActionAlreadyRunning, fmt.Sprintf("tray companion already running (pid %d)", runningPID)
	}
	return TrayLaunchActionStart, ""
}

// FindRunningTray returns the PID of a lan-input-tray.exe process in
// sessionID, if any.
func FindRunningTray(procs []ProcessCandidate, sessionID uint32) (uint32, bool) {
	for _, p := range procs {
		if p.SessionID == sessionID && strings.EqualFold(p.Name, TrayExeName) {
			return p.PID, true
		}
	}
	return 0, false
}

// SelectNonElevatedProcess chooses a process in sessionID whose token may be
// duplicated to launch the tray companion as the logged-in user. usable
// reports whether a candidate belongs to the target user and has a
// non-elevated primary token; explorer.exe is preferred because it is the
// interactive shell of that user, with any other usable process as fallback.
func SelectNonElevatedProcess(procs []ProcessCandidate, sessionID uint32, usable func(ProcessCandidate) bool) (ProcessCandidate, bool) {
	if usable == nil {
		return ProcessCandidate{}, false
	}
	var fallback ProcessCandidate
	haveFallback := false
	for _, p := range procs {
		if p.SessionID != sessionID {
			continue
		}
		if !usable(p) {
			continue
		}
		if strings.EqualFold(p.Name, "explorer.exe") {
			return p, true
		}
		if !haveFallback {
			fallback = p
			haveFallback = true
		}
	}
	if haveFallback {
		return fallback, true
	}
	return ProcessCandidate{}, false
}

// BuildInteractiveTaskScript returns a PowerShell script that registers a
// one-shot scheduled task for account with LogonType Interactive and RunLevel
// Limited (so the process starts in that user's interactive session with the
// logged-in user's non-elevated token), starts it, and unregisters the task
// again. It is the fallback used when the caller cannot create a process in
// the console session directly (for example an elevated Administrator in
// Session 0 lacks SeAssignPrimaryTokenPrivilege for CreateProcessAsUser and
// CreateProcessWithTokenW always creates in the caller's session).
func BuildInteractiveTaskScript(taskName, account, exePath string, args []string) string {
	argParts := make([]string, 0, len(args))
	for _, a := range args {
		argParts = append(argParts, quoteTaskArgument(a))
	}
	action := "-Execute " + psSingleQuote(exePath)
	if argLine := strings.Join(argParts, " "); argLine != "" {
		action += " -Argument " + psSingleQuote(argLine)
	}
	return strings.Join([]string{
		"$ErrorActionPreference = 'Stop'",
		"$name = " + psSingleQuote(taskName),
		"$action = New-ScheduledTaskAction " + action,
		"$principal = New-ScheduledTaskPrincipal -UserId " + psSingleQuote(account) + " -LogonType Interactive -RunLevel Limited",
		"Register-ScheduledTask -TaskName $name -Action $action -Principal $principal -Force | Out-Null",
		"try {",
		"  Start-ScheduledTask -TaskName $name",
		"  $deadline = (Get-Date).AddSeconds(10)",
		"  do {",
		"    Start-Sleep -Milliseconds 200",
		"    $running = (Get-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue).State -eq 'Running'",
		"  } while (-not $running -and (Get-Date) -lt $deadline)",
		"} finally {",
		"  Unregister-ScheduledTask -TaskName $name -Confirm:$false -ErrorAction SilentlyContinue",
		"}",
	}, "\n")
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func quoteTaskArgument(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}
