//go:build windows

package service

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	serviceStateKeyPath = `SOFTWARE\LanInput`
	cleanStopValueName  = "CleanStop"
)

// MarkServiceCleanStop records that the service is stopping cleanly (explicit
// stop command, sc stop or system shutdown). The tray watchdog reads this
// marker and does not auto-restart a service the user deliberately stopped. A
// crash never writes the marker, so abnormal stops are restarted.
func MarkServiceCleanStop() error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, serviceStateKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open HKLM\\%s: %w", serviceStateKeyPath, err)
	}
	defer k.Close()
	if err := k.SetDWordValue(cleanStopValueName, 1); err != nil {
		return fmt.Errorf("write %s: %w", cleanStopValueName, err)
	}
	return nil
}

// ClearServiceCleanStop removes the clean-stop marker (service starting,
// install or explicit start).
func ClearServiceCleanStop() error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceStateKeyPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	err = k.DeleteValue(cleanStopValueName)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// ServiceCleanStopMarker reports whether the clean-stop marker is set.
func ServiceCleanStopMarker() (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceStateKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(cleanStopValueName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return v != 0, nil
}

// RemoveServiceStateKey deletes HKLM\SOFTWARE\LanInput (used by uninstall).
func RemoveServiceStateKey() error {
	err := registry.DeleteKey(registry.LOCAL_MACHINE, serviceStateKeyPath)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// QueryServiceState returns the SCM state and process id using minimal access
// rights (SC_MANAGER_CONNECT + SERVICE_QUERY_STATUS) so a normal-user tray
// process can call it without Administrator privileges.
func QueryServiceState() (ServiceState, uint32, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return ServiceStateUnknown, 0, fmt.Errorf("open service manager: %w", err)
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return ServiceStateUnknown, 0, err
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return ServiceStateNotInstalled, 0, nil
		}
		return ServiceStateUnknown, 0, fmt.Errorf("open service %s: %w", ServiceName, err)
	}
	defer windows.CloseServiceHandle(h)
	var st windows.SERVICE_STATUS_PROCESS
	var needed uint32
	if err := windows.QueryServiceStatusEx(h, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&st)), uint32(unsafe.Sizeof(st)), &needed); err != nil {
		return ServiceStateUnknown, 0, fmt.Errorf("query service %s: %w", ServiceName, err)
	}
	return serviceStateFromSCM(st.CurrentState), st.ProcessId, nil
}

func serviceStateFromSCM(state uint32) ServiceState {
	switch state {
	case windows.SERVICE_STOPPED:
		return ServiceStateStopped
	case windows.SERVICE_START_PENDING:
		return ServiceStateStartPending
	case windows.SERVICE_STOP_PENDING:
		return ServiceStateStopPending
	case windows.SERVICE_RUNNING:
		return ServiceStateRunning
	case windows.SERVICE_CONTINUE_PENDING:
		return ServiceStateContinuePending
	case windows.SERVICE_PAUSE_PENDING:
		return ServiceStatePausePending
	case windows.SERVICE_PAUSED:
		return ServiceStatePaused
	default:
		return ServiceStateUnknown
	}
}

// TryStartService asks the SCM to start LanInputService with only
// SERVICE_START (plus SERVICE_QUERY_STATUS) access, which install grants to
// interactive users through ServiceDACLSDDL. It never requests stop, delete
// or configuration rights.
func TryStartService() error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("open service manager: %w", err)
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return fmt.Errorf("service %s is not installed: %w", ServiceName, err)
		}
		return fmt.Errorf("open service %s for start: %w", ServiceName, err)
	}
	defer windows.CloseServiceHandle(h)
	if err := windows.StartService(h, 0, nil); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("start service: %w", err)
	}
	return nil
}
