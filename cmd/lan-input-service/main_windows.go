//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows/svc"

	"laninput/internal/identity"
	"laninput/internal/receiver"
	"laninput/internal/service"
)

func usage() {
	fmt.Fprint(os.Stderr, `LanInput Windows receiver

Usage:
  lan-input-service install [-tray <path>]   Single install entry (Administrator): register/update the
                                            auto-start LocalSystem service, apply the least-privilege service
                                            DACL (interactive users may start it only) and failure recovery,
                                            repair lan-input-tray.exe ACL (BUILTIN\Users RX), copy -tray <path>
                                            next to this exe when given, write the per-user Run key that starts
                                            the tray at logon, and start the service
  lan-input-service uninstall               Stop and remove the service, remove the tray logon autostart,
                                            stop running tray processes and clear the service state marker
                                            (Administrator; keeps %ProgramData%\LanInput)
  lan-input-service start                   Start the service (Administrator; also clears the clean-stop marker)
  lan-input-service stop                    Stop the service and mark it deliberately stopped so the tray
                                            watchdog does not restart it (Administrator)
  lan-input-service status                  Show SCM service state and the tray logon autostart entry

  lan-input-service ctl status              Show receiver, session and agent status
  lan-input-service ctl pairings            List pending pairing requests and verification codes
  lan-input-service ctl approve <id>        Approve a pending pairing request
  lan-input-service ctl reject <id>         Reject a pending pairing request
  lan-input-service ctl pause               Pause input injection and release held keys
  lan-input-service ctl resume              Resume input injection (sender must re-activate)
  lan-input-service ctl allow-pairing on|off  Enable or disable new pairing requests
  (ctl commands require an elevated Administrator prompt because the control pipe is admin-only)

  lan-input-service pair list                 List pending pairing requests and 6-digit codes
  lan-input-service pair approve <id>         Approve a pending pairing request
  lan-input-service pair reject <id>          Reject a pending pairing request
  (pair commands run as the current console user without Administrator rights; the pairing
   pipe ACL allows only that user and SYSTEM and rejects remote clients. They cannot pause
   or resume input injection or change pairing acceptance.)

  lan-input-tray.exe                          Tray companion (normal user): starts at logon via the
                                              HKCU\Software\Microsoft\Windows\CurrentVersion\Run entry
                                              LanInputTray, watches the SCM service state and starts the
                                              service when it is stopped (not when manually stopped or
                                              when input injection is merely paused). Shows status, pairing
                                              approval window, pause/resume input and allow-pairing switch
                                              over the local ACL-protected companion pipe
                                              \\.\pipe\laninput-companion

  lan-input-service interactive [flags]     Foreground receiver for development and testing
      -host 0.0.0.0   -port 42051   -allow-pairing=true   -meta-as-ctrl=true
      -data-dir <dir> -log <file>

  lan-input-service agent -pipe <name> -token <token> [-log <file>] [-meta-as-ctrl=true]
                                            Internal helper launched by the service inside the console session

The service data directory is %ProgramData%\LanInput (identity.json, peers.json, config.json, service.log, agent.log).
`)
}

