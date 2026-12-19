package sandbox

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// ValidateSandboxSID 校验 Windows 字符串 SID（S-1-<authority>(-<subauthority>)*）。
//
// 生产 ACL 后端要求 PIEQI_SANDBOX_USER_SID 存在且格式合法；缺失/非法一律 fail-closed。
// 错误文本只包含原因，不拼接 SID 原文。
func ValidateSandboxSID(sid string) error {
	s := strings.TrimSpace(sid)
	if s == "" {
		return errors.New("sandbox sid is empty")
	}
	if len(s) > 256 {
		return errors.New("sandbox sid is too long")
	}
	parts := strings.Split(s, "-")
	if len(parts) < 4 {
		return errors.New("sandbox sid has too few components")
	}
	if parts[0] != "S" && parts[0] != "s" {
		return errors.New("sandbox sid must start with S-1-")
	}
	if parts[1] != "1" {
		return errors.New("sandbox sid revision must be 1")
	}
	for i := 2; i < len(parts); i++ {
		if parts[i] == "" {
			return errors.New("sandbox sid has an empty component")
		}
		for _, c := range parts[i] {
			if c < '0' || c > '9' {
				return errors.New("sandbox sid component is not numeric")
			}
		}
		maxBits := 32
		if i == 2 {
			maxBits = 48
		}
		if _, err := strconv.ParseUint(parts[i], 10, maxBits); err != nil {
			return errors.New("sandbox sid component is out of range")
		}
	}
	return nil
}

// IsValidSandboxSID 报告字符串 SID 格式是否合法。
func IsValidSandboxSID(sid string) bool {
	return ValidateSandboxSID(sid) == nil
}

// ValidateExecutable 校验宿主可执行文件路径（存在、非目录；非 Windows 还要求可执行位）。
// 错误文本不包含路径明文（避免日志/事件泄露宿主布局）。
func ValidateExecutable(path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return errors.New("executable path is empty")
	}
	st, err := os.Stat(p)
	if err != nil {
		return errors.New("executable is unavailable")
	}
	if st.IsDir() {
		return errors.New("executable path is a directory")
	}
	if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
		return errors.New("executable file has no execute permission")
	}
	return nil
}
