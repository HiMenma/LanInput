//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"laninput/internal/capture"
	"laninput/internal/clipboard"
	"laninput/internal/discovery"
	"laninput/internal/hotkey"
	"laninput/internal/identity"
	"laninput/internal/logging"
	"laninput/internal/multiscreen"
	"laninput/internal/protocol"
	"laninput/internal/sender"
	"laninput/internal/shortcuts"
	"laninput/internal/trust"
)

const (
	maxLogLines    = 240
	pairTimeout    = 130 * time.Second
	onlineWindow   = 2 * time.Minute
	inputQueueSize = 4096
	disconnectWait = 5 * time.Second
	initialBackoff = 500 * time.Millisecond
	maxBackoff     = 5 * time.Second
	statsInterval  = 500 * time.Millisecond
	permissionPoll = 750 * time.Millisecond
	connectTimeout = 10 * time.Second
	hotkeyDebounce = 400 * time.Millisecond
)

// Shortcut trigger sources. The captured event stream (CGEventTap created by
// StartControl) and the global hotkey callbacks (Carbon plus the global
// CGEventTap watcher) can observe the same physical press, so every source
// funnels through the same debounce gate.
const (
	shortcutSourceGlobal  = "global"
	shortcutSourceCapture = "capture"
)

// receiverPausedMessage explains why control cannot start while the receiver
// has paused local input. The Windows tray (or ctl resume) must resume first.
const receiverPausedMessage = "接收端已暂停输入，请在 Windows 托盘点击「恢复输入」后再继续控制"

// EventStatusName is the broadcast event name used by the frontend.
const EventStatusName = "status"

// Status broadcasts a full AppState snapshot to every open page.
var Status = mygo.NewEvent[AppState](EventStatusName)

// PermissionsStatus is the macOS TCC state shown in the header.
type PermissionsStatus struct {
	Accessibility bool   `json:"accessibility"`
	ListenEvents  bool   `json:"listenEvents"`
	PostEvents    bool   `json:"postEvents"`
	Ready         bool   `json:"ready"`
	CaptureError  string `json:"captureError"`
}

// DeviceView is one row in the device roster. It merges the trust store,
// manual addresses and mDNS discoveries.
type DeviceView struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	DeviceID    string `json:"deviceId"`
	Fingerprint string `json:"fingerprint"`
	Endpoint    string `json:"endpoint"`
	Role        string `json:"role"`
	Source      string `json:"source"`
	Trusted     bool   `json:"trusted"`
	Online      bool   `json:"online"`
	LastSeen    int64  `json:"lastSeen"`
}

// ConnectionView describes the sender session state machine.
type ConnectionView struct {
	State         string  `json:"state"`
	DeviceKey     string  `json:"deviceKey"`
	DeviceName    string  `json:"deviceName"`
	Endpoint      string  `json:"endpoint"`
	SessionID     string  `json:"sessionId"`
	LatencyMs     float64 `json:"latencyMs"`
	EventsSent    uint64  `json:"eventsSent"`
	EventsDropped uint64  `json:"eventsDropped"`
	LastError     string  `json:"lastError"`
	// ReceiverPaused is true while the receiver reports its local input as
	// paused (Windows tray/ctl pause). Injection stops immediately.
	ReceiverPaused bool `json:"receiverPaused"`
	// ResumeRequired is set when the receiver pauses input and stays true
	// after it resumes, until the user explicitly confirms continuing control.
	ResumeRequired bool `json:"resumeRequired"`
}

// PairingView is the in-flight pairing prompt with the 6-digit SAS.
type PairingView struct {
	Active      bool   `json:"active"`
	State       string `json:"state"`
	DeviceName  string `json:"deviceName"`
	DeviceID    string `json:"deviceId"`
	Fingerprint string `json:"fingerprint"`
	Endpoint    string `json:"endpoint"`
	Code        string `json:"code"`
	Message     string `json:"message"`
}

// LogLine is one line of the in-app log tail.
type LogLine struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// ShortcutInfo lists the hotkeys currently configured on the controller.
// Release is "" when the global release shortcut is disabled.
type ShortcutInfo struct {
	Toggle  string `json:"toggle"`
	Release string `json:"release"`
}

// AppState is everything the UI needs, pushed on the status event.
type AppState struct {
	DeviceName  string            `json:"deviceName"`
	DeviceID    string            `json:"deviceId"`
	Fingerprint string            `json:"fingerprint"`
	Version     string            `json:"version"`
	DataDir     string            `json:"dataDir"`
	Permissions PermissionsStatus `json:"permissions"`
	Devices     []DeviceView      `json:"devices"`
	Connection  ConnectionView    `json:"connection"`
	Pairing     PairingView       `json:"pairing"`
	Logs        []LogLine         `json:"logs"`
	Shortcuts   ShortcutInfo      `json:"shortcuts"`
	LastError   string            `json:"lastError"`
}

// Controller coordinates discovery, pairing, the sender session and capture.
// Every exported method is bound to the frontend as Controller.<method>.
type Controller struct {
	id          *identity.Identity
	store       *trust.Store
	log         *logging.Logger
	dataDir     string
	manualPath  string
	deviceName  string
	deviceID    string
	fingerprint string

	mu               sync.Mutex
	shortcuts        shortcuts.Config
	releaseChord     shortcuts.Chord
	toggleChord      shortcuts.Chord
	shortcutsPath    string
	regToggle        string
	regRelease       string
	lastToggleKey    time.Time
	lastReleaseKey   time.Time
	registerHotkey   func(acc string, fn func()) error
	unregisterHotkey func(acc string)
	hotkeyMgr        *hotkey.Manager
	// now and the action hooks are test seams for the shortcut gate.
	now          func() time.Time
	toggleAction func() error
	stopAction   func()
	// drainTimeout overrides defaultShortcutDrainTimeout in tests.
	drainTimeout  time.Duration
	permissions   capture.Permissions
	captureErr    string
	discovered    map[string]discovery.Device
	manual        []string
	devices       []DeviceView
	conn          ConnectionView
	pairing       PairingView
	lastError     string
	pairActive    bool
	pairWaitCh    chan bool
	pairCancel    context.CancelFunc
	pairCancelled bool

	connCancel context.CancelFunc
	connDone   chan struct{}
	sess       *sender.Session
	connTarget sender.Target
	connKey    string

	// clipBackend is the local clipboard used for session clipboard sync.
	// Tests may inject a fake; nil uses the platform backend.
	clipBackend clipboard.Backend

	eventsSent    atomic.Uint64
	eventsDropped atomic.Uint64

	ctx      context.Context
	cancel   context.CancelFunc
	disc     *discovery.Service
	wg       sync.WaitGroup
	shutOnce sync.Once

	logsMu sync.Mutex
	logs   []LogLine

	controlMu  sync.Mutex
	capturing  bool
	activeSess *sender.Session
	inputCh    chan capture.Event
	pumpCancel context.CancelFunc
	tap        *capture.Tap
}

type manualFile struct {
	Endpoints []string `json:"endpoints"`
}

// NewController opens the data directory, loads or creates the identity and
// trust store, and prepares the initial state. Start begins discovery.
func NewController() (*Controller, error) {
	dataDir, err := resolveDataDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "MacBook"
	}
	hostname = strings.TrimSpace(hostname)

	c := &Controller{
		dataDir:       dataDir,
		manualPath:    filepath.Join(dataDir, "manual.json"),
		shortcutsPath: filepath.Join(dataDir, "shortcuts.json"),
		discovered:    make(map[string]discovery.Device),
	}
	log, err := logging.New(filepath.Join(dataDir, "sender.log"), c.onLogLine)
	if err != nil {
		return nil, err
	}
	c.log = log

	id, err := identity.LoadOrCreate(filepath.Join(dataDir, "identity.json"), hostname)
	if err != nil {
		log.Close()
		return nil, err
	}
	store, err := trust.Load(filepath.Join(dataDir, "peers.json"))
	if err != nil {
		log.Close()
		return nil, err
	}
	c.id = id
	c.store = store
	dev := id.DeviceInfo(protocol.RoleSender)
	c.deviceName = dev.Name
	c.deviceID = dev.DeviceID
	c.fingerprint = id.Fingerprint()
	c.permissions = capture.CheckPermissions()
	c.conn = ConnectionView{State: "disconnected"}
	cfg, err := shortcuts.LoadFile(c.shortcutsPath)
	if err != nil {
		log.Warnf("load shortcuts config failed, using defaults: %v", err)
		cfg = shortcuts.DefaultConfig()
	}
	c.applyShortcutsConfig(cfg)
	c.loadManual()
	c.mu.Lock()
	c.rebuildDevicesLocked()
	c.mu.Unlock()
	return c, nil
}

