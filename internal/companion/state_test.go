package companion

import (
	"errors"
	"strings"
	"testing"
	"time"

	"laninput/internal/receiver"
)

type fakeClient struct {
	status    receiver.Status
	statusErr error
	calls     []string
	actionErr error
}

func (f *fakeClient) Status() (receiver.Status, error) {
	if f.statusErr != nil {
		return receiver.Status{}, f.statusErr
	}
	return f.status, nil
}

func (f *fakeClient) Approve(id string) error {
	f.calls = append(f.calls, "approve:"+id)
	if f.actionErr != nil {
		return f.actionErr
	}
	f.status.Pending = nil
	return nil
}

func (f *fakeClient) Reject(id string) error {
	f.calls = append(f.calls, "reject:"+id)
	return f.actionErr
}

func (f *fakeClient) Pause() error {
	f.calls = append(f.calls, "pause")
	if f.actionErr != nil {
		return f.actionErr
	}
	f.status.AcceptInput = false
	return nil
}

func (f *fakeClient) Resume() error {
	f.calls = append(f.calls, "resume")
	if f.actionErr != nil {
		return f.actionErr
	}
	f.status.AcceptInput = true
	return nil
}

func (f *fakeClient) SetAllowPairing(enabled bool) error {
	if enabled {
		f.calls = append(f.calls, "allow:on")
	} else {
		f.calls = append(f.calls, "allow:off")
	}
	if f.actionErr != nil {
		return f.actionErr
	}
	f.status.AllowPairing = enabled
	return nil
}

func TestControllerActions(t *testing.T) {
	fc := &fakeClient{status: receiver.Status{
		Running:      true,
		AcceptInput:  true,
		AllowPairing: true,
		Pending: []receiver.PairingRequest{
			{ID: "r1", Code: "123456", PeerName: "MacBook"},
		},
	}}
	c := NewController(fc)
	c.Refresh()
	snap := c.Snapshot()
	if !snap.HasStatus || !snap.Status.Running || len(snap.Status.Pending) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if c.Message() != "" {
		t.Fatalf("initial message = %q", c.Message())
	}

	if err := c.Approve("r1"); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 1 || fc.calls[0] != "approve:r1" {
		t.Fatalf("calls = %v", fc.calls)
	}
	if !strings.Contains(c.Message(), "批准") || len(c.Snapshot().Status.Pending) != 0 {
		t.Fatalf("message=%q pending=%d", c.Message(), len(c.Snapshot().Status.Pending))
	}

	if err := c.Approve(""); err == nil {
		t.Fatal("approve without id should fail")
	}
	if err := c.Reject(""); err == nil {
		t.Fatal("reject without id should fail")
	}
	if err := c.Reject("r2"); err != nil {
		t.Fatal(err)
	}
	if fc.calls[len(fc.calls)-1] != "reject:r2" {
		t.Fatalf("calls = %v", fc.calls)
	}

	// Pause/resume toggle follows the current acceptInput state.
	if err := c.TogglePause(); err != nil {
		t.Fatal(err)
	}
	if fc.calls[len(fc.calls)-1] != "pause" || c.Snapshot().Status.AcceptInput {
		t.Fatalf("pause calls=%v accept=%v", fc.calls, c.Snapshot().Status.AcceptInput)
	}
	if err := c.TogglePause(); err != nil {
		t.Fatal(err)
	}
	if fc.calls[len(fc.calls)-1] != "resume" || !c.Snapshot().Status.AcceptInput {
		t.Fatalf("resume calls=%v accept=%v", fc.calls, c.Snapshot().Status.AcceptInput)
	}

	if err := c.ToggleAllowPairing(); err != nil {
		t.Fatal(err)
	}
	if fc.calls[len(fc.calls)-1] != "allow:off" || c.Snapshot().Status.AllowPairing {
		t.Fatalf("allow off calls=%v allow=%v", fc.calls, c.Snapshot().Status.AllowPairing)
	}
	if err := c.ToggleAllowPairing(); err != nil {
		t.Fatal(err)
	}
	if fc.calls[len(fc.calls)-1] != "allow:on" || !c.Snapshot().Status.AllowPairing {
		t.Fatalf("allow on calls=%v allow=%v", fc.calls, c.Snapshot().Status.AllowPairing)
	}

	// Errors are surfaced in the message and returned.
	fc.actionErr = errors.New("service unavailable")
	if err := c.TogglePause(); err == nil {
		t.Fatal("toggle pause error should be returned")
	}
	if !strings.Contains(c.Message(), "service unavailable") {
		t.Fatalf("error message = %q", c.Message())
	}
}

