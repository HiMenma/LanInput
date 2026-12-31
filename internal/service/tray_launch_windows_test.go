//go:build windows

package service

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHiddenPowerShellCommand(t *testing.T) {
	psExe := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	script := "$ErrorActionPreference = 'Stop'"
	cmd := hiddenPowerShellCommand(psExe, script)

	if cmd.Path == "" || !strings.EqualFold(cmd.Args[0], psExe) {
		t.Fatalf("Path = %q, Args[0] = %q; want %q", cmd.Path, cmd.Args[0], psExe)
	}
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr is nil; the child PowerShell would flash a console window")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("SysProcAttr.HideWindow = false, want true")
	}
	if cmd.SysProcAttr.CreationFlags&uint32(windows.CREATE_NO_WINDOW) == 0 {
		t.Fatalf("SysProcAttr.CreationFlags = %#x, want CREATE_NO_WINDOW (%#x)", cmd.SysProcAttr.CreationFlags, uint32(windows.CREATE_NO_WINDOW))
	}
	if got := cmd.Args[len(cmd.Args)-1]; got != script {
		t.Fatalf("last arg = %q, want script %q", got, script)
	}
}
