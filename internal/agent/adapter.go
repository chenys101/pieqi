// Package agent 定义统一的 AgentAdapter 抽象与 ACP/Print 双实现。
//
// Phase 2（ACP 迁移）引入：把 Phase 1 TaskRunner 里绑死 claude -p 的 agent 驱动部分
// 抽象成接口，让桥接层（AgentManager，M4）无感切换 ACP / claude -p 回退路径。
//
// 本文件（M1）只定义接口与 DTO；ACPAgent 实现在 acp.go，PrintAgent/AgentManager 留给 M4。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// ErrNotSupported 操作在当前 adapter 实现下不支持。
// 例：ACPAgent.InjectToolResult 返回它——ACP 路径下工具由 agent 自行执行并报 ToolCallUpdate，
// 客户端不注入 tool_result（仅 PrintAgent 回退路径需要写 stdin）。
var ErrNotSupported = errors.New("operation not supported by this agent adapter")

// ErrSessionNotFound 对端已不认该 session id（进程/stdio 可能仍活）。
// ACP 保活复用死 sid 的 prompt、以及冷启动 load/resume 撞 not found 时抬此哨兵；
// 调用方应 Close 僵尸适配器、清 ACPSessionID、开全新会话重跑（见 core.runACPTurn /
// ensureACPSession）。Print 路径的 ErrNoConversation 由 IsSessionNotFound 一并识别。
var ErrSessionNotFound = errors.New("agent: session not found")

// ErrPromptCancelled ACP session/prompt 以 stopReason=cancelled 正常返回。
// 不是传输错误：对端已收轮（stall/用户取消/内层 run abort）。调用方应清算未决
// permission wire，勿走「有产出 → soft-complete」把孤儿 pending 打成 approval unresolved。
var ErrPromptCancelled = errors.New("agent: prompt cancelled")

// PermissionEndedFunc 权限 RPC 结束回调（reqID）；cancelled=true 表示对端/ctx 取消，
// 客户端未收到 Approve/Deny。PermissionWire 用它摘掉 pending，避免 Prompt 先返回后假挂起。
type PermissionEndedFunc func(reqID string, cancelled bool)

// PermissionEndedNotifier 可选能力：adapter 在 RequestPermission 因 ctx/进程退出结束时通知。
// 未实现则 WirePermission 只靠超时/Resolve/Unwire 清理（旧 Claude 路径不受影响）。
type PermissionEndedNotifier interface {
	OnPermissionEnded(fn PermissionEndedFunc)
}

// IsSessionNotFound 统一识别「对端不认 sid」：
//   - errors.Is(..., ErrSessionNotFound)（ACP promptOnce 抬哨兵）
//   - errors.Is(..., ErrNoConversation)（Print --resume）
//   - Cursor JSON-RPC details："Session <uuid> not found"
//   - ACP load/resume 文案：含 "session"+"not found"
//   - "No conversation found"
//   - Cursor prompt 阶段的 "Internal error: session lost"（见下）
func IsSessionNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrSessionNotFound) || errors.Is(err, ErrNoConversation) {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "no conversation found") {
		return true
	}
	// Cursor 的 prompt 阶段不用 "not found"，而是
	// {"code":-32603,"message":"Internal error: session lost"}（2026-11-23 23:33/23:38
	// 实测两次）。语义与 not found 相同：对端已不认这个 sid，进程可能还活着。
	//
	// 这里必须识别：core.runACPTurn 的恢复分支（清 ACPSessionID → 全新会话重跑本轮）
	// 就挂在本函数上。漏掉它，任务会直接 failed，而用户看到的是"cursor 又断了"——
	// 一周内 5 次失败里有 2 次是这个原因。
	for _, p := range []string{
		"session lost", "session was lost", "session has been lost",
		"session expired", "session no longer exists",
	} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	// Cursor: {"data":{"details":"Session <uuid> not found"}}；load/resume: "session … not found"
	return strings.Contains(msg, "session") && strings.Contains(msg, "not found")
}

