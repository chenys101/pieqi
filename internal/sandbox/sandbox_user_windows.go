//go:build windows

package sandbox

import (
	"time"

	"github.com/chenys101/pieqi/sandboxd/trust"
)

// DiscoverSandboxSID 从已安装的 srt-win 读取沙箱主体账户 SID（`srt-win status`）。
// 它是 PIEQI_SANDBOX_USER_SID 未显式设置时的生产默认来源。执行前先做信任验证
// （与 sandboxd/trust 共用同一实现）；fail-closed，错误文本不含 SID/路径明文。
func DiscoverSandboxSID(srtWinPath string, timeout time.Duration) (string, error) {
	return trust.DiscoverStatusSID(srtWinPath, timeout)
}
