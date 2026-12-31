package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type recordReworkReq struct {
	Reason  string   `json:"reason"`
	Commits []string `json:"commits"`
	Actor   string   `json:"actor"`
}

// recordRequirementRework POST /api/requirements/:id/rework
//
// 人工返工登记（M2）：写 requirement 事件 type=rework（append-only，向后兼容）。
// 返工提交仍走 git；本接口只负责把「为什么人工返工、涉及哪些提交」落进需求事件流。
func (s *Server) recordRequirementRework(c *gin.Context) {
	if s.requirements == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "requirements not wired"})
		return
	}
	var req recordReworkReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "reason required"})
		return
	}
	updated, err := s.requirements.RecordRework(c.Param("id"), req.Reason, req.Commits, req.Actor)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, updated)
}
