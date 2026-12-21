//go:build windows

package agent

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// resolveNodeCLIRealPath 用 GetFinalPathNameByHandle 解析已存在路径的真实最终路径
// （跟随 junction 与 symlink；Go 的 filepath.EvalSymlinks 在 Windows 上不解析 junction）。
func resolveNodeCLIRealPath(p string) (string, error) {
	p = filepath.Clean(p)
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p16, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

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
			return "", fmt.Errorf("GetFinalPathNameByHandle returned empty")
		}
		if n >= size {
			size = n + 1
			continue
		}
		s := windows.UTF16ToString(buf[:n])
		// 去掉扩展前缀：\\?\C:\... -> C:\...；\\?\UNC\server\share -> \\server\share
		const prefixExt = `\\?\`
		const prefixUNC = `\\?\UNC\`
		if len(s) >= len(prefixUNC) && strings.EqualFold(s[:len(prefixUNC)], prefixUNC) {
			s = `\\` + s[len(prefixUNC):]
		} else if len(s) >= len(prefixExt) && strings.EqualFold(s[:len(prefixExt)], prefixExt) {
			s = s[len(prefixExt):]
		}
		return filepath.Clean(s), nil
	}
	return "", fmt.Errorf("GetFinalPathNameByHandle buffer too large for %s", p)
}
