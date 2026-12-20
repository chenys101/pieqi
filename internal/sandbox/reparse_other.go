//go:build !windows

package sandbox

import "os"

// pathIsReparsePoint 非 Windows：仅 symlink 视为 reparse。
func pathIsReparsePoint(p string) (bool, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

// fileIdentityForPath 非 Windows：不提供卷/文件 ID（Valid=false）。
func fileIdentityForPath(string) (FileIdentity, error) {
	return FileIdentity{}, nil
}

// fileLinkCountForPath 非 Windows：不枚举硬链接数（返回 0 表示未知）。
func fileLinkCountForPath(string) (int, error) {
	return 0, nil
}
