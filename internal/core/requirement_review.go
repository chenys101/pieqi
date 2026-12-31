package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"pieqi/internal/model"
)

// DeriveRequirementReview 需求复盘卡（M1）——固定口径，全部从需求事件与任务流派生。
//
// 口径（写在这里，CLI/API 都只读这一份）：
//   - lead：已完成任务（status=completed 且有 finished_at）的 created→finished，
//     输出 P50/P90（分钟）与 lead>60m 的条数/完成条数。无 finished_at 的任务不进样本。
//   - queue：有 started_at 的任务的 created→started，输出总量与 P50/P90（分钟）。
//   - active：有 started_at+finished_at 的任务的 (finished-started) 之和，
//     扣除该任务内 permission_decision 的 manual_allow/manual_deny/timeout_deny 等待时长
//     （即扣掉 human_wait 与 timeout_idle）；无 finished_at 的运行中任务不计。
//   - human_wait：permission_evaluation → permission_decision 配对后，
//     decision ∈ {manual_allow, manual_deny} 的等待总秒数/次数。
//   - timeout_idle：同一配对里 decision=timeout_deny 的等待总秒数/次数。
//   - post_cancel_idle：cancelled/failed 任务从结束（finished_at，缺省 updated_at）到
//     下一次接替（同一 logical_task_id 的下一个 attempt 的 created_at）或人工续跑
//     （该任务结束后新增的 append_prompt intervention）的空档；既无接替也无人续跑的
//     末次失败/取消，空档计到需求收尾（requirement.updated_at）。
//   - attempts per ticket：按 logical_task_id 分组的任务数（attempts）与总任务数。
//   - infra issue 占比：failed 任务中 isInfraFailure(Error) 的占比（与 OnTaskFailed 同口径）。
//   - rework_commits：集成合入（base 上 merge requirement <integrationBranch> 提交）之后
//     base 上的提交里，作者不是 pieqi 或没有 Task: trailer 的提交；由 ReworkCommits 计算。
//   - UI 逃逸数：由 CountParityEscapes 从 parity 报告解析（调用方提供报告；缺省 n/a）。
func DeriveRequirementReview(req *model.Requirement, tasks []*model.Task) *model.RequirementReview {
	if req == nil {
		return nil
	}
	out := &model.RequirementReview{RequirementID: req.ID, Status: string(req.Status)}

	var leadMins, queueMins []float64
	waitByTask := map[string]float64{}
	groups := map[string][]*model.Task{}
	completed, over60 := 0, 0
	failed, infra := 0, 0
	activeSec := 0.0
	totalAttempts := 0

	for _, t := range tasks {
		if t == nil {
			continue
		}
		totalAttempts += maxInt(1, t.Attempt)
		key := t.LogicalTaskID
		if key == "" {
			key = t.ID
		}
		groups[key] = append(groups[key], t)

		if t.Status == model.TaskCompleted {
			completed++
			if t.FinishedAt != nil && !t.CreatedAt.IsZero() {
				mins := t.FinishedAt.Sub(t.CreatedAt).Minutes()
				leadMins = append(leadMins, mins)
				if mins > 60 {
					over60++
				}
			}
		}
		if !t.CreatedAt.IsZero() && t.StartedAt != nil {
			queueMins = append(queueMins, t.StartedAt.Sub(t.CreatedAt).Minutes())
		}

		// 配对 permission_evaluation → permission_decision（按 req_id）。
		evals := map[string]time.Time{}
		waits := 0.0
		for _, ev := range t.Events {
			if ev.Type != model.EventPermissionEvaluation && ev.Type != model.EventPermissionDecision {
				continue
			}
			var inp struct {
				ReqID    string `json:"req_id"`
				Decision string `json:"decision"`
			}
			_ = json.Unmarshal(ev.Input, &inp)
			if ev.Type == model.EventPermissionEvaluation {
				if inp.ReqID != "" {
					evals[inp.ReqID] = ev.At
				}
				continue
			}
			switch inp.Decision {
			case model.PermissionDecisionManualAllow, model.PermissionDecisionManualDeny:
				if start, ok := evals[inp.ReqID]; ok && !ev.At.Before(start) {
					d := ev.At.Sub(start).Seconds()
					out.HumanWait.Count++
					out.HumanWait.TotalSec += d
					waits += d
				}
			case model.PermissionDecisionTimeoutDeny:
				if start, ok := evals[inp.ReqID]; ok && !ev.At.Before(start) {
					d := ev.At.Sub(start).Seconds()
					out.TimeoutIdle.Count++
					out.TimeoutIdle.TotalSec += d
					waits += d
				}
			}
		}
		waitByTask[t.ID] = waits

		if t.StartedAt != nil && t.FinishedAt != nil && !t.FinishedAt.Before(*t.StartedAt) {
			activeSec += t.FinishedAt.Sub(*t.StartedAt).Seconds() - waits
		}
		if t.Status == model.TaskFailed {
			failed++
			if isInfraFailure(t.Error) || isInfraFailure(t.EffectiveFailureClass()) {
				infra++
			}
		}
	}

	out.HumanWait.TotalMin = out.HumanWait.TotalSec / 60
	out.TimeoutIdle.TotalMin = out.TimeoutIdle.TotalSec / 60
	out.ActiveSec = activeSec
	out.Lead = model.ReviewLead{
		P50Min:    percentile(leadMins, 0.5),
		P90Min:    percentile(leadMins, 0.9),
		Over60Min: over60,
		Completed: completed,
		Samples:   len(leadMins),
	}
	out.Queue = model.ReviewQueue{
		P50Min: percentile(queueMins, 0.5),
		P90Min: percentile(queueMins, 0.9),
		Samples: len(queueMins),
	}
	for _, m := range queueMins {
		out.Queue.TotalMin += m
	}
	out.InfraRatio = model.ReviewInfraRatio{Failed: failed, Infra: infra}
	if failed > 0 {
		out.InfraRatio.Ratio = float64(infra) / float64(failed)
	}

	// attempts per ticket
	out.Attempts.Tickets = len(groups)
	out.Attempts.TotalAttempts = totalAttempts
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		gs := groups[k]
		sort.Slice(gs, func(i, j int) bool { return gs[i].Attempt < gs[j].Attempt })
		title := ""
		for _, t := range gs {
			if strings.TrimSpace(t.Title) != "" {
				title = t.Title
				break
			}
		}
		out.Attempts.PerTicket = append(out.Attempts.PerTicket, model.ReviewTicketAttempt{
			Title: title, LogicalTaskID: k, Attempts: len(gs),
		})
	}

	// post_cancel_idle
	reqEnd := req.UpdatedAt
	if reqEnd.IsZero() {
		reqEnd = time.Now()
	}
	for _, k := range keys {
		gs := groups[k]
		for i, t := range gs {
			if t.Status != model.TaskCancelled && t.Status != model.TaskFailed {
				continue
			}
			end := t.UpdatedAt
			if t.FinishedAt != nil && !t.FinishedAt.IsZero() {
				end = *t.FinishedAt
			}
			if end.IsZero() {
				continue
			}
			var next time.Time
			kind := ""
			if i+1 < len(gs) {
				next = gs[i+1].CreatedAt
				kind = "takeover"
			}
			for _, iv := range t.Interventions {
				if iv.Kind == "append_prompt" && iv.CreatedAt.After(end) && (next.IsZero() || iv.CreatedAt.Before(next)) {
					next = iv.CreatedAt
					kind = "manual_resume"
				}
			}
			if next.IsZero() {
				next = reqEnd
				kind = "requirement_end"
			}
			idle := next.Sub(end).Seconds()
			if idle < 0 {
				idle = 0
			}
			out.PostCancel.TotalSec += idle
			out.PostCancel.Items = append(out.PostCancel.Items, model.ReviewIdleItem{
				TaskID: t.ID, Status: string(t.Status), From: end.Format(time.RFC3339),
				To: next.Format(time.RFC3339), IdleSec: idle, NextKind: kind,
			})
		}
	}
	out.PostCancel.TotalMin = out.PostCancel.TotalSec / 60

	out.NA = []string{"rework_commits", "ui_escapes"}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// percentile 线性插值分位数（输入空返回 0）。
func percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	s := append([]float64(nil), vals...)
	sort.Float64s(s)
	idx := float64(len(s)-1) * p
	lo := int(math.Floor(idx))
	hi := lo + 1
	if hi >= len(s) {
		hi = len(s) - 1
	}
	frac := idx - float64(lo)
	return s[lo] + (s[hi]-s[lo])*frac
}

// ReworkCommit 一条候选返工提交。
type ReworkCommit struct {
	SHA     string
	Author  string
	Message string
}

// FilterReworkCommits 返回返工提交 SHA：作者不是 pieqi，或正文没有 Task: trailer。
// `fix(merge)` 是合入本身的结果清理（冲突标记/两侧测试），不算合入后返工，排除。
func FilterReworkCommits(commits []ReworkCommit) []string {
	var out []string
	for _, c := range commits {
		author := strings.TrimSpace(c.Author)
		hasTask := hasTaskTrailer(c.Message)
		subject := strings.ToLower(strings.TrimSpace(strings.SplitN(c.Message, "\n", 2)[0]))
		if strings.HasPrefix(subject, "fix(merge)") {
			continue
		}
		if author != "pieqi" || !hasTask {
			out = append(out, c.SHA)
		}
	}
	return out
}

var taskTrailerRe = regexp.MustCompile(`(?mi)^Task:\s*\S+`)

