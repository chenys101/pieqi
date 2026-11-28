package api

import (
	"net/http"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// postRequirementSession POST /api/requirements/:id/session
//
// 打开（必要时创建）这条需求的**规划会话** —— 用户说的「主会话」。
// 与 /suggest、/acceptance/draft 的区别：那两个是一次性编排会话，这个是一条可持续聊的
// 主会话，四章（Intent → Requirement → Design → Split，SSDD）都在这条会话里推进。
func (s *Server) postRequirementSession(c *gin.Context) {
	if s.requirements == nil || s.runner == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var body struct {
		Agent string `json:"agent"`
		Model string `json:"model"`
	}
	_ = c.ShouldBindJSON(&body)
	agentName, err := s.resolveAgent(strings.TrimSpace(body.Agent))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	task, err := s.requirements.StartPlanSession(c.Param("id"), agentName, strings.TrimSpace(body.Model))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	if task.Status == model.TaskPending {
		s.runner.Start(c.Request.Context(), task)
	}
	c.JSON(http.StatusOK, gin.H{"task": task})
}

// getRequirementDocs GET /api/requirements/:id/docs
//
// 四份规划文档的落盘状态。不存在不报错：前端要区分「未生成」与「生成失败」。
func (s *Server) getRequirementDocs(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	docs, err := s.requirements.ReadPlanDocs(c.Param("id"))
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	dir, _ := s.requirements.PlanDocsDirFor(c.Param("id"))
	generated := 0
	for _, d := range docs {
		if d.Exists {
			generated++
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"dir":       dir,
		"docs":      docs,
		"generated": generated,
		"total":     len(core.PlanDocNames),
	})
}

// getRequirementDoc GET /api/requirements/:id/docs/:name
//
// 读一份文档全文。返回 text/markdown：前端直接渲染，不需要额外包一层 JSON。
func (s *Server) getRequirementDoc(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	name := c.Param("name")
	if !core.IsPlanDocName(name) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown doc: " + name})
		return
	}
	body, err := s.requirements.ReadPlanDoc(c.Param("id"), name)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		if strings.Contains(err.Error(), "not generated yet") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(body))
}
