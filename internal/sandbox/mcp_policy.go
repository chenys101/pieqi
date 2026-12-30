package sandbox

import (
	"sort"
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// AuditEventTypeMCPPolicy 任务级 MCP 只读白名单策略审计事件类型。
const AuditEventTypeMCPPolicy = "mcp_readonly_policy"

// MCPReadonlyToolNames 返回某 MCP server 声明的只读工具名（去重、小写、排序）。
//
// 写工具（Tools 中 Readonly=false）永不进入只读白名单；未被声明的工具同样
// 不在白名单内（未知 MCP 工具默认 L2 人工）。
func MCPReadonlyToolNames(s model.MCPServer) []string {
	writes := make(map[string]struct{})
	for _, t := range s.Tools {
		name := strings.ToLower(strings.TrimSpace(t.Name))
		if name == "" {
			continue
		}
		if !t.Readonly {
			writes[name] = struct{}{}
		}
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, len(s.ReadonlyTools)+len(s.Tools))
	add := func(raw string) {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			return
		}
		if id := agent.ParseToolIdentity(name); id.IsMCP && id.Tool != "" {
			name = strings.ToLower(strings.TrimSpace(id.Tool))
		}
		if name == "" {
			return
		}
		if _, isWrite := writes[name]; isWrite {
			return
		}
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, t := range s.Tools {
		if t.Readonly {
			add(t.Name)
		}
	}
	for _, t := range s.ReadonlyTools {
		add(t)
	}
	sort.Strings(out)
	return out
}

// MCPWriteToolNames 返回显式声明为写工具的裸工具名（用于提示词提示 / 诊断）。
func MCPWriteToolNames(s model.MCPServer) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, t := range s.Tools {
		if t.Readonly {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(t.Name))
		if name == "" {
			continue
		}
		if id := agent.ParseToolIdentity(name); id.IsMCP && id.Tool != "" {
			name = strings.ToLower(strings.TrimSpace(id.Tool))
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// MCPTaskAllowlist 按绑定 server 生成任务级只读白名单（规范化 mcp__server__tool）
// 与来源映射（key -> "server:<name>"）。不改动全局 Resolver 或配置。
func MCPTaskAllowlist(bound []model.MCPServer) (allowlist []string, sources map[string]string) {
	sources = map[string]string{}
	seen := map[string]struct{}{}
	for _, srv := range bound {
		if !srv.Enabled {
			continue
		}
		for _, tool := range MCPReadonlyToolNames(srv) {
			key := agent.MCPToolKey(srv.Name, tool)
			if key == "" {
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			allowlist = append(allowlist, key)
			sources[key] = "server:" + srv.Name
		}
	}
	sort.Strings(allowlist)
	return allowlist, sources
}

// WithMCPReadonlyTools 返回共享解析器表、但拥有独立 MCP 只读白名单的 Resolver 副本。
//
// 任务级白名单叠加在默认全局白名单之上，**不修改接收者**，因此不会污染全局
// sandbox.mcp_readonly_tools，也不影响其他 bot / 任务。
func (r *Resolver) WithMCPReadonlyTools(extra []string) *Resolver {
	if r == nil {
		r = DefaultResolver()
	}
	cp := &Resolver{
		byName:      r.byName,
		prefix:      r.prefix,
		kinds:       r.kinds,
		mcpReadonly: make(map[string]struct{}),
	}
	r.mcpMu.RLock()
	for k := range r.mcpReadonly {
		cp.mcpReadonly[k] = struct{}{}
	}
	r.mcpMu.RUnlock()
	for _, raw := range extra {
		if key, ok := normalizeMCPReadonlyKey(raw); ok {
			cp.mcpReadonly[key] = struct{}{}
		}
	}
	return cp
}

// MCPTaskResolver 生成任务级 Resolver（仅叠加任务白名单，不改全局）。
func MCPTaskResolver(allowlist []string) *Resolver {
	return DefaultResolver().WithMCPReadonlyTools(allowlist)
}
