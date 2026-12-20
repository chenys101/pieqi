package sandbox

import (
	"path/filepath"
	"strings"

	"pieqi/internal/agent"
)

// M2-10：stdio MCP server 路径纳入安装期/路径发现读清单（为 M2-11/M5 预留，不在本批实际授权）。
//
// 约束（ADR-0026 D11）：
//   - 只有 stdio MCP（随 agent 子进程启动）的启动命令/可执行文件路径进入读清单；
//   - http/sse MCP 属绕过面，不进入读清单（沙箱模式被过滤）；
//   - 提取可执行文件路径/命令名生成 Mode=r 的 PathSpec，不落任何 ACL 授权。

// MCPStdioPathSpecs 从 MCP server 配置提取 stdio server 可执行文件（读清单规格）。
//   - 绝对路径命令 → From=path（KeyName=绝对路径）；
//   - 裸命令名（如 npx）→ From=which（Name=命令名）；
//   - URL 带参数（`npx -y @scope/server`）取首词可执行文件。
func MCPStdioPathSpecs(servers []agent.MCPServer) []PathSpec {
	out := make([]PathSpec, 0, len(servers))
	seen := map[string]struct{}{}
	for _, s := range servers {
		if agent.MCPServerResolvedTransport(s) != agent.MCPTransportStdio {
			continue
		}
		exe := firstMCPCommandToken(s.URL)
		if exe == "" {
			continue
		}
		key := "mcp_server_" + sanitizeTaskPathSegment(s.Name)
		if strings.TrimSpace(s.Name) == "" {
			key = "mcp_server_" + sanitizeTaskPathSegment(filepath.Base(exe))
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if filepath.IsAbs(exe) {
			out = append(out, PathSpec{Key: key, From: "path", KeyName: exe, Mode: "r"})
		} else {
			out = append(out, PathSpec{Key: key, From: "which", Name: exe, Mode: "r"})
		}
	}
	return out
}

// DefaultPathSpecsWithMCP 返回默认探测清单 + stdio MCP 路径读清单（预留挂点，不改默认授权）。
func DefaultPathSpecsWithMCP(servers []agent.MCPServer) []PathSpec {
	base := DefaultPathSpecs()
	mcp := MCPStdioPathSpecs(servers)
	out := make([]PathSpec, 0, len(base)+len(mcp))
	out = append(out, base...)
	out = append(out, mcp...)
	return out
}

func firstMCPCommandToken(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return ""
	}
	// 简单引号感知：支持 "C:\Program Files\x\mcp.exe" -y 形式。
	if cmd[0] == '"' || cmd[0] == '\'' {
		quote := cmd[0]
		if i := strings.IndexByte(cmd[1:], quote); i >= 0 {
			return strings.TrimSpace(cmd[1 : 1+i])
		}
	}
	for i, r := range cmd {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return strings.TrimSpace(cmd[:i])
		}
	}
	return cmd
}
