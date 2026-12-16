package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/viper"
)

// deprecationWarned 进程内已打过的弃用 hint。WarnDeprecationOnce 用它去重。
var deprecationWarned sync.Map

// WarnDeprecationOnce 同一 hint 在本进程内只返回 true 一次（供 main 打 WARN）。
// 第二次及以后返回 false，调用方应跳过日志。测试可清表：ResetDeprecationWarnings。
func WarnDeprecationOnce(hint string) bool {
	if hint == "" {
		return false
	}
	_, loaded := deprecationWarned.LoadOrStore(hint, struct{}{})
	return !loaded
}

// ResetDeprecationWarnings 清空去重表（仅测试）。
func ResetDeprecationWarnings() {
	deprecationWarned.Range(func(k, _ any) bool {
		deprecationWarned.Delete(k)
		return true
	})
}

// DefaultDataRoot 返回运行时数据根目录：$PIEQI_HOME 优先，否则 ~/.pieqi。
// tasks/worktrees 等运行时数据统一存这里，不入仓库。取不到 home 时退回 "."。
func DefaultDataRoot() string {
	if h := os.Getenv("PIEQI_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".pieqi")
}

// Config 全局配置
type Config struct {
	Server    ServerConfig    `mapstructure:"server"`
	Channels  ChannelsConfig  `mapstructure:"channels"`
	API       APIConfig       `mapstructure:"api"`
	Pieqi     PieqiConfig     `mapstructure:"pieqi"`
	Auth      AuthConfig      `mapstructure:"auth"`
	Agents    AgentsConfig    `mapstructure:"agents"`
	Reconcile ReconcileConfig `mapstructure:"reconcile"`
	Sandbox   SandboxConfig   `mapstructure:"sandbox"`

	// Deprecations Load 时检测到的旧字段迁移提示（pieqi.acp.* → agents.*）。
	// 仅由 Load 填充，无 YAML 反序列化来源；main.go 据此逐条打告警日志。
	Deprecations []string `mapstructure:"-"`
}

// ServerConfig HTTP 服务配置
type ServerConfig struct {
	Port int `mapstructure:"port"`
	// ListenAddr 监听地址（M0-8）：空 = 全接口（等价 :port，平台通配）；
	// "0.0.0.0" = 仅 IPv4 全接口；"127.0.0.1" = 只绑回环；"::1" = 仅 IPv6 回环。
	// LAN 直连保持可用，必须携带外链 token / CF Access，不恢复任何匿名放行。
	ListenAddr string `mapstructure:"listen_addr"`
	Mode       string `mapstructure:"mode"`
}

// ServerListenAddr 把 listen_addr 与 port 合成为 net.Listen 地址。
//
// 语义（M0-8）：
//   - listen_addr 空：":<port>"（系统通配，Windows/Linux 上通常同时覆盖 IPv4/IPv6）；
//   - listen_addr "0.0.0.0"："0.0.0.0:<port>"（仅 IPv4 全接口）；
//   - listen_addr "127.0.0.1" / "::1"：回环地址（IPv6 用 net.JoinHostPort 加方括号）。
func ServerListenAddr(listenAddr string, port int) string {
	host := strings.TrimSpace(listenAddr)
	if host == "" {
		return fmt.Sprintf(":%d", port)
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host // 允许显式 host:port 形态，原样使用
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// ListenAddress 返回当前配置对应的监听地址。
func (c ServerConfig) ListenAddress() string {
	return ServerListenAddr(c.ListenAddr, c.Port)
}

// IsLoopbackListenAddr 报告 listen_addr 是否仅绑定回环。
// 空 / 0.0.0.0 / :: 等通配都是非回环（LAN 可直连），用于启动告警判断。
func IsLoopbackListenAddr(listenAddr string) bool {
	host := strings.TrimSpace(listenAddr)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ReconcileConfig 周期补拉（R3 调度自愈）参数。
//
// 补拉按状态周期扫描 active 且已 pin 计划的需求，把「依赖齐 + 就绪超阈值」却仍
// 停在 planned 的票重新送进统一门禁。默认开启；置 enabled=false 可整块关闭。
type ReconcileConfig struct {
	Enabled  bool          `mapstructure:"enabled"`  // 默认 true
	Interval time.Duration `mapstructure:"interval"` // 扫描周期，默认 30s
	MinWait  time.Duration `mapstructure:"min_wait"` // 就绪阈值，默认 30s
}

// SandboxConfig 沙箱 v5 配置骨架（M1-6）。
//
// 默认关闭（Enabled=false）；M5-6 起 enabled=true 由启动装配做 fail-closed 初始化
// （doctor 活探 / AuditStore / sandbox_leases 对账），初始化失败拒绝启动，不静默降级。
// 新配置不提供 on_failure/fallback 语义：显式写 sandbox.on_failure（含 fallback）
// 只产生 Deprecation 告警并被忽略，失败一律 fail-closed。
// g3c_audit 是 G3-C（Advanced Audit + SACL + 4656 Failure）opt-in 诊断开关，默认关闭。
// 注：listen_addr 属 server 段，不在此重复定义。
type SandboxConfig struct {
	Enabled   bool                  `mapstructure:"enabled"`
	OnFailure string                `mapstructure:"on_failure"` // 已移除/忽略（仅用于加载期告警）
	G3CAudit  SandboxG3CAuditConfig `mapstructure:"g3c_audit"`
	// Paths / Overrides 路径发现规格（M2-1）；为空时使用 internal/sandbox 默认探测清单。
	Paths     map[string]SandboxPathSpec `mapstructure:"paths"`
	Overrides map[string]string          `mapstructure:"overrides"`
	// MCPReadonlyTools 显式只读 MCP 工具白名单（M2-10；默认空 = 无只读 MCP 工具，
	// 未知 MCP 工具一律 L2 人工）。条目必须显式含 server+tool（如 mcp__server__tool）。
	MCPReadonlyTools []string `mapstructure:"mcp_readonly_tools"`
	// SecretDeny 显式秘密 deny-read/deny-write 路径规格（M5-6 secret-policy 接线）。
	// 默认空 = 生产装配 fail-closed（sandbox_secret_policy_unconfigured）；不静默使用空策略。
	// 每条必须给出绝对路径；deny_read/deny_write 省略时默认均为 true。
	SecretDeny []SandboxSecretDenySpec `mapstructure:"secret_deny"`
	// ControlPlanePipeName 真实 doctor 探针 controlplane.reachable 要 dial 的本地
	// 控制面命名管道名（\\.\pipe\...）。默认空 = enabled=true 启动装配 fail-closed
	// （sandbox_doctor_config_invalid）；环境变量 PIEQI_SANDBOX_CONTROL_PIPE_NAME
	// 可覆盖本项。sandboxd daemon 未安装前不伪造管道/服务。
	ControlPlanePipeName string `mapstructure:"control_plane_pipe"`
}

// SandboxSecretDenySpec 一条显式秘密拒绝路径（与 internal/sandbox.DenySpec 对齐）。
// 路径只表达"宿主私有位置"，禁止写入凭据明文；解析/规范化/双路径/硬链接由
// sandbox.SecretPolicy.ResolveTargets 在任务 LeasePlan 规划阶段执行。
type SandboxSecretDenySpec struct {
	Path      string `mapstructure:"path"`
	DenyRead  bool   `mapstructure:"deny_read"`
	DenyWrite bool   `mapstructure:"deny_write"`
	Reason    string `mapstructure:"reason"`
}

// DefaultSandboxSecretDenySpecs 返回默认的宿主私有秘密路径基线（绑定 dataRoot）。
// 该基线始终与显式 sandbox.secret_deny 合并（显式只可追加，不能去掉基线保护），
// 覆盖宿主主凭据/IM 凭据/隧道 token 等宿主私有文件；只产出路径规格，不读取文件内容。
func DefaultSandboxSecretDenySpecs(dataRoot string, extraPaths ...string) []SandboxSecretDenySpec {
	root := strings.TrimSpace(dataRoot)
	if root == "" {
		return nil
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	paths := []string{
		filepath.Join(root, "secrets"),
		filepath.Join(root, "feishu_binding.json"),
		filepath.Join(root, "lark_credentials.json"),
		filepath.Join(root, "cloudflared_token"),
		filepath.Join(root, "config.yaml"),
	}
	for _, p := range extraPaths {
		if strings.TrimSpace(p) != "" {
			paths = append(paths, p)
		}
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]SandboxSecretDenySpec, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		key := p
		if runtime.GOOS == "windows" {
			key = strings.ToLower(p)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, SandboxSecretDenySpec{
			Path: p, DenyRead: true, DenyWrite: true, Reason: "host_private",
		})
	}
	return out
}

// SandboxPathSpec 单条路径发现规格（M2-1）。
// from: go_env | npm_config | which | override；key 用于 go_env/npm_config，name 用于 which。
type SandboxPathSpec struct {
	From string `mapstructure:"from"`
	Key  string `mapstructure:"key"`
	Name string `mapstructure:"name"`
	Mode string `mapstructure:"mode"`
}

// SandboxG3CAuditConfig G3-C 诊断审计开关（默认关闭，不阻断、不保证覆盖率）。
type SandboxG3CAuditConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

// ChannelsConfig 渠道开关
type ChannelsConfig struct {
	Lark   LarkConfig   `mapstructure:"lark"`
	WeCom  WeComConfig  `mapstructure:"wecom"`
	WeChat WeChatConfig `mapstructure:"wechat"`
}

// LarkConfig 飞书配置
type LarkConfig struct {
	Enabled         bool   `mapstructure:"enabled"`
	AppID           string `mapstructure:"app_id"`
	AppSecret       string `mapstructure:"app_secret"`
	VerifyToken     string `mapstructure:"verify_token"`
	EncryptKey      string `mapstructure:"encrypt_key"`
	EventMode       string `mapstructure:"event_mode"`       // "webhook"(默认)| "longconn"
	CredentialsFile string `mapstructure:"credentials_file"` // 一键接入凭据落盘路径;空 = ~/.pieqi/lark_credentials.json
}

// WeComConfig 企业微信配置
type WeComConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

// WeChatConfig 个人微信配置（iLink）
type WeChatConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	BaseURL string `mapstructure:"base_url"`
}

// APIConfig 监控/干预 HTTP API（PWA + CLI/Electron 入口）
type APIConfig struct {
	Enabled     bool     `mapstructure:"enabled"`
	Token       string   `mapstructure:"token"` // 空 = 不鉴权（仅本地）
	CORSOrigins []string `mapstructure:"cors_origins"`
}

// PieqiConfig Pieqi 后端总开关与行为参数
type PieqiConfig struct {
	Enabled                 bool          `mapstructure:"enabled"`
	UseWorktrees            bool          `mapstructure:"use_worktrees"`   // false=cwd 用项目根、不建 git worktree；默认 true
	WorktreeBase            string        `mapstructure:"worktree_base"`   // 空=建议 <repo>/.worktrees；非空=覆盖根
	SkillsDirs              []string      `mapstructure:"skills_dirs"`     // 空 = 默认 ~/.claude/skills
	PermissionMode          string        `mapstructure:"permission_mode"` // 默认 "bypassPermissions"，hook 真正拦截
	CleanupWorktrees        bool          `mapstructure:"cleanup_worktrees"`
	HookTimeout             time.Duration `mapstructure:"hook_timeout"`               // hook 等决策上限，Phase 0 验证后定
	HookTools               []string      `mapstructure:"hook_tools"`                 // PreToolUse 拦截的工具名，默认 Bash/Write/Edit/NotebookEdit/PowerShell
	MaxConcurrentPerProject int           `mapstructure:"max_concurrent_per_project"` // 每项目并发上限，默认 4
	BotsDir                 string        `mapstructure:"bots_dir"`                   // IM 机器人绑定记录目录；空 = ~/.pieqi/bots
	// TraceGate 结论闸门档位：off（默认，不校验）/ mark（标注不拦）/ require（非 0 重试一次后阻断）。
	// 只有被问项目自带 `datahub verify-trace` 时才可能通过；没有该 CLI 的项目按 off 降级。
	TraceGate string    `mapstructure:"trace_gate"`
	ACP       ACPConfig `mapstructure:"acp"` // ACP 协议配置（Phase 2 引入；use_acp=false 时走 Phase 1 PrintAgent 路径）
}

// ACPConfig ACP 协议（Agent Client Protocol）相关配置。
// use_acp=true 时 TaskRunner 的 agent 驱动职责交给 AgentAdapter（ACPAgent）；
// false（默认）保持 Phase 1 的 claude -p + stream-json 路径不变。
type ACPConfig struct {
	UseACP       bool          `mapstructure:"use_acp"`           // ACP 总开关；默认 false（M1 不切默认，避免影响 Phase 1）
	AgentType    string        `mapstructure:"agent_type"`        // claude-code / qodercli / codex ...；默认 "claude-code"
	SpawnCommand []string      `mapstructure:"acp_spawn_command"` // spawn 命令分词，如 [npx,-y,@agentclientprotocol/claude-agent-acp@latest]；空 = 按 agent_type 取默认
	InitTimeout  time.Duration `mapstructure:"init_timeout"`      // initialize/newSession 握手超时
	IdleTimeout  time.Duration `mapstructure:"idle_timeout"`      // ACP 会话空闲回收阈值：轮间保活，超过该时长无对话则优雅关闭（避免孤儿进程）；<=0 禁用回收
}

// SameProbeIdentity 报告两份配置是否"探测同一个东西"：类型与 spawn 命令一致。
//
// 用途：模型清单缓存（agent.ListAgentModels）是**用这份配置起进程问出来的**。
// 只在 spawn 相关字段变了时才作废缓存；桥端口、超时这类不影响清单的字段变化
// 不该让它重新探测 5~7s（探测要起一个真会话）。
func (c ACPConfig) SameProbeIdentity(o ACPConfig) bool {
	if c.AgentType != o.AgentType || len(c.SpawnCommand) != len(o.SpawnCommand) {
		return false
	}
	for i := range c.SpawnCommand {
		if c.SpawnCommand[i] != o.SpawnCommand[i] {
			return false
		}
	}
	return true
}

// AgentsConfig 多 Agent 配置。
//
// ⚠️ 2026-10-22 已**大幅瘦身**，这是"约定优于配置"整改的核心一步：
//
//   - 各 ACP agent（qoder / dsh / codebuddy / 未来新增的）的节**全部删除**。
//     transport / agent_type / 默认 spawn / 能力声明 / 超时 都是**代码事实**，
//     已整体搬进 internal/agent/manifest.go。写进配置的取值永远是同一个常量
//     （例如 agent_type: codebuddy），用户抄一遍只是多了一个能写错的地方。
//     要开关某个 agent 或覆盖它的安装位置，改**运行期设置**
//     （~/.pieqi/settings.json 的 agents 段，见 core.AgentSelection）。
//
//   - 只保留 claude 的节，因为它是真正的**机器相关运行期事实**：
//     桥监听在哪个端口、要不要自动拉起、claude 二进制叫什么、用哪个模型。
//     这些无法由代码推导，也不该由 manifest 编造。
//
// 于是「接入一个新 agent」不再需要碰这个文件 —— 这是本次整改的验收标准。
type AgentsConfig struct {
	Claude AgentClaudeConfig `mapstructure:"claude"`
}

// AgentClaudeConfig claude agent 配置（multi-agent.md §4.2）。
// transport: "sdk-bridge"（默认）| "print"。sdk-bridge 时 bridge 为主力、print 为回退。
type AgentClaudeConfig struct {
	Transport string             `mapstructure:"transport"`
	Bridge    ClaudeBridgeConfig `mapstructure:"bridge"`
	Print     AgentPrintConfig   `mapstructure:"print"`
}

// ClaudeBridgeConfig claude-sdk-bridge 配置（multi-agent.md §5.4）。
type ClaudeBridgeConfig struct {
	BaseURL   string `mapstructure:"base_url"`   // 桥监听地址；默认 http://127.0.0.1:18790
	Token     string `mapstructure:"token"`      // 桥鉴权 token；空 = 不鉴权（仅本地私有端口）
	AutoStart bool   `mapstructure:"auto_start"` // 探活失败时自动 spawn node src/index.js；默认 true
	Dir       string `mapstructure:"dir"`        // 桥源码目录（含 src/index.js）；空 = 自动探测（exe/cwd 邻接 services/claude-sdk-bridge）
}

// AgentPrintConfig claude print 回退配置（multi-agent.md §7）。
type AgentPrintConfig struct {
	Command        string `mapstructure:"command"`
	PermissionMode string `mapstructure:"permission_mode"`
	Model          string `mapstructure:"model"`
	SysPrompt      string `mapstructure:"sys_prompt"`
}

// AuthConfig 飞书身份绑定 + Cloudflared 隧道安全系统配置。
// 最高优先级是 DebugSkipAllAuth：true 时所有鉴权全部跳过（仅本地开发用）。
type AuthConfig struct {
	DebugSkipAllAuth  bool                 `mapstructure:"debug_skip_all_auth"` // 默认 false；true 全量放行（仅开发）
	FeishuBindingFile string               `mapstructure:"feishu_binding_file"` // 绑定账号持久化路径
	Cloudflared       CloudflaredConfig    `mapstructure:"cloudflared"`
	Access            CloudflareAccessConf `mapstructure:"cloudflare_access"`
	RateLimit         RateLimitConfig      `mapstructure:"ratelimit"`
}

// CloudflareAccessConf 是把外网访问前置给 Cloudflare Access 的配置（可选）。
//
// 动机：固定域名上线后，域名证书（Let's Encrypt）必然进证书透明日志，等于
// 可被公开枚举，"靠域名没人知道"这层遮蔽不再成立；而面板能在本机执行 agent
// 命令。Access 把访问控制变成「按人授权、可随时撤销、URL 不带凭据」。
//
// 源站侧必须**自行验签** Cf-Access-Jwt-Assertion，否则伪造同名头即可绕过
// （见 internal/auth/access.go）。
type CloudflareAccessConf struct {
	// Enabled 开启后用 Access JWT 作为外网主凭据。
	Enabled bool `mapstructure:"enabled"`
	// TeamDomain 团队域，如 https://myteam.cloudflareaccess.com（可省略 scheme）。
	TeamDomain string `mapstructure:"team_domain"`
	// Audience Access 应用（Self-hosted / Fixed hostname）的 AUD tag。
	// 可用 PIEQI_AUTH_CLOUDFLARE_ACCESS_AUDIENCE 环境变量覆盖，避免入库。
	Audience string `mapstructure:"audience"`
	// JWKSURL 公钥地址；留空 = <TeamDomain>/cdn-cgi/access/certs。
	JWKSURL string `mapstructure:"jwks_url"`
	// TokenFallback 是否保留「外链 ?token=」作为 Access 之外的第二道兜底。
	// 默认 true：Access 配好并验证通过后再关（走 Access-only），避免把自己
	// 锁在门外。置 false 即 TokenDisabled。
	TokenFallback *bool `mapstructure:"token_fallback"`
}

// TokenFallbackEnabled 解析 TokenFallback，未配置时默认 true（保留兜底）。
func (c CloudflareAccessConf) TokenFallbackEnabled() bool {
	if c.TokenFallback == nil {
		return true
	}
	return *c.TokenFallback
}

// CloudflaredConfig Cloudflared 隧道配置。
type CloudflaredConfig struct {
	BinaryPath string        `mapstructure:"binary_path"` // cloudflared 可执行路径；默认 "cloudflared"（PATH 查找）
	DefaultTTL time.Duration `mapstructure:"default_ttl"` // 默认 15m；可选 15m/1h/4h

	// Mode 隧道模式："quick"（默认，trycloudflare 随机域名，Cloudflare 会周期性
	// 回收）| "named"（固定域名：Zero Trust 建 named tunnel，域名永不回收）。
	Mode string `mapstructure:"mode"` // 默认 quick
	// TunnelToken named 模式的 cloudflared tunnel token（base64 串）。quick 模式忽略。
	//
	// ⚠️ 不要把这个值提交进仓库：config.yaml 是 git 跟踪文件。推荐留空，
	// 改用 PIEQI_AUTH_CLOUDFLARED_TUNNEL_TOKEN 环境变量，或写入 TunnelTokenFile
	// 指向的仓外文件（默认 ~/.pieqi/cloudflared_token）。解析顺序：
	// 环境变量 > 本字段 > TunnelTokenFile。
	TunnelToken string `mapstructure:"tunnel_token"`
	// TunnelTokenFile 存放隧道 token 的仓外文件路径；默认
	// <dataRoot>/cloudflared_token（~/.pieqi/cloudflared_token）。空 = 用默认路径。
	// 读取时会 TrimSpace，允许文件里带尾随换行。
	TunnelTokenFile string `mapstructure:"tunnel_token_file"`
	// PublicHostname named 模式对外域名，如 304456.xyz。quick 模式忽略。
	PublicHostname string `mapstructure:"public_hostname"`

	// 自动自愈（域名回收检测）：Cloudflare 会周期性回收 trycloudflare 快速
	// 隧道域名（公网 DNS 变 NXDOMAIN），即使 cloudflared 进程仍存活。TunnelManager
	// 按 HealthCheckInterval 周期探测 hostname，连续 HealthCheckFailures 次失败
	// 即判定死亡，自动重启隧道换新域名并推送新链接。
	HealthCheckInterval time.Duration `mapstructure:"health_check_interval"` // 默认 5m；<=0 关闭巡检
	HealthCheckFailures int           `mapstructure:"health_check_failures"` // 默认 3；连续失败阈值
}

// ResolveTunnelToken 解析 named 模式的隧道凭据，返回 (token, 来源描述, error)。
// 顺序：配置值（含 PIEQI_AUTH_CLOUDFLARED_TUNNEL_TOKEN 环境变量覆盖）
// > TunnelTokenFile（默认 ~/.pieqi/cloudflared_token，仓外文件）。
// 两边都没有 → 返回空串且不报错，由调用方按"缺 token"处理（错误信息才好指向配置项）。
// 来源描述只用于日志，**绝不含 token 本身**。
func (c CloudflaredConfig) ResolveTunnelToken() (string, string, error) {
	if t := strings.TrimSpace(c.TunnelToken); t != "" {
		return t, "config/env", nil
	}
	if c.TunnelTokenFile == "" {
		return "", "", nil
	}
	b, err := os.ReadFile(c.TunnelTokenFile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", nil // 文件不存在 = 未配置，不算错误
		}
		return "", "", fmt.Errorf("read tunnel token file %s: %w", c.TunnelTokenFile, err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", "", nil
	}
	return t, "file:" + c.TunnelTokenFile, nil
}

// IsNamed 报告是否选用 named（固定域名）隧道模式；其余值（含空）都按 quick 处理。
func (c CloudflaredConfig) IsNamed() bool {
	return strings.EqualFold(strings.TrimSpace(c.Mode), "named")
}

// RateLimitConfig 外网 Token 暴力破解限流。
type RateLimitConfig struct {
	MaxFailuresPerMin int           `mapstructure:"max_failures_per_min"` // 默认 5
	BlacklistDuration time.Duration `mapstructure:"blacklist_duration"`   // 默认 10m
}

// normalizeSandboxSecretDenyConfig 规范化 sandbox.secret_deny 列表（M5-6 secret-policy 接线）：
//   - 必须是映射列表；类型错误告警并忽略（空列表 => 装配期 unconfigured fail-closed）；
//   - 未知字段告警忽略；path 必须是非空字符串（相对路径/盘符相对形式保留到装配期校验拒绝）；
//   - deny_read / deny_write 省略时默认 true（安全口径），显式布尔字符串按 ParseBool 解析；
//   - 非法类型告警并按安全默认 true 保留（至少不会静默把拒绝降为 false）；两者都显式为 false 时告警跳过该条目；
//   - reason 非字符串告警忽略（不阻断安全语义）。
func normalizeSandboxSecretDenyConfig(v *viper.Viper) []string {
	var warnings []string
	if v == nil || !v.InConfig("sandbox.secret_deny") {
		return warnings
	}
	raw := v.Get("sandbox.secret_deny")
	list, ok := raw.([]any)
	if !ok {
		if raw == nil {
			list = nil
		} else {
			warnings = append(warnings, fmt.Sprintf(
				"sandbox.secret_deny 配置类型无效（需要列表，实际 %T），已忽略", raw))
			v.Set("sandbox.secret_deny", []any{})
			return warnings
		}
	}
	normalized := make([]any, 0, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			warnings = append(warnings, fmt.Sprintf(
				"sandbox.secret_deny[%d] 类型无效（需要映射，实际 %T），已忽略", i, item))
			continue
		}
		entry := map[string]any{
			"path":       "",
			"deny_read":  true,
			"deny_write": true,
			"reason":     "",
		}
		pathVal := ""
		readSet, writeSet := false, false
		readVal, writeVal := true, true
		reasonVal := ""
		for k, val := range m {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "path":
				ps, ok := val.(string)
				if !ok {
					warnings = append(warnings, fmt.Sprintf(
						"sandbox.secret_deny[%d].path 类型无效（需要字符串，实际 %T），已忽略该条目", i, val))
					continue
				}
				pathVal = strings.TrimSpace(ps)
			case "deny_read", "deny_write":
				b, ok := parseSandboxBool(val)
				if !ok {
					warnings = append(warnings, fmt.Sprintf(
						"sandbox.secret_deny[%d].%s 类型无效（需要 bool，实际 %T），已按 true（安全默认）处理", i, lk, val))
					b = true
				}
				if lk == "deny_read" {
					readSet, readVal = true, b
				} else {
					writeSet, writeVal = true, b
				}
			case "reason":
				rs, ok := val.(string)
				if !ok {
					warnings = append(warnings, fmt.Sprintf(
						"sandbox.secret_deny[%d].reason 类型无效（需要字符串，实际 %T），已忽略", i, val))
					continue
				}
				reasonVal = strings.TrimSpace(rs)
			default:
				warnings = append(warnings, fmt.Sprintf(
					"sandbox.secret_deny[%d].%s 是未知字段，已忽略", i, k))
			}
		}
		if pathVal == "" {
			warnings = append(warnings, fmt.Sprintf(
				"sandbox.secret_deny[%d].path 为空，已忽略该条目", i))
			continue
		}
		if readSet && writeSet && !readVal && !writeVal {
			warnings = append(warnings, fmt.Sprintf(
				"sandbox.secret_deny[%d] deny_read/deny_write 均为 false（必须至少拒绝一种操作），已忽略该条目", i))
			continue
		}
		entry["path"] = filepath.Clean(pathVal)
		entry["deny_read"] = readVal
		entry["deny_write"] = writeVal
		entry["reason"] = reasonVal
		normalized = append(normalized, entry)
	}
	v.Set("sandbox.secret_deny", normalized)
	return warnings
}

func parseSandboxBool(val any) (bool, bool) {
	switch x := val.(type) {
	case bool:
		return x, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		if err != nil {
			return false, false
		}
		return b, true
	default:
		return false, false
	}
}

// normalizeG3CAuditConfig 校验 sandbox.g3c_audit 配置骨架（M1-6）：
//   - 只允许 enabled 字段；未知字段告警并忽略；
//   - enabled 类型错误（非 bool、不可解析为 bool 的字符串/列表/映射）告警并强制 false；
//   - 整个 g3c_audit 节类型错误（标量/列表）告警并强制 enabled=false；
//   - 默认 false 不产生告警，不改变生产默认行为。
func normalizeG3CAuditConfig(v *viper.Viper) []string {
	var warnings []string
	if v == nil || !v.InConfig("sandbox.g3c_audit") {
		return warnings
	}
	raw := v.Get("sandbox.g3c_audit")
	m, ok := raw.(map[string]any)
	if !ok {
		warnings = append(warnings, fmt.Sprintf(
			"sandbox.g3c_audit 配置类型无效（需要映射，实际 %T），已忽略并按 enabled=false 处理", raw))
		v.Set("sandbox.g3c_audit", map[string]any{"enabled": false})
		return warnings
	}
	enabled := false
	for k, val := range m {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk != "enabled" {
			warnings = append(warnings, fmt.Sprintf("sandbox.g3c_audit.%s 是未知字段，已忽略", k))
			continue
		}
		switch x := val.(type) {
		case bool:
			enabled = x
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(x))
			if err != nil {
				warnings = append(warnings, fmt.Sprintf(
					"sandbox.g3c_audit.enabled 类型无效（需要 bool，实际 %q），已按 false 处理", x))
				enabled = false
			} else {
				enabled = b
			}
		default:
			warnings = append(warnings, fmt.Sprintf(
				"sandbox.g3c_audit.enabled 类型无效（需要 bool，实际 %T），已按 false 处理", val))
			enabled = false
		}
	}
	v.Set("sandbox.g3c_audit", map[string]any{"enabled": enabled})
	return warnings
}