func resolveDataDir() (string, error) {
	if override := strings.TrimSpace(os.Getenv("LANINPUT_DATA_DIR")); override != "" {
		return override, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate config dir: %w", err)
	}
	return filepath.Join(base, "LanInput"), nil
}

// start launches mDNS browsing, permission polling and session statistics.
func (c *Controller) start() {
	c.mu.Lock()
	if c.ctx != nil {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.ctx = ctx
	c.cancel = cancel
	c.mu.Unlock()

	c.disc = discovery.Start(ctx, discovery.Options{
		Instance:    c.deviceName,
		DeviceID:    c.deviceID,
		Fingerprint: c.fingerprint,
		Role:        protocol.RoleSender,
		Port:        0,
		OnFound:     c.onDiscovered,
		Log:         c.log,
	})

	c.wg.Add(2)
	go func() {
		defer c.wg.Done()
		c.statsLoop(ctx)
	}()
	go func() {
		defer c.wg.Done()
		c.permissionLoop(ctx)
	}()

	c.log.Infof("LanInput sender ready: %q (%s), data dir %s", c.deviceName, c.deviceID, c.dataDir)
	if p := c.permissions; !p.Ready() {
		c.log.Warnf("capture permissions incomplete: accessibility=%v inputMonitoring=%v", p.Accessibility, p.ListenEvents)
	}
	if hotkey.SecureInputEnabled() {
		c.log.Warnf("macOS secure event input is enabled by another app; global hotkeys and capture are blocked until it is turned off")
	}
	c.emit()
}

// shutdown stops capture, discovery, sessions and closes the log file.
func (c *Controller) shutdown() {
	c.shutOnce.Do(func() {
		c.log.Infof("shutting down")
		c.stopGlobalShortcuts()
		_ = c.Disconnect()

		c.mu.Lock()
		c.pairCancelled = true
		wait := c.pairWaitCh
		c.pairWaitCh = nil
		cancelPair := c.pairCancel
		c.pairCancel = nil
		c.pairActive = false
		c.pairing = PairingView{}
		cancel := c.cancel
		disc := c.disc
		c.mu.Unlock()

		if wait != nil {
			select {
			case wait <- false:
			default:
			}
		}
		if cancelPair != nil {
			cancelPair()
		}
		if cancel != nil {
			cancel()
		}
		if disc != nil {
			disc.Stop()
		}
		c.wg.Wait()
		_ = c.log.Close()
	})
}

// GetState returns the current snapshot.
func (c *Controller) GetState() AppState {
	return c.snapshot()
}

// RefreshPermissions re-reads the macOS TCC state without prompting.
func (c *Controller) RefreshPermissions() PermissionsStatus {
	p := capture.CheckPermissions()
	return c.applyPermissions(p)
}

// PromptAccessibility shows the system Accessibility prompt when needed.
func (c *Controller) PromptAccessibility() PermissionsStatus {
	p := capture.PromptAccessibility()
	return c.applyPermissions(p)
}

// RequestListenEvents asks macOS for Input Monitoring access.
func (c *Controller) RequestListenEvents() PermissionsStatus {
	p := capture.RequestListenEvents()
	return c.applyPermissions(p)
}

// OpenPermissionSettings opens the matching System Settings privacy pane.
// which is "accessibility", "listen" or "" for the privacy root.
func (c *Controller) OpenPermissionSettings(which string) error {
	url := capture.SettingsURL(which)
	if url == "" {
		return errors.New("此构建不支持打开系统权限设置")
	}
	return mygo.Shell.OpenExternal(url)
}

func (c *Controller) applyPermissions(p capture.Permissions) PermissionsStatus {
	c.mu.Lock()
	changed := p != c.permissions
	c.permissions = p
	if p.Ready() && c.captureErr != "" {
		c.captureErr = ""
		changed = true
	}
	st := c.permissionsLocked()
	c.mu.Unlock()
	if changed {
		c.emit()
	}
	if p.Ready() {
		c.ensureHotkeyTap()
	}
	return st
}

func (c *Controller) permissionsLocked() PermissionsStatus {
	return PermissionsStatus{
		Accessibility: c.permissions.Accessibility,
		ListenEvents:  c.permissions.ListenEvents,
		PostEvents:    c.permissions.PostEvents,
		Ready:         c.permissions.Ready(),
		CaptureError:  c.captureErr,
	}
}

// AddManualDevice validates and remembers a host[:port] address, defaulting to
// the LanInput port when none is given.
func (c *Controller) AddManualDevice(raw string) error {
	ep, err := normalizeEndpoint(raw)
	if err != nil {
		return err
	}
	c.mu.Lock()
	for _, existing := range c.manual {
		if existing == ep {
			c.mu.Unlock()
			return errors.New("该地址已在设备列表中")
		}
	}
	for _, d := range c.discovered {
		if d.Endpoint == ep {
			c.mu.Unlock()
			return errors.New("该地址已通过 mDNS 发现，无需手动添加")
		}
	}
	for _, p := range c.store.List() {
		if p.Endpoint == ep {
			c.mu.Unlock()
			return errors.New("该地址已是已配对设备")
		}
	}
	c.manual = append(c.manual, ep)
	if err := c.saveManualLocked(); err != nil {
		c.manual = c.manual[:len(c.manual)-1]
		c.mu.Unlock()
		return fmt.Errorf("保存手动地址失败：%w", err)
	}
	c.rebuildDevicesLocked()
	c.mu.Unlock()
	c.log.Infof("manual device added: %s", ep)
	c.emit()
	return nil
}

// PairDevice starts first-time pairing with a device from the roster. The
// verification code is then shown in Pairing and must be confirmed with
// RespondPairing.
func (c *Controller) PairDevice(key string) error {
	c.mu.Lock()
	view, ok := c.findDeviceLocked(key)
	if !ok {
		c.mu.Unlock()
		return errors.New("设备不存在，请刷新后重试")
	}
	if view.Trusted {
		c.mu.Unlock()
		return errors.New("设备已配对，直接连接即可")
	}
	if view.Endpoint == "" {
		c.mu.Unlock()
		return errors.New("设备缺少可用地址")
	}
	if c.pairActive {
		c.mu.Unlock()
		return errors.New("已有配对流程进行中")
	}
	if c.ctx == nil {
		c.mu.Unlock()
		return errors.New("应用尚未就绪")
	}
	pairCtx, cancel := context.WithTimeout(c.ctx, pairTimeout)
	wait := make(chan bool, 1)
	c.pairActive = true
	c.pairWaitCh = wait
	c.pairCancel = cancel
	c.pairCancelled = false
	c.pairing = PairingView{
		Active:      true,
		State:       "connecting",
		DeviceName:  view.Name,
		DeviceID:    view.DeviceID,
		Fingerprint: view.Fingerprint,
		Endpoint:    view.Endpoint,
		Message:     "正在连接并请求配对…",
	}
	c.lastError = ""
	endpoint := view.Endpoint
	displayName := view.Name
	c.mu.Unlock()
	c.emit()
	c.log.Infof("starting pairing with %q at %s", displayName, endpoint)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		started := time.Now()
		peer, err := sender.Pair(pairCtx, c.id, endpoint, sender.PairCallbacks{
			OnChallenge: func(ctx context.Context, code string, info protocol.DeviceInfo) (bool, error) {
				c.mu.Lock()
				if !c.pairActive || c.pairWaitCh == nil {
					c.mu.Unlock()
					return false, sender.ErrPairingRejected
				}
				c.pairing = PairingView{
					Active:      true,
					State:       "awaiting",
					DeviceName:  info.Name,
					DeviceID:    info.DeviceID,
					Fingerprint: info.Fingerprint,
					Endpoint:    endpoint,
					Code:        code,
					Message:     "核对接收端显示的验证码是否一致",
				}
				waitCh := c.pairWaitCh
				c.mu.Unlock()
				c.emit()
				c.log.Infof("pairing challenge from %q: code %s, waiting for local confirmation", info.Name, code)
				select {
				case approved := <-waitCh:
					return approved, nil
				case <-ctx.Done():
					return false, ctx.Err()
				}
			},
		}, c.log)

		c.mu.Lock()
		cancelled := c.pairCancelled
		c.pairCancelled = false
		c.pairActive = false
		c.pairWaitCh = nil
		c.pairing = PairingView{}
		if cancel := c.pairCancel; cancel != nil {
			cancel()
		}
		c.pairCancel = nil
		failMsg := ""
		manualSaveErr := ""
		if err != nil {
			switch {
			case cancelled || errors.Is(err, context.Canceled):
				cancelled = true
			case errors.Is(err, sender.ErrPairingRejected):
				// A local rejection is a normal outcome, not an error banner.
				cancelled = true
			case errors.Is(err, context.DeadlineExceeded):
				failMsg = "配对超时，请重试"
			default:
				failMsg = "配对失败：" + err.Error()
			}
			if failMsg != "" {
				c.lastError = failMsg
			}
		} else if addErr := c.store.Add(peer); addErr != nil {
			err = addErr
			failMsg = "保存信任列表失败：" + addErr.Error()
			c.lastError = failMsg
		} else {
			c.lastError = ""
			if c.removeManualLocked(peer.Endpoint) {
				if saveErr := c.saveManualLocked(); saveErr != nil {
					manualSaveErr = saveErr.Error()
				}
			}
		}
		c.rebuildDevicesLocked()
		c.mu.Unlock()
		c.emit()

		if manualSaveErr != "" {
			c.log.Warnf("save manual devices: %s", manualSaveErr)
		}
		if err != nil {
			if cancelled {
				c.log.Infof("pairing with %q cancelled after %s", displayName, time.Since(started).Round(time.Millisecond))
			} else {
				c.log.Warnf("pairing with %q (%s) failed after %s: %v", displayName, endpoint, time.Since(started).Round(time.Millisecond), err)
			}
			return
		}
		c.log.Infof("pairing complete with %q (%s) in %s", peer.Name, shortFP(peer.Fingerprint), time.Since(started).Round(time.Millisecond))
		if connErr := c.ConnectDevice(peer.Fingerprint); connErr != nil {
			c.log.Warnf("auto-connect after pairing failed: %v", connErr)
		}
	}()
	return nil
}

