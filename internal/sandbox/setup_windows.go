//go:build windows

package sandbox

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unsafe"

	"github.com/chenys101/pieqi/sandboxd/trust"
	"golang.org/x/sys/windows"
	"pieqi/internal/exechide"
)

const (
	setupSIDSystem         = "S-1-5-18"
	setupSIDAdministrators = "S-1-5-32-544"
	setupSIDUsers          = "S-1-5-32-545"
	setupSIDAuthUsers      = "S-1-5-11"

	setupFileDeleteChild = 0x40

	// setupDenyWriteMask is the explicit DENY mask for srt-sandbox:
	// Write/Append/WriteEA/WriteAttributes/Delete/DeleteChild/WriteDAC/WriteOwner.
	// It deliberately excludes read/execute bits so RX remains allowed.
	setupDenyWriteMask uint32 = windows.FILE_WRITE_DATA |
		windows.FILE_APPEND_DATA |
		windows.FILE_WRITE_EA |
		windows.FILE_WRITE_ATTRIBUTES |
		windows.DELETE |
		setupFileDeleteChild |
		windows.WRITE_DAC |
		windows.WRITE_OWNER

	// setupWriteMask is the read-back violation mask (includes generic write/all).
	setupWriteMask uint32 = setupDenyWriteMask | windows.GENERIC_WRITE | windows.GENERIC_ALL

	setupFullAccess uint32 = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF
	setupReadExec   uint32 = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE

	// setupRegistrySDDL: Owner Administrators; protected DACL; SYSTEM and
	// Administrators KEY_ALL_ACCESS; Users KEY_READ only (no write/delete/WDAC).
	setupRegistrySDDL = `O:BAD:P(A;CI;KA;;;SY)(A;CI;KA;;;BA)(A;CI;KR;;;BU)`

	// Registry write/delete/permission bits. Deliberately excludes read/query/
	// notify bits so Users:KEY_READ is not misclassified as write.
	setupRegWriteMask = uint32(0x2) | // KEY_SET_VALUE
		uint32(0x4) | // KEY_CREATE_SUB_KEY
		uint32(0x20) | // KEY_CREATE_LINK
		uint32(0x10000) | // DELETE
		uint32(0x40000) | // WRITE_DAC
		uint32(0x80000) // WRITE_OWNER
)

var (
	setupAdvapi32         = windows.NewLazySystemDLL("advapi32.dll")
	procSetupSDToString   = setupAdvapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	procSetupRegCreateKey = setupAdvapi32.NewProc("RegCreateKeyExW")
	procSetupRegSetSec    = setupAdvapi32.NewProc("RegSetKeySecurity")
	procSetupRegGetSec    = setupAdvapi32.NewProc("RegGetKeySecurity")
	procSetupRegSetValue  = setupAdvapi32.NewProc("RegSetValueExW")
	procSetupRegDeleteKey = setupAdvapi32.NewProc("RegDeleteKeyExW")
)

type platformElevationChecker struct{}

// NewPlatformElevationChecker returns the production elevation checker.
func NewPlatformElevationChecker() ElevationChecker { return platformElevationChecker{} }

func (platformElevationChecker) IsElevated() (bool, error) {
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false, err
	}
	defer tok.Close()
	return tok.IsElevated(), nil
}

type platformACLController struct{}

// NewPlatformACLController returns the production protected-DACL controller.
func NewPlatformACLController() ACLController { return platformACLController{} }

func (platformACLController) Inspect(path, sandboxSID string) (ACLState, error) {
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return ACLState{}, err
	}
	summary, err := summarizeSecurityDescriptor(sd, sandboxSID)
	if err != nil {
		return ACLState{}, err
	}
	sddl, err := securityDescriptorToSDDL(sd)
	if err != nil {
		return ACLState{}, err
	}
	return ACLState{SDDL: sddl, Summary: summary}, nil
}

