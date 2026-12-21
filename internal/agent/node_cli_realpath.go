package agent

import (
	"path/filepath"
	"strings"
)

// canonicalNodeCLIPath 把解析到的 CLI 入口路径规范化为真实最终路径
// （Windows 经句柄最终路径，跟随 junction/symlink；其他平台用 EvalSymlinks）。
//
// 为什么需要：Windows 上 npm 全局前缀可能是 %APPDATA%\npm 指向别的卷的 junction
// （本机实测 C:\Users\Administrator\AppData\Roaming\npm -> D:\appData\node\npm-global）。
// 沙箱任务以受限令牌执行 CLI，无法遍历宿主用户目录 AppData；若仍用 junction 路径
// 启动（node <junction 路径>），node 的 realpathSync/lstat 会撞上 AppData 被拒
// （EPERM），表现为 ACP 初始化失败（peer disconnected）。改用真实最终路径后，
// 沙箱主体只需在其可读的真实目录上执行，无需改任何 AppData ACL，也不产生第二份安装。
//
// 解析失败时回退原路径（保持既有行为，不引入新的失败面）。
func canonicalNodeCLIPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return p
	}
	if real, err := resolveNodeCLIRealPath(p); err == nil && strings.TrimSpace(real) != "" {
		return filepath.Clean(real)
	}
	return p
}

// nodeCLIPathCleaner 允许测试断言/注入；生产为 canonicalNodeCLIPath。
var nodeCLIPathCleaner = canonicalNodeCLIPath