func hasTaskTrailer(msg string) bool {
	return taskTrailerRe.MatchString(msg)
}

// ReworkCommits 在仓库里算「集成合入后」的返工提交。
//
// base 上找 `merge requirement <integrationBranch>` 的 merge 提交；找不到或仓库不可用
// 返回 note（调用方写 n/a）。存在时取 merge..base 的提交并按 FilterReworkCommits 过滤。
func ReworkCommits(ctx context.Context, repoPath, base, integrationBranch string) ([]string, string) {
	repoPath = strings.TrimSpace(repoPath)
	base = strings.TrimSpace(base)
	integrationBranch = strings.TrimSpace(integrationBranch)
	if repoPath == "" || base == "" || integrationBranch == "" {
		return nil, "repo/base/integration_branch missing"
	}
	if out, err := runGit(ctx, repoPath, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		return nil, "not a git work tree"
	}
	needle := "merge requirement " + integrationBranch
	out, err := runGit(ctx, repoPath, "log", base, "--merges", "--fixed-strings", "--grep="+needle, "-n", "1", "--format=%H")
	if err != nil {
		return nil, "git log failed: " + firstNonEmptyLine(err.Error())
	}
	mergeSHA := strings.TrimSpace(firstNonEmptyLine(out))
	if mergeSHA == "" {
		return nil, "merge commit not found on " + base + " for " + integrationBranch
	}
	raw, err := runGit(ctx, repoPath, "log", "--format=%H%x00%an%x00%B%x1e", mergeSHA+".."+base)
	if err != nil {
		return nil, "git log range failed"
	}
	var commits []ReworkCommit
	for _, rec := range strings.Split(raw, "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x00", 3)
		if len(parts) < 3 {
			continue
		}
		commits = append(commits, ReworkCommit{SHA: strings.TrimSpace(parts[0]), Author: parts[1], Message: parts[2]})
	}
	shas := FilterReworkCommits(commits)
	sort.Strings(shas)
	return shas, fmt.Sprintf("merge %s on %s; rework candidates %d", mergeSHA[:minInt(7, len(mergeSHA))], base, len(shas))
}

// CountParityEscapes 从 parity 报告「逐屏差异清单」表里数判定含 偏差/超集/不一致 的行。
func CountParityEscapes(md string) int {
	inSection := false
	count := 0
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "## ") {
			inSection = strings.Contains(line, "逐屏差异清单")
			continue
		}
		if !inSection || !strings.HasPrefix(line, "|") {
			continue
		}
		if strings.Contains(line, "---") || strings.Contains(line, "判定") {
			continue
		}
		if strings.Contains(line, "偏差") || strings.Contains(line, "超集") || strings.Contains(line, "不一致") {
			count++
		}
	}
	return count
}