func (platformACLController) Harden(path string, opts ACLHardenOptions) (ACLState, error) {
	clean, err := trust.ValidateTrustPath(path)
	if err != nil {
		return ACLState{}, err
	}
	if err := trust.CheckPathNoReparse(clean); err != nil {
		return ACLState{}, err
	}
	entries, err := buildHardenedEntries(opts.IsDir, opts.SandboxSID)
	if err != nil {
		return ACLState{}, err
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return ACLState{}, err
	}
	admins, err := windows.StringToSid(setupSIDAdministrators)
	if err != nil {
		return ACLState{}, err
	}
	oldSD, err := windows.GetNamedSecurityInfo(
		clean,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return ACLState{}, err
	}
	owner, _, oerr := oldSD.Owner()
	ownerTrusted := oerr == nil && owner != nil &&
		(strings.EqualFold(owner.String(), setupSIDSystem) || strings.EqualFold(owner.String(), setupSIDAdministrators))

	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	var ownerArg *windows.SID
	if !ownerTrusted {
		info |= windows.OWNER_SECURITY_INFORMATION
		ownerArg = admins
	}
	if err := windows.SetNamedSecurityInfo(clean, windows.SE_FILE_OBJECT, info, ownerArg, nil, acl, nil); err != nil {
		return ACLState{}, err
	}
	return platformACLController{}.Inspect(clean, opts.SandboxSID)
}

func (platformACLController) Restore(path string, state ACLState) error {
	clean, err := trust.ValidateTrustPath(path)
	if err != nil {
		return err
	}
	sddl := strings.TrimSpace(state.SDDL)
	if sddl == "" {
		return errors.New("no previous ACL state to restore")
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.OWNER_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		info |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		info |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(clean, windows.SE_FILE_OBJECT, info, owner, nil, dacl, nil)
}

func buildHardenedEntries(isDir bool, sandboxSID string) ([]windows.EXPLICIT_ACCESS, error) {
	system, err := windows.StringToSid(setupSIDSystem)
	if err != nil {
		return nil, err
	}
	admins, err := windows.StringToSid(setupSIDAdministrators)
	if err != nil {
		return nil, err
	}
	users, err := windows.StringToSid(setupSIDUsers)
	if err != nil {
		return nil, err
	}
	inheritance := uint32(windows.NO_INHERITANCE)
	if isDir {
		inheritance = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	trustee := func(sid *windows.SID, typ windows.TRUSTEE_TYPE) windows.TRUSTEE {
		return windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  typ,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		}
	}
	var entries []windows.EXPLICIT_ACCESS
	if sid := strings.TrimSpace(sandboxSID); sid != "" {
		if err := ValidateSandboxSID(sid); err != nil {
			return nil, err
		}
		sandbox, err := windows.StringToSid(sid)
		if err != nil {
			return nil, err
		}
		// Explicit DENY first, then allow RX only.
		entries = append(entries,
			windows.EXPLICIT_ACCESS{
				AccessPermissions: windows.ACCESS_MASK(setupDenyWriteMask),
				AccessMode:        windows.DENY_ACCESS,
				Inheritance:       inheritance,
				Trustee:           trustee(sandbox, windows.TRUSTEE_IS_USER),
			},
			windows.EXPLICIT_ACCESS{
				AccessPermissions: windows.ACCESS_MASK(setupReadExec),
				AccessMode:        windows.GRANT_ACCESS,
				Inheritance:       inheritance,
				Trustee:           trustee(sandbox, windows.TRUSTEE_IS_USER),
			},
		)
	}
	entries = append(entries,
		windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.ACCESS_MASK(setupFullAccess),
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee(system, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
		},
		windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.ACCESS_MASK(setupFullAccess),
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee(admins, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
		},
		windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.ACCESS_MASK(setupReadExec),
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee(users, windows.TRUSTEE_IS_WELL_KNOWN_GROUP),
		},
	)
	return entries, nil
}