// RespondPairing approves or rejects the code shown in the pairing prompt.
func (c *Controller) RespondPairing(approve bool) error {
	c.mu.Lock()
	if !c.pairActive || c.pairWaitCh == nil || c.pairing.State != "awaiting" {
		c.mu.Unlock()
		return errors.New("当前没有等待确认的验证码")
	}
	wait := c.pairWaitCh
	c.pairWaitCh = nil
	c.pairing.State = "submitting"
	if approve {
		c.pairing.Message = "已确认，等待接收端确认…"
	} else {
		c.pairing.Message = "已拒绝，正在通知接收端…"
	}
	c.mu.Unlock()
	select {
	case wait <- approve:
	default:
	}
	c.emit()
	if approve {
		c.log.Infof("local pairing confirmation accepted")
	} else {
		c.log.Infof("local pairing confirmation rejected")
	}
	return nil
}

// CancelPairing aborts an in-flight pairing attempt.
func (c *Controller) CancelPairing() error {
	c.mu.Lock()
	if !c.pairActive {
		c.mu.Unlock()
		return nil
	}
	c.pairCancelled = true
	wait := c.pairWaitCh
	c.pairWaitCh = nil
	cancel := c.pairCancel
	c.mu.Unlock()
	if wait != nil {
		select {
		case wait <- false:
		default:
		}
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

// ForgetDevice removes a device's trust, manual address or cached mDNS entry.
func (c *Controller) ForgetDevice(key string) error {
	c.mu.Lock()
	view, ok := c.findDeviceLocked(key)
	if !ok {
		c.mu.Unlock()
		return errors.New("设备不存在，请刷新后重试")
	}
	active := c.connKey == key || (view.Fingerprint != "" && c.connTarget.Fingerprint == view.Fingerprint)
	c.mu.Unlock()

	if active {
		if err := c.Disconnect(); err != nil {
			return err
		}
	}

	c.mu.Lock()
	removedTrust := false
	if view.Trusted && view.Fingerprint != "" {
		removed, err := c.store.Remove(view.Fingerprint)
		if err != nil {
			c.mu.Unlock()
			return fmt.Errorf("移除信任失败：%w", err)
		}
		removedTrust = removed
	}
	removedManual := false
	manualSaveErr := ""
	if view.Source == "manual" {
		if ep, err := normalizeEndpoint(view.Endpoint); err == nil {
			if c.removeManualLocked(ep) {
				removedManual = true
				if err := c.saveManualLocked(); err != nil {
					manualSaveErr = err.Error()
				}
			}
		}
	}
	removedDiscovered := false
	if view.Source == "mdns" {
		if _, ok := c.discovered[view.DeviceID]; ok {
			delete(c.discovered, view.DeviceID)
			removedDiscovered = true
		}
	}
	c.rebuildDevicesLocked()
	c.mu.Unlock()

	if manualSaveErr != "" {
		c.log.Warnf("save manual devices: %s", manualSaveErr)
	}
	if removedTrust || removedManual || removedDiscovered {
		c.log.Infof("removed device entry %q (%s)", view.Name, view.Endpoint)
	}
	c.emit()
	return nil
}

// ConnectDevice dials a trusted device and keeps the session alive with
// automatic reconnect.
func (c *Controller) ConnectDevice(key string) error {
	c.mu.Lock()
	view, ok := c.findDeviceLocked(key)
	if !ok {
		c.mu.Unlock()
		return errors.New("设备不存在，请刷新后重试")
	}
	if !view.Trusted || view.Fingerprint == "" {
		c.mu.Unlock()
		return errors.New("请先完成配对，再连接设备")
	}
	if view.Endpoint == "" {
		c.mu.Unlock()
		return errors.New("设备缺少可用地址")
	}
	if c.conn.State != "disconnected" && c.conn.State != "error" && c.connKey == key && c.sess != nil {
		c.mu.Unlock()
		return nil
	}
	if c.ctx == nil {
		c.mu.Unlock()
		return errors.New("应用尚未就绪")
	}
	c.mu.Unlock()

	if err := c.Disconnect(); err != nil {
		return err
	}

	target := sender.Target{Endpoint: view.Endpoint, Fingerprint: view.Fingerprint, Name: view.Name}
	c.mu.Lock()
	if c.ctx == nil {
		c.mu.Unlock()
		return errors.New("应用尚未就绪")
	}
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	c.connCancel = cancel
	c.connDone = done
	c.connTarget = target
	c.connKey = key
	c.sess = nil
	c.eventsSent.Store(0)
	c.eventsDropped.Store(0)
	c.conn = ConnectionView{
		State:      "connecting",
		DeviceKey:  key,
		DeviceName: view.Name,
		Endpoint:   view.Endpoint,
	}
	c.lastError = ""
	c.mu.Unlock()
	c.emit()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.runConnection(ctx, target, key, done)
	}()
	return nil
}

// Disconnect stops any active control and closes the current session.
func (c *Controller) Disconnect() error {
	_ = c.StopControl()

	c.mu.Lock()
	cancel := c.connCancel
	done := c.connDone
	sess := c.sess
	hadConnection := c.conn.State != "disconnected" || sess != nil || c.connKey != ""
	deviceName := c.conn.DeviceName
	c.connCancel = nil
	c.connDone = nil
	c.sess = nil
	c.connTarget = sender.Target{}
	c.connKey = ""
	c.conn = ConnectionView{State: "disconnected"}
	c.lastError = ""
	c.eventsSent.Store(0)
	c.eventsDropped.Store(0)
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		_ = sess.Close()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(disconnectWait):
			c.log.Warnf("timed out waiting for connection loop to stop")
		}
	}
	if hadConnection {
		c.log.Infof("disconnected from %q", deviceName)
	}
	c.emit()
	return nil
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

