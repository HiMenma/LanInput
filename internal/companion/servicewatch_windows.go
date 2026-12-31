//go:build windows

package companion

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"

	"laninput/internal/service"
)

// serviceWatchdogState keeps the per-tray watchdog state. It is only touched
// from the poll goroutine.
type serviceWatchdogState struct {
	wd        service.ServiceWatchdog
	state     service.ServiceState
	cleanStop bool
	startErr  string
}

// serviceTick polls the SCM state when the companion pipe is unavailable and
// asks the service watchdog whether to start the service. It never blocks on
// the service reaching Running; later poll ticks observe the transition. An
// injection pause (AcceptInput=false) keeps the companion pipe available, so
// this path is never entered for it.
func (a *app) serviceTick() {
	if a.ctrl.Snapshot().HasStatus {
		a.watchdog.wd.Reset()
		a.watchdog.state = service.ServiceStateRunning
		a.watchdog.cleanStop = false
		a.watchdog.startErr = ""
		a.ctrl.SetServiceInfo(service.ServiceStateRunning, "")
		return
	}
	state, _, err := service.QueryServiceState()
	if err != nil {
		state = service.ServiceStateUnknown
	}
	cleanStop := false
	if state == service.ServiceStateStopped {
		if v, err := service.ServiceCleanStopMarker(); err == nil {
			cleanStop = v
		}
	}
	if a.watchdog.wd.Decide(state, cleanStop, false, time.Now()) {
		if err := service.TryStartService(); err != nil {
			if errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
				a.watchdog.startErr = ""
			} else {
				a.watchdog.startErr = friendlyStartError(err)
			}
		} else {
			a.watchdog.startErr = ""
		}
	}
	if state == service.ServiceStateRunning {
		a.watchdog.startErr = ""
	}
	a.watchdog.state = state
	a.watchdog.cleanStop = cleanStop
	a.ctrl.SetServiceInfo(state, ServiceNoteFor(state, cleanStop, a.watchdog.startErr))
}

func friendlyStartError(err error) string {
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return "访问被拒绝（请以管理员运行 lan-input-service.exe install 授予启动权限）"
	case errors.Is(err, windows.ERROR_SERVICE_DISABLED):
		return "服务已被禁用"
	default:
		return err.Error()
	}
}
