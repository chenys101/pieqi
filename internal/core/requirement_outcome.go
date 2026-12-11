package core

import (
	"regexp"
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
// 判据顺序（ADR-0021 §3.5 的原意是「只判非空不行」，不是「见到人验就降级」）：
//
//  1. 正文开头就是「未证/无原始输出」→ none（历史写法如「未证 | 规则7 改前红未证」，
//     即使后面带了命令字样也不得升 real）。
//  2. 命中可复核的命令证据（退出码 / go test ok / HTTP 状态）→ real。
//     这些是断言本身；「人验」「无证据」等词常出现在描述测试场景的句子里
//     （如「人验补齐 → POST /done 200」「无证据时不能绕关单」），不能据此降级。
//  3. 没有命令证据时，才用关键词降级：未证类 → none；人验/环境适配类 → adapted。
//  4. 其余视为 real。
func classifyEvidence(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return model.EvidenceKindNone
	}
	low := strings.ToLower(t)
	// 1. 开头即未证：防「未证 | ... exit 0」这类历史写法被误升。
	for _, bad := range evidenceUnprovenMarkers {
		if strings.HasPrefix(low, bad) {
			return model.EvidenceKindNone
		}
	}
	// 2. 先判命令证据，再判关键词。
	for _, re := range evidenceCommandPatterns {
		if re.MatchString(low) {
			return model.EvidenceKindReal
		}
	}
	// 3. 无命令证据：关键词降级。
	for _, bad := range evidenceNoneMarkers {
		if strings.Contains(low, bad) {
			return model.EvidenceKindNone
		}
	}
	for _, adapted := range evidenceAdaptedMarkers {
		if strings.Contains(low, adapted) {
			return model.EvidenceKindAdapted
		}
	}
	return model.EvidenceKindReal
}

var (
	// evidenceCommandPatterns 可复核的命令证据形态：命令 + 退出码、go test 的 ok N s、HTTP 状态码。
	evidenceCommandPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bexit\s*=?\s*\d+`),
		regexp.MustCompile(`\bok\s+\d+(?:\.\d+)?s\b`),
		regexp.MustCompile(`\bhttp(?:/\d(?:\.\d)?)?\s+\d{3}\b`),
	}
	// evidenceUnprovenMarkers 出现在正文开头即判 none 的词。
	evidenceUnprovenMarkers = []string{"未证", "无原始输出", "未验证", "未运行", "not verified", "unverified"}
	// evidenceNoneMarkers 无命令证据时降级为 none 的词。
	evidenceNoneMarkers = []string{"未证", "无原始输出", "未验证", "未运行", "无证据", "not verified", "unverified", "no evidence"}
	// evidenceAdaptedMarkers 无命令证据时降级为 adapted 的词。
	evidenceAdaptedMarkers = []string{"人验", "人工确认", "人工验证", "手动验证", "环境适配", "adapted"}
)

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