func (c *Controller) runConnection(ctx context.Context, target sender.Target, key string, done chan struct{}) {
	defer close(done)
	backoff := initialBackoff
	first := true
	attempt := 0
	for {
		if !first {
			c.log.Infof("reconnecting to %q (%s) in %s (attempt %d)", target.Name, target.Endpoint, backoff, attempt+1)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = nextBackoff(backoff)
		}
		first = false
		if ctx.Err() != nil {
			return
		}
		attempt++
		if !c.updateConn(done, func(v *ConnectionView) {
			v.State = "connecting"
			v.DeviceKey = key
			v.DeviceName = target.Name
			v.Endpoint = target.Endpoint
			v.LastError = ""
		}) {
			return
		}

		dialCtx, cancel := context.WithTimeout(ctx, connectTimeout)
		sess, err := sender.Dial(dialCtx, c.id, target, c.log)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log.Warnf("connect attempt %d to %q (%s) failed: %v", attempt, target.Name, target.Endpoint, err)
			if fatalDialError(err) {
				c.updateConn(done, func(v *ConnectionView) {
					v.State = "error"
					v.LastError = err.Error()
				})
				c.mu.Lock()
				if c.connDone == done {
					c.lastError = "无法连接设备：" + err.Error()
				}
				c.mu.Unlock()
				c.emit()
				return
			}
			c.updateConn(done, func(v *ConnectionView) {
				v.State = "reconnecting"
				v.LastError = err.Error()
			})
			continue
		}

		backoff = initialBackoff
		attempt = 0
		c.mu.Lock()
		if c.connDone != done || ctx.Err() != nil {
			c.mu.Unlock()
			_ = sess.Close()
			return
		}
		c.sess = sess
		c.eventsSent.Store(0)
		c.eventsDropped.Store(0)
		c.conn = ConnectionView{
			State:      "connected",
			DeviceKey:  key,
			DeviceName: target.Name,
			Endpoint:   target.Endpoint,
			SessionID:  sess.SessionID(),
		}
		c.lastError = ""
		c.mu.Unlock()
		c.emit()
		c.log.Infof("connected to %q at %s (session %s)", target.Name, target.Endpoint, sess.SessionID())
		// The receiver sends its pause state right after SessionAccept; apply
		// it even if the frame arrived before the handler was installed.
		sess.SetPauseHandler(func(paused bool) { c.onReceiverPause(sess, paused) })
		if sess.Paused() {
			c.onReceiverPause(sess, true)
		}
		if err := c.store.Touch(target.Fingerprint, target.Name, target.Endpoint, time.Now()); err != nil {
			c.log.Warnf("update peer endpoint: %v", err)
		}

		sessCtx, sessCancel := context.WithCancel(ctx)
		c.startClipboardSync(sessCtx, sess)

		select {
		case <-ctx.Done():
			sessCancel()
			c.mu.Lock()
			if c.sess == sess {
				c.sess = nil
			}
			c.mu.Unlock()
			_ = sess.Close()
			return
		case <-sess.Done():
			sessCancel()
			sess.SetPauseHandler(nil)
			c.stopControlForSession(sess)
			c.mu.Lock()
			if c.connDone == done && c.sess == sess {
				c.sess = nil
				c.conn.State = "reconnecting"
				c.conn.SessionID = ""
				c.conn.LatencyMs = 0
				c.conn.ReceiverPaused = false
				c.conn.ResumeRequired = false
				err := sess.Err()
				if err == nil {
					err = errors.New("session closed")
				}
				c.conn.LastError = err.Error()
			}
			c.mu.Unlock()
			c.emit()
			if ctx.Err() != nil {
				return
			}
			c.log.Warnf("session with %q ended: %v; reconnecting", target.Name, sess.Err())
			continue
		}
	}
}

// startClipboardSync wires the local clipboard to sess for the lifetime of
// ctx. Local changes are sent to the receiver and received text is applied
// locally; content hashes suppress echoes in both directions.
func (c *Controller) startClipboardSync(ctx context.Context, sess *sender.Session) {
	backend := c.clipBackend
	if backend == nil {
		backend = clipboard.New()
	}
	syncer := clipboard.NewSyncer(backend, sess.SendClipboard, func(format string, args ...any) {
		c.log.Warnf(format, args...)
	})
	sess.SetClipboardHandler(func(text string) {
		if ctx.Err() != nil {
			return
		}
		if err := syncer.HandleRemote(text); err != nil {
			c.log.Warnf("apply remote clipboard: %v", err)
		}
	})
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer sess.SetClipboardHandler(nil)
		syncer.Run(ctx, clipboard.DefaultPollInterval)
	}()
}

func fatalDialError(err error) bool {
	var rej *sender.RejectedError
	if errors.As(err, &rej) {
		reason := strings.ToLower(rej.Reason)
		if strings.Contains(reason, "untrusted") {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "fingerprint") {
		return true
	}
	return false
}

func (c *Controller) updateConn(done chan struct{}, fn func(*ConnectionView)) bool {
	c.mu.Lock()
	if c.connDone != done {
		c.mu.Unlock()
		return false
	}
	fn(&c.conn)
	c.mu.Unlock()
	c.emit()
	return true
}

// StartControl begins capturing local input and forwarding it to the connected
// receiver.
func (c *Controller) StartControl() error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()

	c.mu.Lock()
	sess := c.sess
	if sess == nil || c.conn.State != "connected" {
		state := c.conn.State
		c.mu.Unlock()
		if state == "reconnecting" || state == "connecting" {
			return errors.New("正在连接设备，请稍候")
		}
		return errors.New("尚未连接设备")
	}
	if c.capturing {
		c.mu.Unlock()
		return nil
	}
	if c.conn.ReceiverPaused || sess.Paused() {
		c.conn.ReceiverPaused = true
		c.conn.ResumeRequired = true
		c.mu.Unlock()
		c.emit()
		return errors.New(receiverPausedMessage)
	}
	c.mu.Unlock()

	perms := capture.CheckPermissions()
	if !perms.Ready() {
		msg := "缺少辅助功能或输入监控权限，请在权限面板中授权后重试"
		c.mu.Lock()
		c.permissions = perms
		c.captureErr = msg
		c.lastError = msg
		c.mu.Unlock()
		c.emit()
		c.log.Warnf("cannot start control: %s", msg)
		return errors.New(msg)
	}

	// Report this machine's screen layout and build the multi-display edge
	// switching machine from both peers' topologies. When neither side has
	// more than one display, ms.Enabled() is false and the original
	// single-screen relative pointer path below is used unchanged.
	localTopology := protocol.DisplayTopology{Displays: capture.Displays()}
	if localTopology.Validate() == nil && len(localTopology.Displays) > 0 {
		if err := sess.SendTopology(localTopology); err != nil {
			c.log.Warnf("send display topology: %v", err)
		}
	}
	ms := multiscreen.New(localTopology, sess.Topology(), multiscreen.Config{})
	if ms.Enabled() {
		if x, y, ok := capture.CursorLocation(); ok {
			ms.SetLocalCursor(x, y)
		}
	}

	ch := make(chan capture.Event, inputQueueSize)
	var suppress atomic.Bool
	suppress.Store(true)
	handler := func(ce capture.Event) bool {
		select {
		case ch <- ce:
			return suppress.Load()
		default:
		}
		kind := ce.Input.Kind
		if kind == protocol.KindMouseMove || kind == protocol.KindScroll || kind == protocol.KindZoom {
			c.eventsDropped.Add(1)
			return suppress.Load()
		}
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- ce:
		default:
			c.eventsDropped.Add(1)
		}
		return suppress.Load()
	}

	tap, err := capture.StartTap(handler)
	if err != nil {
		msg := err.Error()
		c.mu.Lock()
		c.permissions = capture.CheckPermissions()
		c.captureErr = msg
		c.lastError = msg
		c.mu.Unlock()
		c.emit()
		c.log.Errorf("start event tap: %v", err)
		return err
	}

	if err := sess.SetActive(true); err != nil {
		tap.Stop()
		msg := "激活远程控制失败：" + err.Error()
		c.mu.Lock()
		if c.sess == sess {
			c.lastError = msg
		}
		c.mu.Unlock()
		c.emit()
		c.log.Warnf("%s", msg)
		return errors.New(msg)
	}
	tap.LockCursor()
	if ms.Enabled() {
		// Position the remote pointer at the center of the remote desktop so
		// the first relative delta starts from a known absolute location.
		nx, ny := ms.RemoteNormalized()
		if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: float32(nx), Y: float32(ny)}); err != nil {
			tap.Stop()
			_ = sess.SetActive(false)
			msg := "初始化远程指针失败：" + err.Error()
			c.mu.Lock()
			if c.sess == sess {
				c.lastError = msg
			}
			c.mu.Unlock()
			c.emit()
			c.log.Warnf("%s", msg)
			return errors.New(msg)
		}
	}

	pumpCtx, pumpCancel := context.WithCancel(c.ctx)
	c.mu.Lock()
	if c.sess != sess || c.conn.State != "connected" {
		c.mu.Unlock()
		tap.Stop()
		_ = sess.SetActive(false)
		pumpCancel()
		return errors.New("连接已断开")
	}
	// The receiver may have paused while capture was starting. Check under
	// c.mu so the pause notification cannot be missed; the receiver ignores
	// Control{active:true} while paused.
	if c.conn.ReceiverPaused || sess.Paused() {
		c.conn.ReceiverPaused = true
		c.conn.ResumeRequired = true
		c.mu.Unlock()
		tap.Stop()
		_ = sess.SetActive(false)
		pumpCancel()
		c.emit()
		return errors.New(receiverPausedMessage)
	}
	c.capturing = true
	c.activeSess = sess
	c.inputCh = ch
	c.pumpCancel = pumpCancel
	c.tap = tap
	c.conn.State = "controlling"
	c.conn.ResumeRequired = false
	c.lastError = ""
	c.mu.Unlock()
	c.emit()
	c.log.Infof("remote control started: capturing input for %q (multi-display edge switching: %v)", c.conn.DeviceName, ms.Enabled())

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.inputPump(pumpCtx, sess, ch, tap, ms, &suppress)
	}()
	return nil
}

