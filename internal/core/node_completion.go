package core

import (
	"context"
	"regexp"
	"strings"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 节点完成判据（R3 / TK-04；AC-3.1/3.2/3.3、AC-4.1、AC-4.4）。
//
// 背景：一个执行节点 = 一张 Task。任务终态只说明 agent 这一轮跑完了，不说明
// 节点在规划里声明的文档产物合格。R3 在「任务已合法 completed」之后追加一个维度：
// 若节点票的涉及面声明了规划文档，就跑一次三态校验器，结论落 Task.ArtifactCheck，
// 由 NodeDone 决定这张票算不算「节点完成」，进而决定下游能不能被推进。
//
// 硬边界（与 docs/notes/approval-miss-and-soft-complete.md 的三条硬否决一致）：
//   - 不改 Task.Status（completed 永远不改成 failed）；产物不合格只影响 NodeDone。
//   - 不改 completeTask 的进入条件（审批 / 悬挂 tool_use 仍走 failTask）。
//   - 未声明产物 / 老数据（ArtifactCheck=nil）恒 NodeDone=true（AC-4.4）。
//
// 「规划产物」与「产物（Artifact，见 CONTEXT）」是两回事：前者是**节点在规划文档里
// 声明的待写文档**，校验的是结构；后者是 Agent 产出的可打开文件。命名沿用 ArtifactCheck
// 是为了跟 design/CONTEXT 对齐，别据此把它接进 Preview / 文件清单。

const (
	// artifactFaultUnresolvedPath 是「节点声明了文档产物却抽不到具体路径」的故障原因。
	// 由完成判定侧产生，**不进** doc_validate.go 的 DocFault* 词表（那是进程边界故障），
	// 避免两套口径混用（见 TK-01 handoff）。
	artifactFaultUnresolvedPath = "unresolved_path"
)

// artifactPathRe 从票涉及面里抽文档路径：含 docs/ 且以 .md 结尾的 token。
// 允许相对前缀与前导 `./`、`../`；后面统一把 `\` 换 `/`。
var artifactPathRe = regexp.MustCompile(`(?i)[\w./\\-]*docs/[\w./\\-]+\.md`)

// NodeDone 报告一个节点（= 一张 Task）是否算完成。
//
// 先判状态：只有 completed 才可能算完成（AC-3.3：running / planned 恒否 —— 哪怕
// 产物文件此刻恰好能通过校验）。再看产物：nil（未声明产物 / 老数据）→ 完成；
// pass / fault → 完成；fail → 不算完成。
//
// fault 是环境问题（校验器起不来 / 超时 / 输出不可解析 / 声明无路径），按 fail-open
// 放行；任何新代码不得把 fault 归并进 fail。
func NodeDone(t *model.Task) bool {
	if t == nil || t.Status != model.TaskCompleted {
		return false
	}
	if t.ArtifactCheck == nil {
		return true
	}
	return t.ArtifactCheck.Kind == string(DocVerdictPass) ||
		t.ArtifactCheck.Kind == string(DocVerdictFault)
}

// NodeArtifacts 判定某节点是否声明了规划文档产物，并抽出具体路径。
//
// declared=false 的三种情形（一律不校验，AC-4.4）：
//  1. 无 pinned plan / nodeID 为空 / 找不到该节点；
//  2. 节点没有票（无涉及面声明）；
//  3. 节点所有票的涉及面都不是「纯文档」（looksLikeDocScope 全 false）。
//
// declared=true 却抽不到任何 `.md` 路径 → fault=unresolved_path（fail-open + warn），
// 不静默跳过：声明存在却定位不到是配置缺陷，必须看得见（design §3.4）。
// 路径是否存在不在这里预判 —— 文件缺失由校验器退 2 → fault/usage，同样 fail-open。
func NodeArtifacts(rev *model.PlanRevision, nodeID string) (declared bool, paths []string, fault string) {
	nodeID = strings.TrimSpace(nodeID)
	if rev == nil || nodeID == "" {
		return false, nil, ""
	}
	var node *model.NodeRevision
	for i := range rev.Nodes {
		if strings.TrimSpace(rev.Nodes[i].NodeID) == nodeID {
			node = &rev.Nodes[i]
			break
		}
	}
	if node == nil || len(node.Tickets) == 0 {
		return false, nil, ""
	}

	docLike := false
	for _, tk := range node.Tickets {
		// 归一化 `\` → `/`：Windows 形态的涉及面（docs\changes\x.md）也要认，
		// 否则 looksLikeDocScope 会因找不到 "docs/" 而漏判。
		if looksLikeDocScope(strings.ReplaceAll(tk.Scope, `\`, "/")) {
			docLike = true
			break
		}
	}
	if !docLike {
		return false, nil, ""
	}

	seen := make(map[string]bool)
	for _, tk := range node.Tickets {
		scope := strings.ReplaceAll(tk.Scope, `\`, "/")
		for _, raw := range artifactPathRe.FindAllString(scope, -1) {
			p := strings.TrimSpace(raw)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return true, nil, artifactFaultUnresolvedPath
	}
	return true, paths, ""
}

// nodeArtifactsFor 从 pinned plan 解析节点产物声明。
// 短路径 / 无 NodeID / 无 pinned plan → 未声明（不校验，行为与改动前一致）。
func (tr *TaskRunner) nodeArtifactsFor(t *model.Task) (bool, []string, string) {
	if tr == nil || t == nil || tr.requirements == nil {
		return false, nil, ""
	}
	if strings.TrimSpace(t.RequirementID) == "" || strings.TrimSpace(t.NodeID) == "" {
		return false, nil, ""
	}
	rev, err := tr.requirements.PinnedRevision(t.RequirementID)
	if err != nil || rev == nil {
		return false, nil, ""
	}
	return NodeArtifacts(rev, t.NodeID)
}

// docValidatorFor 构造一次校验器实例；单测可经 docValidatorFactory 注入 fake exec。
func (tr *TaskRunner) docValidatorFor(workDir string) docValidator {
	if tr.docValidatorFactory != nil {
		return tr.docValidatorFactory(workDir)
	}
	return newDocValidator(workDir)
}

// evaluateNodeArtifact 在任务已 completed 之后判定节点产物，并把结论写回
// Task.ArtifactCheck。返回最新 Task（供 NodeDone / 调度使用）；未声明产物时原样返回。
//
// 调用点只有一个：completeTask 的 transition(completed) 之后。它不改 Status，
// 也永远不会把 completed 改成 failed —— 产物不合格只让 NodeDone 为假。
func (tr *TaskRunner) evaluateNodeArtifact(task *model.Task) *model.Task {
	if tr == nil || task == nil {
		return task
	}
	declared, paths, fault := tr.nodeArtifactsFor(task)
	if !declared {
		return task
	}

	var verdict DocVerdict
	if fault != "" {
		// 声明了文档产物却定位不到路径：环境/配置缺陷，不阻断完成。
		verdict = DocVerdict{Kind: DocVerdictFault, Fault: fault, CheckedAt: time.Now()}
	} else {
		verdict = tr.docValidatorFor(task.ProjectPath).Validate(context.Background(), paths)
		if len(verdict.Paths) == 0 {
			verdict.Paths = paths
		}
	}

	updated := tr.transition(task.ID, "", func(t *model.Task) {
		t.ArtifactCheck = &model.ArtifactCheck{
			Kind:       string(verdict.Kind),
			Violations: append([]string(nil), verdict.Violations...),
			Fault:      verdict.Fault,
			Paths:      append([]string(nil), verdict.Paths...),
			CheckedAt:  verdict.CheckedAt,
		}
	})
	if updated == nil {
		updated = task
	}

	switch verdict.Kind {
	case DocVerdictFail:
		tr.appendEvent(task.ID, model.TaskEvent{
			Type: model.EventStatus,
			Text: "产物校验不通过：" + strings.Join(verdict.Violations, "；"),
		})
	case DocVerdictFault:
		text := "产物校验 warn（" + verdict.Fault + "）：故障放行，不阻断节点完成"
		if verdict.Fault == artifactFaultUnresolvedPath {
			text = "产物校验 warn（unresolved_path）：节点声明了规划文档产物但未定位到具体路径，故障放行"
		}
		if tr.logger != nil {
			tr.logger.Warn("node artifact check fault",
				zap.String("task", task.ID),
				zap.String("fault", verdict.Fault))
		}
		tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus, Text: text})
	}
	return updated
}
