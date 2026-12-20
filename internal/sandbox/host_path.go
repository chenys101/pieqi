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