// StopControl stops capturing input, restores the local cursor and tells the
// receiver to release any pressed keys.
func (c *Controller) StopControl() error {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	return c.stopControlLocked(true)
}

func (c *Controller) stopControlForSession(sess *sender.Session) {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	c.mu.Lock()
	active := c.activeSess == sess || c.capturing
	c.mu.Unlock()
	if active {
		_ = c.stopControlLocked(false)
	}
}

// onReceiverPause applies a pause state notification from the receiver. While
// paused the local capture is stopped immediately (the receiver already
// released all held keys). When the receiver resumes, ResumeRequired stays set
// until the user explicitly confirms continuing control, so injection never
// restarts on its own.
func (c *Controller) onReceiverPause(sess *sender.Session, paused bool) {
	c.mu.Lock()
	if c.sess != sess {
		c.mu.Unlock()
		return
	}
	prevPaused := c.conn.ReceiverPaused
	prevResume := c.conn.ResumeRequired
	c.conn.ReceiverPaused = paused
	if paused {
		c.conn.ResumeRequired = true
	}
	controlling := c.capturing
	changed := prevPaused != c.conn.ReceiverPaused || prevResume != c.conn.ResumeRequired
	c.mu.Unlock()

	if !changed && !paused {
		return
	}
	if paused {
		if prevPaused != paused {
			c.log.Warnf("receiver paused input; stopping local injection")
		}
		if controlling {
			go c.stopControlForPause(sess)
		}
	} else if prevPaused {
		c.log.Infof("receiver resumed input; waiting for user confirmation before controlling again")
	}
	if changed {
		c.emit()
	}
}

// stopControlForPause stops an active capture after the receiver paused input.
// It does not send Control{active:false}: the receiver already deactivated the
// injector and released all held keys when it paused.
func (c *Controller) stopControlForPause(sess *sender.Session) {
	c.controlMu.Lock()
	defer c.controlMu.Unlock()
	c.mu.Lock()
	same := c.sess == sess
	controlling := c.capturing || c.activeSess == sess
	c.mu.Unlock()
	if !same || !controlling {
		return
	}
	_ = c.stopControlLocked(false)
}

func (c *Controller) stopControlLocked(deactivate bool) error {
	c.mu.Lock()
	tap := c.tap
	pumpCancel := c.pumpCancel
	ch := c.inputCh
	sess := c.activeSess
	was := c.capturing || tap != nil
	c.capturing = false
	c.tap = nil
	c.pumpCancel = nil
	c.inputCh = nil
	c.activeSess = nil
	if c.conn.State == "controlling" {
		c.conn.State = "connected"
	}
	deviceName := c.conn.DeviceName
	c.mu.Unlock()

	// Cancel the pump before stopping the tap so no queued events are sent to
	// the receiver while tap.Stop blocks waiting for the tap runloop to exit.
	if pumpCancel != nil {
		pumpCancel()
	}
	if tap != nil {
		tap.Stop()
	}
	if ch != nil {
		for draining := true; draining; {
			select {
			case <-ch:
			default:
				draining = false
			}
		}
	}
	if deactivate && sess != nil {
		if err := sess.SetActive(false); err != nil {
			c.log.Warnf("release receiver input: %v", err)
		}
	}
	if was {
		c.log.Infof("remote control stopped for %q", deviceName)
		c.emit()
	}
	return nil
}

// pumpSession is the subset of *sender.Session that inputPump needs. Tests
// drive the real pump loop with a fake implementation.
type pumpSession interface {
	SetActive(bool) error
	SendInput(protocol.InputEvent) error
}

var _ pumpSession = (*sender.Session)(nil)

// defaultShortcutDrainTimeout bounds how long inputPump waits for an accepted
// shortcut trigger to cancel its context before it resumes forwarding events.
const defaultShortcutDrainTimeout = 750 * time.Millisecond

// drainBeforeStop discards queued captured events after an accepted shortcut
// trigger while waiting for StopControl to cancel the pump context, so no
// stray keys reach the remote during teardown. Key-up events still clear the
// chord latch so state stays consistent if the drain times out. It returns
// true when the pump context was cancelled (the pump should exit) and false
// after the fallback timeout when the stop did not happen (for example
// ToggleControl returned an error), so the pump resumes normal forwarding
// instead of silently swallowing input.
//
// During the drain key-up events are not forwarded, so keys and modifiers the
// receiver was holding when the chord started (for example Ctrl+Alt pressed
// before Space) would stay stuck if forwarding simply resumed. Before
// resuming, reset the receiver's held-input state with SetActive(false) (which
// makes the receiver release all held keys/buttons) and SetActive(true).
func (c *Controller) drainBeforeStop(ctx context.Context, sess pumpSession, ch <-chan capture.Event, chordState *captureChordState) bool {
	timeout := c.drainTimeout
	if timeout <= 0 {
		timeout = defaultShortcutDrainTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-timer.C:
			if err := sess.SetActive(false); err != nil {
				c.log.Warnf("reset receiver active state after hotkey drain timeout: %v", err)
			} else if err := sess.SetActive(true); err != nil {
				c.log.Warnf("re-activate receiver after hotkey drain timeout: %v", err)
			}
			return false
		case ce := <-ch:
			captureChordKeyUp(ce.Input, c.currentToggleChord(), c.currentReleaseChord(), chordState)
		}
	}
}

func (c *Controller) inputPump(ctx context.Context, sess pumpSession, ch <-chan capture.Event, tap *capture.Tap, ms *multiscreen.Machine, suppress *atomic.Bool) {
	stopOnError := func(format string, args ...any) {
		c.log.Warnf(format, args...)
		go func() { _ = c.StopControl() }()
	}
	// Auto-repeat key-downs from a held chord belong to the same press: only
	// the first key-down triggers, until the matching key-up arrives.
	var chordState captureChordState
	for {
		select {
		case <-ctx.Done():
			return
		case ce := <-ch:
			ev := ce.Input
			// Hotkey chords are swallowed and never forwarded to the remote.
			// When the trigger is accepted, control is about to stop, so queue
			// drain until the pump context is cancelled (bounded by the
			// fallback timeout). When the trigger is rejected (debounce or
			// release outside capture) only this event is swallowed and the
			// outer loop keeps processing the stream.
			switch captureChordEvent(ev, c.currentToggleChord(), c.currentReleaseChord(), &chordState) {
			case captureChordSwallow:
				continue
			case captureChordRelease:
				if c.triggerReleaseShortcut(shortcutSourceCapture) {
					if c.drainBeforeStop(ctx, sess, ch, &chordState) {
						return
					}
				}
				continue
			case captureChordToggle:
				if c.triggerToggleShortcut(shortcutSourceCapture) {
					if c.drainBeforeStop(ctx, sess, ch, &chordState) {
						return
					}
				}
				continue
			}
			if ms.Enabled() {
				if ms.State() == multiscreen.StateLocal {
					if ev.Kind == protocol.KindMouseMove {
						// Use the captured global display coordinates when
						// available so multi-display tracking cannot drift.
						var res multiscreen.Result
						if ce.HasCursor {
							res = ms.SyncLocalCursor(ce.CursorX, ce.CursorY)
						} else {
							res = ms.MoveLocal(float64(ev.X), float64(ev.Y))
						}
						if res.Transition != nil {
							if err := sess.SetActive(true); err != nil {
								stopOnError("edge switch activate remote control: %v", err)
								return
							}
							// Position the remote cursor at the entry point before
							// suppressing local input so queued clicks/keys do not
							// land at the remote cursor's stale position.
							if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: float32(res.RemoteX), Y: float32(res.RemoteY)}); err != nil {
								stopOnError("send absolute pointer entry: %v", err)
								return
							}
							suppress.Store(true)
							tap.SetPassThrough(false)
							tap.LockCursor()
							c.eventsSent.Add(1)
							c.log.Infof("edge switch local -> remote (x=%.3f y=%.3f)", res.RemoteX, res.RemoteY)
						}
					}
					// While the pointer is on the local desktop events pass
					// through to macOS and are not forwarded to the receiver.
					continue
				}
				if ev.Kind == protocol.KindMouseMove {
					res := ms.MoveRemote(float64(ev.X), float64(ev.Y))
					if res.Transition != nil {
						// Release local pass-through before unlocking/warping the
						// cursor so events delivered during the switch are handled
						// locally rather than suppressed and then dropped by pump.
						suppress.Store(false)
						tap.SetPassThrough(true)
						if err := sess.SetActive(false); err != nil {
							c.log.Warnf("edge switch release remote input: %v", err)
						}
						tap.UnlockCursor()
						capture.WarpCursor(res.Transition.LocalX, res.Transition.LocalY)
						c.log.Infof("edge switch remote -> local (x=%.0f y=%.0f)", res.Transition.LocalX, res.Transition.LocalY)
						continue
					}
					if res.SendRemote {
						if err := sess.SendInput(protocol.InputEvent{Kind: protocol.KindMouseMoveAbs, X: float32(res.RemoteX), Y: float32(res.RemoteY)}); err != nil {
							stopOnError("send input (kind=%d): %v", ev.Kind, err)
							return
						}
						c.eventsSent.Add(1)
					}
					continue
				}
			}
			if err := sess.SendInput(ev); err != nil {
				c.log.Warnf("send input (kind=%d): %v", ev.Kind, err)
				go func() { _ = c.StopControl() }()
				return
			}
			c.eventsSent.Add(1)
		}
	}
}

