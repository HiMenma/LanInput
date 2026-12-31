package companion

import (
	"errors"
	"strings"
	"testing"

	"laninput/internal/receiver"
	"laninput/internal/service"
)

func TestServiceNoteFor(t *testing.T) {
	if got := ServiceNoteFor(service.ServiceStateNotInstalled, false, ""); !strings.Contains(got, "未安装") {
		t.Fatalf("not installed note = %q", got)
	}
	if got := ServiceNoteFor(service.ServiceStateStopped, true, ""); !strings.Contains(got, "手动停止") {
		t.Fatalf("clean stop note = %q", got)
	}
	if got := ServiceNoteFor(service.ServiceStateStopped, false, "访问被拒绝"); !strings.Contains(got, "访问被拒绝") {
		t.Fatalf("start error note = %q", got)
	}
	if got := ServiceNoteFor(service.ServiceStateStopped, false, ""); !strings.Contains(got, "正在尝试启动") {
		t.Fatalf("stopped note = %q", got)
	}
	if got := ServiceNoteFor(service.ServiceStateStartPending, false, ""); !strings.Contains(got, "正在启动") {
		t.Fatalf("start pending note = %q", got)
	}
	if got := ServiceNoteFor(service.ServiceStatePaused, false, ""); !strings.Contains(got, "SCM") {
		t.Fatalf("paused note = %q", got)
	}
	for _, st := range []service.ServiceState{service.ServiceStateRunning, service.ServiceStateUnknown} {
		if got := ServiceNoteFor(st, false, ""); got != "" {
			t.Fatalf("state %v note = %q, want empty", st, got)
		}
	}
}

func TestServiceNoteInSummaryAndStatus(t *testing.T) {
	note := "服务已被手动停止（运行 lan-input-service start 恢复）"
	snap := Snapshot{Err: "pipe missing", ServiceState: service.ServiceStateStopped, ServiceNote: note}
	if got := ConnectionSummary(snap); got != note {
		t.Fatalf("summary = %q, want note", got)
	}
	lines := StatusLines(snap)
	if !strings.Contains(lines, "服务守护："+note) || !strings.Contains(lines, "pipe missing") {
		t.Fatalf("status lines = %q", lines)
	}
	// A live status takes precedence over the watchdog note.
	snap.HasStatus = true
	snap.Status = receiver.Status{Running: true, AcceptInput: true}
	if got := ConnectionSummary(snap); got != "未连接" {
		t.Fatalf("connected summary = %q", got)
	}
}

func TestControllerPreservesServiceInfoAcrossRefresh(t *testing.T) {
	fc := &fakeClient{statusErr: errors.New("pipe missing")}
	c := NewController(fc)
	c.Refresh()
	c.SetServiceInfo(service.ServiceStateStopped, "服务未运行，正在尝试启动…")
	snap := c.Snapshot()
	if snap.ServiceState != service.ServiceStateStopped || !strings.Contains(snap.ServiceNote, "正在尝试启动") {
		t.Fatalf("snapshot after SetServiceInfo = %+v", snap)
	}
	c.Refresh()
	snap = c.Snapshot()
	if snap.HasStatus || snap.ServiceState != service.ServiceStateStopped || snap.ServiceNote == "" {
		t.Fatalf("Refresh dropped service info: %+v", snap)
	}
	fc.statusErr = nil
	fc.status = receiver.Status{Running: true, AcceptInput: true}
	c.Refresh()
	snap = c.Snapshot()
	if !snap.HasStatus || snap.ServiceState != service.ServiceStateStopped {
		t.Fatalf("snapshot after success = %+v", snap)
	}
	c.SetServiceInfo(service.ServiceStateRunning, "")
	if got := c.Snapshot().ServiceNote; got != "" {
		t.Fatalf("note not cleared: %q", got)
	}
}
