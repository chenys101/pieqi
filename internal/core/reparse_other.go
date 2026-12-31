//go:build !windows

package core

// isReparsePointPath 非 Windows 无重解析点概念，符号链接由 os.Lstat/RemoveAll 语义覆盖。
func isReparsePointPath(string) bool { return false }