// isReleaseChord reports whether ev is one of the default release chords
// (Ctrl+Alt+Escape or Ctrl+Alt+Space).
func isReleaseChord(ev protocol.InputEvent) bool {
	if ev.Kind != protocol.KindKeyDown {
		return false
	}
	if !ev.Mods.Has(protocol.ModCtrl) || !ev.Mods.Has(protocol.ModAlt) {
		return false
	}
	code := protocol.Key(ev.Code)
	return code == protocol.KeySpace || code == protocol.KeyEscape
}

func (c *Controller) matchesReleaseChord(ev protocol.InputEvent) bool {
	c.mu.Lock()
	ch := c.releaseChord
	c.mu.Unlock()
	return ch.Matches(ev)
}

func (c *Controller) matchesToggleChord(ev protocol.InputEvent) bool {
	c.mu.Lock()
	ch := c.toggleChord
	c.mu.Unlock()
	return ch.Matches(ev)
}

func (c *Controller) currentToggleChord() shortcuts.Chord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.toggleChord
}

func (c *Controller) currentReleaseChord() shortcuts.Chord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.releaseChord
}

// captureChordAction is the hotkey recognized in the captured event stream.
type captureChordAction int

const (
	captureChordNone captureChordAction = iota
	// captureChordSwallow is a chord event that must not be forwarded or
	// trigger again (auto-repeat key-down, or the key-up of a held chord).
	captureChordSwallow
	captureChordToggle
	captureChordRelease
)

// captureChordState tracks held chords inside the captured stream so
// auto-repeated key-down events from one press trigger only once.
type captureChordState struct {
	toggleHeld  bool
	releaseHeld bool
}

// captureChordKeyUp releases the latch of a held chord when its key is
// released. It reports whether the event belonged to a held chord.
func captureChordKeyUp(ev protocol.InputEvent, toggle, release shortcuts.Chord, st *captureChordState) bool {
	if ev.Kind != protocol.KindKeyUp {
		return false
	}
	code := protocol.Key(ev.Code)
	matched := false
	if toggle.Code != 0 && code == toggle.Code && st.toggleHeld {
		st.toggleHeld = false
		matched = true
	}
	if release.Code != 0 && code == release.Code && st.releaseHeld {
		st.releaseHeld = false
		matched = true
	}
	return matched
}

// captureChordEvent classifies one captured event. Key-up events release the
// matching latch; a held chord's key-down repeat is swallowed without
// triggering again.
func captureChordEvent(ev protocol.InputEvent, toggle, release shortcuts.Chord, st *captureChordState) captureChordAction {
	if ev.Kind == protocol.KindKeyUp {
		if captureChordKeyUp(ev, toggle, release, st) {
			return captureChordSwallow
		}
		return captureChordNone
	}
	if release.Matches(ev) {
		if st.releaseHeld {
			return captureChordSwallow
		}
		st.releaseHeld = true
		return captureChordRelease
	}
	if toggle.Matches(ev) {
		if st.toggleHeld {
			return captureChordSwallow
		}
		st.toggleHeld = true
		return captureChordToggle
	}
	return captureChordNone
}

// GetShortcuts returns the current hotkey configuration.
func (c *Controller) GetShortcuts() ShortcutInfo {
	return c.currentShortcuts()
}

func (c *Controller) currentShortcuts() ShortcutInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ShortcutInfo{Toggle: c.shortcuts.Toggle, Release: c.shortcuts.Release}
}

// UpdateShortcuts validates, registers and persists the toggle hotkey and the
// optional global release hotkey (empty string disables it).
func (c *Controller) UpdateShortcuts(toggle, release string) error {
	next, err := shortcuts.Validate(toggle, release)
	if err != nil {
		return err
	}

	c.mu.Lock()
	prev := c.shortcuts
	regToggle := c.regToggle
	c.mu.Unlock()

	if prev == next && regToggle != "" {
		return nil
	}

	if err := c.applyShortcutRegistration(prev, next); err != nil {
		c.log.Warnf("update global shortcuts failed: %v", err)
		return err
	}
	if err := shortcuts.SaveFile(c.shortcutsPath, next); err != nil {
		_ = c.applyShortcutRegistration(next, prev)
		return fmt.Errorf("保存快捷键配置失败：%w", err)
	}

	c.mu.Lock()
	c.applyShortcutsConfig(next)
	c.mu.Unlock()
	c.log.Infof("shortcuts updated: toggle=%s release=%s", next.Toggle, displayRelease(next.Release))
	c.emit()
	return nil
}

func displayRelease(release string) string {
	if release == "" {
		return "off"
	}
	return release
}

func (c *Controller) applyShortcutsConfig(cfg shortcuts.Config) {
	t, _ := shortcuts.Parse(cfg.Toggle)
	var r shortcuts.Chord
	if cfg.Release != "" {
		r, _ = shortcuts.Parse(cfg.Release)
	}
	c.shortcuts = cfg
	c.toggleChord = t
	c.releaseChord = r
}

// startGlobalShortcuts registers the persisted shortcuts with the OS. Called
// from App.WhenReady once the MyGo backend is running.
func (c *Controller) startGlobalShortcuts() {
	c.mu.Lock()
	if c.registerHotkey == nil || c.unregisterHotkey == nil {
		mgr := hotkey.New(c.log)
		c.hotkeyMgr = mgr
		c.registerHotkey = mgr.Register
		c.unregisterHotkey = mgr.Unregister
	}
	mgr := c.hotkeyMgr
	cfg := c.shortcuts
	c.mu.Unlock()
	if mgr != nil {
		mgr.Start()
	}

	if err := c.applyShortcutRegistration(shortcuts.Config{}, cfg); err != nil {
		c.log.Warnf("register configured shortcuts failed (%v); falling back to defaults", err)
		def := shortcuts.DefaultConfig()
		if err := c.applyShortcutRegistration(shortcuts.Config{}, def); err != nil {
			c.log.Warnf("register default shortcuts failed: %v", err)
		} else {
			c.mu.Lock()
			c.applyShortcutsConfig(def)
			c.mu.Unlock()
			c.emit()
			c.log.Infof("global shortcuts registered: toggle=%s release=%s", def.Toggle, displayRelease(def.Release))
		}
	} else {
		c.log.Infof("global shortcuts registered: toggle=%s release=%s", cfg.Toggle, displayRelease(cfg.Release))
	}
}

// ensureHotkeyTap retries starting the global CGEventTap watcher once macOS
// permissions allow it.
func (c *Controller) ensureHotkeyTap() {
	c.mu.Lock()
	mgr := c.hotkeyMgr
	c.mu.Unlock()
	if mgr != nil {
		mgr.EnsureTap()
	}
}

// stopGlobalShortcuts releases every hotkey this controller registered.
func (c *Controller) stopGlobalShortcuts() {
	c.mu.Lock()
	unreg := c.unregisterHotkey
	mgr := c.hotkeyMgr
	c.hotkeyMgr = nil
	tog, rel := c.regToggle, c.regRelease
	c.regToggle, c.regRelease = "", ""
	c.mu.Unlock()
	if unreg != nil {
		if tog != "" {
			unreg(tog)
		}
		if rel != "" {
			unreg(rel)
		}
	}
	if mgr != nil {
		mgr.Close()
	}
}

