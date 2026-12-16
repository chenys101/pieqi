//go:build windows

package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// pathIsReparsePoint 不跟随 reparse 地探测路径本身是否是重解析点（junction/symlink 等）。
func pathIsReparsePoint(p string) (bool, error) {
	p16, err := windows.UTF16PtrFromString(filepath.Clean(p))
	if err != nil {
		return false, &os.PathError{Op: "lstat", Path: p, Err: err}
	}
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil {
		return false, &os.PathError{Op: "lstat", Path: p, Err: err}
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// fileIdentityForPath 取已存在路径的卷 ID/文件 ID（能取则取；失败由调用方决定忽略）。
func fileIdentityForPath(p string) (FileIdentity, error) {
	p16, err := windows.UTF16PtrFromString(filepath.Clean(p))
	if err != nil {
		return FileIdentity{}, err
	}
	h, err := windows.CreateFile(p16, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return FileIdentity{}, err
	}
	defer windows.CloseHandle(h)
	return fileIdentityFromHandle(h)
}

func fileIdentityFromHandle(h windows.Handle) (FileIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return FileIdentity{}, err
	}
	return FileIdentity{
		VolumeSerial: uint64(info.VolumeSerialNumber),
		FileID:       uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		Valid:        true,
	}, nil
}

// finalPathByHandle 从句柄取最终路径（GetFinalPathNameByHandle，去 \?\ 前缀）。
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
	return "", fmt.Errorf("GetFinalPathNameByHandle buffer too large")
}

// fileLinkCountForPath 返回路径对应文件对象的硬链接数（用于识别硬链接同身份/不可单路径 deny 的约束）。
func fileLinkCountForPath(p string) (int, error) {
	p16, err := windows.UTF16PtrFromString(filepath.Clean(p))
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p16, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, err
	}
	return int(info.NumberOfLinks), nil
}
