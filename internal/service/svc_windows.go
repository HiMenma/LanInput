//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/Microsoft/go-winio"

	"laninput/internal/discovery"
	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/protocol"
	"laninput/internal/receiver"
	"laninput/internal/secure"
	"laninput/internal/trust"
)

// ServiceName is the Windows SCM service name.
const ServiceName = "LanInputService"

const (
	waitObject0 = 0
	waitTimeout = 0x102
	sessionNone = 0xFFFFFFFF
)

// DefaultDataDir is the machine-wide data directory used by the service
// (LocalSystem). It holds the identity key, trust store, config and logs.
func DefaultDataDir() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "LanInput")
}

// DefaultInteractiveDir is the per-user data directory for interactive mode,
// kept separate from the service trust store.
func DefaultInteractiveDir() string {
	la := os.Getenv("LOCALAPPDATA")
	if la == "" {
		return filepath.Join(DefaultDataDir(), "interactive")
	}
	return filepath.Join(la, "LanInput", "interactive")
}

// RunService connects to the Service Control Manager and blocks while the
// service runs. It must be called only when started by the SCM.
func RunService() error {
	return svc.Run(ServiceName, &serviceHandler{})
}

type serviceHandler struct{}

func (h *serviceHandler) Execute(args []string, r <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dataDir := DefaultDataDir()
	sup := NewSupervisor(dataDir)
	errCh := make(chan error, 1)
	go func() { errCh <- sup.Run(ctx) }()

	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case <-errCh:
				case <-time.After(10 * time.Second):
				}
				return false, 0
			default:
				status <- c.CurrentStatus
			}
		case err := <-errCh:
			if err != nil && sup.log != nil {
				sup.log.Errorf("supervisor stopped: %v", err)
			}
			return false, 1
		}
	}
}

// Supervisor owns the Session 0 receiver and the per-session input agent.
type Supervisor struct {
	dataDir string
	cfg     Config
	log     *logging.Logger
	hub     *AgentHub

	mu            sync.Mutex
	proc          windows.Handle
	procPID       uint32
	procSession   uint32
	startedAt     time.Time
	lastLaunchErr string
	launchPath    string
}

// NewSupervisor creates a supervisor for dataDir. Run loads the config and
// logging.
func NewSupervisor(dataDir string) *Supervisor {
	return &Supervisor{dataDir: dataDir}
}

func (s *Supervisor) setLog(l *logging.Logger) { s.log = l }

