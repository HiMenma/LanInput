package service

import (
	"strings"
	"testing"
)

func TestDecideTrayLaunch(t *testing.T) {
	cases := []struct {
		name          string
		sessionValid  bool
		userLoggedIn  bool
		runningPID    uint32
		want          TrayLaunchAction
		noteContains  string
		noteForbidden string
	}{
		{"no active session", false, false, 0, TrayLaunchActionNoSession, "next logon", "already running"},
		{"session without logged-in user", true, false, 0, TrayLaunchActionNoSession, "next logon", "already running"},
		{"start when idle", true, true, 0, TrayLaunchActionStart, "", "next logon"},
		{"already running", true, true, 4321, TrayLaunchActionAlreadyRunning, "tray companion already running (pid 4321)", "next logon"},
		{"no user wins over stale pid", true, false, 77, TrayLaunchActionNoSession, "next logon", "already running"},
	}
	for _, tc := range cases {
		got, note := DecideTrayLaunch(tc.sessionValid, tc.userLoggedIn, tc.runningPID)
		if got != tc.want {
			t.Fatalf("%s: action = %v, want %v", tc.name, got, tc.want)
		}
		if tc.noteContains != "" && !strings.Contains(note, tc.noteContains) {
			t.Fatalf("%s: note = %q, want contains %q", tc.name, note, tc.noteContains)
		}
		if tc.noteForbidden != "" && strings.Contains(note, tc.noteForbidden) {
			t.Fatalf("%s: note = %q, must not contain %q", tc.name, note, tc.noteForbidden)
		}
	}
}

func TestFindRunningTray(t *testing.T) {
	procs := []ProcessCandidate{
		{Name: "explorer.exe", PID: 100, SessionID: 1},
		{Name: "lan-input-tray.exe", PID: 200, SessionID: 2},
		{Name: "LAN-INPUT-TRAY.EXE", PID: 300, SessionID: 1},
	}
	if pid, ok := FindRunningTray(procs, 1); !ok || pid != 300 {
		t.Fatalf("FindRunningTray(session 1) = %d, %v; want 300, true", pid, ok)
	}
	if pid, ok := FindRunningTray(procs, 2); !ok || pid != 200 {
		t.Fatalf("FindRunningTray(session 2) = %d, %v; want 200, true", pid, ok)
	}
	if pid, ok := FindRunningTray(procs, 3); ok || pid != 0 {
		t.Fatalf("FindRunningTray(session 3) = %d, %v; want 0, false", pid, ok)
	}
	if pid, ok := FindRunningTray(nil, 1); ok || pid != 0 {
		t.Fatalf("FindRunningTray(nil) = %d, %v", pid, ok)
	}
}

func TestSelectNonElevatedProcess(t *testing.T) {
	procs := []ProcessCandidate{
		{Name: "svchost.exe", PID: 10, SessionID: 1},
		{Name: "explorer.exe", PID: 20, SessionID: 0}, // other session
		{Name: "explorer.exe", PID: 30, SessionID: 1},
		{Name: "notepad.exe", PID: 40, SessionID: 1},
		{Name: "explorer.exe", PID: 50, SessionID: 1},
	}

	// explorer.exe in the target session is preferred, even when a
	// non-explorer process is also usable.
	usable := func(c ProcessCandidate) bool { return c.PID == 30 || c.PID == 40 }
	got, ok := SelectNonElevatedProcess(procs, 1, usable)
	if !ok || got.PID != 30 {
		t.Fatalf("select with explorer usable = %+v, %v; want pid 30", got, ok)
	}

	// Elevated explorer (pid 30) and the other explorer (pid 50) are rejected;
	// the usable non-explorer process is the fallback.
	usable = func(c ProcessCandidate) bool { return c.PID == 40 }
	got, ok = SelectNonElevatedProcess(procs, 1, usable)
	if !ok || got.PID != 40 {
		t.Fatalf("select fallback = %+v, %v; want pid 40", got, ok)
	}

	// A later usable explorer still wins over an earlier fallback.
	usable = func(c ProcessCandidate) bool { return c.PID == 40 || c.PID == 50 }
	procs2 := []ProcessCandidate{
		{Name: "notepad.exe", PID: 40, SessionID: 1},
		{Name: "explorer.exe", PID: 50, SessionID: 1},
	}
	got, ok = SelectNonElevatedProcess(procs2, 1, usable)
	if !ok || got.PID != 50 {
		t.Fatalf("select later explorer = %+v, %v; want pid 50", got, ok)
	}

	// Nothing usable in the target session.
	if got, ok := SelectNonElevatedProcess(procs, 1, func(ProcessCandidate) bool { return false }); ok {
		t.Fatalf("select with nothing usable = %+v, %v", got, ok)
	}
	if _, ok := SelectNonElevatedProcess(procs, 1, nil); ok {
		t.Fatal("nil usable func must return false")
	}
	// Candidates from other sessions are never selected.
	onlyOther := []ProcessCandidate{{Name: "explorer.exe", PID: 20, SessionID: 0}}
	if got, ok := SelectNonElevatedProcess(onlyOther, 1, func(ProcessCandidate) bool { return true }); ok {
		t.Fatalf("selected other-session process: %+v", got)
	}
}

func TestBuildInteractiveTaskScript(t *testing.T) {
	script := BuildInteractiveTaskScript(
		"LanInputTrayLaunch-1-2",
		`REVISION-PC\Menma`,
		`C:\Program Files\LanInput\lan-input-tray.exe`,
		nil,
	)
	for _, want := range []string{
		"$name = 'LanInputTrayLaunch-1-2'",
		`New-ScheduledTaskAction -Execute 'C:\Program Files\LanInput\lan-input-tray.exe'`,
		`New-ScheduledTaskPrincipal -UserId 'REVISION-PC\Menma' -LogonType Interactive -RunLevel Limited`,
		"Register-ScheduledTask -TaskName $name",
		"Start-ScheduledTask -TaskName $name",
		"Unregister-ScheduledTask -TaskName $name -Confirm:$false",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "-Argument") {
		t.Fatalf("script without args must not pass -Argument:\n%s", script)
	}

	script = BuildInteractiveTaskScript(
		"Task's Name",
		`DOMAIN\O'Brien`,
		`C:\Program Files\LanInput\lan-input-tray.exe`,
		[]string{`C:\Logs\a b.log`, `plain`},
	)
	if !strings.Contains(script, `-Argument '"C:\Logs\a b.log" plain'`) {
		t.Fatalf("script args quoting wrong:\n%s", script)
	}
	if !strings.Contains(script, `$name = 'Task''s Name'`) || !strings.Contains(script, `-UserId 'DOMAIN\O''Brien'`) {
		t.Fatalf("single quotes not escaped:\n%s", script)
	}
}
