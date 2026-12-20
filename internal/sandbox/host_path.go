package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
)

// ResolveHostRealPath 把宿主控制的路径解析为真实最终路径（Windows 经句柄最终路径，
// 会跟随 junction/symlink 链；其他平台用 EvalSymlinks）。
//
// 用于宿主配置的数据根等「不是 agent 输入」的路径：沙箱路径策略拒绝未授权 reparse
// 祖先，宿主在装配入口把 junction 数据根解析成真实路径即可让全部派生路径合法。
// 路径不存在或无法解析时返回错误（fail-closed）。
func ResolveHostRealPath(p string) (string, error) {
	raw := strings.TrimSpace(p)
	if raw == "" {
		return "", errors.New("host path is empty")
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", errors.New("host path is not absolute")
	}
	real, err := resolveExistingRealPath(abs)
	if err != nil {
		return "", errors.New("host path is not resolvable")
	}
	real = strings.TrimSpace(real)
	if real == "" {
		return "", errors.New("host path resolved to empty")
	}
	return filepath.Clean(real), nil
}

// ResolveHostRealPathAllowMissing 与 ResolveHostRealPath 相同，但路径尚不存在时
// 解析最近存在祖先的真实路径并接回剩余后缀（例如尚未创建的 worktree/子目录）。
func ResolveHostRealPathAllowMissing(p string) (string, error) {
	raw := strings.TrimSpace(p)
	if raw == "" {
		return "", errors.New("host path is empty")
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", errors.New("host path is not absolute")
	}
	if real, rerr := resolveExistingRealPath(abs); rerr == nil && strings.TrimSpace(real) != "" {
		return filepath.Clean(real), nil
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if real, rerr := resolveExistingRealPath(cur); rerr == nil && strings.TrimSpace(real) != "" {
			out := filepath.Clean(real)
			for _, t := range tail {
				out = filepath.Join(out, t)
			}
			return out, nil
		}
	}
	return "", errors.New("host path is not resolvable")
}

// CanonicalHostPath 返回 p 的真实路径（能解析时）；解析失败回退为绝对清理路径。
// 用于把宿主声明的写根/仓库路径规范化为真实路径，使 ACL/租约/传输使用同一份路径
// （srt-win 对 junction 路径的 forget 输出是真实目标路径，路径不一致会误报缺目标）。
func CanonicalHostPath(p string) string {
	if real, err := ResolveHostRealPathAllowMissing(p); err == nil && real != "" {
		return real
	}
	if abs, err := filepath.Abs(filepath.Clean(strings.TrimSpace(p))); err == nil {
		return abs
	}
	return filepath.Clean(strings.TrimSpace(p))
}