// 权限选项种类常量（对齐 acp.PermissionOptionKind）。
// ACP 协议用小写下划线串：allow_once / allow_always / reject_once / reject_always。
const (
	PermissionOptionAllowOnce    = "allow_once"
	PermissionOptionAllowAlways  = "allow_always"
	PermissionOptionRejectOnce   = "reject_once"
	PermissionOptionRejectAlways = "reject_always"
)

// MCPServer 一个 MCP（Model Context Protocol）服务器配置。
// ACPAgent.NewSession 内部转换为 acp.McpServer（Stdio/HTTP/SSE 传输），
// 这里只暴露最常用的 stdio 形态字段，避免接口层泄漏 SDK 类型。
type MCPServer struct {
	Name      string            `json:"name"`                // server 标识
	URL       string            `json:"url"`                 // stdio 时为启动命令（兼容旧形状）；http/sse 时为端点 URL
	Transport string            `json:"transport,omitempty"` // 可选显式传输：stdio | http | sse（空按 Command/URL 推断）
	Command   string            `json:"command,omitempty"`   // stdio 启动命令（优先于 URL）
	Args      []string          `json:"args,omitempty"`      // stdio 参数
	Env       map[string]string `json:"env,omitempty"`       // stdio 子进程环境（含身份透传）
}

// SessionConfig NewSession 的参数。
type SessionConfig struct {
	// Agent 期望的 agent 名（"claude" / "qoder"）。空 = 会话管理器的默认 agent。
	//
	// 多 agent 编排的选路点：新建任务时用户选的 agent 存在 Task.Agent 上，TaskRunner 在
	// Open 时透传到这里，AgentManager 据此选对应工厂（见 manager.agentFactory）。
	// 续问同样带该字段——会话属于哪个 agent，就该由哪个 agent 续，不能中途换。
	Agent string
	Cwd   string      // 工作目录（必须绝对路径，对应 acp.NewSessionRequest.Cwd）
	MCP   []MCPServer // 可选 MCP servers
	// ResumeFrom 非空时表示续问：复用已有会话上下文而非创建新会话。
	//   ACPAgent：优先 session/load（agent 在 Initialize 声明 LoadSession 能力时），
	//             否则 session/resume。会话丢失（IsSessionNotFound）由调用方清 sid 开新会话。
	//   PrintAgent：预填 printSession.realSessionID=ResumeFrom 且 ran=true，
	//               首次 SendPrompt 走 --resume <ResumeFrom>。若 claude 报 "No conversation found"，
	//               SendPrompt 返回 ErrNoConversation（IsSessionNotFound 覆盖；调用方回退新会话）。
	ResumeFrom string
	// TaskID 是拥有本会话的任务 id（空 = 非任务场景，如标题生成）。
	//
	// 它的唯一用途是**身份**：ACP 子进程启动时以 PIEQI_TASK_ID 注入环境变量，
	// 于是 agent 里跑的 shell 能把这个 id 带进它发起的 HTTP 请求（例如调
	// POST /api/admin/restart 时）。服务据此知道"是哪个会话在请求重启我"，
	// 从而在自重启后把它接回来（见 core.RestartJournal.InitiatorTaskID）。
	//
	// 为什么用环境变量而不是 HTTP 头/查询参数：
	//   - agent 无法可靠地知道自己的 taskID，除非服务告诉它；环境变量由服务
	//     在 spawn 时注入，agent 只是**继承**，不必理解 pieqi 的数据模型。
	//   - 头/参数由调用方任意填写，而这里的可信度恰恰来自"只有本进程 spawn 的
	//     子进程才拿得到"——天然不可伪造，不需要额外鉴权或校验。
	TaskID string
	// Model 打开会话时指定的模型（空 = 用 agent 自己的默认/pin）。
	//
	// 取值必须是 agent 下发的**不透明选择值**（ACP 的 SessionConfigValueId），例如 dsh 的
	// `["magpie","group/auto-deepseek-v4-1-flash"]` —— 从 GET /api/agents/{name}/models
	// 拿到后原样回传，**不要自己拼**（拼错的下场是建会话直接失败）。
	//
	// 只有支持外部指定模型的 agent（走 ACP `_meta.model` 那条扩展位的）认它；
	// 其余 agent 传了无人消费（原生 ACP agent 用 session/set_config_option，见 acp.go 的 applyModel）。
	// 服务端不做「值必须在清单里」的入参校验：校验要么触发一次探测（起 agent 进程，把
	// 请求拖到秒级），要么依赖可能过期的缓存 —— 错的取值会在建会话时**明确报错**，
	// 失败是响亮的，不会静默跑错。
	Model string
	// Mode 打开会话时指定的运行模式（ACP SessionModeId；空 = 沿用 agent 协商默认）。
	// 取值必须来自该会话 session/new 下发的 availableModes，原样回传。
	Mode string
	// Sandbox 是否沙箱模式（M2-2）。false 时传输层保持原 os.Environ() 行为不变。
	// true 时必须提供 SandboxEnv（由 internal/sandbox.BuildTaskEnv 构造的零继承白名单 env），
	// 缺失则 fail-closed（绝不回退继承宿主环境）。
	Sandbox bool
	// SandboxEnv 沙箱模式的完整子进程环境（仅 Sandbox=true 时使用）。
	SandboxEnv []string
	// SandboxFS 沙箱模式宿主代写服务（M2-9a/9d）；core/main 用 sandbox.TaskFilesystem 适配。
	// Sandbox=true 且 nil 时 WriteTextFile 等宿主代写 fail-closed（不回退裸写）。
	SandboxFS SandboxFileSystem
	// Attempt 是执行身份 (LogicalTaskID, Attempt) 的 Attempt 分量。
	// 0/缺省按 1 处理；沙箱传输用于绑定任务与校验客户端身份。
	Attempt int
}