// Run starts the receiver, discovery, control pipe and agent supervisor, and
// blocks until ctx is cancelled or a fatal startup error occurs.
func (s *Supervisor) Run(ctx context.Context) error {
	if err := os.MkdirAll(s.dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	cfg, err := LoadConfig(s.dataDir)
	if err != nil {
		return err
	}
	s.cfg = cfg
	log, err := logging.New(filepath.Join(s.dataDir, "service.log"), nil)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	s.log = log
	defer log.Close()
	s.setLog(log)
	defer log.Infof("lan-input service stopped")

	log.Infof("lan-input service %s starting: listen %s:%d data=%s", protocol.AppVersion, cfg.Host, cfg.Port, s.dataDir)
	log.Infof("config: allowPairing=%v acceptOnStart=%v heartbeat=%dms metaAsCtrl=%v", cfg.AllowPairing, cfg.AcceptOnStart, cfg.HeartbeatMS, cfg.MetaAsCtrl)
	enableServicePrivileges(log)

	hostname, _ := os.Hostname()
	if cfg.DeviceName != "" {
		hostname = cfg.DeviceName
	}
	if hostname == "" {
		hostname = "Windows PC"
	}
	id, err := identity.LoadOrCreate(filepath.Join(s.dataDir, "identity.json"), hostname)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	peers, err := trust.Load(filepath.Join(s.dataDir, "peers.json"))
	if err != nil {
		return fmt.Errorf("trust store: %w", err)
	}
	dev := id.DeviceInfo(protocol.RoleReceiver)
	log.Infof("device %q id=%s fingerprint=%s trustedPeers=%d", dev.Name, dev.DeviceID, identity.FormatFingerprint(id.Fingerprint()), len(peers.List()))

	s.hub = NewAgentHub(log)
	defer s.hub.Close()
	logPath := filepath.Join(s.dataDir, "agent.log")

	// Agent pipe: only SYSTEM and Administrators can connect; each agent also
	// authenticates with the per-launch random token in AgentInit.
	agentLn, err := winio.ListenPipe(AgentPipeName, &winio.PipeConfig{SecurityDescriptor: PipeSDDL})
	if err != nil {
		return fmt.Errorf("listen agent pipe: %w", err)
	}
	defer agentLn.Close()
	go func() {
		for {
			conn, err := agentLn.Accept()
			if err != nil {
				return
			}
			go s.hub.HandleConn(conn)
		}
	}()

	srv := receiver.New(id, peers, s.hub, receiver.Config{
		Host:             cfg.Host,
		Port:             cfg.Port,
		AllowPairing:     cfg.AllowPairing,
		Paused:           !cfg.AcceptOnStart,
		HeartbeatMS:      cfg.HeartbeatMS,
		HeartbeatTimeout: 12 * time.Second,
		Clipboard:        s.hub,
		Topology:         s.hub.Topology,
	}, log)
	if err := srv.Start(ctx); err != nil {
		return fmt.Errorf("receiver: %w", err)
	}
	defer srv.Close()
	log.Infof("receiver listening on %s", srv.Addr())

	// Admin control pipe for pairing approval and status.
	ctlLn, err := winio.ListenPipe(ControlPipeName, &winio.PipeConfig{SecurityDescriptor: PipeSDDL})
	if err != nil {
		return fmt.Errorf("listen control pipe: %w", err)
	}
	defer ctlLn.Close()
	go func() {
		for {
			conn, err := ctlLn.Accept()
			if err != nil {
				return
			}
			go HandleControlConn(conn, srv, log)
		}
	}()

	// Local pairing pipe: per-user ACL for the active console user so pairing
	// can be approved without Administrator rights. It only exposes pairing
	// operations; input injection controls stay on the admin control pipe.
	pairCh := newPairingChannel(srv, log)
	defer pairCh.Close()
	pairCh.Reconcile()

	// Local companion pipe: per-user ACL for the Windows tray companion. It
	// exposes status, pairing approval and the user-facing pause/resume and
	// allow-pairing switches without granting admin control pipe access.
	compCh := newCompanionChannel(srv, log)
	defer compCh.Close()
	compCh.Reconcile()

	// mDNS advertisement so the macOS sender discovers this machine. Failures
	// to join multicast are logged by discovery and are not fatal.
	disc := discovery.Start(ctx, discovery.Options{
		Instance:    hostname,
		DeviceID:    dev.DeviceID,
		Fingerprint: id.Fingerprint(),
		Role:        protocol.RoleReceiver,
		Port:        cfg.Port,
		Log:         log,
		OnFound:     func(discovery.Device) {},
	})
	defer disc.Stop()

	s.launchPath = logPath
	s.supervise()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.stopAgent()
			return nil
		case <-ticker.C:
			s.supervise()
			pairCh.Reconcile()
			compCh.Reconcile()
		}
	}
}

func (s *Supervisor) stopAgent() {
	s.mu.Lock()
	h, pid, session := s.proc, s.procPID, s.procSession
	s.proc, s.procPID, s.procSession = 0, 0, 0
	s.mu.Unlock()
	// Closing the hub connection makes a healthy agent exit on EOF.
	s.hub.Close()
	if h != 0 {
		ev, err := windows.WaitForSingleObject(h, 500)
		if err != nil || ev != waitObject0 {
			_ = windows.TerminateProcess(h, 1)
			_, _ = windows.WaitForSingleObject(h, 1000)
		}
		_ = windows.CloseHandle(h)
		if s.log != nil {
			s.log.Infof("session agent stopped: session=%d pid=%d", session, pid)
		}
	}
}

