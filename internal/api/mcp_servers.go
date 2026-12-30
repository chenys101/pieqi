package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"

	"github.com/gin-gonic/gin"
)

type mcpTestFunc func(context.Context, model.MCPServer) core.MCPTestResult

// mcpServerInput 是 POST/PUT/PATCH /api/mcp-servers 的请求体。
// 指针字段区分「没传」与「显式清空」；create 时 enabled 缺省为 true。
type mcpServerInput struct {
	Name          *string            `json:"name"`
	Transport     *string            `json:"transport"`
	Command       *string            `json:"command"`
	Args          *[]string          `json:"args"`
	Env           *map[string]string `json:"env"`
	URL           *string            `json:"url"`
	Enabled       *bool              `json:"enabled"`
	ReadonlyTools *[]string          `json:"readonly_tools"`
	Tools         *[]model.MCPTool   `json:"tools"`
}

func mcpServerView(srv model.MCPServer) model.MCPServer {
	return core.MaskMCPServer(srv)
}

func (s *Server) requireMCPRegistry(c *gin.Context) *core.MCPRegistry {
	if s.mcpServers == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "MCP 注册表未配置"})
		return nil
	}
	return s.mcpServers
}

// listMCPServers GET /api/mcp-servers —— secret env 脱敏。
func (s *Server) listMCPServers(c *gin.Context) {
	reg := s.requireMCPRegistry(c)
	if reg == nil {
		return
	}
	list, err := reg.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	views := make([]model.MCPServer, 0, len(list))
	for _, srv := range list {
		views = append(views, mcpServerView(srv))
	}
	c.JSON(http.StatusOK, gin.H{"servers": views})
}

// getMCPServer GET /api/mcp-servers/:id —— secret env 脱敏。
func (s *Server) getMCPServer(c *gin.Context) {
	reg := s.requireMCPRegistry(c)
	if reg == nil {
		return
	}
	srv, ok, err := reg.Get(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "MCP server 不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"server": mcpServerView(srv)})
}

// createMCPServer POST /api/mcp-servers。
func (s *Server) createMCPServer(c *gin.Context) {
	reg := s.requireMCPRegistry(c)
	if reg == nil {
		return
	}
	var in mcpServerInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	srv := model.MCPServer{
		Enabled:       true,
		Args:          []string{},
		Env:           map[string]string{},
		ReadonlyTools: []string{},
		Tools:         []model.MCPTool{},
	}
	applyMCPInput(&srv, in)
	created, err := reg.Create(srv)
	if err != nil {
		writeMCPError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"server": mcpServerView(created)})
}

// updateMCPServer PUT/PATCH /api/mcp-servers/:id。
func (s *Server) updateMCPServer(c *gin.Context) {
	reg := s.requireMCPRegistry(c)
	if reg == nil {
		return
	}
	id := c.Param("id")
	old, ok, err := reg.Get(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "MCP server 不存在"})
		return
	}
	var in mcpServerInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
		return
	}
	next := old
	if in.Env != nil {
		// 前端回显的是脱敏占位：secret 值未被改写时保留旧真实值。
		merged := core.MaskedEnvPreserved(*in.Env, old.Env)
		in.Env = &merged
	}
	applyMCPInput(&next, in)
	updated, err := reg.Update(next)
	if err != nil {
		writeMCPError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"server": mcpServerView(updated)})
}

// deleteMCPServer DELETE /api/mcp-servers/:id —— 删除并解除员工绑定。
func (s *Server) deleteMCPServer(c *gin.Context) {
	reg := s.requireMCPRegistry(c)
	if reg == nil {
		return
	}
	id := c.Param("id")
	srv, ok, err := reg.Get(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "MCP server 不存在"})
		return
	}
	if err := reg.Delete(id); err != nil {
		writeMCPError(c, err)
		return
	}
	changed := false
	if s.bots != nil {
		for _, b := range s.bots.List() {
			cfg := b.ExecConfig
			filtered := make([]string, 0, len(cfg.MCPServers))
			removed := false
			for _, ref := range cfg.MCPServers {
				if strings.EqualFold(strings.TrimSpace(ref), id) ||
					strings.EqualFold(strings.TrimSpace(ref), srv.Name) {
					removed = true
					continue
				}
				filtered = append(filtered, ref)
			}
			if !removed {
				continue
			}
			cfg.MCPServers = filtered
			if _, uerr := s.bots.Update(b.ID, core.BotPatch{ExecConfig: &cfg}); uerr == nil {
				changed = true
			}
		}
	}
	if changed {
		s.notifyBotChanged()
	}
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// testMCPServer POST /api/mcp-servers/:id/test —— 延迟 + 工具清单 + 可读错误。
func (s *Server) testMCPServer(c *gin.Context) {
	reg := s.requireMCPRegistry(c)
	if reg == nil {
		return
	}
	srv, ok, err := reg.Get(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "MCP server 不存在"})
		return
	}
	tester := s.mcpTester
	if tester == nil {
		tester = core.TestMCPConnection
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	res := tester(ctx, srv)
	if res.Tools == nil {
		res.Tools = []core.MCPRemoteTool{}
	}
	c.JSON(http.StatusOK, res)
}

func applyMCPInput(srv *model.MCPServer, in mcpServerInput) {
	if in.Name != nil {
		srv.Name = *in.Name
	}
	if in.Transport != nil {
		srv.Transport = *in.Transport
	}
	if in.Command != nil {
		srv.Command = *in.Command
	}
	if in.Args != nil {
		srv.Args = append([]string{}, (*in.Args)...)
	}
	if in.Env != nil {
		srv.Env = map[string]string{}
		for k, v := range *in.Env {
			srv.Env[k] = v
		}
	}
	if in.URL != nil {
		srv.URL = *in.URL
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	if in.ReadonlyTools != nil {
		srv.ReadonlyTools = append([]string{}, (*in.ReadonlyTools)...)
	}
	if in.Tools != nil {
		srv.Tools = append([]model.MCPTool{}, (*in.Tools)...)
	}
}

func writeMCPError(c *gin.Context, err error) {
	msg := err.Error()
	status := http.StatusBadRequest
	if strings.Contains(msg, "已存在") || strings.Contains(msg, "already exists") {
		status = http.StatusConflict
	}
	if strings.Contains(msg, "不存在") || strings.Contains(msg, "not found") {
		status = http.StatusNotFound
	}
	c.JSON(status, gin.H{"error": msg})
}