// UsageInfo 一次上下文用量上报（映射 ACP 的 SessionUsageUpdate）。
//
// 语义是「**当前**上下文占用」，不是「本轮累计」：ACP 的 usage_update 在一轮内
// 可能随每条 assistant message 多次到达，每次都是当时的最新快照。故调用方应
// **覆盖**而非累加（见 core 的 usage wire）。
//
// Used/Size 由 agent 给出：Size=上下文窗口总量（tokens），Used=当前已占用。
// 两者由 agent 自己量（dsh 走 tokenMeter + contextWindow），pieqi 不做估算 ——
// 估出来的数与 agent 实际截断行为不一致，只会误导用户。
type UsageInfo struct {
	SessionID string
	Used      int
	Size      int
	// CostUSD 会话累计成本（可选；agent 不给时为 0，此时 UI 不应显示"$0.00"）。
	CostUSD float64
	// HasCost 区分"成本为 0"与"agent 没报成本"——CostUSD 是 float64，
	// 零值有歧义。只有它为 true 时 CostUSD 才有意义。
	HasCost bool
}

// UsageUpdateFunc 用量上报回调（可选能力；ACP 侧的 usage_update 触发）。
type UsageUpdateFunc func(u UsageInfo)

// UsageReporter 由能上报上下文用量的 adapter 实现（当前仅 ACP 系）。
//
// 与 TurnModelSetter 同样是**可选**能力：没实现就静默忽略，claude/print 路径
// 与全部测试替身不受影响。之所以不复用 EventTurnEnd（agent.EventTurnEnd /
// TurnInfo.Usage）：那条通道的语义是"**轮末**快照"，而 usage_update 是**轮内**
// 的多次过程量 —— 塞进轮末事件要么丢掉中间更新，要么把轮末事件发成多次，
// 两者都会让"本轮结束"这个信号失去意义。
type UsageReporter interface {
	// OnUsageUpdate 注册用量回调（传 nil 注销）。同 adapter 只保留最后一个回调。
	OnUsageUpdate(fn UsageUpdateFunc)
}

// GoalUpdateFunc goal 状态变化回调（可选能力；当前仅 claude 桥上报）。
//
// 参数 g 为 nil 表示 **goal 已被清除**（`/goal` 完成或用户取消），
// 不是"没有数据" —— 消费方必须靠这个区分来渲染"goal 结束"。
type GoalUpdateFunc func(g *GoalSnapshot)

