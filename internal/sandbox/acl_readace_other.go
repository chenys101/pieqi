//go:build !windows

package sandbox

// pathHasSandboxReadACE 非 Windows：srt-win 真实 ACL 仅在 Windows 存在；返回 false
// 让 RestampReadGrants 走重授路径（不会误用幂等快路径）。
func pathHasSandboxReadACE(path, sandboxSID string) bool {
	return false
}
