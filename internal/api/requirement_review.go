package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// getRequirementReview GET /api/requirements/:id/review
//
// M1 需求复盘卡：与 CLI `pieqi review-metrics` 共用 core.DeriveRequirementReview。
// rework_commits 需要 git（失败记 note，不报错）；ui_escapes 从约定 parity 报告读取，
// 没有则标 n/a。
func (s *Server) getRequirementReview(c *gin.Context) {
	r, ok := s.loadRequirement(c)
	if !ok {
		return
	}
	var tasks []*model.Task
	if s.store != nil {
		tasks = s.store.ListByRequirement(r.ID)
	}
	out := core.DeriveRequirementReview(r, tasks)
	if out == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "derive review failed"})
		return
	}
	shas, note := core.ReworkCommits(c.Request.Context(), r.ProjectPath, "main", r.IntegrationBranch)
	out.Rework.Count = len(shas)
	out.Rework.Commits = shas
	out.Rework.Note = note
	na := []string{}
	if note != "" && strings.Contains(note, "not found") {
		na = append(na, "rework_commits")
	}
	if matches, _ := filepath.Glob(filepath.Join(r.ProjectPath, "docs", "notes", "employee-p1-ui-parity-*.md")); len(matches) > 0 {
		if raw, err := os.ReadFile(matches[len(matches)-1]); err == nil {
			out.UIEscapes = model.ReviewUIEscapes{Count: core.CountParityEscapes(string(raw)), Source: matches[len(matches)-1]}
		} else {
			out.UIEscapes = model.ReviewUIEscapes{NA: true}
			na = append(na, "ui_escapes")
		}
	} else {
		out.UIEscapes = model.ReviewUIEscapes{NA: true}
		na = append(na, "ui_escapes")
	}
	out.NA = na
	if len(out.NA) == 0 {
		out.NA = nil
	}
	c.JSON(http.StatusOK, out)
}
