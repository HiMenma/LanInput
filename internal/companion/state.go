// Package companion implements the Windows tray companion: a normal-user GUI
// that talks to the LanInput service over the ACL-protected local companion
// pipe, shows the connection state, lets the console user approve or reject
// pending pairing requests and toggles the pause and allow-pairing switches.
package companion

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"laninput/internal/identity"
	"laninput/internal/receiver"
	"laninput/internal/service"
)

// Client is the subset of the local companion pipe the tray companion uses.
type Client interface {
	Status() (receiver.Status, error)
	Approve(id string) error
	Reject(id string) error
	Pause() error
	Resume() error
	SetAllowPairing(enabled bool) error
}

// Snapshot is the result of the last status poll.
type Snapshot struct {
	Status    receiver.Status
	HasStatus bool
	Err       string
	Updated   time.Time
	// ServiceState is the SCM-level state observed by the tray service
	// watchdog while the companion pipe is unavailable.
	ServiceState service.ServiceState
	// ServiceNote is a one-line watchdog explanation shown when the
	// companion pipe is unavailable (for example a manual stop or a missing
	// installation).
	ServiceNote string
}

// Controller polls the service and performs companion actions. It is safe for
// concurrent use.
type Controller struct {
	client Client

	mu   sync.Mutex
	snap Snapshot
	msg  string
}

// NewController returns a controller backed by client.
func NewController(client Client) *Controller {
	return &Controller{client: client}
}

// Refresh polls the service for a fresh status snapshot.
func (c *Controller) Refresh() {
	st, err := c.client.Status()
	c.mu.Lock()
	state, note := c.snap.ServiceState, c.snap.ServiceNote
	if err != nil {
		c.snap = Snapshot{Err: err.Error(), Updated: time.Now(), ServiceState: state, ServiceNote: note}
	} else {
		c.snap = Snapshot{Status: st, HasStatus: true, Updated: time.Now(), ServiceState: state, ServiceNote: note}
	}
	c.mu.Unlock()
}

// SetServiceInfo records the SCM-level service state observed by the tray
// watchdog; the note is shown while the companion pipe is unavailable.
func (c *Controller) SetServiceInfo(state service.ServiceState, note string) {
	c.mu.Lock()
	c.snap.ServiceState = state
	c.snap.ServiceNote = note
	c.mu.Unlock()
}

// Snapshot returns the last status poll.
func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap
}

// Message returns the result text of the last action.
func (c *Controller) Message() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.msg
}

func (c *Controller) setMessage(msg string) {
	c.mu.Lock()
	c.msg = msg
	c.mu.Unlock()
}

func (c *Controller) do(success string, fn func() error) error {
	if err := fn(); err != nil {
		c.setMessage("操作失败：" + err.Error())
		return err
	}
	c.setMessage(success)
	c.Refresh()
	return nil
}

// Approve approves the pending pairing request with the given id.
func (c *Controller) Approve(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("未选择待配对请求")
	}
	return c.do("已批准配对请求 "+id, func() error { return c.client.Approve(id) })
}

// Reject rejects the pending pairing request with the given id.
func (c *Controller) Reject(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("未选择待配对请求")
	}
	return c.do("已拒绝配对请求 "+id, func() error { return c.client.Reject(id) })
}

// TogglePause pauses or resumes input injection based on the current status.
func (c *Controller) TogglePause() error {
	snap := c.Snapshot()
	if !snap.HasStatus {
		return errors.New("无法连接 LanInput 服务")
	}
	if snap.Status.AcceptInput {
		return c.do("已暂停输入并释放按住的按键；Mac 端将停止注入", c.client.Pause)
	}
	return c.do("已恢复输入；Mac 端需点击「继续控制」确认后才会继续注入", c.client.Resume)
}

