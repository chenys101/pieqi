//go:build windows

package sandbox

import (
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSummarizeSecurityDescriptor_HardenedAndInsecureSDDL(t *testing.T) {
	const sandboxSID = "S-1-5-21-1111111111-2222222222-3333333333-1006"
	hardenedSDDL := `O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)(D;;FW;;;` + sandboxSID + `)(A;;FRFX;;;` + sandboxSID + `)`
	sd, err := windows.SecurityDescriptorFromString(hardenedSDDL)
	if err != nil {
		t.Fatalf("parse hardened SDDL: %v", err)
	}
	summary, err := summarizeSecurityDescriptor(sd, sandboxSID)
	if err != nil {
		t.Fatalf("summarize hardened: %v", err)
	}
	if err := VerifyHardenedACL(summary, true); err != nil {
		t.Fatalf("hardened summary rejected: %v summary=%+v", err, summary)
	}
	if !summary.Protected || summary.Owner != aclTrusteeAdmins || summary.InheritedACE ||
		summary.NonAdminWrite || !summary.UsersReadExec || !summary.SandboxReadExec || !summary.SandboxDenyWrite {
		t.Fatalf("unexpected hardened summary: %+v", summary)
	}
	for _, ace := range summary.ACEs {
		if strings.Contains(ace.Trustee, "S-1-5-21") {
			t.Fatalf("summary leaked raw sandbox SID: %+v", ace)
		}
	}

	// Old pqsrt-style inherited Users write ACL must be rejected.
	insecureSDDL := `O:BUD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FW;;;BU)`
	sd2, err := windows.SecurityDescriptorFromString(insecureSDDL)
	if err != nil {
		t.Fatalf("parse insecure SDDL: %v", err)
	}
	summary2, err := summarizeSecurityDescriptor(sd2, sandboxSID)
	if err != nil {
		t.Fatalf("summarize insecure: %v", err)
	}
	if summary2.Protected {
		t.Fatalf("unprotected DACL reported protected: %+v", summary2)
	}
	if !summary2.NonAdminWrite {
		t.Fatalf("Users write ACE not flagged: %+v", summary2)
	}
	if err := VerifyHardenedACL(summary2, false); err == nil {
		t.Fatalf("insecure summary passed verification: %+v", summary2)
	}
}

func TestBuildHardenedEntries_MasksAndInheritance(t *testing.T) {
	const sandboxSID = "S-1-5-21-1111111111-2222222222-3333333333-1006"
	for _, tc := range []struct {
		name      string
		isDir     bool
		wantCount int
		inherit   uint32
	}{
		{"dir-with-sandbox", true, 5, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT},
		{"file-with-sandbox", false, 5, windows.NO_INHERITANCE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := buildHardenedEntries(tc.isDir, sandboxSID)
			if err != nil {
				t.Fatalf("buildHardenedEntries: %v", err)
			}
			if len(entries) != tc.wantCount {
				t.Fatalf("entries=%d want %d", len(entries), tc.wantCount)
			}
			deny := entries[0]
			if deny.AccessMode != windows.DENY_ACCESS {
				t.Fatalf("first entry mode=%d want DENY_ACCESS", deny.AccessMode)
			}
			if uint32(deny.AccessPermissions)&setupDenyWriteMask != setupDenyWriteMask {
				t.Fatalf("sandbox deny mask=0x%x missing required write/delete bits 0x%x", deny.AccessPermissions, setupDenyWriteMask)
			}
			if uint32(deny.AccessPermissions)&(windows.FILE_READ_DATA|windows.FILE_EXECUTE) != 0 {
				t.Fatalf("sandbox deny mask=0x%x must not deny read/execute", deny.AccessPermissions)
			}
			if deny.Inheritance != tc.inherit {
				t.Fatalf("sandbox deny inheritance=0x%x want 0x%x", deny.Inheritance, tc.inherit)
			}
			sandboxAllow := entries[1]
			if sandboxAllow.AccessMode != windows.GRANT_ACCESS {
				t.Fatalf("sandbox allow mode=%d", sandboxAllow.AccessMode)
			}
			if uint32(sandboxAllow.AccessPermissions)&setupWriteMask != 0 {
				t.Fatalf("sandbox allow mask=0x%x has write bits", sandboxAllow.AccessPermissions)
			}
			if uint32(sandboxAllow.AccessPermissions)&(windows.FILE_READ_DATA|windows.FILE_EXECUTE) != (windows.FILE_READ_DATA | windows.FILE_EXECUTE) {
				t.Fatalf("sandbox allow mask=0x%x missing read/execute", sandboxAllow.AccessPermissions)
			}
			for i := 2; i < len(entries); i++ {
				if entries[i].AccessMode != windows.GRANT_ACCESS || entries[i].Inheritance != tc.inherit {
					t.Fatalf("entry[%d]=%+v", i, entries[i])
				}
			}
			// Users RX (last entry) must not have write bits.
			users := entries[len(entries)-1]
			if uint32(users.AccessPermissions)&setupWriteMask != 0 {
				t.Fatalf("Users ACE mask=0x%x has write bits", users.AccessPermissions)
			}
			if uint32(users.AccessPermissions)&(windows.FILE_READ_DATA|windows.FILE_EXECUTE) != (windows.FILE_READ_DATA | windows.FILE_EXECUTE) {
				t.Fatalf("Users ACE mask=0x%x missing read/execute", users.AccessPermissions)
			}
		})
	}

	if _, err := buildHardenedEntries(false, "S-1-5-18"); err == nil {
		t.Fatal("broad sandbox SID accepted")
	}
}

func TestRegistrySDDL_ExplicitProtectedDACL(t *testing.T) {
	sd, err := windows.SecurityDescriptorFromString(setupRegistrySDDL)
	if err != nil {
		t.Fatalf("parse registry SDDL: %v", err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("registry SDDL DACL not protected: control=0x%x", control)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		t.Fatalf("registry SDDL owner unreadable: %v", err)
	}
	if setupSIDAlias(owner.String(), "") != aclTrusteeAdmins {
		t.Fatalf("registry SDDL owner=%s want Administrators", owner.String())
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("registry SDDL DACL unreadable: %v", err)
	}
	count := int(dacl.AceCount)
	if count != 3 {
		t.Fatalf("registry SDDL ACE count=%d want 3", count)
	}
	for i := 0; i < count; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil || ace == nil {
			t.Fatalf("ACE %d unreadable: %v", i, err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatalf("ACE %d type=%d want allow", i, ace.Header.AceType)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		alias := setupSIDAlias(sid.String(), "")
		hasWrite := uint32(ace.Mask)&setupRegWriteMask != 0
		switch alias {
		case aclTrusteeSystem, aclTrusteeAdmins:
			if !hasWrite {
				t.Fatalf("%s ACE lacks full/key write bits: mask=0x%x", alias, ace.Mask)
			}
		case aclTrusteeUsers:
			if hasWrite {
				t.Fatalf("Users ACE has write/delete/wdac bits: mask=0x%x", ace.Mask)
			}
		default:
			t.Fatalf("unexpected registry ACE trustee alias=%q", alias)
		}
	}
}
