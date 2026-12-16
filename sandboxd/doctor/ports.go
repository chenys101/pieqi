package doctor

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
)

// Port warning severities.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// Listener scopes.
const (
	ScopeLoopback = "loopback"
	ScopeWildcard = "wildcard"
	ScopeLAN      = "lan"
	ScopePublic   = "public"
	ScopeHostname = "hostname"
	ScopeInvalid  = "invalid"
)

// Port warning codes.
const (
	WarnListenerConfigMissing      = "listener_config_missing"
	WarnListenerConfigInvalid      = "listener_config_invalid"
	WarnSensitivePortExposed       = "sensitive_port_exposed"
	WarnNonLoopbackListener        = "non_loopback_listener"
	WarnCloudTunnelExposed         = "cloud_tunnel_exposed"
	WarnCloudTunnelSensitiveNoAuth = "cloud_tunnel_sensitive_unauthenticated"
	WarnCloudTunnelNonLoopback     = "cloud_tunnel_with_non_loopback_listener"
)

// ListenerInfo is injected listener metadata. Doctor never dials, binds or
// scans; it only evaluates this provided configuration.
type ListenerInfo struct {
	Name      string `json:"name"`
	Kind      string `json:"kind,omitempty"`
	Address   string `json:"address"`
	Port      int    `json:"port,omitempty"`
	Sensitive bool   `json:"sensitive,omitempty"`
	// AuthMode is the configured remote protection: "none"/"token"/"cf_access".
	// Empty or "unknown" is treated as unauthenticated (fail-closed warning).
	AuthMode string `json:"auth_mode,omitempty"`
}

// PortConfig is the injected listener/tunnel description for warning analysis.
type PortConfig struct {
	Listeners          []ListenerInfo `json:"listeners"`
	CloudTunnelEnabled bool           `json:"cloud_tunnel_enabled,omitempty"`
	CloudTunnelMode    string         `json:"cloud_tunnel_mode,omitempty"`
}

// PortWarning is a structured sensitive-port/listener warning.
type PortWarning struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	Listener   string `json:"listener,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Address    string `json:"address,omitempty"`
	Port       int    `json:"port,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Sensitive  bool   `json:"sensitive,omitempty"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// SeverityRank orders severities (higher is more severe).
func SeverityRank(s string) int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityCritical:
		return 3
	default:
		return 0
	}
}

// HighestSeverity returns the highest warning severity, or "" when empty.
func HighestSeverity(ws []PortWarning) string {
	best := ""
	for _, w := range ws {
		if SeverityRank(w.Severity) > SeverityRank(best) {
			best = w.Severity
		}
	}
	return best
}

func isSensitiveListener(l ListenerInfo) bool {
	if l.Sensitive {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(l.Kind)) {
	case "admin", "api", "control", "management", "dashboard", "http", "https", "server", "sandboxd", "":
		// Unknown kind defaults to sensitive (conservative, no silent pass).
		return true
	default:
		return false
	}
}

func authMitigated(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "token", "cf_access", "cfaccess", "cloudflare_access", "host_credential", "mtls":
		return true
	default:
		return false
	}
}

func splitListenerAddress(l ListenerInfo) (host string, port int, err error) {
	addr := strings.TrimSpace(l.Address)
	port = l.Port
	if addr == "" {
		if port <= 0 {
			return "", 0, fmt.Errorf("empty address and port")
		}
		return "", port, nil
	}
	if strings.HasPrefix(addr, ":") {
		if port <= 0 {
			p, perr := strconv.Atoi(strings.TrimPrefix(addr, ":"))
			if perr != nil {
				return "", 0, fmt.Errorf("invalid port in %q", addr)
			}
			port = p
		}
		return "", port, nil
	}
	if h, p, serr := net.SplitHostPort(addr); serr == nil {
		if port <= 0 {
			pn, perr := strconv.Atoi(p)
			if perr != nil || pn <= 0 || pn > 65535 {
				return "", 0, fmt.Errorf("invalid port in %q", addr)
			}
			port = pn
		} else if port < 1 || port > 65535 {
			return "", 0, fmt.Errorf("invalid port %d", port)
		}
		return h, port, nil
	}
	// Bare host (no port) is accepted if Port was supplied separately.
	if port > 0 && !strings.Contains(addr, ":") {
		return addr, port, nil
	}
	return "", 0, fmt.Errorf("cannot parse listener address %q", addr)
}

func classifyHost(host string) string {
	h := strings.TrimSpace(host)
	if h == "" || h == "0.0.0.0" || h == "::" || h == "0:0:0:0:0:0:0:0" {
		return ScopeWildcard
	}
	if strings.EqualFold(h, "localhost") {
		return ScopeLoopback
	}
	if ip := net.ParseIP(h); ip != nil {
		switch {
		case ip.IsUnspecified():
			return ScopeWildcard
		case ip.IsLoopback():
			return ScopeLoopback
		case ip.IsPrivate() || ip.IsLinkLocalUnicast():
			return ScopeLAN
		default:
			return ScopePublic
		}
	}
	// A hostname that is not localhost resolves to a non-loopback surface; do
	// not resolve DNS here (no network access).
	return ScopeHostname
}

func scopeLabel(scope string) string {
	switch scope {
	case ScopeWildcard:
		return "通配/全接口 (0.0.0.0/::)"
	case ScopeLAN:
		return "局域网地址"
	case ScopePublic:
		return "公网地址"
	case ScopeHostname:
		return "非回环主机名"
	case ScopeLoopback:
		return "回环地址"
	default:
		return "无效地址"
	}
}

