package model

import (
	"encoding/json"
	"time"
)

// MCPTool 是 MCP server 声明的工具元数据（只读白名单 / 提示词引导用）。
//
// Readonly 仅作为 server 声明意图；写工具（Readonly=false）永不进入任务级只读
// 白名单，未知工具默认 L2 人工审批。
type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Readonly    bool   `json:"readonly,omitempty"`
}

// MCPServer 是 MCP 注册表一条记录（SQLite pieqi.db mcp_servers 表）。
//
// Env 存真实值（供注入 MCP 子进程）；API 列表 / 详情响应层对 secret 类 key
// 脱敏不回显明文。
type MCPServer struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Transport     string            `json:"transport"` // stdio | http | sse
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	URL           string            `json:"url,omitempty"`
	Enabled       bool              `json:"enabled"`
	ReadonlyTools []string          `json:"readonly_tools"`
	Tools         []MCPTool         `json:"tools,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// MarshalJSON 保证数组 / map 键恒为 [] / {} 而非 null（列表与 UI 稳定）。
func (s MCPServer) MarshalJSON() ([]byte, error) {
	type alias MCPServer
	a := alias(s)
	if a.Args == nil {
		a.Args = []string{}
	}
	if a.Env == nil {
		a.Env = map[string]string{}
	}
	if a.ReadonlyTools == nil {
		a.ReadonlyTools = []string{}
	}
	if a.Tools == nil {
		a.Tools = []MCPTool{}
	}
	return json.Marshal(a)
}
