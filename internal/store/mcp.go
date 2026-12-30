package store

import "pieqi/internal/model"

// MCPServerRepo 是 MCP 注册表持久化接口（SQLite pieqi.db 的 mcp_servers 表）。
//
// 与 SandboxPoolRepo 一样不并入 Store 接口：旧测试 fake Store 无需实现；
// 生产由 core.MCPRegistry 对 TaskStore.Backend() 做类型断言取得。
type MCPServerRepo interface {
	ListMCPServers() ([]model.MCPServer, error)
	GetMCPServer(id string) (model.MCPServer, bool, error)
	CreateMCPServer(s model.MCPServer) error
	UpdateMCPServer(s model.MCPServer) error
	DeleteMCPServer(id string) error
}