// AnalyzeListeners evaluates injected listener/tunnel metadata and returns
// structured warnings. It never binds, dials, scans, or reads running pieqi
// state; missing/invalid config is reported rather than guessed.
func AnalyzeListeners(cfg PortConfig) []PortWarning {
	if len(cfg.Listeners) == 0 {
		ws := []PortWarning{{
			Code:       WarnListenerConfigMissing,
			Severity:   SeverityWarning,
			Message:    "未提供监听配置，无法判定敏感端口暴露面",
			Suggestion: "注入 server.listen_addr / 监听器列表后重新运行 doctor",
		}}
		if cfg.CloudTunnelEnabled {
			ws = append(ws, PortWarning{
				Code:       WarnCloudTunnelExposed,
				Severity:   SeverityInfo,
				Message:    "已启用云隧道，但监听器配置缺失",
				Suggestion: "确保远程入口强制校验 CF Access JWT 或外链 token，并确认本地监听为回环",
			})
		}
		return ws
	}
	listeners := append([]ListenerInfo(nil), cfg.Listeners...)
	sort.SliceStable(listeners, func(i, j int) bool {
		if listeners[i].Name != listeners[j].Name {
			return listeners[i].Name < listeners[j].Name
		}
		return listeners[i].Address < listeners[j].Address
	})

	var warnings []PortWarning
	anyNonLoopback := false
	sensitiveUnauthed := false
	for _, l := range listeners {
		name := strings.TrimSpace(l.Name)
		if name == "" {
			name = "listener"
		}
		kind := strings.TrimSpace(l.Kind)
		host, port, err := splitListenerAddress(l)
		if err != nil {
			warnings = append(warnings, PortWarning{
				Code:       WarnListenerConfigInvalid,
				Severity:   SeverityWarning,
				Listener:   name,
				Kind:       kind,
				Address:    l.Address,
				Port:       port,
				Scope:      ScopeInvalid,
				Message:    "监听器地址无法解析，无法判定暴露面",
				Suggestion: "修正监听地址为 host:port（如 127.0.0.1:3000）",
			})
			continue
		}
		scope := classifyHost(host)
		sensitive := isSensitiveListener(l)
		authed := authMitigated(l.AuthMode)
		if scope != ScopeLoopback {
			anyNonLoopback = true
		}
		if scope == ScopeLoopback {
			continue
		}
		if sensitive && !authed {
			sensitiveUnauthed = true
			warnings = append(warnings, PortWarning{
				Code:       WarnSensitivePortExposed,
				Severity:   SeverityCritical,
				Listener:   name,
				Kind:       kind,
				Address:    l.Address,
				Port:       port,
				Scope:      scope,
				Sensitive:  true,
				Message:    fmt.Sprintf("敏感监听器 %s 暴露在%s (%s)，且未配置远程鉴权", name, scopeLabel(scope), l.Address),
				Suggestion: "改为监听 127.0.0.1/::1；若必须 LAN/云隧道访问，启用 CF Access JWT 或外链 token 并收紧防火墙",
			})
			continue
		}
		if sensitive {
			warnings = append(warnings, PortWarning{
				Code:       WarnSensitivePortExposed,
				Severity:   SeverityWarning,
				Listener:   name,
				Kind:       kind,
				Address:    l.Address,
				Port:       port,
				Scope:      scope,
				Sensitive:  true,
				Message:    fmt.Sprintf("敏感监听器 %s 暴露在%s (%s)，虽有鉴权仍扩大暴露面", name, scopeLabel(scope), l.Address),
				Suggestion: "优先改为监听 127.0.0.1/::1，远程访问走 CF Access 或显式 token",
			})
			continue
		}
		sev := SeverityInfo
		if !authed {
			sev = SeverityWarning
		}
		warnings = append(warnings, PortWarning{
			Code:       WarnNonLoopbackListener,
			Severity:   sev,
			Listener:   name,
			Kind:       kind,
			Address:    l.Address,
			Port:       port,
			Scope:      scope,
			Message:    fmt.Sprintf("监听器 %s 监听在%s (%s)", name, scopeLabel(scope), l.Address),
			Suggestion: "确认该监听器非管理面且已配置鉴权；否则改为回环监听",
		})
	}

	if cfg.CloudTunnelEnabled {
		if sensitiveUnauthed {
			warnings = append(warnings, PortWarning{
				Code:       WarnCloudTunnelSensitiveNoAuth,
				Severity:   SeverityCritical,
				Message:    "云隧道启用且存在未鉴权的敏感监听器",
				Suggestion: "强制 CF Access JWT 或外链 token，且将本地敏感监听收紧到回环",
			})
		}
		if anyNonLoopback {
			warnings = append(warnings, PortWarning{
				Code:       WarnCloudTunnelNonLoopback,
				Severity:   SeverityWarning,
				Message:    "云隧道启用时仍存在非回环监听，LAN 与隧道双暴露",
				Suggestion: "将本地监听改为 127.0.0.1/::1，由 cloudflared 转发到回环地址",
			})
		}
		if !sensitiveUnauthed && !anyNonLoopback {
			warnings = append(warnings, PortWarning{
				Code:       WarnCloudTunnelExposed,
				Severity:   SeverityInfo,
				Message:    fmt.Sprintf("已启用云隧道 (%s)，本地监听器保持回环", strings.TrimSpace(cfg.CloudTunnelMode)),
				Suggestion: "确保远程入口强制校验 CF Access JWT 或外链 token",
			})
		}
	}
	return warnings
}
