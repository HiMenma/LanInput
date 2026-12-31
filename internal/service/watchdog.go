package service

import "time"

// ServiceState is the SCM state observed by the tray service watchdog. It is
// deliberately separate from the receiver's injection pause state: pausing
// input keeps the service Running at the SCM level.
type ServiceState int

const (
	ServiceStateUnknown ServiceState = iota
	ServiceStateStopped
	ServiceStateStartPending
	ServiceStateStopPending
	ServiceStateRunning
	ServiceStateContinuePending
	ServiceStatePausePending
	ServiceStatePaused
	ServiceStateNotInstalled
)

// String returns the SCM-style name of the state.
func (s ServiceState) String() string {
	switch s {
	case ServiceStateStopped:
		return "Stopped"
	case ServiceStateStartPending:
		return "StartPending"
	case ServiceStateStopPending:
		return "StopPending"
	case ServiceStateRunning:
		return "Running"
	case ServiceStateContinuePending:
		return "ContinuePending"
	case ServiceStatePausePending:
		return "PausePending"
	case ServiceStatePaused:
		return "Paused"
	case ServiceStateNotInstalled:
		return "NotInstalled"
	default:
		return "Unknown"
	}
}

// ServiceWatchdog decides when the tray companion should try to start the
// LanInput service. It only reacts to an SCM-level Stopped state without a
// clean-stop marker; an injection pause (AcceptInput=false) keeps the service
// Running and never triggers a start, and an explicit stop writes the
// clean-stop marker so the tray does not fight the user.
type ServiceWatchdog struct {
	attempts    int
	lastAttempt time.Time
}

const (
	watchdogBaseBackoff = 2 * time.Second
	watchdogMaxBackoff  = 30 * time.Second
)

// WatchdogBackoff returns the wait before the next start attempt after
// attempts consecutive start attempts that have not brought the service up.
func WatchdogBackoff(attempts int) time.Duration {
	if attempts <= 0 {
		return 0
	}
	d := watchdogBaseBackoff
	for i := 1; i < attempts; i++ {
		d *= 2
		if d >= watchdogMaxBackoff {
			return watchdogMaxBackoff
		}
	}
	if d > watchdogMaxBackoff {
		d = watchdogMaxBackoff
	}
	return d
}

// Reset clears the attempt history; call it when the service is connected or
// observed Running.
func (w *ServiceWatchdog) Reset() {
	w.attempts = 0
	w.lastAttempt = time.Time{}
}

// Decide reports whether the tray should attempt to start the service now.
// connected is true when the companion pipe answered (the service is up and
// reachable). cleanStop is true when the service recorded a graceful stop
// (explicit stop command, sc stop or system shutdown), in which case the tray
// must not fight the user. A returned true records the attempt so later calls
// apply the backoff.
func (w *ServiceWatchdog) Decide(state ServiceState, cleanStop, connected bool, now time.Time) bool {
	if connected || state == ServiceStateRunning {
		w.Reset()
		return false
	}
	if state != ServiceStateStopped {
		return false
	}
	if cleanStop {
		w.Reset()
		return false
	}
	if w.attempts > 0 && now.Sub(w.lastAttempt) < WatchdogBackoff(w.attempts) {
		return false
	}
	w.lastAttempt = now
	w.attempts++
	return true
}

// Attempts returns the number of start attempts since the last reset.
func (w *ServiceWatchdog) Attempts() int { return w.attempts }
