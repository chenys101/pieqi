//go:build windows

package controlpipe

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	modAdvapi32                      = syscall.NewLazyDLL("advapi32.dll")
	procConvertStringSDToSD          = modAdvapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procConvertSDToStringSD          = modAdvapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	procGetSecurityDescriptorDacl    = modAdvapi32.NewProc("GetSecurityDescriptorDacl")
	procGetSecurityDescriptorControl = modAdvapi32.NewProc("GetSecurityDescriptorControl")
	procGetSecurityDescriptorOwner   = modAdvapi32.NewProc("GetSecurityDescriptorOwner")
	procGetAce                       = modAdvapi32.NewProc("GetAce")
)

const (
	sddlRevision1            = 1
	seDACLPresent            = 0x0004
	seDACLProtected          = 0x1000
	accessAllowedAceType     = 0
	accessDeniedAceType      = 1
	genericAll               = 0x10000000
	daclSecurityInformation  = 0x00000004
	ownerSecurityInformation = 0x00000001
)

// canonicalSID validates a SID with Windows APIs and returns its canonical form.
func canonicalSID(s string) (string, error) {
	sid, err := syscall.StringToSid(strings.TrimSpace(s))
	if err != nil {
		return "", fmt.Errorf("invalid SID %q: %w", s, err)
	}
	out, err := sid.String()
	if err != nil {
		return "", fmt.Errorf("format SID %q: %w", s, err)
	}
	return out, nil
}

func resolveSandboxAccounts(accounts []string) ([]string, error) {
	out := make([]string, 0, len(accounts))
	for _, acct := range accounts {
		sid, err := lookupAccountSID(acct)
		if err != nil {
			return nil, fmt.Errorf("controlpipe: resolve sandbox account %q: %w", acct, err)
		}
		out = append(out, sid)
	}
	return out, nil
}

