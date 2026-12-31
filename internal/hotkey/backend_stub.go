//go:build !darwin || !cgo

package hotkey

// This build has no macOS hotkey backend: registration fails with
// ErrUnsupported and the event-tap watcher reports itself unavailable.

func osInstallCarbonHandler() error { return ErrUnsupported }

func osCarbonRegister(uint16, uint32, uint32) (uintptr, int32) { return 0, -1 }

func osCarbonUnregister(uintptr) int32 { return 0 }

func osSecureInputEnabled() bool { return false }

func osTapRun(stop <-chan struct{}, setup chan<- tapSetup, exited chan<- struct{}) {
	go func() {
		defer close(exited)
		setup <- tapSetup{err: ErrUnsupported}
		_ = stop
	}()
}