func main() {
	// Started by the Service Control Manager.
	if isSvc, err := svc.IsWindowsService(); err == nil && isSvc {
		if err := service.RunService(); err != nil {
			fmt.Fprintln(os.Stderr, "service error:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := strings.ToLower(os.Args[1])
	args := os.Args[2:]
	var err error
	switch cmd {
	case "install":
		fs := flag.NewFlagSet("install", flag.ContinueOnError)
		tray := fs.String("tray", "", "path to lan-input-tray.exe to copy next to lan-input-service.exe")
		if e := fs.Parse(args); e != nil {
			err = e
			break
		}
		exe, e := os.Executable()
		if e != nil {
			err = e
			break
		}
		if abs, e := filepath.Abs(exe); e == nil {
			exe = abs
		}
		var rep service.InstallReport
		rep, err = service.InstallLanInput(service.InstallOptions{ServiceExe: exe, TraySource: *tray})
		printReport(rep)
		if err == nil {
			fmt.Println("LanInput installed.")
		}
	case "uninstall":
		var rep service.InstallReport
		rep, err = service.UninstallLanInput()
		printReport(rep)
		if err == nil {
			fmt.Println("LanInput uninstalled.")
		}
	case "start":
		err = service.StartService()
		if err == nil {
			fmt.Printf("Service %s started.\n", service.ServiceName)
		}
	case "stop":
		err = service.StopService()
		if err == nil {
			fmt.Printf("Service %s stopped.\n", service.ServiceName)
		}
	case "status":
		var lines []string
		lines, err = service.LanInputStatus()
		if err == nil {
			for _, ln := range lines {
				fmt.Println(ln)
			}
		}
	case "ctl":
		err = runCtl(args)
	case "pair":
		err = runPair(args)
	case "interactive":
		err = runInteractive(args)
	case "agent":
		err = runAgent(args)
	case "help", "-h", "--help", "/?":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func printReport(rep service.InstallReport) {
	for _, ln := range rep.Lines {
		fmt.Println(ln)
	}
	for _, w := range rep.Warnings {
		fmt.Println("warning:", w)
	}
}

func runCtl(args []string) error {
	if len(args) == 0 {
		return errors.New("ctl: missing operation (status, pairings, approve, reject, pause, resume, allow-pairing)")
	}
	op := strings.ToLower(args[0])
	req := service.ControlRequest{Op: op}
	switch op {
	case "status", "pairings", "pause", "resume":
	case "approve", "reject":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return fmt.Errorf("ctl %s: request id is required", op)
		}
		req.ID = args[1]
	case "allow-pairing":
		if len(args) < 2 {
			return errors.New("ctl allow-pairing: expected 'on' or 'off'")
		}
		switch strings.ToLower(args[1]) {
		case "on", "true", "1", "yes":
			req.Enabled = true
		case "off", "false", "0", "no":
			req.Enabled = false
		default:
			return errors.New("ctl allow-pairing: expected 'on' or 'off'")
		}
	default:
		return fmt.Errorf("ctl: unknown operation %q", args[0])
	}
	resp, err := service.SendControl(req, 5*time.Second)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s failed: %s", op, resp.Error)
	}
	switch op {
	case "status":
		printStatus(resp.Status)
	case "pairings":
		printPairings(resp.Status)
	default:
		if resp.Message != "" {
			fmt.Println(resp.Message)
		}
	}
	return nil
}

func printStatus(st *receiver.Status) {
	if st == nil {
		fmt.Println("no status returned")
		return
	}
	fmt.Printf("receiver : running=%v listen=%s allowPairing=%v acceptInput=%v trustedPeers=%d eventsInjected=%d\n",
		st.Running, st.ListenAddr, st.AllowPairing, st.AcceptInput, st.TrustedPeers, st.EventsInjected)
	if st.LastError != "" {
		fmt.Printf("lastError: %s\n", st.LastError)
	}
	fmt.Printf("pending  : %d pairing request(s)\n", len(st.Pending))
	if st.Session == nil {
		fmt.Println("session  : none")
		return
	}
	s := st.Session
	fmt.Printf("session  : %s peer=%q id=%s\n", s.SessionID, s.PeerName, s.PeerDeviceID)
	fmt.Printf("           fingerprint=%s addr=%s connectedAt=%s\n", identity.FormatFingerprint(s.PeerFingerprint), s.Addr, s.ConnectedAt.Format(time.RFC3339))
	fmt.Printf("           controlActive=%v events=%d lastSeq=%d gaps=%d\n", s.ControlActive, s.EventsInjected, s.LastSeq, s.SequenceGaps)
}

func runPair(args []string) error {
	if len(args) == 0 {
		return errors.New("pair: missing operation (list, approve, reject)")
	}
	op := strings.ToLower(args[0])
	req := service.PairingControlRequest{}
	switch op {
	case "list", "pairings":
		req.Op = "pairings"
	case "approve", "reject":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return fmt.Errorf("pair %s: request id is required", op)
		}
		req.Op = op
		req.ID = args[1]
	default:
		return fmt.Errorf("pair: unknown operation %q", args[0])
	}
	resp, err := service.SendPairingControl(req, 5*time.Second)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s failed: %s", op, resp.Error)
	}
	if req.Op == "pairings" {
		printPendingPairings(resp.Pending, "lan-input-service pair")
	} else if resp.Message != "" {
		fmt.Println(resp.Message)
	}
	return nil
}

func printPairings(st *receiver.Status) {
	if st == nil {
		fmt.Println("no pending pairing requests")
		return
	}
	printPendingPairings(st.Pending, "lan-input-service ctl")
}

func printPendingPairings(pending []receiver.PairingRequest, cmdPrefix string) {
	if len(pending) == 0 {
		fmt.Println("no pending pairing requests")
		return
	}
	for _, p := range pending {
		fmt.Printf("request : %s\n  peer  : %s (%s) from %s\n  fp    : %s\n  code  : %s\n  expires: %s\n",
			p.ID, p.PeerName, p.PeerDeviceID, p.PeerAddr, identity.FormatFingerprint(p.PeerFingerprint), p.Code, p.ExpiresAt.Format(time.RFC3339))
	}
	fmt.Println("Compare the code with the code shown on the macOS sender, then run:")
	fmt.Printf("  %s approve <request-id>   (or: %s reject <request-id>)\n", cmdPrefix, cmdPrefix)
}

func runInteractive(args []string) error {
	fs := flag.NewFlagSet("interactive", flag.ContinueOnError)
	host := fs.String("host", "0.0.0.0", "listen address")
	port := fs.Int("port", 0, "TCP port (0 = default 42051, -1 = ephemeral)")
	allowPairing := fs.Bool("allow-pairing", true, "accept new pairing requests (approved at the console prompt)")
	metaAsCtrl := fs.Bool("meta-as-ctrl", true, "map macOS Command to Windows Control")
	dataDir := fs.String("data-dir", "", "data directory (default %LOCALAPPDATA%\\LanInput\\interactive)")
	logPath := fs.String("log", "", "log file path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return service.RunInteractive(service.InteractiveOptions{
		Host:         *host,
		Port:         *port,
		AllowPairing: *allowPairing,
		MetaAsCtrl:   *metaAsCtrl,
		DataDir:      *dataDir,
		LogPath:      *logPath,
	})
}

func runAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	pipe := fs.String("pipe", "", "agent pipe name")
	token := fs.String("token", "", "per-launch authentication token")
	logPath := fs.String("log", "", "log file path")
	metaAsCtrl := fs.Bool("meta-as-ctrl", true, "map Command to Control")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pipe == "" || *token == "" {
		return errors.New("agent: -pipe and -token are required (normally launched by the service)")
	}
	return service.RunAgent(*pipe, *token, *logPath, *metaAsCtrl)
}