func lookupAccountSID(account string) (string, error) {
	name := strings.TrimSpace(account)
	if name == "" {
		return "", errors.New("empty account name")
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	sidLen := uint32(64)
	domainLen := uint32(64)
	for i := 0; i < 4; i++ {
		sidBuf := make([]byte, sidLen)
		domainBuf := make([]uint16, domainLen)
		var use uint32
		sid := (*syscall.SID)(unsafe.Pointer(&sidBuf[0]))
		err = syscall.LookupAccountName(nil, namePtr, sid, &sidLen,
			&domainBuf[0], &domainLen, &use)
		if err == nil {
			return sid.String()
		}
		if !errors.Is(err, syscall.ERROR_INSUFFICIENT_BUFFER) {
			return "", err
		}
	}
	return "", err
}

// SecurityDescriptor wraps a self-relative Windows security descriptor.
type SecurityDescriptor struct {
	ptr  uintptr
	sddl string
	once sync.Once
}

// Ptr returns the raw PSECURITY_DESCRIPTOR pointer (valid until Close).
func (sd *SecurityDescriptor) Ptr() uintptr {
	if sd == nil {
		return 0
	}
	return sd.ptr
}

// SDDL returns the SDDL string used to build the descriptor.
func (sd *SecurityDescriptor) SDDL() string {
	if sd == nil {
		return ""
	}
	return sd.sddl
}

// Close frees the security descriptor.
func (sd *SecurityDescriptor) Close() {
	if sd == nil {
		return
	}
	sd.once.Do(func() {
		if sd.ptr != 0 {
			_, _ = syscall.LocalFree(syscall.Handle(sd.ptr))
			sd.ptr = 0
		}
	})
}

// BuildSDDL constructs the control-pipe SDDL: owner = current user, protected
// DACL (no inherited broad ACEs), explicit deny for every sandbox SID, allow
// only current user + SYSTEM + Administrators. Everyone/Users/Anonymous are
// never allowed.
func BuildSDDL(cfg SecurityConfig) (string, error) {
	if err := ValidateSecurityConfig(cfg); err != nil {
		return "", err
	}
	user, err := canonicalSID(cfg.UserSID)
	if err != nil {
		return "", fmt.Errorf("controlpipe: UserSID: %w", err)
	}
	seen := map[string]struct{}{}
	var deny strings.Builder
	for _, raw := range cfg.SandboxSIDs {
		sid, err := canonicalSID(raw)
		if err != nil {
			return "", fmt.Errorf("controlpipe: sandbox SID: %w", err)
		}
		up := strings.ToUpper(sid)
		if _, dup := seen[up]; dup {
			continue
		}
		seen[up] = struct{}{}
		fmt.Fprintf(&deny, "(D;;GA;;;%s)", sid)
	}
	// Protected DACL (P): no inherited ACEs from parent containers.
	// Deny ACEs first (canonical order), then allow current user/SYSTEM/Administrators.
	sddl := fmt.Sprintf("O:%sD:P%s(A;;GA;;;%s)(A;;GA;;;%s)(A;;GA;;;%s)",
		user, deny.String(), user, SIDSystem, SIDAdministrators)
	if err := validateGeneratedSDDL(sddl); err != nil {
		return "", err
	}
	return sddl, nil
}

func validateGeneratedSDDL(sddl string) error {
	// Generated SDDL must never allow broad principals by token or full SID.
	upper := strings.ToUpper(sddl)
	broad := append([]string{"WD", "BU", "AN", "AU"}, SIDEveryone, SIDUsers, SIDAnonymous, SIDAuthUsers)
	parts := strings.Split(upper, "(A;;")
	for _, part := range parts[1:] {
		sid := part
		if idx := strings.IndexByte(sid, ')'); idx >= 0 {
			sid = sid[:idx]
		}
		if idx := strings.LastIndexByte(sid, ';'); idx >= 0 {
			sid = sid[idx+1:]
		}
		for _, bad := range broad {
			if strings.EqualFold(sid, bad) {
				return fmt.Errorf("controlpipe: generated SDDL allows broad principal %s", bad)
			}
		}
	}
	return nil
}

// BuildSecurityDescriptor creates the Windows security descriptor for the pipe.
func BuildSecurityDescriptor(cfg SecurityConfig) (*SecurityDescriptor, error) {
	sddl, err := BuildSDDL(cfg)
	if err != nil {
		return nil, err
	}
	p, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return nil, err
	}
	var sdPtr uintptr
	r1, _, e1 := procConvertStringSDToSD.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(sddlRevision1),
		uintptr(unsafe.Pointer(&sdPtr)),
		0,
	)
	if r1 == 0 {
		return nil, fmt.Errorf("controlpipe: ConvertStringSecurityDescriptorToSecurityDescriptorW: %w", errnoErr(e1))
	}
	return &SecurityDescriptor{ptr: sdPtr, sddl: sddl}, nil
}

// DACLInfo is the parsed DACL/owner summary of a security descriptor.
type DACLInfo struct {
	OwnerSID  string
	AllowSIDs []string
	DenySIDs  []string
	Protected bool
	SDDL      string
}

