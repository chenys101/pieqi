package sandbox

import (
	"path/filepath"
	"strings"
)

// AuthorizedReparseAncestors 返回 root 自身及其祖先链上的 reparse point（junction/symlink）
// 链接路径清单（词法绝对路径）。
//
// 用于宿主声明的根路径（任务 worktree / lease 写根 / grant 资源）：这些路径由宿主配置或
// 用户选择，可能整体落在 junction 之下（例如被迁移过的用户 profile、或默认工作区
// ~/.pieqi/workspace）。沙箱路径策略默认拒绝未授权的 reparse 祖先；对宿主声明的根，
// 授权它自身的祖先链等价于「链接路径与真实目标双授」（ADR-0026 D12）。
//
// 安全边界：只返回 root **祖先链**上的链接；root 内部（更深层）由 agent 新建的 junction
// 不在清单内，仍会被 ResolvePath 拒绝。
func AuthorizedReparseAncestors(root string) []string {
	p := strings.TrimSpace(root)
	if p == "" {
		return nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil
	}
	abs = filepath.Clean(abs)
	base, comps, err := splitAbsComponents(abs)
	if err != nil {
		return nil
	}
	cur := base
	var out []string
	for _, comp := range comps {
		next := filepath.Join(cur, comp)
		if isRep, rerr := pathIsReparsePoint(next); rerr == nil && isRep {
			out = append(out, next)
		}
		cur = next
	}
	return out
}

// WithAuthorizedReparseAncestors 返回在 opts 基础上追加 paths 各自祖先链 reparse 链接的
// 新 ResolveOptions（不修改入参）。
func WithAuthorizedReparseAncestors(opts ResolveOptions, paths ...string) ResolveOptions {
	out := opts
	auth := append([]string(nil), opts.AuthorizedReparsePaths...)
	for _, p := range paths {
		for _, a := range AuthorizedReparseAncestors(p) {
			auth = appendUniquePath(auth, a)
		}
	}
	out.AuthorizedReparsePaths = auth
	return out
}

// claimRootResolveOptions 返回登记写根（AttemptRegistry.ClaimRoot）时使用的解析选项：
// 授权宿主声明的写根本身的 reparse 祖先链。
func claimRootResolveOptions(root string) ResolveOptions {
	return ResolveOptions{AuthorizedReparsePaths: AuthorizedReparseAncestors(root)}
}
