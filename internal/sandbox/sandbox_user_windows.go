//go:build windows

package sandbox

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// DiscoverSandboxSID 从已安装的 srt-win 读取沙箱主体账户 SID（`srt-win status` 输出
// 的 user.user.sid）。它是 PIEQI_SANDBOX_USER_SID 未显式设置时的生产默认来源
// （M5-3 安装器尚未接线；srt-win install 已创建并登记该账户）。
//
// fail-closed：路径为空、执行失败、输出非 JSON、账户未创建或 SID 格式非法一律返回
// 错误，绝不伪造 SID；错误文本不包含 SID/路径明文。
func DiscoverSandboxSID(srtWinPath string, timeout time.Duration) (string, error) {
	exe := strings.TrimSpace(srtWinPath)
	if exe == "" {
		return "", errors.New("sandbox sid discovery: srt-win path is empty")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "status").Output()
	if err != nil {
		return "", errors.New("sandbox sid discovery: srt-win status failed")
	}
	return parseSandboxSIDFromStatusJSON(out)
}