// GoalReporter 由能上报 goal 状态的 adapter 实现。
//
// 为什么是可选接口（与 UsageReporter 同理）：dsh / qoder 的 goal 走**工具调用**
// （create_goal / update_goal 作为 tool_call 出现在事件流里），不需要这条通道；
// 只有 claude 的 goal 是 Stop hook 驱动的状态事件，必须单独接。
//
// 这条通道存在的判据：如果不上报，用户设了 `/goal <条件>` 之后
// **迭代次数、"为什么还没完成"、goal 是否已结束全部不可见** ——
// 桥会发 active_goal，但此前被丢弃（见 services/claude-sdk-bridge/src/session.js）。
type GoalReporter interface {
	// OnGoalUpdate 注册 goal 回调（传 nil 注销）。同 adapter 只保留最后一个回调。
	OnGoalUpdate(fn GoalUpdateFunc)
}

// ImageInput 一张随 prompt 一起发出的内联图片（映射 ACP 的 ContentBlock::Image）。
//
// Data 是**标准 base64**（不是 data URL，不带 `data:image/png;base64,` 前缀）：
//   - ACP 的 ImageContent.data 就是无前缀 base64；
//   - 带前缀会让对端把前缀也当数据解码，得到的字节数对不上、图片损坏。
//
// MimeType 必须是 image/png | image/jpeg | image/webp | image/gif（对端 agent
// 只认这四个，白名单在 internal/mediatype，另见 agent 侧的 IMAGE_MEDIA_TYPES）。
// 传别的会在 agent 侧报错。
type ImageInput struct {
	// Data 标准 base64 编码的图片字节。
	Data string
	// MimeType 图片 MIME 类型（小写，如 "image/png"）。
	MimeType string
}

// RichPromptSender 由支持「图文混合 prompt」的 adapter 实现（当前仅 ACP 系）。
//
// 与 TurnModelSetter / UsageReporter 同样是**可选**能力：没实现就回落纯文本
// （或由调用方明确拒绝），claude/print 路径与全部测试替身不受影响。
//
// 为什么不开在 AgentAdapter.SendPrompt 上加参数：SendPrompt 是通用接口，为它
// 加参会波及 claude/print 两个实现与全部测试替身（fakeAdapter 之类），而我们
// 要表达的恰恰是"只有某些 agent 能收图"。可选接口把这条边界写在类型里，
// 调用方用一次类型断言就能知道"这个 adapter 到底能不能收图"。
type RichPromptSender interface {
	// SendRichPrompt 发一轮带图（可 0 张）的 prompt，阻塞到该轮结束。
	// images 为空时语义等价于 SendPrompt（纯文本）。
	SendRichPrompt(ctx context.Context, sessionID, text string, images []ImageInput) error
}

// ImagePromptCapable 由能**声明**其图片入站能力的 adapter 实现（当前仅 ACP 系）。
//
// 与 RichPromptSender 分开是有意的：那个接口只说明"这个类型有发图的方法"，
// 而能不能真的发，取决于**对端**在 Initialize 里有没有声明 promptCapabilities.image。
// 混在一起会让调用方以为"实现了 RichPromptSender 就等于能发图"，然后在对端
// 不支持时拿到一个运行时错误（而不是提前隐藏入口）。
type ImagePromptCapable interface {
	// SupportsImagePrompt 对端是否声明了图片入站能力。未握手时返回 false
	// （保守侧：还没确认的能力一律当作没有）。
	SupportsImagePrompt() bool
}

// ImagePromptUnavailableReason 由"收不了图、但能说清为什么"的会话实现。
//
// 为什么需要它：同样一句"不支持图片"，用户能做的动作完全不同 ——
//   - 走了一次性回退（桥不可用 → claude -p）：这是**瞬时故障**，稍后重试就好；
//   - 对端本就不支持：只能换 agent 或去掉图。
//
// 分不清这两者时，用户会对着一个"重试就能好"的提示去做无用的排查（或反之）。
//
// 返回空串 = 没有额外可说的（调用方用通用文案）。
// 实现方只在**确实处于可解释的降级态**时返回非空，别把这里当成通用错误通道。
type ImagePromptUnavailableReason interface {
	ImagePromptUnavailableReason() string
}

