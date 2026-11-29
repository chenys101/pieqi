package api

import (
	"net/http"
	"strings"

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

// fillPlannedAgent 给刚物化出来的票补上默认 agent（启用列表首位）。
//
// tasks.md 没有 agent 列，按文档导入再物化的节点 Agent 必然为空；而
// StartReadyInRequirement 明确跳过空 agent 的 planned（它的前提是「人在界面上先派」）。
// 两条加起来就是：「确认并开始」点了以后 7 张票全停在 planned —— planned 又不进首页
// 列表（ADR-0021），界面上看上去就是什么都没发生。人仍可在任务行上改。
func (s *Server) fillPlannedAgent(requirementID string) {
	if s.store == nil || strings.TrimSpace(requirementID) == "" {
		return
	}
	fallback, err := s.resolveAgent("")
	if err != nil || strings.TrimSpace(fallback) == "" {
		return
	}
	for _, t := range s.store.List() {
		if t == nil || t.RequirementID != requirementID || t.Status != model.TaskPlanned {
			continue
		}
		if strings.TrimSpace(t.Agent) != "" {
			continue
		}
		_, _ = s.store.Update(t.ID, func(x *model.Task) bool {
			if strings.TrimSpace(x.Agent) != "" {
				return false
			}
			x.Agent = fallback
			return true
		})
	}
}
