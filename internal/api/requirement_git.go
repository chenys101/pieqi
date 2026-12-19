package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// 交付段的 git 能力（P1）。
//
// 这一段的边界：只读状态 + 一个受约束的合并动作；不做 checkout、不做 push。
// 替用户切分支/推远端，失败时人根本不知道自己被带到了哪 —— 宁可给一句「请先切到 main」。

func (s *Server) loadRequirement(c *gin.Context) (*model.Requirement, bool) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return nil, false
	}
	r, ok := s.requirements.Get(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return nil, false
	}
	return r, true
}

func (s *Server) requirementTasks(requirementID string) []*model.Task {
	if s.store == nil {
		return nil
	}
	return s.store.ListByRequirementSummary(requirementID)
}

// getRequirementGit GET /api/requirements/:id/git
func (s *Server) getRequirementGit(c *gin.Context) {
	r, ok := s.loadRequirement(c)
	if !ok {
		return
	}
	st := core.InspectRequirementGit(c.Request.Context(), r.ProjectPath, r.IntegrationBranch)
	c.JSON(http.StatusOK, st)
}

type mergeRequirementReq struct {
	// Cleanup 合并成功后顺带回收已合入任务的 worktree / 分支（默认关）。
	Cleanup bool `json:"cleanup"`
}

// mergeRequirementGit POST /api/requirements/:id/git/merge
//
// 409 不是「接口坏了」，是仓库现在不能合：原因写在 message 里，界面原样展示。
func (s *Server) mergeRequirementGit(c *gin.Context) {
	r, ok := s.loadRequirement(c)
	if !ok {
		return
	}
	var req mergeRequirementReq
	_ = c.ShouldBindJSON(&req)
	// M0-9：只使用已持久化的 Requirement.IntegrationBranch（不接受请求体/原始用户分支名），
	// 由 core 校验 feature/ 或 req/ 白名单后合入基线。
	res, err := core.MergeIntegrationBranch(c.Request.Context(), r.ProjectPath, r.IntegrationBranch)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	status := core.InspectRequirementGit(c.Request.Context(), r.ProjectPath, r.IntegrationBranch)
	if !res.Merged {
		c.JSON(http.StatusConflict, gin.H{"result": res, "git": status})
		return
	}
	if res.AlreadyMerged {
		c.JSON(http.StatusOK, gin.H{"result": res, "git": status})
		return
	}
	payload := map[string]any{"commit": res.Commit, "base": res.Base}
	if updated, rerr := s.requirements.RecordEvent(r.ID, model.ReqEventStatus,
		"merged "+res.Branch+" into "+res.Base, jsonPayload(payload)); rerr == nil && updated != nil {
		r = updated
	}
	out := gin.H{"result": res, "git": status, "requirement": r}
	if req.Cleanup {
		out["cleanup"] = core.ReapRequirementWorktrees(c.Request.Context(), r.ProjectPath,
			s.requirementTasks(r.ID), r.IntegrationBranch, false)
	}
	c.JSON(http.StatusOK, out)
}

type cleanupRequirementReq struct {
	// DryRun 缺省即 true：默认出的是一张清单，真要删得显式传 false。
	DryRun *bool `json:"dry_run"`
}

// cleanupRequirementWorktrees POST /api/requirements/:id/cleanup
func (s *Server) cleanupRequirementWorktrees(c *gin.Context) {
	r, ok := s.loadRequirement(c)
	if !ok {
		return
	}
	var req cleanupRequirementReq
	_ = c.ShouldBindJSON(&req)
	dry := true
	if req.DryRun != nil {
		dry = *req.DryRun
	}
	res := core.ReapRequirementWorktrees(c.Request.Context(), r.ProjectPath,
		s.requirementTasks(r.ID), r.IntegrationBranch, dry)
	if !dry && res.Removed > 0 {
		if updated, err := s.requirements.RecordEvent(r.ID, model.ReqEventStatus,
			"cleaned worktrees", jsonPayload(map[string]any{
				"removed": res.Removed, "skipped": res.Skipped, "freed_bytes": res.FreedBytes,
			})); err == nil && updated != nil {
			r = updated
		}
	}
	c.JSON(http.StatusOK, gin.H{"result": res, "requirement": r})
}

type batchVerifyReq struct {
	Items []core.HumanVerifyItem `json:"items"`
}

// batchHumanVerifyAC POST /api/requirements/:id/acceptance/verify
//
// 一次写多条人验结论。逐条端点保留（单条验还是它更顺手），这条是给「这一批都对」
// 准备的 —— 30 条 AC 点 30 次不只是累，每次一条事件还会把真事件挤出事件流。
func (s *Server) batchHumanVerifyAC(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var req batchVerifyReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	r, err := s.requirements.HumanVerifyBatch(c.Param("id"), req.Items)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"requirement": r, "verified": len(req.Items)})
}

// getRequirementMetrics GET /api/requirements/:id/metrics
func (s *Server) getRequirementMetrics(c *gin.Context) {
	r, ok := s.loadRequirement(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, core.DeriveRequirementMetrics(r, s.requirementTasks(r.ID)))
}

// jsonPayload 事件 payload 统一走 JSON 对象，前端能直接解析。
func jsonPayload(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