// applyShortcutRegistration switches OS hotkeys from prev to next, rolling back
// to prev on failure.
func (c *Controller) applyShortcutRegistration(prev, next shortcuts.Config) error {
	c.mu.Lock()
	reg := c.registerHotkey
	unreg := c.unregisterHotkey
	oldRegTog, oldRegRel := c.regToggle, c.regRelease
	c.regToggle, c.regRelease = "", ""
	c.mu.Unlock()

	if unreg != nil {
		if oldRegTog != "" {
			unreg(oldRegTog)
		}
		if oldRegRel != "" && oldRegRel != oldRegTog {
			unreg(oldRegRel)
		}
	}
	if reg == nil {
		// Controller used in unit tests without an OS backend.
		c.mu.Lock()
		c.regToggle, c.regRelease = next.Toggle, next.Release
		c.mu.Unlock()
		return nil
	}

	regTog, regRel, err := c.registerPair(next, reg)
	if err != nil {
		if unreg != nil {
			if regTog != "" {
				unreg(regTog)
			}
			if regRel != "" {
				unreg(regRel)
			}
		}
		// Restore previous registrations best-effort.
		if prev.Toggle != "" {
			rbTog, rbRel, rbErr := c.registerPair(prev, reg)
			if rbErr == nil {
				c.mu.Lock()
				c.regToggle, c.regRelease = rbTog, rbRel
				c.mu.Unlock()
			}
		}
		return err
	}
	c.mu.Lock()
	c.regToggle, c.regRelease = regTog, regRel
	c.mu.Unlock()
	return nil
}

func (c *Controller) registerPair(cfg shortcuts.Config, reg func(string, func()) error) (string, string, error) {
	tog := cfg.Toggle
	if err := reg(tog, func() { c.triggerToggleShortcut(shortcutSourceGlobal) }); err != nil {
		return "", "", fmt.Errorf("切换热键 %s 注册失败（可能被系统或其他应用占用）：%w", tog, err)
	}
	var rel string
	if cfg.Release != "" {
		rel = cfg.Release
		if err := reg(rel, func() { c.triggerReleaseShortcut(shortcutSourceGlobal) }); err != nil {
			return tog, "", fmt.Errorf("释放热键 %s 注册失败（可能被系统或其他应用占用）：%w", rel, err)
		}
	}
	return tog, rel, nil
}

// nowTime is the clock used by the shortcut debounce; tests can replace it.
func (c *Controller) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// triggerToggleShortcut is the single entry point for the toggle chord from
// every path (Carbon callback, global CGEventTap watcher, captured stream).
// It applies one leading-edge debounce shared by all sources so a single
// physical press triggers at most one state change. It reports whether the
// trigger was accepted.
func (c *Controller) triggerToggleShortcut(source string) bool {
	c.mu.Lock()
	now := c.nowTime()
	if !c.lastToggleKey.IsZero() && now.Sub(c.lastToggleKey) < hotkeyDebounce {
		c.mu.Unlock()
		return false
	}
	c.lastToggleKey = now
	tog := c.shortcuts.Toggle
	action := c.toggleAction
	c.mu.Unlock()

	if source == shortcutSourceCapture {
		c.log.Infof("toggle hotkey pressed during capture (%s)", tog)
	} else {
		c.log.Infof("toggle hotkey pressed (%s)", tog)
	}
	go func() {
		if action != nil {
			_ = action()
			return
		}
		if err := c.ToggleControl(); err != nil {
			c.log.Infof("hotkey %s: %v", tog, err)
		}
	}()
	return true
}

// triggerReleaseShortcut is the single entry point for the release chord from
// every path. Like the toggle chord it debounces across sources, and it only
// acts while capturing. It reports whether the release was accepted.
func (c *Controller) triggerReleaseShortcut(source string) bool {
	c.mu.Lock()
	capturing := c.capturing
	rel := c.shortcuts.Release
	if !capturing {
		c.mu.Unlock()
		return false
	}
	now := c.nowTime()
	if !c.lastReleaseKey.IsZero() && now.Sub(c.lastReleaseKey) < hotkeyDebounce {
		c.mu.Unlock()
		return false
	}
	c.lastReleaseKey = now
	action := c.stopAction
	c.mu.Unlock()

	if source == shortcutSourceCapture {
		c.log.Infof("release hotkey pressed during capture (%s)", rel)
	} else {
		c.log.Infof("release hotkey pressed (%s)", rel)
	}
	go func() {
		if action != nil {
			action()
			return
		}
		_ = c.StopControl()
	}()
	return true
}

// ToggleControl starts control when connected or stops it when active.
func (c *Controller) ToggleControl() error {
	c.mu.Lock()
	state := c.conn.State
	c.mu.Unlock()
	switch state {
	case "controlling":
		return c.StopControl()
	case "connected":
		return c.StartControl()
	case "connecting", "reconnecting":
		return errors.New("正在连接设备，请稍候")
	default:
		return errors.New("尚未连接设备")
	}
}

func discoverySeen(d discovery.Device) time.Time {
	if d.LastSeen == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, d.LastSeen)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (c *Controller) onDiscovered(dev discovery.Device) {
	if dev.Role != "" && dev.Role != protocol.RoleReceiver {
		return
	}
	if dev.DeviceID == c.deviceID {
		return
	}
	now := time.Now().UTC()
	dev.LastSeen = now.Format(time.RFC3339Nano)
	c.mu.Lock()
	prev, existed := c.discovered[dev.DeviceID]
	c.discovered[dev.DeviceID] = dev
	c.rebuildDevicesLocked()
	firstTime := !existed || prev.Endpoint != dev.Endpoint || prev.Name != dev.Name
	c.mu.Unlock()
	if firstTime {
		c.log.Infof("discovered receiver %q at %s", dev.Name, dev.Endpoint)
	}
	c.emit()
}

func (c *Controller) statsLoop(ctx context.Context) {
	ticker := time.NewTicker(statsInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.mu.Lock()
			changed := c.refreshOnlineLocked()
			if c.sess != nil {
				lat := c.sess.Latency()
				ms := float64(lat.Microseconds()) / 1000.0
				if c.conn.LatencyMs != ms {
					c.conn.LatencyMs = ms
					changed = true
				}
				if sent := c.eventsSent.Load(); c.conn.EventsSent != sent {
					c.conn.EventsSent = sent
					changed = true
				}
				if dropped := c.eventsDropped.Load(); c.conn.EventsDropped != dropped {
					c.conn.EventsDropped = dropped
					changed = true
				}
			}
			c.mu.Unlock()
			if changed {
				c.emit()
			}
		}
	}
}

// refreshOnlineLocked recomputes every device's online flag as the discovery
// cache ages out and reports whether anything changed.
func (c *Controller) refreshOnlineLocked() bool {
	now := time.Now()
	changed := false
	for i := range c.devices {
		d := &c.devices[i]
		if !d.Online {
			continue
		}
		var last time.Time
		if d.LastSeen > 0 {
			last = time.UnixMilli(d.LastSeen)
		}
		if now.Sub(last) > onlineWindow {
			d.Online = false
			changed = true
		}
	}
	return changed
}

func (c *Controller) permissionLoop(ctx context.Context) {
	ticker := time.NewTicker(permissionPoll)
	defer ticker.Stop()
	prevSecure := hotkey.SecureInputEnabled()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p := capture.CheckPermissions()
			c.mu.Lock()
			before := c.permissions
			changed := p != before
			if changed {
				c.permissions = p
				if p.Ready() && c.captureErr != "" {
					c.captureErr = ""
				}
			}
			c.mu.Unlock()
			if changed {
				c.emit()
				if p.Ready() != before.Ready() {
					if p.Ready() {
						c.log.Infof("capture permissions granted")
						c.ensureHotkeyTap()
					} else {
						c.log.Warnf("capture permissions incomplete: accessibility=%v inputMonitoring=%v", p.Accessibility, p.ListenEvents)
					}
				}
			}
			if secure := hotkey.SecureInputEnabled(); secure != prevSecure {
				prevSecure = secure
				if secure {
					c.log.Warnf("macOS secure event input is enabled by another app; global hotkeys and capture are blocked until it is turned off")
				} else {
					c.log.Infof("macOS secure event input is off; global hotkeys are available again")
				}
				c.ensureHotkeyTap()
			}
		}
	}
}

func (c *Controller) onLogLine(line string) {
	entry := parseLogLine(line)
	c.logsMu.Lock()
	if len(c.logs) >= maxLogLines {
		copy(c.logs, c.logs[len(c.logs)-maxLogLines+1:])
		c.logs = c.logs[:maxLogLines-1]
	}
	c.logs = append(c.logs, entry)
	c.logsMu.Unlock()
	c.emit()
}

func parseLogLine(line string) LogLine {
	line = strings.TrimRight(line, "\r\n")
	rest := line
	entry := LogLine{}
	// Logger format: "2006-01-02 15:04:05.000 [LEVEL] message"
	if len(rest) > 25 && rest[4] == '-' && rest[7] == '-' && rest[10] == ' ' &&
		rest[13] == ':' && rest[23] == ' ' && rest[24] == '[' {
		if closeIdx := strings.Index(rest[25:], "]"); closeIdx > 0 {
			entry.Time = rest[:23]
			entry.Level = rest[25 : 25+closeIdx]
			rest = strings.TrimSpace(rest[25+closeIdx+1:])
		}
	}
	if entry.Level == "" {
		entry.Level = "INFO"
	}
	entry.Message = rest
	return entry
}

