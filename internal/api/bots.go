package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

// listBots 处理 GET /api/bots —— **读接口，挂 ExternalAuth**（不是 BindOpGate）。
//
// 理由：机器人列表是手机 / PWA 上的常规视图（设置页「连接与账号」）。
// 若与写接口同挂 BindOpGate（仅内网），外网一律 403，手机端永远看不到列表。
// 只返回元数据（model.Bot 不含 secret），故读放开是安全的。
//
// AC-1.1：s.bots.List() 返回 []model.Bot，内嵌的 ExecConfig 是值类型，
// 序列化后每台 Bot 都带 exec_config 五键（空值亦显式给出），无需在此额外拼字段。
func (s *Server) listBots(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusOK, gin.H{"bots": []model.Bot{}, "admin_bot_id": ""})
		return
	}
	adminID := ""
	if b, ok := s.bots.AdminBot(); ok {
		adminID = b.ID
	}
	c.JSON(http.StatusOK, gin.H{
		"bots":         s.bots.List(),
		"admin_bot_id": adminID,
	})
}

// createBot 处理 POST /api/bots —— 写接口，挂 BindOpGate（仅内网）。
//
// 注意这是**非设备流**的创建路径（手动配置 / 企业微信等）。
// 飞书「一键创建」由 /api/larkreg 的设备流在 poll 成功后落记录（带凭据），
// 两者最终都走 BotStore.Create —— 只有一份创建逻辑。
func (s *Server) createBot(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	var body struct {
		Channel   string `json:"channel"`
		Name      string `json:"name"`
		SysPrompt string `json:"sys_prompt"`
		AppID     string `json:"app_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	ch := model.Channel(body.Channel)
	switch ch {
	case model.ChannelLark, model.ChannelWeCom, model.ChannelWeChat:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "channel must be lark, wecom or wechat"})
		return
	}
	bot, err := s.bots.Create(model.Bot{
		Channel:   ch,
		Name:      body.Name,
		SysPrompt: body.SysPrompt,
		AppID:     body.AppID,
	})
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	s.notifyBotChanged()
	c.JSON(http.StatusOK, gin.H{"bot": bot})
}

// updateBot 处理 PATCH /api/bots/:id —— 写接口，挂 BindOpGate（仅内网）。
// 补丁语义：未传字段保持不变（姓名 / 提示词 / 角色各自独立可改）。
//
// exec_config 是「整体替换」：未传（nil）= 不改执行配置；传了 = 用整个对象替换，
// 并对 project_path 做校验（AC-1.2：非法路径 400 且不落盘，Bot 配置保持原值）。
func (s *Server) updateBot(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	id := c.Param("id")
	var body struct {
		Name       *string              `json:"name"`
		SysPrompt  *string              `json:"sys_prompt"`
		Role       *string              `json:"role"`
		ExecConfig *model.BotExecConfig `json:"exec_config"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	patch := core.BotPatch{Name: body.Name, SysPrompt: body.SysPrompt}
	if body.Role != nil {
		r := model.BotRole(*body.Role)
		patch.Role = &r
	}
	if body.ExecConfig != nil {
		cfg := *body.ExecConfig
		// allowedRoot 传空：当前无配置化的工作区根，validateExecConfig 以
		// project_path 自身所在目录为默认允许根，防符号链接把 agent 带到磁盘别处。
		// 日后接入「允许根目录」配置，只需在此传入实际根即可，校验逻辑不用改。
		if err := validateExecConfig(&cfg, ""); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		patch.ExecConfig = &cfg
	}
	bot, err := s.bots.Update(id, patch)
	if err != nil {
		status := http.StatusBadRequest
		if _, ok := s.bots.Get(id); !ok {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"bot": bot})
}

// deleteBot 处理 DELETE /api/bots/:id —— 写接口，挂 BindOpGate（仅内网）。
// 解绑：移除索引并尽力删除该机器人的凭据文件，随后触发实例重建 ——
// 否则被删的机器人**仍在收发消息**（它只是从列表里消失了，这最容易被误认为"已下线"）。
func (s *Server) deleteBot(c *gin.Context) {
	if s.bots == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "bot store not configured"})
		return
	}
	id := c.Param("id")
	if err := s.bots.Delete(id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	s.notifyBotChanged()
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// notifyBotChanged 通知渠道侧重建实例。nil-safe。
func (s *Server) notifyBotChanged() {
	if s.botChanged != nil {
		s.botChanged()
	}
}

// validateExecConfig 校验并规范化 PATCH 上来的执行配置（AC-1.2）。
//
// project_path 为空 = 未配置（合法，用于清空配置），不做路径校验；
// 非空时必须是「绝对路径、存在、是目录、不越出允许根目录」：
//   - 相对路径一律拒绝，避免回落到服务进程 cwd（intent U-4「不回落进程 cwd」）；
//   - 含 `..` 段一律拒绝（遍历越界）；
//   - 不存在 / 是文件 → 拒绝；
//   - 符号链接解析后越出允许根目录 → 拒绝。allowedRoot 非空时以其为根；
//     为空时以 project_path 自身所在目录为默认允许根（防符号链接把 agent 带到磁盘别处）。
//
// 调用方在返回 error 时不得落盘 —— Bot 配置保持原值（AC-1.2 assert）。
// 同时对 AllowedUsers 去空白 / 去空项 / 去重（requirement UC-1「重复项去除」）。
func validateExecConfig(cfg *model.BotExecConfig, allowedRoot string) error {
	cfg.AllowedUsers = dedupUsers(cfg.AllowedUsers)

	p := cfg.ProjectPath
	if strings.TrimSpace(p) == "" {
		return nil // 未配置：可保存、可清空
	}
	if !filepath.IsAbs(p) {
		return fmt.Errorf("exec_config.project_path 必须是绝对路径")
	}
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return fmt.Errorf("exec_config.project_path 含 .. 越界：%q", p)
		}
	}
	clean := filepath.Clean(p)
	info, err := os.Stat(clean)
	if err != nil {
		return fmt.Errorf("exec_config.project_path 不存在或不可访问：%w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("exec_config.project_path 不是目录：%q", clean)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return fmt.Errorf("exec_config.project_path 符号链接无法解析：%w", err)
	}
	if allowedRoot == "" {
		allowedRoot = filepath.Dir(clean)
	}
	rootResolved, err := filepath.EvalSymlinks(allowedRoot)
	if err != nil {
		return fmt.Errorf("允许根目录无法解析：%w", err)
	}
	rel, err := filepath.Rel(rootResolved, resolved)
	if err != nil {
		return fmt.Errorf("exec_config.project_path 越界判定失败：%w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("exec_config.project_path 越出允许根目录：%q", clean)
	}
	return nil
}

// dedupUsers 去空白、去空项、去重（保序）。返回非 nil 切片，便于 JSON 稳定下发。
func dedupUsers(users []string) []string {
	out := make([]string, 0, len(users))
	seen := make(map[string]struct{}, len(users))
	for _, u := range users {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}