func securityDescriptorToSDDL(sd *windows.SECURITY_DESCRIPTOR) (string, error) {
	if sd == nil {
		return "", errors.New("security descriptor is missing")
	}
	var out *uint16
	var outLen uint32
	info := uint32(windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION)
	r1, _, _ := procSetupSDToString.Call(
		uintptr(unsafe.Pointer(sd)),
		1,
		uintptr(info),
		uintptr(unsafe.Pointer(&out)),
		uintptr(unsafe.Pointer(&outLen)),
	)
	if r1 == 0 {
		return "", errors.New("cannot convert security descriptor to SDDL")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out)))
	return windows.UTF16PtrToString(out), nil
}

func summarizeSecurityDescriptor(sd *windows.SECURITY_DESCRIPTOR, sandboxSID string) (ACLSummary, error) {
	if sd == nil {
		return ACLSummary{}, errors.New("security descriptor is missing")
	}
	control, _, err := sd.Control()
	if err != nil {
		return ACLSummary{}, err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return ACLSummary{}, errors.New("security descriptor owner is unreadable")
	}
	summary := ACLSummary{
		Protected: control&windows.SE_DACL_PROTECTED != 0,
		Owner:     setupSIDAlias(owner.String(), sandboxSID),
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return summary, errors.New("security descriptor DACL is unreadable")
	}
	count := int(dacl.AceCount)
	for i := 0; i < count; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil || ace == nil {
			return summary, errors.New("security descriptor ACE is unreadable")
		}
		typ := aclTypeOther
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			typ = aclTypeAllow
		case windows.ACCESS_DENIED_ACE_TYPE:
			typ = aclTypeDeny
		}
		mask := uint32(ace.Mask)
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		trustee := setupSIDAlias(sid.String(), sandboxSID)
		inherited := ace.Header.AceFlags&windows.INHERITED_ACE != 0
		write := mask&setupWriteMask != 0
		readExec := mask&(windows.FILE_READ_DATA|windows.FILE_EXECUTE) == (windows.FILE_READ_DATA | windows.FILE_EXECUTE)
		access := aclAccessMixed
		switch {
		case mask&setupFullAccess == setupFullAccess:
			access = aclAccessFull
		case readExec && !write:
			access = aclAccessReadExecute
		case write && !readExec:
			access = aclAccessWrite
		}
		summary.ACEs = append(summary.ACEs, ACLACE{
			Type: typ, Trustee: trustee, Access: access,
			ReadExec: readExec, Write: write, Inherited: inherited,
		})
		if inherited {
			summary.InheritedACE = true
		}
		if typ == aclTypeAllow && write && trustee != aclTrusteeSystem && trustee != aclTrusteeAdmins {
			summary.NonAdminWrite = true
		}
		if typ == aclTypeAllow && readExec && !write {
			switch trustee {
			case aclTrusteeUsers, aclTrusteeAuthUsers:
				summary.UsersReadExec = true
			case aclTrusteeSandbox:
				summary.SandboxReadExec = true
			}
		}
		if typ == aclTypeDeny && write && trustee == aclTrusteeSandbox {
			summary.SandboxDenyWrite = true
		}
	}
	return summary, nil
}

func setupSIDAlias(sid, sandboxSID string) string {
	s := strings.TrimSpace(sid)
	if s == "" {
		return aclTrusteeOther
	}
	if sandbox := strings.TrimSpace(sandboxSID); sandbox != "" && strings.EqualFold(s, sandbox) {
		return aclTrusteeSandbox
	}
	switch strings.ToUpper(s) {
	case setupSIDSystem:
		return aclTrusteeSystem
	case setupSIDAdministrators:
		return aclTrusteeAdmins
	case setupSIDUsers:
		return aclTrusteeUsers
	case setupSIDAuthUsers:
		return aclTrusteeAuthUsers
	default:
		return aclTrusteeOther
	}
}

type platformSetupRegistry struct{}

