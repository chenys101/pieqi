//go:build !windows

package agent

import "path/filepath"

// resolveNodeCLIRealPath 在非 Windows 平台用 EvalSymlinks 解析 symlink 真实路径。
func resolveNodeCLIRealPath(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}
