//go:build windows

package service

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	advapi32                     = windows.NewLazySystemDLL("advapi32.dll")
	procSetFileSecurityW         = advapi32.NewProc("SetFileSecurityW")
	procSetServiceObjectSecurity = advapi32.NewProc("SetServiceObjectSecurity")

	procWTSQuerySessionInformationW = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")
)

// registryRunStore implements AutostartStore over one user's Run registry key.
type registryRunStore struct {
	key registry.Key
}

func (s *registryRunStore) Get(name string) (string, bool, error) {
	v, _, err := s.key.GetStringValue(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return v, true, nil
}

func (s *registryRunStore) Set(name, value string) error {
	return s.key.SetStringValue(name, value)
}

func (s *registryRunStore) Delete(name string) error {
	err := s.key.DeleteValue(name)
	if err != nil && errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

func (s *registryRunStore) Close() { _ = s.key.Close() }

func openRegistryRunStore(root registry.Key, path string, create bool) (*registryRunStore, error) {
	if create {
		k, _, err := registry.CreateKey(root, path, registry.QUERY_VALUE|registry.SET_VALUE)
		if err != nil {
			return nil, err
		}
		return &registryRunStore{key: k}, nil
	}
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	return &registryRunStore{key: k}, nil
}

// CurrentUserRunStore opens (creating when needed) the Run key of the
// elevated user running install/uninstall (HKCU).
func CurrentUserRunStore() (*registryRunStore, error) {
	s, err := openRegistryRunStore(registry.CURRENT_USER, AutostartRunKeyPath, true)
	if err != nil {
		return nil, fmt.Errorf("open HKCU\\%s: %w", AutostartRunKeyPath, err)
	}
	return s, nil
}

// OpenCurrentUserRunStore opens the existing HKCU Run key without creating it
// (used by status and uninstall).
func OpenCurrentUserRunStore() (*registryRunStore, error) {
	s, err := openRegistryRunStore(registry.CURRENT_USER, AutostartRunKeyPath, false)
	if err != nil {
		return nil, fmt.Errorf("open HKCU\\%s: %w", AutostartRunKeyPath, err)
	}
	return s, nil
}

// UserRunStore opens (creating when needed) the Run key of a loaded user hive
// HKEY_USERS\<sid>. install uses it when the active console user differs from
// the elevated account running install.
func UserRunStore(sid string) (*registryRunStore, error) {
	if !validUserSID(sid) {
		return nil, fmt.Errorf("service: invalid user SID %q", sid)
	}
	path := sid + `\` + AutostartRunKeyPath
	s, err := openRegistryRunStore(registry.USERS, path, true)
	if err != nil {
		return nil, fmt.Errorf("open HKEY_USERS\\%s: %w", path, err)
	}
	return s, nil
}

// openUserRunStore opens an existing Run key of a loaded user hive.
func openUserRunStore(sid string) (*registryRunStore, error) {
	if !validUserSID(sid) {
		return nil, fmt.Errorf("service: invalid user SID %q", sid)
	}
	path := sid + `\` + AutostartRunKeyPath
	s, err := openRegistryRunStore(registry.USERS, path, false)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// currentUserSID returns the SID of the user running this process.
func currentUserSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("token user: %w", err)
	}
	if u.User.Sid == nil {
		return "", errors.New("token has no user SID")
	}
	return u.User.Sid.String(), nil
}

const (
	wtsCurrentServerHandle = 0
	wtsUserName            = 5
	wtsDomainName          = 7
)

func wtsSessionString(sessionID uint32, class uint32) (string, error) {
	var buf *uint16
	var n uint32
	r, _, err := procWTSQuerySessionInformationW.Call(
		wtsCurrentServerHandle, uintptr(sessionID), uintptr(class),
		uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)),
	)
	if r == 0 {
		return "", err
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	if buf == nil || n == 0 {
		return "", nil
	}
	return strings.TrimSpace(windows.UTF16PtrToString(buf)), nil
}

// activeConsoleUserSID returns the SID of the user logged on to the active
// console session, or "" when nobody is logged on (logon screen).
func activeConsoleUserSID() (string, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	if session == 0 || session == sessionNone {
		return "", nil
	}
	return sessionUserNameSID(session)
}

// sessionUserAccount returns "DOMAIN\user" (or "user" when no domain is
// reported) for the user logged on to sessionID, or "" when nobody is logged
// on (for example the logon screen).
func sessionUserAccount(sessionID uint32) (string, error) {
	user, err := wtsSessionString(sessionID, wtsUserName)
	if err != nil {
		return "", fmt.Errorf("query session %d user: %w", sessionID, err)
	}
	if user == "" {
		return "", nil
	}
	domain, _ := wtsSessionString(sessionID, wtsDomainName)
	if domain == "" {
		return user, nil
	}
	return domain + `\` + user, nil
}

// sessionUserNameSID returns the SID of the user logged on to sessionID, or
// "" when nobody is logged on (for example the logon screen).
func sessionUserNameSID(sessionID uint32) (string, error) {
	account, err := sessionUserAccount(sessionID)
	if err != nil {
		return "", err
	}
	if account == "" {
		return "", nil
	}
	sid, _, _, err := windows.LookupSID("", account)
	if err != nil {
		return "", fmt.Errorf("lookup %s: %w", account, err)
	}
	return sid.String(), nil
}

// EnsureTrayExeACL applies TrayExeDACLSDDL to path so BUILTIN\Users can read
// and execute the tray executable regardless of how it was copied into the
// install directory (for example Move-Item from Temp drops the inherited
// Program Files ACL and breaks the tray with "access denied").
func EnsureTrayExeACL(path string) error {
	if err := ValidateTrayExeDACLSDDL(TrayExeDACLSDDL); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(TrayExeDACLSDDL)
	if err != nil {
		return fmt.Errorf("build tray executable ACL: %w", err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	r, _, callErr := procSetFileSecurityW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(windows.DACL_SECURITY_INFORMATION),
		uintptr(unsafe.Pointer(sd)),
	)
	if r == 0 {
		return fmt.Errorf("set ACL on %s: %w", path, callErr)
	}
	return nil
}

// ApplyServiceDACL sets the service SCM object's DACL to ServiceDACLSDDL.
// The handle must have WRITE_DAC access (install runs elevated).
func ApplyServiceDACL(handle windows.Handle) error {
	if err := ValidateServiceDACLSDDL(ServiceDACLSDDL); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(ServiceDACLSDDL)
	if err != nil {
		return fmt.Errorf("build service ACL: %w", err)
	}
	r, _, callErr := procSetServiceObjectSecurity.Call(
		uintptr(handle),
		uintptr(windows.DACL_SECURITY_INFORMATION),
		uintptr(unsafe.Pointer(sd)),
	)
	if r == 0 {
		return fmt.Errorf("set service DACL: %w", callErr)
	}
	return nil
}
