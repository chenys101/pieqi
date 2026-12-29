package api

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

func (s *Server) getRequirementPlan(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	draft, pin, revs, blockers, err := s.requirements.GetPlanView(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"draft": draft, "execution_pin": pin, "revisions": revs, "publish_blocked": blockers,
	})
}

func (s *Server) putRequirementPlanDraft(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	var body model.PlanDraft
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	out, err := s.requirements.SavePlanDraft(c.Param("id"), &body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	_, _, _, pubBlocked, _ := s.requirements.GetPlanView(c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"draft": out, "publish_blocked": pubBlocked})
}

func (s *Server) publishRequirementPlan(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	var body struct {
		Actor       string `json:"actor"`
		Materialize bool   `json:"materialize"`
		Force       bool   `json:"force"`
	}
	_ = c.ShouldBindJSON(&body)
	if q := strings.TrimSpace(c.Query("materialize")); q == "1" || strings.EqualFold(q, "true") {
		body.Materialize = true
	}
	if q := strings.TrimSpace(c.Query("force")); q == "1" || strings.EqualFold(q, "true") {
		body.Force = true
	}
	rid := c.Param("id")
	if body.Materialize {
		rev, mat, err := s.requirements.PublishAndMaterialize(rid, body.Actor, body.Force)
		if err != nil {
			status := http.StatusBadRequest
			if strings.Contains(err.Error(), "force") {
				status = http.StatusConflict
			}
			_, _, _, blockers, _ := s.requirements.GetPlanView(rid)
			c.JSON(status, gin.H{"error": err.Error(), "publish_blocked": blockers})
			return
		}
		// 「确认并开始」的一半是「开始」：物化出来的票都是 planned，没有这一句就停在
		// 首页看不见（planned 默认不列）、也不会跑 —— 按钮点了像没反应。
		s.fillPlannedAgent(rid)
		if s.runner != nil {
			s.runner.StartReadyInRequirement(rid)
		}
		c.JSON(http.StatusOK, gin.H{"revision": rev, "materialize": mat})
		return
	}
	rev, err := s.requirements.PublishPlan(rid, body.Actor)
	if err != nil {
		_, _, _, blockers, _ := s.requirements.GetPlanView(rid)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "publish_blocked": blockers})
		return
	}
	c.JSON(http.StatusOK, gin.H{"revision": rev})
}

func (s *Server) listRequirementPlanRevisions(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	r, ok := s.requirements.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "requirement not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"revisions": r.PlanRevisions, "execution_pin": r.ExecutionPin})
}

