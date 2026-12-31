package service

import (
	"strings"
	"testing"
)

func TestServiceDACLSDDLIsLeastPrivilege(t *testing.T) {
	if err := ValidateServiceDACLSDDL(ServiceDACLSDDL); err != nil {
		t.Fatalf("ServiceDACLSDDL rejected: %v", err)
	}
	if !strings.Contains(ServiceDACLSDDL, "(A;;RP;;;IU)") {
		t.Fatalf("ServiceDACLSDDL must grant SERVICE_START to interactive users: %q", ServiceDACLSDDL)
	}
	for _, forbidden := range []string{"(A;;WP;;;IU)", "(A;;DC;;;IU)", "(A;;SD;;;IU)", "(A;;WD;;;IU)", "(A;;WO;;;IU)"} {
		if strings.Contains(ServiceDACLSDDL, forbidden) {
			t.Fatalf("ServiceDACLSDDL contains forbidden grant %q", forbidden)
		}
	}
	if !strings.Contains(ServiceDACLSDDL, "(A;;CCLCSWRPWPDTLOCRRC;;;SY)") || !strings.Contains(ServiceDACLSDDL, "(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)") {
		t.Fatalf("ServiceDACLSDDL must keep SYSTEM and Administrators control: %q", ServiceDACLSDDL)
	}
}

func TestValidateServiceDACLSDDLRejectsWeakening(t *testing.T) {
	base := ServiceDACLSDDL
	cases := []struct {
		name string
		sddl string
	}{
		{"stop granted to IU", strings.Replace(base, "(A;;RP;;;IU)", "(A;;RPWP;;;IU)", 1)},
		{"change config granted to IU", strings.Replace(base, "(A;;RP;;;IU)", "(A;;RPDC;;;IU)", 1)},
		{"delete granted to IU", strings.Replace(base, "(A;;RP;;;IU)", "(A;;RPSD;;;IU)", 1)},
		{"write dac granted to IU", strings.Replace(base, "(A;;RP;;;IU)", "(A;;RPWD;;;IU)", 1)},
		{"full control granted to IU", strings.Replace(base, "(A;;RP;;;IU)", "(A;;GA;;;IU)", 1)},
		{"start missing for IU", strings.Replace(base, "(A;;RP;;;IU)", "", 1)},
		{"start granted to service users", base + "(A;;RP;;;SU)"},
		{"start granted to authenticated users", base + "(A;;RP;;;AU)"},
		{"start granted to everyone", base + "(A;;RP;;;WD)"},
		{"SYSTEM removed", strings.Replace(base, "(A;;CCLCSWRPWPDTLOCRRC;;;SY)", "", 1)},
		{"Administrators removed", strings.Replace(base, "(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)", "", 1)},
		{"deny ACE", base + "(D;;RP;;;IU)"},
		{"hex rights", "D:(A;;0x1200a9;;;BU)"},
		{"missing prefix", "(A;;RP;;;IU)"},
		{"unterminated ACE", "D:(A;;RP;;;IU"},
		{"short ACE", "D:(A;;RP;;IU)"},
		{"empty DACL", "D:"},
	}
	for _, tc := range cases {
		if err := ValidateServiceDACLSDDL(tc.sddl); err == nil {
			t.Fatalf("%s: ValidateServiceDACLSDDL(%q) should fail", tc.name, tc.sddl)
		}
	}
}

func TestTrayExeDACLSDDL(t *testing.T) {
	if err := ValidateTrayExeDACLSDDL(TrayExeDACLSDDL); err != nil {
		t.Fatalf("TrayExeDACLSDDL rejected: %v", err)
	}
	if !strings.Contains(TrayExeDACLSDDL, "(A;;FRFX;;;BU)") {
		t.Fatalf("TrayExeDACLSDDL must grant BUILTIN\\Users RX: %q", TrayExeDACLSDDL)
	}
	base := TrayExeDACLSDDL
	cases := []struct {
		name string
		sddl string
	}{
		{"users full control", strings.Replace(base, "(A;;FRFX;;;BU)", "(A;;FA;;;BU)", 1)},
		{"users write", strings.Replace(base, "(A;;FRFX;;;BU)", "(A;;FRFXFW;;;BU)", 1)},
		{"users read only", strings.Replace(base, "(A;;FRFX;;;BU)", "(A;;FR;;;BU)", 1)},
		{"users execute only", strings.Replace(base, "(A;;FRFX;;;BU)", "(A;;FX;;;BU)", 1)},
		{"users missing", strings.Replace(base, "(A;;FRFX;;;BU)", "", 1)},
		{"authenticated users added", base + "(A;;FRFX;;;AU)"},
		{"everyone added", base + "(A;;FRFX;;;WD)"},
		{"SYSTEM removed", strings.Replace(base, "(A;;FA;;;SY)", "", 1)},
		{"Administrators removed", strings.Replace(base, "(A;;FA;;;BA)", "", 1)},
	}
	for _, tc := range cases {
		if err := ValidateTrayExeDACLSDDL(tc.sddl); err == nil {
			t.Fatalf("%s: ValidateTrayExeDACLSDDL(%q) should fail", tc.name, tc.sddl)
		}
	}
}

func TestParseDACLSDDL(t *testing.T) {
	aces, err := parseDACLSDDL(ServiceDACLSDDL)
	if err != nil {
		t.Fatal(err)
	}
	if len(aces) != 5 {
		t.Fatalf("aces = %+v", aces)
	}
	rights, err := splitSDDLRights("FRFX")
	if err != nil || len(rights) != 2 || rights[0] != "FR" || rights[1] != "FX" {
		t.Fatalf("splitSDDLRights(FRFX) = %v, %v", rights, err)
	}
	if _, err := splitSDDLRights("ABC"); err == nil {
		t.Fatal("odd-length rights should fail")
	}
	if _, err := splitSDDLRights(""); err == nil {
		t.Fatal("empty rights should fail")
	}
}