// TurnModelSetter 由支持「按轮指定模型」的 adapter 实现（当前仅 ACP 系会话）。
//
// 与 ResumeID 一样是**可选**能力：没实现就忽略，其它 agent 不受影响。之所以不复用
// SendPrompt 的参数：模型是"这一轮用哪个"，而 SendPrompt 是通用接口，为它加参数会波及
// claude/print 等全部实现与测试替身；这里是 ACP 专有的增强，用可选接口把它圈住更稳。
type TurnModelSetter interface {
	// SetTurnModel 设定**下一轮** prompt 要用的模型（空串 = 不改，沿用会话当前路由）。
	SetTurnModel(model string)
}

// PermissionOption 一个权限选项（映射 acp.PermissionOption）。
type PermissionOption struct {
	ID   string // ACP optionId（Approve 时按它选中）
	Name string // 人类可读名
	Kind string // PermissionOptionAllowOnce / AllowAlways / RejectOnce / RejectAlways
}

// PermissionRequest 权限请求 DTO（映射 acp.RequestPermissionRequest）。
// ReqID 为本适配器生成的请求标识，调用方用它定位 Approve/Deny。
// 通常取自 ToolCallID；为空时 ACPAgent 生成 uuid。
type PermissionRequest struct {
	ReqID      string          // 适配器生成的请求 ID（基于 ToolCallID 或 uuid）
	SessionID  string          // ACP sessionId
	ToolCallID string          // ACP toolCallId
	ToolTitle  string          // 人类可读标题
	ToolKind   string          // 工具类别（可选）
	Status     string          // 工具当前状态（可选）
	RawInput   json.RawMessage // 工具原始入参（可选）
	// CanonicalOp 规范化操作（M1-2 Resolver 填写；如 shell.exec / fs.read / fs.write / mcp.call）。
	CanonicalOp string
	// Resources 解析出的资源列表（M1-2；路径/命令/URL 等，均从 RawInput 重新规范化得出）。
	Resources []string
	// ParserVersion 命中 parser 的版本（M1-2；未注册/解析失败也有值）。
	ParserVersion string
	// Unclassified 分类器无法可靠分类（M1-2）：默认人工审批，不得自动放行。
	Unclassified bool
	// ContentText 取自 toolCall.content 里的文本块（ACP switch_mode 常把方案正文放这里）。
	// 空 = 没有文本 content；审批摘要优先用它（见 core.buildPermSummary）。
	ContentText string
	Options     []PermissionOption
}

// ModeOption 会话可选运行模式（映射 ACP SessionMode）。
//
// JSON tag 必须小写：GET /api/agents 的 modes 与前端 ModeOptionDto 对齐；
// 缺 tag 会序列化成 ID/Name，前端读 id/name 恒为空 → ModePicker 显示「模式」空壳。
type ModeOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ModeState 会话当前模式 + 可选清单（session/new 或 current_mode_update 后）。
type ModeState struct {
	CurrentID string
	Available []ModeOption
}

// PlanEntry 执行计划条目（映射 ACP PlanEntry）。
type PlanEntry struct {
	Content  string
	Priority string // high / medium / low
	Status   string // pending / in_progress / completed
}

// PlanUpdate 一次完整 plan 替换（协议：每次带全量 entries）。
type PlanUpdate struct {
	SessionID string
	Entries   []PlanEntry
}

// ModeUpdate agent 主动切换模式（session/update current_mode_update）。
type ModeUpdate struct {
	SessionID string
	ModeID    string
}

// PlanUpdateFunc ACP plan 推送回调。
type PlanUpdateFunc func(update PlanUpdate)

// ModeUpdateFunc ACP current_mode_update 回调。
type ModeUpdateFunc func(update ModeUpdate)

// ModeProvider 由支持会话模式的 adapter 实现（当前仅 ACP）。
//
// Modes() 返回最近一次协商/更新后的清单与当前 id；无 mode 能力时 Available 为空。
type ModeProvider interface {
	Modes() ModeState
}

