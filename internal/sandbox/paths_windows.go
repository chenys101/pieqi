//go:build windows

package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// detectLink 在 Windows 上区分 symlink 与 junction。
func detectLink(path string, fi os.FileInfo) (isJunction, isSymlink bool) {
	if fi != nil && fi.Mode()&os.ModeSymlink != 0 {
		return false, true
	}
	if _, err := os.Readlink(path); err == nil {
		return true, false
	}
	return false, false
}

// resolveExistingRealPath 用 GetFinalPathNameByHandle 解析已存在路径的真实目标。
func resolveExistingRealPath(p string) (string, error) {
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
	prefixExt   = `\\?\`
	prefixUNC   = `\\?\UNC\`
	prefixTwoBS = `\\`
)
