package agent

import (
	"strings"
)

// M2-10：MCP 策略（沙箱模式仅允许 stdio；http/sse 禁用；MCP 工具默认非只读）。
//
// 冻结口径（ADR-0026 D11）：
//   - 沙箱模式只允许 stdio MCP（继承沙箱限制）；http/sse 是宿主侧常驻服务，属绕过面，
//     必须过滤/拒绝并记录原因；
//   - 非沙箱模式保持现状（不过滤、不改变既有出口行为）；
//   - MCP 工具不进只读白名单：未知 MCP 工具默认 L2 人工；只读白名单必须显式声明（默认无）。

const (
	// MCPTransportStdio 子进程 stdio 形态（随 agent 启动、继承沙箱限制）。
	MCPTransportStdio = "stdio"
	// MCPTransportHTTP HTTP/streamable HTTP 形态（宿主侧常驻，沙箱模式禁用）。
	MCPTransportHTTP = "http"
	// MCPTransportSSE SSE 形态（宿主侧常驻，沙箱模式禁用）。
	MCPTransportSSE = "sse"

	// MCPRejectReasonHTTPDisabled 沙箱模式拒绝 http MCP 的原因码。
	MCPRejectReasonHTTPDisabled = "sandbox_mcp_http_disabled"
	// MCPRejectReasonSSEDisabled 沙箱模式拒绝 sse MCP 的原因码。
	MCPRejectReasonSSEDisabled = "sandbox_mcp_sse_disabled"
	// MCPRejectReasonNonStdioDisabled 沙箱模式拒绝未知非 stdio 传输的原因码。
	MCPRejectReasonNonStdioDisabled = "sandbox_mcp_nonstdio_disabled"
)

// MCPServerResolvedTransport 解析 MCP server 的传输类型（显式 Transport 优先；空时按 URL 推断）。
// 返回值归一为 stdio / http / sse 或原始小写值（未知值在沙箱模式按非 stdio 拒绝）。
func MCPServerResolvedTransport(s MCPServer) string {
	raw := strings.ToLower(strings.TrimSpace(s.Transport))
	if raw != "" {
		switch raw {
		case "stdio":
			return MCPTransportStdio
		case "http", "https", "streamable-http", "streamable_http", "streamablehttp":
			return MCPTransportHTTP
		case "sse", "http-sse", "http_sse":
			return MCPTransportSSE
		default:
			return raw
		}
	}
	if strings.TrimSpace(s.Command) != "" {
		return MCPTransportStdio
	}
	u := strings.TrimSpace(s.URL)
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "sse://"):
		return MCPTransportSSE
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		// 显式 URL 的 http(s) 端点：路径以 /sse 结尾按 SSE 识别，否则按 HTTP。
		trimmed := strings.TrimRight(lower, "/")
		if strings.HasSuffix(trimmed, "/sse") {
			return MCPTransportSSE
		}
		return MCPTransportHTTP
	case strings.HasPrefix(lower, "stdio://"):
		return MCPTransportStdio
	default:
		// stdio URL 字段是启动命令（如 `npx -y @mcp/server`）或可执行文件路径。
		return MCPTransportStdio
	}
}

// MCPRejectedServer 被策略过滤掉的 MCP server 及原因。
type MCPRejectedServer struct {
	Name      string `json:"name"`
	Transport string `json:"transport"`
	Reason    string `json:"reason"`
}

// MCPFilterResult MCP 过滤结果（输出/能力声明中明确 allowed/rejected + 原因）。
type MCPFilterResult struct {
	Sandbox  bool                `json:"sandbox"`
	Allowed  []MCPServer         `json:"allowed"`
	Rejected []MCPRejectedServer `json:"rejected"`
}

// FilterMCPServersForSandbox 按模式过滤 MCP server：
//   - 非沙箱：全部放行（保持现状输出）；
//   - 沙箱：仅允许 stdio；http/sse/非 stdio 进入 Rejected 并带原因码。
func FilterMCPServersForSandbox(servers []MCPServer, sandboxMode bool) MCPFilterResult {
	res := MCPFilterResult{Sandbox: sandboxMode, Allowed: []MCPServer{}, Rejected: []MCPRejectedServer{}}
	for _, s := range servers {
		if !sandboxMode {
			res.Allowed = append(res.Allowed, s)
			continue
		}
		transport := MCPServerResolvedTransport(s)
		if transport == MCPTransportStdio {
			res.Allowed = append(res.Allowed, s)
			continue
		}
		reason := MCPRejectReasonNonStdioDisabled
		switch transport {
		case MCPTransportHTTP:
			reason = MCPRejectReasonHTTPDisabled
		case MCPTransportSSE:
			reason = MCPRejectReasonSSEDisabled
		}
		res.Rejected = append(res.Rejected, MCPRejectedServer{
			Name: s.Name, Transport: transport, Reason: reason,
		})
	}
	return res
}

// MCPPolicyCapability 沙箱 MCP 策略的能力声明（API/输出可展示，明确过滤结果与默认只读为空）。
type MCPPolicyCapability struct {
	SandboxAllowedTransports  []string `json:"sandbox_allowed_transports"`
	SandboxDisabledTransports []string `json:"sandbox_disabled_transports"`
	DefaultToolAccess         string   `json:"default_tool_access"`
	ReadonlyAllowlistDefault  []string `json:"readonly_allowlist_default"`
	ReadonlyAllowlistExplicit bool     `json:"readonly_allowlist_explicit_only"`
}

// SandboxMCPPolicyCapability 返回沙箱 MCP 策略能力声明。
func SandboxMCPPolicyCapability() MCPPolicyCapability {
	return MCPPolicyCapability{
		SandboxAllowedTransports:  []string{MCPTransportStdio},
		SandboxDisabledTransports: []string{MCPTransportHTTP, MCPTransportSSE, "non-stdio"},
		DefaultToolAccess:         "manual_l2",
		ReadonlyAllowlistDefault:  []string{},
		ReadonlyAllowlistExplicit: true,
	}
}

// MCPRejectReason 返回某 server 在沙箱模式下被拒的原因码（未被拒返回空串）。
func MCPRejectReason(s MCPServer, sandboxMode bool) string {
	if !sandboxMode {
		return ""
	}
	transport := MCPServerResolvedTransport(s)
	switch transport {
	case MCPTransportStdio:
		return ""
	case MCPTransportHTTP:
		return MCPRejectReasonHTTPDisabled
	case MCPTransportSSE:
		return MCPRejectReasonSSEDisabled
	default:
		return MCPRejectReasonNonStdioDisabled
	}
}