// NewPlatformSetupRegistry returns the production 64-bit HKLM registry writer.
func NewPlatformSetupRegistry() SetupRegistry { return platformSetupRegistry{} }

func (platformSetupRegistry) Read() (SrtContract, bool, error) {
	return trust.NewPlatformSrtRegistryReader().ReadSrtContract()
}

func (platformSetupRegistry) EnsureKey() (bool, error) {
	subkey, err := windows.UTF16PtrFromString(trust.SrtRegistrySubkey)
	if err != nil {
		return false, err
	}
	var h windows.Handle
	var disposition uint32
	r1, _, _ := procSetupRegCreateKey.Call(
		uintptr(windows.HKEY_LOCAL_MACHINE),
		uintptr(unsafe.Pointer(subkey)),
		0,
		0,
		0,
		uintptr(windows.KEY_ALL_ACCESS|windows.KEY_WOW64_64KEY),
		0,
		uintptr(unsafe.Pointer(&h)),
		uintptr(unsafe.Pointer(&disposition)),
	)
	if r1 != 0 {
		return false, fmt.Errorf("RegCreateKeyExW failed with code %d", r1)
	}
	defer func() { _ = windows.RegCloseKey(h) }()
	created := disposition == 1 // REG_CREATED_NEW_KEY

	sd, err := windows.SecurityDescriptorFromString(setupRegistrySDDL)
	if err != nil {
		if created {
			_ = platformSetupRegistry{}.DeleteKey()
		}
		return false, err
	}
	info := windows.OWNER_SECURITY_INFORMATION |
		windows.DACL_SECURITY_INFORMATION |
		windows.PROTECTED_DACL_SECURITY_INFORMATION
	r2, _, _ := procSetupRegSetSec.Call(uintptr(h), uintptr(info), uintptr(unsafe.Pointer(sd)))
	if r2 != 0 {
		if created {
			_ = platformSetupRegistry{}.DeleteKey()
		}
		return false, fmt.Errorf("RegSetKeySecurity failed with code %d", r2)
	}
	if err := verifyRegistrySecurity(h); err != nil {
		if created {
			_ = platformSetupRegistry{}.DeleteKey()
		}
		return false, err
	}
	return created, nil
}

func verifyRegistrySecurity(h windows.Handle) error {
	info := uint32(windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION)
	var size uint32
	r, _, _ := procSetupRegGetSec.Call(uintptr(h), uintptr(info), 0, uintptr(unsafe.Pointer(&size)))
	if r != 0 && r != 122 { // 122 = ERROR_INSUFFICIENT_BUFFER
		return fmt.Errorf("RegGetKeySecurity sizing failed with code %d", r)
	}
	if size == 0 {
		return errors.New("registry security descriptor is empty")
	}
	buf := make([]byte, size)
	r, _, _ = procSetupRegGetSec.Call(
		uintptr(h),
		uintptr(info),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 {
		return fmt.Errorf("RegGetKeySecurity failed with code %d", r)
	}
	sd := (*windows.SECURITY_DESCRIPTOR)(unsafe.Pointer(&buf[0]))
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("registry key DACL is not protected")
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("registry key owner is unreadable")
	}
	if setupSIDAlias(owner.String(), "") != aclTrusteeAdmins {
		return errors.New("registry key owner is not Administrators")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return errors.New("registry key DACL is unreadable")
	}
	count := int(dacl.AceCount)
	for i := 0; i < count; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil || ace == nil {
			return errors.New("registry key ACE is unreadable")
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			if uint32(ace.Mask)&setupRegWriteMask == 0 {
				continue
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			alias := setupSIDAlias(sid.String(), "")
			if alias != aclTrusteeSystem && alias != aclTrusteeAdmins {
				return errors.New("registry key DACL grants non-admin write access")
			}
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		default:
			return errors.New("registry key DACL contains unsupported ACE type")
		}
	}
	return nil
}