// Inspect parses the descriptor's owner/DACL via Windows APIs.
func (sd *SecurityDescriptor) Inspect() (DACLInfo, error) {
	if sd == nil || sd.ptr == 0 {
		return DACLInfo{}, errors.New("controlpipe: nil security descriptor")
	}
	info := DACLInfo{}
	var present int32
	var dacl uintptr
	var defaulted int32
	r1, _, e1 := procGetSecurityDescriptorDacl.Call(sd.ptr,
		uintptr(unsafe.Pointer(&present)), uintptr(unsafe.Pointer(&dacl)), uintptr(unsafe.Pointer(&defaulted)))
	if r1 == 0 {
		return info, fmt.Errorf("GetSecurityDescriptorDacl: %w", errnoErr(e1))
	}
	if present == 0 || dacl == 0 {
		return info, errors.New("controlpipe: security descriptor has no DACL")
	}
	var control uint16
	var revision uint32
	r1, _, e1 = procGetSecurityDescriptorControl.Call(sd.ptr,
		uintptr(unsafe.Pointer(&control)), uintptr(unsafe.Pointer(&revision)))
	if r1 == 0 {
		return info, fmt.Errorf("GetSecurityDescriptorControl: %w", errnoErr(e1))
	}
	info.Protected = control&seDACLProtected != 0

	var owner uintptr
	r1, _, e1 = procGetSecurityDescriptorOwner.Call(sd.ptr,
		uintptr(unsafe.Pointer(&owner)), uintptr(unsafe.Pointer(&defaulted)))
	if r1 == 0 {
		return info, fmt.Errorf("GetSecurityDescriptorOwner: %w", errnoErr(e1))
	}
	if owner != 0 {
		if s, err := (*syscall.SID)(ptrFromUintptr(owner)).String(); err == nil {
			info.OwnerSID = s
		}
	}

	// ACL header: AclRevision(1), Sbz1(1), AclSize(2), AceCount(2), Sbz2(2).
	aceCount := *(*uint16)(unsafe.Add(ptrFromUintptr(dacl), 4))
	for i := uint32(0); i < uint32(aceCount); i++ {
		var acePtr uintptr
		r1, _, e1 = procGetAce.Call(dacl, uintptr(i), uintptr(unsafe.Pointer(&acePtr)))
		if r1 == 0 {
			return info, fmt.Errorf("GetAce(%d): %w", i, errnoErr(e1))
		}
		if acePtr == 0 {
			continue
		}
		aceType := *(*byte)(ptrFromUintptr(acePtr))
		// ACCESS_ALLOWED_ACE / ACCESS_DENIED_ACE: header(4) + mask(4) + sid...
		sidPtr := (*syscall.SID)(unsafe.Add(ptrFromUintptr(acePtr), 8))
		sidStr, err := sidPtr.String()
		if err != nil {
			return info, fmt.Errorf("ACE[%d] SID: %w", i, err)
		}
		switch aceType {
		case accessAllowedAceType:
			info.AllowSIDs = append(info.AllowSIDs, sidStr)
		case accessDeniedAceType:
			info.DenySIDs = append(info.DenySIDs, sidStr)
		}
	}
	if raw, err := sd.toSDDLString(); err == nil {
		info.SDDL = raw
	}
	return info, nil
}

func (sd *SecurityDescriptor) toSDDLString() (string, error) {
	if sd == nil || sd.ptr == 0 {
		return "", errors.New("nil security descriptor")
	}
	var out *uint16
	r1, _, e1 := procConvertSDToStringSD.Call(sd.ptr,
		uintptr(sddlRevision1),
		uintptr(daclSecurityInformation|ownerSecurityInformation),
		uintptr(unsafe.Pointer(&out)),
		0)
	if r1 == 0 {
		return "", errnoErr(e1)
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(out)))
	return utf16PtrToString(out), nil
}

func errnoErr(e error) error {
	if e == nil {
		return errors.New("windows API failed")
	}
	if errno, ok := e.(syscall.Errno); ok {
		if errno == 0 {
			return errors.New("windows API failed")
		}
		return errno
	}
	return e
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	buf := make([]uint16, 0, 64)
	for i := 0; i < 32768; i++ {
		v := *(*uint16)(unsafe.Add(unsafe.Pointer(p), i*2))
		if v == 0 {
			break
		}
		buf = append(buf, v)
	}
	return syscall.UTF16ToString(buf)
}

// ptrFromUintptr reinterprets a uintptr returned from a Windows API as a
// pointer without triggering go vet unsafeptr warnings.
func ptrFromUintptr(u uintptr) unsafe.Pointer {
	if u == 0 {
		return nil
	}
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}
