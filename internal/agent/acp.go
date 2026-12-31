package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pieqi/internal/agent/transport"
	"pieqi/internal/config"
	"pieqi/internal/mediatype"

	"github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ACPAgent 基于 acp-go-sdk 的 ACP 协议适配器（M1 内核）。
//
// spawn 一个 ACP agent 进程（Claude Code 经 npx 官方 TS 适配器；其他 agent 经各自 --acp），
// 完成 capabilities handshake（acp.ProtocolVersionNumber=1），用 JSON-RPC over stdio 管理会话生命周期。
//
// SDK 真实 API 映射（spec 描述 → acp-go-sdk v0.13.5 实现，以 SDK 为准）：
//   - NewSession        → (*acp.ClientSideConnection).NewSession(acp.NewSessionRequest{Cwd, McpServers})
//   - SendPrompt        → (*acp.ClientSideConnection).Prompt(acp.PromptRequest{SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(...)}})
//     Prompt 阻塞到 agent 结束该轮（返回 acp.PromptResponse{StopReason}），
//     期间 agent 推送的 SessionUpdate 经本实现的 acp.Client.SessionUpdate 回调到达。
//   - OnContentDelta    → 由 acp.Client.SessionUpdate 触发：u.AgentMessageChunk.Content.Text（回答）/ u.AgentThoughtChunk.Content.Text（思考）
//   - OnPermissionRequest → 由 acp.Client.RequestPermission 触发（M3 启用；M1 无回调时自动放行）
//   - Approve/Deny      → 投递到 pendingPerms[reqID] channel，唤醒 RequestPermission 返回
//     （映射 acp.NewRequestPermissionOutcomeSelected / NewRequestPermissionOutcomeCancelled）
//   - InjectToolResult  → ACP 不支持（agent 自行执行工具并报 ToolCallUpdate），返回 ErrNotSupported
//   - Cancel            → (*acp.ClientSideConnection).Cancel(acp.CancelNotification{SessionId})
//   - Close             → (*acp.ClientSideConnection).CloseSession（best-effort）+ cmd.Process.Kill
//   - Done              → (*acp.ClientSideConnection).Done()（连接断开时关闭）+ cmd.Wait()，合并到单一 channel
//
// 注：spec 提到 "SessionUpdate 回调" 与 "RequestPermission 回调"——SDK 把它们建模为
// acp.Client 接口的方法（agent→client 方向的 JSON-RPC 请求/通知），由本结构实现。
type ACPAgent struct {
	cfg     config.ACPConfig
	logger  *zap.Logger
	cmdName string
	cmdArgs []string

	// taskID 是拥有本会话的任务 id（SessionConfig.TaskID 存入）。
	// spawn 时以 PIEQI_TASK_ID 注入子进程环境，供 agent 内 shell 标识自身来源；
	// 空值表示非任务场景，此时不注入。见 SessionConfig.TaskID 的说明。
	taskID string
	// attempt 是规范化后的执行 Attempt（0/缺省按 1），供沙箱传输绑定任务身份。
	attempt int

	// sandbox/sandboxEnv 沙箱模式（M2-2）：true 时子进程环境完全使用 sandboxEnv
	// （由 internal/sandbox.BuildTaskEnv 构造的零继承白名单 env），绝不继承宿主 env；
	// false 时保持原 os.Environ() 行为。
	sandbox    bool
	sandboxEnv []string

	// mcpMu/lastMCPFilter 最近一次 NewSession 的 MCP 过滤结果（allowed/rejected+原因）。
	// 沙箱模式仅 stdio 放行；非沙箱保持现状全部放行。供能力/诊断读取。
	mcpMu         sync.Mutex
	lastMCPFilter MCPFilterResult

	// workDir 是子进程的工作目录（= 任务的项目/worktree 目录），
	// 在 NewSession 里于 spawn 之前落定，Start 时作为 cmd.Dir。
	//
	// 为什么必须设它（2026-10-07 修的 bug）：dsh 的沙箱配置是
	// `workspaceRoot: !!js process.cwd()` —— 它把**自己的 cwd** 当作"工作区"，
	// 工作区内的写入不需要审批、工作区外的要。而 pieqi 自身跑在 `~/.pieqi/bin`
	// （工作区之外，见「坑 5」），若不显式设 cmd.Dir，dsh 会**继承那个 cwd**，
	// 于是"工作区"变成了 ~/.pieqi/bin —— 结果 agent 在项目目录里
	// `go build`、`npm run build`、写文件全被当成越界，每次都要人工审批。
	//
	// 设成项目目录后：项目内自由读写，项目外（别的盘、~/.pieqi 等）照旧审批，
	// 沙箱边界仍然有效 —— 修的是"工作区指错了"，不是放宽限制。
	//
	// 多项目天然正确：AgentManager 按任务建会话，每个会话一个 ACPAgent 实例，
	// workDir 各随其任务的项目走（换任务即换工作区）。
	workDir string

	// sandboxFS 沙箱模式宿主代写服务（M2-9a/9d）；nil 且 sandbox=true 时写入 fail-closed。
	sandboxFS SandboxFileSystem

	// binPath 是实际 exec 的路径：由 cmdName 经 spawnNameResolver 解析而来
	// （裸名补查常见安装落点，见 resolveSpawnName）。解析不到时等于 cmdName，
	// 让 exec 报出标准错误。cmdName 保持"配置里写的原样"，供诊断/测试断言。
	binPath string

	// tr 是 agent 传输（本地 stdio 或沙箱 Named Pipe）；Start 后填充，Start 之前为 nil。
	tr transport.Transport
	// transportFactory 创建传输；nil 时使用 transport.LocalFactory（非沙箱默认）。
	transportFactory transport.Factory
	conn             acpConn
	done             chan struct{} // 进程退出或连接断开时关闭（Done() 返回它）

	// lifeCtx/lifeCancel：agent 进程的**自持**生命周期 ctx（构造时 WithCancel(Background)，
	// Close 时 cancel）。spawn 只绑它、不绑调用方的 per-turn ctx —— 调用方 ctx 在轮末即被
	// cancel（TaskRunner.runACP 的 defer cancel()），若绑它，跨轮保活（runACPTurn keepAlive=true）
	// 会在轮末被 exec.CommandContext 顺手杀掉 agent 进程，下一轮续问写向已关闭的 stdin
	// 直接失败（"write |1: file already closed"）。进程终止统一由 Close 负责（优雅 EOF →
	// 超时强杀 → lifeCancel 兜底），与调用方 turn 边界解耦。
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	// agentCaps 握手时 agent 声明的能力（Initialize 后填充）。NewSession 据此决定
	// 续问走 session/load（LoadSession=true）还是 session/resume。
	agentCaps acp.AgentCapabilities

	// turnMu/turnModel 是**本轮**要用的模型（"发提示词时选"那条路）。
	//
	// 与 SessionConfig.Model（会话首轮，建会话时定一次）分开：这个每轮都能换。取值同样是
	// agent 下发的不透明选择值，原样放进 ACP prompt 请求的 _meta，由 agent 侧解析并落到该轮。
	// 空串 = 不改，沿用会话当前路由（此时不往 _meta 写 model 键）。
	turnMu    sync.Mutex
	turnModel string

	// catalogMu/modelCatalog/catalogSrc 是 agent 最近一次建/续会话时下发的可选模型清单，
	// 以及**它是从哪条通道读到的**。
	//
	// 两条通道：标准 configOptions（原生 agent，如 qodercli / 官方 dsh-acp）与
	// _meta["pieqi/configOptions"]（兜底通道；曾用于一份已弃用的本地 dsh-acp fork，
	// 见 docs/adr/0011）。catalogSrc 不只是描述，
	// 它决定**写**回哪条通道 —— 标准用 session/set_config_option，_meta 用请求的
	// _meta.model。判据与理由见 model_catalog.go 的 catalogSource。
	// 用途：GET /api/agents/:name/models 的一次性探测（见 model_catalog.go）。
	catalogMu    sync.Mutex
	modelCatalog ModelCatalog
	catalogSrc   catalogSource

	startOnce sync.Once
	startErr  error
	started   bool

	// bootstrap 预置期 Bootstrap 隔离模式（I8，Prepared Lease 专用）：true 时只保留握手级
	// 交互，拒绝 prompt / 权限请求 / 宿主 fs 代读写，并丢弃 session/update 事件；
	// 认领提交后由 SetBootstrapMode(false) 解除。见 BootstrapModeSetter。
	bootstrap atomic.Bool

	// 回调（OnXxx 注册；并发读用 mu 保护）
	cbMu        sync.RWMutex
	onDelta     ContentDeltaFunc
	onPerm      PermissionRequestFunc
	onPermEnded PermissionEndedFunc
	onToolCall  ToolCallUpdateFunc
	onUsage     UsageUpdateFunc
	onPlan      PlanUpdateFunc
	onMode      ModeUpdateFunc

	// modeMu/modeState：最近一次协商或 current_mode_update 后的模式状态。
	// 供 ModeProvider.Modes / 用户 ModePicker / applyMode 校验。
	modeMu    sync.RWMutex
	modeState ModeState
	// lastSessionID 最近一次 NewSession/Load/Resume 成功的 ACP sessionId。
	// SetMode 需要它（ModeSetter 接口不带 session 参数）；一任务一 adapter，至多一个。
	lastSessionID string

	// pendingModeAfterExt：cursor/* 扩展应答写回前排队的 set_mode。
	// create_plan 若在 cursorExtBridge.Read/tryIntercept 栈内同步 SetSessionMode，
	// 会占用 stdout 读路径等 set_mode 回包 → 死锁（会话 384e5205 卡在 Create Plan）。
	// 流程：扩展处理只 queue → tryIntercept 写完 JSON-RPC result 再 flush（异步 applyMode）。
	pendingModeMu       sync.Mutex
	pendingModeAfterExt *pendingModeSwitch

	// cursorTodos / cursorTodoMu：Cursor cursor/update_todos 的 merge 基线。
	// 标准 ACP Plan 是整表替换；Cursor 的 merge=true 要靠客户端记得上一份。
	cursorTodoMu sync.Mutex
	cursorTodos  []cursorTodo

	// 权限请求挂起表：reqID -> chan PermissionResponse。
	// RequestPermission 注册并阻塞等；Approve/Deny 投递响应后唤醒。
	permMu       sync.Mutex
	pendingPerms map[string]chan PermissionResponse

	// toolInputs 是 toolCallId -> 工具入参（RawInput）的记忆表，专为**审批时补齐命令原文**。
	//
	// 为什么需要它：审批判定要读**工具名**与**命令原文**，但 dsh 的
	// RequestPermission **两者都不带**（实测 title/kind/rawInput 全空）；
	// 而它在 session/update 里发过 tool_call 的 title（= 工具名，如 "pwsh"）
	// 与 rawInput（含 command），两边用同一个 toolCallId 关联。
	//
	// ⚠️ 工具名（title）与命令原文（rawInput）**必须一起缓存**：
	// 分级链的第一道门 applyToolKindFix 是**按工具名**查表的
	// （pwsh → execute），拿不到名字就整条链失效 —— 实测 2026-10-07 15:03
	// 我自己那两条 `git add; git commit`（本该 L1 免审）就是因为 title 为空
	// 而落到 L2 弹卡的。
	//
	// ⚠️ **顺序不保证，必须等**（2026-10-07 实测修正，见 toolInputWait 注释）：
	// dsh 侧确实在发 requestPermission 前 `await drainUpdates()`，acp-go-sdk 也确实有
	// "通知屏障"（响应带 notificationWatermark，调用方等它排空）—— 但这两条保证的都是
	// **协议线上的顺序**（dsh 先发完 update 再发请求），**不等于 pieqi 侧两个回调的
	// 处理完成顺序**：SessionUpdate（写索引）与 RequestPermission（读索引）在 pieqi
	// 内部是并发的。实测本会话 12:39:37 那次 push 的审批就**跑赢了**它自己的 tool_call
	// （tool_use 事件 seq 1661 确实存在、command 也在，但审批那一刻索引还是空的）。
	// ⇒ 读索引必须带**有界等待**，见 toolInputWait。
	//
	// 增长边界：一个会话内的工具调用量级是百~千（实测最大任务 1347 条），
	// 每条几十字节~几KB，随会话销毁一并释放（见 Close），不做逐出。
	toolInputsMu sync.Mutex
	toolInputs   map[string]toolCallMemo
	// toolInputCond 在写入新入参时广播，唤醒正在等待该 id 的审批方。
	// 与 toolInputs 共用 toolInputsMu（sync.Cond 的约定：等待与判定在同一把锁下）。
	toolInputCond *sync.Cond

	// closeOnce 守护 Close 的幂等；doneOnce 守护 a.done 的关闭。
	// 两者分离，避免 Close 内调 markDone 时重入同一个 Once 导致死锁。
	closeOnce sync.Once
	doneOnce  sync.Once
}

// 编译期断言：ACPAgent 同时实现 AgentAdapter 与 acp.Client。
var (
	_ AgentAdapter = (*ACPAgent)(nil)
	_ acp.Client   = (*ACPAgent)(nil)
)

// acpConn 抽象 ACP 客户端连接（*acp.ClientSideConnection 的方法子集），让 ACPAgent.NewSession
// 的 load/resume 路径可单测：生产由 *acp.ClientSideConnection 实现，测试注入 fake。
// 仅收录 ACPAgent 实际调用的方法（Initialize/NewSession/LoadSession/ResumeSession/
// SetSessionConfigOption/Prompt/Cancel/CloseSession/Done/SetLogger）。
type acpConn interface {
	Initialize(ctx context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error)
	NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error)
	LoadSession(ctx context.Context, params acp.LoadSessionRequest) (acp.LoadSessionResponse, error)
	ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error)
	// SetSessionConfigOption 是标准通道下"切模型"的手段（原生 agent，如 qodercli / 官方 dsh-acp）。
	// _meta 通道的 agent 隐藏了 configOptions，调它会抛错，故只对 catalogStandard 使用。
	SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error)
	SetSessionMode(ctx context.Context, params acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error)
	Prompt(ctx context.Context, params acp.PromptRequest) (acp.PromptResponse, error)
	Cancel(ctx context.Context, params acp.CancelNotification) error
	CloseSession(ctx context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error)
	Done() <-chan struct{}
	SetLogger(l *slog.Logger)
}

// 编译期断言：*acp.ClientSideConnection 满足 acpConn（生产路径）。
var _ acpConn = (*acp.ClientSideConnection)(nil)

// NewACPAgent 创建一个未启动的 ACPAgent。
// 仅做配置解析与 spawn 命令构建；不 spawn 进程，可安全用于测试 spawn 参数等。
// 调用 Start（或首个 NewSession 触发 ensureStarted）后才 spawn 进程与握手。
func NewACPAgent(cfg config.ACPConfig, logger *zap.Logger, factories ...transport.Factory) *ACPAgent {
	if logger == nil {
		logger = zap.NewNop()
	}
	if cfg.InitTimeout <= 0 {
		cfg.InitTimeout = 30 * time.Second
	}
	factory := transport.Factory(transport.LocalFactory)
	if len(factories) > 0 && factories[0] != nil {
		factory = factories[0]
	}
	name, args := buildSpawnCommand(cfg)
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &ACPAgent{
		cfg:              cfg,
		logger:           logger,
		cmdName:          name,
		cmdArgs:          args,
		binPath:          spawnNameResolver(name),
		done:             make(chan struct{}),
		pendingPerms:     make(map[string]chan PermissionResponse),
		toolInputs:       make(map[string]toolCallMemo),
		lifeCtx:          lifeCtx,
		lifeCancel:       lifeCancel,
		transportFactory: factory,
	}
}

// buildStartEnv 构造 ACP 子进程环境。
// 沙箱模式（M2-2）：必须提供由 internal/sandbox.BuildTaskEnv 构造的白名单 env，
// 零继承宿主环境；缺失 fail-closed。非沙箱保持原 os.Environ() 行为不变。
func (a *ACPAgent) buildStartEnv() ([]string, error) {
	if a.sandbox {
		if len(a.sandboxEnv) == 0 {
			return nil, fmt.Errorf("acp: sandbox mode requires sandbox env (agent_type=%q)", a.cfg.AgentType)
		}
		return append([]string(nil), a.sandboxEnv...), nil
	}
	// 把"我是替哪个任务在跑"注入子进程环境。这不是可选装饰：agent 里执行的
	// shell 正是靠读它才能在自己发起的 HTTP 请求里带上 taskId（当前唯一消费者
	// 是 POST /api/admin/restart —— 服务要据此知道该把哪个会话接回来）。
	// 见 SessionConfig.TaskID 的完整理由。空值不注入，保持环境干净。
	env := os.Environ()
	if a.taskID != "" {
		env = append(env, "PIEQI_TASK_ID="+a.taskID)
	}
	// Cursor：把本机已有的 CURSOR_API_KEY / CURSOR_AUTH_TOKEN 传给子进程
	// （有才注入）。不要依赖交互式浏览器登录在 pieqi 子进程里完成。
	if isCursorACP(a.cfg) {
		env = appendCursorEnv(env)
	}
	return env, nil
}