func (s *Server) pinRequirementPlan(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	var body struct {
		RevisionID string `json:"revision_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pin, err := s.requirements.PinPlanRevision(c.Param("id"), body.RevisionID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"execution_pin": pin})
}

func (s *Server) materializeRequirementPlan(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	var body struct {
		Force bool `json:"force"`
	}
	_ = c.ShouldBindJSON(&body)
	if q := strings.TrimSpace(c.Query("force")); q == "1" || strings.EqualFold(q, "true") {
		body.Force = true
	}
	out, err := s.requirements.MaterializePinnedPlan(c.Param("id"), body.Force)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "force") {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	// 同 publish?materialize=1：物化完要有票真的开跑，否则 planned 停在库里没人动。
	s.fillPlannedAgent(c.Param("id"))
	if s.runner != nil {
		s.runner.StartReadyInRequirement(c.Param("id"))
	}
	c.JSON(http.StatusOK, out)
}

// planStartStep 「确认并开始」的逐步执行结果。
//
// 为什么要有它：这个动作横跨 publish → materialize → 补 agent → 启动 四件事，
// 任何一环静默失败，界面看上去都是「点了没反应」（2026-11-29 两次踩：
// 主会话被当票导致 409；物化后不启动导致 planned 永远停在库里）。
// 一次调用、逐步回报，人才能知道卡在哪一步，而不是从日志里猜。
type planStartStep struct {
	Key    string `json:"key"`    // publish / materialize / assign_agent / start
	Label  string `json:"label"`  // 人读名
	OK     bool   `json:"ok"`     // false = 卡在这一步
	Skipped bool  `json:"skipped,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// startRequirementPlan POST /api/requirements/:id/plan/start
//
// 「确认并开始」的**唯一**入口：发布（节点没变则沿用已发布版本）→ 物化 → 补默认 agent → 启动就绪票。
// 已在跑的票存在时直接返回它们（幂等），不会重复建票、也不会把已完成的票判成「旧票废弃」。
func (s *Server) startRequirementPlan(c *gin.Context) {
	if s.requirements == nil || s.runner == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	rid := c.Param("id")
	var body struct {
		Actor string `json:"actor"`
		Force bool   `json:"force"`
	}
	_ = c.ShouldBindJSON(&body)
	if q := strings.TrimSpace(c.Query("force")); q == "1" || strings.EqualFold(q, "true") {
		body.Force = true
	}
	r, ok := s.requirements.Get(rid)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "requirement not found"})
		return
	}
	if r.Status == model.RequirementDone || r.Status == model.RequirementCancelled {
		c.JSON(http.StatusConflict, gin.H{"error": "requirement is " + string(r.Status)})
		return
	}
	steps := make([]planStartStep, 0, 4)
	bail := func(status int, msg string) {
		_, _, _, blockers, _ := s.requirements.GetPlanView(rid)
		c.JSON(status, gin.H{"error": msg, "steps": steps, "publish_blocked": blockers})
	}

	// 幂等前置：这个需求已经有活票（非 cancelled），说明上一次已经真的开始了。
	// 再走一遍 publish 只会多出一个 revision，再物化一次还得 force 把旧票废弃 —— 都不是用户想要的。
	if live := s.liveTickets(rid); len(live) > 0 {
		// 已有活票里可能还夹着 planned 票：需求沙箱开关若在此前改过，先按当前值同步
		// 未启动票的快照再返回（否则 planned 票仍带旧 off 快照）。
		if res := s.syncPlannedSandboxSnapshots(rid); res != nil {
			_ = s.recordPlannedSandboxSkipEvent(rid, res)
		}
		steps = append(steps, planStartStep{
			Key: "materialize", Label: "生成任务", OK: true, Skipped: true,
			Detail: fmt.Sprintf("已有 %d 张票在执行（未重复生成）", len(live)),
		})
		c.JSON(http.StatusOK, gin.H{"already_started": true, "steps": steps, "tasks": live})
		return
	}

	// 1. 发布：节点与已发布版本完全一致时沿用，避免每次点都 +1 个 revision。
	rev, skipPublish := s.publishedRevisionFor(r)
	if skipPublish {
		steps = append(steps, planStartStep{Key: "publish", Label: "发布方案", OK: true, Skipped: true,
			Detail: fmt.Sprintf("节点未变化，沿用 rev=%d", rev.Revision)})
	} else {
		published, err := s.requirements.PublishPlan(rid, body.Actor)
		if err != nil {
			steps = append(steps, planStartStep{Key: "publish", Label: "发布方案", OK: false, Detail: err.Error()})
			bail(http.StatusBadRequest, err.Error())
			return
		}
		rev = published
		steps = append(steps, planStartStep{Key: "publish", Label: "发布方案", OK: true,
			Detail: fmt.Sprintf("rev=%d，immutable", rev.Revision)})
	}

	// 2. 物化：节点 → planned 票。
	out, err := s.requirements.MaterializePinnedPlan(rid, body.Force)
	if err != nil {
		steps = append(steps, planStartStep{Key: "materialize", Label: "生成任务", OK: false, Detail: err.Error()})
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "force") {
			status = http.StatusConflict
		}
		bail(status, err.Error())
		return
	}
	steps = append(steps, planStartStep{Key: "materialize", Label: "生成任务", OK: true,
		Detail: fmt.Sprintf("%d 个节点 / %d 张票", len(rev.Nodes), len(out.Tasks))})

	// 3. 补默认 agent：tasks.md 没有 agent 列，不补的话下一步会按「缺 agent」整批跳过。
	filled := s.fillPlannedAgent(rid)
	steps = append(steps, planStartStep{Key: "assign_agent", Label: "指派执行者", OK: true,
		Detail: fmt.Sprintf("%d 张票补上默认 agent", filled)})

	// 3.5 沙箱默认值同步：补完 agent 后再按需求当前 sandbox_enabled 重算 planned 票的
	// 沙箱快照（补 agent 之前 agent 为空的票会被跳过能力校验）。物化本身已按当前值
	// 固化，这里主要兜住「开关早于物化变更」的旧票；无变化时是 no-op。
	if res := s.syncPlannedSandboxSnapshots(rid); res != nil {
		_ = s.recordPlannedSandboxSkipEvent(rid, res)
	}

	// 4. 启动就绪票：不启动的话 planned 不进首页列表，界面上还是什么都没发生。
	s.runner.StartReadyInRequirement(rid)
	started := s.countStatus(rid, model.TaskRunning, model.TaskPending)
	step := planStartStep{Key: "start", Label: "开始执行", OK: true,
		Detail: fmt.Sprintf("%d 张已启动，其余按依赖等待", started)}
	if started == 0 {
		step.OK = false
		step.Detail = "没有票被启动（检查 agent 是否可用：设置 → Agent）"
	}
	steps = append(steps, step)
	c.JSON(http.StatusOK, gin.H{"revision": rev, "materialize": out, "steps": steps,
		"started": started})
}