// Load 从文件和环境变量加载配置
func Load(configPath string) (*Config, error) {
	v := viper.New()

	v.SetConfigFile(configPath)
	v.SetConfigType("yaml")

	// 环境变量覆盖（如 PIEQI_SERVER_PORT=3000）。
	// 嵌套 key 必须配 KeyReplacer：否则 viper 会去找 "PIEQI_AUTH.CLOUDFLARED.TUNNEL_TOKEN"
	// 这种含点的变量名（合法环境变量名不含点），覆盖永远不生效。
	v.SetEnvPrefix("PIEQI")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// 默认值
	v.SetDefault("server.port", 3000)
	v.SetDefault("server.listen_addr", "")
	v.SetDefault("server.mode", "debug")
	v.SetDefault("api.enabled", true)
	v.SetDefault("pieqi.enabled", false)
	v.SetDefault("pieqi.permission_mode", "bypassPermissions")
	// 注：pieqi.auto_approve_tools 已删除（见 Load() 的弃用告警）。免审名单的运行期真相
	// 是设置页的 auto_approve_l0 / auto_approve_l1（core.Settings.AutoApproveTools），
	// 由 main.go 直接读 SettingsStore —— 这个配置项此前**只被解析、无人消费**，
	// 且其默认值里的 delete 属 L3，与"L3 永不放行"的硬边界矛盾。
	v.SetDefault("pieqi.use_worktrees", true)
	v.SetDefault("pieqi.cleanup_worktrees", true)
	// 2026-11-24：30m → 2h。一周日志里 12 次 approval TIMED OUT 全是"人不在电脑前"
	// 而非"卡住"，30 分钟太容易误伤；超时后 agent 收 Deny、任务继续跑，代价却已经付出。
	// 2h 覆盖一个午休/一段会议，超时前 5 分钟会经 IM 提醒一次（core.PermissionWire）。
	v.SetDefault("pieqi.hook_timeout", "2h")
	v.SetDefault("pieqi.hook_tools", []string{"Bash", "Write", "Edit", "NotebookEdit", "PowerShell"})
	v.SetDefault("pieqi.max_concurrent_per_project", 4)
	v.SetDefault("pieqi.worktree_base", "") // 空 = 建议 <RepoPath>/.worktrees（WorktreeManager）
	v.SetDefault("pieqi.bots_dir", filepath.Join(DefaultDataRoot(), "bots"))
	v.SetDefault("pieqi.trace_gate", "off") // 默认不校验：没有 verify-trace 的项目照常回答
	v.SetDefault("pieqi.acp.use_acp", false)
	v.SetDefault("pieqi.acp.agent_type", "claude-code")
	v.SetDefault("pieqi.acp.init_timeout", "30s")
	v.SetDefault("pieqi.acp.idle_timeout", "15m") // ACP 会话空闲回收阈值（轮间保活上限）
	v.SetDefault("agents.claude.transport", "sdk-bridge")
	v.SetDefault("agents.claude.bridge.base_url", "http://127.0.0.1:18790")
	v.SetDefault("agents.claude.bridge.auto_start", true)
	v.SetDefault("agents.claude.print.command", "claude")
	v.SetDefault("agents.claude.print.permission_mode", "bypassPermissions")
	// ⚠️ 2026-10-22：qoder / dsh / codebuddy 等 ACP agent 的默认值**已全部移除**。
	// 它们不再是配置项 —— transport / agent_type / 默认 spawn / 超时都是代码事实，
	// 归 internal/agent/manifest.go；开不开由运行期设置（settings.json 的 agents 段）
	// 决定。写在这里只会与 manifest 形成第二份真相。
	v.SetDefault("auth.debug_skip_all_auth", false)
	v.SetDefault("auth.feishu_binding_file", filepath.Join(DefaultDataRoot(), "feishu_binding.json"))
	v.SetDefault("auth.cloudflared.binary_path", "cloudflared")
	v.SetDefault("auth.cloudflared.default_ttl", "15m")
	v.SetDefault("auth.cloudflared.mode", "quick")
	v.SetDefault("auth.cloudflared.tunnel_token", "")
	v.SetDefault("auth.cloudflared.tunnel_token_file", filepath.Join(DefaultDataRoot(), "cloudflared_token"))
	v.SetDefault("auth.cloudflared.public_hostname", "")
	v.SetDefault("auth.cloudflared.health_check_interval", "5m")
	v.SetDefault("auth.cloudflared.health_check_failures", 3)
	v.SetDefault("auth.ratelimit.max_failures_per_min", 5)
	v.SetDefault("auth.ratelimit.blacklist_duration", "10m")
	v.SetDefault("auth.cloudflare_access.enabled", false)
	v.SetDefault("auth.cloudflare_access.team_domain", "")
	v.SetDefault("auth.cloudflare_access.audience", "")
	v.SetDefault("auth.cloudflare_access.jwks_url", "")
	v.SetDefault("auth.cloudflare_access.token_fallback", true)
	v.SetDefault("channels.lark.event_mode", "webhook")
	v.SetDefault("channels.lark.credentials_file", filepath.Join(DefaultDataRoot(), "lark_credentials.json"))
	// R3 周期补拉：30s 周期 + 30s 就绪阈值 ⇒ 满足「60s 内自动拉起饥饿票」。
	v.SetDefault("reconcile.enabled", true)
	v.SetDefault("reconcile.interval", "30s")
	v.SetDefault("reconcile.min_wait", "30s")
	// M1-6 沙箱配置骨架：默认关闭；on_failure 不提供（加载期告警忽略）。
	v.SetDefault("sandbox.enabled", false)
	v.SetDefault("sandbox.on_failure", "")
	v.SetDefault("sandbox.g3c_audit.enabled", false)
	v.SetDefault("sandbox.control_plane_pipe", "")

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	g3cWarnings := normalizeG3CAuditConfig(v)
	secretDenyWarnings := normalizeSandboxSecretDenyConfig(v)

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	cfg.Deprecations = append(cfg.Deprecations, g3cWarnings...)
	cfg.Deprecations = append(cfg.Deprecations, secretDenyWarnings...)

	// Normalize: an explicitly-empty feishu_binding_file (e.g. the
	// production-default config.yaml sets `feishu_binding_file: ""`) must
	// fall back to the default path. Viper's SetDefault is overridden by
	// any explicit value in the file, including the empty string, which
	// would otherwise make auth.NewBindingStore("") try to MkdirAll("").
	if cfg.Auth.FeishuBindingFile == "" {
		cfg.Auth.FeishuBindingFile = filepath.Join(DefaultDataRoot(), "feishu_binding.json")
	}

	// 空 credentials_file 回退默认路径(同 feishu_binding_file 模式)
	if cfg.Channels.Lark.CredentialsFile == "" {
		cfg.Channels.Lark.CredentialsFile = filepath.Join(DefaultDataRoot(), "lark_credentials.json")
	}

	// 空 tunnel_token_file 回退默认路径（同上：显式空值会覆盖 viper 默认值）
	if cfg.Auth.Cloudflared.TunnelTokenFile == "" {
		cfg.Auth.Cloudflared.TunnelTokenFile = filepath.Join(DefaultDataRoot(), "cloudflared_token")
	}

	// 空 bots_dir 回退默认路径（同上：显式空值会覆盖 viper 默认值）
	if cfg.Pieqi.BotsDir == "" {
		cfg.Pieqi.BotsDir = filepath.Join(DefaultDataRoot(), "bots")
	}

	// P5 迁移（multi-agent.md §9）：pieqi.acp.* → agents.*。
	// 旧字段仍被消费（TaskRunner ACP 路径 / AgentManager，main.go 直读），故只告警不删语义；
	// 真正的执行路径迁移（TaskRunner 切到 agent.Open）在 TaskRunner 接入阶段完成。
	//
	// 1) 显式配置的旧字段 → 弃用告警。
	//    注意用 v.InConfig（只认配置文件里的显式值）而非 v.IsSet——viper 把 SetDefault
	//    也算作"已设置"，IsSet 会把默认值误报为弃用。
	deprecatedACP := []string{
		"pieqi.acp.use_acp",
		"pieqi.acp.agent_type",
		"pieqi.acp.acp_spawn_command",
		"pieqi.acp.init_timeout",
		"pieqi.acp.idle_timeout",
	}
	for _, k := range deprecatedACP {
		if v.InConfig(k) {
			cfg.Deprecations = append(cfg.Deprecations,
				fmt.Sprintf("pieqi.acp.%s 已弃用，请迁移到 agents.claude / agents.qoder；当前旧语义仍生效",
					strings.TrimPrefix(k, "pieqi.acp.")))
		}
	}

	// 2) pieqi.auto_approve_tools 已删除语义：该字段从未被运行期消费（免审名单一直
	//    来自设置页的 auto_approve_l0/l1），默认值里的 delete 还属 L3、与硬边界矛盾。
	//    这里只告警不改行为——用户若指望它生效，必须知道去设置页改。
	if v.InConfig("pieqi.auto_approve_tools") {
		cfg.Deprecations = append(cfg.Deprecations,
			"pieqi.auto_approve_tools 已移除（它从未生效）：免审名单请在设置页用 auto_approve_l0 / auto_approve_l1 开关控制")
	}

	// pieqi.base_branch 已删除：主分支是仓库属性（GitHub 常 main、业务仓常 master），
	// 全局一项无法表达「每项目不同」。worktree 起点现按目标仓库现算
	// （origin/HEAD → main → master → HEAD），写了也不再生效。
	if v.InConfig("pieqi.base_branch") {
		cfg.Deprecations = append(cfg.Deprecations,
			"pieqi.base_branch 已删除（不再生效）：worktree 基准分支按每个仓库自动解析（origin/HEAD → main → master → HEAD）")
	}

	// 2b) pieqi.self_update_dir 已删除（2026-10-14 定案）：交付落点改由**约定推导**
	//     —— <config.yaml 所在目录>/build，见 cmd/pieqi 的 resolveStagingDir。
	//
	//     删除理由：它是**绝对路径配置项**，把环境耦合写进配置（换机器/换检出目录就得改），
	//     且配错的表现是静默失败（agent 只看到 staged:false，误以为功能坏了）。
	//     而"交付落点在哪"本可由启动**已必需的输入**（config.yaml 的位置）推出，
	//     所以既不需要配置项，也不需要环境变量。
	//
	//     ⚠️ 曾经的中间方案 PIEQI_STAGING_DIR 也已删除（同日）：它把一条本可推导的
	//     约定变成"每个启动脚本都得记得设"的旋钮，漏设即静默退化。
	//
	//     这里只告警不改行为：填了也不再生效（字段已不存在），用户必须知道落点变了。
	if v.InConfig("pieqi.self_update_dir") {
		cfg.Deprecations = append(cfg.Deprecations,
			"pieqi.self_update_dir 已删除（不再生效）：交付落点现由约定推导，"+
				"恒为 <config.yaml 所在目录>/build；既无配置项也无环境变量。"+
				"编译请用 `go build -o build/pieqi.new.exe ./cmd/pieqi`")
	}

	// 3) qoder 的旧字段（pieqi.acp.*）不再是"回填到 agents.qoder.acp"。
	//
	//    2026-10-22：agents.qoder 整节已删除 —— spawn 命令等已归 manifest
	//    （代码事实）。旧配置里的 acp_spawn_command 若真有机器相关差异
	//    （例如带 -m Qwen3.8-Flash），现在应写进**运行期设置**的
	//    agents.spawn_overrides.qoder，否则会被静默忽略。
	//
	//    这里刻意告警而不静默丢弃：一个还在生效的 spawn 参数突然失效，
	//    表现是"模型/启动参数莫名其妙变了"，那是最难查的一类问题。
	if legacy := cfg.Pieqi.ACP; legacy.AgentType == "qodercli" || len(legacy.SpawnCommand) > 0 {
		cfg.Deprecations = append(cfg.Deprecations,
			"pieqi.acp.* 的 qoder 配置已不再生效（agents.qoder 节已移除）；"+
				"如需保留自定义启动参数，请走宿主本机配置（agents.spawn_overrides；"+
				"不接受 API/运行期设置热改）")
	}

	// 4) M0-6（P5）：hook_tools 旧默认四项不含 PowerShell。Windows 上 agent 走
	//    PowerShell 工具时 PreToolUse hook 不会触发，bypassPermissions 下会直接放行。
	//    按**最终生效值**检查（配置文件与环境变量覆盖都覆盖）；显式配置仍按用户
	//    所写生效（不静默覆盖），但必须告警提示补上该工具。默认值已含该工具，
	//    不会误报。
	hasPS := false
	for _, t := range cfg.Pieqi.HookTools {
		if t == "PowerShell" {
			hasPS = true
			break
		}
	}
	if !hasPS {
		cfg.Deprecations = append(cfg.Deprecations,
			"pieqi.hook_tools 未包含 PowerShell（旧默认四项在 Windows 上会让 PowerShell 工具调用绕过 PreToolUse hook）；"+
				"当前配置保持不变，请自行加入 PowerShell")
	}

	// 5) M1-6 沙箱配置门：
	//    - on_failure 新配置不提供（禁止 fallback/静默降级）；未知值/fallback 加载期告警并忽略；
	//    - M5-6：sandbox.enabled=true 不再在加载期强制关闭；生产装配在启动前用 doctor 活探
	//      与 AuditStore/租约对账做 fail-closed 初始化（缺 provider/srt-win/探针失败即拒绝启动），
	//      绝不静默降级到非沙箱。默认仍为 false，非沙箱行为不变。
	if v.InConfig("sandbox.on_failure") || strings.TrimSpace(cfg.Sandbox.OnFailure) != "" {
		val := strings.TrimSpace(cfg.Sandbox.OnFailure)
		cfg.Deprecations = append(cfg.Deprecations,
			fmt.Sprintf("sandbox.on_failure=%q 已移除且不生效（新配置不提供 fallback 语义；失败 fail-closed，降级只能用户显式确认后走 Attempt+1），已忽略", val))
		cfg.Sandbox.OnFailure = ""
	}

	return &cfg, nil
}