// initToolInputCond 惰性初始化条件变量（需在 toolInputsMu 上）。
//
// 惰性而非构造器里直接建：NewACPAgent 的返回值字面量里加不上
// sync.NewCond(&a.toolInputsMu)（自引用），且单测会直接 new(ACPAgent) 绕开构造器。
func (a *ACPAgent) initToolInputCond() {
	if a.toolInputCond == nil {
		a.toolInputCond = sync.NewCond(&a.toolInputsMu)
	}
}

// acpWorkDir 校验并返回可用的子进程工作目录；不可用时返回空串（由调用方跳过 cmd.Dir）。
//
// 返回空串的两种情况，都**不能**设 cmd.Dir：
//   - 未配置（非任务场景，如标题生成）；
//   - 目录不存在或不是目录 —— exec.Cmd 对不存在的 Dir 会在 Start 时报错
//     （"chdir ...: no such file or directory"），那会让整个会话起不来。
//     这里宁可不设（退回继承 pieqi 的 cwd、即旧行为），也不要让 spawn 失败。
func acpWorkDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}

// buildSpawnCommand 由 ACPConfig 推导 spawn 命令分词。
// cfg.SpawnCommand 非空则优先用它；否则按 AgentType 取默认。
func buildSpawnCommand(cfg config.ACPConfig) (string, []string) {
	name, args := defaultSpawnCommand(cfg.AgentType)
	explicit := len(cfg.SpawnCommand) > 0
	if explicit {
		name, args = cfg.SpawnCommand[0], cfg.SpawnCommand[1:]
	}
	// npm shim → node 直启（原因与判据见 nodeCLIAgent）。claude-code 那条改写会决定
	// 「用哪个包的入口」，用户既然显式写了命令就绝不替他换包，因此只在默认路径上改写；
	// dsh 的命令名对应的包是固定的，显式写法（如 [dsh,--profile,acp]）同样安全改写。
	if entryRel, keepArgs, ok := nodeCLIAgent(cfg.AgentType, name); ok && (keepArgs || !explicit) {
		// 命中已安装的全局入口就绕开 shim；找不到才按原命令走（Unix 上 npx / 全局 bin 正常）。
		// config 无需写绝对路径。
		if entry, ok := nodeCLIResolver(entryRel); ok {
			if keepArgs {
				return "node", append([]string{entry}, args...)
			}
			return "node", []string{entry}
		}
	}
	return name, args
}

// nodeCLIAgent 判断「这个 spawn 命令名其实是 npm 发的 shim，应该换成 node 直启入口」。
// keepArgs=true 时原参数要保留（dsh 的 --profile acp、codebuddy 的 --acp 都是真参数）；
// false 时整段丢弃（claude-code 的 `-y @scope/pkg@latest` 是 npx 的包选择器，对 node 直启无意义）。
func nodeCLIAgent(agentType, name string) (entryRel string, keepArgs bool, ok bool) {
	switch {
	case agentType == "claude-code" && name == "npx":
		return filepath.Join("@agentclientprotocol", "claude-agent-acp", "dist", "index.js"), false, true
	case name == "dsh":
		return filepath.Join("@deepseek-ai", "dsh", "lib", "bin.js"), true, true
	case agentType == "codebuddy" && name == "codebuddy":
		return filepath.Join("@tencent-ai", "codebuddy-code", "bin", "codebuddy"), true, true
	}
	return "", false, false
}

// nodeCLIResolver 定位 npm 全局入口的可覆盖钩子（测试注入用）；生产默认 resolveNodeCLI。
var nodeCLIResolver = resolveNodeCLI

// resolveNodeCLI 在若干 node_modules 根下找 entryRel 指向的入口文件，返回绝对路径
// （不依赖进程 cwd 之外的配置）。候选顺序：项目本地 node_modules →
// %APPDATA%\npm\node_modules（Windows 上 npm 的默认 prefix）→
// node 可执行文件同级 node_modules → Unix 系统 prefix。
//
// 第 3 项不是凑数：托管式 node（volta / scoop / 自定义 prefix）把全局包装在 node
// 自己的目录旁边，%APPDATA%\npm 压根不存在（本机实测就是这种形态）。
func resolveNodeCLI(entryRel string) (string, bool) {
	var roots []string
	if cwd, err := os.Getwd(); err == nil {
		roots = append(roots, filepath.Join(cwd, "node_modules"))
	}
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		roots = append(roots, filepath.Join(appdata, "npm", "node_modules"))
	}
	if nodePath, err := exec.LookPath("node"); err == nil {
		roots = append(roots, filepath.Join(filepath.Dir(nodePath), "node_modules"))
	}
	roots = append(roots, "/usr/local/lib/node_modules", "/usr/lib/node_modules")
	for _, r := range roots {
		abs, err := filepath.Abs(filepath.Join(r, entryRel))
		if err != nil {
			continue
		}
		if st, err := os.Stat(abs); err == nil && !st.IsDir() {
			// 解析为真实最终路径：npm 全局前缀可能是指向别处（如 D: 盘）的
			// junction，沙箱任务（受限令牌）无法遍历 AppData 走 junction 路径，
			// 见 canonicalNodeCLIPath。
			return nodeCLIPathCleaner(abs), true
		}
	}
	return "", false
}

// defaultSpawnCommand 按 agent 类型返回默认 spawn 命令分词。
//   - claude-code：经官方 TS 适配器 @agentclientprotocol/claude-agent-acp（原 @zed-industries/claude-code-acp，
//     包名已迁移至 @agentclientprotocol 命名空间），由 npx 拉起 Node.js 进程。
//   - qodercli / codex 等：原生 ACP，直接 spawn 自身 --acp。
//   - dsh：ACP 是一个 profile，`dsh --profile acp`（等价简写 `dsh acp`）。
//   - 其他：按 "<agentType> --acp" 兜底。
func defaultSpawnCommand(agentType string) (string, []string) {
	switch agentType {
	case "", "claude-code":
		return "npx", []string{"-y", "@agentclientprotocol/claude-agent-acp@latest"}
	case "qodercli":
		return "qodercli", []string{"--acp"}
	case "codex":
		return "codex", []string{"--acp"}
	case "dsh":
		return "dsh", []string{"--profile", "acp"}
	default:
		return agentType, []string{"--acp"}
	}
}

// spawnNameResolver 把配置里的 spawn 命令名解析为可直接 exec 的路径。
// 可覆盖（测试注入用），同 adapterResolver 模式。
var spawnNameResolver = resolveSpawnName

// vendorHomeDirs 命令名 → 用户主目录下的安装根目录名。
// 注意 **vendor 目录名与命令名不同**（qodercli 装在 ~/.qoder/），故必须显式映射，
// 不能靠 ".<命令名>" 推导。
var vendorHomeDirs = map[string][]string{
	"qodercli": {".qoder"},
}

// spawnHomeEnvs 命令名 → 声明安装根的环境变量名（安装器可选提供）。
var spawnHomeEnvs = map[string][]string{
	"qodercli": {"QODER_HOME"},
}

// spawnFallbackPaths 返回裸名 LookPath 失败后可按序尝试的候选**文件**路径。
func spawnFallbackPaths(name string) []string {
	if name == "" {
		return nil
	}
	exe := name
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}

	// 收集安装根：用户主目录下的 vendor 目录 + 环境变量声明的根。
	var roots []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, vd := range vendorHomeDirs[name] {
			roots = append(roots, filepath.Join(home, vd))
		}
	}
	for _, env := range spawnHomeEnvs[name] {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			roots = append(roots, v)
		}
	}

	var files []string
	seen := make(map[string]bool)
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	for _, r := range roots {
		for _, p := range []string{
			// Windows 安装器的典型落点：<root>/bin/<name>/<name>.exe
			// —— bin 下还有一层**与可执行文件同名**的子目录（qodercli 就是这种）
			filepath.Join(r, "bin", name, exe),
			filepath.Join(r, "bin", exe),
			filepath.Join(r, exe),
		} {
			add(p)
		}
	}
	// Cursor Agent CLI：落在 %LOCALAPPDATA%\cursor-agent\，包装是 .cmd/.ps1。
	for _, p := range cursorLocalAppDataFallbacks(name) {
		add(p)
	}
	return files
}

