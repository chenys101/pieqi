package agent

import (
	"encoding/json"
	"strings"
	"unicode"
)

// ToolIdentity 结构化工具身份（保留 MCP `mcp__server__tool` 的 server/tool 信息）。
//
// 既有 ToolRecipe 只返回末段配方（兼容 trusted_recipes 既有口径）；需要展示/审计/
// 沙箱策略判断时用 ToolIdentity，不得再丢掉 server 段。
type ToolIdentity struct {
	Raw    string `json:"raw,omitempty"`
	Recipe string `json:"recipe,omitempty"`
	Server string `json:"server,omitempty"`
	Tool   string `json:"tool,omitempty"`
	IsMCP  bool   `json:"is_mcp,omitempty"`
}

// ParseToolIdentity 解析工具标识：
//
//	mcp__agentmemory__memory_recall → {Server:agentmemory, Tool:memory_recall, Recipe:memory_recall, IsMCP:true}
//	MCP__AgentMemory__Memory_Save   → {Server:agentmemory, Tool:memory_save, Recipe:memory_save, IsMCP:true}
//	memory_recall                   → {Recipe:memory_recall, Tool:memory_recall}
//	批准计划：xxx / Bash / 宽壳   → Recipe 为空
func ParseToolIdentity(toolTitle string) ToolIdentity {
	t := strings.TrimSpace(toolTitle)
	if t == "" {
		return ToolIdentity{}
	}
	// 标题偶发带参数（`memory_recall query=…`）：只取首词（保留原始大小写供 Raw）。
	token := t
	if i := strings.IndexAny(token, " \t\r\n"); i >= 0 {
		token = token[:i]
	}
	lower := strings.ToLower(token)
	id := ToolIdentity{Raw: token}
	if strings.HasPrefix(lower, "mcp__") {
		rest := token[len("mcp__"):]
		if idx := strings.Index(rest, "__"); idx > 0 && idx+2 < len(rest) {
			server := strings.ToLower(strings.TrimSpace(rest[:idx]))
			toolRaw := strings.ToLower(strings.TrimSpace(rest[idx+2:]))
			if server != "" && toolRaw != "" {
				id.IsMCP = true
				id.Server = server
				id.Tool = toolRaw
				id.Recipe = toolRecipeID(toolRaw)
				return id
			}
		}
	}
	id.Recipe = toolRecipeID(lower)
	if id.Tool == "" {
		id.Tool = id.Recipe
	}
	return id
}

// MCPToolKey 返回规范 MCP 工具键（mcp__server__tool）。
func MCPToolKey(server, tool string) string {
	server = strings.ToLower(strings.TrimSpace(server))
	tool = strings.ToLower(strings.TrimSpace(tool))
	if server == "" || tool == "" {
		return ""
	}
	return "mcp__" + server + "__" + tool
}

// ParseToolIdentityFromRawInput 从 MCP/动态工具入参里抽工具身份（保留 server/tool）。
// 认常见字段：toolName / tool_name / tool / name；取到后仍走 ParseToolIdentity。
func ParseToolIdentityFromRawInput(raw []byte) ToolIdentity {
	if len(raw) == 0 {
		return ToolIdentity{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ToolIdentity{}
	}
	for _, k := range []string{"toolName", "tool_name", "tool", "name"} {
		s, _ := m[k].(string)
		if strings.TrimSpace(s) == "" {
			continue
		}
		id := ParseToolIdentity(s)
		if id.Recipe != "" || id.IsMCP {
			return id
		}
	}
	return ToolIdentity{}
}

// ResolveMCPToolIdentity 综合标题与入参识别 MCP 工具身份（不丢 server/tool）。
func ResolveMCPToolIdentity(toolTitle string, raw []byte) (ToolIdentity, bool) {
	if id := ParseToolIdentity(toolTitle); id.IsMCP {
		return id, true
	}
	if len(raw) > 0 {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			for _, k := range []string{"toolName", "tool_name", "tool", "name"} {
				if s, ok := m[k].(string); ok {
					if id := ParseToolIdentity(s); id.IsMCP {
						return id, true
					}
				}
			}
			server := firstRawString(m, "server", "server_name", "serverName", "mcp_server")
			tool := firstRawString(m, "toolName", "tool_name", "tool", "name")
			if server != "" && tool != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(tool)), "mcp__") {
				if id := ParseToolIdentity(MCPToolKey(server, tool)); id.IsMCP {
					return id, true
				}
			}
		}
	}
	return ToolIdentity{}, false
}

