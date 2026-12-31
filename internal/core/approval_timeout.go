package core

import "time"

// S2c 审批超时语义（2026-12-31）：
//
// 旧语义：到 hook_timeout（默认 2h）即 Deny → agent 对端取消整轮（prompt cancelled）→
// 夜间空转（30 机实测 3 次 timeout_deny 各 120m，随后空转 450/339/207m）。
//
// 新语义：
//   - hook_timeout 变成**提醒间隔**：到点只发提醒/通知（timeout_notice），不 Deny、
//     不取消，任务保持 waiting_input（approval，进程活，reaper 不会回收 running 中的会话）；
//   - 新增 approval_max_wait 作为**总等待上限**：达到上限才以显式 approval timeout
//     错误终止（归 infra，避免派生 fix 票），并 Deny 一次以释放 agent 进程。
//
// 默认值理由：hook_timeout 默认 2h（沿用既有配置，覆盖午休/一段会议）；总上限默认 24h
// 给"隔夜再看"留出空间，同时给会话/资源占用一个有界上界（审批等待期间会话 running，
// reaper 不回收，若不设上限会无限占用并发槽）。
const DefaultApprovalMaxWait = 24 * time.Hour

// errApprovalTimeoutPrefix 是审批达到总上限时的稳定错误前缀（isInfraFailure 靠它归类）。
const errApprovalTimeoutPrefix = "approval timeout"

// permTimer 是审批定时器的最小句柄（*time.Timer 满足；测试可注入 fake 定时器）。
type permTimer interface {
	Stop() bool
}

// permScheduler 注入定时器工厂：默认 time.AfterFunc；测试用 fake 时钟/定时器替换。
type permScheduler func(d time.Duration, fn func()) permTimer

// defaultPermSchedule 生产默认调度器。
func defaultPermSchedule(d time.Duration, fn func()) permTimer {
	return time.AfterFunc(d, fn)
}

// approvalTimeoutError 生成达上限时落盘的稳定错误串（前缀固定，归 infra）。
func approvalTimeoutError(maxWait time.Duration, toolTitle string) string {
	tool := ""
	if toolTitle != "" {
		tool = "（工具 " + toolTitle + "）"
	}
	return errApprovalTimeoutPrefix + ": 审批等待超过 " + humanDuration(maxWait) + tool
}
