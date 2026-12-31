package service

import (
	"testing"
	"time"
)

func TestWatchdogBackoff(t *testing.T) {
	want := []time.Duration{0, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}
	for attempts, w := range want {
		if got := WatchdogBackoff(attempts); got != w {
			t.Fatalf("WatchdogBackoff(%d) = %v, want %v", attempts, got, w)
		}
	}
	if got := WatchdogBackoff(-1); got != 0 {
		t.Fatalf("WatchdogBackoff(-1) = %v", got)
	}
}

func TestWatchdogStartsStoppedServiceWithBackoff(t *testing.T) {
	var w ServiceWatchdog
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	if !w.Decide(ServiceStateStopped, false, false, t0) {
		t.Fatal("first Stopped tick should request a start")
	}
	if w.Attempts() != 1 {
		t.Fatalf("attempts = %d", w.Attempts())
	}
	// Backoff after one attempt is 2s.
	if w.Decide(ServiceStateStopped, false, false, t0.Add(time.Second)) {
		t.Fatal("second tick within backoff should not start")
	}
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(2*time.Second)) {
		t.Fatal("tick after 2s backoff should start again")
	}
	if w.Attempts() != 2 {
		t.Fatalf("attempts = %d", w.Attempts())
	}
	// Backoff after two attempts is 4s.
	if w.Decide(ServiceStateStopped, false, false, t0.Add(5*time.Second)) {
		t.Fatal("tick within 4s backoff should not start")
	}
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(6*time.Second)) {
		t.Fatal("tick after 4s backoff should start again")
	}
	// While StartPending no new start is requested and attempts are kept.
	if w.Decide(ServiceStateStartPending, false, false, t0.Add(30*time.Second)) {
		t.Fatal("StartPending must not trigger a start")
	}
	if w.Attempts() != 3 {
		t.Fatalf("StartPending changed attempts: %d", w.Attempts())
	}
	// Backoff after three attempts is 8s, so the 30s-later tick above would
	// have been allowed if the state had been Stopped.
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(30*time.Second)) {
		t.Fatal("tick after StartPending backoff should start")
	}
}

func TestWatchdogResetsWhenRunningOrConnected(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var w ServiceWatchdog
	if !w.Decide(ServiceStateStopped, false, false, t0) {
		t.Fatal("initial start expected")
	}
	if w.Decide(ServiceStateStopped, false, false, t0.Add(time.Second)) {
		t.Fatal("backoff expected")
	}
	// Service comes up at the SCM level: no start and history resets.
	if w.Decide(ServiceStateRunning, false, false, t0.Add(1500*time.Millisecond)) {
		t.Fatal("Running must not trigger a start")
	}
	if w.Attempts() != 0 {
		t.Fatalf("Running did not reset attempts: %d", w.Attempts())
	}
	// A crash right after resets allows an immediate start.
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(2*time.Second)) {
		t.Fatal("Stopped after Running should start immediately")
	}

	// Connected resets as well.
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(10*time.Second)) {
		t.Fatal("expected start")
	}
	if w.Decide(ServiceStateStopped, false, true, t0.Add(11*time.Second)) {
		t.Fatal("connected must not start")
	}
	if w.Attempts() != 0 {
		t.Fatalf("connected did not reset attempts: %d", w.Attempts())
	}
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(11*time.Second)) {
		t.Fatal("Stopped after connected should start immediately")
	}
}

func TestWatchdogNeverStartsOnCleanStop(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var w ServiceWatchdog
	for i := 0; i < 10; i++ {
		now := t0.Add(time.Duration(i) * time.Minute)
		if w.Decide(ServiceStateStopped, true, false, now) {
			t.Fatalf("tick %d: clean-stopped service must not be started", i)
		}
	}
	if w.Attempts() != 0 {
		t.Fatalf("attempts = %d", w.Attempts())
	}
	// Once the marker is cleared (for example an explicit start failed and
	// the service crashed), the watchdog resumes immediately.
	if !w.Decide(ServiceStateStopped, false, false, t0.Add(11*time.Minute)) {
		t.Fatal("marker cleared should allow start")
	}
}

func TestWatchdogOnlyReactsToSCMStopped(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	states := []ServiceState{
		ServiceStateUnknown,
		ServiceStateStartPending,
		ServiceStateStopPending,
		ServiceStateContinuePending,
		ServiceStatePausePending,
		ServiceStatePaused,
		ServiceStateNotInstalled,
	}
	for _, st := range states {
		var w ServiceWatchdog
		if w.Decide(st, false, false, t0) {
			t.Fatalf("state %s must not trigger a start", st)
		}
		if w.Attempts() != 0 {
			t.Fatalf("state %s recorded attempts: %d", st, w.Attempts())
		}
	}
	// Paused at SCM level is not Stopped, even after a long time.
	var w ServiceWatchdog
	if w.Decide(ServiceStatePaused, false, false, t0) || w.Decide(ServiceStatePaused, false, false, t0.Add(time.Hour)) {
		t.Fatal("Paused must not trigger a start")
	}
}

func TestWatchdogBackoffCapsAtMax(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var w ServiceWatchdog
	now := t0
	for i := 0; i < 10; i++ {
		if !w.Decide(ServiceStateStopped, false, false, now) {
			t.Fatalf("attempt %d expected at %v", i, now)
		}
		next := now.Add(WatchdogBackoff(i + 1))
		if w.Decide(ServiceStateStopped, false, false, next.Add(-time.Millisecond)) {
			t.Fatalf("attempt %d fired before backoff elapsed", i+1)
		}
		now = next
	}
	if WatchdogBackoff(w.Attempts()) != watchdogMaxBackoff {
		t.Fatalf("backoff = %v, want max %v", WatchdogBackoff(w.Attempts()), watchdogMaxBackoff)
	}
}
