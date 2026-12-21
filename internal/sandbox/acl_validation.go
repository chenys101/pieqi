package sandbox

import (
	"errors"
	"os"
	"runtime"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// ValidateSandboxSID 校验 Windows 字符串 SID 并拒绝宽泛/系统主体（SYSTEM、
// Administrators、Everyone、Users、Authenticated Users、Guests 等）。规则统一
// 收敛到 sandboxd/trust，主进程与 sandboxd 共用同一份实现。
// 错误文本只包含原因，不拼接 SID 原文。
func ValidateSandboxSID(sid string) error {
	return trust.ValidateSandboxSID(sid)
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