// supervise reconciles the running agent with the active console session.
func (s *Supervisor) supervise() {
	active := windows.WTSGetActiveConsoleSessionId()
	noConsole := active == sessionNone || active == 0

	s.mu.Lock()
	proc, procSession, startedAt := s.proc, s.procSession, s.startedAt
	s.mu.Unlock()

	if proc != 0 {
		ev, err := windows.WaitForSingleObject(proc, 0)
		if err == nil && ev == waitObject0 {
			// The agent process exited; reap it.
			_ = windows.CloseHandle(proc)
			s.mu.Lock()
			if s.proc == proc {
				s.proc, s.procPID, s.procSession = 0, 0, 0
			}
			s.mu.Unlock()
			s.log.Warnf("session agent for session %d exited; will restart if still needed", procSession)
			proc = 0
			s.hub.Close()
		}
	}

	if noConsole {
		if proc != 0 {
			s.log.Infof("no active console session; stopping session agent")
			s.stopAgent()
		}
		return
	}

	if proc != 0 && procSession == active {
		// The helper process is alive. If it never connected or lost the pipe,
		// replace it after a grace period so input is not stuck unavailable.
		if !s.hub.AgentConnected() && time.Since(startedAt) > 10*time.Second {
			s.log.Warnf("session agent pid=%d connected=%v after 10s; restarting", s.procPID, false)
			s.stopAgent()
		} else {
			return
		}
	} else if proc != 0 {
		s.log.Infof("active console session changed %d -> %d; replacing agent", procSession, active)
		s.stopAgent()
	}

	token, err := secure.RandomToken(24)
	if err != nil {
		s.log.Errorf("generate agent token: %v", err)
		return
	}
	s.hub.Expect(token, active)
	handle, pid, err := launchAgent(active, token, s.launchPath, s.cfg.MetaAsCtrl)
	if err != nil {
		s.hub.Close()
		msg := err.Error()
		if msg != s.lastLaunchErr {
			s.lastLaunchErr = msg
			s.log.Warnf("launch session agent (session %d): %v", active, err)
		}
		return
	}
	s.lastLaunchErr = ""
	s.mu.Lock()
	s.proc, s.procPID, s.procSession, s.startedAt = handle, pid, active, time.Now()
	s.mu.Unlock()
	s.log.Infof("session agent launched: session=%d pid=%d", active, pid)
}

// enableServicePrivileges enables the privileges the supervisor needs to
// duplicate the winlogon token, start a process in the console session and
// query the active console user's token for the pairing pipe ACL.
func enableServicePrivileges(log *logging.Logger) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		log.Warnf("open own token: %v", err)
		return
	}
	defer tok.Close()
	for _, name := range []string{"SeDebugPrivilege", "SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege", "SeTcbPrivilege"} {
		luid, err := lookupPrivilege(name)
		if err != nil {
			log.Warnf("privilege %s: %v", name, err)
			continue
		}
		tp := windows.Tokenprivileges{
			PrivilegeCount: 1,
			Privileges:     [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}},
		}
		if err := windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil); err != nil {
			log.Warnf("enable privilege %s: %v", name, err)
		} else {
			log.Infof("privilege %s enabled", name)
		}
	}
}

func lookupPrivilege(name string) (windows.LUID, error) {
	var luid windows.LUID
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return luid, err
	}
	if err := windows.LookupPrivilegeValue(nil, namePtr, &luid); err != nil {
		return luid, err
	}
	return luid, nil
}