// resolveSpawnName 解析 spawn 命令名，返回可直接 exec 的路径：
//  1. 空串 → 原样返回（由调用方报"empty spawn command"）；
//  2. 含路径分隔符（相对/绝对路径）→ **原样返回**，绝不改写用户显式指定的路径；
//  3. exec.LookPath 命中 → 返回解析结果；
//  4. 依次尝试 spawnFallbackPaths → 命中即返回绝对路径；
//  5. 都没命中 → 原样返回裸名（让 exec 报出标准错误，调用方再补充提示）。
//
// 动机（2026-10-02 线上排查）：Windows 的 PATH 是**进程启动那一刻从父进程继承的
// 环境快照**，不动态读注册表。安装器只把落点写进用户级 PATH，而宿主（IDE / 常驻
// 服务 / 沙箱 shell）往往早于安装启动 —— 它派生的 pieqi 进程就继承不到该项，裸名
// `qodercli` 直接报 `exec: "qodercli": executable file not found in %PATH%`
// （典型症状：claude 正常、只有 qoder 全挂）。
// 有了这层回退，配置里只写裸名也能跑，且配置可跨机器复制。
func resolveSpawnName(name string) string {
	if name == "" {
		return name
	}
	if strings.ContainsAny(name, `/\`) || filepath.IsAbs(name) {
		return name
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, cand := range spawnFallbackPaths(name) {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return name
}

// CmdName 返回 spawn 命令名（测试与诊断用）。
func (a *ACPAgent) CmdName() string { return a.cmdName }

// CmdArgs 返回 spawn 命令参数（测试与诊断用）。
func (a *ACPAgent) CmdArgs() []string {
	out := make([]string, len(a.cmdArgs))
	copy(out, a.cmdArgs)
	return out
}

// BinPath 返回实际 exec 的可执行文件路径（裸名经 resolveSpawnName 解析后的绝对
// 路径；解析不到时与 CmdName 相同）。测试与诊断用。
func (a *ACPAgent) BinPath() string {
	if a.binPath == "" {
		return a.cmdName
	}
	return a.binPath
}

// Start spawn agent 进程、建立 ClientSideConnection、完成 initialize 握手。
// 非接口方法：供 AgentManager（M4）显式启动；NewSession 也会经 ensureStarted 懒启动。
// 幂等：重复调用返回首次的结果。
func (a *ACPAgent) Start(ctx context.Context) error {
	a.startOnce.Do(func() {
		a.startErr = a.startInternal(ctx)
		if a.startErr == nil {
			a.started = true
		} else {
			// 启动失败：释放自持 ctx（此路径可能没走到 Close，如 cmd.Start 直接失败）。
			// cancel 幂等，若已由 Close 释放过则无副作用。
			a.lifeCancel()
		}
	})
	return a.startErr
}

func (a *ACPAgent) startInternal(ctx context.Context) error {
	if a.cmdName == "" {
		return fmt.Errorf("acp: empty spawn command (agent_type=%q)", a.cfg.AgentType)
	}
	// 绑自持 lifeCtx 而非调用方 ctx：进程存活期 = 会话存活期，不随调用方 turn 结束被取消
	// （见 lifeCtx 字段注释）。调用方 ctx 只用于下面的 initialize 握手超时。
	// binPath：裸名已经 resolveSpawnName 解析（构造期），起不来时日志能直接看到绝对路径。
	binPath := a.BinPath()
	if binPath != a.cmdName {
		a.logger.Info("acp spawn command resolved",
			zap.String("configured", a.cmdName), zap.String("resolved", binPath))
	}
	// 子进程的工作目录 = 任务的项目目录（见 acpWorkDir）。
	// 必须在 Start 之前设，且目录必须存在，否则 exec 直接失败。
	env, err := a.buildStartEnv()
	if err != nil {
		return err
	}
	spec := transport.Spec{
		Command: binPath,
		Args:    a.cmdArgs,
		Dir:     acpWorkDir(a.workDir),
		Env:     env,
		Stderr:  newLineCollector(a.logger, "acp agent stderr"),
		TaskID:  a.taskID,
		Attempt: a.attempt,
	}
	factory := a.transportFactory
	if factory == nil {
		factory = transport.LocalFactory
	}
	tr, err := factory(a.lifeCtx, spec)
	if err != nil {
		// 找不到可执行文件是最常见的一类失败（PATH 未生效 / 装到非 PATH 目录）。
		// 把已尝试的候选落点一并报出来，避免下一个人再去猜安装位置。
		if errors.Is(err, exec.ErrNotFound) {
			hint := ""
			if cands := spawnFallbackPaths(a.cmdName); len(cands) > 0 {
				hint = "，也已尝试安装落点: " + strings.Join(cands, ", ")
			}
			return fmt.Errorf("acp: start %s: %w（未在 PATH 中找到 %q%s；请将其加入 PATH，或在配置里写绝对路径）",
				binPath, err, a.cmdName, hint)
		}
		return fmt.Errorf("acp: %w", err)
	}
	a.tr = tr

	// Cursor 的扩展方法是无 `_` 前缀的 `cursor/*`，SDK ExtensionMethodHandler 接不住。
	// 用桥拦截这些请求并立刻 L0 应答，再把其余流量交给 SDK。stdin 写锁与桥共享，
	// 避免回包与 SDK 出站交叉写烂一行 JSON-RPC。
	peerIn := io.Writer(tr)
	peerOut := io.Reader(tr)
	if isCursorACP(a.cfg) {
		var writeMu sync.Mutex
		peerIn = &lockedWriter{mu: &writeMu, w: tr}
		peerOut = newCursorExtBridge(tr, tr, &writeMu, a)
	}

	// 用本结构作为 acp.Client 实现：SessionUpdate/RequestPermission 等回调落到下面的方法。
	a.conn = acp.NewClientSideConnection(a, peerIn, peerOut)
	a.conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil))) // 静音 SDK 自带日志；后续可桥接 zap

	// 合并进程退出与连接断开到 a.done（对应 Phase 1 liveProc.done）。
	go a.watchExit()

	// initialize 握手（capabilities handshake），用 InitTimeout 兜底防止永久挂起。
	initCtx, cancelInit := context.WithTimeout(ctx, a.cfg.InitTimeout)
	initResp, err := a.conn.Initialize(initCtx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientInfo: &acp.Implementation{
			Name:    "pieqi",
			Title:   acp.Ptr("Pieqi"),
			Version: "0.1.0",
		},
		ClientCapabilities: acp.ClientCapabilities{
			Fs: acp.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true},
		},
		// 注意：这里**不声明**图片能力 —— 协议把 promptCapabilities 只放在
		// AgentCapabilities 上（见 SDK 的 ClientCapabilities 定义，它压根没这个字段）。
		// 图片是"客户端往 prompt 里塞 ContentBlock::Image"，能不能收由**对端**声明，
		// 读 initResp.AgentCapabilities.PromptCapabilities.Image，见 agentSupportsImagePrompt。
	})
	if err != nil {
		cancelInit()
		// 握手失败：统一走 Close 清理（杀进程 + markDone + 清 pending），避免与 watchExit 双重 close done。
		a.Close(ctx)
		return wrapACPErrText(fmt.Sprintf("acp: initialize (protocol v%d)", acp.ProtocolVersionNumber), err)
	}
	// initialize 当场释放预算：下面的 authenticate 是**另一次网络往返**，
	// 共用同一个 ctx 会让它只剩 initialize 用剩的残值 —— cursor 的 InitTimeout
	// 就是 30s，initialize 慢一点 authenticate 立刻假超时（"context deadline exceeded"
	// 却没有任何真实慢请求），2026-11-20 那 2 次就是这么来的。
	cancelInit()
	// 存下 agent 声明的能力，供 NewSession 决定续问走 session/load 还是 session/resume。
	a.agentCaps = initResp.AgentCapabilities
	// agent_caps 必须打进日志：续问走 load 还是 resume 完全由它决定，
	// 而这两条路径对"会话能否被接回"的结论截然不同。不打印它，出问题时
	// 只能靠翻协议流量反推（见 docs/adr 里"重启接回"那节的排查纪要）。
	a.logger.Debug("acp initialized",
		zap.Any("protocol_version", initResp.ProtocolVersion),
		zap.Any("agent_info", initResp.AgentInfo),
		zap.Bool("load_session", a.agentCaps.LoadSession),
		// 能否发图完全由对端声明决定，且**不影响**文本链路 —— 必须打在日志里：
		// 用户报"发图没反应"时，第一件事就是分清"agent 说它不收图"与"我们没发出去"。
		zap.Bool("prompt_image", agentSupportsImagePrompt(a.agentCaps)))

	// M2-3：按 initialize.authMethods 通用 authenticate（Cursor 保持原行为）；
	// 失败应 failed 任务而非挂起。独立预算（InitTimeout），不与 initialize 共用 —— 见上面 cancelInit 处的说明。
	authCtx, cancelAuth := context.WithTimeout(ctx, a.cfg.InitTimeout)
	defer cancelAuth()
	if err := a.authenticateAfterInit(authCtx, initResp); err != nil {
		a.Close(ctx)
		return err
	}
	return nil
}

// agentSupportsImagePrompt 读 agent 在 Initialize 应答里声明的图片入站能力。
//
// 保守取真：只有对端**明确**说 true 才算支持。PromptCapabilities 是逐变体可选
// 的结构，缺失/字段缺省都解析成 false（见 SDK 的 UnmarshalJSON 默认值），
// 所以这里不需要额外判空 —— 但要把它单独抽出来，好让"判据只有这一处"成立。
func agentSupportsImagePrompt(caps acp.AgentCapabilities) bool {
	return caps.PromptCapabilities.Image
}

// watchExit 等进程退出或连接断开，关闭 a.done（仅一次）。
func (a *ACPAgent) watchExit() {
	waitCh := make(chan struct{})
	go func() {
		_ = a.tr.Wait()
		close(waitCh)
	}()
	select {
	case <-waitCh:
	case <-a.conn.Done():
		// 连接先断（agent 关了 stdout）：杀进程促其退出。
		_ = a.tr.Kill()
		<-waitCh
	}
	a.markDone()
}

func (a *ACPAgent) markDone() {
	a.doneOnce.Do(func() { close(a.done) })
}

// ensureStarted 懒启动：首个 NewSession 触发 Start。
func (a *ACPAgent) ensureStarted(ctx context.Context) error {
	if a.started {
		return nil
	}
	return a.Start(ctx)
}

// --- AgentAdapter 实现 ---

// NewSession 创建 ACP 会话，返回 sessionId。
// 首次调用会懒触发 Start（spawn + initialize 握手）。
//
// cfg.ResumeFrom 非空时为续问路径：复用已有会话上下文而非新建。优先 session/load
// （agent 在 Initialize 声明 LoadSession 能力时），否则 session/resume。会话丢失
// （IsSessionNotFound）抬 ErrSessionNotFound，由调用方清 sid 开新会话。
func (a *ACPAgent) NewSession(ctx context.Context, cfg SessionConfig) (string, error) {
	// 先校验入参，避免无效请求也去 spawn 进程。
	if cfg.Cwd == "" {
		return "", errors.New("acp: NewSession requires Cwd")
	}
	// 身份必须在 ensureStarted（真正 spawn）之前落定 —— spawn 只发生一次，
	// 而环境变量只在那一刻注入。续问路径走的是同一个已存在进程，不会重新
	// inject，所以这里赋值对两条路径都成立（同一任务的 id 不会变）。
	a.taskID = cfg.TaskID
	a.attempt = cfg.Attempt
	if a.attempt <= 0 {
		a.attempt = 1
	}
	a.sandbox = cfg.Sandbox
	if cfg.Sandbox {
		a.sandboxEnv = append([]string(nil), cfg.SandboxEnv...)
		a.sandboxFS = cfg.SandboxFS
	} else {
		a.sandboxEnv = nil
		a.sandboxFS = nil
	}
	// M2-10：沙箱模式仅允许 stdio MCP；http/sse 过滤并记录原因（非沙箱保持现状）。
	mcpFilter := FilterMCPServersForSandbox(cfg.MCP, cfg.Sandbox)
	a.mcpMu.Lock()
	a.lastMCPFilter = mcpFilter
	a.mcpMu.Unlock()
	if cfg.Sandbox && len(mcpFilter.Rejected) > 0 && a.logger != nil {
		fields := make([]zap.Field, 0, len(mcpFilter.Rejected)+1)
		fields = append(fields, zap.Bool("sandbox", true))
		for _, rj := range mcpFilter.Rejected {
			fields = append(fields, zap.String("rejected_"+rj.Name, rj.Transport+":"+rj.Reason))
		}
		a.logger.Warn("sandbox mcp servers filtered (stdio only)", fields...)
	}
	mcpServers := toACPMcpServers(mcpFilter.Allowed, cfg.Sandbox)
	// 诊断锚点：MCP 是否真的上了 session/new 线路（N22 补验曾遇「审计有 plan、
	// agent 侧 dynamic 为空」的背离，靠这条日志定位是 pieqi 没发还是 agent 没收）。
	if a.logger != nil {
		names := make([]string, 0, len(mcpServers))
		for _, s := range mcpServers {
			if s.Stdio != nil {
				names = append(names, s.Stdio.Name)
			}
		}
		a.logger.Debug("acp mcp wire",
			zap.String("agent_type", a.cfg.AgentType),
			zap.Bool("sandbox", cfg.Sandbox),
			zap.Int("cfg_mcp", len(cfg.MCP)),
			zap.Int("allowed", len(mcpFilter.Allowed)),
			zap.Int("rejected", len(mcpFilter.Rejected)),
			zap.Strings("wire_stdio", names))
	}
	// 工作目录同样必须在 spawn 前落定：它决定子进程的 cwd，
	// 也就是 dsh 沙箱眼里的 workspaceRoot（见 acpWorkDir 的完整说明）。
	a.workDir = cfg.Cwd
	if err := a.ensureStarted(ctx); err != nil {
		return "", err
	}
	sessCtx, cancel := context.WithTimeout(ctx, a.cfg.InitTimeout)
	defer cancel()

	// 续问路径：ResumeFrom 非空时复用已有会话
	if cfg.ResumeFrom != "" {
		sid := acp.SessionId(cfg.ResumeFrom)
		// 优先 session/load（agent 声明 LoadSession 能力时），否则 session/resume。
		// 两者都要求 Cwd；load 还要求 McpServers 非 nil（已由 toACPMcpServers 保证）。
		//
		// dsh 实测只实现 resume（caps 无 load）。
		//
		// Meta 同样带上本任务的模型：认这条扩展位的 agent 会把它当作"会话没有历史路由时的兜底"
		// （agent 自己记的上次路由优先）。原生 agent 忽略它。
		// 两条路径的响应都要接住清单 —— 续问时它是"这个会话能选哪些模型"的唯一来源。
		if a.agentCaps.LoadSession {
			resp, err := a.conn.LoadSession(sessCtx, acp.LoadSessionRequest{
				Cwd:        cfg.Cwd,
				SessionId:  sid,
				McpServers: mcpServers,
				Meta:       modelMeta(cfg.Model),
			})
			if err != nil {
				return "", wrapACPSessionOpenErr("load", cfg.ResumeFrom, err)
			}
			a.rememberCatalog(resp.ConfigOptions, resp.Meta)
			a.rememberModes(resp.Modes)
		} else {
			resp, err := a.conn.ResumeSession(sessCtx, acp.ResumeSessionRequest{
				Cwd:        cfg.Cwd,
				SessionId:  sid,
				McpServers: mcpServers,
				Meta:       modelMeta(cfg.Model),
			})
			if err != nil {
				return "", wrapACPSessionOpenErr("resume", cfg.ResumeFrom, err)
			}
			a.rememberCatalog(resp.ConfigOptions, resp.Meta)
			a.rememberModes(resp.Modes)
		}
		// 续问也要落定模型：会话被接回来后不一定还保持上次的路由（重启/换进程），
		// 而 t.Model 是"这个会话现在该跑在哪个模型上"的持久事实。
		if err := a.applyModel(sessCtx, string(sid), cfg.Model); err != nil {
			return "", err
		}
		if err := a.applyMode(sessCtx, string(sid), cfg.Mode); err != nil {
			return "", err
		}
		if err := a.requireAppliedMode(cfg.Mode); err != nil {
			return "", err
		}
		a.modeMu.Lock()
		a.lastSessionID = string(sid)
		a.modeMu.Unlock()
		return string(sid), nil
	}

	// 新建会话路径（原逻辑）
	// Meta 带上本任务的模型：ACP 协议没有"建会话指定模型"的字段，走标准 _meta 扩展位
	// 传给认它的 agent（见 agent.TurnModelSetter）。原生 agent 忽略它，
	// 所以原生 agent 的模型由下面的 applyModel 经 session/set_config_option 落定。
	resp, err := a.conn.NewSession(sessCtx, acp.NewSessionRequest{
		Cwd:        cfg.Cwd,
		McpServers: mcpServers,
		Meta:       modelMeta(cfg.Model),
	})
	if err != nil {
		return "", fmt.Errorf("acp: new session: %w", err)
	}
	// 清单可能来自标准 configOptions（原生 agent）或 _meta（兜底通道），
	// 顺手记下供探测接口读 —— 读到哪条通道也决定了后面往哪条写。
	a.rememberCatalog(resp.ConfigOptions, resp.Meta)
	a.rememberModes(resp.Modes)
	if err := a.applyModel(sessCtx, string(resp.SessionId), cfg.Model); err != nil {
		// 失败即摘缓存：最常见的原因是"清单里那一项已被上游下架"，而清单是跨天缓存的
		// （见 model_catalog.go 的 modelCatalogTTL）。不清掉的话，用户会一直看到一个
		// 已失效的选项、并且每次选它都失败，直到缓存自然过期 —— 表现为"怎么选都不行"。
		// 用 catalog.Agent（探测路径写入的业务名）而非"本进程里的 agent"：
		// 任务会话的 ACPAgent 不知道自己对应的业务名，只有探测探针知道。
		a.catalogMu.Lock()
		agentName := a.modelCatalog.Agent
		a.catalogMu.Unlock()
		InvalidateAgentModels(agentName)
		return "", err
	}
	if err := a.applyMode(sessCtx, string(resp.SessionId), cfg.Mode); err != nil {
		return "", err
	}
	if err := a.requireAppliedMode(cfg.Mode); err != nil {
		return "", err
	}
	a.modeMu.Lock()
	a.lastSessionID = string(resp.SessionId)
	a.modeMu.Unlock()
	return string(resp.SessionId), nil
}

// applyModel 把模型落到一个刚建立/接回的会话上。
//
// 分通道写，判据是清单从哪读到的（见 catalogSource）：
//
//   - catalogStandard（原生 ACP agent，如 qodercli / **官方 dsh-acp**）→
//     session/set_config_option；
//   - catalogMeta（兜底通道）→ **什么都不做**：建/续会话请求里已经带了
//     `_meta.model`，那侧在 session/new 时就吃掉了它。
//     这里再发一次 set_config_option 会直接抛错（它把 configOptions 隐藏成恒空）。
//   - catalogNone（不支持选模型）→ 静默跳过：指定了也不生效，但**不报错** ——
//     Task.Model 此时只是一个记录值（如 claude 走桥时 SDK 层根本没有 model 字段，
//     见 api.verifyModelChoice 对空清单放行的同一取舍）。
//
// **model 为空时不再是"直接返回"**：若走标准通道且清单非空，改设为**清单首项**
// （见 fallbackModel）。理由与判据见该函数；一句话是"agent 自己的默认值可能是坏的，
// 而清单首项是 agent 亲口说它有的"。非标准通道（_meta / none）仍按空串跳过 ——
// 前者由请求 _meta 承载，后者无处可设。
//
// 失败要冒泡（不静默）：用户显式选了模型却没生效，比直接报错糟糕得多。
func (a *ACPAgent) applyModel(ctx context.Context, sessionID, model string) error {
	a.catalogMu.Lock()
	src := a.catalogSrc
	cat := a.modelCatalog
	a.catalogMu.Unlock()

	if model == "" {
		// 只有标准通道 + 有清单时才兜底：_meta 通道由请求 _meta 承载（空 = 不指定，
		// 是它支持的语义）；catalogNone 无清单可挑。
		if src != catalogStandard {
			return nil
		}
		model = fallbackModel(cat)
		if model == "" {
			return nil // 清单为空：无可挑，维持"不指定"
		}
	} else if src != catalogStandard {
		return nil // _meta 通道已在请求里带过；无清单则无处可设
	}
	// 清单非空时先本地校验：未知模型立刻失败，禁止空转到 set_config_option deadline
	// （一周日志：unknown model option / set model "default[]" context deadline）。
	if len(cat.Options) > 0 && !catalogHasModel(cat, model) {
		// 清单外只有一个合法来源：本地 models.json 的自定义模型（见 custom_models.go）。
		// codebuddy 的 ACP 清单只含产品目录、不含自定义模型，但它的 set_config_option
		// 不校验存在性、运行时按 id 查 provider 合并表能解析到 —— 所以放行。
		// 只在 codebuddy 上放开：其它 agent 的清单外值仍按未知模型拒绝。
		if a.cfg.AgentType != "codebuddy" || !IsCustomModelID(model) {
			return fmt.Errorf("acp: model %q not in %s catalog (%d options); refuse set_config_option",
				model, a.cmdName, len(cat.Options))
		}
		a.logger.Info("acp: model outside ACP catalog, taken from local models.json",
			zap.String("model", model), zap.String("agent", a.cfg.AgentType))
	}
	_, err := a.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(sessionID),
			ConfigId:  acp.SessionConfigId(ModelConfigID),
			Value:     acp.SessionConfigValueId(model),
		},
	})
	if err != nil {
		return fmt.Errorf("acp: set model %q on session %s: %w", model, sessionID, err)
	}
	return nil
}

// fallbackModel 在用户没指定模型时，从清单里挑一个可以落地的值（挑不到返回空串）。
//
// 为什么需要"兜底"而不是"不指定就让 agent 用自己的默认"：**agent 的默认值是它自己的
// 配置，pieqi 对它没有判断力，而它可能是坏的**。2026-10-09 实证（官方 dsh-acp
// 0.2.1-alpha.1 + profile 里没有 `- id: acp` pin）：
//
//	session/new 成功，configOptions 正常下发（清单里有 deepseek-official 两项），
//	但**第一轮 prompt 直接失败**：
//	  llm-deepseek: no API key for provider route "deepseek-official"
//
// 原因是 `@deepseek-ai/dsh-acp-app` bundle 自带 `provider: deepseek-official` 兜底，
// 而本机没有 DEEPSEEK_API_KEY。注意这个坏默认**也在清单里** —— 所以「默认值在不在
// 清单里」判不出可用性，判据只能从"agent 亲口说它有哪些"出发。
//
// 取**首项**（而非随机/启发式）：清单顺序由 agent 自己给，它是 agent 侧配置的声明
// 顺序。dsh 实测把 `magpie` 组排在 `deepseek-official` 之前，首项即
// `["magpie","group/auto-deepseek-v4-1-flash"]`（可用）。pieqi 不做"哪个桶有额度"
// 这类判断 —— 那是 agent 侧配置知识，硬编码进来迟早漂移。
//
// 副作用（知悉并接受）：删掉 agent 侧 pin 之后，「不选模型」的语义从"用 agent 默认"
// 变成"用清单首项"。这是**刻意的**：在清单可读的前提下，"agent 默认"不再可信。
func fallbackModel(cat ModelCatalog) string {
	if len(cat.Options) == 0 {
		return ""
	}
	return cat.Options[0].Value
}

// catalogHasModel 模型值是否出现在清单选项里（精确匹配 Value）。
func catalogHasModel(cat ModelCatalog, model string) bool {
	if model == "" {
		return false
	}
	for _, o := range cat.Options {
		if o.Value == model {
			return true
		}
	}
	return false
}

// isPeerDisconnected ACP 对端在应答前断开（子进程崩 / stdio EOF）。
func isPeerDisconnected(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "peer disconnected")
}

// SetTurnModel 设定下一轮 prompt 使用的模型（空串 = 不改）。实现 agent.TurnModelSetter。
//
// 两条通道都支持，由清单来源决定走哪条（见 promptOnce）：
// _meta（兜底通道）或标准 session/set_config_option（原生 agent，如 qodercli / 官方 dsh-acp）。
// 为什么由调用方在每轮 Run 前设置而不是挂在 SendPrompt 参数上：见 TurnModelSetter 的说明。
func (a *ACPAgent) SetTurnModel(model string) {
	a.turnMu.Lock()
	a.turnModel = model
	a.turnMu.Unlock()
}

// takeTurnModel 取走本轮模型选择（取后即清）。清空是必要的：用户没选模型的下一轮
// 必须回到"不指定"（沿用会话当前路由），否则会把上一轮的选择一直糊下去。
func (a *ACPAgent) takeTurnModel() string {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	model := a.turnModel
	a.turnModel = ""
	return model
}

// modelMeta 构造 ACP 请求的 _meta，把模型选择经标准扩展位传给 agent。
//
// 值用 ACP 原生的不透明选择值（与 GET /api/agents/:name/models 下发的一致），
// agent 侧无需为 pieqi 另开协议字段。空串返回 nil —— 不带 _meta 即"不指定"。
func modelMeta(model string) map[string]any {
	if model == "" {
		return nil
	}
	return map[string]any{"model": model}
}

// rememberModes 记下 session/new|load|resume 下发的模式清单与当前 id。
// modes==nil 表示该 agent 不暴露 mode —— 清空本地状态，前端据此隐藏 ModePicker。
func (a *ACPAgent) rememberModes(modes *acp.SessionModeState) {
	a.modeMu.Lock()
	defer a.modeMu.Unlock()
	if modes == nil {
		a.modeState = ModeState{}
		return
	}
	avail := make([]ModeOption, 0, len(modes.AvailableModes))
	for _, m := range modes.AvailableModes {
		opt := ModeOption{ID: string(m.Id), Name: m.Name}
		if m.Description != nil {
			opt.Description = *m.Description
		}
		avail = append(avail, opt)
	}
	a.modeState = ModeState{
		CurrentID: string(modes.CurrentModeId),
		Available: avail,
	}
}

// applyMode 把 modeID 落到会话上（session/set_mode）。
//
// modeID 为空：若协商清单非空且当前 id 已在清单里，不动；否则设为清单首项
// （与 fallbackModel 同判据——agent 声明过的才可信）。无清单则静默跳过。
// modeID 非空但不在清单里：报错（前端只该提交清单内值；越界比静默失败更响）。
//
// CurrentID 真变时回调 onMode（→ WireMode 写 Task.Mode + mode_switch）。
// 与 current_mode_update 共用同一条下游，避免 create_plan / SetMode 只改
// adapter 内存、任务落盘仍停在旧 mode（会话 f0a5021b：库里 plan、实际在改文件）。
func (a *ACPAgent) applyMode(ctx context.Context, sessionID, modeID string) error {
	a.modeMu.RLock()
	st := a.modeState
	old := st.CurrentID
	a.modeMu.RUnlock()
	if len(st.Available) == 0 {
		return nil // 该 agent 不暴露 mode
	}
	if modeID == "" {
		if st.CurrentID != "" {
			for _, o := range st.Available {
				if o.ID == st.CurrentID {
					return nil // 已有合法当前值
				}
			}
		}
		modeID = st.Available[0].ID
	} else {
		ok := false
		for _, o := range st.Available {
			if o.ID == modeID {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("acp: unknown mode %q", modeID)
		}
	}
	if a.conn == nil {
		return fmt.Errorf("acp: not connected")
	}
	if _, err := a.conn.SetSessionMode(ctx, acp.SetSessionModeRequest{
		SessionId: acp.SessionId(sessionID),
		ModeId:    acp.SessionModeId(modeID),
	}); err != nil {
		return fmt.Errorf("acp: set mode %q on session %s: %w", modeID, sessionID, err)
	}
	a.modeMu.Lock()
	a.modeState.CurrentID = modeID
	a.modeMu.Unlock()
	if old != modeID {
		a.emitModeUpdate(sessionID, modeID)
	}
	return nil
}

// emitModeUpdate 通知 ModeReporter（WireMode）。modeID 空则忽略。
func (a *ACPAgent) emitModeUpdate(sessionID, modeID string) {
	if modeID == "" {
		return
	}
	a.cbMu.RLock()
	mfn := a.onMode
	a.cbMu.RUnlock()
	if mfn != nil {
		mfn(ModeUpdate{SessionID: sessionID, ModeID: modeID})
	}
}

// requireAppliedMode 开局/续会话后核对用户指定的 mode 是否真落在 CurrentID 上。
// want 空 = 未指定，不校验。对不上就失败，禁止「界面写 plan、agent 仍在别的 mode」。
func (a *ACPAgent) requireAppliedMode(want string) error {
	want = strings.TrimSpace(want)
	if want == "" {
		return nil
	}
	got := a.Modes().CurrentID
	if got != want {
		return fmt.Errorf("acp: mode not applied: want %q, got %q", want, got)
	}
	return nil
}

// toolCallContentText 从 toolCall.content 抽出文本块（换行拼接）。
// switch_mode 请示常把方案正文放在 content 的 text 块里，而不是 RawInput。
func toolCallContentText(content []acp.ToolCallContent) string {
	if len(content) == 0 {
		return ""
	}
	var parts []string
	for _, item := range content {
		if item.Content == nil || item.Content.Content.Text == nil {
			continue
		}
		t := strings.TrimSpace(item.Content.Content.Text.Text)
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

// rememberCatalog 记下本次会话协商下发的可选模型清单**与它的来源通道**。
//
// 两个来源都收（标准 configOptions 与 _meta），优先级与理由见 pickCatalog。
// 空清单**不覆盖**已记的：agent 若不下发（或本次响应确实没带），别把上次拿到的弄丢。
// catalogSrc 随清单一起更新 —— 它决定后续 applyModel / promptOnce 往哪条通道写，
// 与清单必须同源，否则会出现"读标准、写 _meta"这种静默失效的组合。
func (a *ACPAgent) rememberCatalog(opts []acp.SessionConfigOption, meta map[string]any) {
	cat, src := pickCatalog(opts, meta)
	if len(cat.Options) == 0 {
		return
	}
	a.catalogMu.Lock()
	// 业务 agent 名只由探测路径（probeAgentModels）写入；这里协商得到的清单本身不带名字，
	// 必须保留已有的，否则"建会话失败时按名字摘缓存"会拿到空名而失效。
	cat.Agent = a.modelCatalog.Agent
	a.modelCatalog = cat
	a.catalogSrc = src
	a.catalogMu.Unlock()
}

// Models 返回本 agent 最近一次协商拿到的可选模型清单（可能为空 = 未下发/不支持）。
// 返回深拷，调用方改不到内部状态。
func (a *ACPAgent) Models() ModelCatalog {
	a.catalogMu.Lock()
	defer a.catalogMu.Unlock()
	cat := a.modelCatalog
	cat.Options = append([]ModelOption(nil), cat.Options...)
	return cat
}

// catalogSourceOf 返回清单的来源通道（catalogNone / catalogStandard / catalogMeta）。
// 供 promptOnce 决定按轮换模型走哪条通道。
func (a *ACPAgent) catalogSourceOf() catalogSource {
	a.catalogMu.Lock()
	defer a.catalogMu.Unlock()
	return a.catalogSrc
}

// RealSessionID 返回会话的真实 session ID（用于持久化与续问）。
// ACPAgent 的 sessionID 即真实协议资源 ID，直接返回入参。
func (a *ACPAgent) RealSessionID(sessionID string) string { return sessionID }

// SendPrompt 发送一轮 prompt，阻塞到 agent 结束该轮（PromptResponse 返回）。
// 期间 agent 推送的 AgentMessageChunk/AgentThoughtChunk 经 SessionUpdate 回调到达 OnContentDelta。
func (a *ACPAgent) SendPrompt(ctx context.Context, sessionID, prompt string) error {
	if !a.started {
		return errors.New("acp: SendPrompt before Start")
	}
	return a.promptOnce(ctx, sessionID, prompt, nil)
}

// SupportsImagePrompt 实现 ImagePromptCapable：对端是否声明了图片入站能力。
//
// 保守取真：未握手（agentCaps 零值）时返回 false —— 还没确认的能力当作没有，
// 让调用方走"隐藏入口"而不是"发出去再失败"。
func (a *ACPAgent) SupportsImagePrompt() bool {
	return agentSupportsImagePrompt(a.agentCaps)
}

// SendRichPrompt 实现 RichPromptSender：发一轮带图（可 0 张）的 prompt。
//
// 对端没声明图片能力时**明确报错**，不静默丢图：用户传了图却"agent 说没看到"
// 是最难排查的一类问题（图到底是没发出去、还是 agent 没读）。错误信息里点明
// 是 agent 侧不支持，用户就知道该换模型/换 agent，而不是反复重试。
func (a *ACPAgent) SendRichPrompt(ctx context.Context, sessionID, text string, images []ImageInput) error {
	if !a.started {
		return errors.New("acp: SendRichPrompt before Start")
	}
	if len(images) > 0 && !a.SupportsImagePrompt() {
		return fmt.Errorf("%w: agent %q 未声明图片输入能力（promptCapabilities.image），"+
			"无法接收图片；请改用支持图片的模型/agent，或去掉图片后重发",
			ErrImageNotSupported, a.cmdName)
	}
	if len(images) == 0 {
		return a.promptOnce(ctx, sessionID, text, nil)
	}
	blocks, err := buildPromptBlocks(text, images)
	if err != nil {
		return err
	}
	return a.promptOnce(ctx, sessionID, text, blocks)
}

// ErrImageNotSupported 对端 agent 不支持图片 prompt。
//
// 单独一个哨兵错误：调用方（API 层）要把它翻成 400 而不是 500 ——
// "agent 不支持"是**用户可修正**的输入问题（换 agent / 去掉图），不是服务故障。
var ErrImageNotSupported = errors.New("acp: image prompt not supported by agent")

// maxPromptImages 一轮 prompt 里的图片张数上限。
//
// 取 8 而不是"不限"：每张图都进上下文，张数直接决定 token 与费用，而且真到
// 十几张时模型对图片的利用率反而下降。上限在这层拦，是为了给出**明确的**
// 错误信息（agent 侧的报错通常只有一句协议级 invalid）。
const maxPromptImages = 8

// buildPromptBlocks 把文本 + 图片组装成 ACP 的 prompt 内容块序列。
//
// 顺序：**文本在前，图片紧随其后**。理由：对端（dsh-acp 的 admitAcpPrompt）按块序
// 重建 content，把图放在文本之前会让模型的语境变成"先看到图，再看到问题"；
// 语境变成"先看到图，再看到问题"；而人写提示词的习惯就是"先说要什么，再给素材"。
//
// 校验在这里做（而不是只靠 agent）：mime 白名单与 base64 形状在协议层就是硬要求，
// 早点失败能给出比 agent 那句 invalid 有用得多的信息。
func buildPromptBlocks(text string, images []ImageInput) ([]acp.ContentBlock, error) {
	if len(images) > maxPromptImages {
		return nil, fmt.Errorf("acp: 一轮最多 %d 张图片（收到 %d 张）", maxPromptImages, len(images))
	}
	blocks := make([]acp.ContentBlock, 0, len(images)+1)
	// 空文本时不放空 TextBlock：某些 agent 对空文本块会报 invalid，
	// 而"只发图"是完全合理的用法（让 agent 描述图片）。
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, acp.TextBlock(text))
	}
	for i, img := range images {
		if err := validateImage(img); err != nil {
			return nil, fmt.Errorf("acp: 第 %d 张图片: %w", i+1, err)
		}
		blocks = append(blocks, acp.ImageBlock(img.Data, img.MimeType))
	}
	if len(blocks) == 0 {
		return nil, errors.New("acp: prompt 内容为空（既无文本也无图片）")
	}
	return blocks, nil
}

// 图片类型白名单的唯一真相在 internal/mediatype（与附件落盘、本地图片服务共用，
// 见 ADR-0010）。这里提前拦只是为了给出更清楚的错误 —— 最终把关仍在 agent 侧。
// 多一种这里放行而 agent 拒收的类型，表现就是一句语焉不详的协议错误。

// maxImageBytes 单张图片解码后的字节上限（5 MiB）。
//
// 为什么按**解码后**算：base64 会把体积撑大约 1/3，拿 base64 长度当判据
// 会在边界上放进来过大的图。而这条限制的真实意图是控制上下文开销 ——
// 那取决于原始字节数。
const maxImageBytes = 5 << 20

// ───────────────────── 工具结果里的图片（出站，面向人）─────────────────────

// acpImageToolNames 结果里的图片**可以展示给人看**的工具名（小写比较）。
//
// ⚠️ 这是白名单而不是"Content 里有图就收"，理由是两类图片的**去向完全不同**：
//   - ACP 的 ToolCall/ToolCallUpdate.Content 是**给人看的**（客户端渲染成卡片内容），
//     改文件类工具在这里带的是 diff，dsh 的读图工具在这里带的是图片块；
//   - 而"模型看到的工具结果"是另一条通道（ToolCall.RawOutput），pieqi 只能拿到文本部分。
//
// 若不做工具名过滤，任何 Bash 的输出里都能塞 image 块，图片就会绕过"这条调用是什么"
// 的语义直接进到界面 —— 那等于给 agent 开了一个不经审批对外的展示通道。
var acpImageToolNames = map[string]bool{
	"read_image": true, // dsh / 官方读图工具
	"readimage":  true, // 驼峰变体（不同 agent 的命名习惯）
}

// toolCallImages 从一条 ACP 工具调用的 Content 里取出可展示的图片。
//
// 判据（全部满足才收）：
//  1. 工具名在 acpImageToolNames 白名单里（见上面的理由）；
//  2. Content 项是 standard content block、且里面的块是 image；
//  3. base64 能解、mime 在白名单里（与出站图片同一套校验，见 validateImage）。
//
// 单张图失败**不影响其它图**：dsh 一次 read_image 只返回一张，这里按张独立判，
// 是为了让"其中一张损坏"不至于把整次调用变成静默无图。
//
// 张数上限沿用 maxPromptImages：展示侧没有单独配置的理由，一张工具结果里出现
// 十几张图本身就是异常，截断比放宽更安全。
func toolCallImages(toolName string, content []acp.ToolCallContent) []ImageInput {
	if len(content) == 0 || !acpImageToolNames[strings.ToLower(strings.TrimSpace(toolName))] {
		return nil
	}
	out := make([]ImageInput, 0, 1)
	for _, item := range content {
		if item.Content == nil || item.Content.Content.Image == nil {
			continue
		}
		img := item.Content.Content.Image
		candidate := ImageInput{Data: img.Data, MimeType: img.MimeType}
		if validateImageRules(candidate) != nil {
			continue
		}
		out = append(out, candidate)
		if len(out) >= maxPromptImages {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// describeToolContent 把一条 Content 的**形状**压成一行诊断串（如 `content/text,content/image`）。
//
// 只报形状不报内容：图片 base64 动辄几百 KB，打进日志既没用又会把日志撑爆。
// 但"有没有 image 块、是不是标准的 content 包装"恰恰是排查唯一需要的两位信息。
func describeToolContent(content []acp.ToolCallContent) string {
	parts := make([]string, 0, len(content))
	for _, item := range content {
		switch {
		case item.Diff != nil:
			parts = append(parts, "diff")
		case item.Terminal != nil:
			parts = append(parts, "terminal")
		case item.Content == nil:
			parts = append(parts, "content/<nil>")
		case item.Content.Content.Image != nil:
			parts = append(parts, "content/image")
		case item.Content.Content.Text != nil:
			parts = append(parts, "content/text")
		default:
			parts = append(parts, "content/other")
		}
	}
	return strings.Join(parts, ",")
}

// validateImage 校验一张待发图片：mime 白名单、base64 形状、解码后大小。
//
// 这里**不解码出图**（那会为校验白拷一份内存），只做长度推算 + 字符集检查：
//   - 字符集与 padding 位置用标准 base64 的严格判据；
//   - 解码后字节数由长度推出（4 字符 → 3 字节，再减 padding）。
func validateImage(img ImageInput) error {
	return validateImageRules(img)
}

// ValidateImages 校验一组待发图片（导出给 API 层**入参**校验用）。
//
// 为什么要在 API 层也校验一次：validateImage 原本只在 buildPromptBlocks 里跑，
// 而那是**发送时**（任务已 store.Create、脏元数据已落盘、已回 201）才发生的。
// 表现是 POST /api/tasks 对永远发不出去的输入回 201，还留下一个 failed 任务
// 和一串假图片元数据（bytes:0 之类）。接口安全上，"先落库再报错"是错的顺序。
//
// 规则只有这一份（mime 白名单 / 严格 base64 / 解码后上限），API 层复用而不是
// 自己再写一遍 —— 两份判据必然漂移，而漂移的表现是"接口放行了、发的时候才炸"。
func ValidateImages(images []ImageInput) error {
	if len(images) > maxPromptImages {
		return fmt.Errorf("一轮最多 %d 张图片（收到 %d 张）", maxPromptImages, len(images))
	}
	for i, img := range images {
		if err := validateImageRules(img); err != nil {
			return fmt.Errorf("第 %d 张图片: %w", i+1, err)
		}
	}
	return nil
}

// validateImageRules 单张图片的规则本体（validateImage / ValidateImages 共用）。
func validateImageRules(img ImageInput) error {
	if !mediatype.IsImageMime(img.MimeType) {
		return fmt.Errorf("不支持的图片类型 %q（仅支持 image/png、image/jpeg、image/webp、image/gif）", img.MimeType)
	}
	if img.Data == "" {
		return errors.New("图片数据为空")
	}
	if strings.HasPrefix(img.Data, "data:") {
		// 这是最容易犯的错：把 data URL 整个塞进来。点明它，别让人对着
		// "图片损坏"猜半天。
		return errors.New("图片数据必须是**纯 base64**，不能带 `data:image/...;base64,` 前缀")
	}
	if decoded, ok := decodedBase64Len(img.Data); ok {
		if decoded > maxImageBytes {
			return fmt.Errorf("图片过大：%d 字节（上限 %d 字节）", decoded, maxImageBytes)
		}
		return nil
	}
	return errors.New("图片数据不是合法的 base64")
}

// decodedBase64Len 校验严格 base64 并返回解码后的字节数。
//
// 不用 base64.StdEncoding.DecodeString 直接解：那要为每张图分配一份完整副本，
// 而我们只想知道"合不合法、多大"。这里用标准编码的字符集与长度同余规则判断，
// 与 base64.StdEncoding.Strict() 等价（拒非规范编码的尾部填充位）。
func decodedBase64Len(s string) (int, bool) {
	// 标准 base64：长度必须是 4 的倍数（有 padding 时），无 padding 也按 4 的倍数排。
	if len(s)%4 != 0 {
		return 0, false
	}
	padding := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '=' {
			// padding 只允许出现在末尾，且至多两个。
			if i < len(s)-2 {
				return 0, false
			}
			padding++
			continue
		}
		if padding > 0 {
			return 0, false // padding 之后还有数据
		}
		if !isBase64Char(c) {
			return 0, false
		}
	}
	if padding > 2 {
		return 0, false
	}
	n := len(s)/4*3 - padding
	if n < 0 {
		return 0, false
	}
	return n, true
}

// isBase64Char 标准 base64 字母表（A-Za-z0-9+/）。
func isBase64Char(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') || c == '+' || c == '/'
}

// promptOnce 发一轮 prompt，不做任何重试。
//
// 按轮指定的模型（"发提示词时选"）取后即清，未指定则沿用会话当前路由。
// 写回哪条通道看清单来源（见 catalogSource）：
//
//   - catalogStandard（原生 agent，如 qodercli / 官方 dsh-acp）→ 先 session/set_config_option，
//     再发 prompt。顺序不能反：set 是对**会话**生效的，prompt 必须跑在设置之后。
//   - catalogMeta / catalogNone → 走请求 _meta.model（兜底通道的 agent 吃这个；
//     不支持的 agent 会忽略它，行为与改动前一致）。
//
// blocks 非 nil 时用它作为 prompt 内容（图文混合）；nil 表示纯文本，用 text 组块。
// 两个参数并存是为了让**模型选择逻辑只有这一份** —— 富文本路径若自己再实现一遍
// 模型写回，日后改通道（如 bd0cd28 那种）必然漏掉一边。
func (a *ACPAgent) promptOnce(ctx context.Context, sessionID, text string, blocks []acp.ContentBlock) (err error) {
	// 预置期 Bootstrap 隔离（I8）：认领提交（解除隔离）前不得发 prompt / 调用模型。
	if a.bootstrap.Load() {
		return ErrBootstrapMode
	}
	// 本轮结束（无论成败）都要清掉残留的权限请求。
	//
	// 「prompt 返回」= 这一轮已经结束，那条工具调用不可能再执行，请求也就不可能有人答复。
	// 失败的场景最典型：任务判 failed、审批卡从界面消失，但 RequestPermission 还在 `<-ch` 上
	// 阻塞，直到会话空闲回收才被 ctx 连带清掉（2026-11-24 实测拖了 44 分钟）。
	// 成功路径的残留理论上不存在，但真出现时同样是无人可答，一并清掉。
	defer func() {
		reason := "prompt done"
		if err != nil {
			reason = "prompt failed"
		}
		a.drainPendingPerms(reason)
	}()

	turnModel := a.takeTurnModel()
	if blocks == nil {
		blocks = []acp.ContentBlock{acp.TextBlock(text)}
	}
	req := acp.PromptRequest{
		SessionId: acp.SessionId(sessionID),
		Prompt:    blocks,
	}
	if turnModel != "" && a.catalogSourceOf() == catalogStandard {
		if err := a.applyModel(ctx, sessionID, turnModel); err != nil {
			return err
		}
	} else {
		req.Meta = modelMeta(turnModel)
	}
	resp, err := a.conn.Prompt(ctx, req)
	if err != nil {
		// peer disconnected：同会话再试一次 Prompt（进程偶发抖动）；仍失败则冒泡。
		// 不在这里重开 session —— 那属于上层编排；本层只做有限次同连接重试。
		if isPeerDisconnected(err) {
			a.logger.Warn("acp prompt peer disconnected; retrying once",
				zap.String("agent", a.cmdName), zap.String("session", sessionID), zap.Error(err))
			resp, err = a.conn.Prompt(ctx, req)
			if err != nil {
				return wrapACPPromptErr("acp: prompt (after peer-disconnect retry)", err)
			}
			return stopReasonErr(resp.StopReason)
		}
		return wrapACPPromptErr("acp: prompt", err)
	}
	return stopReasonErr(resp.StopReason)
}

// stopReasonErr 把 ACP PromptResponse.StopReason 映射为调用方可识别的错误。
// end_turn / max_* / refusal 仍算「轮次正常结束」（nil）；cancelled 抬 ErrPromptCancelled。
func stopReasonErr(reason acp.StopReason) error {
	if reason == acp.StopReasonCancelled {
		return fmt.Errorf("%w", ErrPromptCancelled)
	}
	return nil
}

// wrapACPPromptErr 包装 Prompt 错误；对端不认 sid 时抬 ErrSessionNotFound。
//
// 错误文本一律经 describeACPError 可读化：SDK 的 RequestError.Error() 是紧凑 JSON，
// 原样透出会让用户看到 {"code":-32001,...} 这种机器码（2026-11-20 那 8 次额度失败
// 在面板上就是这么显示的）。只改呈现、不改语义，且**不按 code 分流**。
func wrapACPPromptErr(prefix string, err error) error {
	if IsSessionNotFound(err) {
		// 抬哨兵，但把原错误**接在链上**（原来用 %v，errors.As 拿不回 RequestError，
		// 排查时正是最需要看对端原始 code/data 的时候）。双 %w 是 Go 1.20+ 的能力。
		return fmt.Errorf("%w: %w", ErrSessionNotFound, wrapACPErrText(prefix, err))
	}
	return wrapACPErrText(prefix, err)
}

// wrapACPSessionOpenErr 包装 load/resume 错误；session not found 时抬 ErrSessionNotFound。
func wrapACPSessionOpenErr(op, sid string, err error) error {
	wrapped := wrapACPErrText(fmt.Sprintf("acp: %s session %s", op, sid), err)
	if IsSessionNotFound(err) || IsSessionNotFound(wrapped) {
		return fmt.Errorf("%w: %w", ErrSessionNotFound, wrapped)
	}
	return wrapped
}

// 编译期断言：ACPAgent 支持图文 prompt / 模式 / plan 推送（可选能力）。
var (
	_ RichPromptSender   = (*ACPAgent)(nil)
	_ ImagePromptCapable = (*ACPAgent)(nil)
	_ ModeProvider       = (*ACPAgent)(nil)
	_ ModeSetter         = (*ACPAgent)(nil)
	_ PlanReporter       = (*ACPAgent)(nil)
	_ ModeReporter       = (*ACPAgent)(nil)
)

// OnContentDelta 注册内容增量回调。
func (a *ACPAgent) OnContentDelta(fn ContentDeltaFunc) {
	a.cbMu.Lock()
	a.onDelta = fn
	a.cbMu.Unlock()
}

// OnPermissionRequest 注册权限请求回调（M3 启用；M1 不注册时自动放行）。
func (a *ACPAgent) OnPermissionRequest(fn PermissionRequestFunc) {
	a.cbMu.Lock()
	a.onPerm = fn
	a.cbMu.Unlock()
}

// SetBootstrapMode 实现 BootstrapModeSetter：开启/解除预置期 Bootstrap 隔离。
// 返回 true 表示支持该隔离（ACPAgent 恒支持）。
func (a *ACPAgent) SetBootstrapMode(on bool) bool {
	if a == nil {
		return false
	}
	a.bootstrap.Store(on)
	return true
}

// BootstrapMode 报告当前是否处于预置期 Bootstrap 隔离。
func (a *ACPAgent) BootstrapMode() bool {
	return a != nil && a.bootstrap.Load()
}

var _ BootstrapModeSetter = (*ACPAgent)(nil)

// OnPermissionEnded 实现 PermissionEndedNotifier：RequestPermission 因 ctx/进程退出结束时通知。
func (a *ACPAgent) OnPermissionEnded(fn PermissionEndedFunc) {
	a.cbMu.Lock()
	a.onPermEnded = fn
	a.cbMu.Unlock()
}

func (a *ACPAgent) notifyPermissionEnded(reqID string, cancelled bool) {
	a.cbMu.RLock()
	fn := a.onPermEnded
	a.cbMu.RUnlock()
	if fn != nil && reqID != "" {
		fn(reqID, cancelled)
	}
}

// OnToolCallUpdate 注册工具调用更新回调。
func (a *ACPAgent) OnToolCallUpdate(fn ToolCallUpdateFunc) {
	a.cbMu.Lock()
	a.onToolCall = fn
	a.cbMu.Unlock()
}

// OnPlanUpdate 注册 ACP plan 推送回调。
func (a *ACPAgent) OnPlanUpdate(fn PlanUpdateFunc) {
	a.cbMu.Lock()
	a.onPlan = fn
	a.cbMu.Unlock()
}

// OnModeUpdate 注册 current_mode_update 回调。
func (a *ACPAgent) OnModeUpdate(fn ModeUpdateFunc) {
	a.cbMu.Lock()
	a.onMode = fn
	a.cbMu.Unlock()
}

// Modes 实现 ModeProvider：最近协商/更新后的模式状态。
func (a *ACPAgent) Modes() ModeState {
	a.modeMu.RLock()
	defer a.modeMu.RUnlock()
	out := ModeState{CurrentID: a.modeState.CurrentID}
	if len(a.modeState.Available) > 0 {
		out.Available = append([]ModeOption(nil), a.modeState.Available...)
	}
	return out
}

// SetMode 实现 ModeSetter：session/set_mode。
func (a *ACPAgent) SetMode(ctx context.Context, modeID string) error {
	if modeID == "" {
		return fmt.Errorf("acp: empty mode id")
	}
	a.modeMu.RLock()
	sid := a.lastSessionID
	a.modeMu.RUnlock()
	if sid == "" {
		return fmt.Errorf("acp: no active session for set_mode")
	}
	return a.applyMode(ctx, sid, modeID)
}

// OnUsageUpdate 注册上下文用量回调（实现 UsageReporter）。传 nil 注销。
func (a *ACPAgent) OnUsageUpdate(fn UsageUpdateFunc) {
	a.cbMu.Lock()
	a.onUsage = fn
	a.cbMu.Unlock()
}

// 编译期断言：ACPAgent 支持用量上报与富文本 prompt（可选能力）。
var (
	_ UsageReporter = (*ACPAgent)(nil)
)

// Approve 批准权限请求：按 ReqID 选中指定 OptionID，唤醒等待中的 RequestPermission。
// 未找到 ReqID（已超时/取消/不存在）返回错误。
func (a *ACPAgent) Approve(ctx context.Context, reqID, optionID string) error {
	ch, ok := a.takePending(reqID)
	if !ok {
		return fmt.Errorf("acp: no pending permission for req %q", reqID)
	}
	select {
	case ch <- PermissionResponse{Selected: true, OptionID: optionID}:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// Deny 拒绝权限请求：按 ReqID 投递拒绝响应。
// 选 reject 选项的语义由调用方在 Approve(reqID, rejectOptionID) 时体现；
// 本方法投递 Cancelled（适用于无 reject 选项或要求中止该轮的情况）。
func (a *ACPAgent) Deny(ctx context.Context, reqID string) error {
	ch, ok := a.takePending(reqID)
	if !ok {
		return fmt.Errorf("acp: no pending permission for req %q", reqID)
	}
	select {
	case ch <- PermissionResponse{Selected: false}:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// RespondPermission 对权限请求给出中性审批响应：allow=true→Approve(reqID, optionID)，
// allow=false→Deny(reqID)。与 Approve/Deny 语义一致。
func (a *ACPAgent) RespondPermission(ctx context.Context, reqID string, allow bool, optionID string) error {
	if allow {
		return a.Approve(ctx, reqID, optionID)
	}
	return a.Deny(ctx, reqID)
}

// drainPendingPerms 以 cancelled 结局唤醒所有挂起的权限请求，并清空 pendingPerms。
//
// 为什么需要它：RequestPermission 阻塞在 `<-ch` 上，唤醒来源只有四个 ——
// 用户批准 / 用户拒绝 / 会话 Close 时的 ctx 取消 / agent 进程退出。于是
// **「prompt 已经失败返回、任务已判 failed」之后，那一轮里发出但没人接的请求会一直悬着**。
// 2026-11-24 13:34:15 发出、13:35:42 任务就失败的那张审批卡，实际悬空了 44 分钟，
// 直到空闲回收（15m）+ reaper 扫描间隔（5m）轮到会话 Close 才被 ctx 连带清掉。
// 期间一个 goroutine 死在 `<-ch` 上，agent 侧也一直在等回音。
//
// 语义：能被 drain 到，说明本轮已经结束 —— 那条工具调用不可能再执行，
// 回 Cancelled 是唯一正确的结局（与 Close 的处理完全一致：
// PermissionResponse{Selected:false} → toACPOutcome → NewRequestPermissionOutcomeCancelled）。
//
// 返回值：实际唤醒的条数（>0 时会记一条 WARN，出问题能 grep 出来）。
func (a *ACPAgent) drainPendingPerms(reason string) int {
	// 先快照再逐个 takePending：takePending 自己会拿 permMu，
	// 持锁调用会自锁（permMu 不是可重入的 —— 同 TaskStore.Update 那条教训）。
	a.permMu.Lock()
	ids := make([]string, 0, len(a.pendingPerms))
	for id := range a.pendingPerms {
		ids = append(ids, id)
	}
	a.permMu.Unlock()

	drained := 0
	for _, id := range ids {
		ch, ok := a.takePending(id)
		if !ok {
			continue // 并发路径已先取走（用户刚好在这一瞬点了批准/拒绝）
		}
		select {
		case ch <- PermissionResponse{Selected: false}:
		default: // 缓冲已被填满：响应方已在处理，不阻塞自己
		}
		a.notifyPermissionEnded(id, true)
		drained++
	}
	if drained > 0 && a.logger != nil {
		a.logger.Warn("acp pending permission drained (turn ended without an answer)",
			zap.Int("count", drained),
			zap.String("reason", reason),
		)
	}
	return drained
}

// takePending 取出并删除一个 pending channel（投递完后不再保留）。
func (a *ACPAgent) takePending(reqID string) (chan PermissionResponse, bool) {
	a.permMu.Lock()
	defer a.permMu.Unlock()
	ch, ok := a.pendingPerms[reqID]
	if ok {
		delete(a.pendingPerms, reqID)
	}
	return ch, ok
}

// InjectToolResult ACP 路径不支持：工具由 agent 自行执行并报 ToolCallUpdate。
// PrintAgent 回退路径（M4）才实现真正的 stdin 注入。
func (a *ACPAgent) InjectToolResult(ctx context.Context, sessionID, toolCallID string, result string, isError bool) error {
	return ErrNotSupported
}

// Cancel 取消正在进行的 prompt turn：发 session/cancel 通知。
func (a *ACPAgent) Cancel(ctx context.Context, sessionID string) error {
	if !a.started {
		return errors.New("acp: Cancel before Start")
	}
	if err := a.conn.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(sessionID)}); err != nil {
		return fmt.Errorf("acp: cancel: %w", err)
	}
	return nil
}

const (
	// closeSessionWait 是 best-effort CloseSession RPC 的等待上限。
	// 必须放在 goroutine + select 中等待：传输 Write 阻塞时 SDK 调用可能不响应 ctx。
	closeSessionWait = 3 * time.Second
	// closeGracefulWait 优雅关闭时等待 adapter 进程自行退出的上限；超时才强杀兜底。
	closeGracefulWait = 5 * time.Second
)

// Close 关闭 adapter：best-effort 关会话 + 优雅退出 + 强杀兜底。幂等。
//
// 孤儿防线：不能直接 Process.Kill——Windows 的 TerminateProcess 只杀 node adapter 自身，
// 其子进程 claude.exe 会变孤儿残留。正确顺序是让 adapter 自己收尾：
//  1. CloseSession RPC（best-effort，3s）让 agent 结束会话；
//  2. 关 stdin（EOF）→ TS adapter 的 connection.closed → agent.dispose()，
//     由它自行杀 claude 子进程并 exit(0)（见 adapter index.js 的 shutdown 路径）；
//  3. 等进程退出（≤closeGracefulWait），未退才 Process.Kill 兜底（防 adapter 卡死）。
func (a *ACPAgent) Close(ctx context.Context) error {
	a.closeOnce.Do(func() {
		// best-effort 关会话（agent 不支持 close 能力时会报错，忽略）。
		// 放 goroutine + 有界 select：传输 Write 被阻塞时 SDK 调用可能不响应 ctx，
		// 不能让 Close 无限挂住。
		if a.conn != nil && a.started {
			sessDone := make(chan struct{})
			go func() {
				defer close(sessDone)
				closeCtx, cancel := context.WithTimeout(ctx, closeSessionWait)
				_, _ = a.conn.CloseSession(closeCtx, acp.CloseSessionRequest{})
				cancel()
			}()
			timer := time.NewTimer(closeSessionWait)
			select {
			case <-sessDone:
			case <-timer.C:
			case <-ctx.Done():
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		// 关 stdin（EOF）触发 adapter 优雅 dispose（自己清 claude 子进程，零孤儿）。
		// 支持半关闭的传输只关写侧；否则回退为 Close（只关 I/O，不杀进程）。
		if a.tr != nil {
			if hc, ok := a.tr.(transport.HalfCloser); ok {
				_ = hc.CloseWrite()
			} else {
				_ = a.tr.Close()
			}
		}
		// 等进程自行退出；watchExit 的 Wait 退出时会 markDone 关 a.done
		if a.tr != nil {
			select {
			case <-a.done:
				// adapter 已优雅退出（dispose → exit 0），无需强杀
			case <-time.After(closeGracefulWait):
				// 5s 没退：adapter 卡死/不响应 EOF，强杀兜底（可能遗留 claude 子进程，
				// 由空闲回收 + 关停 CloseAll 的系统性防护兜住）
				_ = a.tr.Kill()
				// 强杀后仍等待进程退出确认（有界），避免沙箱资源回收先于进程消亡。
				select {
				case <-a.done:
				case <-time.After(closeGracefulWait):
					if a.logger != nil {
						a.logger.Warn("acp: process still alive after kill",
							zap.String("agent", a.cfg.AgentType))
					}
				}
			}
			// 释放 I/O（stdout 等）；幂等，进程退出后调用安全。
			_ = a.tr.Close()
		}
		// 取消所有挂起的权限请求（让 RequestPermission 不再死等）
		a.permMu.Lock()
		for id, ch := range a.pendingPerms {
			select {
			case ch <- PermissionResponse{Selected: false}:
			default:
			}
			delete(a.pendingPerms, id)
		}
		a.permMu.Unlock()
		// 释放工具入参记忆表：进程已结束，留着只是内存（一个会话可达上千条）。
		// 置 nil 而非清空 map —— 与构造器对称，且让"已关闭"这件事对后续查询
		// 表现为查不到（toolInput 对 nil map 读是安全的）。
		// **广播唤醒**可能还在 toolInputWait 上等的审批方，否则它们要干等到
		// 300ms 超时（虽然不影响正确性，但会让关闭变慢、且日志里全是超时告警）。
		a.toolInputsMu.Lock()
		a.toolInputs = nil
		if a.toolInputCond != nil {
			a.toolInputCond.Broadcast()
		}
		a.toolInputsMu.Unlock()
		// 摘除全部回调：进程已结束，留着只会让后续（迟到/重放）的更新
		// 继续写进已收尾的 task。与 toolInputs 同步置 nil，理由同上。
		a.cbMu.Lock()
		a.onDelta, a.onPerm, a.onPermEnded, a.onToolCall, a.onUsage = nil, nil, nil, nil, nil
		a.cbMu.Unlock()
		a.markDone()
		// 释放自持 lifeCtx（最后一步）：若上面优雅等待超时且进程仍在，此处经 CommandContext
		// 兜底强杀。cancel 幂等，重复 Close / 启动失败路径重复调用均安全。
		a.lifeCancel()
	})
	return nil
}

// Done 返回进程退出/连接断开的信号 channel（对应 Phase 1 liveProc.done）。
func (a *ACPAgent) Done() <-chan struct{} { return a.done }

// --- acp.Client 实现（agent→client 方向的 JSON-RPC 请求/通知） ---

// SessionUpdate 处理 agent 推送的会话更新（内容增量 / 工具调用 / 计划等）。
// 这是 M1 端到端出文本的核心入口：AgentMessageChunk.Content.Text → OnContentDelta 回调。
func (a *ACPAgent) SessionUpdate(ctx context.Context, params acp.SessionNotification) error {
	// 预置期 Bootstrap 隔离（I8）：丢弃一切会话事件（不进回调，也不记忆工具入参）。
	if a.bootstrap.Load() {
		return nil
	}
	u := params.Update
	sid := string(params.SessionId)

	switch {
	case u.AgentMessageChunk != nil:
		// 回答正文增量
		if t := u.AgentMessageChunk.Content.Text; t != nil && t.Text != "" {
			a.cbMu.RLock()
			fn := a.onDelta
			a.cbMu.RUnlock()
			if fn != nil {
				fn(ContentDelta{SessionID: sid, Text: t.Text, IsThought: false})
			}
		}
	case u.AgentThoughtChunk != nil:
		// 思考过程增量（M2 同链路推送）
		if t := u.AgentThoughtChunk.Content.Text; t != nil && t.Text != "" {
			a.cbMu.RLock()
			fn := a.onDelta
			a.cbMu.RUnlock()
			if fn != nil {
				fn(ContentDelta{SessionID: sid, Text: t.Text, IsThought: true})
			}
		}
	case u.ToolCall != nil:
		// 新工具调用开始（M3 映射 EventToolUse）
		toolCallID := string(u.ToolCall.ToolCallId)
		rawIn := rawAnyToJSON(u.ToolCall.RawInput)
		// Cursor 等 agent 把路径放在 locations、rawInput 常为 {} —— 不合成则
		// DeriveFileChanges 认不出改了哪个文件（反馈面板「本轮变化」恒空）。
		rawIn = enrichRawInputWithLocations(rawIn, u.ToolCall.Locations)
		// 注意类型差异：ToolCall.Title 是 string，而 ToolCallUpdate.Title 是
		// *string（SDK 两处不一致），故取值写法不同，别照抄。
		title := u.ToolCall.Title
		kind := string(u.ToolCall.Kind)
		title, rawIn = enrichSwitchModePresentation(title, kind, rawIn, toolCallContentText(u.ToolCall.Content))
		// 记下**工具名 + 入参**供审批时补齐（见 toolInputs 注释）。
		a.rememberToolInput(toolCallID, title, rawIn)
		// 「收到了什么」必须可观测：审批回填失败时，靠这条日志能立刻区分
		// "tool_call 压根没来" vs "来了但晚了"，以及"没记到工具名"。
		if title != "" || len(rawIn) > 0 {
			a.logger.Debug("acp tool call remembered",
				zap.String("tool_call_id", toolCallID),
				zap.String("title", title),
				zap.Int("bytes", len(rawIn)),
			)
		}
		a.cbMu.RLock()
		fn := a.onToolCall
		a.cbMu.RUnlock()
		if fn != nil {
			fn(ToolCallUpdateInfo{
				SessionID: sid, ToolCallID: toolCallID,
				Title: title, Status: string(u.ToolCall.Status),
				Kind: kind, IsNew: true,
				// 工具入参/输出（RawOutput 在开始事件里通常为空，留 nil 即可）。
				RawInput:  rawIn,
				RawOutput: rawAnyToJSON(u.ToolCall.RawOutput),
				// 结果里的图片（read_image 才有）；见 toolCallImages 的判据。
				Images: toolCallImages(title, u.ToolCall.Content),
			})
		}
	case u.ToolCallUpdate != nil:
		// 工具调用状态变更（M3 映射 EventToolResult）
		toolCallID := string(u.ToolCallUpdate.ToolCallId)
		rawIn := rawAnyToJSON(u.ToolCallUpdate.RawInput)
		rawIn = enrichRawInputWithLocations(rawIn, u.ToolCallUpdate.Locations)
		updTitle := ""
		if u.ToolCallUpdate.Title != nil {
			updTitle = *u.ToolCallUpdate.Title
		}
		updKind := ""
		if u.ToolCallUpdate.Kind != nil {
			updKind = string(*u.ToolCallUpdate.Kind)
		}
		updTitle, rawIn = enrichSwitchModePresentation(updTitle, updKind, rawIn, toolCallContentText(u.ToolCallUpdate.Content))
		// 状态变更里也常带 RawInput/Title（部分 agent 只在 update 里给，如 dsh 的
		// pwsh 调用）；同样记下。空值不覆盖已有记录，见 rememberToolInput。
		//
		// ★ 与 mergeToolUse 配对（2026-10-21 修）：这里返回 true 表示"这份入参/工具名
		// 是**新**的、而这条调用的事件已经落过盘"。此时必须以 IsNew 形态再通告一次
		// onToolCall，由事件层 mergeToolUseIntoTask 就地补全那条 tool_use。
		//
		// 为什么不能只在本地记录：此前这条链路**只喂审批**（toolInputs 备忘录），
		// 事件流拿到的仍是开工时那条空壳 —— 于是同一份命令"审批卡上有、时间线上没有"。
		// 这正是"审批有命令但时间线看不出改了什么"以及"任务文件变更为空"的共同上游。
		freshInput := a.rememberToolInputFresh(toolCallID, updTitle, rawIn)
		a.cbMu.RLock()
		fn := a.onToolCall
		a.cbMu.RUnlock()
		if fn != nil {
			info := ToolCallUpdateInfo{
				SessionID: sid, ToolCallID: toolCallID,
				IsNew: false,
			}
			if updTitle != "" {
				info.Title = updTitle
			}
			if u.ToolCallUpdate.Status != nil {
				info.Status = string(*u.ToolCallUpdate.Status)
			}
			if updKind != "" {
				info.Kind = updKind
			}
			// 工具入参/输出（RawOutput 在 completed/failed 时承载结果，→ EventToolResult.Result）。
			info.RawInput = rawIn
			info.RawOutput = rawAnyToJSON(u.ToolCallUpdate.RawOutput)
			// 结果里的图片（read_image 才有）。
			//
			// ⚠️ 工具名要**自己取**：dsh 的 ToolCallUpdate 常常只带 Status/Content、
			// 不再重复 Title。此时 updTitle 是空串，若拿它判白名单，图片会被静默丢掉
			// （表现：时间线上 tool_result 只有一行文字信封，永远没有图）。
			// 补全规则与"tool_result 缺工具名"一致：回查同 ToolCallID 的开工记录。
			imgName := updTitle
			if imgName == "" {
				if memo, ok := a.toolInput(toolCallID); ok {
					imgName = memo.Title
				}
			}
			info.Images = toolCallImages(imgName, u.ToolCallUpdate.Content)
			// 诊断：只有"这条更新到底有没有带内容"这一件事能从这行看出来。
			// 没有它，图片链路的失败表现是**完全静默**的（工具结果照常有、只是没图），
			// 2026-10-23 就因为无法区分"agent 没发 Content"与"我们没解析"而多绕了一圈。
			if len(u.ToolCallUpdate.Content) > 0 {
				a.logger.Debug("acp tool content",
					zap.String("tool_call_id", toolCallID),
					zap.String("tool", imgName),
					zap.Int("items", len(u.ToolCallUpdate.Content)),
					zap.Int("images", len(info.Images)),
					zap.String("shapes", describeToolContent(u.ToolCallUpdate.Content)))
			}
			fn(info)
			// 补全通告：IsNew=true 让事件层走"合并进已有那条"，而不是又追加一条。
			// 只在真有新入参/新工具名时发，避免每次状态变更都多推一份 task_updated。
			if freshInput && (info.Status == "" || info.Status == "pending" || info.Status == "in_progress") {
				info.IsNew = true
				fn(info)
			}
		}
	case u.UsageUpdate != nil:
		// 上下文用量（UNSTABLE 扩展；dsh-acp 每次 assistant message 后推一条）。
		//
		// 只上报 Used/Size 有意义的样本：Size<=0 说明 agent 不知道上下文窗口
		// （协议里 Size 是必填，但实现可能给 0），此时"占用了 x/0"是个荒谬的
		// 显示，宁可整条丢弃 —— 前端据此保持"暂无用量"而不是渲染错数。
		if u.UsageUpdate.Size <= 0 {
			a.logger.Debug("acp usage update ignored (no context window size)",
				zap.Int("used", u.UsageUpdate.Used), zap.Int("size", u.UsageUpdate.Size))
			return nil
		}
		a.cbMu.RLock()
		ufn := a.onUsage
		a.cbMu.RUnlock()
		if ufn != nil {
			info := UsageInfo{
				SessionID: sid,
				Used:      u.UsageUpdate.Used,
				Size:      u.UsageUpdate.Size,
			}
			// Cost 是指针：nil = agent 没报（区别于报了 0）。
			if c := u.UsageUpdate.Cost; c != nil {
				info.HasCost = true
				info.CostUSD = c.Amount
			}
			ufn(info)
		}
		a.logger.Debug("acp usage update",
			zap.Int("used", u.UsageUpdate.Used), zap.Int("size", u.UsageUpdate.Size))
	case u.Plan != nil:
		// ACP Agent Plan：每次带完整 entries，客户端整表替换（见协议 Agent Plan）。
		entries := make([]PlanEntry, 0, len(u.Plan.Entries))
		for _, e := range u.Plan.Entries {
			entries = append(entries, PlanEntry{
				Content:  e.Content,
				Priority: string(e.Priority),
				Status:   string(e.Status),
			})
		}
		a.cbMu.RLock()
		pfn := a.onPlan
		a.cbMu.RUnlock()
		if pfn != nil {
			pfn(PlanUpdate{SessionID: sid, Entries: entries})
		}
	case u.CurrentModeUpdate != nil:
		modeID := string(u.CurrentModeUpdate.CurrentModeId)
		a.modeMu.Lock()
		a.modeState.CurrentID = modeID
		a.modeMu.Unlock()
		a.emitModeUpdate(sid, modeID)
	}
	// UserMessageChunk / AvailableCommands 等暂不处理。
	return nil
}

// toolCallMemo 一次 tool_call 记住的东西：工具名 + 入参。
//
// 两者必须一起存：审批请求里 dsh **两样都不发**，而分级链的第一道门
// （applyToolKindFix）按工具名查表、第二道门（DowngradeReadonlyPermission）
// 按命令原文判定 —— 少任何一样，整条链就退化成"一律 L2 弹卡"。
type toolCallMemo struct {
	// Title 是工具名（dsh 的 tool_call.title = event.data.name，如 "pwsh"）。
	Title string
	// RawInput 是工具入参 JSON（含 shell 命令的 command 字段）。
	RawInput json.RawMessage
}

// rememberToolInput 记下一次工具调用的**工具名与入参**，供后续审批补齐。
//
// **空入参不覆盖已有记录**：同一个 toolCallId 会先来 ToolCall（带完整入参）再来
// 若干 ToolCallUpdate（多数只带状态，RawInput 为空）。若用空值覆盖，就会把先到的
// 命令原文抹掉 —— 那时审批恰好排在 update 之后，就会拿不到命令。
// Title 同理：空 title 不覆盖已记下的名字。
//
// toolCallId 为空时同样丢弃：没有键就无法关联，存了也永远查不到。
//
// 写入后**广播**唤醒可能正在等这个 id 的审批方（见 toolInputWait）。
func (a *ACPAgent) rememberToolInput(toolCallID, title string, raw json.RawMessage) {
	a.rememberToolInputFresh(toolCallID, title, raw)
}

// rememberToolInputFresh 同 rememberToolInput，并报告"这次带来的入参/工具名是不是新的"。
//
// 调用方（SessionUpdate 的 ToolCallUpdate 分支）需要它来决定是否向事件层发一次补全通告：
// 备忘录里本来就有同一份入参时没必要再推一遍 task_updated。
//
// 判据是"与已记下的**不同**"，而不是"非空"：agent 会在多个 update 里重复带同一份入参，
// 每次都算新的话，一次工具调用能触发好几次补全推送。
func (a *ACPAgent) rememberToolInputFresh(toolCallID, title string, raw json.RawMessage) bool {
	if toolCallID == "" {
		return false
	}
	title = strings.TrimSpace(title)
	if title == "" && rawInputEffectivelyEmpty(raw) {
		return false // 两样都空（含 `{}`）：没什么可记的，也别无谓地唤醒等待方
	}
	a.toolInputsMu.Lock()
	defer a.toolInputsMu.Unlock()
	if a.toolInputs == nil { // 兜底：未经构造器直接 new(ACPAgent) 的单测
		a.toolInputs = make(map[string]toolCallMemo)
	}
	memo := a.toolInputs[toolCallID]
	fresh := false
	if title != "" && memo.Title != title {
		memo.Title = title
		fresh = true
	}
	// `{}` / null 视作空：Cursor 的 status-only update 常带空对象，
	// 若覆盖已合成的 file_path，反馈派生会再次丢路径。
	if !rawInputEffectivelyEmpty(raw) && string(memo.RawInput) != string(raw) {
		memo.RawInput = raw
		fresh = true
	}
	if !fresh {
		return false // 老样子：不覆盖、不广播，也不唤醒等待方
	}
	a.toolInputs[toolCallID] = memo
	a.initToolInputCond()
	a.toolInputCond.Broadcast()
	return true
}

// toolInput 查一个 toolCallId 记录的工具名与入参。第二个返回值为 false 表示"没记过"——
// 调用方据此维持保守判级，**不要**把它当成"这条命令没有副作用"。
//
// 本函数**只看当下**，不等待；需要等待请用 toolInputWait。
func (a *ACPAgent) toolInput(toolCallID string) (toolCallMemo, bool) {
	if toolCallID == "" {
		return toolCallMemo{}, false
	}
	a.toolInputsMu.Lock()
	defer a.toolInputsMu.Unlock()
	memo, ok := a.toolInputs[toolCallID]
	if !ok || (memo.Title == "" && len(memo.RawInput) == 0) {
		return toolCallMemo{}, false
	}
	return memo, true
}

// toolInputWaitTimeout 审批侧等待 tool_call 入参的上限。
//
// 取值理由：dsh 侧 `drainUpdates()` + acp-go-sdk 的通知屏障已把差距压到
// "同一批数据的两个回调"级别（实测都是同秒内），正常应在毫秒级到达。
// 300ms 足够覆盖调度抖动，又短到用户察觉不到（审批卡本来就要人反应几秒）。
//
// ⚠️ 超时**不是失败**，而是"退回保守判级"：命令取不到 ⇒ 维持 execute/L2 ⇒
// 仍然弹卡让人判断。宁可多问一次，也不猜。
const toolInputWaitTimeout = 300 * time.Millisecond

// toolInputWait 查 toolCallId 记下的工具名与入参，**没到就等一小会儿**（见 toolInputWaitTimeout）。
//
// 为什么必须等：SessionUpdate（写索引）与 RequestPermission（读索引）在 pieqi
// 内部是并发的。协议层的顺序保证（dsh 的 drainUpdates、SDK 的通知屏障）只覆盖
// "线上先发完 update 再发请求"，**不覆盖 pieqi 两个回调的处理完成顺序**。
// 实测（2026-10-07 12:39:37）审批就曾跑赢自己的 tool_call，导致卡片上没有命令原文。
//
// 实现用 sync.Cond 而非轮询/sleep：
//   - 写入方（rememberToolInput）在拿到入参时 Broadcast，等待方立刻醒来 ——
//     命中时**零延迟**，不会像固定 sleep 那样每次都白等；
//   - 超时用 time.AfterFunc 定时 Broadcast（Cond 没有原生超时），
//     醒来后重新判断条件即可。
//
// 返回 false 表示"等到超时也没来" —— 调用方维持保守判级。
func (a *ACPAgent) toolInputWait(toolCallID string) (toolCallMemo, bool) {
	if toolCallID == "" {
		return toolCallMemo{}, false
	}
	a.toolInputsMu.Lock()

	// 快路径：已经在索引里（绝大多数情况）。
	if memo, ok := a.toolInputs[toolCallID]; ok && (memo.Title != "" || len(memo.RawInput) > 0) {
		a.toolInputsMu.Unlock()
		return memo, true
	}

	a.initToolInputCond()
	deadline := time.Now().Add(toolInputWaitTimeout)
	// 定时广播：Cond 无原生超时，用 AfterFunc 在到点时唤醒去重新判断。
	timer := time.AfterFunc(toolInputWaitTimeout, func() {
		a.toolInputsMu.Lock()
		if a.toolInputCond != nil {
			a.toolInputCond.Broadcast()
		}
		a.toolInputsMu.Unlock()
	})
	defer timer.Stop()

	for {
		memo, ok := a.toolInputs[toolCallID]
		if ok && (memo.Title != "" || len(memo.RawInput) > 0) {
			a.toolInputsMu.Unlock()
			return memo, true
		}
		// 已关闭（Close 把 toolInputs 置 nil）：不会再有新入参了，立刻返回。
		// 缺这条判断的话，等待方会一路 Wait 到超时 —— 不影响正确性，
		// 但会让关闭路径白等 300ms，且日志里多出误导性的超时告警。
		if a.toolInputs == nil {
			a.toolInputsMu.Unlock()
			return toolCallMemo{}, false
		}
		if !time.Now().Before(deadline) {
			a.toolInputsMu.Unlock()
			return toolCallMemo{}, false // 超时：等不到了，退回保守判级
		}
		a.toolInputCond.Wait() // 等 Broadcast（新入参到达 或 超时唤醒）
	}
}

// permissionTitleFromRawInput 在 agent 没给 ToolTitle 时，从 RawInput 的结构化字段
// 补一个可读标题。当前只覆盖 fetch（url/uri/query）。
//
// 为什么不覆盖 execute：那一路已有 commandFromRawInput 回填链（只读降级也依赖它）；
// fetch 没有 command 可查，此前只能显示裸 kind。补 URL 的收益最大，且这段结果
// 不进入任何分级判定——判错的代价只是卡片文字不准，不会影响放行。
func permissionTitleFromRawInput(kind string, raw []byte) string {
	if kind != "fetch" || len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range []string{"url", "uri", "query"} {
		s, _ := m[k].(string)
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		const maxRunes = 160
		if r := []rune(s); len(r) > maxRunes {
			s = string(r[:maxRunes]) + "…"
		}
		return "Fetch " + s
	}
	return ""
}

// codeBuddyBacktickCommand 从 CodeBuddy 权限请求的反引号 title 还原命令原文。
//
// 完整性校验（fail-closed）：title 必须首尾各一个反引号、内部不含裸反引号，
// 且不含换行/控制字符与截断标记（… / ... / truncated / 截断）。任何无法证明
// 完整的情形返回空串——截断 title 绝不能被当成命令去做只读判定。
func codeBuddyBacktickCommand(title string) string {
	t := strings.TrimSpace(title)
	if len(t) < 3 || t[0] != '`' || t[len(t)-1] != '`' {
		return ""
	}
	inner := t[1 : len(t)-1]
	if strings.TrimSpace(inner) == "" {
		return ""
	}
	if strings.Contains(inner, "`") {
		return ""
	}
	if strings.ContainsAny(inner, "\r\n\x00") {
		return ""
	}
	low := strings.ToLower(inner)
	if strings.Contains(inner, "…") || strings.Contains(inner, "...") ||
		strings.Contains(low, "truncated") || strings.Contains(inner, "截断") {
		return ""
	}
	return inner
}

// normalizeCodeBuddyShellPermission 修复 CodeBuddy 权限请求形态：
// 非沙箱路径下 CodeBuddy 的 Bash 请求只有反引号包裹的命令 title、缺 RawInput 且 kind 为空，
// 导致只读降级（DowngradeReadonlyPermission 只认 execute + RawInput）与 Resolver 均失效。
// 这里把命令原文回填进 RawInput.command，并归一为 Bash/execute；证明不了（截断/无命令）
// 则原样返回，保持保守人工审。
func normalizeCodeBuddyShellPermission(title string, rawInput json.RawMessage, kind string) (json.RawMessage, string, string) {
	if rawInputEffectivelyEmpty(rawInput) {
		if cmd := codeBuddyBacktickCommand(title); cmd != "" {
			if b, err := json.Marshal(map[string]string{"command": cmd}); err == nil {
				rawInput = b
			}
		}
	}
	cmd, hasCmd := commandFromRawInputThenAny(rawInput)
	if !hasCmd || strings.TrimSpace(cmd) == "" {
		return rawInput, title, kind
	}
	if strings.TrimSpace(kind) == "" {
		kind = "execute"
	}
	if codeBuddyBacktickCommand(title) != "" {
		title = "Bash"
	}
	return rawInput, title, kind
}

// RequestPermission 处理 agent 的权限请求（M3 启用；M1 无回调时自动放行）。
//
// 流程：
//  1. 由 ToolCallId 生成 ReqID（空则 uuid），注册 pending channel。
//  2. 若注册了 OnPermissionRequest 回调：通知（非阻塞）桥接层，桥接层随后调 Approve/Deny 投递响应。
//     若未注册：自动放行首个 allow 选项（M1 端到端文本测试用，等价 example 的 --yolo）。
//  3. 阻塞等响应，转换为 acp.RequestPermissionResponse 返回。
func (a *ACPAgent) RequestPermission(ctx context.Context, params acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	reqID := string(params.ToolCall.ToolCallId)
	if reqID == "" {
		reqID = uuid.New().String()
	}
	opts := toPermissionOptions(params.Options)

	a.cbMu.RLock()
	onPerm := a.onPerm
	a.cbMu.RUnlock()

	// 预置期 Bootstrap 隔离（I8）：未认领前拒绝一切权限请求，绝不走下方「无回调自动放行」。
	if a.bootstrap.Load() {
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
	}

	// 无回调：自动放行（M1 默认行为）
	if onPerm == nil {
		outcome := autoApproveOutcome(opts)
		return acp.RequestPermissionResponse{Outcome: outcome}, nil
	}

	// 有回调：注册 pending，通知，阻塞等 Approve/Deny
	ch := make(chan PermissionResponse, 1)
	a.permMu.Lock()
	a.pendingPerms[reqID] = ch
	a.permMu.Unlock()

	title := ""
	if params.ToolCall.Title != nil {
		title = *params.ToolCall.Title
	}
	// 权限链路此前**没有任何日志**，"批准了却被拒"这类事故无从定位（选项 id 是回选的，
	// 答错 id agent 只会静默当作未批准）。这里把请求与响应都记下来，代价是一行 Debug。
	a.logger.Debug("acp permission requested",
		zap.String("req_id", reqID),
		zap.String("session", string(params.SessionId)),
		zap.String("title", title),
		zap.String("kind", toolKindString(params.ToolCall.Kind)),
		zap.String("options", formatPermissionOptions(opts)),
	)
	// 只读降级（ADR-0008）：qodercli 把所有 shell 调用一律报 execute，于是
	// `sed -n '1,35p' f.go` 与 `rm -rf build/` 在 pieqi 眼里是同一个 ToolKind，
	// 都落 L2、都必须人工点一次。这里把**能证明只读**的命令降为 read(L0)，
	// 命中 L0 免审不再中断。证明不了的一律维持 execute（保守侧）。
	//
	// 审批链要两样东西，**都**可能缺（dsh 两样都不发）：
	//   - tool（工具名）：applyToolKindFix 按它查表（pwsh → execute）；
	//   - rawInput（命令原文）：DowngradeReadonlyPermission 按它判档。
	// 来源有两条，顺序不能反：
	//   1. 请求自带（qoder/claude 会把工具名与入参放进 RequestPermission）；
	//   2. 请求没带时，回查本会话记下的 tool_call 记录（**dsh 走这条**）。
	// 回查是**有界等待**（toolInputWait，上限 300ms）：SessionUpdate 与
	// RequestPermission 在 pieqi 内部并发，实测审批可能跑赢自己的 tool_call
	// （2026-10-07 12:39:37 的 push 就是这样，卡片上没有命令）。
	// 等不到就维持保守判级 —— 仍然弹卡，但不猜。
	rawInput := rawAnyToJSON(params.ToolCall.RawInput)
	if rawInputEffectivelyEmpty(rawInput) {
		// 空对象 `{}` / null 视作"未带 RawInput"：否则会挡住从 tool_call 备忘录回填。
		rawInput = nil
	}
	backfilledInput, backfilledTitle := false, false
	if len(rawInput) == 0 || strings.TrimSpace(title) == "" {
		if memo, ok := a.toolInputWait(reqID); ok {
			if len(rawInput) == 0 && len(memo.RawInput) > 0 {
				rawInput = memo.RawInput
				backfilledInput = true
			}
			// ★ 工具名同样必须回填：拿不到它就查不到映射表，
			// 分级链第一道门直接失效（实测 2026-10-07 15:03：我自己那两条
			// `git add; git commit` 本该 L1 免审，因 title 为空而落 L2 弹卡）。
			if strings.TrimSpace(title) == "" && memo.Title != "" {
				title = memo.Title
				backfilledTitle = true
			}
		} else {
			// 两样都没等到 ⇒ 卡片上既没工具名也没命令，人无法判断批的是什么。
			// 这条 Warn 是**可观测性**的关键：没有它，"为什么这张卡没信息"
			// 只能靠翻协议流量反推。
			a.logger.Warn("acp permission has no tool/command text (waited, then gave up)",
				zap.String("req_id", reqID),
				zap.String("agent", a.cfg.AgentType),
				zap.String("tool", title),
				zap.String("kind", toolKindString(params.ToolCall.Kind)),
				zap.Duration("waited", toolInputWaitTimeout),
			)
		}
	}
	// 卡片信息兜底（2026-11-23 23:28 实例）：cursor 的 fetch 请求只带 RawInput，
	// 既没有 ToolTitle，也没有可回查的 tool_call 记忆（fetch 没有 command 字段），
	// 于是等满 300ms 后卡片上只剩一个 kind，人无法判断批的是哪个 URL。
	// 只补**展示**用的标题，不参与分级判定。
	if strings.TrimSpace(title) == "" {
		title = permissionTitleFromRawInput(toolKindString(params.ToolCall.Kind), rawInput)
	}
	origKind := toolKindString(params.ToolCall.Kind)
	kind := origKind
	if normalizeAgentType(a.cfg.AgentType) == "codebuddy" {
		// CodeBuddy 非沙箱 Bash 请求：title 是反引号包裹的命令、kind 为空、RawInput 缺失；
		// 把命令回填进 RawInput 并归一为 Bash/execute，只读降级与 Resolver 才能生效。
		rawInput, title, kind = normalizeCodeBuddyShellPermission(title, rawInput, kind)
	}
	perm := PermissionRequest{
		ReqID:       reqID,
		SessionID:   string(params.SessionId),
		ToolCallID:  string(params.ToolCall.ToolCallId),
		ToolTitle:   title,
		ToolKind:    kind,
		Status:      toolCallStatusString(params.ToolCall.Status),
		RawInput:    rawInput,
		ContentText: toolCallContentText(params.ToolCall.Content),
		Options:     opts,
	}
	// 第一步：按**工具名**修正 agent 报错的 kind（toolkind_map.go）。
	// dsh 把一切写死成 other(L2)，read/grep/edit 因此全要人工点；
	// 这一步把它们纠正回真实语义。claude 报得准，不动它。
	byName := applyToolKindFix(perm, a.cfg.AgentType)
	// 第二步：按**命令原文**做只读降级（ADR-0008）。
	// 必须在第一步之后 —— 降级只认 execute，dsh 的 other 若没先被纠正，
	// 这一步会直接 return，名字修正就白做了（顺序见 toolkind_map.go 的说明）。
	perm = DowngradeReadonlyPermission(byName)
	if backfilledInput || backfilledTitle {
		// 回填成功的证据：没有这条日志，就无法区分"dsh 补上了工具名/命令"
		// 与"本来就没有、维持保守判级"——审批行为会变得无法解释。
		a.logger.Debug("acp permission backfilled from tool call",
			zap.String("req_id", reqID),
			zap.Bool("title", backfilledTitle),
			zap.Bool("raw_input", backfilledInput),
			zap.String("command", commandFromRawInput(rawInput)),
		)
	}
	onPerm(perm)
	if perm.ToolKind != origKind {
		a.logger.Debug("acp permission kind adjusted",
			zap.String("req_id", reqID),
			zap.String("agent", a.cfg.AgentType),
			zap.String("tool", title),
			zap.String("from", origKind),
			zap.String("to", perm.ToolKind),
			zap.String("command", commandFromRawInput(perm.RawInput)),
		)
	}

	select {
	case resp := <-ch:
		a.logger.Debug("acp permission resolved",
			zap.String("req_id", reqID),
			zap.Bool("selected", resp.Selected),
			zap.String("option", resp.OptionID),
		)
		return acp.RequestPermissionResponse{Outcome: toACPOutcome(resp, opts)}, nil
	case <-ctx.Done():
		a.takePending(reqID)
		a.notifyPermissionEnded(reqID, true)
		a.logger.Debug("acp permission cancelled by ctx", zap.String("req_id", reqID), zap.Error(ctx.Err()))
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, ctx.Err()
	case <-a.done:
		a.takePending(reqID)
		a.notifyPermissionEnded(reqID, true)
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, errors.New("acp: agent exited during permission request")
	}
}

// ReadTextFile 实现 acp.Client：按会话 workDir 代读文本文件。
//
// 握手已声明 Fs.ReadTextFile=true；若仍返回不支持，codebuddy / Cursor 等走
// client FS 的 Read 会直接 Internal error。路径必须落在 workDir（或 agent 自有数据根，
// 见 fsExtraRoots）内。
//
// ★ 行尾归一化（CRLF → LF，2026-12-08）：codebuddy 的 Edit 是
// `readTextFile → 精确 indexOf(old_string) → writeTextFile` 三步，匹配器**不做任何
// 行尾宽容**（dist/codebuddy.js 的 applyTextReplacementWithLocation 直接 indexOf）；
// 而模型给出的 old_string 恒为 LF。Windows 上文件普遍是 CRLF ⇒ 按原样返回时
// 每个 Edit 都必然命中 "The provided `old_string` does not appear in the file"。
// 归一化只影响 agent 看到的文本，磁盘行尾由 WriteTextFile 按原风格还原。
func (a *ACPAgent) ReadTextFile(ctx context.Context, params acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	// 预置期 Bootstrap 隔离（I8）：未认领前不代读任何宿主文件。
	if a.bootstrap.Load() {
		return acp.ReadTextFileResponse{}, toACPFileError(ErrBootstrapMode)
	}
	var path string
	var b []byte
	if a.sandbox {
		// M2-9 / 2.5：沙箱任务宿主代读必须经 SandboxFS（CheckRead→SecretDeny→同句柄读）；
		// 缺服务时 fail-closed，绝不回退到宿主裸 os.ReadFile。
		if a.sandboxFS == nil {
			return acp.ReadTextFileResponse{}, toACPFileError(errors.New(
				"sandbox mode requires filesystem service for read_text_file"))
		}
		resolved, err := a.resolveSessionPath(params.Path)
		if err != nil {
			return acp.ReadTextFileResponse{}, toACPFileError(err)
		}
		canonical, data, err := a.sandboxFS.ReadTextFile(ctx, resolved)
		if err != nil {
			return acp.ReadTextFileResponse{}, toACPFileError(fmt.Errorf("sandbox read %s: %w", resolved, err))
		}
		path = strings.TrimSpace(canonical)
		if path == "" {
			path = resolved
		}
		b = data
	} else {
		var err error
		path, err = a.resolveSessionPath(params.Path)
		if err != nil {
			return acp.ReadTextFileResponse{}, toACPFileError(err)
		}
		b, err = os.ReadFile(path)
		if err != nil {
			return acp.ReadTextFileResponse{}, toACPFileError(fmt.Errorf("read %s: %w", path, err))
		}
	}
	content := normalizeLineEndings(string(b))
	if params.Line != nil || params.Limit != nil {
		content = sliceTextLines(content, params.Line, params.Limit)
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

// WriteTextFile 实现 acp.Client：按会话 workDir 代写文本文件。
//
// 握手已声明 Fs.WriteTextFile=true。codebuddy 的 Write 工具经 client FS 落盘；
// 旧 stub 返回 ErrNotSupported ⇒ 时间线上 Write 全是 "Internal error"，真实写入被迫改走 Bash，
// 反馈面板 FileChange 也跟着空（Bash 不纳入派生）。路径锁在 workDir + agent 自有数据根内
// （见 fsExtraRoots：它写自己的 memory 目录是正常行为，不该被当成越界）。
//
// 落盘前按原文件行尾风格还原（见 restoreLineEndings）：读侧把 CRLF 折成 LF 给 agent，
// 写侧必须折回去，否则一次 Edit 就把整文件行尾翻成 LF。
func (a *ACPAgent) WriteTextFile(ctx context.Context, params acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	// 预置期 Bootstrap 隔离（I8）：未认领前不代写任何宿主文件。
	if a.bootstrap.Load() {
		return acp.WriteTextFileResponse{}, toACPFileError(ErrBootstrapMode)
	}
	path := ""
	if a.sandbox {
		// M2-9a：沙箱任务宿主代写以 Filesystem Service 为准（ValidateWrite → 同句柄写入）。
		// 沙箱代写以 SandboxFS 为准；路径先经会话路径归一化校验。
		if a.sandboxFS == nil {
			return acp.WriteTextFileResponse{}, toACPFileError(errors.New(
				"sandbox mode requires filesystem service for write_text_file"))
		}
		resolved, err := a.resolveSessionPath(params.Path)
		if err != nil {
			return acp.WriteTextFileResponse{}, toACPFileError(err)
		}
		// M2-9d 状态子目录策略：agent 私有配置只允许写状态子目录/精确状态文件，
		// 拒绝写 CLAUDE.md / agents/ / commands/ 等指令文件（防持久化后门）。
		if !a.sandboxWriteAllowed(resolved) {
			return acp.WriteTextFileResponse{}, toACPFileError(fmt.Errorf(
				"sandbox write rejected: %s is not a writable state path for agent config", resolved))
		}
		body := restoreLineEndings(resolved, params.Content)
		canonical, err := a.sandboxFS.WriteTextFile(ctx, resolved, []byte(body))
		if err != nil {
			return acp.WriteTextFileResponse{}, toACPFileError(fmt.Errorf("sandbox write %s: %w", resolved, err))
		}
		path = canonical
		if path == "" {
			path = resolved
		}
	} else {
		// 非沙箱保持 main 行为：会话路径校验 + 应用内写盘。
		var err error
		path, err = a.resolveSessionPath(params.Path)
		if err != nil {
			return acp.WriteTextFileResponse{}, toACPFileError(err)
		}
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return acp.WriteTextFileResponse{}, toACPFileError(fmt.Errorf("mkdir %s: %w", dir, err))
			}
		}
		content := restoreLineEndings(path, params.Content)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return acp.WriteTextFileResponse{}, toACPFileError(fmt.Errorf("write %s: %w", path, err))
		}
	}
	a.logger.Debug("acp writeTextFile",
		zap.String("path", path),
		zap.Int("bytes", len(params.Content)),
	)
	return acp.WriteTextFileResponse{}, nil
}

// normalizeLineEndings 把 CRLF 折成 LF：交给 agent 的文本视图统一为 LF。
// 单独成函数是为了让「读归一化 / 写还原」这对动作在测试里能各自钉住。
func normalizeLineEndings(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// restoreLineEndings 在落盘前把 LF 还原成目标文件原有的行尾风格。
//
// 为什么需要它：ReadTextFile 把 CRLF 归一化成 LF 交给 agent，agent 改完写回的是
// 纯 LF；若直接落盘，一次 Edit 就会把整个文件的行尾翻转 —— .bat / .ps1 会真的坏掉，
// 非 git 管理的文件也会多出一整片无关 diff。判据只看"原文件是否 CRLF 风格"：
//   - 原文件含 CRLF 且新内容不含 \r ⇒ 全部还原成 CRLF（含混行尾文件，统一到 CRLF）；
//   - 原文件不存在（新建）或本来就是 LF ⇒ 原样写入，不做任何改写。
//
// 新内容里**已经**含 \r 时不动：那是 agent 自己按原样保留的行尾（它可能只改了部分行），
// 再转一遍会得到 \r\r\n。
func restoreLineEndings(path, content string) string {
	if strings.Contains(content, "\r") {
		return content
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return content
	}
	if !strings.Contains(string(existing), "\r\n") {
		return content
	}
	return strings.ReplaceAll(content, "\n", "\r\n")
}

// resolveSessionPath 把 agent 给的路径归一化到 workDir / fsExtraRoots 内（main 语义）。
func (a *ACPAgent) resolveSessionPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("empty file path")
	}
	workDir := strings.TrimSpace(a.workDir)
	if workDir == "" {
		return "", fmt.Errorf("no workspace yet for fs path %q", p)
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(workDir, filepath.FromSlash(p))
	}
	abs = filepath.Clean(abs)
	if cursorPathWithin(workDir, abs) {
		return abs, nil
	}
	roots := a.fsExtraRoots()
	for _, root := range roots {
		if cursorPathWithin(root, abs) {
			return abs, nil
		}
	}
	return "", &fsPathError{path: abs, workDir: workDir, roots: roots}
}

// fsExtraRoots 返回除 workDir 外允许 agent 读写的自有目录。
//
// 只认**当前 agent 自己的**那一个：不放行别的 agent 的家目录（跨 agent 越权），
// 也不放行任意 TEMP（那才是真的放开手）。映射缺失（未知 agent 类型）时返回 nil，
// 行为与修复前完全一致。
func (a *ACPAgent) fsExtraRoots() []string {
	// M2-9d：沙箱模式只允许写任务私有 HOME/agent 配置目录（来自 SandboxEnv），
	// 绝不使用宿主 os.UserHomeDir()/宿主私有目录。
	if a.sandbox {
		return a.sandboxPrivateRoots()
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	var dir string
	switch a.cfg.AgentType {
	case "codebuddy":
		dir = ".codebuddy"
	case "claude":
		dir = ".claude"
	case "qoder":
		dir = ".qoder"
	case "cursor":
		dir = ".cursor"
	case "dsh":
		dir = ".dsh"
	}
	if dir == "" {
		return nil
	}
	return []string{filepath.Join(home, dir)}
}

// fsPathError：agent 要读写的路径既不在 workDir、也不在它的自有数据根内。
//
// 单独成型是为了把它翻成**可读的 JSON-RPC 错误**（见 toACPFileError）。此前一律
// 走 fmt.Errorf，被 SDK 的 toReqErr 包成 `{"message":"Internal error","data":{"error":...}}`，
// 而 agent 侧只取 message ⇒ 它看到的永远是 "Internal error"，只能靠猜。
type fsPathError struct {
	path    string
	workDir string
	roots   []string
}

func (e *fsPathError) Error() string {
	allowed := e.workDir
	if len(e.roots) > 0 {
		allowed += ", " + strings.Join(e.roots, ", ")
	}
	return fmt.Sprintf("path %q is outside the writable workspace; allowed roots: %s", e.path, allowed)
}

// toACPFileError 把内部错误翻成 JSON-RPC 错误，**原因写进 message**。
//
// 为什么必须进 message：codebuddy 的 callRead/callWrite 只取 error.message 拼成
// "Write error: …"（dist/codebuddy.js 的 catch 分支），data 里的细节它不展示；
// SDK 的 toReqErr 又固定把 message 写成 "Internal error"。两者叠加的结果是
// 模型永远不知道自己为什么写不进去。
func toACPFileError(err error) error {
	if err == nil {
		return nil
	}
	var re *acp.RequestError
	if errors.As(err, &re) {
		return re
	}
	return &acp.RequestError{Code: -32602, Message: err.Error()}
}

// sliceTextLines 按 1-based line / limit 切文本（ACP ReadTextFile 语义；与 SDK 示例一致）。
func sliceTextLines(content string, line, limit *int) string {
	lines := strings.Split(content, "\n")
	start := 0
	if line != nil && *line > 0 {
		start = *line - 1
		if start > len(lines) {
			start = len(lines)
		}
	}
	end := len(lines)
	if limit != nil && *limit > 0 && start+*limit < end {
		end = start + *limit
	}
	return strings.Join(lines[start:end], "\n")
}

// CreateTerminal 实现 acp.Client：M1 不支持 terminal 系列。
func (a *ACPAgent) CreateTerminal(ctx context.Context, params acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, ErrNotSupported
}

// KillTerminal 实现 acp.Client。
func (a *ACPAgent) KillTerminal(ctx context.Context, params acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, ErrNotSupported
}

// TerminalOutput 实现 acp.Client。
func (a *ACPAgent) TerminalOutput(ctx context.Context, params acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, ErrNotSupported
}

// ReleaseTerminal 实现 acp.Client。
func (a *ACPAgent) ReleaseTerminal(ctx context.Context, params acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, ErrNotSupported
}

// WaitForTerminalExit 实现 acp.Client。
func (a *ACPAgent) WaitForTerminalExit(ctx context.Context, params acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, ErrNotSupported
}

// --- 辅助 ---

// LastMCPFilter 返回最近一次 NewSession 应用的 MCP 过滤结果（副本）。
func (a *ACPAgent) LastMCPFilter() MCPFilterResult {
	a.mcpMu.Lock()
	defer a.mcpMu.Unlock()
	res := a.lastMCPFilter
	res.Allowed = append([]MCPServer{}, res.Allowed...)
	res.Rejected = append([]MCPRejectedServer{}, res.Rejected...)
	return res
}

// toACPMcpServers 把我们的 MCPServer DTO 转为 acp.McpServer（stdio 形态，保持既有非沙箱出口行为）。
// stdio 传 Command/Args/Env（Command 为空时兼容旧形状的 URL 字段）。
func toACPMcpServers(in []MCPServer, sandbox bool) []acp.McpServer {
	if len(in) == 0 {
		return []acp.McpServer{}
	}
	out := make([]acp.McpServer, 0, len(in))
	for _, s := range in {
		switch MCPServerResolvedTransport(s) {
		case MCPTransportHTTP:
			out = append(out, acp.McpServer{Http: &acp.McpServerHttpInline{
				Name: s.Name, Url: s.URL, Headers: []acp.HttpHeader{},
			}})
			continue
		case MCPTransportSSE:
			out = append(out, acp.McpServer{Sse: &acp.McpServerSseInline{
				Name: s.Name, Url: s.URL, Headers: []acp.HttpHeader{},
			}})
			continue
		}
		cmd := strings.TrimSpace(s.Command)
		if cmd == "" {
			cmd = s.URL
		}
		args := append([]string{}, s.Args...)
		env := make([]acp.EnvVariable, 0, len(s.Env))
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, acp.EnvVariable{Name: k, Value: s.Env[k]})
		}
		stdio := &acp.McpServerStdio{
			Name:    s.Name,
			Command: cmd,
			Args:    args,
			Env:     env,
		}
		if !sandbox {
			// 非沙箱：_meta.alwaysLoad 让 codebuddy 立即装载并原生索引工具。
			// 沙箱内不带：实测 alwaysLoad 的急切装载会让动态服务注册整体丢失
			// （"no MCP server with this name is configured"），deferred 形态则
			// 注册保留、server 可在沙箱内实跑（N22 补验）。沙箱原生索引待 agent 侧修复。
			stdio.Meta = map[string]any{"alwaysLoad": true}
		}
		out = append(out, acp.McpServer{Stdio: stdio})
	}
	return out
}

// toPermissionOptions 把 acp.PermissionOption 列表转为本适配器 DTO。
// Kind 在入口处归一（allow-once → allow_once），后续 pick / 免审只认规范值。
func toPermissionOptions(in []acp.PermissionOption) []PermissionOption {
	out := make([]PermissionOption, 0, len(in))
	for _, o := range in {
		out = append(out, PermissionOption{
			ID:   string(o.OptionId),
			Name: o.Name,
			Kind: NormalizePermissionKind(string(o.Kind)),
		})
	}
	return out
}

// formatPermissionOptions 把选项列表压成 "id(allow_once),id2(reject_once)" 形式，仅供日志。
// 必须能一眼看出 agent 给了哪些 optionId —— 回选错了 id 是"批准被当成拒绝"的唯一原因。
func formatPermissionOptions(opts []PermissionOption) string {
	parts := make([]string, 0, len(opts))
	for _, o := range opts {
		parts = append(parts, o.ID+"("+o.Kind+")")
	}
	return strings.Join(parts, ",")
}

// autoApproveOutcome 无回调时的自动放行：选首个 allow_once，次选 allow_always；
// Kind 全空时按 OptionId 模糊匹配 allow。都选不出则 Cancelled（宁可不干，不错选 reject）。
// （有回调的路径走 core.pickAllowOption，同一套归一。）
func autoApproveOutcome(opts []PermissionOption) acp.RequestPermissionOutcome {
	if id, ok := PickAllowOptionID(opts); ok {
		return acp.NewRequestPermissionOutcomeSelected(acp.PermissionOptionId(id))
	}
	return acp.NewRequestPermissionOutcomeCancelled()
}

// toACPOutcome 把审批响应转为 ACP outcome。
// Selected=true → 选中该 OptionID；Selected=false → Cancelled。
func toACPOutcome(resp PermissionResponse, opts []PermissionOption) acp.RequestPermissionOutcome {
	if resp.Selected && resp.OptionID != "" {
		return acp.NewRequestPermissionOutcomeSelected(acp.PermissionOptionId(resp.OptionID))
	}
	return acp.NewRequestPermissionOutcomeCancelled()
}

// toolKindString 安全取 *acp.ToolKind 的字符串值（空指针返回空串）。
// RequestPermission 的 ToolCall 字段是 acp.ToolCallUpdate，其 Kind/Status 为指针。
func toolKindString(k *acp.ToolKind) string {
	if k == nil {
		return ""
	}
	return string(*k)
}

// toolCallStatusString 安全取 *acp.ToolCallStatus 的字符串值（空指针返回空串）。
func toolCallStatusString(s *acp.ToolCallStatus) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

// enrichRawInputWithLocations 把 ACP locations[].path 合成进工具入参。
//
// Cursor Agent CLI 的 Edit File / Write File：title 有工具名，locations 有路径，
// rawInput 却经常是 `{}`。不合成时 EventToolUse.Input 无路径 ⇒ DeriveFileChanges
// 跳过 ⇒ 反馈面板「本轮变化」恒空（会话 dfb4722a 实测 29 次 Edit File 全丢）。
//
// 规则：raw 里已有可识别路径字段则不动；否则写入 file_path（与 claude/dsh 同口径）。
func enrichRawInputWithLocations(raw json.RawMessage, locs []acp.ToolCallLocation) json.RawMessage {
	path := ""
	for _, loc := range locs {
		if p := strings.TrimSpace(loc.Path); p != "" {
			path = p
			break
		}
	}
	if path == "" {
		return raw
	}
	if rawInputHasFilePath(raw) {
		return raw
	}
	obj := map[string]any{}
	s := strings.TrimSpace(string(raw))
	if s != "" && s != "null" && s != "{}" {
		_ = json.Unmarshal(raw, &obj) // 解析失败就从空 map 起步
		if obj == nil {
			obj = map[string]any{}
		}
	}
	obj["file_path"] = path
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return b
}

// rawInputHasFilePath 入参里是否已有派生层能认的路径字段。
func rawInputHasFilePath(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var in struct {
		FilePath    string `json:"file_path"`
		FilePathAlt string `json:"filePath"`
		Path        string `json:"path"`
		Filename    string `json:"filename"`
		Notebook    string `json:"notebook_path"`
		OldPath     string `json:"old_path"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return false
	}
	return in.FilePath != "" || in.FilePathAlt != "" || in.Path != "" ||
		in.Filename != "" || in.Notebook != "" || in.OldPath != ""
}

// rawInputEffectivelyEmpty nil / null / {} 都算空（Cursor 常用 {} 当"没入参"）。
func rawInputEffectivelyEmpty(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == "{}"
}

// rawAnyToJSON 把 any 序列化为 json.RawMessage，供 EventToolUse.Input / 审批 RawInput 等使用。
//   - nil 或 typed nil（如装在 any 里的 *T(nil)）返回 nil，避免输出 "null"。
//   - string 视作已序列化的 JSON，直接转，避免 json.Marshal 二次编码加引号。
//   - 其他类型走 json.Marshal，失败返回 nil。
func rawAnyToJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	// 排除 typed nil（指针/map/slice/chan/func/interface 装在 any 里为 nil 的情形）。
	if rv := reflect.ValueOf(v); rv.IsValid() {
		switch rv.Kind() {
		case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func, reflect.Interface:
			if rv.IsNil() {
				return nil
			}
		}
	}
	if s, ok := v.(string); ok {
		return json.RawMessage(s)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// newLineCollector 构造一个把每行输出写到 logger（warn 级）的 io.Writer，
// 用作 agent 子进程的 stderr 收集器，避免 stderr 输出丢失又不会刷屏。
func newLineCollector(logger *zap.Logger, label string) io.Writer {
	return &lineCollector{logger: logger, label: label}
}

type lineCollector struct {
	logger *zap.Logger
	label  string
	mu     sync.Mutex
	buf    []byte
}

func (lc *lineCollector) Write(p []byte) (int, error) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.buf = append(lc.buf, p...)
	for {
		idx := -1
		for i, b := range lc.buf {
			if b == '\n' {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		line := string(lc.buf[:idx])
		lc.buf = lc.buf[idx+1:]
		if line != "" {
			lc.logger.Warn(lc.label, zap.String("line", line))
		}
	}
	return len(p), nil
}