func TestControllerRefreshError(t *testing.T) {
	fc := &fakeClient{statusErr: errors.New("pipe missing")}
	c := NewController(fc)
	c.Refresh()
	snap := c.Snapshot()
	if snap.HasStatus || !strings.Contains(snap.Err, "pipe missing") {
		t.Fatalf("snapshot = %+v", snap)
	}
	if err := c.TogglePause(); err == nil {
		t.Fatal("toggle without status should fail")
	}
	if err := c.ToggleAllowPairing(); err == nil {
		t.Fatal("toggle without status should fail")
	}
}

func TestFormatting(t *testing.T) {
	if got := ConnectionSummary(Snapshot{}); got != "正在连接 LanInput 服务…" {
		t.Fatalf("empty summary = %q", got)
	}
	if got := ConnectionSummary(Snapshot{Err: "boom"}); got != "无法连接 LanInput 服务" {
		t.Fatalf("error summary = %q", got)
	}
	if got := ConnectionSummary(Snapshot{HasStatus: true}); got != "服务未运行" {
		t.Fatalf("stopped summary = %q", got)
	}
	if got := ConnectionSummary(Snapshot{HasStatus: true, Status: receiver.Status{Running: true, AcceptInput: true}}); got != "未连接" {
		t.Fatalf("idle summary = %q", got)
	}
	connected := receiver.Status{Running: true, AcceptInput: true, Session: &receiver.SessionInfo{PeerName: "MacBook"}}
	if got := ConnectionSummary(Snapshot{HasStatus: true, Status: connected}); got != "已连接 MacBook" {
		t.Fatalf("connected summary = %q", got)
	}
	controlling := connected
	controlling.Session = &receiver.SessionInfo{PeerName: "MacBook", ControlActive: true}
	if got := ConnectionSummary(Snapshot{HasStatus: true, Status: controlling}); got != "正在被 MacBook 控制" {
		t.Fatalf("controlling summary = %q", got)
	}
	paused := controlling
	paused.AcceptInput = false
	if got := ConnectionSummary(Snapshot{HasStatus: true, Status: paused}); !strings.Contains(got, "已暂停输入") {
		t.Fatalf("paused summary = %q", got)
	}

	snap := Snapshot{HasStatus: true, Status: receiver.Status{
		Running: true, AcceptInput: true, AllowPairing: true, ListenAddr: ":42051", TrustedPeers: 2,
		Pending: []receiver.PairingRequest{{ID: "r1", Code: "123456", PeerName: "MacBook"}},
	}}
	tip := TooltipText(snap)
	if !strings.Contains(tip, "未连接") || !strings.Contains(tip, "待配对 1") {
		t.Fatalf("tooltip = %q", tip)
	}
	lines := StatusLines(snap)
	for _, want := range []string{"运行中", ":42051", "输入接收：已开启", "新配对：允许", "当前会话：未连接", "已信任设备：2", "待配对请求：1"} {
		if !strings.Contains(lines, want) {
			t.Fatalf("status lines missing %q:\n%s", want, lines)
		}
	}
	if lines := StatusLines(Snapshot{Err: "pipe missing"}); !strings.Contains(lines, "pipe missing") {
		t.Fatalf("error status lines = %q", lines)
	}

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	p := receiver.PairingRequest{
		ID: "r1", Code: "123456", PeerName: "MacBook", PeerDeviceID: "dev-1",
		PeerFingerprint: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		PeerAddr:        "192.168.1.5:51000", ExpiresAt: now.Add(95 * time.Second),
	}
	items := PendingItems([]receiver.PairingRequest{p}, now)
	if len(items) != 1 || !strings.Contains(items[0], "MacBook") || !strings.Contains(items[0], "123456") || !strings.Contains(items[0], "1 分 35 秒") {
		t.Fatalf("pending items = %v", items)
	}
	detail := PendingDetail(p, now)
	for _, want := range []string{"r1", "MacBook", "dev-1", "192.168.1.5:51000", "123456"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q:\n%s", want, detail)
		}
	}
	if got := PendingItems([]receiver.PairingRequest{p}, now.Add(2*time.Minute)); !strings.Contains(got[0], "已过期") {
		t.Fatalf("expired item = %q", got[0])
	}

	if PauseButtonLabel(snap) != "暂停输入" {
		t.Fatalf("pause label = %q", PauseButtonLabel(snap))
	}
	snap.Status.AcceptInput = false
	if PauseButtonLabel(snap) != "恢复输入" {
		t.Fatalf("resume label = %q", PauseButtonLabel(snap))
	}
	if AllowButtonLabel(snap) != "允许新配对：开" {
		t.Fatalf("allow label = %q", AllowButtonLabel(snap))
	}
	snap.Status.AllowPairing = false
	if AllowButtonLabel(snap) != "允许新配对：关" {
		t.Fatalf("allow label = %q", AllowButtonLabel(snap))
	}
}

