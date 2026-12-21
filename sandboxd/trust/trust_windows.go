//go:build windows

package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type verifierPlatform struct {
	// finalPath overrides GetFinalPathNameByHandle in tests to exercise the
	// handle-path-mismatch rejection branch.
	finalPath func(windows.Handle) (string, error)
}

const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidCreatorOwner   = "S-1-3-0"

	aceTypeSystemAudit    = 2
	aceTypeSystemAlarm    = 3
	aceTypeMandatoryLabel = 17
)

const writeAccessMask uint32 = windows.FILE_WRITE_DATA |
	windows.FILE_APPEND_DATA |
	windows.DELETE |
	windows.WRITE_DAC |
	windows.WRITE_OWNER |
	windows.GENERIC_WRITE |
	windows.GENERIC_ALL

func (v *ExecVerifier) verifyPlatform(clean string, allowed map[string]struct{}) (TrustedExec, error) {
	if err := checkNoReparseWindows(clean); err != nil {
		return TrustedExec{}, err
	}
	h, err := openTrustHandle(clean, windows.GENERIC_READ)
	if err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot open executable"}
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot read executable handle information"}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return TrustedExec{}, &TrustError{Code: CodeReparseRejected, Reason: "executable is a reparse point"}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return TrustedExec{}, &TrustError{Code: CodePathInvalid, Reason: "path is a directory"}
	}

	finalFn := v.platform.finalPath
	if finalFn == nil {
		finalFn = finalPathByHandle
	}
	final, err := finalFn(h)
	if err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot resolve executable handle final path"}
	}
	if !sameWindowsPath(final, clean) {
		return TrustedExec{}, &TrustError{Code: CodeHandlePathMismatch, Reason: "handle final path differs from requested path"}
	}

	sum, err := sha256Handle(h)
	if err != nil {
		return TrustedExec{}, &TrustError{Code: CodeReadFailed, Reason: "cannot read executable content"}
	}
	if _, ok := allowed[sum]; !ok {
		return TrustedExec{}, &TrustError{Code: CodeHashMismatch, Reason: "executable hash is not in allowlist"}
	}

	dir := filepath.Dir(clean)
	if v.securityCheck != nil {
		if err := v.securityCheck(clean, dir); err != nil {
			return TrustedExec{}, err
		}
	} else {
		if err := checkHandleSecurity(h); err != nil {
			return TrustedExec{}, err
		}
		if err := checkDirectorySecurity(dir); err != nil {
			return TrustedExec{}, err
		}
	}

	return TrustedExec{
		Path:         clean,
		SHA256:       sum,
		VolumeSerial: uint64(info.VolumeSerialNumber),
		FileID:       uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
	}, nil
}

// CheckPathNoReparse rejects the path itself and every lexical ancestor if any
// of them is a reparse point. Errors are sanitized (no path plaintext).
func CheckPathNoReparse(path string) error { return checkNoReparseWindows(path) }

