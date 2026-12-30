package core

import (
	"fmt"
	"strings"

	"pieqi/internal/model"
)

// prompt cancelled 自动续跑（2026-12-30，用户钉死：提示词取消不得再导致任务失败）。
//
// 事故链（0d926059）：agent 想 cp 邻票 worktree 的 node_modules → OutOfLease 卡 →
// 用户批准 → Grant 撞 cross_attempt_root 硬边界 fail-closed deny → codebuddy 对端
// 取消整轮（stopReason=cancelled）→ failTask("prompt cancelled")。审批本身没错，
// 错在「对端取消整轮」被当成任务失败。
//
// 对策：非用户拒绝的 prompt cancelled 一律自动续跑（每 Attempt 限额），恢复 prompt
// 告知取消原因与沙箱纪律，让 agent 换路径继续；限额用尽才落 failed，且该错误归
// infra（isInfraFailure），不派生 issue/fix 票。用户主动拒绝仍走 cancelAfterDeny。

// maxPromptCancelRecover 每个 Attempt 的 prompt cancelled 自动续跑预算。
// 取 3：换策略 + 兜底偶发 stall（c0f57a1d 第三次取消是 stall 而非 deny）；
// 再多就是空转烧 token。用尽落 failed 且归 infra，不派 fix 票。
const maxPromptCancelRecover = 3

type promptCancelState struct {
	attempt int
	count   int
}

// notePromptCancelRecovery 记一次自动续跑预算，返回 (是否允许, 第几次)。
// 预算按 Attempt 计：Attempt+1（重建/续跑）重置。并发安全。
func (tr *TaskRunner) notePromptCancelRecovery(taskID string, attempt int) (bool, int) {
	tr.promptCancelMu.Lock()
	defer tr.promptCancelMu.Unlock()
	if tr.promptCancelRecover == nil {
		tr.promptCancelRecover = make(map[string]promptCancelState)
	}
	st := tr.promptCancelRecover[taskID]
	if st.attempt != attempt {
		st = promptCancelState{attempt: attempt}
	}
	if st.count >= maxPromptCancelRecover {
		return false, st.count
	}
	st.count++
	tr.promptCancelRecover[taskID] = st
	return true, st.count
}

// promptCancelRecoveryPrompt 自动续跑的恢复 prompt：说明上一轮为何被取消、
// 不要重复被拒操作、按票面继续。沙箱任务额外带租约/依赖/自测纪律。
func promptCancelRecoveryPrompt(task *model.Task, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "上一轮被对端取消（prompt cancelled），这不是任务失败，现在自动继续（第 %d/%d 次恢复）。\n", n, maxPromptCancelRecover)
	b.WriteString("常见原因：某个审批请求被策略拒绝——例如试图读写其他票的 worktree（跨 Attempt 硬边界，人工批准也无法授权）。")
	b.WriteString("请基于 worktree 里已有的进度继续完成任务，不要重复刚被拒绝的操作，改用本票租约内的路径。\n")
	if task != nil && task.IsSandbox() {
		b.WriteString("沙箱纪律提醒：只在本票 worktree 与租约写根内操作；安装依赖用 npm install（有共享缓存），")
		b.WriteString("禁止复制其他票 worktree 的 node_modules；UI 真机自测走 node web/e2e/run-sandbox.mjs --spec <spec 路径>。\n")
	}
	b.WriteString("如果你判断任务实际已完成，请按票面要求给出结论与产物后正常收尾。")
	return b.String()
}
