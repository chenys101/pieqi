package core

import (
	"strings"

	"pieqi/internal/model"
)

// DeriveRequirementOutcome 按 covers_ac / Issue / 人验 / 证据汇总 AC 矩阵（ADR-0021 §3.5）。
//
// 证据闸（workflow-execution-efficiency §9）：有非 deferred AC 时，票绿 alone 不够；
// 须 human_result=pass 或非空 evidence_ref。零 AC 容器：无开放 Issue 即可 done。
func DeriveRequirementOutcome(req *model.Requirement, tasks []*model.Task) *model.RequirementOutcome {
	if req == nil {
		return nil
	}
	byAC := map[string][]*model.Task{}
	for _, t := range tasks {
		if t == nil || t.RequirementID != req.ID {
			continue
		}
		for _, ac := range t.CoversAC {
			if ac == "" {
				continue
			}
			byAC[ac] = append(byAC[ac], t)
		}
	}

	openByAC := map[string][]string{}
	var openIssues []model.Issue
	for _, iss := range req.Issues {
		if iss.Status != model.IssueOpen && iss.Status != model.IssueFixing {
			continue
		}
		openIssues = append(openIssues, iss)
		for _, ac := range iss.CoversAC {
			openByAC[ac] = append(openByAC[ac], iss.ID)
		}
	}

	out := &model.RequirementOutcome{
		RequirementID: req.ID,
		Status:        string(req.Status),
		OpenIssues:    openIssues,
	}
	allGreen := true
	var missingEv []string
	for _, ac := range req.Acceptance {
		row := model.ACOutcome{
			ID:            ac.ID,
			Text:          ac.Text,
			CoveringTasks: taskIDs(byAC[ac.ID]),
			OpenIssueIDs:  openByAC[ac.ID],
			HasEvidence:   acHasEvidence(ac),
			EvidenceKind:  effectiveEvidenceKind(ac),
		}
		switch {
		case ac.Deferred:
			row.State = model.ACDeferred
		case len(openByAC[ac.ID]) > 0:
			row.State = model.ACRed
			allGreen = false
		case ac.HumanResult == "fail":
			row.State = model.ACRed
			allGreen = false
		case acHasEvidence(ac):
			row.State = model.ACGreen
		case hasCompletedCover(byAC[ac.ID]):
			// 票绿是主张不是证据：展示 pending，计入证据缺口。
			row.State = model.ACPending
			allGreen = false
			missingEv = append(missingEv, ac.ID)
		default:
			row.State = model.ACPending
			allGreen = false
			missingEv = append(missingEv, ac.ID)
		}
		out.Acceptance = append(out.Acceptance, row)
	}
	// 零 AC：容器需求，无开放 Issue 即可收口（不得宣称 testing，但可 done）。
	if len(req.Acceptance) == 0 {
		allGreen = len(openIssues) == 0
	}
	out.MissingEvidence = missingEv
	out.CanMarkDone = allGreen && len(openIssues) == 0 && req.Status != model.RequirementCancelled
	return out
}

// acHasEvidence 「有证据」不能只看字段非空。
//
// 判据（ADR-0021 §3.5 加强）：人验 pass，或证据分级为 real。
// adapted（人验/环境适配说明）与 none（未证）都不自动判绿 —— 演练里 4 条 AC 的
// EvidenceRef 写着「未证 | 规则7 改前红未证（无原始输出）」却全绿，就是只判了非空。
func acHasEvidence(ac model.AcceptanceItem) bool {
	kind := effectiveEvidenceKind(ac)
	return kind == model.EvidenceKindReal || kind == model.EvidenceKindHuman
}

// effectiveEvidenceKind 推导一条 AC 的证据分级。
//
// 人验 pass 优先（human）；显式分级的条目按分级；未分级的旧数据按正文判 ——
// 这样历史报告里写着「未证」的证据不会因为加了新字段反而被当成 real。
func effectiveEvidenceKind(ac model.AcceptanceItem) string {
	if ac.HumanResult == "pass" {
		return model.EvidenceKindHuman
	}
	if k := strings.TrimSpace(ac.EvidenceKind); k != "" {
		return k
	}
	if strings.TrimSpace(ac.EvidenceRef) == "" {
		return model.EvidenceKindNone
	}
	return classifyEvidence(ac.EvidenceRef)
}

// classifyEvidence 按证据正文分档。
//
// 只做「是不是未证」这一条硬判据：出现未证/无原始输出/未验证等字样一律 none；
// 说明是人工或环境适配的记 adapted；其余带命令/退出码/数字的视为 real。
func classifyEvidence(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return model.EvidenceKindNone
	}
	low := strings.ToLower(t)
	for _, bad := range []string{"未证", "无原始输出", "未验证", "未运行", "无证据", "not verified", "unverified", "no evidence"} {
		if strings.Contains(low, bad) {
			return model.EvidenceKindNone
		}
	}
	for _, adapted := range []string{"人验", "人工确认", "人工验证", "手动验证", "环境适配", "adapted"} {
		if strings.Contains(low, adapted) {
			return model.EvidenceKindAdapted
		}
	}
	return model.EvidenceKindReal
}

func hasCompletedCover(tasks []*model.Task) bool {
	for _, t := range tasks {
		if t.Status == model.TaskCompleted {
			return true
		}
	}
	return false
}

func taskIDs(tasks []*model.Task) []string {
	if len(tasks) == 0 {
		return nil
	}
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	return ids
}
