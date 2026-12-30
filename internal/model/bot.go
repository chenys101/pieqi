package model

import (
	"encoding/json"
	"time"
)

// BotRole 机器人角色。
//
// 特权归属于**绑定的飞书账号（人）**，机器人只是承载与转达者
// （见 docs/ui-design/IMPLEMENTATION-PLAN.md §4.2）：
// role=admin 表示这台机器人受理管理员特权命令（隧道 / API），
// member 收到特权命令一律回「无权操作」。
type BotRole string

const (
	BotRoleAdmin  BotRole = "admin"
	BotRoleMember BotRole = "member"
)

// Bot 一台 IM 机器人 —— pieqi 侧的一条绑定记录，而非飞书开放平台对象。
//
// 两个概念必须分开：
//   - **飞书应用**：开放平台对象（app_id / app_secret / 事件回调），存在于飞书侧
//     与本地凭据文件；
//   - **机器人**：本结构，引用某个渠道应用并承载本地属性（角色 / 预设提示词）。
//
// app_secret **不在本结构里** —— 它留在 per-bot 的凭据文件
// （~/.pieqi/bots/<id>.json，0600）中，由 internal/larkreg 读写，
// 永不进入 API 响应。
type Bot struct {
	ID         string        `json:"id"`          // 本地稳定 id（生成）
	Channel    Channel       `json:"channel"`     // lark / wecom / wechat —— 属性，不是分组
	Name       string        `json:"name"`        // 显示名，如 "飞书 · 管理员"
	Role       BotRole       `json:"role"`        // admin / member
	SysPrompt  string        `json:"sys_prompt"`  // 预设提示词（D2 的落点）
	AppID      string        `json:"app_id"`      // 渠道侧应用标识（可安全下发）
	ExecConfig BotExecConfig `json:"exec_config"` // 执行配置（AC-1.1 五键对象，永远下发）
	Disabled   bool          `json:"disabled"`    // 停用开关（39bcf023 F4.1；零值=启用，存量兼容）
	CreatedAt  time.Time     `json:"created_at"`  // 列表按此排序
}

// BotExecConfig 一台机器人的执行配置（AC-1.1 五键）。
//
// 值类型：Bot 永远带一个 exec_config 对象，五个键即使为空也显式下发、不省略键
// （存量 index.json 缺该对象时反序列化为零值＝「未配置」，兼容，无迁移脚本）。
// 密钥类字段（app_secret）仍只留在 per-bot 凭据文件，不进本结构、不进 API 响应。
type BotExecConfig struct {
	Agent               string   `json:"agent"`                // 用哪个 agent；空＝未配置（bot 入口拒绝建任务）
	Model               string   `json:"model"`                // 模型（空＝继承 agent 默认模型，intent U-3）
	ProjectPath         string   `json:"project_path"`         // agent 工作目录（绝对路径；空＝未配置）
	ConversationEnabled bool     `json:"conversation_enabled"` // 是否按 Conversation 续接多轮
	AllowedUsers        []string `json:"allowed_users"`        // 允许触发的飞书用户身份（默认拒绝，intent U-1）
	Sandbox             bool     `json:"sandbox"`              // 沙箱模式开关（D2 默认关；true 时 bot 任务写 SandboxMode）
	// MCPServers 绑定的 MCP server 列表（按 id 或 name 引用；显式下发，默认 []）。
	MCPServers []string `json:"mcp_servers"`
}

// MarshalJSON 保证 allowed_users / mcp_servers 永远是数组（nil → []）而非 null。
// 否则新建 / 存量 Bot 的 exec_config.allowed_users 会是 null，
// AC-1.1 的 `Array.isArray(...)` 判据不成立。值类型方法使 Bot 内嵌时同样生效。
func (c BotExecConfig) MarshalJSON() ([]byte, error) {
	type alias BotExecConfig
	a := alias(c)
	if a.AllowedUsers == nil {
		a.AllowedUsers = []string{}
	}
	if a.MCPServers == nil {
		a.MCPServers = []string{}
	}
	return json.Marshal(a)
}

// UnmarshalJSON 把空 mcp_servers 归一为 nil，保持存量记录（无该键）与
// 「显式空数组」在内存里等价（零回归：既有 reflect.DeepEqual 断言不受影响）。
func (c *BotExecConfig) UnmarshalJSON(data []byte) error {
	type alias BotExecConfig
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	if len(a.MCPServers) == 0 {
		a.MCPServers = nil
	}
	*c = BotExecConfig(a)
	return nil
}