func (c *Controller) snapshot() AppState {
	c.mu.Lock()
	devices := make([]DeviceView, len(c.devices))
	copy(devices, c.devices)
	state := AppState{
		DeviceName:  c.deviceName,
		DeviceID:    c.deviceID,
		Fingerprint: c.fingerprint,
		Version:     protocol.AppVersion,
		DataDir:     c.dataDir,
		Permissions: c.permissionsLocked(),
		Devices:     devices,
		Connection:  c.conn,
		Pairing:     c.pairing,
		Shortcuts: ShortcutInfo{
			Toggle:  c.shortcuts.Toggle,
			Release: c.shortcuts.Release,
		},
		LastError: c.lastError,
	}
	c.mu.Unlock()

	c.logsMu.Lock()
	logs := make([]LogLine, len(c.logs))
	copy(logs, c.logs)
	c.logsMu.Unlock()
	state.Logs = logs
	return state
}

func (c *Controller) emit() {
	_ = Status.Broadcast(c.snapshot())
}

func shortFP(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}

func (c *Controller) findDeviceLocked(key string) (DeviceView, bool) {
	for _, d := range c.devices {
		if d.Key == key {
			return d, true
		}
	}
	return DeviceView{}, false
}

func (c *Controller) removeManualLocked(ep string) bool {
	for i, existing := range c.manual {
		if existing == ep {
			c.manual = append(c.manual[:i], c.manual[i+1:]...)
			return true
		}
	}
	return false
}

// rebuildDevicesLocked merges trusted peers, manual addresses and mDNS
// discoveries into the roster shown by the UI.
func (c *Controller) rebuildDevicesLocked() {
	now := time.Now()
	isOnline := func(d discovery.Device) bool {
		return now.Sub(discoverySeen(d)) <= onlineWindow
	}

	discByFP := make(map[string]discovery.Device)
	discByEndpoint := make(map[string]discovery.Device)
	for _, d := range c.discovered {
		if fp, err := identity.NormalizeFingerprint(d.Fingerprint); err == nil {
			if cur, ok := discByFP[fp]; !ok || discoverySeen(d).After(discoverySeen(cur)) {
				discByFP[fp] = d
			}
		}
		if d.Endpoint != "" {
			if cur, ok := discByEndpoint[d.Endpoint]; !ok || discoverySeen(d).After(discoverySeen(cur)) {
				discByEndpoint[d.Endpoint] = d
			}
		}
	}

	devices := make([]DeviceView, 0, len(c.manual)+len(c.discovered))
	claimedFP := make(map[string]bool)
	claimedID := make(map[string]bool)
	claimedEndpoint := make(map[string]bool)

	// 1. Trusted peers from the trust store, enriched by live mDNS entries.
	for _, peer := range c.store.List() {
		fp, err := identity.NormalizeFingerprint(peer.Fingerprint)
		if err != nil {
			continue
		}
		view := DeviceView{
			Key:         fp,
			Name:        peer.Name,
			DeviceID:    peer.DeviceID,
			Fingerprint: fp,
			Endpoint:    peer.Endpoint,
			Role:        peer.Role,
			Source:      "trusted",
			Trusted:     true,
		}
		if view.Name == "" {
			view.Name = "已配对设备"
		}
		if view.Role == "" {
			view.Role = protocol.RoleReceiver
		}
		if d, ok := discByFP[fp]; ok {
			view.Online = isOnline(d)
			view.LastSeen = discoverySeen(d).UnixMilli()
			if d.Endpoint != "" {
				view.Endpoint = d.Endpoint
			}
			if d.Name != "" {
				view.Name = d.Name
			}
		} else if !peer.LastSeen.IsZero() {
			view.LastSeen = peer.LastSeen.UnixMilli()
		}
		devices = append(devices, view)
		claimedFP[fp] = true
		if view.DeviceID != "" {
			claimedID[view.DeviceID] = true
		}
		if view.Endpoint != "" {
			claimedEndpoint[view.Endpoint] = true
		}
		if peer.Endpoint != "" {
			claimedEndpoint[peer.Endpoint] = true
		}
	}

	// 2. Manual addresses, enriched when mDNS also sees the same endpoint.
	for _, ep := range c.manual {
		if claimedEndpoint[ep] {
			continue
		}
		d, discovered := discByEndpoint[ep]
		fp := ""
		if discovered {
			if normalized, err := identity.NormalizeFingerprint(d.Fingerprint); err == nil {
				fp = normalized
			}
		}
		if fp != "" && claimedFP[fp] {
			continue
		}
		view := DeviceView{
			Key:      "manual:" + ep,
			Name:     ep,
			Endpoint: ep,
			Role:     protocol.RoleReceiver,
			Source:   "manual",
		}
		if discovered {
			view.Name = d.Name
			view.DeviceID = d.DeviceID
			view.Fingerprint = fp
			view.Online = isOnline(d)
			view.LastSeen = discoverySeen(d).UnixMilli()
		}
		if view.Fingerprint != "" && c.store.IsTrusted(view.Fingerprint) {
			continue
		}
		devices = append(devices, view)
		claimedEndpoint[ep] = true
		if fp != "" {
			claimedFP[fp] = true
		}
		if view.DeviceID != "" {
			claimedID[view.DeviceID] = true
		}
	}

	// 3. Remaining mDNS discoveries.
	for _, d := range c.discovered {
		if d.Role != protocol.RoleReceiver {
			continue
		}
		if claimedEndpoint[d.Endpoint] {
			continue
		}
		fp := ""
		if normalized, err := identity.NormalizeFingerprint(d.Fingerprint); err == nil {
			fp = normalized
		}
		if claimedFP[fp] || claimedID[d.DeviceID] {
			continue
		}
		view := DeviceView{
			Key:         "mdns:" + d.DeviceID,
			Name:        d.Name,
			DeviceID:    d.DeviceID,
			Fingerprint: fp,
			Endpoint:    d.Endpoint,
			Role:        protocol.RoleReceiver,
			Source:      "mdns",
			Online:      isOnline(d),
			LastSeen:    discoverySeen(d).UnixMilli(),
		}
		if view.Name == "" {
			view.Name = "未命名设备"
		}
		devices = append(devices, view)
		claimedEndpoint[d.Endpoint] = true
		if fp != "" {
			claimedFP[fp] = true
		}
		claimedID[d.DeviceID] = true
	}

	rank := map[string]int{"trusted": 0, "manual": 1, "mdns": 2}
	sort.SliceStable(devices, func(i, j int) bool {
		a, b := devices[i], devices[j]
		if rank[a.Source] != rank[b.Source] {
			return rank[a.Source] < rank[b.Source]
		}
		if a.Online != b.Online {
			return a.Online
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	c.devices = devices
}

func (c *Controller) loadManual() {
	data, err := os.ReadFile(c.manualPath)
	if err != nil {
		return
	}
	var mf manualFile
	if err := json.Unmarshal(data, &mf); err != nil {
		return
	}
	seen := make(map[string]bool)
	for _, raw := range mf.Endpoints {
		ep, err := normalizeEndpoint(raw)
		if err != nil || seen[ep] {
			continue
		}
		seen[ep] = true
		c.manual = append(c.manual, ep)
	}
}

func (c *Controller) saveManualLocked() error {
	mf := manualFile{Endpoints: append([]string{}, c.manual...)}
	data, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(c.manualPath, data, 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// normalizeEndpoint accepts host, host:port, [v6]:port and bare IPv6 literals,
// defaulting to the LanInput port when none is given.
func normalizeEndpoint(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("请输入接收端地址，例如 192.168.1.20:42051")
	}
	s = strings.TrimPrefix(s, "tcp://")
	if strings.ContainsAny(s, " \t\r\n/\\") {
		return "", fmt.Errorf("地址格式无效：%q", raw)
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		if _, perr := netip.ParseAddr(s); perr == nil {
			host, port = s, ""
		} else if strings.Contains(s, ":") {
			return "", fmt.Errorf("地址格式无效：%q，示例 192.168.1.20:%d", raw, protocol.DefaultPort)
		} else {
			host, port = s, ""
		}
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return "", fmt.Errorf("地址缺少主机名或 IP：%q", raw)
	}
	if strings.ContainsAny(host, " \t\r\n") {
		return "", fmt.Errorf("地址格式无效：%q", raw)
	}
	if port == "" {
		port = strconv.Itoa(protocol.DefaultPort)
	} else {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("端口无效：%q", port)
		}
	}
	return net.JoinHostPort(host, port), nil
}
