package core

import "pieqi/internal/model"

// sandboxExecutionGuidance 沙箱任务首轮 prompt 注入的执行规则（2026-12-30）。
//
// 为什么固化在代码里而不是靠人工注入引导词：沙箱票的 agent 不知道浏览器双通道
// 纪律时会直接起系统 Chrome 自测 UI，触发 Chromium 空密码探测锁死共享账户
// （12-30 两波批量 fail-closed 的根因）。规则随每个沙箱任务的首轮 prompt 下发，
// 不依赖规划章程版本、不依赖人工 intervene。续问不重复注入（首轮已在会话上下文）。
const sandboxExecutionGuidance = "\n\n【沙箱执行规则】\n" +
	"- UI 真机自测只走授权通道：node web/e2e/run-sandbox.mjs --spec <spec 路径>（钉版 headless shell，浏览器目录由设置页配置、经 PIEQI_E2E_BROWSER 注入）。\n" +
	"- 禁止直接启动系统 Chrome、channel:'chrome'、playwright test、npm run test:e2e——会被 policy_deny（sandbox_browser_e2e_forbidden）；宿主通道 run-host.mjs 在沙箱内不可用。\n" +
	"- 测试产物/截图写工作目录；不要在写根内运行可执行镜像（srt-win 拒执行）。\n" +
	"- 要测本票构建：go build -o build/pieqi.new.exe ./cmd/pieqi 后直接跑 run-sandbox.mjs——它会自动经宿主接口把产物提升到可执行目录；禁止自行 cp 二进制到 ~/.pieqi/bin 或其他目录（部署位保护/跨 Attempt 硬边界，批不了）。\n" +
	"- 尽量在租约内完成；租约外写会弹审批卡，删除/push/改基线永远人工审。\n" +
	"- 禁止读写其他票的 worktree（../<其他票ID>/...）：跨 Attempt 硬边界，人工批准也无法授权，会被直接 policy_deny。\n" +
	"- 安装依赖用 npm install（有共享缓存）；禁止从其他票 worktree 复制 node_modules。"

// withSandboxGuidance 沙箱任务首轮 prompt 追加执行规则；非沙箱/续问原样返回。
func withSandboxGuidance(task *model.Task, prompt string, isResume bool) string {
	if task == nil || !task.IsSandbox() || isResume {
		return prompt
	}
	return prompt + sandboxExecutionGuidance
}
