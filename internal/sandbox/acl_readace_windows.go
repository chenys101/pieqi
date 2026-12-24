//go:build windows

package sandbox

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pathHasSandboxReadACE 检查 path 的 DACL 是否存在给予 sandboxSID 读权限的
// ACCESS_ALLOWED ACE（srt-win read session grant 实测为 `srt-sandbox:(OI)(CI)(RX)`）。
func pathHasSandboxReadACE(path, sandboxSID string) bool {
	wantSID, err := windows.StringToSid(strings.TrimSpace(sandboxSID))
	if err != nil || !wantSID.IsValid() {
		return false
	}
	want := wantSID.String()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return false
	}
	base := uintptr(unsafe.Pointer(dacl)) + unsafe.Sizeof(*dacl)
	for i := 0; i < int(dacl.AceCount); i++ {
		hdr := (*aclAceHeader)(unsafe.Pointer(base))
		if hdr.AceSize < 12 {
			break
		}
		if hdr.AceType == windows.ACCESS_ALLOWED_ACE_TYPE {
			mask := *(*uint32)(unsafe.Pointer(base + 4))
			sid := (*windows.SID)(unsafe.Pointer(base + 8))
			if mask&windows.FILE_GENERIC_READ != 0 && sid.IsValid() && strings.EqualFold(sid.String(), want) {
				return true
			}
		}
		base += uintptr(hdr.AceSize)
	}
	return false
}