// publishedRevisionFor 当前 draft 是否与已发布版本一致（一致就不用再发一版）。
func (s *Server) publishedRevisionFor(r *model.Requirement) (*model.PlanRevision, bool) {
	if r == nil || r.ExecutionPin == nil || r.PlanDraft == nil {
		return nil, false
	}
	var pinned *model.PlanRevision
	for i := range r.PlanRevisions {
		if r.PlanRevisions[i].ID == r.ExecutionPin.PlanRevisionID {
			pinned = &r.PlanRevisions[i]
			break
		}
	}
	if pinned == nil {
		return nil, false
	}
	if !reflect.DeepEqual(pinned.Nodes, r.PlanDraft.Nodes) {
		return nil, false
	}
	return pinned, true
}

// liveTickets 需求下已生成的票（排除 cancelled 与规划/拆分/AC 这类编排会话）。
func (s *Server) liveTickets(requirementID string) []*model.Task {
	if s.store == nil {
		return nil
	}
	var out []*model.Task
	for _, t := range s.store.List() {
		if t == nil || t.RequirementID != requirementID || t.Status == model.TaskCancelled {
			continue
		}
		if core.IsMetaRequirementTask(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func (s *Server) countStatus(requirementID string, statuses ...model.TaskStatus) int {
	if s.store == nil {
		return 0
	}
	want := make(map[model.TaskStatus]bool, len(statuses))
	for _, st := range statuses {
		want[st] = true
	}
	n := 0
	for _, t := range s.store.List() {
		if t == nil || t.RequirementID != requirementID || !want[t.Status] {
			continue
		}
		if core.IsMetaRequirementTask(t) {
			continue
		}
		n++
	}
	return n
}

func (s *Server) addRequirementPlanChange(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not configured"})
		return
	}
	var body struct {
		Reason string `json:"reason"`
		Actor  string `json:"actor"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ch, err := s.requirements.AddPlanChange(c.Param("id"), body.Reason, body.Actor)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"change": ch})
}

// fillPlannedAgent 给刚物化出来的票补上默认 agent（启用列表首位），返回补了几张。
//
// tasks.md 没有 agent 列，按文档导入再物化的节点 Agent 必然为空；而
// StartReadyInRequirement 明确跳过空 agent 的 planned（它的前提是「人在界面上先派」）。
// 两条加起来就是：「确认并开始」点了以后 7 张票全停在 planned —— planned 又不进首页
// 列表（ADR-0021），界面上看上去就是什么都没发生。人仍可在任务行上改。
func (s *Server) fillPlannedAgent(requirementID string) int {
	if s.store == nil || strings.TrimSpace(requirementID) == "" {
		return 0
	}
	fallback, err := s.resolveAgent("")
	if err != nil || strings.TrimSpace(fallback) == "" {
		return 0
	}
	filled := 0
	for _, t := range s.store.List() {
		if t == nil || t.RequirementID != requirementID || t.Status != model.TaskPlanned {
			continue
		}
		if strings.TrimSpace(t.Agent) != "" {
			continue
		}
		got, uerr := s.store.Update(t.ID, func(x *model.Task) bool {
			if strings.TrimSpace(x.Agent) != "" {
				return false
			}
			x.Agent = fallback
			return true
		})
		if uerr == nil && got != nil && got.Agent == fallback {
			filled++
		}
	}
	return filled
}