// ToggleAllowPairing flips whether new pairing requests are accepted.
func (c *Controller) ToggleAllowPairing() error {
	snap := c.Snapshot()
	if !snap.HasStatus {
		return errors.New("无法连接 LanInput 服务")
	}
	enabled := !snap.Status.AllowPairing
	if enabled {
		return c.do("已允许新的配对请求", func() error { return c.client.SetAllowPairing(true) })
	}
	return c.do("已禁止新的配对请求", func() error { return c.client.SetAllowPairing(false) })
}

// peerLabel returns a display name for the connected sender.
func peerLabel(s *receiver.SessionInfo) string {
	if s == nil {
		return "远程设备"
	}
	if name := strings.TrimSpace(s.PeerName); name != "" {
		return name
	}
	if s.PeerDeviceID != "" {
		return s.PeerDeviceID
	}
	return "远程设备"
}

func pendingLabel(p receiver.PairingRequest) string {
	if name := strings.TrimSpace(p.PeerName); name != "" {
		return name
	}
	if p.PeerDeviceID != "" {
		return p.PeerDeviceID
	}
	return "未知设备"
}

// ConnectionSummary returns a one-line connection state for the tray menu.
func ConnectionSummary(snap Snapshot) string {
	if !snap.HasStatus {
		if snap.ServiceNote != "" {
			return snap.ServiceNote
		}
		if snap.Err != "" {
			return "无法连接 LanInput 服务"
		}
		return "正在连接 LanInput 服务…"
	}
	st := snap.Status
	if !st.Running {
		return "服务未运行"
	}
	if !st.AcceptInput {
		if st.Session != nil {
			return "已暂停输入（" + peerLabel(st.Session) + " 已连接）"
		}
		return "已暂停输入"
	}
	if st.Session == nil {
		return "未连接"
	}
	name := peerLabel(st.Session)
	if st.Session.ControlActive {
		return "正在被 " + name + " 控制"
	}
	return "已连接 " + name
}

// ServiceNoteFor returns the tray watchdog explanation shown while the
// companion pipe is unavailable. An empty result falls back to the generic
// connection error text.
func ServiceNoteFor(state service.ServiceState, cleanStop bool, startErr string) string {
	switch state {
	case service.ServiceStateNotInstalled:
		return "LanInput 服务未安装（请以管理员运行 lan-input-service.exe install）"
	case service.ServiceStateStopped:
		if cleanStop {
			return "服务已被手动停止（运行 lan-input-service start 恢复）"
		}
		if startErr != "" {
			return "无法启动 LanInput 服务：" + startErr
		}
		return "服务未运行，正在尝试启动…"
	case service.ServiceStateStartPending:
		return "服务正在启动…"
	case service.ServiceStateStopPending:
		return "服务正在停止…"
	case service.ServiceStatePausePending, service.ServiceStatePaused:
		return "服务已暂停（SCM 状态）"
	default:
		return ""
	}
}

// ControlIndicator describes the visible "being remotely controlled" hint.
// It is shown only while a trusted sender is actively controlling this
// computer: pausing input, releasing control, disconnecting, stopping the
// service or losing the companion pipe connection all hide it.
type ControlIndicator struct {
	Visible bool
	Title   string
	Detail  string
}

// ControlIndicatorFor returns the indicator state for the latest snapshot.
func ControlIndicatorFor(snap Snapshot) ControlIndicator {
	if !snap.HasStatus {
		return ControlIndicator{}
	}
	st := snap.Status
	if !st.Running || !st.AcceptInput || st.Session == nil || !st.Session.ControlActive {
		return ControlIndicator{}
	}
	return ControlIndicator{
		Visible: true,
		Title:   "正在被远程控制",
		Detail:  "控制端：" + peerLabel(st.Session) + " · 右键托盘图标可暂停输入",
	}
}

// TooltipText returns the tray icon tooltip for the snapshot.
func TooltipText(snap Snapshot) string {
	tip := "LanInput 接收端 · " + ConnectionSummary(snap)
	if snap.HasStatus {
		if n := len(snap.Status.Pending); n > 0 {
			tip += fmt.Sprintf(" · 待配对 %d", n)
		}
	}
	runes := []rune(tip)
	if len(runes) > 120 {
		tip = string(runes[:120])
	}
	return tip
}

