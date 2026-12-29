//go:build windows

package sandbox

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// srt-win 能力 SID 的 ACE 增删（方案一：借用会话 token 里已有的 capability SID 扩租约）。
//
// 背景：srt-win 的写隔离靠 write-restricted token —— 启动子进程时把各写根的 capability
// SID（S-1-0-…）加入 token 的 restricting SIDs；ACL 上对应 SID 的 ACE 才生效。运行中的
// 沙箱进程 token 无法追加 SID，因此 OutOfLease 获批后要把「会话已有写根的 capability
// SID」以 ACE 形式加到被批准的目标目录上，当前会话即可写入（无需重启 ACP）。
//
// 注意：icacls 不接受原始 capability SID（报「账户名与安全标识间无任何映射」），
// 必须走 Win32 API（SetNamedSecurityInfo + ACLFromEntries）。

// capabilityModifyMask = Modify（读/写/执行/删除），与 srt-win 写根 ACE 的权限等价。
const capabilityModifyMask = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE |
	windows.FILE_GENERIC_EXECUTE | windows.DELETE

type aclAceHeader struct {
	AceType  uint8
	AceFlags uint8
	AceSize  uint16
}

// CapabilitySIDsInDACL 返回路径 DACL 中的能力 SID（srt-win 写根 capability SID，形如 S-1-0-…），
// 含继承来的 ACE。读不到/无能力 SID 返回空。
func CapabilitySIDsInDACL(path string) ([]string, error) {
	return capabilitySIDsInDACL(path, true)
}

// ExplicitCapabilitySIDsInDACL 只返回路径自身显式 ACE 里的能力 SID，忽略从父目录继承来的
// ACE。用于判断某路径是否「自己」持有持久写根授权：祖先目录（如 project_root 布局的
// 项目根）上的可继承 capability ACE 会出现在子目录 DACL 中，但不构成该子路径的持久授权。
func ExplicitCapabilitySIDsInDACL(path string) ([]string, error) {
	return capabilitySIDsInDACL(path, false)
}

func capabilitySIDsInDACL(path string, includeInherited bool) ([]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("path is empty")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, err
	}
	if dacl == nil || dacl.AceCount == 0 {
		return nil, nil
	}
	var out []string
	seen := map[string]struct{}{}
	base := uintptr(unsafe.Pointer(dacl)) + unsafe.Sizeof(*dacl)
	for i := 0; i < int(dacl.AceCount); i++ {
		hdr := (*aclAceHeader)(unsafe.Pointer(base))
		if hdr.AceSize < 8 {
			break
		}
		// ACCESS_ALLOWED_ACE / ACCESS_DENIED_ACE：4 字节头 + 4 字节 mask，之后是 SID。
		if hdr.AceType == windows.ACCESS_ALLOWED_ACE_TYPE || hdr.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			if !includeInherited && hdr.AceFlags&windows.INHERITED_ACE != 0 {
				base += uintptr(hdr.AceSize)
				continue
			}
			sid := (*windows.SID)(unsafe.Pointer(base + 8))
			if sid.IsValid() {
				s := sid.String()
				if strings.HasPrefix(s, "S-1-0-") {
					if _, dup := seen[s]; !dup {
						seen[s] = struct{}{}
						out = append(out, s)
					}
				}
			}
		}
		base += uintptr(hdr.AceSize)
	}
	return out, nil
}

func capabilitySID(sid string) (*windows.SID, error) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return nil, fmt.Errorf("empty sid")
	}
	return windows.StringToSid(sid)
}

// AddCapabilityWriteACE 给 path 增加一条允许 capability SID 的 (OI)(CI) Modify ACE
// （additive：不改保护位/既有 ACE；目录时系统会传播给既有子对象）。
func AddCapabilityWriteACE(path, sid string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("path is empty")
	}
	parsed, err := capabilitySID(sid)
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	ea := windows.EXPLICIT_ACCESS{
		AccessPermissions: capabilityModifyMask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(parsed),
		},
	}
	newACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{ea}, dacl)
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, newACL, nil); err != nil {
		return err
	}
	return nil
}

// RemoveCapabilityWriteACE 从 path 的 DACL 移除该 capability SID 的 ACE（幂等：不存在则无变化）。
func RemoveCapabilityWriteACE(path, sid string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("path is empty")
	}
	parsed, err := capabilitySID(sid)
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return nil
	}
	ea := windows.EXPLICIT_ACCESS{
		AccessMode: windows.REVOKE_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(parsed),
		},
	}
	newACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{ea}, dacl)
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, newACL, nil); err != nil {
		return err
	}
	return nil
}