func TestControlIndicator(t *testing.T) {
	if ind := ControlIndicatorFor(Snapshot{}); ind.Visible {
		t.Fatalf("no status indicator = %+v", ind)
	}
	if ind := ControlIndicatorFor(Snapshot{Err: "pipe missing"}); ind.Visible {
		t.Fatalf("error indicator = %+v", ind)
	}
	if ind := ControlIndicatorFor(Snapshot{Status: receiver.Status{
		Running: true, AcceptInput: true,
		Session: &receiver.SessionInfo{PeerName: "MacBook", ControlActive: true},
	}}); ind.Visible {
		t.Fatalf("stale status without HasStatus should hide indicator: %+v", ind)
	}

	controlling := receiver.Status{
		Running:     true,
		AcceptInput: true,
		Session:     &receiver.SessionInfo{PeerName: "MacBook", ControlActive: true},
	}
	ind := ControlIndicatorFor(Snapshot{HasStatus: true, Status: controlling})
	if !ind.Visible || ind.Title != "正在被远程控制" {
		t.Fatalf("controlling indicator = %+v", ind)
	}
	if !strings.Contains(ind.Detail, "MacBook") || !strings.Contains(ind.Detail, "暂停") {
		t.Fatalf("controlling detail = %q", ind.Detail)
	}

	unnamed := controlling
	unnamed.Session = &receiver.SessionInfo{ControlActive: true}
	if ind := ControlIndicatorFor(Snapshot{HasStatus: true, Status: unnamed}); !ind.Visible || !strings.Contains(ind.Detail, "远程设备") {
		t.Fatalf("unnamed indicator = %+v", ind)
	}

	cases := []struct {
		name   string
		mutate func(*receiver.Status)
	}{
		{"paused", func(st *receiver.Status) {
			st.AcceptInput = false
			st.Session.ControlActive = false
		}},
		{"paused with stale controlActive", func(st *receiver.Status) { st.AcceptInput = false }},
		{"control released", func(st *receiver.Status) { st.Session.ControlActive = false }},
		{"disconnected", func(st *receiver.Status) { st.Session = nil }},
		{"service stopped", func(st *receiver.Status) { st.Running = false }},
	}
	for _, tc := range cases {
		st := controlling
		st.Session = &receiver.SessionInfo{PeerName: "MacBook", ControlActive: true}
		tc.mutate(&st)
		if ind := ControlIndicatorFor(Snapshot{HasStatus: true, Status: st}); ind.Visible {
			t.Fatalf("%s indicator should be hidden: %+v", tc.name, ind)
		}
	}
}
