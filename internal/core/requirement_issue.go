package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"

	"github.com/google/uuid"
)

// ErrIssueNotFound 需求下找不到该 Issue（API 据此返回 404，而不是假 200）。
var ErrIssueNotFound = errors.New("issue not found")

// OpenIssueResult 开立 Issue 的结果（blocker 可能已带 Fix Task）。
type OpenIssueResult struct {
	Requirement *model.Requirement `json:"requirement"`
	Issue       *model.Issue       `json:"issue"`
	FixTask     *model.Task        `json:"fix_task,omitempty"`
}

// OpenIssue 登记缺陷（验证失败 → 再开发只经此入口）。
// blocker：自动建 Fix Task（planned）；major/minor：保持 open，等人 ConfirmFix。
func (s *RequirementStore) OpenIssue(requirementID string, draft model.Issue) (*OpenIssueResult, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return nil, fmt.Errorf("task store not wired")
	}
	r, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	if r.Status == model.RequirementCancelled || r.Status == model.RequirementDone {
		return nil, fmt.Errorf("requirement is %s", r.Status)
	}

	now := time.Now()
	iss := draft
	if strings.TrimSpace(iss.ID) == "" {
		iss.ID = uuid.New().String()
	}
	if strings.TrimSpace(iss.Title) == "" {
		return nil, fmt.Errorf("issue title required")
	}
	switch iss.Severity {
	case model.SeverityBlocker, model.SeverityMajor, model.SeverityMinor:
	default:
		iss.Severity = model.SeverityMajor
	}
	iss.Status = model.IssueOpen
	iss.CreatedAt = now
	iss.UpdatedAt = now
	iss.FixTaskID = ""
	iss.ReverifyTaskID = ""

	var fix *model.Task
	if iss.Severity == model.SeverityBlocker {
		ft, err := s.buildFixTask(r, &iss)
		if err != nil {
			return nil, err
		}
		got, err := ts.Create(ft)
		if err != nil {
			return nil, fmt.Errorf("create fix task: %w", err)
		}
		fix = got
		iss.Status = model.IssueFixing
		iss.FixTaskID = got.ID
	}

	snap, _ := json.Marshal(iss)
	updated, err := s.Update(requirementID, func(req *model.Requirement) bool {
		req.Issues = append(req.Issues, iss)
		appendReqEvent(req, model.ReqEventIssue, "opened issue "+iss.ID, string(snap), now)
		// 新开 Issue = 新活：testing 下也要回退 active（design §3.3 / AC-3.6）。
		// 守卫（:37）只拒 done/cancelled，不拒 testing，否则这条回永远走不到。
		if req.Status == model.RequirementDraft || req.Status == model.RequirementTesting {
			req.Status = model.RequirementActive
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	// 返回带最新 Issue 的指针
	var saved *model.Issue
	for i := range updated.Issues {
		if updated.Issues[i].ID == iss.ID {
			saved = &updated.Issues[i]
			break
		}
	}
	return &OpenIssueResult{Requirement: updated, Issue: saved, FixTask: fix}, nil
}

// ConfirmFix 人对 major/minor Issue 确认派修 → 建 Fix Task，状态 fixing。
func (s *RequirementStore) ConfirmFix(requirementID, issueID string) (*OpenIssueResult, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return nil, fmt.Errorf("task store not wired")
	}
	r, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	var target *model.Issue
	for i := range r.Issues {
		if r.Issues[i].ID == issueID {
			target = &r.Issues[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("issue not found: %s", issueID)
	}
	if target.Status != model.IssueOpen {
		return nil, fmt.Errorf("issue %s is %s, want open", issueID, target.Status)
	}
	if target.FixTaskID != "" {
		return nil, fmt.Errorf("issue already has fix task")
	}

	ft, err := s.buildFixTask(r, target)
	if err != nil {
		return nil, err
	}
	got, err := ts.Create(ft)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	updated, err := s.Update(requirementID, func(req *model.Requirement) bool {
		for i := range req.Issues {
			if req.Issues[i].ID != issueID {
				continue
			}
			req.Issues[i].Status = model.IssueFixing
			req.Issues[i].FixTaskID = got.ID
			req.Issues[i].UpdatedAt = now
			appendReqEvent(req, model.ReqEventIssue, "confirm fix "+issueID+" → "+got.ID, "", now)
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	var saved *model.Issue
	for i := range updated.Issues {
		if updated.Issues[i].ID == issueID {
			saved = &updated.Issues[i]
			break
		}
	}
	return &OpenIssueResult{Requirement: updated, Issue: saved, FixTask: got}, nil
}

// ResolveIssue 将 Issue 标为 resolved（重验通过或人确认）。
//
// fixing 状态下修复票若已 cancelled/failed，不会再有重验回流把 Issue 关掉；人工 resolve
// 必须真正落成 resolved，否则需求被永久锁死（open_issues 恒为 1）。已 resolved 幂等成功；
// 找不到 Issue 返回 ErrIssueNotFound，避免 API 假 200。
func (s *RequirementStore) ResolveIssue(requirementID, issueID string) (*model.Requirement, error) {
	now := time.Now()
	found := false
	updated, err := s.Update(requirementID, func(req *model.Requirement) bool {
		for i := range req.Issues {
			if req.Issues[i].ID != issueID {
				continue
			}
			found = true
			if req.Issues[i].Status == model.IssueResolved {
				return false // 幂等：已 resolved 不再改
			}
			req.Issues[i].Status = model.IssueResolved
			req.Issues[i].UpdatedAt = now
			// 对应 AC 人验 fail 清掉，允许转绿
			for j := range req.Acceptance {
				for _, ac := range req.Issues[i].CoversAC {
					if req.Acceptance[j].ID == ac && req.Acceptance[j].HumanResult == "fail" {
						req.Acceptance[j].HumanResult = "pass"
					}
				}
			}
			appendReqEvent(req, model.ReqEventIssue, "resolved "+issueID, "", now)
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrIssueNotFound, issueID)
	}
	return updated, nil
}

// HumanVerify 写入人验结论；fail 时自动 OpenIssue（major）。
func (s *RequirementStore) HumanVerify(requirementID, acID string, pass bool, detail string) (*OpenIssueResult, error) {
	acID = strings.TrimSpace(acID)
	if acID == "" {
		return nil, fmt.Errorf("ac_id required")
	}
	r0, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	found := false
	for _, ac := range r0.Acceptance {
		if ac.ID == acID {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("acceptance not found: %s", acID)
	}

	now := time.Now()
	result := "fail"
	if pass {
		result = "pass"
	}
	_, err := s.Update(requirementID, func(req *model.Requirement) bool {
		for i := range req.Acceptance {
			if req.Acceptance[i].ID != acID {
				continue
			}
			req.Acceptance[i].HumanResult = result
			// 人验的「为什么」也是证据：只留 pass/fail，下一个人看交付页只能重跑一遍。
			if d := strings.TrimSpace(detail); d != "" {
				req.Acceptance[i].EvidenceRef = mergeHumanEvidence(req.Acceptance[i].EvidenceRef, d)
			}
			appendReqEvent(req, model.ReqEventStatus, "human verify "+acID+"="+result, detail, now)
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	if pass {
		r, _ := s.Get(requirementID)
		return &OpenIssueResult{Requirement: r}, nil
	}
	title := "AC " + acID + " human verify failed"
	if detail != "" {
		title = truncateRunes(detail, 60)
	}
	return s.OpenIssue(requirementID, model.Issue{
		Title:    title,
		Detail:   detail,
		Severity: model.SeverityMajor,
		CoversAC: []string{acID},
	})
}

// HumanVerifyItem 一条人验结论。Detail 是「凭什么这么判」，落 EvidenceRef。
type HumanVerifyItem struct {
	AC     string `json:"ac"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

// HumanVerifyBatch 批量写人验结论：一次 Update、一条汇总事件。
//
// 逐条点 30 次的体验问题不只是「点得累」：每次 Update 都刷一条事件，
// 30 条人验把真正的事件流冲干净。这里一次写完，事件只留一行汇总，fail 的再逐条开 Issue。
func (s *RequirementStore) HumanVerifyBatch(requirementID string, items []HumanVerifyItem) (*model.Requirement, error) {
	if s == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("items required")
	}
	r0, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	if r0.Status == model.RequirementCancelled {
		return nil, fmt.Errorf("requirement is %s", r0.Status)
	}
	known := make(map[string]bool, len(r0.Acceptance))
	for _, ac := range r0.Acceptance {
		known[ac.ID] = true
	}
	seen := make(map[string]bool, len(items))
	var unknown []string
	for _, it := range items {
		id := strings.TrimSpace(it.AC)
		if id == "" || !known[id] {
			unknown = append(unknown, it.AC)
			continue
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate ac in batch: %s", id)
		}
		seen[id] = true
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("acceptance not found: %s", strings.Join(unknown, ", "))
	}
	// done 之后再判 fail 会写进结论却开不了 Issue（OpenIssue 拒绝已关单需求），
	// 那就是「判了但没人修」——直接拒绝，让用户先撤回需求状态。
	if r0.Status == model.RequirementDone {
		for _, it := range items {
			if !it.Pass {
				return nil, fmt.Errorf("requirement is done; reopen it before recording a failure")
			}
		}
	}

	now := time.Now()
	var failed []HumanVerifyItem
	_, err := s.Update(requirementID, func(req *model.Requirement) bool {
		nPass, nFail := 0, 0
		for i := range req.Acceptance {
			for _, it := range items {
				if req.Acceptance[i].ID != strings.TrimSpace(it.AC) {
					continue
				}
				if it.Pass {
					req.Acceptance[i].HumanResult = "pass"
					nPass++
				} else {
					req.Acceptance[i].HumanResult = "fail"
					nFail++
					failed = append(failed, it)
				}
				if d := strings.TrimSpace(it.Detail); d != "" {
					req.Acceptance[i].EvidenceRef = mergeHumanEvidence(req.Acceptance[i].EvidenceRef, d)
				}
			}
		}
		appendReqEvent(req, model.ReqEventStatus,
			fmt.Sprintf("human verify %d 条：pass %d / fail %d", len(items), nPass, nFail), "", now)
		return true
	})
	if err != nil {
		return nil, err
	}
	// OpenIssue 自己会 Update：必须在上面那次 Update 之外做（RWMutex 不可重入）。
	for _, it := range failed {
		detail := strings.TrimSpace(it.Detail)
		title := "AC " + it.AC + " human verify failed"
		if detail != "" {
			title = truncateRunes(detail, 60)
		}
		_, _ = s.OpenIssue(requirementID, model.Issue{
			Title:    title,
			Detail:   detail,
			Severity: model.SeverityMajor,
			CoversAC: []string{it.AC},
		})
	}
	r, _ := s.Get(requirementID)
	return r, nil
}

// mergeHumanEvidence 把人的一句结论追加进证据，幂等（同一条不重复追加）。
func mergeHumanEvidence(existing, detail string) string {
	line := "人验：" + strings.TrimSpace(detail)
	existing = strings.TrimSpace(existing)
	if existing == "" {
		return line
	}
	if strings.Contains(existing, line) {
		return existing
	}
	return existing + "\n" + line
}

// MarkDone 全部 AC 绿且无开放 Issue 时收口需求。
//
// 关单两闸在 DeriveRequirementOutcome / Update 之前依次过：文档对称校验 → 证据比例。
// 文档 I/O 必须锁外做（checkMarkDoneGates 里经 readPlanDocForGate 读盘）——
// Update 的 mutator 持写锁，锁内再 Get / ReadPlanDoc 会自锁死。
func (s *RequirementStore) MarkDone(requirementID string) (*model.Requirement, error) {
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	r, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	if err := s.checkMarkDoneGates(r); err != nil {
		return nil, err
	}
	outcome := DeriveRequirementOutcome(r, tasksInRequirement(ts, requirementID))
	if outcome == nil || !outcome.CanMarkDone {
		return nil, fmt.Errorf("requirement not ready to mark done")
	}
	now := time.Now()
	return s.Update(requirementID, func(req *model.Requirement) bool {
		req.Status = model.RequirementDone
		appendReqEvent(req, model.ReqEventStatus, "marked done", "", now)
		return true
	})
}

// OnTaskCompleted 任务完成时的回流钩子：拆分建议→提案；Fix → 建重验；重验完成 → Resolve。
func (s *RequirementStore) OnTaskCompleted(t *model.Task) {
	if s == nil || t == nil || t.RequirementID == "" {
		return
	}
	if IsSplitSuggestTask(t) {
		s.tryIngestSplitSuggestFromTask(t)
		return
	}
	if IsAcceptanceDraftTask(t) {
		s.tryIngestAcceptanceDraftFromTask(t)
		return
	}
	// test 票交的逐条结论 → AC 证据（验收闸唯一的自动来源）。
	// 必须在这里做：结论文件在 worktree 里，任务收尾后 worktree 可能被回收。
	s.IngestAcceptanceResults(t)

	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return
	}
	r, ok := s.Get(t.RequirementID)
	if !ok {
		return
	}

	// Fix Task 完成 → 建 reverify planned
	for _, iss := range r.Issues {
		if iss.FixTaskID == t.ID && iss.Status == model.IssueFixing && iss.ReverifyTaskID == "" {
			s.spawnReverify(r, &iss, t)
			return
		}
	}
	// Reverify 完成 → resolve
	for _, iss := range r.Issues {
		if iss.ReverifyTaskID == t.ID && iss.Status == model.IssueFixing {
			_, _ = s.ResolveIssue(t.RequirementID, iss.ID)
			return
		}
	}
}

// OnTaskFailed test 票失败 → 自动 OpenIssue(blocker) 并建 Fix（docs/notes/requirement-delivery.md）。
// 同一 source_task 不重复开立。
func (s *RequirementStore) OnTaskFailed(t *model.Task) {
	if s == nil || t == nil || t.RequirementID == "" {
		return
	}
	if t.Role != model.RoleTest {
		return
	}
	// 结构化失败分类优先于文本：沙箱准入/初始化失败（账户锁定/doctor/busy/策略拒绝）
	// 是环境问题不是测试结论——即便 Error 文本形似真 FAIL 也不开 Issue。
	switch t.EffectiveFailureClass() {
	case model.FailureClassSandboxDenied, model.FailureClassSandboxInitFailed:
		return
	}
	// 基础设施失败（未登录/网络超时/worktree/沙箱装配/重启打断等）不是测试结论，不进自愈链。
	// 否则 fix→reverify→再次起不来→又开 Issue 无限空转（见 isInfraFailure）。
	if isInfraFailure(t.Error) {
		return
	}
	if IsSplitSuggestTask(t) {
		return
	}
	r, ok := s.Get(t.RequirementID)
	if !ok {
		return
	}
	for _, iss := range r.Issues {
		if iss.SourceTaskID == t.ID && iss.Status != model.IssueResolved {
			return
		}
	}
	title := "test failed: " + truncateRunes(t.Title, 48)
	detail := strings.TrimSpace(t.Error)
	if detail == "" {
		detail = "test task failed without error detail"
	}
	_, _ = s.OpenIssue(t.RequirementID, model.Issue{
		Title:        title,
		Detail:       detail,
		Severity:     model.SeverityBlocker,
		CoversAC:     append([]string(nil), t.CoversAC...),
		SourceTaskID: t.ID,
	})
}

func (s *RequirementStore) spawnReverify(r *model.Requirement, iss *model.Issue, fix *model.Task) {
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return
	}
	prompt := fmt.Sprintf("Re-verify after fix for issue %q (%s).\nAC: %s\n\nConfirm the acceptance criteria still hold.",
		iss.Title, iss.ID, strings.Join(iss.CoversAC, ", "))
	// 继承 fix 票的 agent/model：fix 是刚跑完的票，agent 必有值。
	// 否则 reverify 停在 planned，startPlannedTasks 的「agent unset」门禁会把它永久跳过，
	// 整条 test→fix→reverify 自愈链断在最后一步（issue 永远 fixing、AC 全红、需求无法收口）。
	task := &model.Task{
		ID:            uuid.New().String(),
		Source:        model.SourceHTTP,
		Status:        model.TaskPlanned,
		RequirementID: r.ID,
		ProjectID:     r.ProjectID,
		ProjectPath:   r.ProjectPath,
		Prompt:        prompt,
		Title:         "reverify:" + iss.ID,
		Role:          model.RoleTest,
		Agent:         strings.TrimSpace(fix.Agent),
		Model:         strings.TrimSpace(fix.Model),
		CoversAC:      append([]string(nil), iss.CoversAC...),
		DependsOn:     []string{fix.ID},
		Verify:        model.VerifyAuto,
	}
	got, err := ts.Create(task)
	if err != nil {
		return
	}
	now := time.Now()
	_, _ = s.Update(r.ID, func(req *model.Requirement) bool {
		for i := range req.Issues {
			if req.Issues[i].ID != iss.ID {
				continue
			}
			req.Issues[i].ReverifyTaskID = got.ID
			req.Issues[i].UpdatedAt = now
			appendReqEvent(req, model.ReqEventIssue, "reverify "+iss.ID+" → "+got.ID, "", now)
			return true
		}
		return false
	})
	// A：源测永久 failed；把仍挂 SourceTaskID 的下游边改挂到重验票，否则 DepsSatisfied 永假。
	// 假绿门禁仍在：重验未 completed 前下游不得开跑。
	if src := strings.TrimSpace(iss.SourceTaskID); src != "" {
		retargetDependsOn(ts, r.ID, src, got.ID)
	}
}

// retargetDependsOn 将同需求内 DependsOn 中的 fromID 替换为 toID（去重）。
// 用于 Fix→重验回流：死源测边改挂到新重验票，使 DAG 可闭环。
func retargetDependsOn(store *TaskStore, requirementID, fromID, toID string) int {
	if store == nil || fromID == "" || toID == "" || fromID == toID {
		return 0
	}
	n := 0
	for _, t := range store.List() {
		if requirementID != "" && t.RequirementID != requirementID {
			continue
		}
		if !dependsOnContains(t.DependsOn, fromID) {
			continue
		}
		id := t.ID
		_, err := store.Update(id, func(x *model.Task) bool {
			next := make([]string, 0, len(x.DependsOn))
			seen := map[string]bool{}
			changed := false
			for _, d := range x.DependsOn {
				if d == fromID {
					d = toID
					changed = true
				}
				if d == "" || seen[d] {
					continue
				}
				seen[d] = true
				next = append(next, d)
			}
			if !changed {
				return false
			}
			x.DependsOn = next
			return true
		})
		if err == nil {
			n++
		}
	}
	return n
}

// RepairReverifyDeps 幂等：按 Issue 的 Source→Reverify 改挂依赖边（兜住旧图 / 漏改挂）。
func (s *RequirementStore) RepairReverifyDeps(requirementID string) int {
	if s == nil || requirementID == "" {
		return 0
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return 0
	}
	r, ok := s.Get(requirementID)
	if !ok {
		return 0
	}
	n := 0
	for _, iss := range r.Issues {
		src := strings.TrimSpace(iss.SourceTaskID)
		rev := strings.TrimSpace(iss.ReverifyTaskID)
		if src == "" || rev == "" {
			continue
		}
		n += retargetDependsOn(ts, requirementID, src, rev)
	}
	return n
}

func dependsOnContains(deps []string, id string) bool {
	for _, d := range deps {
		if d == id {
			return true
		}
	}
	return false
}

func (s *RequirementStore) buildFixTask(r *model.Requirement, iss *model.Issue) (*model.Task, error) {
	if r == nil || iss == nil {
		return nil, fmt.Errorf("nil requirement/issue")
	}
	prompt := fmt.Sprintf("Fix issue: %s\n\n%s\n\nCovered AC: %s",
		iss.Title, iss.Detail, strings.Join(iss.CoversAC, ", "))
	// 继承触发源票（失败的 test / 人验票）的 agent/model，避免 fix 停在 planned 被
	// startPlannedTasks 的「agent unset」门禁跳过。查不到源票（人工登记的 issue）时留空，
	// 由前端启动弹窗让用户选 —— 不猜测、不编造 agent。
	agent, modelName := s.agentFromSource(iss.SourceTaskID)
	return &model.Task{
		ID:            uuid.New().String(),
		Source:        model.SourceHTTP,
		Status:        model.TaskPlanned,
		RequirementID: r.ID,
		ProjectID:     r.ProjectID,
		ProjectPath:   r.ProjectPath,
		Prompt:        prompt,
		Title:         "fix:" + truncateRunes(iss.Title, 40),
		Role:          model.RoleFix,
		Agent:         agent,
		Model:         modelName,
		CoversAC:      append([]string(nil), iss.CoversAC...),
		Verify:        model.VerifyAuto,
	}, nil
}

// agentFromSource 按源票 ID 回查其 agent/model；源票不存在、ID 空或源票本身没 agent 时返回空。
// 只做「读」：不在这里起会话、不校验 agent 可用性（那由 POST /tasks/:id/start 的 resolveAgent 负责）。
func (s *RequirementStore) agentFromSource(sourceTaskID string) (string, string) {
	id := strings.TrimSpace(sourceTaskID)
	if id == "" || s == nil {
		return "", ""
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return "", ""
	}
	src, ok := ts.Get(id)
	if !ok || src == nil {
		return "", ""
	}
	return strings.TrimSpace(src.Agent), strings.TrimSpace(src.Model)
}

func appendReqEvent(req *model.Requirement, typ model.RequirementEventType, text, payload string, at time.Time) {
	seq := 1
	for _, ev := range req.Events {
		if ev.Seq >= seq {
			seq = ev.Seq + 1
		}
	}
	req.Events = append(req.Events, model.RequirementEvent{
		Seq: seq, Type: typ, Text: text, Payload: payload, At: at,
	})
}

// FindRequirementIDForIssue 按 issue id 反查需求（API 用）。
func (s *RequirementStore) FindRequirementIDForIssue(issueID string) (string, bool) {
	if s == nil || issueID == "" {
		return "", false
	}
	for _, r := range s.List() {
		for _, iss := range r.Issues {
			if iss.ID == issueID {
				return r.ID, true
			}
		}
	}
	return "", false
}

// RecordEvent 从 API 层记一条需求事件（合并 / 回收这类动作用）。
//
// 这些动作不改需求的业务字段，但改了仓库的状态 —— 不记事件的话，
// 事后翻事件流只能看到「票都完成了」，看不到「谁在什么时候把它合进 main」。
func (s *RequirementStore) RecordEvent(requirementID string, typ model.RequirementEventType, text, payload string) (*model.Requirement, error) {
	if s == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	return s.Update(requirementID, func(req *model.Requirement) bool {
		appendReqEvent(req, typ, text, payload, time.Now())
		return true
	})
}