func openSetupRegistryKey(access uint32) (windows.Handle, error) {
	subkey, err := windows.UTF16PtrFromString(trust.SrtRegistrySubkey)
	if err != nil {
		return 0, err
	}
	var h windows.Handle
	if err := windows.RegOpenKeyEx(
		windows.HKEY_LOCAL_MACHINE,
		subkey,
		0,
		access|windows.KEY_WOW64_64KEY,
		&h,
	); err != nil {
		return 0, err
	}
	return h, nil
}

func regSetValue(h windows.Handle, name string, typ uint32, data []byte) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var dataPtr uintptr
	if len(data) > 0 {
		dataPtr = uintptr(unsafe.Pointer(&data[0]))
	}
	r, _, _ := procSetupRegSetValue.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(typ),
		dataPtr,
		uintptr(len(data)),
	)
	if r != 0 {
		return fmt.Errorf("RegSetValueExW failed with code %d", r)
	}
	return nil
}

func (platformSetupRegistry) WriteDWORD(name string, value uint32) error {
	h, err := openSetupRegistryKey(windows.KEY_SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = windows.RegCloseKey(h) }()
	var data [4]byte
	binary.LittleEndian.PutUint32(data[:], value)
	return regSetValue(h, name, windows.REG_DWORD, data[:])
}

func (platformSetupRegistry) WriteString(name, value string) error {
	h, err := openSetupRegistryKey(windows.KEY_SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = windows.RegCloseKey(h) }()
	u16, err := windows.UTF16FromString(value)
	if err != nil {
		return err
	}
	data := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(data[i*2:], v)
	}
	return regSetValue(h, name, windows.REG_SZ, data)
}

func (platformSetupRegistry) DeleteKey() error {
	subkey, err := windows.UTF16PtrFromString(trust.SrtRegistrySubkey)
	if err != nil {
		return err
	}
	r, _, _ := procSetupRegDeleteKey.Call(
		uintptr(windows.HKEY_LOCAL_MACHINE),
		uintptr(unsafe.Pointer(subkey)),
		uintptr(windows.KEY_WOW64_64KEY),
		0,
	)
	if r == 2 || r == 3 { // ERROR_FILE_NOT_FOUND / ERROR_PATH_NOT_FOUND
		return nil
	}
	if r != 0 {
		return fmt.Errorf("RegDeleteKeyExW failed with code %d", r)
	}
	return nil
}

// DefaultPlatformSIDDiscoverer returns the production SID discoverer. It
// executes srt-win status only after trust verification (DiscoverSandboxSID
// verifies trust internally as well) and must only be called after setup's
// trust step.
func DefaultPlatformSIDDiscoverer() func(string) (string, error) {
	return func(srtWinPath string) (string, error) {
		return DiscoverSandboxSID(srtWinPath, 10*time.Second)
	}
}

// DefaultPlatformExeStatusQuerier queries the verified srt-win executable for
// its version (read-only `--version`). It must only be called after trust.
func DefaultPlatformExeStatusQuerier() func(string) (SrtWinStatus, error) {
	return func(srtWinPath string) (SrtWinStatus, error) {
		exe := strings.TrimSpace(srtWinPath)
		if exe == "" {
			return SrtWinStatus{}, errors.New("srt-win path is empty")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "--version")
		exechide.Command(cmd)
		out, err := cmd.Output()
		if err != nil {
			return SrtWinStatus{}, err
		}
		return SrtWinStatus{Version: parseSrtWinVersionOutput(string(out))}, nil
	}
}

func parseSrtWinVersionOutput(out string) string {
	line := strings.TrimSpace(out)
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	if len(fields) >= 2 {
		return fields[len(fields)-1]
	}
	return fields[0]
}

// DefaultPlatformGrantCleaner returns the production persistent grant cleaner
// backed by the documented srt-win status / acl forget CLI. It must only be
// invoked after trust verification of the srt-win executable.
func DefaultPlatformGrantCleaner() PersistentGrantManager {
	return NewSrtWinGrantCleaner(nil, 10*time.Second)
}
