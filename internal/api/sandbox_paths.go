package api

import (
	"net/http"
	"os"

	"pieqi/internal/config"
	"pieqi/internal/sandbox"

	"github.com/gin-gonic/gin"
)

// sandboxPathsResponse GET /api/sandbox/paths 的只读响应。
type sandboxPathsResponse struct {
	SnapshotPath string              `json:"snapshot_path"`
	Exists       bool                `json:"exists"`
	Version      int                 `json:"version,omitempty"`
	GeneratedAt  string              `json:"generated_at,omitempty"`
	Platform     string              `json:"platform,omitempty"`
	Entries      []sandbox.PathEntry `json:"entries"`
}

// getSandboxPaths GET /api/sandbox/paths：只读快照（M2-1）。
//
// 绝不重新 discover、不写盘、不依赖 srt-win；快照缺失返回 exists=false + 空列表。
func (s *Server) getSandboxPaths(c *gin.Context) {
	snapPath := sandbox.SnapshotPath(config.DefaultDataRoot())
	resp := sandboxPathsResponse{
		SnapshotPath: snapPath,
		Entries:      []sandbox.PathEntry{},
	}
	snap, err := sandbox.LoadSnapshot(snapPath)
	if err != nil {
		if os.IsNotExist(err) {
			c.JSON(http.StatusOK, resp)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	resp.Exists = true
	resp.Version = snap.Version
	resp.GeneratedAt = snap.GeneratedAt
	resp.Platform = snap.Platform
	if snap.Entries != nil {
		resp.Entries = snap.Entries
	}
	c.JSON(http.StatusOK, resp)
}