// ModeSetter 由支持 session/set_mode 的 adapter 实现。
type ModeSetter interface {
	// SetMode 把会话切到 modeID（必须是 Modes().Available 之一）。
	SetMode(ctx context.Context, modeID string) error
}

// PlanReporter / ModeReporter 可选回调注册（未实现 = 该传输不推 plan/mode）。
type PlanReporter interface {
	OnPlanUpdate(fn PlanUpdateFunc)
}

type ModeReporter interface {
	OnModeUpdate(fn ModeUpdateFunc)
}

// Command 取该请求对应的 shell 命令原文；取不到返回空串。
//
// 供审批侧（风险分级/只读降级）与测试读取命令。取不到（无入参、非 JSON、
// 无 command 字段）一律返回空串 —— 语义是"没有可信的命令文本"，
// 调用方必须据此走保守判级，**不要**当作"这条命令无副作用"。
func (r PermissionRequest) Command() string { return commandFromRawInput(r.RawInput) }

// PermissionResponse 审批响应。
// 对齐 ACP RequestPermissionOutcome 的两种变体：
//   - Selected=true  → outcome=selected，OptionID 为选中的 optionId
//   - Selected=false → outcome=cancelled（取消该轮 prompt turn 的所有待审批）
type PermissionResponse struct {
	Selected bool   // true=选中某 Option（Selected），false=取消（Cancelled）
	OptionID string // Selected=true 时的 optionId
}

// ContentDelta 内容增量 DTO。
// 承载 ACP SessionUpdate 的 AgentMessageChunk（IsThought=false）/ AgentThoughtChunk（IsThought=true）文本。
// M2 落地：增量 → EventBus → WS → 前端逐字追加，替换 Phase 1 整块 EventText。
type ContentDelta struct {
	SessionID string
	Text      string // 增量文本
	IsThought bool   // true=思考过程，false=回答正文
}

// ToolCallUpdateInfo 工具调用更新 DTO。
// 承载 ACP SessionUpdate 的 ToolCall（新建，IsNew=true）/ ToolCallUpdate（状态变更，IsNew=false）。
// M3 落地：映射为 Phase 1 的 EventToolUse / EventToolResult。
type ToolCallUpdateInfo struct {
	SessionID  string
	ToolCallID string
	Title      string
	Status     string // pending / in_progress / completed / failed
	Kind       string
	IsNew      bool // true=ToolCall（新开始），false=ToolCallUpdate（状态变更）

	// RawInput 工具入参（取自 ACP RawInput）。
	// 映射到 EventToolUse.Input（原样 JSON）；为空时 nil。
	RawInput json.RawMessage
	// RawOutput 工具输出（取自 ACP RawOutput）。
	// 映射到 EventToolResult.Result（转 string）；为空时 nil。
	RawOutput json.RawMessage

	// Images 这次更新里**可以给人看**的图片（取自 ACP ToolCall/ToolCallUpdate 的
	// Content 里的 image 块）。
	//
	// ⚠️ 与 RawOutput 是两条**完全不同的**通道，别合并：
	//   - RawOutput 是"模型看到的工具结果"，ACP 在**所有改文件的工具**上都会带 diff；
	//   - Images 是"人看到的图片"，本轮只用于 read_image —— 模型只能通过工具结果里的
	//     原生图像块看它，而那部分根本走不到 pieqi。
	// 只有工具名是读图类（见 acpImageToolNames）时才填充，其余工具即便 Content 里有图
	// 也**不收**：任意 Bash 都能在输出里塞图片块，白名单是唯一的判据。
	Images []ImageInput
}

// ContentDeltaFunc 内容增量回调（M2 落地：WS 逐字）。
type ContentDeltaFunc func(delta ContentDelta)

// PermissionRequestFunc 权限请求回调（M3 落地：IM/PWA 审批卡片）。
//
// 仅作"通知"用：实现应把 req 推送给 IM/PWA 后立即返回，不要在此阻塞等待用户决策——
// 用户决策经桥接层调用 Approve/Deny 投递，适配器内部阻塞在 pending channel 上等响应。
// 未注册回调时 ACPAgent 默认自动放行首个 allow 选项（M1 端到端文本测试用）。
type PermissionRequestFunc func(req PermissionRequest)

