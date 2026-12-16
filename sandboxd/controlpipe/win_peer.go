//go:build windows

package controlpipe

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	tokenQuery               = 0x0008
	processQueryLimitedInfo  = 0x1000
	tokenUserClass           = 1
	tokenGroupsClass         = 2
	tokenRestrictedSidsClass = 11
	tokenElevationClass      = 20
	tokenIntegrityLevelClass = 25
	seGroupEnabled           = 0x00000004
	seGroupUseForDenyOnly    = 0x00000010
	adminGroupSID            = "S-1-5-32-544"
)

var procGetCurrentProcessId = modKernel32.NewProc("GetCurrentProcessId")

func platformServerIdentity() (PeerIdentity, error) {
	r1, _, _ := procGetCurrentProcessId.Call()
	pid := uint32(r1)
	return inspectProcessIdentity(pid)
}

func platformInspectPeer(pid uint32) (PeerIdentity, error) {
	return inspectProcessIdentity(pid)
}

// inspectProcessIdentity opens the target PID token (no impersonation) and
// extracts user/group/restricted SIDs, integrity RID, elevation and admin bit.
// If the peer process exited, OpenProcess/OpenProcessToken fails and the
// connection is rejected (fail-closed). No ImpersonateNamedPipeClient is used,
// so no thread impersonation state can leak. PID reuse between the pipe PID
// lookup and OpenProcess is a narrow residual risk; same-user, non-sandbox,
// integrity/elevation checks still apply to whichever token is opened.
func inspectProcessIdentity(pid uint32) (PeerIdentity, error) {
	if pid == 0 {
		return PeerIdentity{}, errors.New("controlpipe: peer pid is 0")
	}
	h, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return PeerIdentity{}, fmt.Errorf("controlpipe: OpenProcess(%d): %w", pid, err)
	}
	defer syscall.CloseHandle(h)
	var tok syscall.Token
	if err := syscall.OpenProcessToken(h, tokenQuery, &tok); err != nil {
		return PeerIdentity{}, fmt.Errorf("controlpipe: OpenProcessToken(%d): %w", pid, err)
	}
	defer syscall.CloseHandle(syscall.Handle(tok))
	id, err := identityFromToken(tok)
	if err != nil {
		return PeerIdentity{}, err
	}
	id.PID = pid
	return id, nil
}

func identityFromToken(tok syscall.Token) (PeerIdentity, error) {
	var id PeerIdentity
	userBuf, err := getTokenInfo(tok, tokenUserClass)
	if err != nil {
		return id, fmt.Errorf("controlpipe: TokenUser: %w", err)
	}
	if len(userBuf) < int(unsafe.Sizeof(uintptr(0))) {
		return id, errors.New("controlpipe: short TokenUser buffer")
	}
	userSIDPtr := *(*uintptr)(unsafe.Pointer(&userBuf[0]))
	if userSIDPtr == 0 {
		return id, errors.New("controlpipe: TokenUser SID is nil")
	}
	userSID, err := (*syscall.SID)(ptrFromUintptr(userSIDPtr)).String()
	if err != nil {
		return id, fmt.Errorf("controlpipe: TokenUser SID string: %w", err)
	}
	id.UserSID = userSID

	if groupsBuf, err := getTokenInfo(tok, tokenGroupsClass); err == nil {
		groups, admin := parseTokenGroups(groupsBuf)
		id.GroupSIDs = groups
		id.Admin = admin
	}
	if restrictedBuf, err := getTokenInfo(tok, tokenRestrictedSidsClass); err == nil {
		groups, _ := parseTokenGroups(restrictedBuf)
		id.RestrictedSIDs = groups
	}
	if integrityBuf, err := getTokenInfo(tok, tokenIntegrityLevelClass); err == nil && len(integrityBuf) >= int(unsafe.Sizeof(uintptr(0))) {
		labelSIDPtr := *(*uintptr)(unsafe.Pointer(&integrityBuf[0]))
		if labelSIDPtr != 0 {
			if s, err := (*syscall.SID)(ptrFromUintptr(labelSIDPtr)).String(); err == nil {
				if rid, ok := lastSIDRID(s); ok {
					id.IntegrityRID = rid
				}
			}
		}
	}
	if elevBuf, err := getTokenInfo(tok, tokenElevationClass); err == nil && len(elevBuf) >= 4 {
		id.Elevated = *(*uint32)(unsafe.Pointer(&elevBuf[0])) != 0
	}
	return id, nil
}

func getTokenInfo(tok syscall.Token, class uint32) ([]byte, error) {
	var n uint32
	err := syscall.GetTokenInformation(tok, class, nil, 0, &n)
	if err != nil && !errors.Is(err, syscall.ERROR_INSUFFICIENT_BUFFER) {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("empty token information size")
	}
	buf := make([]byte, n)
	if err := syscall.GetTokenInformation(tok, class, &buf[0], n, &n); err != nil {
		return nil, err
	}
	if int(n) < len(buf) {
		buf = buf[:n]
	}
	return buf, nil
}

func alignUp(v, align uintptr) uintptr {
	if align <= 1 {
		return v
	}
	return (v + align - 1) &^ (align - 1)
}

// parseTokenGroups parses a TOKEN_GROUPS buffer into SID strings and reports
// whether an enabled non-deny-only Administrators group is present.
func parseTokenGroups(buf []byte) ([]string, bool) {
	if len(buf) < 4 {
		return nil, false
	}
	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	ptrSize := unsafe.Sizeof(uintptr(0))
	header := alignUp(unsafe.Sizeof(uint32(0)), ptrSize)
	entrySize := alignUp(ptrSize+unsafe.Sizeof(uint32(0)), ptrSize)
	var out []string
	admin := false
	for i := uint32(0); i < count; i++ {
		base := int(header + uintptr(i)*entrySize)
		if base < 0 || base+int(entrySize) > len(buf) {
			break
		}
		sidPtr := *(*uintptr)(unsafe.Pointer(&buf[base]))
		attrs := *(*uint32)(unsafe.Pointer(&buf[base+int(ptrSize)]))
		if sidPtr == 0 {
			continue
		}
		sidStr, err := (*syscall.SID)(ptrFromUintptr(sidPtr)).String()
		if err != nil {
			continue
		}
		out = append(out, sidStr)
		if strings.EqualFold(sidStr, adminGroupSID) &&
			attrs&seGroupEnabled != 0 && attrs&seGroupUseForDenyOnly == 0 {
			admin = true
		}
	}
	return out, admin
}

func lastSIDRID(sid string) (uint32, bool) {
	idx := strings.LastIndex(sid, "-")
	if idx < 0 || idx+1 >= len(sid) {
		return 0, false
	}
	v, err := strconv.ParseUint(sid[idx+1:], 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}
