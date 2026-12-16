//go:build !windows

package sandbox

import (
	"os"
	"path/filepath"
	"syscall"
)

// 非 Windows：无 FindFirstFileNameW 等价枚举；单链接文件用 stat nlink 确认，
// 多链接文件无法枚举全部别名 -> 一律 fail-closed（ReasonHardLinkUnsupported）。
// 平台限制见 docs/notes/sandbox-m2-11-hardlink-fix.md。

func defaultInspectHardLinkPlatform(path string) (hardLinkFileInfo, error) {
	clean := filepath.Clean(path)
	fi, err := os.Stat(clean)
	if err != nil {
		return hardLinkFileInfo{}, newHardLinkError(ReasonHardLinkInspectFailed, clean, 0, nil,
			"stat failed during hardlink inspection (fail-closed)", err)
	}
	info := hardLinkFileInfo{Path: clean, IsDir: fi.IsDir()}
	if info.IsDir {
		return info, nil
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return info, newHardLinkError(ReasonHardLinkInspectFailed, clean, 0, nil,
			"platform cannot confirm hardlink count (stat nlink unavailable; fail-closed)", nil)
	}
	nlink := int(st.Nlink)
	if nlink <= 0 {
		return info, newHardLinkError(ReasonHardLinkEnumFailed, clean, nlink, nil,
			"stat reported invalid hardlink count (fail-closed)", nil)
	}
	info.LinkCount = nlink
	if nlink > 1 {
		return info, newHardLinkError(ReasonHardLinkUnsupported, clean, nlink, nil,
			"hardlink enumeration unsupported on non-Windows platform (fail-closed)", nil)
	}
	return info, nil
}

func defaultEnumerateHardLinkAliases(path string, expected int) ([]string, error) {
	clean := filepath.Clean(path)
	return nil, newHardLinkError(ReasonHardLinkUnsupported, clean, expected, nil,
		"hardlink enumeration unsupported on non-Windows platform (fail-closed)", nil)
}
