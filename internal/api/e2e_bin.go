package api

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// postTaskE2EBin 处理 POST /api/tasks/:id/e2e-bin：把沙箱票自己的构建产物
// 提升到 ambient 可执行目录（宿主侧代拷，2026-12-30）。
//
// 为什么需要宿主代拷：srt-win 拒执行**会话写根内**的可执行镜像（防篡改），
// 而 ambient 目录沙箱自己写不了（越界；~/.pieqi/bin 更是其他 Attempt 的根，
// cross_attempt_root 硬边界）。test 票要验自己的构建，唯一正路是：
// 票在写根内构建（build/pieqi.new.exe）→ 本接口由宿主拷到
// <e2e浏览器目录父级>/e2e-bin/<taskID>/pieqi.exe（ambient、沙箱只读+执行）
// → run-sandbox.mjs 用该路径起隔离实例。
//
// 安全边界：源固定为本票 worktree 的 build/pieqi.new.exe（不接受任意路径）；
// 目标根由设置页 e2e_browser_path 派生（零硬编码盘符）；沙箱对该目录无写 ACE
// 且 WRITE_RESTRICTED 令牌只允许写租约根——提升后不可被沙箱篡改。
func (s *Server) postTaskE2EBin(c *gin.Context) {
	id := c.Param("id")
	t, ok := s.store.Get(id)
	if !ok || t == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	if !t.IsSandbox() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "e2e-bin 提升仅限沙箱任务"})
		return
	}
	work := strings.TrimSpace(t.WorktreePath)
	if work == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "任务无 worktree"})
		return
	}
	src := filepath.Join(work, "build", "pieqi.new.exe")
	st, err := os.Stat(src)
	if err != nil || st.IsDir() {
		c.JSON(http.StatusConflict, gin.H{"error": "未找到 build/pieqi.new.exe：请先构建（go build -o build/pieqi.new.exe ./cmd/pieqi）"})
		return
	}
	var browserPath string
	if s.settings != nil {
		browserPath = strings.TrimSpace(s.settings.Get().E2EBrowserPath)
	}
	if browserPath == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "沙箱浏览器 e2e 未配置（设置页 e2e_browser_path）"})
		return
	}
	destDir := filepath.Join(filepath.Dir(browserPath), "e2e-bin", t.ID)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("mkdir: %v", err)})
		return
	}
	dest := filepath.Join(destDir, "pieqi.exe")
	if err := copyE2EBinAtomic(src, dest); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("copy: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"path": dest, "size": st.Size()})
}

// copyE2EBinAtomic 临时文件 + rename 覆盖（目标被运行中实例占用时 rename 失败，
// 如实报错——调用方应先停掉旧隔离实例）。
func copyE2EBinAtomic(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dest + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