// checkNoReparseWindows rejects the path itself and every lexical ancestor
// (including the drive root) if any of them is a reparse point (junction or
// symlink).
func checkNoReparseWindows(path string) error {
	cur := filepath.Clean(path)
	for {
		p16, err := windows.UTF16PtrFromString(cur)
		if err != nil {
			return &TrustError{Code: CodePathInvalid, Reason: "path is invalid"}
		}
		attrs, err := windows.GetFileAttributes(p16)
		if err != nil {
			return &TrustError{Code: CodeReadFailed, Reason: "path is missing or inaccessible"}
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return &TrustError{Code: CodeReparseRejected, Reason: "reparse point in path chain is not allowed"}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func openTrustHandle(path string, access uint32) (windows.Handle, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(
		p16,
		access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
}

func finalPathByHandle(h windows.Handle) (string, error) {
	size := uint32(260)
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], size, 0)
		if err != nil {
			if n >= size && n < 32768 {
				size = n + 1
				continue
			}
			return "", err
		}
		if n == 0 {
			return "", errors.New("empty final path")
		}
		if n >= size {
			size = n + 1
			continue
		}
		return windows.UTF16ToString(buf[:n]), nil
	}
	return "", errors.New("final path too long")
}

func normalizeWindowsPath(p string) string {
	s := strings.TrimSpace(p)
	low := strings.ToLower(s)
	switch {
	case strings.HasPrefix(low, `\\?\unc\`):
		s = `\\` + s[len(`\\?\unc\`):]
	case strings.HasPrefix(low, `\\?\`):
		s = s[len(`\\?\`):]
	case strings.HasPrefix(low, `//?/`):
		s = s[len(`//?/`):]
	}
	return strings.ToLower(filepath.Clean(s))
}

func sameWindowsPath(a, b string) bool {
	return normalizeWindowsPath(a) == normalizeWindowsPath(b)
}

func sha256Handle(h windows.Handle) (string, error) {
	if _, err := windows.SetFilePointer(h, 0, nil, windows.FILE_BEGIN); err != nil {
		return "", err
	}
	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	for {
		var n uint32
		err := windows.ReadFile(h, buf, &n, nil)
		if n > 0 {
			_, _ = hasher.Write(buf[:n])
		}
		if err != nil {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) || errors.Is(err, windows.ERROR_BROKEN_PIPE) {
				break
			}
			return "", err
		}
		if n == 0 {
			break
		}
	}
	return strings.ToUpper(hex.EncodeToString(hasher.Sum(nil))), nil
}

func checkHandleSecurity(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(
		h,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return &TrustError{Code: CodeACLInsecure, Reason: "cannot read security descriptor"}
	}
	return evaluateSecurityDescriptor(sd)
}

func checkDirectorySecurity(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return &TrustError{Code: CodeACLInsecure, Reason: "install directory is missing"}
	}
	h, err := openTrustHandle(dir, windows.READ_CONTROL)
	if err != nil {
		return &TrustError{Code: CodeACLInsecure, Reason: "cannot open install directory for security check"}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &TrustError{Code: CodeACLInsecure, Reason: "cannot read install directory handle information"}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return &TrustError{Code: CodeReparseRejected, Reason: "install directory is a reparse point"}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return &TrustError{Code: CodeACLInsecure, Reason: "install directory path is not a directory"}
	}
	final, err := finalPathByHandle(h)
	if err != nil {
		return &TrustError{Code: CodeReadFailed, Reason: "cannot resolve install directory final path"}
	}
	if !sameWindowsPath(final, dir) {
		return &TrustError{Code: CodeHandlePathMismatch, Reason: "install directory handle final path differs from requested path"}
	}
	return checkHandleSecurity(h)
}

// evaluateSecurityDescriptor checks the owner is SYSTEM/Administrators and the
// DACL has no write allow ACE for any untrusted trustee.
func evaluateSecurityDescriptor(sd *windows.SECURITY_DESCRIPTOR) error {
	if sd == nil {
		return &TrustError{Code: CodeACLInsecure, Reason: "security descriptor is missing"}
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return &TrustError{Code: CodeOwnerUntrusted, Reason: "owner is missing or unreadable"}
	}
	if !isTrustedOwner(owner) {
		return &TrustError{Code: CodeOwnerUntrusted, Reason: "owner is not SYSTEM or Administrators"}
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return &TrustError{Code: CodeACLInsecure, Reason: "DACL is missing or unreadable"}
	}
	return evaluateDACL(dacl)
}

func isTrustedOwner(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	s := sid.String()
	return strings.EqualFold(s, sidSystem) || strings.EqualFold(s, sidAdministrators)
}

func isTrustedWriteTrustee(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	s := sid.String()
	return strings.EqualFold(s, sidSystem) ||
		strings.EqualFold(s, sidAdministrators) ||
		strings.EqualFold(s, sidCreatorOwner)
}

func evaluateDACL(dacl *windows.ACL) error {
	if dacl == nil {
		return &TrustError{Code: CodeACLInsecure, Reason: "DACL is missing"}
	}
	count := int(dacl.AceCount)
	for i := 0; i < count; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil || ace == nil {
			return &TrustError{Code: CodeACLInsecure, Reason: "DACL entry is unreadable"}
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			if uint32(ace.Mask)&writeAccessMask == 0 {
				continue
			}
			sid := sidFromACE(ace)
			if sid == nil || !isTrustedWriteTrustee(sid) {
				return &TrustError{Code: CodeACLInsecure, Reason: "non-admin principal has write access"}
			}
		case windows.ACCESS_DENIED_ACE_TYPE:
			// Deny ACEs (e.g. srt-sandbox DENY write) are not violations.
			continue
		case aceTypeSystemAudit, aceTypeSystemAlarm, aceTypeMandatoryLabel:
			continue
		default:
			// Unknown/object/callback allow-like ACE types cannot be evaluated
			// safely: fail closed.
			return &TrustError{Code: CodeACLInsecure, Reason: "unsupported ACE type in DACL"}
		}
	}
	return nil
}

func sidFromACE(ace *windows.ACCESS_ALLOWED_ACE) *windows.SID {
	if ace == nil {
		return nil
	}
	return (*windows.SID)(unsafe.Pointer(&ace.SidStart))
}
