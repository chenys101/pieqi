//go:build windows

package agent

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// resolveExistingRealPath 用 GetFinalPathNameByHandle 解析已存在路径的真实目标。
//
// Windows 上 filepath.EvalSymlinks 不解析 junction（reparse tag mount point），
// 而 junction 正是本机目录链接的常见形态，必须走句柄最终路径才能拒绝逃逸。
func resolveExistingRealPath(p string) (string, error) {
	p = filepath.Clean(p)
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p16, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	size := uint32(260)
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], size, 0) // 0 = VOLUME_NAME_DOS
		if err != nil {
			if n >= size && n < 32768 {
				size = n + 1
				continue
			}
			return "", err
		}
		if n == 0 {
			return "", fmt.Errorf("GetFinalPathNameByHandle returned empty")
		}
		if n >= size {
			size = n + 1
			continue
		}
		s := windows.UTF16ToString(buf[:n])
		// 去掉 Win32 扩展路径前缀（driver-letter 与 UNC 两种形态）。
		if len(s) >= len(prefixUNC) && strings.EqualFold(s[:len(prefixUNC)], prefixUNC) {
			s = prefixTwoBS + s[len(prefixUNC):]
		} else if len(s) >= len(prefixExt) && strings.EqualFold(s[:len(prefixExt)], prefixExt) {
			s = s[len(prefixExt):]
		}
		return filepath.Clean(s), nil
	}
	return "", fmt.Errorf("GetFinalPathNameByHandle buffer too large for %s", p)
}

var (
	prefixExt   = "\\\\?\\"
	prefixUNC   = "\\\\?\\UNC\\"
	prefixTwoBS = "\\\\"
)
