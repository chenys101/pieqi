package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
//
// 只用于 failTask 落盘的 Task.Error，不扫 agent 的正常输出——否则测试报告里
// 引用一段 429 报文就会把真实 FAIL 吞掉。
//
// 第二层（2026-12-11）：配额/鉴权/上下文超限从 agent 层以自由文本返回，没有固定前缀，
// 只能按正文标记兜底。实测 R4 test 票 5bcda768 报
//
//	agent run: acp: prompt: code -32003: Quota exceeded: 429 ... 17:48:07 重置
//
// 被当成真实失败，派生 18 条 AC 全红的 blocker Issue + 跑不起来的 fix 票 ee7c0763。
func isInfraFailure(errMsg string) bool {
	s := strings.TrimSpace(errMsg)
	if s == "" {
		return false
	}
	// 第一层：整条错误的前缀（agent 层没跑起来，不是测试结论）。
	// 必须 HasPrefix——正文里出现一行 "agent run:" 不算。
	for _, p := range []string{
		"agent run:",
		"agent open:",
		"create worktree:",
		"自重启后自动接续失败：",
		"claude exit:",
		// 沙箱装配/环境失败（2026-12-30：账户锁定连坐曾派生大量空转 fix 票）
		"sandbox wiring failed",
		"sandbox env:",
		"sandbox hook settings:",
		"sandbox w2:",
		"sandbox git hygiene:",
		"进程被重启打断",
		// prompt cancelled：对端取消整轮（策略 deny/stall），不是测试结论。
		// runner 已限额自动续跑；用尽才落此错——归 infra，不派 issue/fix 票
		//（2026-12-30 用户钉死；覆盖旧「不算 infra」判据）。
		"prompt cancelled",
		// approval timeout：审批等待达总上限的显式终止（S2c），不是测试结论，
		// 不派生 fix/issue 空转。
		errApprovalTimeoutPrefix,
		// 锁等待超时（项目执行锁 / 仓库会话锁排队有界后 fail-closed）：
		// 前面有长任务并非测试结论，不派生 fix/issue 空转。
		"project lock timeout",
		"获取项目执行锁失败",
		"项目执行锁等待超时",
	} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	// 第二层：正文标记兜底（配额 / 限流 / 鉴权 / 上下文超限）。
	lower := strings.ToLower(s)
	for _, kw := range infraKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	for _, code := range infraStatusCodes {
		if hasStatusCode(s, code) {
			return true
		}
	}
	return false
}

// infraKeywords 是配额/鉴权/上下文类失败的正文标记，一律小写后匹配。
var infraKeywords = []string{
	// 配额 / 限流（ACP 的 -32003 是同一家族的网关错误码）
	"quota exceeded",
	"rate limit",
	"-32003",
	// 鉴权
	"unauthorized",
	"authentication",
	"not logged in",
	"登录",
	// 上下文超限
	"context length",
	"token limit",
	"max_tokens",
	// 沙箱错误码（无固定前缀的落盘文本兜底；结构化分类见 OnTaskFailed）
	"sandbox_account_locked",
	"sandbox_doctor_unhealthy",
	"sandbox_repo_session_busy",
	"sandbox_repo_session_timeout",
	"sandbox_repo_session_canceled",
	"sandbox_init_failed",
	"sandbox_denied",
	"token_probe_failed",
	// Go 模块缓存环境错误（缺失模块 / 只读 GOMODCACHE 下 go 下载失败）：
	// 属环境没跑起来，不是测试结论，不派生 fix/issue 空转。
	"gomodcache",
	"module cache",
	"missing go.sum entry",
	"module lookup disabled",
	"cannot find module providing package",
	"go: downloading",
	"read-only file system",
	// 网络瞬断/不可达（git fetch / 网关连接失败属环境没跑起来）
	"dial tcp",
	"connection refused",
	"connection reset",
	"no such host",
	"network is unreachable",
	"i/o timeout",
	"broken pipe",
	"tls handshake timeout",
}

