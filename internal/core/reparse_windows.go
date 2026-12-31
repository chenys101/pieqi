//go:build windows

package core

import "syscall"

// isReparsePointPath 报告 path 是否为 Windows 重解析点（junction / 符号链接等）。
// 删除残留目录时用于只删链接本身、绝不递归进入其目标。
func isReparsePointPath(path string) bool {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := syscall.GetFileAttributes(p)
	if err != nil {
		return false
	}
	return attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