// findWinlogonPID locates winlogon.exe running in the given console session.
// A SYSTEM token duplicated from it is used to start the agent inside that
// session instead of Session 0.
func findWinlogonPID(sessionID uint32) (uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return 0, fmt.Errorf("process snapshot first: %w", err)
	}
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, "winlogon.exe") {
			var sid uint32
			if err := windows.ProcessIdToSessionId(entry.ProcessID, &sid); err == nil && sid == sessionID {
				return entry.ProcessID, nil
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return 0, fmt.Errorf("winlogon.exe not found in session %d", sessionID)
}

// launchAgent starts "exe agent" in the given console session with SYSTEM
// rights. The preferred desktop is winsta0\Winlogon so the helper is ready at
// the logon screen; when that desktop cannot be opened it falls back to
// winsta0\Default, and the agent's desktop tick can still switch onto the
// active input desktop later.
func launchAgent(sessionID uint32, token, logPath string, metaAsCtrl bool) (windows.Handle, uint32, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, 0, fmt.Errorf("locate executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if logPath == "" {
		logPath = filepath.Join(DefaultDataDir(), "agent.log")
	}
	winlogonPID, err := findWinlogonPID(sessionID)
	if err != nil {
		return 0, 0, err
	}
	src, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, winlogonPID)
	if err != nil {
		return 0, 0, fmt.Errorf("open winlogon.exe pid %d: %w", winlogonPID, err)
	}
	defer windows.CloseHandle(src)
	var srcTok windows.Token
	if err := windows.OpenProcessToken(src, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &srcTok); err != nil {
		return 0, 0, fmt.Errorf("open winlogon token: %w", err)
	}
	defer srcTok.Close()
	var primary windows.Token
	if err := windows.DuplicateTokenEx(srcTok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &primary); err != nil {
		return 0, 0, fmt.Errorf("duplicate SYSTEM token: %w", err)
	}
	defer primary.Close()
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, primary, false); err != nil {
		return 0, 0, fmt.Errorf("create environment block: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env)

	cmdLine := fmt.Sprintf("\"%s\" agent -pipe %s -token %s -log \"%s\" -meta-as-ctrl=%t", exe, AgentPipeName, token, logPath, metaAsCtrl)
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, 0, err
	}
	cmdPtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 0, 0, err
	}
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW)
	try := func(desktop string) (windows.Handle, uint32, error) {
		deskPtr, err := windows.UTF16PtrFromString(desktop)
		if err != nil {
			return 0, 0, err
		}
		si := windows.StartupInfo{
			Cb:         uint32(unsafe.Sizeof(windows.StartupInfo{})),
			Desktop:    deskPtr,
			Flags:      windows.STARTF_USESHOWWINDOW,
			ShowWindow: windows.SW_HIDE,
		}
		var pi windows.ProcessInformation
		if err := windows.CreateProcessAsUser(primary, exePtr, cmdPtr, nil, nil, false, flags, env, nil, &si, &pi); err != nil {
			return 0, 0, err
		}
		_ = windows.CloseHandle(pi.Thread)
		return pi.Process, pi.ProcessId, nil
	}

	handle, pid, errWinlogon := try(`winsta0\Winlogon`)
	if errWinlogon == nil {
		return handle, pid, nil
	}
	handle2, pid2, errDefault := try(`winsta0\Default`)
	if errDefault == nil {
		return handle2, pid2, nil
	}
	return 0, 0, fmt.Errorf("Winlogon desktop: %v; Default desktop: %v", errWinlogon, errDefault)
}

// InstallService registers the service with the SCM (automatic start,
// LocalSystem). exePath must be the absolute path of this binary.
func InstallService(exePath string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(ServiceName); err == nil {
		s.Close()
		return fmt.Errorf("service %s is already installed", ServiceName)
	}
	s, err := m.CreateService(ServiceName, exePath, mgr.Config{
		DisplayName:      "LanInput Input Service",
		Description:      "Receives authenticated LAN keyboard/mouse input and injects it on the active Windows desktop, including before logon.",
		StartType:        mgr.StartAutomatic,
		ServiceStartName: "LocalSystem",
	})
	if err != nil {
		return fmt.Errorf("create service: %w", err)
	}
	defer s.Close()
	return nil
}

// UninstallService stops (when running) and removes the service.
func UninstallService() error {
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
	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
		waitForState(s, svc.Stopped, 15*time.Second)
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("delete service: %w", err)
	}
	return nil
}

// StartService asks the SCM to start the service and waits until it runs.
func StartService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("open service %s (is it installed?): %w", ServiceName, err)
	}
	defer s.Close()
	if st, err := s.Query(); err == nil && st.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("start service: %w", err)
	}
	if !waitForState(s, svc.Running, 20*time.Second) {
		return errors.New("service did not reach Running state in time; check the Windows Event Log and service.log")
	}
	return nil
}

// StopService stops the service and waits until it is stopped.
func StopService() error {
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
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return fmt.Errorf("stop service: %w", err)
	}
	if !waitForState(s, svc.Stopped, 20*time.Second) {
		return errors.New("service did not stop in time")
	}
	return nil
}

// QueryService returns a one-line description of the service state.
func QueryService() (string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return "", fmt.Errorf("connect to service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return "", fmt.Errorf("open service %s: %w", ServiceName, err)
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (pid %d)", stateName(st.State), st.ProcessId), nil
}

func waitForState(s *mgr.Service, want svc.State, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err == nil && st.State == want {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func stateName(st svc.State) string {
	switch st {
	case svc.Stopped:
		return "Stopped"
	case svc.StartPending:
		return "StartPending"
	case svc.StopPending:
		return "StopPending"
	case svc.Running:
		return "Running"
	case svc.ContinuePending:
		return "ContinuePending"
	case svc.PausePending:
		return "PausePending"
	case svc.Paused:
		return "Paused"
	default:
		return fmt.Sprintf("Unknown(%d)", st)
	}
}
