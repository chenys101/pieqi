//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	tokenFactsKernel32    = syscall.NewLazyDLL("kernel32.dll")
	procTokenFactsIsInJob = tokenFactsKernel32.NewProc("IsProcessInJob")
)

// InspectCurrentTokenFacts reads the current process token/Job natively.
func InspectCurrentTokenFacts() (TokenFacts, error) {
	var out TokenFacts
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return out, fmt.Errorf("sandbox token probe: TokenUser: %w", err)
	}
	out.UserSID = user.User.Sid.String()
	restricted, err := tok.IsRestricted()
	if err != nil {
		return out, fmt.Errorf("sandbox token probe: TokenIsRestricted: %w", err)
	}
	out.Restricted = restricted
	if out.RestrictedSIDs, err = tokenRestrictedSIDs(tok); err != nil {
		return out, err
	}
	rid, err := tokenIntegrityRID(tok)
	if err != nil {
		return out, err
	}
	out.IntegrityRID = rid
	out.Elevated = tok.IsElevated()
	etype, err := tokenElevationType(tok)
	if err != nil {
		return out, err
	}
	out.ElevationType = etype
	inJob, err := currentProcessInJob()
	if err != nil {
		return out, err
	}
	out.InJob = inJob
	return out, nil
}

// sidAndAttributes mirrors Windows SID_AND_ATTRIBUTES (pointer + uint32,
// padded to pointer alignment) so token buffers can be read without converting
// integer pointers back to unsafe.Pointer.
type sidAndAttributes struct {
	Sid        *windows.SID
	Attributes uint32
}

func tokenInfoBuffer(tok windows.Token, class uint32) ([]byte, error) {
	var n uint32
	err := windows.GetTokenInformation(tok, class, nil, 0, &n)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("empty token information")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, class, &buf[0], n, &n); err != nil {
		return nil, err
	}
	if int(n) < len(buf) {
		buf = buf[:n]
	}
	return buf, nil
}

func tokenRestrictedSIDs(tok windows.Token) ([]string, error) {
	buf, err := tokenInfoBuffer(tok, windows.TokenRestrictedSids)
	if err != nil {
		return nil, fmt.Errorf("sandbox token probe: TokenRestrictedSids: %w", err)
	}
	if len(buf) < 4 {
		return nil, errors.New("sandbox token probe: short TokenRestrictedSids buffer")
	}
	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	ptrSize := int(unsafe.Sizeof(uintptr(0)))
	align := func(v int) int {
		if ptrSize <= 1 {
			return v
		}
		return (v + ptrSize - 1) &^ (ptrSize - 1)
	}
	header := align(4)
	entry := int(unsafe.Sizeof(sidAndAttributes{}))
	if entry <= 0 || header > len(buf) {
		return nil, errors.New("sandbox token probe: invalid TokenRestrictedSids layout")
	}
	out := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		base := header + int(i)*entry
		if base < 0 || base+entry > len(buf) {
			break
		}
		item := (*sidAndAttributes)(unsafe.Pointer(&buf[base]))
		if item.Sid == nil {
			continue
		}
		if s := strings.TrimSpace(item.Sid.String()); s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func tokenIntegrityRID(tok windows.Token) (uint32, error) {
	buf, err := tokenInfoBuffer(tok, windows.TokenIntegrityLevel)
	if err != nil {
		return 0, fmt.Errorf("sandbox token probe: TokenIntegrityLevel: %w", err)
	}
	if len(buf) < int(unsafe.Sizeof(sidAndAttributes{})) {
		return 0, errors.New("sandbox token probe: short TokenIntegrityLevel buffer")
	}
	label := (*sidAndAttributes)(unsafe.Pointer(&buf[0]))
	if label.Sid == nil {
		return 0, errors.New("sandbox token probe: nil integrity SID")
	}
	s := label.Sid.String()
	idx := strings.LastIndexByte(s, '-')
	if idx < 0 || idx+1 >= len(s) {
		return 0, fmt.Errorf("sandbox token probe: invalid integrity SID %q", s)
	}
	v, err := strconv.ParseUint(s[idx+1:], 10, 32)
	if err != nil {
		return 0, fmt.Errorf("sandbox token probe: integrity RID parse: %w", err)
	}
	return uint32(v), nil
}

func tokenElevationType(tok windows.Token) (uint32, error) {
	buf, err := tokenInfoBuffer(tok, windows.TokenElevationType)
	if err != nil {
		return 0, fmt.Errorf("sandbox token probe: TokenElevationType: %w", err)
	}
	if len(buf) < 4 {
		return 0, errors.New("sandbox token probe: short TokenElevationType buffer")
	}
	return *(*uint32)(unsafe.Pointer(&buf[0])), nil
}

func currentProcessInJob() (bool, error) {
	h, err := windows.GetCurrentProcess()
	if err != nil {
		return false, fmt.Errorf("sandbox token probe: GetCurrentProcess: %w", err)
	}
	var inJob int32
	r1, _, callErr := procTokenFactsIsInJob.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&inJob)))
	if r1 == 0 {
		return false, fmt.Errorf("sandbox token probe: IsProcessInJob: %w", callErr)
	}
	return inJob != 0, nil
}
