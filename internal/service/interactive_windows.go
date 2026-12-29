//go:build windows

package service

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"laninput/internal/clipboard"
	"laninput/internal/discovery"
	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
	"laninput/internal/trust"
	"laninput/internal/wininject"
)

// InteractiveOptions configures the foreground test mode.
type InteractiveOptions struct {
	Host         string
	Port         int
	AllowPairing bool
	MetaAsCtrl   bool
	DataDir      string
	LogPath      string
}

// RunInteractive runs the receiver in the current user session with a local
// SendInput injector. It is meant for development and testing: it can control
// ordinary desktop windows but not the logon screen or secure desktops. An
// operator must approve pairing requests at the console prompt.
func RunInteractive(opts InteractiveOptions) error {
	if opts.DataDir == "" {
		opts.DataDir = DefaultInteractiveDir()
	}
	if opts.Host == "" {
		opts.Host = "0.0.0.0"
	}
	if opts.Port == 0 {
		opts.Port = protocol.DefaultPort
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	cfg, err := LoadConfig(opts.DataDir)
	if err != nil {
		return err
	}
	logPath := opts.LogPath
	if logPath == "" {
		logPath = filepath.Join(opts.DataDir, "interactive.log")
	}
	log, err := logging.New(logPath, nil)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	log.SetMirror(os.Stdout)
	defer log.Close()

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "Windows PC"
	}
	id, err := identity.LoadOrCreate(filepath.Join(opts.DataDir, "identity.json"), hostname)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	peers, err := trust.Load(filepath.Join(opts.DataDir, "peers.json"))
	if err != nil {
		return fmt.Errorf("trust store: %w", err)
	}
	inj, err := wininject.New(wininject.Config{MetaAsCtrl: opts.MetaAsCtrl, Logf: log.Infof})
	if err != nil {
		return fmt.Errorf("injector: %w", err)
	}
	defer inj.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	srv := receiver.New(id, peers, inj, receiver.Config{
		Host:             opts.Host,
		Port:             opts.Port,
		AllowPairing:     opts.AllowPairing,
		HeartbeatMS:      cfg.HeartbeatMS,
		HeartbeatTimeout: 12 * time.Second,
		Clipboard:        clipboard.New(),
		Topology:         wininject.Topology,
	}, log)
	if err := srv.Start(ctx); err != nil {
		return fmt.Errorf("receiver: %w", err)
	}
	defer srv.Close()

	// Discover the actually bound port (supports -port -1 for an ephemeral one).
	port := opts.Port
	if _, pstr, err := net.SplitHostPort(srv.Addr()); err == nil {
		if p, err := strconv.Atoi(pstr); err == nil {
			port = p
		}
	}
	dev := id.DeviceInfo(protocol.RoleReceiver)
	disc := discovery.Start(ctx, discovery.Options{
		Instance:    hostname,
		DeviceID:    dev.DeviceID,
		Fingerprint: id.Fingerprint(),
		Role:        protocol.RoleReceiver,
		Port:        port,
		Log:         log,
		OnFound:     func(discovery.Device) {},
	})
	defer disc.Stop()

	fmt.Println()
	fmt.Println("LanInput interactive receiver (development mode)")
	fmt.Printf("  device:      %s (%s)\n", dev.Name, dev.DeviceID)
	fmt.Printf("  fingerprint: %s\n", identity.FormatFingerprint(id.Fingerprint()))
	fmt.Printf("  listening:   %s (mDNS port %d)\n", srv.Addr(), port)
	fmt.Printf("  data dir:    %s\n", opts.DataDir)
	fmt.Printf("  log file:    %s\n", logPath)
	fmt.Println("  NOTE: interactive mode cannot inject on the logon screen or UAC secure desktops.")
	fmt.Println("        For pre-logon control install the service (lan-input-service install).")
	fmt.Printf("  NOTE: interactive data dir differs from the service (%s); after switching\n", DefaultDataDir())
	fmt.Println("        between modes, remove the device on macOS and pair again.")
	if !opts.AllowPairing {
		fmt.Println("  pairing is disabled (-allow-pairing=false); trusted peers can still connect.")
	}
	fmt.Println("Press Ctrl+C to stop.")
	_ = dev

	go promptPairingLoop(ctx, srv, log)
	<-ctx.Done()
	fmt.Println("\nshutting down...")
	return nil
}

// promptPairingLoop waits for pending pairing requests and asks the console
// operator to approve or reject each one. The verification code shown here
// must match the code displayed on the macOS sender.
func promptPairingLoop(ctx context.Context, srv *receiver.Server, log *logging.Logger) {
	reader := bufio.NewReader(os.Stdin)
	seen := make(map[string]bool)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			st := srv.Status()
			for _, p := range st.Pending {
				if seen[p.ID] {
					continue
				}
				seen[p.ID] = true
				fmt.Printf("\n=== PAIRING REQUEST ===\n  from:        %s (%s)\n  address:     %s\n  fingerprint: %s\n  request id:  %s\n\n  Verification code: %s\n\n", p.PeerName, p.PeerDeviceID, p.PeerAddr, identity.FormatFingerprint(p.PeerFingerprint), p.ID, p.Code)
				fmt.Print("Approve this device? Type y to approve, anything else rejects: ")
				line, err := reader.ReadString('\n')
				answer := strings.ToLower(strings.TrimSpace(line))
				approve := err == nil && (answer == "y" || answer == "yes")
				if err != nil {
					log.Warnf("console input unavailable (%v); rejecting pairing request %s", err, p.ID)
				}
				if e := srv.ApprovePairing(p.ID, approve); e != nil {
					log.Warnf("pairing decision for %s: %v", p.ID, e)
				} else if approve {
					log.Infof("pairing %s approved at console", p.ID)
				} else {
					log.Infof("pairing %s rejected at console", p.ID)
				}
			}
			if len(seen) > 64 {
				fresh := make(map[string]bool, len(st.Pending))
				for _, p := range st.Pending {
					fresh[p.ID] = seen[p.ID]
				}
				seen = fresh
			}
		}
	}
}