// isInfraTaskFailure 是任务级 infra 判据的唯一入口：
// 错误文本与结构化 FailureClass 都从同一 isInfraFailure 口径派生，
// 不再在调用点另写「只认 2 个枚举」的第二套分类器。
func isInfraTaskFailure(t *model.Task) bool {
	if t == nil {
		return false
	}
	return isInfraFailure(t.Error) || isInfraFailure(t.EffectiveFailureClass())
}

// infraStatusCodes 是「单独成词」才认的 HTTP 状态码——
// 直接 Contains("429") 会把 1429 / 42900 / 端口号误伤。
var infraStatusCodes = []string{"429", "401"}

// hasStatusCode 判断 code 是否作为独立数字出现（前后不是数字）。
// 覆盖 "429 " / "429:" / "429," / "(429)" / 行尾 "429" 等分隔形态。
func hasStatusCode(s, code string) bool {
	start := 0
	for {
		i := strings.Index(s[start:], code)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(code)
		beforeOK := i == 0 || !isASCIIDigit(s[i-1])
		afterOK := end == len(s) || !isASCIIDigit(s[end])
		if beforeOK && afterOK {
			return true
		}
		start = i + 1
		if start >= len(s) {
			return false
		}
	}
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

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
	if t.Role == model.RoleTest && tr.testReportDeclaresFail(output, t) {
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

// testReportDeclaresFail test 票是否声明终验失败（交付纪律约定的人读标记）。
//
// 2026-12-10 修正：旧实现对 output / Task.Output / 全部 EventText 做**全文子串匹配**，
// 只要叙述里出现「总评：FAIL」就判失败。验收报告如实描述负向对照（「临时改坏后脚本
// 正确输出 `总评：FAIL`，随后还原并重跑 PASS」）也会命中，把已完成且已合入的票打成
// failed，再触发假 Issue / 假修复票。越诚实的报告越容易被误杀。
//
// 新口径：
//  1. 只认本票声明的**报告文件**最后一条独立成行的「总评：」；
//  2. 没有报告文件时才退回**最后一条 EventText**（再退回 output），且同样只认行首总评；
//  3. 报告缺失 / 读不到不判失败（不能因为读不到报告把已完成的票打成 failed）。
func (tr *TaskRunner) testReportDeclaresFail(output string, t *model.Task) bool {
	if found, fail := tr.reportFileVerdict(t); found {
		return fail
	}
	return lastNarrativeVerdictFail(output, t)
}

// reportFileVerdict 读取本票声明的报告文件，返回最后一条总评。
// found=false 表示没有可读的报告结论（调用方退回叙述，不因此判失败）。
func (tr *TaskRunner) reportFileVerdict(t *model.Task) (found, fail bool) {
	if t == nil {
		return false, false
	}
	paths := tr.reportPathsFor(t)
	if len(paths) == 0 {
		return false, false
	}
	root := t.WorktreePath
	if root == "" {
		root = t.ProjectPath
	}
	if root == "" {
		return false, false
	}

	type candidate struct {
		path string
		mod  time.Time
	}
	var files []candidate
	for _, rel := range paths {
		p := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		files = append(files, candidate{path: p, mod: st.ModTime()})
	}
	// 同一节点可能声明多份报告；最后一次写入的是最终结论。
	sort.Slice(files, func(i, j int) bool {
		if files[i].mod.Equal(files[j].mod) {
			return files[i].path < files[j].path
		}
		return files[i].mod.After(files[j].mod)
	})
	for _, f := range files {
		text, err := readReportText(f.path)
		if err != nil {
			continue
		}
		if found, fail := lastStandaloneVerdict(text); found {
			return true, fail
		}
	}
	return false, false
}

// reportPathsFor 收集本票声明的报告文件路径（相对仓库根）。
// 来源：pinned plan 的节点票涉及面；plan 不可用时退回 task prompt（票面同样带涉及面）。
func (tr *TaskRunner) reportPathsFor(t *model.Task) []string {
	if t == nil {
		return nil
	}
	var raw []string
	if tr != nil && tr.requirements != nil && t.RequirementID != "" && t.NodeID != "" {
		if rev, err := tr.requirements.PinnedRevision(t.RequirementID); err == nil && rev != nil {
			for i := range rev.Nodes {
				if rev.Nodes[i].NodeID != t.NodeID {
					continue
				}
				for _, tk := range rev.Nodes[i].Tickets {
					raw = append(raw, tk.Scope)
				}
				break
			}
		}
	}
	raw = append(raw, t.Prompt)

	seen := make(map[string]bool)
	var out []string
	for _, s := range raw {
		// Windows 形态的涉及面（docs\changes\x.md）也要认。
		s = strings.ReplaceAll(s, `\`, "/")
		// 复用 node_completion.go 的 docs/*.md 提取；非报告文档没有总评行，会被跳过。
		for _, m := range artifactPathRe.FindAllString(s, -1) {
			p := strings.TrimSpace(m)
			if p == "" || seen[p] {
				continue
			}
			// 只读仓库内的相对路径；绝对路径与 .. 跳出直接忽略。
			if filepath.IsAbs(p) || strings.Contains(p, "..") {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

const maxReportReadBytes = 2 << 20

// readReportText 读报告文件；超大文件只取尾部（总评在末尾，前面的行不影响结论）。
func readReportText(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(b) > maxReportReadBytes {
		b = b[len(b)-maxReportReadBytes:]
	}
	return string(b), nil
}

// lastNarrativeVerdictFail 只看最后一条 EventText（无则 output），避免翻旧轮叙述。
func lastNarrativeVerdictFail(output string, t *model.Task) bool {
	text := ""
	if t != nil {
		for i := len(t.Events) - 1; i >= 0; i-- {
			if t.Events[i].Type == model.EventText {
				text = t.Events[i].Text
				break
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		text = output
	}
	found, fail := lastStandaloneVerdict(text)
	return found && fail
}

// lastStandaloneVerdict 只认独立成行的总评：行首（允许 markdown 标题 / 引用 / 列表 /
// 加粗前缀）出现「总评：」或「总评:」，取最后一条。
//
// 行内提及（「脚本正确输出 `总评：FAIL`、exit 1」）不算——这正是负向对照的常见写法。
// 模板「总评：PASS / FAIL」同时含两种结论，不作为终评。
func lastStandaloneVerdict(text string) (found, fail bool) {
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		s = strings.TrimLeft(s, "#>-*` \t")
		rest, ok := trimVerdictPrefix(s)
		if !ok {
			continue
		}
		verdict, ok := verdictValue(rest)
		if !ok {
			continue
		}
		found, fail = true, verdict == "FAIL"
	}
	return found, fail
}

func trimVerdictPrefix(s string) (string, bool) {
	for _, p := range []string{"总评：", "总评:"} {
		if strings.HasPrefix(s, p) {
			return s[len(p):], true
		}
	}
	return "", false
}

// verdictValue 从「总评：」后的文本取 PASS / FAIL；模板「PASS / FAIL」不认。
func verdictValue(rest string) (string, bool) {
	rest = strings.TrimSpace(rest)
	rest = strings.TrimLeft(rest, "*` \t")
	up := strings.ToUpper(rest)
	switch {
	case strings.HasPrefix(up, "PASS / FAIL"), strings.HasPrefix(up, "PASS/FAIL"),
		strings.HasPrefix(up, "FAIL / PASS"), strings.HasPrefix(up, "FAIL/PASS"):
		return "", false
	case strings.HasPrefix(up, "PASS"):
		return "PASS", true
	case strings.HasPrefix(up, "FAIL"):
		return "FAIL", true
	}
	return "", false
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
