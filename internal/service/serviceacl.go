package service

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// ServiceDACLSDDL is the DACL install applies to the LanInputService SCM
	// object. It matches the Windows default service DACL (SYSTEM and
	// Administrators full control, Interactive Users and Service Users may
	// query status/config) and adds exactly one right: SERVICE_START (RP)
	// for Interactive Users. Interactive users still cannot stop, delete,
	// reconfigure or pause the service.
	ServiceDACLSDDL = "D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)(A;;CCLCSWLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)(A;;RP;;;IU)"

	// TrayExeDACLSDDL is the protected DACL install applies to
	// lan-input-tray.exe: SYSTEM and Administrators full control and
	// BUILTIN\Users read+execute only, so a normal user can launch the tray
	// even after the file was copied over in a way that dropped inherited
	// ACLs.
	TrayExeDACLSDDL = "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)"
)

type sddlACE struct {
	Type   string
	Flags  string
	Rights string
	SID    string
}

// parseDACLSDDL parses a simple DACL SDDL string of the form
// D:[P](A;;RIGHTS;;;SID)... into its ACEs. It only understands the ACE shape
// used by ServiceDACLSDDL and TrayExeDACLSDDL; anything else is rejected.
func parseDACLSDDL(sddl string) ([]sddlACE, error) {
	s := strings.TrimSpace(sddl)
	if !strings.HasPrefix(s, "D:") {
		return nil, fmt.Errorf("sddl %q: missing D: prefix", sddl)
	}
	rest := s[2:]
	if strings.HasPrefix(rest, "P") {
		rest = rest[1:]
	}
	if rest == "" {
		return nil, fmt.Errorf("sddl %q: empty DACL", sddl)
	}
	var aces []sddlACE
	for len(rest) > 0 {
		if rest[0] != '(' {
			return nil, fmt.Errorf("sddl %q: expected '(' at %q", sddl, rest)
		}
		end := strings.IndexByte(rest, ')')
		if end < 0 {
			return nil, fmt.Errorf("sddl %q: unterminated ACE", sddl)
		}
		body := rest[1:end]
		parts := strings.Split(body, ";")
		if len(parts) != 6 {
			return nil, fmt.Errorf("sddl %q: ACE %q has %d fields, want 6", sddl, body, len(parts))
		}
		aces = append(aces, sddlACE{Type: parts[0], Flags: parts[1], Rights: parts[2], SID: parts[5]})
		rest = rest[end+1:]
	}
	return aces, nil
}

// splitSDDLRights splits an SDDL access-rights field into its two-letter
// right codes (for example FRFX -> FR, FX).
func splitSDDLRights(rights string) ([]string, error) {
	r := strings.ToUpper(strings.TrimSpace(rights))
	if r == "" {
		return nil, errors.New("empty rights")
	}
	if strings.HasPrefix(r, "0X") {
		return nil, fmt.Errorf("hex rights %q are not supported by the validator", rights)
	}
	if len(r)%2 != 0 {
		return nil, fmt.Errorf("rights %q are not pairs of SDDL codes", rights)
	}
	out := make([]string, 0, len(r)/2)
	for i := 0; i < len(r); i += 2 {
		out = append(out, r[i:i+2])
	}
	return out, nil
}

func hasRight(rights []string, want string) bool {
	for _, r := range rights {
		if r == want {
			return true
		}
	}
	return false
}

var (
	serviceQueryRights     = map[string]bool{"CC": true, "LC": true, "SW": true, "LO": true, "CR": true, "RC": true}
	serviceForbiddenRights = map[string]bool{
		"DC": true, "WP": true, "DT": true, "SD": true, "WD": true, "WO": true,
		"GA": true, "GW": true, "KA": true, "FA": true, "FW": true,
	}
)

// ValidateServiceDACLSDDL checks that sddl keeps SYSTEM and Administrators
// access, grants SERVICE_START (RP) to interactive users (IU), and never
// grants stop, delete, reconfiguration or ACL-change rights to non-admin
// trustees.
func ValidateServiceDACLSDDL(sddl string) error {
	aces, err := parseDACLSDDL(sddl)
	if err != nil {
		return err
	}
	var seenSY, seenBA, seenIUStart bool
	for _, ace := range aces {
		if ace.Type != "A" {
			return fmt.Errorf("service DACL: unsupported ACE type %q", ace.Type)
		}
		rights, err := splitSDDLRights(ace.Rights)
		if err != nil {
			return fmt.Errorf("service DACL: %w", err)
		}
		switch ace.SID {
		case "SY":
			seenSY = true
		case "BA":
			seenBA = true
		case "IU":
			for _, r := range rights {
				if serviceForbiddenRights[r] || (!serviceQueryRights[r] && r != "RP") {
					return fmt.Errorf("service DACL grants %s to interactive users (IU); only query rights and SERVICE_START (RP) are allowed", r)
				}
				if r == "RP" {
					seenIUStart = true
				}
			}
		case "SU":
			for _, r := range rights {
				if serviceForbiddenRights[r] || r == "RP" {
					return fmt.Errorf("service DACL grants %s to service users (SU)", r)
				}
			}
		default:
			return fmt.Errorf("service DACL grants access to unexpected trustee %q", ace.SID)
		}
	}
	if !seenSY || !seenBA {
		return errors.New("service DACL must keep SYSTEM (SY) and Administrators (BA) access")
	}
	if !seenIUStart {
		return errors.New("service DACL must grant SERVICE_START (RP) to interactive users (IU)")
	}
	return nil
}

// ValidateTrayExeDACLSDDL checks that sddl keeps SYSTEM and Administrators
// full control and grants BUILTIN\Users read+execute (FRFX) without any write
// or ACL-change right.
func ValidateTrayExeDACLSDDL(sddl string) error {
	aces, err := parseDACLSDDL(sddl)
	if err != nil {
		return err
	}
	var seenSY, seenBA, seenUsersRX bool
	for _, ace := range aces {
		if ace.Type != "A" {
			return fmt.Errorf("tray exe DACL: unsupported ACE type %q", ace.Type)
		}
		rights, err := splitSDDLRights(ace.Rights)
		if err != nil {
			return fmt.Errorf("tray exe DACL: %w", err)
		}
		switch ace.SID {
		case "SY":
			seenSY = true
		case "BA":
			seenBA = true
		case "BU":
			var hasRead, hasExec bool
			for _, r := range rights {
				switch r {
				case "FR":
					hasRead = true
				case "FX":
					hasExec = true
				default:
					return fmt.Errorf("tray exe DACL grants unexpected right %s to BUILTIN\\Users", r)
				}
			}
			if !hasRead || !hasExec {
				return errors.New("tray exe DACL must grant BUILTIN\\Users read+execute (FRFX)")
			}
			seenUsersRX = true
		default:
			return fmt.Errorf("tray exe DACL grants access to unexpected trustee %q", ace.SID)
		}
	}
	if !seenSY || !seenBA {
		return errors.New("tray exe DACL must keep SYSTEM (SY) and Administrators (BA) access")
	}
	if !seenUsersRX {
		return errors.New("tray exe DACL must grant BUILTIN\\Users read+execute (FRFX)")
	}
	return nil
}
