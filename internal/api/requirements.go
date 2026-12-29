package api

import (
	"net/http"
	"strings"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

type createRequirementReq struct {
	Title       string                 `json:"title"`
	Body        string                 `json:"body"`
	ProjectPath string                 `json:"project_path" binding:"required"`
	ProjectID   string                 `json:"project_id"`
	Acceptance  []model.AcceptanceItem `json:"acceptance"`
	Path        model.ExecutionPath    `json:"path"`
	WorkflowID  string                 `json:"workflow_id"`
	// SolutionPreference / SolutionIdea：建需求入口那个「实现方式你有想法吗」的答案。
	// 空 = auto（不传的旧客户端按默认走）。
	SolutionPreference model.SolutionPreference `json:"solution_preference"`
	SolutionIdea       string                   `json:"solution_idea"`
	// SandboxEnabled 需求级沙箱默认值（M1-6 字段冻结，默认 false）。
	// 物化时快照到票；已物化未启动（planned）的票在开关变更与启动前重算快照。
	SandboxEnabled bool `json:"sandbox_enabled,omitempty"`
}

type patchRequirementReq struct {
	Title             *string                  `json:"title"`
	Body              *string                  `json:"body"`
	Status            *model.RequirementStatus `json:"status"`
	Acceptance        *[]model.AcceptanceItem  `json:"acceptance"`
	WorkflowID        *string                  `json:"workflow_id"`
	Path              *model.ExecutionPath     `json:"path"`
	IntegrationBranch *string                  `json:"integration_branch"`
	SandboxEnabled    *bool                    `json:"sandbox_enabled"`
}

// listRequirements GET /api/requirements
func (s *Server) listRequirements(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusOK, gin.H{"requirements": []any{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"requirements": s.requirements.List()})
}

// createRequirement POST /api/requirements
func (s *Server) createRequirement(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var req createRequirementReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !req.SolutionPreference.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "solution_preference must be one of auto|user_idea|force_compare",
			"code":  "invalid_solution_preference",
		})
		return
	}
	pref := req.SolutionPreference.Normalize()
	idea := ""
	if pref == model.SolutionUserIdea {
		idea = strings.TrimSpace(req.SolutionIdea)
		// 选了「有，我说一下」却什么都没说 —— 这不是一个更省事的状态，
		// 是一个 agent 无法执行的状态：它既不能沿用用户思路，又被告知不要给方案。
		if idea == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "solution_idea required when solution_preference is user_idea",
				"code":  "solution_idea_required",
			})
			return
		}
	}
	r, err := s.requirements.Create(&model.Requirement{
		Title:              strings.TrimSpace(req.Title),
		Body:               req.Body,
		ProjectPath:        strings.TrimSpace(req.ProjectPath),
		ProjectID:          req.ProjectID,
		Acceptance:         req.Acceptance,
		Path:               req.Path,
		WorkflowID:         strings.TrimSpace(req.WorkflowID),
		SolutionPreference: pref,
		SolutionIdea:       idea,
		SandboxEnabled:     req.SandboxEnabled,
	})
	if err != nil {
		if dup, ok := err.(*core.ErrDuplicateRequirement); ok && dup.Existing != nil {
			c.JSON(http.StatusConflict, gin.H{
				"error":           err.Error(),
				"code":            "duplicate_requirement",
				"existing_id":     dup.Existing.ID,
				"existing_title":  dup.Existing.Title,
				"existing_status": dup.Existing.Status,
			})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 仓库体检（P0-4）：建需求的同时把「这个仓库能不能承接一条需求」查清楚。
	// sta 那轮是跑到合并才发现「代码全 untracked」，白干了 7 张票 —— 规划期一句话的事。
	// 体检失败不影响建需求（人可能就是想在空仓库里起步），但结论要落到需求上、进事件流。
	if pf := core.RunRepoPreflight(r.ProjectPath); pf != nil {
		if updated, uerr := s.requirements.Update(r.ID, func(x *model.Requirement) bool {
			x.Preflight = pf
			appendPreflightEvent(x, pf)
			return true
		}); uerr == nil && updated != nil {
			r = updated
		}
	}
	c.JSON(http.StatusCreated, r)
}

// appendPreflightEvent 把体检结论写进需求事件（只在有问题时记，全绿不吵）。
//
// 幂等：结论与上一条事件一致就不再写 —— 「重新体检」按钮点几次就会刷几条
// 一模一样的事件，把真正发生过的事挤出事件流。
func appendPreflightEvent(r *model.Requirement, pf *model.RepoPreflight) {
	if r == nil || pf == nil || len(pf.Problems()) == 0 {
		return
	}
	text := core.RepoPreflightEventText(pf)
	if n := len(r.Events); n > 0 && r.Events[n-1].Text == text {
		return
	}
	r.Events = append(r.Events, model.RequirementEvent{
		Seq:  len(r.Events) + 1,
		Type: model.ReqEventStatus,
		Text: text,
		At:   time.Now(),
	})
}

// getRequirementPreflight GET /api/requirements/:id/preflight
//
// 重跑体检（建需求后仓库状态可能变了：基线提交了、或反过来多了一堆未跟踪产物）。
// 结果写回需求，界面刷新就能看到新的。
func (s *Server) getRequirementPreflight(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	r, ok := s.requirements.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	pf := core.RunRepoPreflight(r.ProjectPath)
	updated, err := s.requirements.Update(r.ID, func(x *model.Requirement) bool {
		x.Preflight = pf
		appendPreflightEvent(x, pf)
		return true
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"preflight": pf, "requirement": updated})
}

// getRequirement GET /api/requirements/:id
func (s *Server) getRequirement(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	r, ok := s.requirements.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.JSON(http.StatusOK, r)
}

// patchRequirement PATCH /api/requirements/:id
func (s *Server) patchRequirement(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var req patchRequirementReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rid := c.Param("id")
	// 改分支走 ChangeIntegrationBranch：短名变了会先迁 docs/changes 与需求 worktree，
	// 失败则字段不动。其它字段仍走下面的 Update；分支字段在这里消化掉，避免双写。
	if req.IntegrationBranch != nil {
		br := strings.TrimSpace(*req.IntegrationBranch)
		if br == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "integration_branch required", "code": "integration_branch_required"})
			return
		}
		if _, ok := s.requirements.Get(rid); !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		branchUpdated, err := s.requirements.ChangeIntegrationBranch(rid, br)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": err.Error(),
				"code":  "integration_branch_change_failed",
			})
			return
		}
		req.IntegrationBranch = nil
		if req.Title == nil && req.Body == nil && req.Status == nil &&
			req.Acceptance == nil && req.Path == nil && req.WorkflowID == nil &&
			req.SandboxEnabled == nil {
			c.JSON(http.StatusOK, branchUpdated)
			return
		}
	}
	if req.WorkflowID != nil {
		allow, _, reason := s.requirements.CanChangeWorkflow(rid)
		if !allow {
			c.JSON(http.StatusConflict, gin.H{"error": reason, "code": "workflow_locked"})
			return
		}
		wid := strings.TrimSpace(*req.WorkflowID)
		if wid == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "workflow_id required"})
			return
		}
		if s.workflows != nil {
			p, err := s.workflows.Get(wid)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			wid = p.ID
			ver := p.EffectiveVersion()
			req.WorkflowID = &wid
			// stash version via closure
			updated, err := s.requirements.Update(rid, func(r *model.Requirement) bool {
				r.WorkflowID = wid
				r.WorkflowVersion = ver
				if req.Path != nil {
					r.Path = *req.Path
				} else {
					// 只改包没带 path：path 必须跟着包走，否则详情页改一次包
					// 就会造出「path=s1 但包是 s2-dag」的记录。
					r.Path = core.PathForPack(wid)
				}
				if req.Title != nil {
					r.Title = strings.TrimSpace(*req.Title)
				}
				if req.Body != nil {
					r.Body = *req.Body
				}
				if req.Status != nil {
					r.Status = *req.Status
				}
				if req.Acceptance != nil {
					r.Acceptance = *req.Acceptance
				}
				return true
			})
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusOK, updated)
			return
		}
	}
	updated, err := s.requirements.Update(rid, func(r *model.Requirement) bool {
		changed := false
		if req.Title != nil {
			r.Title = strings.TrimSpace(*req.Title)
			changed = true
		}
		if req.Body != nil {
			r.Body = *req.Body
			changed = true
		}
		if req.Status != nil {
			r.Status = *req.Status
			changed = true
		}
		if req.Acceptance != nil {
			r.Acceptance = *req.Acceptance
			changed = true
		}
		if req.Path != nil {
			r.Path = *req.Path
			changed = true
		}
		if req.SandboxEnabled != nil {
			r.SandboxEnabled = *req.SandboxEnabled
			changed = true
		}
		return changed
	})
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 需求级沙箱默认值变了：同步未启动（planned）票的 SandboxMode/SandboxLayout 快照，
	// 已离开 planned 的票不动（运行中的 Attempt 快照不可漂移，换模式走 Attempt+1）。
	if req.SandboxEnabled != nil {
		if res := s.syncPlannedSandboxSnapshots(rid); res != nil {
			if withEvent := s.recordPlannedSandboxSkipEvent(rid, res); withEvent != nil {
				updated = withEvent
			}
		}
	}
	c.JSON(http.StatusOK, updated)
}

// getReviewCapacity GET /api/requirements/capacity
func (s *Server) getReviewCapacity(c *gin.Context) {
	n := 0
	if s.store != nil {
		n = core.CountHighStakesApprovals(s.store)
	}
	c.JSON(http.StatusOK, gin.H{
		"high_stakes_pending": n,
		"blocked":             n >= 2,
	})
}

// deleteRequirement DELETE /api/requirements/:id
func (s *Server) deleteRequirement(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	if err := s.requirements.Delete(c.Param("id")); err != nil {
		if strings.Contains(err.Error(), "not found") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.Status(http.StatusNoContent)
}