// StatusLines returns the multi-line status block shown in the window.
func StatusLines(snap Snapshot) string {
	if !snap.HasStatus {
		lines := []string{"服务状态：未连接"}
		if snap.ServiceNote != "" {
			lines = append(lines, "服务守护："+snap.ServiceNote)
		}
		if snap.Err != "" {
			lines = append(lines, "错误："+snap.Err)
		}
		lines = append(lines, "请确认 LanInput 服务已安装并正在运行，且当前登录用户是活动控制台用户。")
		return strings.Join(lines, "\r\n")
	}
	st := snap.Status
	var b strings.Builder
	if st.Running {
		fmt.Fprintf(&b, "服务状态：运行中（监听 %s）\r\n", st.ListenAddr)
	} else {
		b.WriteString("服务状态：未运行\r\n")
	}
	if st.AcceptInput {
		b.WriteString("输入接收：已开启\r\n")
	} else {
		b.WriteString("输入接收：已暂停（已释放所有按住的按键）\r\n")
	}
	if st.AllowPairing {
		b.WriteString("新配对：允许\r\n")
	} else {
		b.WriteString("新配对：禁止\r\n")
	}
	switch {
	case st.Session == nil:
		b.WriteString("当前会话：未连接\r\n")
	case st.Session.ControlActive:
		fmt.Fprintf(&b, "当前会话：%s（控制中）\r\n", peerLabel(st.Session))
	default:
		fmt.Fprintf(&b, "当前会话：%s（已连接，未在控制）\r\n", peerLabel(st.Session))
	}
	fmt.Fprintf(&b, "已信任设备：%d\r\n", st.TrustedPeers)
	fmt.Fprintf(&b, "待配对请求：%d", len(st.Pending))
	return b.String()
}

func remainingText(expires, now time.Time) string {
	if expires.IsZero() {
		return "无过期时间"
	}
	d := expires.Sub(now)
	if d <= 0 {
		return "已过期"
	}
	secs := int(d.Round(time.Second).Seconds())
	if secs >= 60 {
		return fmt.Sprintf("剩余 %d 分 %02d 秒", secs/60, secs%60)
	}
	return fmt.Sprintf("剩余 %d 秒", secs)
}

// PendingItems returns one list row per pending pairing request.
func PendingItems(pending []receiver.PairingRequest, now time.Time) []string {
	items := make([]string, 0, len(pending))
	for _, p := range pending {
		items = append(items, fmt.Sprintf("%s · 验证码 %s · %s · %s",
			pendingLabel(p), p.Code, p.PeerAddr, remainingText(p.ExpiresAt, now)))
	}
	return items
}

// PendingDetail returns the detail block for one pending pairing request.
func PendingDetail(p receiver.PairingRequest, now time.Time) string {
	fp := identity.FormatFingerprint(p.PeerFingerprint)
	if fp == "" {
		fp = "（无）"
	}
	lines := []string{
		"请求 ID：" + p.ID,
		"设备：" + pendingLabel(p) + "（" + p.PeerDeviceID + "）",
		"来源地址：" + p.PeerAddr,
		"指纹：" + fp,
		"验证码：" + p.Code + "（与 Mac 端显示的 6 位码核对一致后再批准）",
		"有效期：" + remainingText(p.ExpiresAt, now),
	}
	return strings.Join(lines, "\r\n")
}

// PauseButtonLabel returns the pause/resume toggle label.
func PauseButtonLabel(snap Snapshot) string {
	if snap.HasStatus && !snap.Status.AcceptInput {
		return "恢复输入"
	}
	return "暂停输入"
}

// AllowButtonLabel returns the allow-pairing toggle label.
func AllowButtonLabel(snap Snapshot) string {
	if snap.HasStatus && snap.Status.AllowPairing {
		return "允许新配对：开"
	}
	return "允许新配对：关"
}