func firstRawString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

var mcpTargetKeys = []string{
	"file_path", "filePath", "path", "target_path", "targetPath", "target",
	"destination_path", "destinationPath", "destination", "notebook_path",
	"filename", "dir", "directory",
}

// MCPToolTargetFromRawInput 从 MCP 工具入参里提取目标路径（如可解析；不解出返回空串）。
func MCPToolTargetFromRawInput(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return extractMCPTarget(m, 0)
}

func extractMCPTarget(m map[string]any, depth int) string {
	if m == nil || depth > 4 {
		return ""
	}
	for _, k := range mcpTargetKeys {
		if s, ok := m[k].(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	for _, k := range []string{"arguments", "args", "params", "input"} {
		if sub, ok := m[k].(map[string]any); ok {
			if s := extractMCPTarget(sub, depth+1); s != "" {
				return s
			}
		}
	}
	for _, k := range []string{"paths", "targets"} {
		if arr, ok := m[k].([]any); ok {
			for _, e := range arr {
				if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	return ""
}

// toolRecipeID 旧 ToolRecipe 规范化：小写、取首词、`__` 取末段、ASCII 标识符、拒绝宽壳。
func toolRecipeID(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" {
		return ""
	}
	if i := strings.IndexAny(t, " \t\r\n"); i >= 0 {
		t = t[:i]
	}
	if strings.Contains(t, "__") {
		parts := strings.Split(t, "__")
		for i := len(parts) - 1; i >= 0; i-- {
			if p := strings.TrimSpace(parts[i]); p != "" {
				t = p
				break
			}
		}
	}
	if !isToolRecipeID(t) {
		return ""
	}
	if toolRecipeTooBroad(t) {
		return ""
	}
	return t
}

// ToolRecipe 从非 shell / MCP 工具标题抽出配方指纹。
//
// 用途与 ShellRecipes 对称：会话记忆与设置页 trusted_recipes 用同一串做匹配。
//
//	memory_recall                         → memory_recall
//	mcp__agentmemory__memory_recall       → memory_recall（末段；server/tool 见 ParseToolIdentity）
//	MCP__AgentMemory__Memory_Save         → memory_save
//	批准计划：xxx / Bash / 带空格的散文    → ""（不是工具 id，不记）
//
// 空串表示「这条请求没有可记忆的工具配方」——调用方不得据此免审。
func ToolRecipe(toolTitle string) string {
	return ParseToolIdentity(toolTitle).Recipe
}

// ToolRecipeFromRawInput 从 MCP / 动态工具入参里抽工具名（标题是 CallMcpTool 等宽壳时用）。
//
// 认常见字段；取到后仍走 ToolRecipe 规范化（含 mcp__ 剥段与宽名拒绝）。
func ToolRecipeFromRawInput(raw []byte) string {
	return ParseToolIdentityFromRawInput(raw).Recipe
}

// isToolRecipeID 只收 ASCII 标识符形态（字母开头，后接字母数字 _ -）。
//
// 中文计划卡标题、路径、整句摘要一律拒绝 —— 否则 approve_session 会把
// 「批准计划：…」记成配方，下次同标题误放行。
func isToolRecipeID(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if r < 'a' || r > 'z' {
				return false
			}
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false // 非 ASCII 字母数字：不收
		}
		return false
	}
	return true
}

// toolRecipeTooBroad 拒绝「一次信任等于任意 MCP / 任意 shell」的宽壳名。
func toolRecipeTooBroad(id string) bool {
	switch id {
	case "mcp", "tool", "tools", "other", "unknown",
		"callmcptool", "call_mcp_tool", "calldynamictool", "call_dynamic_tool",
		"bash", "pwsh", "powershell", "powershell.exe", "shell", "cmd", "cmd.exe",
		"execute", "switch_mode", "switch-mode":
		return true
	default:
		return false
	}
}
