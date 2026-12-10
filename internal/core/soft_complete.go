package core

import (
	"fmt"
	"strings"

	"pieqi/internal/model"
)

// 软完成收紧（V2.0.1 / docs/notes/approval-miss-and-soft-complete.md）：
// Prompt 已返回且有产出时，不得把「未决审批 / 悬挂 tool_use」静默标成 completed。
// 文案前缀是稳定检索锚点——单测钉死，实现票不得随意改。
const (
	errApprovalUnresolved    = "approval unresolved"
	errToolHungWithoutResult = "tool hung without result"
	errTestReportFail        = "test report: FAIL"
	errPromptCancelled       = "prompt cancelled"
)

// isInfraFailure 区分「测试跑完判 FAIL」与「会话/环境根本没跑起来」。
// 后者以固定错误前缀 surface（见 task_runner.go 的 failTask 调用点），不是测试结论：
// 未登录/网络超时/worktree 失败时灌进自愈链只会 fix→reverify→再次起不来→又开 Issue
// 无限空转（2026-11-30 需求 5afc8691 在 20 分钟内空转出 3 个 Issue、5 张票）。
// 这类失败留给界面标红 + 用户修环境/续问，不开 blocker Issue。
func isInfraFailure(errMsg string) bool {
	s := strings.TrimSpace(errMsg)
	for _, p := range []string{
		"agent open:",
		"create worktree:",
		"自重启后自动接续失败：",
		"claude exit:",
	} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// completeAfterTurn 是 ACP / print 轮末「有产出 → 终态」的唯一入口。
//
// 在 completeTask 之前做中断探测；命中则 failTask（仍可 Resume）。
// 路径 B（choice waiting_input）直接返回，行为不变。
//
// ACP 方向 A：先闭合悬挂 tool_use（合成失败 tool_result），再跑 toolHungWithoutResult，
// 避免「事件仍悬挂却只报 tool hung」；print 无 tool wire 时行为与收紧定案一致。
func (tr *TaskRunner) completeAfterTurn(taskID, output string) {
	t, ok := tr.store.Get(taskID)
	if !ok || t == nil {
		return
	}
	// choice 路径 B：result 已拦截为 waiting_input(choice)，轮末兜底不得改写。
	if t.Status == model.TaskWaitingInput && t.CurrentDecision != nil &&
		t.CurrentDecision.Kind == model.DecisionKindChoice {
		return
	}
	tr.closeHungToolsBeforeComplete(taskID)
	t, ok = tr.store.Get(taskID)
	if !ok || t == nil {
		return
	}
	if reason := tr.softCompleteInterruptReason(taskID, t); reason != "" {
		tr.failTask(taskID, reason)
		// 摘掉孤儿 pending，避免 Resume/下一轮再撞同一条 approval unresolved。
		tr.abandonPendingApprovals(taskID)
		return
	}
	// test 票：报告写了「总评：FAIL」却仍有产出时，不得 completed（否则 OnTaskFailed 不开 Issue）。
	if t.Role == model.RoleTest && testReportDeclaresFail(output, t) {
		tr.failTask(taskID, errTestReportFail)
		return
	}
	// 规划会话「只提问、零文档」不得 completed：agent 把口径问题丢给用户就结束 turn 时，
	// 状态刷成 completed 等于告诉人「跑完了」，而实际一步没走（2026-11-29 首次跑 9c2460a9）。
	// 判失败才能被界面标红、被续问接上（failed 可 Resume）。
	if tr.requirements != nil {
		if reason := tr.requirements.PlanSessionStalled(t); reason != "" {
			tr.requirements.NotePlanSessionStalled(t.RequirementID, taskID)
			tr.failTask(taskID, reason+
				": agent 在等你的答复但没写任何文档；到「打开主会话」续问一句就能继续起草")
			return
		}
	}
	tr.completeTask(taskID, output)

	// 章节推进：规划会话正常收尾后校验当前章，通过则 stage 前进并自动续跑一轮。
	// 必须放在 completeTask 之后（任务已是终态、可 Resume），且不改任务终态；
	// 失败只记需求事件，让人还能手动续问（见 plan_stage.go）。
	if updated, ok := tr.store.Get(taskID); ok && updated != nil {
		tr.maybeAdvancePlanStage(updated)
	}
}

// closeHungToolsBeforeComplete ACP tool wire 存在时：轮末对无 result 的 id 合成闭合。
// 无 wire（print 路径）→ no-op，保留 tool hung without result 闸门。
func (tr *TaskRunner) closeHungToolsBeforeComplete(taskID string) {
	th := tr.toolWire(taskID)
	if th == nil {
		return
	}
	th.Flush()
	th.CloseHung(errToolResultMissingAtTurnEnd)
}

// testReportDeclaresFail test 票正文/事件是否声明终验失败（交付纪律约定的人读标记）。
func testReportDeclaresFail(output string, t *model.Task) bool {
	if testReportTextHasFail(output) {
		return true
	}
	if t == nil {
		return false
	}
	if testReportTextHasFail(t.Output) {
		return true
	}
	for i := len(t.Events) - 1; i >= 0; i-- {
		ev := t.Events[i]
		if ev.Type != model.EventText {
			continue
		}
		if testReportTextHasFail(ev.Text) {
			return true
		}
	}
	return false
}

func testReportTextHasFail(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	// 与终验报告 / DoD 文案对齐；避免误伤普通句子里的 "FAIL"。
	markers := []string{
		"总评：FAIL", "总评: FAIL", "**总评：FAIL**", "**总评: FAIL**",
		"本 test 票判定：failed", "本 test 票判定: failed",
	}
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// softCompleteInterruptReason 返回不得 completed 的稳定 Error 前缀；空串 = 可 completed。
// 优先级：未 settle 的 pending permission → 悬挂 tool_use。不用 plan 完成度作闸。
func (tr *TaskRunner) softCompleteInterruptReason(taskID string, t *model.Task) string {
	if t == nil {
		return ""
	}
	if ph := tr.permWire(taskID); ph != nil {
		if reqID, ok := ph.firstUnsettledPending(); ok {
			if reqID != "" {
				return fmt.Sprintf("%s: %s", errApprovalUnresolved, reqID)
			}
			return errApprovalUnresolved
		}
	}
	if toolHungWithoutResult(t.Events) {
		return errToolHungWithoutResult
	}
	return ""
}

// firstUnsettledPending 报告 wire 是否仍有未 settle 的 pending permission。
// 返回任意一个仍挂着的 reqID（用于 Error 附注）；ok=false 表示没有。
func (pw *PermissionWire) firstUnsettledPending() (reqID string, ok bool) {
	if pw == nil {
		return "", false
	}
	pw.mu.Lock()
	defer pw.mu.Unlock()
	for id := range pw.pending {
		return id, true
	}
	return "", false
}

// toolHungWithoutResult：末条相关事件（tool_use / tool_result）为 tool_use，
// 且事件流中无匹配 ToolUseID 的 tool_result。
func toolHungWithoutResult(events []model.TaskEvent) bool {
	lastIdx := -1
	for i := len(events) - 1; i >= 0; i-- {
		switch events[i].Type {
		case model.EventToolUse, model.EventToolResult:
			lastIdx = i
		default:
			continue
		}
		break
	}
	if lastIdx < 0 || events[lastIdx].Type != model.EventToolUse {
		return false
	}
	id := events[lastIdx].ToolUseID
	if id == "" {
		return true
	}
	for _, ev := range events {
		if ev.Type == model.EventToolResult && ev.ToolUseID == id {
			return false
		}
	}
	return true
}
