//go:build windows

package doctor

import (
	"errors"

	"golang.org/x/sys/windows"
)

// hardenStageDir protects the token-probe staging directory with an explicit
// protected DACL: current host user + SYSTEM full control, sandbox principal
// read+execute only (no write/append/delete/delete-child/write-dac/owner).
func hardenStageDir(path, sandboxSID string) error {
	return setProtectedStageDACL(path, sandboxSID, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
}

// hardenStageFile protects the staged token-probe executable itself with the
// same explicit protected DACL (no inheritance flags).
func hardenStageFile(path, sandboxSID string) error {
	return setProtectedStageDACL(path, sandboxSID, windows.NO_INHERITANCE)
}

func setProtectedStageDACL(path, sandboxSID string, inheritance uint32) error {
	sandbox, err := windows.StringToSid(sandboxSID)
	if err != nil {
		return errors.New("stage acl: invalid sandbox sid")
	}
	system, err := windows.StringToSid("S-1-5-18")
	if err != nil {
		return errors.New("stage acl: cannot build system sid")
	}
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return errors.New("stage acl: cannot open current process token")
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return errors.New("stage acl: cannot read current user sid")
	}
	userSID, err := tu.User.Sid.Copy()
	if err != nil {
		return errors.New("stage acl: cannot copy current user sid")
	}

	const (
		// FILE_ALL_ACCESS
		fullAccess = windows.ACCESS_MASK(windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF)
		// FILE_GENERIC_READ | FILE_GENERIC_EXECUTE: read/list/execute only.
		readExecAccess = windows.ACCESS_MASK(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE)
	)
	entries := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: fullAccess,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(userSID),
			},
		},
		{
			AccessPermissions: fullAccess,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
				TrusteeValue: windows.TrusteeValueFromSID(system),
			},
		},
		{
			AccessPermissions: readExecAccess,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(sandbox),
			},
		},
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return errors.New("stage acl: cannot build dacl")
	}
	err = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil,
	)
	if err != nil {
		return errors.New("stage acl: cannot set protected dacl")
	}
	return nil
}
