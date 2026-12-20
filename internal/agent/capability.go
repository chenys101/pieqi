package agent

import (
	"fmt"
	"strings"
)

// M1-7：agent × transport 能力矩阵（沙箱模式准入）。
//
// 冻结口径（v5）：
//   - sdk-bridge 在沙箱模式不支持：拒绝 sandbox_unsupported_transport；
//   - 不静默回退 print/ACP、不自动换传输；
//   - 默认 agents.claude.transport=sdk-bridge 时，启用沙箱必须用户显式切换 print/ACP，
//     并提示会话连续性影响（配置不被自动修改）。

const (
	// SandboxUnsupportedTransportCode 结构化错误码。
	SandboxUnsupportedTransportCode = "sandbox_unsupported_transport"
	// TransportSDKBridge claude 默认桥传输。
	TransportSDKBridge = "sdk-bridge"
	// TransportPrint claude -p 直连传输。
	TransportPrint = "print"
	// SandboxTransportHint 提示用户显式切换传输与会话连续性影响。
	SandboxTransportHint = "沙箱模式不支持 sdk-bridge 传输；请显式将 agents.claude.transport 切换为 print，或改用 ACP agent（qoder/dsh/codebuddy/cursor）。注意：切换传输会开启新的会话，原 sdk-bridge 会话上下文不能继续（会话连续性受影响）；配置不会被自动修改。"
)

// SandboxTransportCapability 一条 agent×transport 的沙箱能力声明。
type SandboxTransportCapability struct {
	Agent               string   `json:"agent"`
	Transport           string   `json:"transport"`
	SandboxSupported    bool     `json:"sandbox_supported"`
	ReasonCode          string   `json:"reason_code,omitempty"`
	Hint                string   `json:"hint,omitempty"`
	SupportedTransports []string `json:"supported_transports,omitempty"`
}

// SandboxTransportError 结构化传输准入错误（API 可映射为 code/hint 字段）。
type SandboxTransportError struct {
	Code                string   `json:"code"`
	Agent               string   `json:"agent"`
	Transport           string   `json:"transport"`
	SupportedTransports []string `json:"supported_transports,omitempty"`
	Hint                string   `json:"hint,omitempty"`
}

func (e *SandboxTransportError) Error() string {
	if e == nil {
		return SandboxUnsupportedTransportCode
	}
	msg := fmt.Sprintf("%s: agent=%s transport=%s is not supported in sandbox mode", e.Code, e.Agent, e.Transport)
	if e.Hint != "" {
		msg += "; " + e.Hint
	}
	return msg
}

// CanonicalTransportFor 求某 agent 在给定 claude transport 下的规范传输名。
// 空 agent 按 claude；claude 空 transport 按 sdk-bridge；ACP 系恒 acp。
func CanonicalTransportFor(agentName, claudeTransport string) string {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		agentName = AgentClaude
	}
	spec, ok := manifestByName(agentName)
	if !ok {
		t := strings.ToLower(strings.TrimSpace(claudeTransport))
		if t == "" {
			return TransportSDKBridge
		}
		return t
	}
	if spec.Kind == TransportClaudeBridge {
		if strings.EqualFold(strings.TrimSpace(claudeTransport), TransportPrint) {
			return TransportPrint
		}
		return TransportSDKBridge
	}
	return string(TransportACP)
}

func sandboxCapabilityFor(agentName, transport string) SandboxTransportCapability {
	cap := SandboxTransportCapability{Agent: agentName, Transport: transport}
	if transport == TransportSDKBridge {
		cap.SandboxSupported = false
		cap.ReasonCode = SandboxUnsupportedTransportCode
		cap.Hint = SandboxTransportHint
		cap.SupportedTransports = []string{TransportPrint, string(TransportACP)}
		return cap
	}
	cap.SandboxSupported = true
	return cap
}

// SandboxCapabilities 返回全部 agent×transport 能力矩阵（顺序稳定：manifest 顺序，
// claude 依次 sdk-bridge/print，ACP 系 acp）。
func SandboxCapabilities() []SandboxTransportCapability {
	out := make([]SandboxTransportCapability, 0, len(agentManifests)+1)
	for _, spec := range agentManifests {
		if spec.Kind == TransportClaudeBridge {
			out = append(out, sandboxCapabilityFor(spec.Name, TransportSDKBridge))
			out = append(out, sandboxCapabilityFor(spec.Name, TransportPrint))
			continue
		}
		out = append(out, sandboxCapabilityFor(spec.Name, string(TransportACP)))
	}
	return out
}

// SandboxCapabilityFor 查询指定 agent×transport 的沙箱能力（transport 为空按该 agent 默认）。
func SandboxCapabilityFor(agentName, transport string) SandboxTransportCapability {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		agentName = AgentClaude
	}
	t := strings.TrimSpace(transport)
	if t == "" {
		t = CanonicalTransportFor(agentName, "")
	} else if _, ok := manifestByName(agentName); ok {
		t = CanonicalTransportFor(agentName, t)
	}
	return sandboxCapabilityFor(agentName, t)
}

// CheckSandboxTransport 校验 agent×transport 是否允许在沙箱模式启动。
// 支持返回 nil；sdk-bridge 返回结构化 *SandboxTransportError（不静默回退/不自动换传输）。
func CheckSandboxTransport(agentName, transport string) error {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		agentName = AgentClaude
	}
	t := strings.TrimSpace(transport)
	if t == "" {
		t = CanonicalTransportFor(agentName, "")
	} else {
		t = CanonicalTransportFor(agentName, t)
	}
	cap := sandboxCapabilityFor(agentName, t)
	if cap.SandboxSupported {
		return nil
	}
	return &SandboxTransportError{
		Code:                cap.ReasonCode,
		Agent:               cap.Agent,
		Transport:           cap.Transport,
		SupportedTransports: append([]string(nil), cap.SupportedTransports...),
		Hint:                cap.Hint,
	}
}