// ToolCallUpdateFunc 工具调用更新回调（M3 落地：EventToolUse/EventToolResult）。
type ToolCallUpdateFunc func(update ToolCallUpdateInfo)

// AgentAdapter 统一 agent 抽象。
//
// ACPAgent（acp.go，M1）与 PrintAgent（print.go，M4）双实现接口对齐。
// 桥接层（AgentManager，M4）只依赖本接口，底层 ACP / claude -p 切换对调用方无感。
//
// 方法语义对齐 spec：NewSession / SendPrompt / OnContentDelta / OnPermissionRequest /
// Approve / Deny / InjectToolResult / Cancel；额外加 Close / Done 承载进程生命周期
// （对应 Phase 1 TaskRunner.liveProc 的 done channel / cancel 语义）。
type AgentAdapter interface {
	// NewSession 创建会话，返回 sessionID（ACP sessionId / PrintAgent 的 claude session id）。
	NewSession(ctx context.Context, cfg SessionConfig) (sessionID string, err error)

	// RealSessionID 返回会话的真实 session ID（用于持久化与续问）。
	//   ACPAgent：与 sessionID 相同（ACP sessionId 即真实协议资源 ID）。
	//   PrintAgent：返回 system init 报告的真实 claude session ID（首次 SendPrompt 后才有；
	//               之前返回 sessionID 本身）。NewSession 时若 ResumeFrom 非空，返回 ResumeFrom。
	RealSessionID(sessionID string) string

	// SendPrompt 发送一轮 prompt，阻塞到该轮结束
	// （ACP 等 PromptResponse；PrintAgent 等 claude 进程退出）。
	SendPrompt(ctx context.Context, sessionID, prompt string) error

	// OnContentDelta 注册内容增量回调（真流式；M2 落地 WS 逐字）。
	OnContentDelta(fn ContentDeltaFunc)

	// OnPermissionRequest 注册权限请求回调（M3 落地 IM/PWA 审批卡片）。
	// 未注册时 ACPAgent 默认自动放行首个 allow 选项（M1 端到端文本测试用）。
	OnPermissionRequest(fn PermissionRequestFunc)

	// OnToolCallUpdate 注册工具调用更新回调（M3 落地 EventToolUse/EventToolResult）。
	OnToolCallUpdate(fn ToolCallUpdateFunc)

	// Approve 批准权限请求（按 ReqID + 选中 OptionID）。
	// 唤醒对应的 OnPermissionRequest 回调返回 Selected。
	Approve(ctx context.Context, reqID, optionID string) error

	// Deny 拒绝权限请求（按 ReqID）。
	// 映射为选中 reject 选项；若无 reject 选项则返回 Cancelled。
	Deny(ctx context.Context, reqID string) error

	// RespondPermission 对权限请求给出中性审批响应。
	// allow=true 等价 Approve(reqID, optionID)；allow=false 等价 Deny(reqID)。
	// 未找到 ReqID（已超时/取消/不存在）返回错误。
	RespondPermission(ctx context.Context, reqID string, allow bool, optionID string) error

	// InjectToolResult 注入工具结果。
	// PrintAgent 路径：写 stream-json user 消息到 claude stdin（Phase 1 buildStreamUserMessage 语义）。
	// ACP 路径：不支持（agent 自行执行工具并报 ToolCallUpdate），返回 ErrNotSupported。
	InjectToolResult(ctx context.Context, sessionID, toolCallID string, result string, isError bool) error

	// Cancel 取消正在进行的 prompt turn。
	// ACP：发 session/cancel 通知；PrintAgent：杀 claude 进程。
	Cancel(ctx context.Context, sessionID string) error

	// Close 关闭 adapter：关闭会话、杀进程、清理资源。幂等。
	Close(ctx context.Context) error

	// Done 返回一个 channel，在 agent 进程退出 / 连接断开时关闭
	// （对应 Phase 1 TaskRunner.liveProc.done）。
	Done() <-chan struct{}
}
