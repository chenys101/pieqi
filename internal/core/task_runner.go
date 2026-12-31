package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/agent/transport"
	"pieqi/internal/config"
	"pieqi/internal/exechide"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// TaskRunner 跑单个 Task 的 claude 子进程：建 worktree -> 注入 PreToolUse hook settings
// -> spawn claude（stream-json）-> 解析事件 -> 状态转换 -> Publish。
// PreToolUse hook 经 HookService 阻塞等人类决策。
type TaskRunner struct {
	logger           *zap.Logger
	store            *TaskStore
	wm               *WorktreeManager
	bus              *EventBus
	hooks            *HookService
	sysPrompt        string
	permissionMode   string
	cleanupWorktrees bool
	useWorktrees     bool // false：不建 git worktree，cwd=项目根（各 agent 自管隔离时）

	// allowConcurrentRepo 个人开发并发模式：同仓允许多个沙箱/非沙箱会话并行，
	// 放开混合模式互斥、同仓单沙箱会话锁、员工项目执行锁与 W2 cross-task 冻结。
	// 默认 false（严格模式，测试与多用户场景保持原有串行/互斥口径）。
	allowConcurrentRepo atomic.Bool

	// hook 注入：仅 permissionMode==bypassPermissions 时写 settings.json
	execPath       string   // pieqi 可执行文件绝对路径，os.Executable() 取
	port           int      // 主进程端口，hook 子进程回连 /internal/hook 用
	hookTools      []string // 拦截的工具名，如 ["Bash","Write","Edit","NotebookEdit","PowerShell"]
	hookTimeoutSec int      // hook 等决策上限（秒），应 ≥ HookService 超时

	// pendingMu/pendingImages 是"某任务首轮待发的图片"，只在内存里过一手。
	//
	// 为什么不挂在 model.Task 上：图片本体是几百 KB~几 MB 的大块数据，而 Task
	// 要整体落盘并在 task_updated 里全量下发（见 model.TaskEvent.Images 的说明）。
	// 放在这里让"图片从不进任务文件"成为**结构上**的事实，而不是靠各处自觉。
	// 取用见 takePendingImages（取后即清：图片只属于发起的那一轮）。
	pendingMu     sync.Mutex
	pendingImages map[string][]agent.ImageInput

	// 每项目并发上限：maxConcurrent<=0 表示不限制
	maxConcurrent int
	projSems      sync.Map // projectID -> *semaphore

	// notify IM 回执回调（由 Bridge 注入，避免循环依赖）。
	// task 进 waiting_input/完成/失败时，若有 OriginChannel 则往原渠道 push 通知。
	notify func(task *model.Task, text string)

	// feedback Checkpoint 捕获（Feedback P0，p0-design.md §3.4）；
	// nil = 未接线（测试/旧部署），捕获钩子全部 no-op。
	feedback *FeedbackStore

	// sandboxFS 沙箱任务 Filesystem Service 提供者（M2-9）；nil = 沙箱任务写入口 fail-closed。
	sandboxFS sandboxFSProvider
	// sandboxFSCloser M3-4：任务终态/取消/失败时回收该任务 fs-helper 子进程（nil = 无回收器）。
	sandboxFSCloser func(taskID string)

	// auditSink 沙箱独立审计通道（M2-12a）；nil = 不改变现状（不强制新审计库）。
	auditSink sandbox.AuditSink
	// sandboxPreStartGate 沙箱任务运行前门（M5-6：启动前 doctor 重验等）；nil = 不改变现状。
	sandboxPreStartGate func(context.Context, *model.Task) error
	// sandboxLeaseMaterialize 沙箱任务/新 Attempt worktree 就绪后的 LeasePlan 自动生成与物化钩子（M5-6 auto-lease）。
	sandboxLeaseMaterialize func(context.Context, *model.Task) error
	// sandboxCleanup 沙箱任务终态/取消/失败回收钩子（M5-6）；nil = 不改变现状。
	sandboxCleanup func(*model.Task) error
	// sandboxRepoSessionRelease 沙箱会话进程退出后释放同仓单会话锁（2.3）。
	sandboxRepoSessionRelease func(taskID string)
	// sandboxCleanupMu/sandboxCleaned 守护沙箱终态回收幂等：key = taskID + attempt，
	// 同一 Attempt 的终态路径与会话关闭回调并发/重复触发时只执行一次有效清理。
	sandboxCleanupMu sync.Mutex
	sandboxCleaned   map[string]struct{}
	// sandboxCloseMu/sandboxPreCleanupClose 标记「正在为终态清理做同步 Close」的任务：
	// 该 Close 触发的 onAgentSessionClosed 不抢先清理，由终态路径在 Close 返回后执行，
	// 保证可观测的严格顺序 Close 完成 → Cleanup。
	sandboxCloseMu         sync.Mutex
	sandboxPreCleanupClose map[string]int
	// 2.4 沙箱多轮生命周期：终态只回 idle（保留 lease/ACL/secret/fs-helper/worktree/锁），
	// 显式删除/TTL/孤儿/环境失效才按 0.1 顺序销毁；取消走 cancelling→settling→idle。
	sandboxLifecycleMu         sync.Mutex
	sandboxLifecycle           map[string]*sandboxLifecycleState
	sandboxIdleTTL             time.Duration
	sandboxCancelSettleTimeout time.Duration
	sandboxHasResources        func(*model.Task) bool
	sandboxAttemptRetired      func(*model.Task) bool
	sandboxDataRoot            string
	sandboxHostEnv             []string
	// sandboxStartupReclaimMu/sandboxStartupReclaimPending 启动对账识别出、但清理失败
	// （如宿主 git 写门禁被同仓活跃会话占用）的旧进程终态沙箱任务，由 idle reaper tick
	// 退避重试（带次数上限）。
	sandboxStartupReclaimMu      sync.Mutex
	sandboxStartupReclaimPending map[string]startupReclaimPendingEntry
	// sandboxStartupReconcileMu 串行化启动对账（后台）与 reaper tick 重试，避免并发清理同一任务。
	sandboxStartupReconcileMu sync.Mutex
	// sandboxStartupReconcileStarted 保证后台启动对账只拉起一次；WG 供关闭/测试等待完成。
	sandboxStartupReconcileStarted bool
	sandboxStartupReconcileWG      sync.WaitGroup

	// poolMetricFirstRequest 记录已打过 first_model_request 的任务（只在首次模型请求打点，
	// 续问/保活轮次不重打）；显式删任务时摘除。口径见 sandbox_pool_metrics.go。
	poolMetricFirstRequest sync.Map // taskID -> struct{}

	// Phase 2 预热租约池（Prepared Lease；flag 默认关闭，sandboxPool==nil = 未接入）：
	//   sandboxPool 池状态机；sandboxRT 池物化/回收/同仓锁所用运行时（AttachTaskRunner 注入）；
	//   poolClaims 已认领（ready→claiming，key=leaseID=taskID）待 run 消费的 Lease。
	sandboxPoolMu sync.Mutex
	sandboxPool   *PreparedLeasePool
	sandboxRT     *SandboxRuntime
	poolClaims    map[string]SandboxPoolLease

	// requirements 协作平面回流钩子（Fix→重验→Resolve）；nil = 短路径 / 未接线。
	requirements *RequirementStore

	// memoryExtractor 员工记忆异步提取器（P1-A / AC-11.1）；nil = 未接线。
	memoryExtractor *BotMemoryExtractor

	// botResolver / mcpRegistry 员工 P1-B：按任务来源 bot 解析 MCP 绑定并注入
	// SessionConfig.MCP 与任务级只读白名单；nil = 未接线（零回归）。
	botResolver BotResolver
	mcpRegistry *MCPRegistry

	// docValidatorFactory 节点完成判据的校验器构造；nil = 真实 exec（newDocValidator）。
	// 单测据此注入 fake exec，避免真跑 node 子进程（R3 / TK-04）。
	docValidatorFactory func(workDir string) docValidator

	// ACP 路径（Task 4.4）：agentMgr 非空且 useACP=true 时 run 走 AgentManager 驱动；
	// 否则保持 Phase 1 claude -p 路径。新增字段零值默认走旧路径，不破坏 Phase 1。
	agentMgr        agentRunner // nil = Phase 1 claude -p 路径（默认）
	useACP          bool
	permTimeout     time.Duration // ACP 路径 WirePermission 提醒间隔；<=0 用默认（2h，源自 pieqi.hook_timeout）
	approvalMaxWait time.Duration // 审批等待总上限；<=0 用 core.DefaultApprovalMaxWait（24h）

	// transportMu/claudeTransport 当前 claude 传输（sdk-bridge/print；M1-7 沙箱准入门禁）。
	transportMu     sync.RWMutex
	claudeTransport string

	// ACP 路径免审名单：ToolKind 命中即自动放行（不中断等人工审批）。
	// 由全局偏好（core.SettingsStore）推导，**运行期可改** —— 所以必须加锁：
	// 设置页 PATCH 与"某个任务刚好在建会话"是并发事件。
	// 语义：改动只影响**之后**创建的会话；已开始的会话沿用建会话时的判定
	// （中途换白名单会让同一个任务前后两轮适用不同规则，比"晚一轮生效"更难解释）。
	autoApproveMu sync.RWMutex
	autoApprove   []string

	// trustedRecipes 跨会话可信命令配方（Settings.TrustedRecipes）。
	// 与 autoApprove 同锁、同"只影响之后会话"语义。
	trustedRecipes []string

	// localExecuteOK 本机回环探活免审（Settings.AutoApproveLocalExecute，ADR-0020）。
	localExecuteOK bool

	// dnd 免打扰判定（main.go 传 settings.InDND）。nil = 不启用。
	// 命中时审批**只排队、不推送** —— 决定本身照常产生，只是不打断你。
	dnd func() bool

	// e2eBrowserPath 沙箱真机 e2e 钉版浏览器目录解析器（main.go 传
	// settingsStore.Get().E2EBrowserPath 的闭包，热改下次建会话即生效）。
	// nil / 空 = 未配置：不注入 PIEQI_E2E_BROWSER，沙箱 e2e 通道停用。
	e2eBrowserPath func() string

	// accountLockedUntil 沙箱账户锁定退避窗口（见 sandbox_lockout.go）。
	// 启动/doctor 命中 sandbox_account_locked 时记录；窗口内调度器跳过沙箱候选。
	accountLockedMu    sync.Mutex
	accountLockedUntil time.Time

	// doctorUnhealthyUntil 沙箱 doctor 不健康熔断窗口（见 sched_p1_delta.go）。
	doctorUnhealthyMu    sync.Mutex
	doctorUnhealthyUntil time.Time

	// fixEnvProbe 环境探针注入点（见 fix_env_probe.go）；nil = 默认真实探针。
	// fixEnvProbeResults 按 taskID#attempt 缓存结果（探针每 Attempt 只跑一次，事件只记一次）。
	fixEnvProbeMu      sync.Mutex
	fixEnvProbe        func(*model.Task) FixEnvProbeResult
	fixEnvProbeResults map[string]FixEnvProbeResult

	// promptCancelRecover prompt cancelled 自动续跑预算（见 prompt_cancel_recover.go）。
	// 按 taskID+Attempt 计；对端取消整轮不再直接 failTask。
	promptCancelMu      sync.Mutex
	promptCancelRecover map[string]promptCancelState

	// netRetry 模型网关瞬断退避重试预算（见 net_retry.go）。按 taskID+Attempt 计。
	netRetryMu sync.Mutex
	netRetry   map[string]netRetryState

	wireMu sync.Mutex
	wires  map[string]*acpWires // taskID -> ACP 路径的 wire 句柄

	// permWireMu/permWireDecorator 可选的 PermissionWire 创建后注入点（默认 nil = 不变）。
	// 生产 main 不接线；隔离测试 harness 用它按任务注入 sandbox 引擎/审计 sink。
	permWireMu        sync.RWMutex
	permWireDecorator func(task *model.Task, pw *PermissionWire)
	// sessionBinder 会话 id 回填/清空通知（39bcf023 会话层生产接线）；nil = no-op。
	sessionBinder func(taskID, sessionID string)

	// turns 每任务串行 turn 队列（见 turn_queue.go）：并发 Resume/续问排队执行，
	// 不再同时打进同一会话把正在跑的任务撞成 failed。
	turnMu sync.Mutex
	turns  map[string]*turnQueue

	// 项目级执行锁（见 project_lock.go / UC-6）：同一 ProjectPath 的 turn 串行。
	// 只对 bot 对话任务生效（OriginBotID 非空）——这类任务 WorktreePath=ProjectPath，
	// 多个 turn 会真的在同一个工作目录里改文件；面板任务各有独立 worktree，不串行。
	// nil = 未接线（默认），行为与加锁前一致。
	projectLocks  *ProjectLock
	projectLockTO time.Duration
	turnLockMu    sync.Mutex
	turnLocks     map[string]*ProjectLockHandle // taskID -> 当前 turn 持有的锁

	mu      sync.Mutex
	running map[string]*liveProc // taskID -> 活跃进程

	// titleInflight 正在生成标题的任务（见 title.go）。每次进程启动一个实例即可：
	// 它的全部意义是"同一任务别并发生成两次"，不是一个需要跨重启保持的事实。
	titleInflight *TitleInFlight

	// 标题兜底后端的命令行（空 = "claude" + 默认参数，见 title.go）。
	// 只给测试用来把一个必然失败的/可控的进程塞进去 —— 否则"失败必须留痕"这条
	// 回归**依赖本机 claude 装没装、凭据有没有效**，在 CI 上会时红时绿。
	titleClaudeBinary string
	titleClaudeArgs   []string

	// 沙箱标题会话：经同一份传输分派器路由到任务自己的沙箱（Named Pipe）。
	titleTransportFactory transport.Factory
	titleSessMu           sync.Mutex
	titleSess             map[string]*titleSessionEntry
	titleDestroyed        map[string]struct{}

	// 只给 DAG 调度单测注入：nil = 走真实 Start（会拉起 agent 进程）。
	// 调度本身要验证的是「谁被激活/谁被门禁挡住」，不该让测试依赖本机 agent。
	startPlannedFn func(context.Context, *model.Task)

	// R3 周期补拉（reconcile.go）：
	//   reconcileCfg  周期/阈值（main 从 config.reconcile.* 注入；零值走 30s 默认）。
	//   reconcileBusy 防重入：上一轮没跑完时本轮直接让位（不保护票状态 —— 票的并发
	//                 唯一性由 ActivatePlanned 的锁内 CAS 保证）。
	//   reconcileSkip 同票同因去重：只在首次/原因变化时记事件，避免空转刷屏。
	reconcileCfg    ReconcileConfig
	reconcileBusy   atomic.Bool
	reconcileSkipMu sync.Mutex
	reconcileSkip   map[string]string
}

type liveProc struct {
	taskID string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	cancel context.CancelFunc
	done   chan struct{} // claude 进程退出
}

// agentRunner 抽象 TaskRunner 所需的 AgentManager 能力。
// 生产由 *agent.AgentManager 实现；测试注入 fake。方法签名须与 *agent.AgentManager 完全一致。
type agentRunner interface {
	Open(ctx context.Context, taskID, projectID string, cfg agent.SessionConfig) (agent.AgentAdapter, bool, error)
	// Run 发一轮 prompt；model 是**本轮**要用的模型（空 = 沿用会话当前路由）。
	// 只有支持 TurnModelSetter 的 adapter（ACP 系）会消费它，其余静默忽略。
	Run(ctx context.Context, taskID, prompt, turnModel string) error
	// RunRich 同 Run，但可附带本轮要一起发出的图片（空 = 纯文本，语义与 Run 一致）。
	// 只有实现 RichPromptSender 的 adapter（ACP 系）能收；其余在 images 非空时明确报错。
	RunRich(ctx context.Context, taskID, prompt, turnModel string, images []agent.ImageInput) error
	Cancel(ctx context.Context, taskID string) error
	Close(taskID string) error
	CloseWithReason(taskID, reason string) error
	Adapter(taskID string) agent.AgentAdapter
	// SessionID 返回 task 的 sessionID（无则 ""）。runACP 持久化真实 session ID 时用它取
	// NewSession 返回的句柄，喂给 adapter.RealSessionID 拿到真实协议/claude session ID。
	SessionID(taskID string) string
	// SupportsImagePrompt 报告该 task 的会话能否接收图片 prompt（对端 ACP 握手时声明）。
	// 无会话/对端没声明 → false。供 API 决定要不要把加图入口暴露给前端。
	SupportsImagePrompt(taskID string) bool
	// SetOnSessionClosed 注册会话关闭回调：reaper 空闲回收 / Cancel / 删任务 / 关停时触发，
	// TaskRunner 借此清理会话级资源（unwire + 延迟 worktree 清理）；reason 见 agent.SessionClose*。
	SetOnSessionClosed(fn func(taskID, reason string))
}

// acpWires 一个 ACP 任务注册的 wire 句柄集合（runACP 注册，结束/取消时拆卸）。
type acpWires struct {
	delta *DeltaHandle
	perm  *PermissionWire
	tool  *ToolCallHandle
	// usage 可能为 nil —— 该 agent 不上报上下文用量（见 WireUsage）。
	usage *UsageHandle
	// goal 可能为 nil —— 该 agent 没有 goal 状态事件（见 WireGoal 的选择性）。
	goal *GoalHandle
	// plan / mode 可能为 nil —— print 路径或不实现对应 Reporter。
	plan *PlanHandle
	mode *ModeHandle
}

// NewTaskRunner 创建 runner。
// execPath/port/hookTools/hookTimeoutSec 用于往 worktree 注入 PreToolUse hook settings；
// 仅 permissionMode=="bypassPermissions" 时注入（plan 模式下 claude 自身会 ask）。
// maxConcurrent 为每项目并发上限，<=0 表示不限制。
// worktree 基准分支按目标仓库现算（origin/HEAD → main → master → HEAD），不走全局配置。
func (tr *TaskRunner) SetTitleTransportFactory(f transport.Factory) {
	if tr == nil {
		return
	}
	tr.titleSessMu.Lock()
	tr.titleTransportFactory = f
	tr.titleSessMu.Unlock()
}

func NewTaskRunner(logger *zap.Logger, store *TaskStore, wm *WorktreeManager, bus *EventBus, hooks *HookService, sysPrompt, permissionMode string, cleanupWorktrees bool, execPath string, port int, hookTools []string, hookTimeoutSec, maxConcurrent int) *TaskRunner {
	if permissionMode == "" {
		permissionMode = "bypassPermissions"
	}
	if hookTimeoutSec <= 0 {
		hookTimeoutSec = 1800 // 30min，与 HookService 默认对齐
	}
	tr := &TaskRunner{
		logger:           logger,
		store:            store,
		wm:               wm,
		bus:              bus,
		hooks:            hooks,
		sysPrompt:        sysPrompt,
		permissionMode:   permissionMode,
		cleanupWorktrees: cleanupWorktrees,
		useWorktrees:     true, // 可由 SetUseWorktrees 关掉
		execPath:         execPath,
		port:             port,
		hookTools:        hookTools,
		hookTimeoutSec:   hookTimeoutSec,
		maxConcurrent:    maxConcurrent,
		running:          make(map[string]*liveProc),
		wires:            make(map[string]*acpWires),
		turns:            make(map[string]*turnQueue),
		titleInflight:    NewTitleInFlight(),
	}
	// 四指标埋点：OS 层等锁窗口接到 core 的指标出口（口径只在 sandbox_pool_metrics.go）。
	tr.installPoolMetricsHooks()
	// hook 触发时置 waiting_input（hook 是 waiting_input 的权威信号，见 plan A.6）
	if hooks != nil {
		hooks.SetOnPending(func(taskID, toolUseID, toolName, summary string) {
			tr.setWaitingInput(taskID, toolUseID, toolName, summary)
			tr.emitHookPermissionPending(taskID, toolUseID, toolName)
		})
		hooks.SetOnDecision(func(taskID, decisionID, toolName, decision, reason string) {
			tr.emitHookPermissionDecision(taskID, decisionID, toolName, decision, reason)
		})
		// S2c：hook 路径与 ACP 路径一致的超时语义——提醒不拒绝；达总上限才以
		// approval timeout 终止任务（归 infra）。
		hooks.SetOnTimeoutNotice(func(taskID, decisionID, toolName, summary, kind string, waited, maxWait time.Duration) {
			tr.emitHookTimeoutNotice(taskID, decisionID, toolName, summary, kind, waited, maxWait)
			if kind == "expired" {
				tr.failTask(taskID, approvalTimeoutError(maxWait, toolName))
			}
		})
	}
	return tr
}

// SetNotifier 注入 IM 回执回调（由 Bridge 调用，避免 TaskRunner->Bridge 循环依赖）。
// task 进 waiting_input/完成/失败时回调被触发；notify 可为 nil（无 IM 渠道时）。
func (tr *TaskRunner) SetNotifier(fn func(task *model.Task, text string)) {
	tr.notify = fn
}

// SetBotResolver 注入 bot 查询器（MCP 绑定解析 / 任务来源 bot）；nil-safe。
func (tr *TaskRunner) SetBotResolver(b BotResolver) {
	if tr != nil {
		tr.botResolver = b
	}
}

// SetMCPRegistry 注入 MCP 注册表（员工 P1-B 生产注入）；nil-safe。
func (tr *TaskRunner) SetMCPRegistry(r *MCPRegistry) {
	if tr != nil {
		tr.mcpRegistry = r
	}
}

// SetBotMemoryExtractor 注入员工记忆异步提取器（P1-A）；nil-safe。
func (tr *TaskRunner) SetBotMemoryExtractor(e *BotMemoryExtractor) {
	tr.memoryExtractor = e
}

// triggerMemoryExtract 在任务终态回调路径异步触发记忆提取（宿主进程执行，
// 不依赖沙箱对 ~/.pieqi 的读写权限，AC-9.4；异步不阻塞回执，AC-11.1）。
func (tr *TaskRunner) triggerMemoryExtract(task *model.Task) {
	if tr == nil || tr.memoryExtractor == nil || task == nil || task.OriginBotID == "" {
		return
	}
	tr.memoryExtractor.OnTaskTerminal(task)
}

// SetFeedbackStore 注入 FeedbackStore（Feedback P0）。nil-safe：不调用即关闭 Checkpoint 捕获。
func (tr *TaskRunner) SetFeedbackStore(fs *FeedbackStore) {
	tr.feedback = fs
}

// SetRequirementStore 注入协作平面回流（Issue/Fix/重验）；nil-safe。
func (tr *TaskRunner) SetRequirementStore(rs *RequirementStore) {
	tr.requirements = rs
}

// SetUseWorktrees 是否由 pieqi 建 git worktree。false 时 cwd=项目根，把隔离交给宿主 agent。
func (tr *TaskRunner) SetUseWorktrees(v bool) {
	tr.useWorktrees = v
}

// SetAllowConcurrentRepo 个人开发并发模式（sandbox.allow_concurrent_repo）：
// true 时同仓允许多个沙箱/非沙箱会话并行执行；保留各 attempt 自己的 ACL/租约。
func (tr *TaskRunner) SetAllowConcurrentRepo(v bool) {
	if tr == nil {
		return
	}
	tr.allowConcurrentRepo.Store(v)
}

func (tr *TaskRunner) concurrentRepoAllowed() bool {
	return tr != nil && tr.allowConcurrentRepo.Load()
}

// SetProjectLock 接入项目级执行锁（UC-6）。pl 为 nil 或 timeout<=0 用默认上限。
// 生产在 main.go 接线；单测不接线时锁行为完全不存在，既有路径零影响。
func (tr *TaskRunner) SetProjectLock(pl *ProjectLock, timeout time.Duration) {
	if timeout <= 0 {
		timeout = DefaultProjectLockTimeout
	}
	tr.turnLockMu.Lock()
	tr.projectLocks = pl
	tr.projectLockTO = timeout
	tr.turnLockMu.Unlock()
}

// needsProjectLock 判断本轮是否要拿项目锁。
//
// 只锁定「在 ProjectPath 原地执行」的 bot 对话任务（OriginBotID 非空、TK-05 建）。
// 面板任务默认各有独立 worktree，互不改同一工作目录，加锁只会白白串行化整机任务
// —— design §5.5 的回滚边界也要求锁不外溢到面板链路。
func needsProjectLock(task *model.Task) bool {
	return task != nil && task.OriginBotID != "" && strings.TrimSpace(task.ProjectPath) != ""
}

// acquireTurnLock 为一次 turn 获取项目锁。
//
// 返回 false 表示本轮不应继续（已把任务判失败，或等待期间任务已被取消）。
// 同一个 task 重复调用是幂等的：turn 队列保证同 task 至多一轮在跑，这里只是
// 防御性兜底（见 turn_queue.go）。
func (tr *TaskRunner) acquireTurnLock(task *model.Task) bool {
	if task == nil {
		return true
	}
	tr.turnLockMu.Lock()
	pl := tr.projectLocks
	timeout := tr.projectLockTO
	_, already := tr.turnLocks[task.ID]
	tr.turnLockMu.Unlock()
	if pl == nil || tr.concurrentRepoAllowed() || !needsProjectLock(task) || already {
		return true
	}

	waitStart := time.Now()
	handle, err := pl.AcquireWithWait(context.Background(), task.ProjectPath, timeout, func() {
		tr.notifyProjectQueued(task)
		tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
			Text: fmt.Sprintf("等待项目执行锁：前面有同项目任务在跑，本轮排队（等待上限 %s）", timeout.Round(time.Second))})
	})
	if err != nil {
		waited := time.Since(waitStart)
		msg := "获取项目执行锁失败：" + err.Error()
		if errors.Is(err, ErrProjectLockTimeout) {
			msg = fmt.Sprintf("前面还有任务在同一个项目里执行（等待 %s 未轮到本轮，上限 %s），请稍后再试。",
				waited.Round(time.Second), timeout.Round(time.Second))
			tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
				Text: fmt.Sprintf("项目执行锁等待超时（已等待 %s，上限 %s）", waited.Round(time.Second), timeout.Round(time.Second))})
		}
		tr.logger.Warn("project lock acquire failed",
			zap.String("task", task.ID), zap.String("project", task.ProjectPath), zap.Error(err))
		tr.failTask(task.ID, msg)
		return false
	}

	// 等锁期间任务可能已被取消 / 删除：拿到锁也不该复活它。
	if cur, ok := tr.store.Get(task.ID); !ok || cur == nil || cur.Status == model.TaskCancelled {
		handle.Release()
		return false
	}

	tr.turnLockMu.Lock()
	if tr.turnLocks == nil {
		tr.turnLocks = make(map[string]*ProjectLockHandle)
	}
	tr.turnLocks[task.ID] = handle
	tr.turnLockMu.Unlock()
	return true
}

// notifyProjectQueued 在等待项目锁时回一条「排队中」回执（AC-19.2）。
// 只由 AcquireWithWait 的首次 busy 回调触发一次；拿到锁开始执行时不再重复刷屏。
func (tr *TaskRunner) notifyProjectQueued(task *model.Task) {
	if tr == nil || task == nil || tr.notify == nil {
		return
	}
	blocker := tr.findProjectLockBlocker(task)
	var text string
	if blocker != "" {
		text = fmt.Sprintf("⏳ 排队中：前面还有任务 #%s 在同一个项目里执行，轮到本轮会自动开始。", shortID(blocker))
	} else {
		text = "⏳ 排队中：前面还有任务在同一个项目里执行，轮到本轮会自动开始。"
	}
	tr.notify(task, text)
}

// findProjectLockBlocker 找当前占用同一项目锁的前序任务 id。
// 先查本进程持有的 turnLocks（最准确，含尚未 transition 的任务），
// 再回落任务库里同项目 running 的最新任务（跨进程场景）。
func (tr *TaskRunner) findProjectLockBlocker(task *model.Task) string {
	if tr == nil || task == nil || strings.TrimSpace(task.ProjectPath) == "" {
		return ""
	}
	clean, _ := projectLockKey(task.ProjectPath)

	tr.turnLockMu.Lock()
	for tid, h := range tr.turnLocks {
		if tid == task.ID || h == nil {
			continue
		}
		if h.ProjectPath() == clean {
			tr.turnLockMu.Unlock()
			return tid
		}
	}
	tr.turnLockMu.Unlock()

	if tr.store == nil {
		return ""
	}
	var hit *model.Task
	for _, t := range tr.store.List() {
		if t == nil || t.ID == task.ID || t.Status != model.TaskRunning {
			continue
		}
		c, _ := projectLockKey(t.ProjectPath)
		if c != clean {
			continue
		}
		if hit == nil || t.UpdatedAt.After(hit.UpdatedAt) {
			hit = t
		}
	}
	if hit != nil {
		return hit.ID
	}
	return ""
}

// releaseTurnLock 释放该任务当前 turn 的项目锁（没有则空操作）。
// 从 transition 的 waiting_input / 终态分支调用 —— 状态先落盘、后释放，
// 紧接着的下一轮读到的就是已释放的样子（design U-21）。
func (tr *TaskRunner) releaseTurnLock(taskID string) {
	tr.turnLockMu.Lock()
	handle := tr.turnLocks[taskID]
	delete(tr.turnLocks, taskID)
	tr.turnLockMu.Unlock()
	if handle != nil {
		handle.Release()
	}
}

// ensureTaskWorktree 若尚无 WorktreePath：use_worktrees 开则 git worktree add（仓库外同级 .worktrees）；
// 关则 cwd=项目根（WorktreePath=ProjectPath），不替 agent 定隔离目录。
// 已登记路径但目录不存在：项目根 → 明确失败；独立 worktree → 重建，禁止静默用死 cwd。
func (tr *TaskRunner) ensureTaskWorktree(ctx context.Context, task *model.Task, project *model.Project) (*model.Task, error) {
	if task == nil {
		return nil, fmt.Errorf("nil task")
	}
	forceWorktree := sandboxRequiresWorktree(task)
	if forceWorktree {
		if !tr.useWorktrees {
			return nil, &sandbox.LayoutError{Code: sandbox.LayoutCodeWorktreeRequired,
				Detail: "sandbox task requires worktree but use_worktrees=false"}
		}
		if task.WorktreePath != "" && sameLayoutPath(task.WorktreePath, task.ProjectPath) {
			return nil, &sandbox.LayoutError{Code: sandbox.LayoutCodeWorktreeRequired,
				Detail: "sandbox task WorktreePath equals project root"}
		}
	}
	if task.WorktreePath != "" {
		if worktreeDirPresent(task.WorktreePath) {
			if task.IsSandbox() && strings.TrimSpace(task.ProjectPath) != "" && !sameLayoutPath(task.WorktreePath, task.ProjectPath) {
				if err := sandbox.ValidateWorktreeGitDirPointer(task.WorktreePath, task.ProjectPath); err != nil {
					return nil, err
				}
			}
			return task, nil
		}
		projRoot := strings.TrimSpace(task.ProjectPath)
		if projRoot == "" && project != nil {
			projRoot = strings.TrimSpace(project.RepoPath)
		}
		sameAsProject := filepath.Clean(task.WorktreePath) == filepath.Clean(projRoot)
		if !tr.useWorktrees || sameAsProject {
			return nil, fmt.Errorf("task cwd missing: %s", task.WorktreePath)
		}
		tr.logger.Info("worktree path missing; recreating",
			zap.String("task", task.ID), zap.String("path", task.WorktreePath))
		// 落下去重建；旧分支可能已随 Cleanup 删掉。
	}
	var wtPath string
	if !tr.useWorktrees {
		wtPath = strings.TrimSpace(task.ProjectPath)
		if wtPath == "" && project != nil {
			wtPath = strings.TrimSpace(project.RepoPath)
		}
		if wtPath == "" {
			return nil, fmt.Errorf("project path required when use_worktrees=false")
		}
		// 首次写入只记路径；已登记却丢目录的闸在上方 sameAsProject 分支。
	} else {
		if tr.wm == nil {
			return nil, fmt.Errorf("worktree manager not wired")
		}
		p, err := tr.wm.Create(withHostGitAllowedTask(ctx, task.ID), project, task.ID)
		if err != nil {
			return nil, err
		}
		wtPath = p
	}
	updated, err := tr.store.Update(task.ID, func(t *model.Task) bool {
		if t.WorktreePath == wtPath {
			return false
		}
		t.WorktreePath = wtPath
		return true
	})
	if err != nil {
		return nil, err
	}
	if updated == nil {
		// 路径未变（重建到同一目录）仍返回当前 task。
		if t, ok := tr.store.Get(task.ID); ok && t != nil {
			updated = t
		} else {
			updated = task
		}
	}
	if forceWorktree {
		if sameLayoutPath(updated.WorktreePath, updated.ProjectPath) {
			return nil, &sandbox.LayoutError{Code: sandbox.LayoutCodeWorktreeRequired,
				Detail: "sandbox task worktree resolved to project root"}
		}
		if err := sandbox.ValidateWorktreeGitDirPointer(updated.WorktreePath, updated.ProjectPath); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

// worktreeDirPresent 任务 cwd / worktree 目录是否仍在磁盘上。
func worktreeDirPresent(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// projectForTask 构造 WorktreeManager 用的 Project；需求票带上 IntegrationBranch 作 BaseRef。
func (tr *TaskRunner) projectForTask(task *model.Task) *model.Project {
	p := &model.Project{ID: task.ProjectID, RepoPath: task.ProjectPath}
	if task == nil {
		return p
	}
	// M4-1：Attempt+1 以创建时固化的 AttemptBaseRef.Commit 为 worktree 基点
	//（合入 tip 快照；为空时回落到需求集成分支/默认基线）。
	if task.AttemptBaseRef != nil && strings.TrimSpace(task.AttemptBaseRef.Commit) != "" {
		p.BaseRef = strings.TrimSpace(task.AttemptBaseRef.Commit)
		return p
	}
	if task.RequirementID == "" || tr.requirements == nil {
		return p
	}
	if req, ok := tr.requirements.Get(task.RequirementID); ok && req != nil {
		if br := strings.TrimSpace(req.IntegrationBranch); br != "" {
			p.BaseRef = br
		}
	}
	return p
}

// ensureRequirementContext 首轮开跑前把需求上下文（含需求分支）写入 task.Prompt（幂等）。
func (tr *TaskRunner) ensureRequirementContext(task *model.Task) *model.Task {
	if task == nil || task.RequirementID == "" || tr.requirements == nil {
		return task
	}
	if promptHasReqContext(task.Prompt) {
		return task
	}
	req, ok := tr.requirements.Get(task.RequirementID)
	if !ok || req == nil {
		return task
	}
	block := FormatRequirementExecContext(req, task)
	newPrompt := AppendRequirementContext(task.Prompt, block)
	if newPrompt == task.Prompt {
		return task
	}
	updated, err := tr.store.Update(task.ID, func(t *model.Task) bool {
		if promptHasReqContext(t.Prompt) {
			return false
		}
		t.Prompt = AppendRequirementContext(t.Prompt, block)
		return true
	})
	if err != nil || updated == nil {
		task.Prompt = newPrompt
		return task
	}
	return updated
}

// captureBaseline Task 开始（Agent 尚未动工）时捕获 baseline 并持久化到 task.Baseline。
// 幂等：pre/ 已存在或 task.Baseline 已填时跳过。
func (tr *TaskRunner) captureBaseline(taskID string) {
	if tr.feedback == nil {
		return
	}
	tr.logger.Debug("captureBaseline: before store.Get", zap.String("task", taskID))
	t, ok := tr.store.Get(taskID)
	tr.logger.Debug("captureBaseline: after store.Get", zap.String("task", taskID), zap.Bool("ok", ok))
	if !ok || t == nil || t.WorktreePath == "" || t.Baseline != nil {
		return
	}
	tr.logger.Debug("captureBaseline: calling feedback.CaptureBaseline", zap.String("task", taskID))
	b := tr.feedback.CaptureBaseline(t)
	tr.logger.Debug("captureBaseline: feedback done", zap.String("task", taskID), zap.Bool("nil", b == nil))
	if b == nil {
		return // 已捕获或捕获失败
	}
	_, _ = tr.store.Update(taskID, func(x *model.Task) bool {
		if x.Baseline == nil {
			x.Baseline = b
			return true
		}
		return false
	})
	tr.logger.Debug("captureBaseline: store update done", zap.String("task", taskID))
}

// captureTurnEnd 在 Turn 结束边界（Task 终态 / 下一 EventUser 到达前）捕获 Turn 快照。
// 幂等：turnN/ 已存在时 CaptureTurnEnd 内部跳过；纯对话 Turn 不留快照。
//
// 这里同时挂了 DiffStat 固化 —— 两者都处在"任务刚写完盘"这个唯一能取到数据的时刻，
// 但**互不依赖**：feedback 为 nil 时 DiffStat 仍要固化，故对 t 的取值提到前面。
func (tr *TaskRunner) captureTurnEnd(taskID string) {
	t, ok := tr.store.Get(taskID)
	if !ok || t == nil {
		return
	}
	tr.snapshotDiffStat(t)
	if tr.feedback == nil {
		return
	}
	tr.feedback.CaptureTurnEnd(t, CurrentTurnCount(t.Events))
}

// snapshotDiffStat 固化 completed 任务的累计代码改动并写回 store。
//
// 只对 completed 生效（理由见 SnapshotDiffStat 注释）：失败/取消的改动不是有效产出，
// 计入会把概览变成一根被失败任务撑起来的柱子。
//
// 续问（终态→running→completed）会走到这里第二次：Baseline 没变，重算天然包含历史改动，
// 所以是**覆盖而不是跳过跳过**；但仍然只在统计成功（非 nil）时写，避免一次 git 抖动
// 把已有的好数据冲成空。
func (tr *TaskRunner) snapshotDiffStat(t *model.Task) {
	if t.Status != model.TaskCompleted {
		return
	}
	stat := SnapshotDiffStat(t)
	if stat == nil {
		return
	}
	if _, err := tr.store.Update(t.ID, func(it *model.Task) bool {
		it.DiffStat = stat
		return true
	}); err != nil {
		tr.logger.Warn("persist diff stat", zap.String("task", t.ID), zap.Error(err))
	}
}

// SetApprovalMaxWait 设置审批等待总上限（<=0 用 DefaultApprovalMaxWait）。
func (tr *TaskRunner) SetApprovalMaxWait(d time.Duration) {
	if tr == nil || d <= 0 {
		return
	}
	tr.approvalMaxWait = d
}

// configurePermissionWire 给 PermissionWire 注入总等待上限与达上限失败回调（ACP 路径）。
func (tr *TaskRunner) configurePermissionWire(ph *PermissionWire) {
	if tr == nil || ph == nil {
		return
	}
	if tr.approvalMaxWait > 0 {
		ph.SetApprovalMaxWait(tr.approvalMaxWait)
	}
	ph.SetOnApprovalExpired(func(taskID, reqID, toolTitle string, waited, maxWait time.Duration) {
		tr.failTask(taskID, approvalTimeoutError(maxWait, toolTitle))
	})
}

// SetAgentManager 注入 AgentManager 并启用 ACP 路径（Task 4.4）。
// useACP=true 且 mgr!=nil 时 run 走 ACP 路径；否则保持 Phase 1 claude -p 路径。
// 不改 NewTaskRunner 签名，避免动所有调用方；由 Bridge 在启用 ACP 时显式注入。
// permTimeout<=0 时 WirePermission 用其默认（2h）。
func (tr *TaskRunner) SetAgentManager(mgr agentRunner, useACP bool, permTimeout time.Duration) {
	tr.agentMgr = mgr
	tr.useACP = useACP
	tr.permTimeout = permTimeout
	// 会话关闭（含 reaper 空闲回收/Cancel/删任务/关停）时清理本侧 wires + 延迟 worktree 清理
	if mgr != nil {
		mgr.SetOnSessionClosed(tr.onAgentSessionClosed)
		// project_slot_wait 的等待起止点由会话层在槽满排队时上报（可选接口）。
		if setter, ok := mgr.(slotWaitObserverSetter); ok {
			setter.SetSlotWaitObserver(tr.onProjectSlotWait)
		}
	}
}

// SetAutoApproveTools 配置 ACP 路径免审名单（按 ToolKind 匹配，如 edit/move）。
// 命中的权限请求直接自动放行，不中断等人工审批。nil/空 = 关闭免审（全部走人工审批）。
//
// 由全局偏好（core.SettingsStore.AutoApproveTools）推导，**运行期可调用**：
// 设置页改动后经 OnChange 回调推到这里。只影响之后创建的会话。
func (tr *TaskRunner) SetAutoApproveTools(tools []string) {
	tr.autoApproveMu.Lock()
	tr.autoApprove = append([]string(nil), tools...)
	tr.autoApproveMu.Unlock()
}

// SetTrustedRecipes 配置跨会话可信命令配方。nil/空 = 不额外放行 L2。
func (tr *TaskRunner) SetTrustedRecipes(recipes []string) {
	tr.autoApproveMu.Lock()
	tr.trustedRecipes = append([]string(nil), recipes...)
	tr.autoApproveMu.Unlock()
}

// SetLocalExecuteAutoApprove 配置本机回环 HTTP 探活免审（ADR-0020）。
func (tr *TaskRunner) SetLocalExecuteAutoApprove(ok bool) {
	tr.autoApproveMu.Lock()
	tr.localExecuteOK = ok
	tr.autoApproveMu.Unlock()
}

// autoApproveList 读免审名单的副本（建会话时调用）。
func (tr *TaskRunner) autoApproveList() []string {
	tr.autoApproveMu.RLock()
	defer tr.autoApproveMu.RUnlock()
	return append([]string(nil), tr.autoApprove...)
}

func (tr *TaskRunner) trustedRecipesList() []string {
	tr.autoApproveMu.RLock()
	defer tr.autoApproveMu.RUnlock()
	return append([]string(nil), tr.trustedRecipes...)
}

func (tr *TaskRunner) localExecuteAutoApprove() bool {
	tr.autoApproveMu.RLock()
	defer tr.autoApproveMu.RUnlock()
	return tr.localExecuteOK
}

// SetDNDChecker 注入免打扰判定（main.go 传 SettingsStore.InDND 的闭包）。
// nil-safe：未注入时视为从不免打扰。
func (tr *TaskRunner) SetDNDChecker(fn func() bool) {
	tr.dnd = fn
}

func (tr *TaskRunner) inDND() bool {
	return tr.dnd != nil && tr.dnd()
}

// SetE2EBrowserPathResolver 注入沙箱 e2e 浏览器目录解析器（main.go 传
// settingsStore.Get().E2EBrowserPath 的闭包）。nil-safe：未注入 = 不注入 env。
// 与 dnd 同为"每次建会话现取"语义：设置页热改只影响之后创建的会话。
func (tr *TaskRunner) SetE2EBrowserPathResolver(fn func() string) {
	tr.e2eBrowserPath = fn
}

// semaphore 轻量计数信号量，用于每项目并发上限。
type semaphore struct {
	ch chan struct{}
}

func newSemaphore(n int) *semaphore {
	return &semaphore{ch: make(chan struct{}, n)}
}

// acquire 阻塞直到拿到一个槽位。n<=0 时 sem 为 nil，acquire 是空操作。
func (s *semaphore) acquire() {
	if s == nil {
		return
	}
	s.ch <- struct{}{}
}

// release 归还一个槽位。s 为 nil 时空操作。
func (s *semaphore) release() {
	if s == nil {
		return
	}
	select {
	case <-s.ch:
	default:
	}
}

// projectSem 返回 projectID 对应的信号量；maxConcurrent<=0 时返回 nil（不限制）。
func (tr *TaskRunner) projectSem(projectID string) *semaphore {
	if tr.maxConcurrent <= 0 {
		return nil
	}
	v, _ := tr.projSems.LoadOrStore(projectID, newSemaphore(tr.maxConcurrent))
	return v.(*semaphore)
}

// Start 异步启动一个任务：建 worktree -> spawn claude -> 流式解析。
// 调用方传入已 Create 的 task（status=pending）。
//
// 注意：任务生命周期独立于触发它的 HTTP 请求/IM 消息，故用 context.Background()
// 派生，而非调用方传入的 ctx（请求结束后 ctx 会被 cancel，会杀掉 git/claude 子进程）。
// 任务的取消由 Cancel 方法通过内部 cancel 控制。
// Start 启动一轮新任务：建 worktree -> spawn claude（stream-json）。
// ctx 仅用于派生，实际运行用 context.Background()（见 run 注释）。
// 经 submitTurn 入队（串行化，见 turn_queue.go）：同一 task 同时只会有一轮在跑。
func (tr *TaskRunner) Start(ctx context.Context, task *model.Task) {
	if err := tr.sandboxGate(task); err != nil {
		if task != nil && task.Status == model.TaskPlanned {
			tr.logger.Warn("start planned blocked: sandbox unsupported transport",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if task != nil {
			tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		}
		return
	}
	if err := tr.sandboxMixedModeGate(task); err != nil {
		if task != nil && task.Status == model.TaskPlanned {
			tr.logger.Warn("start planned blocked: sandbox mixed mode conflict",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if task != nil {
			tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		}
		return
	}
	if task != nil && task.Status == model.TaskPlanned {
		if err := tr.sandboxDoctorUnhealthyGate(task); err != nil {
			tr.logger.Warn("start planned blocked: sandbox doctor unhealthy",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if err := tr.sandboxRepoSessionBusyGate(task); err != nil {
			tr.logger.Warn("start planned blocked: sandbox repo session busy",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if err := tr.sandboxAccountLockedGate(task); err != nil {
			tr.logger.Warn("start planned blocked: sandbox account locked",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		activated, err := tr.store.ActivatePlanned(task.ID)
		if err != nil {
			if errors.Is(err, ErrNotPlanned) {
				// 并发激活输掉 CAS：别人已经把票推进了，这是正常结果，不是故障。
				tr.logger.Debug("start planned skipped: already activated",
					zap.String("task", task.ID), zap.Error(err))
				return
			}
			tr.logger.Warn("start planned blocked",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		task = activated
		tr.bus.Publish(Event{Type: "task_updated", TaskID: task.ID, Task: task})
	}
	tr.submitTurn(task.ID, func(cur *model.Task) { tr.run(context.Background(), cur, "") })
}

// StartRich 与 Start 相同，但首轮可附带图片。
//
// 图片为什么走这里而不是挂在 Task 上：图片本体是**只在这一次 spawn 用得上**的
// 大块数据，而 Task 是要整体落盘并在 WS 上全量下发的（见 model.TaskEvent.Images
// 里那条"绝不存 base64"）。把它挂在内存里的 pendingImages 上，用完即清 ——
// 这样"图片不进任务文件"是**结构上**成立的，而不是靠每处代码自觉。
//
// 元数据（类型/大小/哈希）会落到首条 user 事件上，供前端展示"这条带了图"。
// 这里**自己也写一次**（而不是假定调用方写过）：API 层创建任务时会顺手写，
// 但 StartRich 是个公开入口，谁调用它都该得到完整的记录 —— 让"带了图的 user
// 事件"只依赖一个调用点的自觉，就是等着漏。
func (tr *TaskRunner) StartRich(ctx context.Context, task *model.Task, images []agent.ImageInput) {
	if err := tr.sandboxGate(task); err != nil {
		if task != nil && task.Status == model.TaskPlanned {
			tr.logger.Warn("start planned blocked: sandbox unsupported transport",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if task != nil {
			tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		}
		return
	}
	if err := tr.sandboxMixedModeGate(task); err != nil {
		if task != nil && task.Status == model.TaskPlanned {
			tr.logger.Warn("start planned blocked: sandbox mixed mode conflict",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if task != nil {
			tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		}
		return
	}
	if task != nil && task.Status == model.TaskPlanned {
		if err := tr.sandboxDoctorUnhealthyGate(task); err != nil {
			tr.logger.Warn("start planned blocked: sandbox doctor unhealthy",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if err := tr.sandboxRepoSessionBusyGate(task); err != nil {
			tr.logger.Warn("start planned blocked: sandbox repo session busy",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		if err := tr.sandboxAccountLockedGate(task); err != nil {
			tr.logger.Warn("start planned blocked: sandbox account locked",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		activated, err := tr.store.ActivatePlanned(task.ID)
		if err != nil {
			if errors.Is(err, ErrNotPlanned) {
				tr.logger.Debug("start planned skipped: already activated",
					zap.String("task", task.ID), zap.Error(err))
				return
			}
			tr.logger.Warn("start planned blocked",
				zap.String("task", task.ID), zap.Error(err))
			return
		}
		task = activated
		tr.bus.Publish(Event{Type: "task_updated", TaskID: task.ID, Task: task})
	}
	if len(images) > 0 {
		tr.attachImageMeta(task.ID, images)
	}
	tr.setPendingImages(task.ID, images)
	tr.submitTurn(task.ID, func(cur *model.Task) { tr.run(context.Background(), cur, "") })
}

// attachImageMeta 把图片元数据补到该任务**最后一条** user 事件上（幂等）。
//
// 为什么是"最后一条 user 事件"而不是"第一条"：创建任务时 API 预置了首条 user 事件，
// 但如果调用方没写元数据，那条事件就在末尾；已经写过时这次是覆盖成同样的值。
// 覆盖而非追加，避免同一张图记两遍。
func (tr *TaskRunner) attachImageMeta(taskID string, images []agent.ImageInput) {
	meta := ImageMeta(images)
	if len(meta) == 0 {
		return
	}
	if _, err := tr.store.Update(taskID, func(t *model.Task) bool {
		for i := len(t.Events) - 1; i >= 0; i-- {
			if t.Events[i].Type == model.EventUser {
				t.Events[i].Images = meta
				return true
			}
		}
		return false // 没有 user 事件：不改（首次 prompt 的 user 事件由调用方预置）
	}); err != nil {
		tr.logger.Warn("attach image meta", zap.String("task", taskID), zap.Error(err))
	}
}

// setPendingImages 记下某任务首轮要发的图片（见 StartRich 的理由）。空切片等于清除。
func (tr *TaskRunner) setPendingImages(taskID string, images []agent.ImageInput) {
	tr.pendingMu.Lock()
	defer tr.pendingMu.Unlock()
	if len(images) == 0 {
		delete(tr.pendingImages, taskID)
		return
	}
	if tr.pendingImages == nil {
		tr.pendingImages = make(map[string][]agent.ImageInput)
	}
	tr.pendingImages[taskID] = images
}

// takePendingImages 取出并清除某任务首轮待发的图片。
//
// **取后即清**：图片只属于发起的那一轮。留着会让下一轮（续问）莫名其妙地
// 又发一遍同样的图 —— 而用户这一轮压根没传图。
func (tr *TaskRunner) takePendingImages(taskID string) []agent.ImageInput {
	tr.pendingMu.Lock()
	defer tr.pendingMu.Unlock()
	imgs := tr.pendingImages[taskID]
	delete(tr.pendingImages, taskID)
	return imgs
}

// Resume 在已结束（completed/failed/cancelled）的任务上续问：复用同一 ClaudeSessionID
// 与 worktree，用补充文本作为新 prompt 重跑一轮 claude。--session-id 让 claude 续上下文。
//
// 也接受路径 B 的 waiting_input（choice kind）：Claude 文本提问后进程已 end_turn 退出，
// 用户选完选项续跑。路径 A 的 waiting_input（approval kind）进程仍活着挂 hook channel，
// 应走 Intervene 回答那张卡。
//
// **也接受 running**（方案②排队）：提交的轮次排进该 task 的串行队列（turn_queue.go），
// 等当前轮收尾后再跑。重复提交/连发两条因此不再报错、更不再互撞把任务打死 —— 只要
// 队列还在，任何并发提交都只有"排队"一种结果，不看时序。
//
// model 是本轮要用的模型（不透明选择值）。空 = 沿用**会话当前路由**（t.Model，
// 即 POST /api/tasks/:id/model 设过的那个）；它本身是**按轮**的覆盖，只影响这一轮、
// 不落库 —— 用户可以在会话里逐条消息换模型（"发送提示词时选择模型"）。
func (tr *TaskRunner) Resume(taskID, text, turnModel string) error {
	return tr.ResumeRich(taskID, text, turnModel, nil)
}

// IsResumable 判定某任务当前是否可被 Resume 接续一轮新输入。
//
// 三种可续：
//   - 终态（completed / failed / cancelled）：常规续问；
//   - running：方案②排队，提交的轮次排进串行队列（turn_queue.go）；
//   - waiting_input(choice)：路径 B，Claude 文本提问后进程已 end_turn 退出，用户选完续跑。
//
// **waiting_input 且 CurrentDecision == nil 也算可续**（本函数存在的理由）。
// 这不是"等决策"——路径 A 的 approval 一定有 decision，因为它是
// setWaitingInput() 在**同一次 transition** 里写进 t.CurrentDecision 的，
// 二者不会分离。所以 decision 为空只可能是这两种情况：
//
//  1. **快照竞态**：任务本轮已判 waiting_input，但 CurrentDecision 还没来得及落盘
//     （或落盘后被并发读取到中间态）。此时它本质仍是"在跑的一轮"，续问即排队。
//  2. **历史脏数据**：早期版本留下的、或手工改过的文件。
//
// 两种情况都该按"可续"处理，而不是甩一句 not resumable 把任务判死：
// 判死的代价是不可逆的（用户看到 failed、必须人工介入），而放行的代价最多
// 是排一次队 —— 用户本来就在发新消息，这一轮的语义就是"排队等下一轮"。
//
// ⚠️ 这个口子**不会**放行真正的路径 A：approval 态的 decision 必然非空，
// 仍会被下面那条 Kind == choice 的分支排除，需要走 Intervene 回答那张卡。
//
// API 层 intervene 的 append_prompt 也靠它：可续 ⇒ ResumeRich（可带图排队）；
// 不可续的 approval 等待仍走 Intervene，带图必须明确 400。
func IsResumable(t *model.Task) bool {
	switch t.Status {
	case model.TaskCompleted, model.TaskFailed, model.TaskCancelled, model.TaskRunning:
		return true
	case model.TaskWaitingInput:
		// decision 为空 ⇒ 快照竞态或脏数据，按可续排队处理（见上方说明）。
		if t.CurrentDecision == nil {
			return true
		}
		// decision 非空 ⇒ 只有路径 B（choice）可续；路径 A（approval）要等 Intervene。
		return t.CurrentDecision.Kind == model.DecisionKindChoice
	}
	return false
}

// ResumeRich 与 Resume 相同，但本轮可附带图片（images 为空时与 Resume 完全一致）。
//
// 历史为何按"元数据"落事件而非 base64：见 model.TaskEvent.Images 的说明。
// 这里只负责把图**转发**给 agent，并在 user 事件上留一条可追溯的记录。
func (tr *TaskRunner) ResumeRich(taskID, text, turnModel string, images []agent.ImageInput) error {
	t, ok := tr.store.Get(taskID)
	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	if t.IsSandbox() && (tr.SandboxLifecyclePhase(taskID) == string(sandboxPhaseDestroyed) ||
		(tr.sandboxAttemptRetired != nil && tr.sandboxAttemptRetired(t))) {
		// 同步前置判定：同进程 TTL/显式销毁（lifecycle destroyed）或重启孤儿对账/Attempt+1
		// 已退休当前 Attempt（lifecycle map 重启为空）都在入队前 fail-closed，避免 API 202 后静默失败。
		return fmt.Errorf("%w: task %s sandbox attempt is destroyed or retired (idle TTL, restart orphan reconcile, explicit delete, or superseded attempt); cannot resume this task — create a new task (completed/cancelled) or the next attempt (failed)", errSandboxDestroyed, taskID)
	}
	// per-turn 没指定就回落到会话当前路由 —— 否则会话级切换（model_switch.go 改了
	// t.Model）对续问这一轮完全没有作用：空串一路传到 ACP 就是"什么都不设"，
	// agent 继续用它自己记住的旧路由，界面显示已切换而实际没换。
	if turnModel == "" {
		turnModel = t.Model
	}
	if !IsResumable(t) {
		return fmt.Errorf("task not resumable: %s", t.Status)
	}
	// claude -p 路径收不了图（stream-json 的 user 消息只有文本）。**必须在任何状态
	// 变更之前**拒绝：下面会 captureTurnEnd + appendEvent（写一条 user 记录）。
	// 若先写事件再拒，任务里就会留下一条"带了图"的记录，而图根本没发出去 ——
	// 那条记录成了假事实，日后回看会把排查引向错误方向。
	//
	// 判据为什么用 useACP/agentMgr 而不是等到最后：这条路径选择在 run() 里才定，
	// 但"能不能收图"在**排队之前**就该知道，否则用户会拿到一个 202 然后任务静默失败。
	if len(images) > 0 && !(tr.useACP && tr.agentMgr != nil) {
		return fmt.Errorf("%w: claude -p 路径不支持图片，请改用支持图片的 agent", agent.ErrImageNotSupported)
	}
	if t.WorktreePath == "" {
		return fmt.Errorf("task missing worktree, cannot resume")
	}
	// M3-6 混合模式互斥：同步前置校验。冲突是调度层面的临时拒绝（同仓另一模式任务
	// 还活跃），必须在 captureTurnEnd / appendEvent / 入队之前拦住并返回结构化错误：
	// 否则 API 先回 202，runACP/run 里的异步门禁再 destroyOnStartError 会把续问任务
	// 保活的沙箱 attempt（会话/租约/私有根）清掉，冲突消失后也无法再续问。
	if err := tr.sandboxMixedModeGate(t); err != nil {
		return err
	}

	// Turn 边界快照：只有上一轮确实已结束（终态提交）才捕获。running 中提交的排在当前轮
	// 之后，此刻 capture 只能采到**半程**状态，反而是脏数据；那一轮的快照由它自己的终态
	// 转换捕获（见 transition 内的 captureTurnEnd）。
	if t.Status != model.TaskRunning {
		tr.captureTurnEnd(taskID)
	}
	// 新一轮开始前，旧卡若已无人应答就先清掉（判据见 clearStaleDecision）：
	// 新一轮会把它覆盖成 running / 新的 CurrentDecision，但前端那张旧卡是拿 id 回投的，
	// 留着它只会让用户再点一次 no pending。
	tr.clearStaleDecision(taskID)
	// 新 EventUser = 下一 turn 起点：上一轮的 approve_turn 记忆作废。
	tr.clearTurnAutoPass(taskID)
	// 追加一条 user 事件，标记续问起点（前端渲染为右对齐气泡，与首次 prompt 一致）。
	// 带图时同时记下图片元数据（see model.TaskEvent.Images）。
	tr.appendEvent(taskID, model.TaskEvent{Type: model.EventUser, Text: text, Images: ImageMeta(images)})

	// ACP 路径（Task 5）：续问经 session/load/resume 复用已有会话上下文（M4 的 re-Open 丢失
	// 上下文限制已修复）。runACP 据 task.ACPSessionID 构造 SessionConfig.ResumeFrom 触发 load/resume。
	if tr.useACP && tr.agentMgr != nil {
		// 双保险：上轮 adapter 若仍 open（ACP 保活复用），runACP 会直接复用同一会话跑下一轮，
		// 不重新 Open/LoadSession；这里不拦（老代码拦过"use intervene"，已由保活复用取代）。
		//
		// ⚠️ 不能用 Create 时预分配的 ClaudeSessionID 证明「有 ACP 会话」——它几乎恒非空，
		// 会让首轮 Open 失败（从未落 ACPSessionID）的任务仍被当成可恢复，结果把裸「继续」
		// 丢进全新空会话（实测串到别的 transcript）。无活 adapter 且无 ACPSessionID 时仍允许
		// 续问（重试失败首轮），但 runACP 会走无历史锚点文案，而不是假装在恢复。
		hasLive := tr.agentMgr.Adapter(taskID) != nil
		hasACP := t.ACPSessionID != ""
		if !hasLive && !hasACP && strings.TrimSpace(t.Prompt) == "" {
			return fmt.Errorf("task missing session, cannot resume")
		}
		// 冷启动回执（本函数返回前，见 noteResuming）：无活会话 = 要重新 spawn agent；
		// 有 ACPSessionID 才是真恢复，否则是无对端历史的新开。实测 spawn 可静默数十秒。
		tr.noteResuming(taskID, !hasLive, hasACP)
		// 排队提交（turn_queue.go）：上一轮还没跑完时排在它后面，而不是同时打进同一会话
		// （并发第二个 Run 会被 AgentManager 拒掉，老代码据此 failTask 把任务打死）。
		tr.noteQueued(taskID, tr.submitTurn(taskID, func(cur *model.Task) {
			tr.runACP(context.Background(), cur, text, turnModel, images)
		}))
		return nil
	}

	// 原 claude -p 路径：复用同一 ClaudeSessionID 与 --resume 续上下文。
	// 不再检查"进程是否还活着"：进程活着 = 有一轮在跑 = 本轮排队等它（老代码在这里拒绝，
	// 但排队已由队列保证，见 turn_queue.go）。排队时以**轮开始时**的 task 为准（submitTurn
	// 重取），ClaudeSessionID 因此是首轮真实落库后的值，不会拿提交瞬间的旧快照去 --resume。
	if t.ClaudeSessionID == "" {
		return fmt.Errorf("task missing session, cannot resume")
	}
	// print 路径同样要 spawn 一个新进程 claude --resume 续上下文，冷启动照样静默，
	// 回执口径与 ACP 路径一致（见上面 noteResuming）。有 ClaudeSessionID 才是真恢复。
	tr.noteResuming(taskID, true, t.ClaudeSessionID != "")
	tr.noteQueued(taskID, tr.submitTurn(taskID, func(cur *model.Task) {
		tr.run(context.Background(), cur, text)
	}))
	return nil
}

// SupportsImagePrompt 报告某任务的**活会话**此刻能否接收图片 prompt。
//
// 无会话（还没跑过 / 已被空闲回收）/非 ACP 路径/对端没声明 → false。
//
// ⚠️ 这是握手级事实，不是"这个 agent 理论上能不能"。API 层在**无活会话**时
// 会回落到 agent 目录的 ImagePrompt（见 api.taskImagePrompt），否则终态续问
// 页会把加图入口藏掉，逼用户先发一条纯文本把会话拉起来。
func (tr *TaskRunner) SupportsImagePrompt(taskID string) bool {
	if !tr.useACP || tr.agentMgr == nil {
		return false
	}
	if m, ok := tr.agentMgr.(interface{ SupportsImagePrompt(string) bool }); ok {
		return m.SupportsImagePrompt(taskID)
	}
	return false
}

// HasLiveAgentSession 报告该 task 此刻是否仍挂着 agent adapter（未被空闲回收）。
//
// 与 SupportsImagePrompt 搭配：有活会话却 Supports=false → 对端真没声明，别回落目录；
// 无活会话 → API 才敢用目录 ImagePrompt 乐观显示入口（续问会重新 Open）。
func (tr *TaskRunner) HasLiveAgentSession(taskID string) bool {
	if tr.agentMgr == nil {
		return false
	}
	return tr.agentMgr.Adapter(taskID) != nil
}

// ImageMeta 把待发图片转成可落事件的元数据（**不含 base64**，见 model.TaskImage）。
//
// 导出供 API 层在创建任务时预置 user 事件用 —— 那条事件在 TaskRunner 接手之前
// 就要写好，所以这段计算不能只存在于 runner 内部。
//
// 只在这里算一次：Hash 要对 base64 解码后再摘要，重复算就是重复解码。
// 解码失败（理论上不该发生，前置校验已保证形状）时退化为"只有大小/类型"，
// 不让一个统计字段的失败阻断发图。
func ImageMeta(images []agent.ImageInput) []model.TaskImage {
	if len(images) == 0 {
		return nil
	}
	out := make([]model.TaskImage, 0, len(images))
	for _, img := range images {
		mi := model.TaskImage{MimeType: img.MimeType}
		if raw, err := base64.StdEncoding.DecodeString(img.Data); err == nil {
			mi.Bytes = len(raw)
			sum := sha256.Sum256(raw)
			mi.Hash = hex.EncodeToString(sum[:])
		}
		out = append(out, mi)
	}
	return out
}

// LiveTaskIDs 返回此刻挂在本进程上、会被重启打断的会话 id。
//
// 用于自重启交接单（见 restart_journal.go）：进程一 exit，这些会话的 agent
// 子进程与 ACP 连接全部随之中断，新进程需要据此把它们自动接回来。
//
// 判据是"子进程真的挂在本进程上"：
//   - running：正有一轮在跑，必然有子进程/连接。
//   - waiting_input(approval, 路径 A)：agent 进程活着挂在 hook channel 上。
//   - waiting_input(choice, 路径 B)：agent 已 end_turn 退出，进程本就没了 ——
//     它是**合法持久态**（隔天仍可继续选），重启对它无损，不该算被打断，
//     更不该被自动 resume（那会替用户"选"一个还没做的决定）。
func (tr *TaskRunner) LiveTaskIDs() []string {
	if tr.store == nil {
		return nil
	}
	var ids []string
	for _, t := range tr.store.List() {
		if t == nil {
			continue
		}
		switch t.Status {
		case model.TaskRunning:
			ids = append(ids, t.ID)
		case model.TaskWaitingInput:
			if t.CurrentDecision == nil || t.CurrentDecision.Kind != model.DecisionKindChoice {
				ids = append(ids, t.ID)
			}
		}
	}
	return ids
}

// 标题生成（GenerateTitleAsync / generateTitle / cleanTitle / BackfillTitles）
// 见 title.go —— 它有自己的失败语义（绝不静默）与后端优先级（任务自己的 agent 优先）。

// ResumeInterrupted 自动接续一批「被计划内自重启打断」的会话。
//
// 为什么需要它：自重启会换掉整个进程，挂在本进程上的 ACP/子进程全死。老行为是
// 一律标 failed 等人工 resume —— 用户看到的是"会话老是中断"，而已。既然重启是
// **调用方主动发起**的计划内动作，服务就有义务把它接回来。
//
// 时机：必须在 resolveRestartHandoff 判定「重启成功」之后调用。判定失败的
// （新二进制没换上）不接续 —— 那些会话的上下文可能连同旧版本一起处于未知状态，
// 让它们停在原状交给人工处理更诚实。
//
// prompt 用固定文案而非用户原文：这轮不是用户发起的，而是服务自愈。文案里带上
// 重启事实与版本，让 agent（尤其是发起重启的自迭代会话）能读到"重启已完成"
// 这个它本来无法同步获取的信号。
//
// 逐个 goroutine 起，不串行等待：冷启动 resume 每个要数十秒（实测 dsh 79s），
// 串行会让最后一个会话等上几分钟。每个任务自身的 turn 队列保证不并发撞同一会话。
func (tr *TaskRunner) ResumeInterrupted(taskIDs []string, version string) {
	tr.ResumeInterruptedWithInitiator(taskIDs, version, "")
}

// ResumeInterruptedWithInitiator 是 ResumeInterrupted 的完整版，额外知道
// "哪个会话发起了这次重启"。
//
// 为什么发起者需要一段**不同**的 prompt：它是唯一一个"自己触发了这个动作、
// 却无法知道结果"的角色 —— 它发出 POST 后进程就换了，那个响应永远不会到达。
// 用通用文案（"请继续完成你原本的任务"）会让它倾向于**再试一次**，而重试的
// 后果是把新进程也杀掉，形成重启循环。所以对发起者必须显式给出三件事：
// 重启成了、别再来一次、你看到的新进程就是你要的那个版本。
//
// initiatorID 为空（人类 curl 重启 / 无法识别）时全部走通用文案。
func (tr *TaskRunner) ResumeInterruptedWithInitiator(taskIDs []string, version, initiatorID string) {
	for _, id := range taskIDs {
		t, ok := tr.store.Get(id)
		if !ok || t == nil {
			continue
		}
		// 只在"确实被中断、需要接续"的状态上动手。用户可能在重启间隙
		// 已经手动处理过（cancel 掉），那种情况不覆盖用户的决定。
		if t.Status != model.TaskRunning && t.Status != model.TaskWaitingInput {
			continue
		}
		tr.appendEvent(id, model.TaskEvent{Type: model.EventStatus,
			Text: "服务已自重启完成（版本 " + shortSHA(version) + "），正在自动接续本会话…"})
		prompt := genericResumePrompt(version)
		if id == initiatorID {
			prompt = initiatorResumePrompt(version)
		}
		// 重新读一次状态再判：上面那条筛选（running/waiting_input）到 Resume 之间
		// 存在窗口，而这正是本函数历史 bug 的温床 —— 实测（2026-10-13）出现过
		// 快照那一刻 CurrentDecision 尚未落盘，Resume 里 resumable 判定为 false，
		// 于是整条会话被判 failed（见 isResumable 的说明）。
		// 现在 isResumable 已覆盖该中间态；这里再显式复核一次，是为了让
		// "不可续"只在**确实**不该接续时才走失败分支。
		if cur, ok := tr.store.Get(id); ok && cur != nil && !IsResumable(cur) {
			tr.logger.Info("resume interrupted task skipped (not resumable)",
				zap.String("task", id), zap.String("status", string(cur.Status)))
			// **跳过 ≠ 放着不管**（2026-10-13 事故的第二个缺口）。
			// 走到这里的实际只有一种：waiting_input 且 CurrentDecision.Kind==approval。
			// 在自重启语境下，它的 owner（agent 进程挂在 channel 上的那次
			// RequestPermission）**必然已随旧进程死亡** —— isResumable 拒绝它的理由
			// （"进程还活着等你答卡，去走 Intervene"）在此根本不成立。
			// 于是它成了一个没人接管的中间态：磁盘 status=waiting_input、卡片还在，
			// 但点「批准」只会在 pending 表里查无此物 ⇒ 409 no pending decision。
			//
			// 处置：既然它不可续、owner 又确定已死，就必须清算成终态并清掉卡片，
			// 让用户看到"这条会话被重启打断了，需要人工重新发起"这一事实，
			// 而不是对着一个永远点不动的按钮猜哪里坏了。
			tr.failOrphanedApproval(id)
			continue
		}
		if err := tr.Resume(id, prompt, ""); err != nil {
			tr.logger.Warn("resume interrupted task failed",
				zap.String("task", id), zap.Error(err))
			// 接续失败不静默：把它标成 failed 并说明原因，用户至少知道
			// 这条会话需要人工介入，而不是永远停在 running 转圈。
			tr.failTask(id, "自重启后自动接续失败："+err.Error())
		}
	}
}

// genericResumePrompt 是给**被重启波及的旁观会话**的接续文案。
//
// 这类会话没有触发重启，它只是受害者；文案只需讲清"服务换版本了、
// 你那轮被中断了、继续干活"。
func genericResumePrompt(version string) string {
	return "服务已于刚才完成自重启并以新版本（" + shortSHA(version) + "）恢复运行，" +
		"你上一轮的执行因进程更替而中断。请继续完成你原本的任务；" +
		"如果你此前正是在验证这次重启，现在重启已经成功，请据实收尾。"
}

// initiatorResumePrompt 是给**发起这次重启的会话**的接续文案。
//
// 为什么它必须与通用文案不同：发起者是唯一一个"自己触发了这个动作、
// 却永远拿不到响应"的角色 —— 它发出的 POST 还没返回，旧进程就随它退出了。
// 用通用文案会让它倾向于**重试一次**，而重试的后果是把刚起来的新进程
// 也杀掉，形成重启循环（这是本功能最危险的失败模式）。
//
// 所以这里给的是**可核对的事实**而非命令：新版本号是什么、为什么那个请求
// 不会返回（预期而非失败）、要确认状态该改用哪个只读接口。让它自己就能
// 判断"事情已经成了"，而不必靠猜。
func initiatorResumePrompt(version string) string {
	v := shortSHA(version)
	return "**这次自重启是你自己发起的，它已经成功。**" +
		"当前服务正运行新版本（" + v + "），你之前发出的那个 " +
		"POST /api/admin/restart 请求不会返回（旧进程正是随它退出的），" +
		"这是预期行为，不是失败。\n\n" +
		"**请不要再次调用重启接口** —— 那会杀掉刚刚起来的这个新进程，" +
		"形成无意义的重启循环。\n\n" +
		"要确认状态，请改用 GET /api/admin/restart 查询（它不会触发重启）。" +
		"然后继续完成你原本的任务；若你的任务正是验证这次重启，" +
		"现在重启已经成功，请据实收尾并总结。"
}

// run 跑一轮 claude 子进程。resumePrompt 非空表示是续问（用补充文本而非 task.Prompt）。
//
// 每项目并发上限：阻塞等槽位（任务仍是 pending 状态，直到获得槽位才往下走）
func (tr *TaskRunner) run(parentCtx context.Context, task *model.Task, resumePrompt string) {
	if task != nil && task.IsSandbox() {
		if !tr.beginSandboxTurn(task) {
			return
		}
		defer tr.endSandboxTurn(task)
	}
	if err := tr.sandboxGate(task); err != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		return
	}
	if err := tr.sandboxMixedModeGate(task); err != nil {
		tr.releaseSandboxIdleOnGateReject(task)
		tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		return
	}
	// ACP 路径会在 runACP 内自行执行 runSandboxPreStartGate/providerConfiguredGate；
	// 这里跳过避免 EnsureTaskReady/doctor 每轮跑两遍（print 路径仍在此执行）。
	acpPath := tr.useACP && tr.agentMgr != nil
	if !acpPath {
		gateStart := time.Now()
		if err := tr.runSandboxPreStartGate(parentCtx, task); err != nil {
			if tr.handleSandboxTransientStartError(task, err, time.Since(gateStart)) {
				return
			}
			tr.destroyOnStartError(task)
			tr.failTaskWithFailureClass(task.ID, tr.sandboxSafeErrText(task, err.Error()), model.FailureClassSandboxInitFailed)
			return
		}
		if task.IsSandbox() {
			tr.clearDoctorUnhealthy()
		}
		if err := tr.sandboxProviderConfiguredGate(task); err != nil {
			tr.destroyOnStartError(task)
			tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxInitFailed)
			return
		}
	}
	// 项目级执行锁（UC-6）：整轮持有，进入 waiting_input / 终态时由 transition 释放。
	// 放在最前面（早于 worktree / 并发槽）：bot 任务的 cwd 就是 ProjectPath，
	// 必须从"建 worktree / 起 agent"之前就独占，否则两个 turn 仍会短暂并写同一目录。
	if !tr.acquireTurnLock(task) {
		return
	}
	// 兜底：任何没走到 transition 的退出路径都不把锁带进下一轮（重复释放是空操作）。
	defer tr.releaseTurnLock(task.ID)
	// 首轮待发图片（StartRich 存入）。**必须在这里取**（而不是在 ACP 分支里）：
	// 无论走 ACP 还是 claude -p 都要消费掉它，否则残留的图会漏进下一轮。
	images := tr.takePendingImages(task.ID)
	// ACP 路径（Task 4.4）：useACP 且已注入 AgentManager 时走 AgentManager 驱动。
	// 放在 projectSem 之前——ACP 的并发上限由 AgentManager 自己的 sem 管，不能重复 acquire。
	if acpPath {
		tr.runACP(parentCtx, task, resumePrompt, "", images)
		return
	}
	// claude -p 路径收不了图（stream-json 的 user 消息只有文本）。明确失败，
	// 不静默丢图 —— 用户会以为 agent 看过图了。
	if len(images) > 0 {
		tr.failTask(task.ID, agent.ErrImageNotSupported.Error()+": claude -p 路径不支持图片，请改用支持图片的 agent")
		return
	}
	sem := tr.projectSem(task.ProjectID)
	sem.acquire()
	defer sem.release()

	// 项目直接用 task 自带的 ProjectID/ProjectPath（不再预注册）。
	// 长路径：需求票以 IntegrationBranch 为 worktree base。
	project := tr.projectForTask(task)
	task = tr.ensureRequirementContext(task)
	// M3-6：新建 worktree 之前先对项目仓库做卫生检查（避免 host git worktree add 在
	// 拒绝前触发 repo 本地 filter.*）；已有 worktree 时由下方进入前检查覆盖。
	if err := checkSandboxGitHygienePreWorktree(parentCtx, task); err != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, "sandbox git hygiene: "+err.Error(), model.FailureClassSandboxDenied)
		return
	}
	{
		updated, err := tr.ensureTaskWorktree(parentCtx, task, project)
		if err != nil {
			tr.destroyOnStartError(task)
			tr.failTask(task.ID, "create worktree: "+err.Error())
			return
		}
		task = updated
	}

	// Feedback P0：Agent 动工前捕获 baseline（幂等；失败不影响主流程）
	tr.captureBaseline(task.ID)

	// M2-6a：沙箱任务进入前检查 Git 卫生（三层 config + .gitattributes）；非沙箱 no-op。
	if err := checkSandboxGitHygiene(parentCtx, task); err != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, "sandbox git hygiene: "+err.Error(), model.FailureClassSandboxDenied)
		return
	}
	// M5-6 auto-lease：worktree 就绪后先按 secret deny → allow ACL/lease 顺序物化 LeasePlan，
	// 再解析/启动 fs-helper provider（sandboxInitGate）与 agent；失败 fail-closed。
	if err := tr.runSandboxLeaseMaterialize(parentCtx, task); err != nil {
		if tr.handleSandboxTransientStartError(task, err, 0) {
			return
		}
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, tr.sandboxSafeErrText(task, err.Error()), model.FailureClassSandboxInitFailed)
		return
	}
	if err := tr.sandboxInitGate(task); err != nil {
		if tr.handleSandboxTransientStartError(task, err, 0) {
			return
		}
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, tr.sandboxSafeErrText(task, err.Error()), model.FailureClassSandboxInitFailed)
		return
	}
	// M2-6b：沙箱每 Attempt 记录 refs/heads/task/** 快照（best_effort 检测守卫）。
	// 个人并发模式下并行任务会各自更新 refs/heads/task/**，cross-task 冻结会误伤，
	// 因此该模式下不登记 W2 守卫。
	if task.IsSandbox() && !tr.concurrentRepoAllowed() {
		if _, err := StartW2Attempt(parentCtx, task.WorktreePath, task, tr.auditSinkRef()); err != nil {
			tr.destroyOnStartError(task)
			tr.failTaskWithFailureClass(task.ID, "sandbox w2: "+err.Error(), model.FailureClassSandboxDenied)
			return
		}
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	if err := tr.injectHookSettings(task); err != nil && task.IsSandbox() {
		// M2-9b：沙箱任务的 hook settings 写入失败必须 fail-closed（不带着缺失的 hook 跑）。
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, "sandbox hook settings: "+err.Error(), model.FailureClassSandboxDenied)
		return
	}
	// TrimSpace：PWA 文本框常带末尾换行，claude -p 收到尾部 \n 会退出码 0 却不产任何输出
	// （空输出被兜底标成 completed）。发给 claude 前统一去首尾空白，覆盖所有来源。
	// M2-2：沙箱模式用零继承白名单 env；非沙箱返回 nil（保持 os.Environ 原行为）。
	sandboxEnv, sandboxEnvErr := tr.buildSandboxTaskEnv(task)
	if sandboxEnvErr != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, "sandbox env: "+sandboxEnvErr.Error(), model.FailureClassSandboxDenied)
		return
	}

	prompt := strings.TrimSpace(task.Prompt)
	isResume := resumePrompt != ""
	if isResume {
		prompt = strings.TrimSpace(resumePrompt)
	}
	prompt = withSandboxGuidance(task, prompt, isResume)
	if task.Role == model.RoleFix {
		prompt = applyFixEnvPromptGuidance(prompt, tr.ensureFixEnvProbe(task))
	}

	// 首轮：claude -p <prompt> --session-id <id> 创建会话
	// 首轮/续问参数构建。
	// 首轮：claude -p <prompt> --session-id <id> 创建会话
	// 续问：claude --resume <id> -p <prompt> 复用历史会话上下文
	// （--session-id 不能复用一个已存在会话，会报 "Session ID already in use"）
	buildArgs := func(resume bool, sessionID string) []string {
		args := []string{}
		if resume {
			args = append(args, "--resume", sessionID, "-p", prompt)
		} else {
			args = append(args, "-p", prompt, "--session-id", sessionID)
		}
		args = append(args,
			"--permission-mode", tr.permissionMode,
			"--output-format", "stream-json",
			"--verbose",
		)
		args = append(args, tr.printSysPromptArgs(task)...)
		return args
	}

	// 跑一轮 claude：负责管道、running 注册、流式解析与退出等待。
	// 返回 (退出错误, stderr 文本, stdout 行数, stdout 字节数)。
	runClaude := func(resume bool, sessionID string) (error, string, int, int) {
		cmd := exec.CommandContext(ctx, "claude", buildArgs(resume, sessionID)...)
		cmd.Dir = task.WorktreePath
		if task.IsSandbox() {
			cmd.Env = append([]string(nil), sandboxEnv...)
		}
		exechide.Command(cmd)

		stdin, err := cmd.StdinPipe()
		if err != nil {
			return fmt.Errorf("stdin pipe: %w", err), "", 0, 0
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return fmt.Errorf("stdout pipe: %w", err), "", 0, 0
		}
		stderrBuf := newConcurrentBuffer()
		cmd.Stderr = stderrBuf

		// claude -p 路径的首次模型请求：进程启动即发出首个 prompt（同上，只打一次）。
		tr.logFirstModelRequest(task.ID)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start claude: %w", err), "", 0, 0
		}

		lp := &liveProc{taskID: task.ID, cmd: cmd, stdin: stdin, cancel: cancel, done: make(chan struct{})}
		tr.mu.Lock()
		tr.running[task.ID] = lp
		tr.mu.Unlock()
		defer func() {
			tr.mu.Lock()
			delete(tr.running, task.ID)
			tr.mu.Unlock()
		}()

		tr.setRunning(task.ID)

		// 流式解析 stdout；返回读取行数/字节数，供空输出诊断
		streamLines, streamBytes := tr.parseStream(task.ID, stdout)

		// 等 claude 退出
		waitErr := cmd.Wait()
		close(lp.done)
		return waitErr, stderrBuf.String(), streamLines, streamBytes
	}

	// 首轮用 --session-id，续问用 --resume。若续问发现会话丢失
	// （"No conversation found"，坏运行/代理差异导致 id 与实际不一致），
	// 回退为新会话重跑一次，保证补充消息仍能被回答（即使丢失历史上下文）。
	claudeErr, stderrStr, streamLines, streamBytes := runClaude(isResume, task.ClaudeSessionID)
	if claudeErr != nil && isResume && strings.Contains(stderrStr, "No conversation found") {
		tr.logger.Warn("resume session not found, fallback to fresh session",
			zap.String("task", task.ID), zap.String("session", task.ClaudeSessionID))
		newID := uuid.New().String()
		tr.store.Update(task.ID, func(t *model.Task) bool {
			t.ClaudeSessionID = newID
			return true
		})
		claudeErr, stderrStr, streamLines, streamBytes = runClaude(false, newID)
	}
	if task.IsSandbox() && strings.TrimSpace(stderrStr) != "" {
		tr.recordSandboxToolDenial(task, "claude", "execute", stderrStr, 0)
	}
	if claudeErr != nil {
		tr.failTask(task.ID, fmt.Sprintf("claude exit: %v\nstderr: %s", claudeErr, tr.sandboxSafeErrText(task, stderrStr)))
		return
	}
	// 正常退出但未拿到 result 事件：若任务确实没产出任何内容（无文本/工具事件、空 output），
	// 不静默标 completed —— 否则会出现"会话无响应"却无任何提示。改为标 failed 并带出 stdout
	// 统计与 stderr，便于定位（如 825667b3 这类 claude 干活了但 stream 一条没捕获的情况）。
	// 若已有内容但缺 result 事件：走 completeAfterTurn（软完成收紧：未决审批/悬挂 tool_use → failed）。
	if t, ok := tr.store.Get(task.ID); ok && t.Status != model.TaskCompleted && t.Status != model.TaskFailed {
		if t.Output == "" && !taskHasContent(t) {
			tr.failTask(task.ID, fmt.Sprintf(
				"claude 退出码 0 但未产出任何内容（stdout %d 行/%d 字节）\nstderr: %s",
				streamLines, streamBytes, truncateErr(tr.sandboxSafeErrText(task, stderrStr))))
		} else {
			tr.completeAfterTurn(task.ID, t.Output)
		}
	}

	if !task.IsSandbox() && tr.cleanupWorktrees && !keepsRequirementWorktree(task) {
		_ = tr.wm.Cleanup(context.Background(), project, task.ID, task.WorktreePath)
	}
}

// keepsRequirementWorktree 规划会话的 worktree 不能随回合/会话结束被清掉。
//
// 它和任务 worktree 不是一回事：任务 worktree 装的是「这一轮的代码产出」，
// 收尾可弃；规划会话的 worktree 是**需求分支的检出**，四份需求文档就写在里面
// （docs/changes/<短名>/），`git worktree remove --force` 会把未提交的文档一起删掉。
// 这类 worktree 只由 /cleanup 回收（任务收尾 + 无未提交 + 分支已合入三条都成立才删）。
func keepsRequirementWorktree(t *model.Task) bool {
	if t == nil || !IsPlanSessionTask(t) {
		return false
	}
	return t.WorktreePath != "" && t.WorktreePath != t.ProjectPath
}

// runACP ACP 路径（Task 4.4）：建 worktree（复用 run 逻辑）-> AgentManager.Open ->
// Wire* 连接器注册回调 -> AgentManager.Run -> 据 result 完成/失败 -> defer Close+Unwire。
// 保留 transition/appendEvent/notify/generateTitle 等 Phase 1 状态机逻辑；仅把 agent 驱动
// 部分从 claude -p 子进程换成 AgentManager（ACP / Print 透明切换）。
// model 是本轮要用的模型（不透明选择值，空 = 沿用会话当前路由）。见 Resume 的说明。
func (tr *TaskRunner) runACP(parentCtx context.Context, task *model.Task, resumePrompt, turnModel string, images []agent.ImageInput) {
	if task != nil && task.IsSandbox() {
		if !tr.beginSandboxTurn(task) {
			return
		}
		defer tr.endSandboxTurn(task)
	}
	// Phase 2 预热池认领路径：任务由创建入口认领池 Lease 得到（taskID=leaseID），
	// 直接走 claim commit 路径，不再冷启动预置（doctor/物化/Open 均已在预置期完成）。
	if task != nil && task.IsSandbox() {
		if lease, ok := tr.takePoolClaim(task.ID); ok {
			tr.runClaimedSandboxACP(parentCtx, task, lease, resumePrompt, turnModel, images)
			return
		}
	}
	tr.logger.Debug("runACP: enter", zap.String("task", task.ID), zap.String("agent", task.Agent),
		zap.String("worktree", task.WorktreePath), zap.Bool("use_acp", tr.useACP), zap.Bool("has_mgr", tr.agentMgr != nil))
	// 沙箱启动 ≤1s 硬指标的阶段计时（DEBUG；纯观测，不改控制流）。
	sandboxStart := time.Now()
	phaseStart := sandboxStart
	markSandboxPhase := func(name string) {
		now := time.Now()
		tr.logger.Debug("runACP: sandbox phase", zap.String("task", task.ID), zap.String("phase", name),
			zap.Duration("elapsed", now.Sub(phaseStart)), zap.Duration("total", now.Sub(sandboxStart)))
		phaseStart = now
	}
	if err := tr.sandboxMixedModeGate(task); err != nil {
		// 混合模式冲突是调度拒绝（临时），不是环境失效：保留续问任务保活的
		// 沙箱 attempt，不能 destroyOnStartError 清掉会话/租约/私有根。
		tr.releaseSandboxIdleOnGateReject(task)
		tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxDenied)
		return
	}
	if err := tr.runSandboxPreStartGate(parentCtx, task); err != nil {
		if tr.handleSandboxTransientStartError(task, err, time.Since(sandboxStart)) {
			return
		}
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, tr.sandboxSafeErrText(task, err.Error()), model.FailureClassSandboxInitFailed)
		return
	}
	if task.IsSandbox() {
		tr.clearDoctorUnhealthy()
	}
	markSandboxPhase("preStartGate")
	if err := tr.sandboxProviderConfiguredGate(task); err != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, err.Error(), model.FailureClassSandboxInitFailed)
		return
	}
	project := tr.projectForTask(task)
	task = tr.ensureRequirementContext(task)
	markSandboxPhase("providerConfiguredGate")
	// M3-6：新建 worktree 之前先对项目仓库做卫生检查（避免 host git worktree add 在
	// 拒绝前触发 repo 本地 filter.*）；已有 worktree 时由下方进入前检查覆盖。
	if err := checkSandboxGitHygienePreWorktree(parentCtx, task); err != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, "sandbox git hygiene: "+err.Error(), model.FailureClassSandboxDenied)
		return
	}
	markSandboxPhase("gitHygienePreWorktree")
	{
		updated, err := tr.ensureTaskWorktree(parentCtx, task, project)
		if err != nil {
			tr.destroyOnStartError(task)
			tr.failTask(task.ID, "create worktree: "+err.Error())
			return
		}
		task = updated
	}
	markSandboxPhase("ensureTaskWorktree")

	// Feedback P0：Agent 动工前捕获 baseline（幂等；失败不影响主流程）
	tr.logger.Debug("runACP: before captureBaseline", zap.String("task", task.ID))
	tr.captureBaseline(task.ID)
	markSandboxPhase("captureBaseline")
	// M2-6a：沙箱任务进入前检查 Git 卫生（三层 config + .gitattributes）；非沙箱 no-op。
	if err := checkSandboxGitHygiene(parentCtx, task); err != nil {
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, "sandbox git hygiene: "+err.Error(), model.FailureClassSandboxDenied)
		return
	}
	markSandboxPhase("gitHygiene")
	// M5-6 auto-lease：worktree 就绪后先按 secret deny → allow ACL/lease 顺序物化 LeasePlan，
	// 再解析/启动 fs-helper provider（sandboxInitGate）与 agent；失败 fail-closed。
	if err := tr.runSandboxLeaseMaterialize(parentCtx, task); err != nil {
		if tr.handleSandboxTransientStartError(task, err, 0) {
			return
		}
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, tr.sandboxSafeErrText(task, err.Error()), model.FailureClassSandboxInitFailed)
		return
	}
	markSandboxPhase("leaseMaterialize")
	if err := tr.sandboxInitGate(task); err != nil {
		if tr.handleSandboxTransientStartError(task, err, 0) {
			return
		}
		tr.destroyOnStartError(task)
		tr.failTaskWithFailureClass(task.ID, tr.sandboxSafeErrText(task, err.Error()), model.FailureClassSandboxInitFailed)
		return
	}
	markSandboxPhase("sandboxInitGate")
	// M2-6b：沙箱每 Attempt 记录 refs/heads/task/** 快照（best_effort 检测守卫）。
	// 个人并发模式下不登记（并行任务各自更新 task ref，cross-task 检测会误伤）。
	if task.IsSandbox() && !tr.concurrentRepoAllowed() {
		if _, err := StartW2Attempt(parentCtx, task.WorktreePath, task, tr.auditSinkRef()); err != nil {
			tr.destroyOnStartError(task)
			tr.failTaskWithFailureClass(task.ID, "sandbox w2: "+err.Error(), model.FailureClassSandboxDenied)
			return
		}
	}
	markSandboxPhase("w2AttemptSnapshot")
	tr.logger.Debug("runACP: after captureBaseline", zap.String("task", task.ID))
	tr.logger.Debug("runACP: store.Get done", zap.String("task", task.ID))

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	// TrimSpace：PWA 文本框常带末尾换行，发给 agent 前统一去首尾空白（与 claude -p 路径一致）。
	prompt := strings.TrimSpace(task.Prompt)
	if resumePrompt != "" {
		prompt = strings.TrimSpace(resumePrompt)
	}
	prompt = withSandboxGuidance(task, prompt, resumePrompt != "")
	if task.Role == model.RoleFix {
		prompt = applyFixEnvPromptGuidance(prompt, tr.ensureFixEnvProbe(task))
	}

	// ACP 保活复用：已有活会话（前一轮保活）时直接跑一轮，不重新 Open/LoadSession。
	// 活会话进程若已死（adapter.Done 关闭），先摘除再走 open 路径。
	// 热路径对端仍持有历史 → 用户原文原样转发，不加锚点。
	if a := tr.agentMgr.Adapter(task.ID); a != nil {
		if adapterDead(a) {
			_ = tr.agentMgr.Close(task.ID)
		} else {
			tr.runACPTurn(ctx, task, prompt, true, turnModel, images)
			return
		}
	}

	// 无活会话：Open（spawn/握手/LoadSession）+ wire + 持久化真实 sid。
	// 续问（resumePrompt 非空）且已有 ACP session id 时设 ResumeFrom 复用上下文。
	resumeFrom := ""
	if resumePrompt != "" && task.ACPSessionID != "" {
		resumeFrom = task.ACPSessionID
	}
	fellBack, historyOK := tr.ensureACPSession(ctx, task, resumeFrom)
	tr.logger.Debug("runACP: ensureACPSession done", zap.String("task", task.ID), zap.Bool("fell_back", fellBack),
		zap.Bool("history_ok", historyOK), zap.Bool("adapter", tr.agentMgr.Adapter(task.ID) != nil))
	if tr.agentMgr.Adapter(task.ID) == nil {
		return // Open 失败已 surface（failTask / 续问 status + forceFailTask）
	}
	// 对端历史不可用（无 sid / load 失败后新开）：钉本任务 Prompt+近期事件，禁止裸「继续」串台。
	if resumePrompt != "" && !historyOK {
		if cur, ok := tr.store.Get(task.ID); ok && cur != nil {
			task = cur
		}
		prompt = continuePromptForFreshSession(task, prompt)
	}
	// ACP 路径保活（轮末不关，由空闲回收/取消/删任务/关停关）；PrintAgent 回退一次性（轮末关）
	tr.runACPTurn(ctx, task, prompt, !fellBack, turnModel, images)
}

// buildSandboxTaskEnv 构造任务沙箱 env（M2-2）；非沙箱任务返回 nil。
// 私有目录落在 <dataRoot>/sandbox/tasks/<task>/attempt-<n>（测试用 PIEQI_HOME 临时目录）。
func (tr *TaskRunner) buildSandboxTaskEnv(task *model.Task) ([]string, error) {
	if task == nil || !task.IsSandbox() {
		return nil, nil
	}
	dataRoot := strings.TrimSpace(tr.sandboxDataRoot)
	if dataRoot == "" {
		dataRoot = config.DefaultDataRoot()
	}
	attempt := task.EffectiveAttempt()
	te, err := sandbox.BuildTaskEnv(sandbox.TaskEnvOptions{
		TaskID:                 task.ID,
		Attempt:                attempt,
		WorkDir:                task.WorktreePath,
		DataRoot:               dataRoot,                           // M2-9g：私有根只由宿主按 DataRoot+TaskID+Attempt 派生
		UseHostCodeBuddyConfig: task.Agent == agent.AgentCodebuddy, // CodeBuddy 沙箱直读宿主三文件并写宿主 projects/<slug>（不复制）
		HostEnv:                tr.sandboxHostEnv,                  // 宿主 env 快照；nil 时 BuildTaskEnv 退回 os.Environ()
		Agent:                  task.Agent,
	})
	if err != nil {
		return nil, err
	}
	// 沙箱真机 e2e 浏览器目录（设置页运行期项）：经 env 注入沙箱任务，
	// launchSandboxBrowser 只认 PIEQI_E2E_BROWSER + 仓库钉版哈希校验。
	// 直跑与池化两条路径都经 buildSandboxTaskEnv，注入点唯一。
	if tr.e2eBrowserPath != nil {
		if p := strings.TrimSpace(tr.e2eBrowserPath()); p != "" {
			te.Env = append(te.Env, "PIEQI_E2E_BROWSER="+p)
		}
	}
	// 沙箱 e2e 隔离实例用的部署二进制（只读执行）：写根内的可执行镜像会被
	// srt-win 拒执行（worktree 构建产物不可跑），故指向宿主部署位 <dataRoot>/bin。
	te.Env = append(te.Env, "PIEQI_E2E_BIN="+filepath.Join(dataRoot, "bin", "pieqi.exe"))
	return te.Env, nil
}

// ensureACPSession 为 task 建立 agent 会话：Open（spawn/握手/LoadSession）+ 注册 wires +
// 持久化真实 session ID。已存在活会话时 no-op（复用，wires 已在 Open 时注册）。
//
// resumeFrom 非空 = 续问复用已有会话上下文（ACP 走 session/load/resume；PrintAgent 走
// --resume）。Open 失败会 surface（首轮 failTask；续问 status 事件 + forceFailTask），
// 此时无会话登记，调用方应据此返回。
//
// 返回值：
//   - fellBack：是否走了 PrintAgent 回退；
//   - historyOK：对端是否带着可续历史（活会话复用 / load·resume 成功）。false 时调用方
//     必须给续问 prompt 加本任务锚点，不能只发「继续」。
func (tr *TaskRunner) ensureACPSession(ctx context.Context, task *model.Task, resumeFrom string) (fellBack bool, historyOK bool) {
	if tr.agentMgr.Adapter(task.ID) != nil {
		return false, true // 复用活会话（wires 已注册），历史仍在
	}
	// M2-6a：沙箱任务进入前检查 Git 卫生；非沙箱 no-op。
	if err := checkSandboxGitHygiene(ctx, task); err != nil {
		tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
			Text: "沙箱 Git 卫生检查拒绝：" + err.Error()})
		tr.destroyOnStartError(task)
		tr.forceFailTask(task.ID, "sandbox git hygiene: "+err.Error())
		return false, false
	}
	// M2-2：沙箱模式构造零继承白名单 env；非沙箱返回 nil（保持 os.Environ 原行为）。
	sandboxEnv, sandboxEnvErr := tr.buildSandboxTaskEnv(task)
	if sandboxEnvErr != nil {
		tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
			Text: "沙箱环境初始化失败：" + sandboxEnvErr.Error()})
		tr.destroyOnStartError(task)
		tr.forceFailTask(task.ID, "sandbox env: "+sandboxEnvErr.Error())
		return false, false
	}
	// TaskID 必须带上：它经 SessionConfig 一路传到 ACP spawn，成为子进程的
	// PIEQI_TASK_ID。这是"会话能标识自己"的唯一途径，也是自重启后能把发起者
	// 接回来的前提（见 core.RestartJournal.InitiatorTaskID）。
	// Model 一并带上（task.Model = 建任务时选的模型）：Open/NewSession 时经 ACP 请求
	// 的 _meta 落到会话上。会话已有历史路由时以历史为准（agent 自己记的更准），
	// 故这里是"该任务想要的模型"的兜底。按轮换模型走 Run 的参数，不经过这里。
	// 员工 P1-B：按绑定 bot 的启用 MCP server 组装 SessionConfig.MCP；同时记录
	// 任务级只读白名单（审计/事件）与沙箱过滤原因码。无绑定 = 空（零回归）。
	mcpPlan := BuildMCPTaskPlan(task, tr.botResolver, tr.mcpRegistry)
	tr.recordTaskMCPPolicy(task, mcpPlan)
	cfg := agent.SessionConfig{
		Cwd: task.WorktreePath, ResumeFrom: resumeFrom, Agent: task.Agent,
		TaskID: task.ID, Model: task.Model, Mode: task.Mode,
		Sandbox: task.IsSandbox(), SandboxEnv: sandboxEnv,
		Attempt: task.EffectiveAttempt(),
	}
	if len(mcpPlan.Servers) > 0 {
		cfg.MCP = mcpPlan.Servers
	}
	tr.logger.Debug("acp session config mcp",
		zap.String("task", task.ID),
		zap.String("agent", task.Agent),
		zap.Bool("sandbox", task.IsSandbox()),
		zap.Int("plan_servers", len(mcpPlan.Servers)),
		zap.Int("cfg_mcp", len(cfg.MCP)),
		zap.String("resume_from", resumeFrom))
	// M2-9a/9d：沙箱任务注入 Filesystem Service 适配器；缺 provider 时 nil，
	// ACP 宿主代写 fail-closed（不回退 M0-5 裸写或宿主 home）。
	if fs := tr.sandboxFilesystem(task); fs != nil {
		cfg.SandboxFS = sandboxFileSystemAdapter{fs: fs}
	}
	if resumeFrom != "" {
		tr.logger.Debug("agent session open (resume)",
			zap.String("task", task.ID), zap.String("agent", task.Agent),
			zap.String("resume_from", resumeFrom))
	}
	// historyOK：仅当带着 ResumeFrom 且一次 Open 成功（未跌落到 session-lost 新开）才为 true。
	historyOK = resumeFrom != ""
	adapter, fellBack, err := tr.agentMgr.Open(ctx, task.ID, task.ProjectID, cfg)
	if err != nil {
		// 会话忙（同 task 已有会话/轮次在跑）：并发提交的信号，**不是**续问失败。
		// 不 surface 失败（把正在跑的任务判死正是历史 bug，见 turn_queue.go），交回调用方：
		// Open 报 already open 意味着 sessions[taskID] 已登记 → 调用方的 Adapter() 非空 →
		// 落到 runACPTurn 复用既有会话，会话真忙时由 runAgentTurn 的退避重试兜底。
		if errors.Is(err, agent.ErrSessionBusy) {
			tr.logger.Debug("agent open skipped: session busy",
				zap.String("task", task.ID), zap.String("agent", task.Agent), zap.Bool("resume", resumeFrom != ""))
			return false, true // 已有会话在册，历史仍在
		}
		// 冷启动 load/resume 撞 session not found：对端已不认 sid。清死 sid 后开全新会话
		// （与 Print ErrNoConversation / 保活 prompt 死 sid 兜底对齐）。仍失败再 surface。
		if resumeFrom != "" && agent.IsSessionNotFound(err) {
			tr.logger.Info("agent open session not found; opening fresh",
				zap.String("task", task.ID), zap.String("resume_from", resumeFrom), zap.Error(err))
			tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
				Text: "续问上下文已丢失，已用全新会话继续"})
			tr.clearACPSessionID(task.ID)
			cfg.ResumeFrom = ""
			historyOK = false // 新开无对端历史，调用方必须加锚点
			adapter, fellBack, err = tr.agentMgr.Open(ctx, task.ID, task.ProjectID, cfg)
			if err != nil {
				if errors.Is(err, agent.ErrSessionBusy) {
					tr.logger.Debug("agent open (fresh after session-lost) skipped: session busy",
						zap.String("task", task.ID))
					return false, true
				}
				tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
					Text: "续问失败：" + err.Error()})
				// 无活会话可续：启动失败必须销毁并释放同仓锁/租约/私有根（不残留 120h）。
				tr.destroyOnStartError(task)
				tr.forceFailTask(task.ID, "agent open: "+err.Error())
				return fellBack, false
			}
			// 全新 Open 成功：落到下方 wires / 持久化 sid。
		} else if resumeFrom != "" {
			// 续问 Open 失败且非 session-not-found（agent 关闭/未注册等）：surface，不静默。
			tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
				Text: "续问失败：" + err.Error()})
			// 续问时 task 处终态（completed/failed/cancelled），failTask 经 transition 终态守卫为 no-op；
			// 用 forceFailTask 强制置 failed，确保状态/Error/通知落库，明确 surface 不静默失败。
			// 无活会话可续：启动失败必须销毁并释放同仓锁/租约/私有根（不残留 120h）。
			tr.destroyOnStartError(task)
			tr.forceFailTask(task.ID, "agent open: "+err.Error())
			return fellBack, false
		} else {
			// 启动失败且无活会话可续：必须销毁保留资源并释放同仓锁，避免 idle 残留阻塞同仓新任务。
			tr.destroyOnStartError(task)
			tr.failTask(task.ID, "agent open: "+err.Error())
			return fellBack, false
		}
	}
	if fellBack {
		tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
			Text: "ACP 适配器不可用，已回退到 claude -p 路径"})
	}

	// 注册 wires（跨轮保活：轮末不 unwire，由会话关闭回调 onAgentSessionClosed 统一清理）。
	dh := WireContentDelta(adapter, tr.bus, tr.store, task.ID)
	ph := WirePermission(adapter, tr.bus, tr.store, task.ID, tr.notify, tr.permTimeout, tr.autoApproveList(), tr.logger)
	tr.configurePermissionWire(ph)
	ph.SetAuditSink(tr.auditSinkRef())
	ph.SetMCPReadonlyAllowlist(mcpPlan.ReadonlyAllowlist)
	ph.SetTrustedRecipes(tr.trustedRecipesList())
	ph.SetLocalExecuteAutoApprove(tr.localExecuteAutoApprove())
	tr.applyPermissionWireDecorator(task, ph)
	th := WireToolCall(adapter, tr.bus, tr.store, task.ID)
	th.SetLogger(tr.logger)
	// 用量可能为 nil（agent 不上报），setWires/Unwire 均容忍 nil。
	uh := WireUsage(adapter, tr.bus, tr.store, task.ID)
	// goal 状态（当前仅 claude 桥有该事件；dsh/qoder 的 goal 走工具调用）。
	gh := WireGoal(adapter, tr.bus, tr.store, task.ID, tr.logger)
	plh := WirePlan(adapter, tr.bus, tr.store, task.ID, tr.logger)
	mh := WireMode(adapter, tr.bus, tr.store, task.ID, tr.logger)
	tr.setWires(task.ID, dh, ph, th, uh, gh, plh, mh)
	// 把 session/new 协商到的 modes 写进 Task，前端 ModePicker 才有清单。
	SyncModesFromAdapter(tr.store, tr.bus, task.ID, adapter)

	// Open 成功后立即持久化真实 session ID（续问用）。
	// ACP 路径（!fellBack）：sessionID 即真实协议资源 ID，存 ACPSessionID。
	// PrintAgent 回退路径（fellBack）：存 ClaudeSessionID（Phase 1 字段语义；首跑 SendPrompt 前
	// realSessionID 可能未知，RealSessionID 兜底返回 sessionID 句柄，续问时 runACP 仅据 ACPSessionID
	// 走 resume，故该值主要供诊断/Phase 1 路径兼容）。
	realSid := adapter.RealSessionID(tr.agentMgr.SessionID(task.ID))
	if realSid != "" {
		_, _ = tr.store.Update(task.ID, func(t *model.Task) bool {
			if !fellBack {
				if t.ACPSessionID != realSid {
					t.ACPSessionID = realSid
					return true
				}
			} else {
				if t.ClaudeSessionID != realSid {
					t.ClaudeSessionID = realSid
					return true
				}
			}
			return false
		})
		tr.notifySessionBound(task.ID, realSid)
	}
	return fellBack, historyOK
}

// clearACPSessionID 丢掉已对端不认的续问句柄，避免下次冷启动 ResumeFrom 继续打死 sid。
// worktree 改动保留；对端 transcript 随之断档（与 Print No conversation 兜底同语义）。
func (tr *TaskRunner) clearACPSessionID(taskID string) {
	_, _ = tr.store.Update(taskID, func(t *model.Task) bool {
		if t.ACPSessionID == "" {
			return false
		}
		t.ACPSessionID = ""
		return true
	})
	tr.notifySessionBound(taskID, "")
}

// GlobalSysPrompt 暴露全局系统提示词（L1 块来源；bot 提示词预览与注入同源用）。
func (tr *TaskRunner) GlobalSysPrompt() string { return tr.sysPrompt }

// printSysPromptArgs 全局 sys_prompt 的 print 附加参数。
// bot 任务（OriginBotID 非空）的 L1 已随三块前缀注入（39bcf023 AC-4.2），不再双份 append。
func (tr *TaskRunner) printSysPromptArgs(task *model.Task) []string {
	if tr.sysPrompt == "" || task.OriginBotID != "" {
		return nil
	}
	return []string{"--append-system-prompt", tr.sysPrompt}
}

// DecisionSettled 报告该决策是否已被批/拒/超时处理过（39bcf023 AC-1.5 幂等复述用）。
func (tr *TaskRunner) DecisionSettled(taskID, decisionID string) bool {
	ph := tr.permWire(taskID)
	return ph != nil && ph.hasSettled(decisionID)
}

// SetSessionBinder 注入会话层回填回调（main 接 ConversationService.BindSessionByTriple）。
func (tr *TaskRunner) SetSessionBinder(fn func(taskID, sessionID string)) { tr.sessionBinder = fn }

func (tr *TaskRunner) notifySessionBound(taskID, sessionID string) {
	if tr.sessionBinder != nil {
		tr.sessionBinder(taskID, sessionID)
	}
}

// refreshResumeID 轮末刷新续问句柄：桥会话（sessionBackedAdapter）在 turn_end 后才带出
// SDK resume id，Open 时 RealSessionID 拿不到，故每轮成功后回写 ACPSessionID。
// 无 ResumeID() 的 adapter（qoder sessionAdapter / 旧 ACP 路径）为 no-op——
// 它们的续问句柄在 ensureACPSession 打开时已持久化。
func (tr *TaskRunner) refreshResumeID(taskID string) {
	a := tr.agentMgr.Adapter(taskID)
	if a == nil {
		return
	}
	r, ok := a.(interface{ ResumeID() string })
	if !ok {
		return
	}
	id := r.ResumeID()
	if id == "" {
		return
	}
	_, _ = tr.store.Update(taskID, func(t *model.Task) bool {
		if t.ACPSessionID != id {
			t.ACPSessionID = id
			return true
		}
		return false
	})
	tr.notifySessionBound(taskID, id)
}

// runACPTurn 跑一轮 prompt turn：setRunning → Run(SendPrompt) → 终态转换。
//
// keepAlive=true（ACP 路径）：轮末不关会话，跨轮保活复用（下一次 Resume 直接复用同一会话，
// 不做 LoadSession/重新 spawn，也不产生新的 claude 进程去抢会话锁）；会话由空闲回收器
// （AgentManager reaper）/Cancel/删任务/服务器关停负责关闭。
// keepAlive=false（PrintAgent 回退）：轮末关会话并 unwire（一次性进程语义）。
func (tr *TaskRunner) runACPTurn(ctx context.Context, task *model.Task, prompt string, keepAlive bool, turnModel string, images []agent.ImageInput) {
	tr.setRunning(task.ID)
	runErr := tr.runAgentTurn(ctx, task.ID, prompt, turnModel, images)

	// 桥路径：turn_end 后才带出 SDK resume id，轮末回写 ACPSessionID（续问用）。
	// 若 adapter 是带 ResumeID() 的会话（sessionBackedAdapter），id 非空时覆盖旧值。
	if runErr == nil {
		tr.refreshResumeID(task.ID)
	}

	// Cancel 路径会先把 task 置 cancelled；此处若是 cancelled 就直接收尾（不 fail/complete），
	// 并摘除会话（取消=停止，不保活）。worktree 清理由会话关闭回调统一处理。
	if t, ok := tr.store.Get(task.ID); ok && t.Status == model.TaskCancelled {
		// 2.4 沙箱：取消只取消当前轮，保留会话（idle）供复用；非沙箱保持取消即关闭。
		if !t.IsSandbox() && tr.agentMgr.Adapter(task.ID) != nil {
			_ = tr.agentMgr.Close(task.ID)
		}
		return
	}

	if runErr != nil {
		// 审批达总上限已把任务显式置 failed（approval timeout）：本轮随后返回的
		// prompt cancelled 不得再触发自动续跑把 failed 拉回 running。
		if cur, ok := tr.store.Get(task.ID); ok && cur != nil && cur.Status == model.TaskFailed {
			if !keepAlive && tr.agentMgr != nil && tr.agentMgr.Adapter(task.ID) != nil {
				_ = tr.agentMgr.Close(task.ID)
			}
			return
		}
		// ACP stopReason=cancelled：对端已收轮（stall/取消），不是传输失败。
		// 先清未决审批再 fail，避免 soft-complete 把孤儿 pending 打成 approval unresolved。
		if errors.Is(runErr, agent.ErrPromptCancelled) {
			tr.abandonPendingApprovals(task.ID)
			// F-2（39bcf023 smoke）：codebuddy 上拒绝审批会让对端取消整个 prompt
			// （stopReason=cancelled），不是任务失败。最近一次决策干预是拒绝 → 落 cancelled
			// 并给明确文案，避免用户看到「❌ 任务失败: prompt cancelled」还带出 blocker Issue。
			if cur, ok := tr.store.Get(task.ID); ok && lastDecisionDenied(cur) {
				tr.cancelAfterDeny(task.ID)
				if !keepAlive && tr.agentMgr.Adapter(task.ID) != nil {
					_ = tr.agentMgr.Close(task.ID)
				}
				return
			}
			// 非用户拒绝的 prompt cancelled（策略 deny / stall / 对端取消）：
			// 限额自动续跑，不直接 failTask（2026-12-30 用户钉死：提示词取消
			// 不得再导致任务失败）。会话仍活才续；限额用尽落 failed 且归 infra。
			if tr.agentMgr != nil && tr.agentMgr.Adapter(task.ID) != nil {
				if cur, ok := tr.store.Get(task.ID); ok && cur != nil {
					if allowed, n := tr.notePromptCancelRecovery(cur.ID, cur.EffectiveAttempt()); allowed {
						tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
							Text: fmt.Sprintf("上一轮被对端取消（prompt cancelled），自动继续（%d/%d）", n, maxPromptCancelRecover)})
						tr.logger.Info("prompt cancelled: auto-recover turn",
							zap.String("task", task.ID), zap.Int("recover", n))
						tr.runACPTurn(ctx, cur, promptCancelRecoveryPrompt(cur, n), true, turnModel, images)
						return
					}
				}
			}
			tr.failTask(task.ID, errPromptCancelled)
			if !keepAlive && tr.agentMgr.Adapter(task.ID) != nil {
				_ = tr.agentMgr.Close(task.ID)
			}
			return
		}
		// 对端不认 sid（保活 prompt 死 sid / Print No conversation）：Close 僵尸适配器、
		// 清 ACPSessionID，开全新会话重跑本轮。代价：对端 transcript 断；worktree 改动保留。
		if agent.IsSessionNotFound(runErr) {
			tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
				Text: "续问上下文已丢失，已用全新会话继续"})
			_ = tr.agentMgr.Close(task.ID)
			tr.clearACPSessionID(task.ID)
			if cur, ok := tr.store.Get(task.ID); ok && cur != nil {
				task = cur
			}
			// 对端历史已断：重跑本轮前钉本任务锚点，避免裸「继续」串台。
			prompt = continuePromptForFreshSession(task, prompt)
			fellBack, _ := tr.ensureACPSession(ctx, task, "") // resumeFrom="" → 全新会话
			if tr.agentMgr.Adapter(task.ID) != nil {
				tr.runACPTurn(ctx, task, prompt, !fellBack, turnModel, images)
			}
			return
		}
		// 模型网关/代理瞬断（-32001 + 连接类标记，如 magpie 重启 ECONNREFUSED）：
		// 退避重试不判死（2026-12-30 a49fbad3/065392ec 同时被 3425 拒连判死）。
		// 会话仍活才重试；重试沿用原 prompt——会话历史里已有本轮进度，agent 可续作。
		if isTransientNetworkError(runErr) && tr.agentMgr != nil && tr.agentMgr.Adapter(task.ID) != nil {
			if cur, ok := tr.store.Get(task.ID); ok && cur != nil && cur.Status == model.TaskRunning {
				if allowed, n := tr.noteNetRetry(cur.ID, cur.EffectiveAttempt()); allowed {
					delay := netRetryDelay(n)
					tr.appendEvent(task.ID, model.TaskEvent{Type: model.EventStatus,
						Text: fmt.Sprintf("模型网关瞬断（%d/%d），%s 后重试", n, maxNetRetry, delay)})
					tr.logger.Warn("transient network error, retrying turn",
						zap.String("task", task.ID), zap.Int("retry", n), zap.Duration("delay", delay))
					select {
					case <-ctx.Done():
					case <-time.After(delay):
					}
					if ctx.Err() == nil {
						if t2, ok := tr.store.Get(task.ID); ok && t2 != nil && t2.Status == model.TaskRunning {
							tr.runACPTurn(ctx, t2, prompt, keepAlive, turnModel, images)
							return
						}
					}
				}
			}
		}
		// adapter 进程已死（连接断开）：摘除死会话，避免下次 resume 复用死会话。
		if a := tr.agentMgr.Adapter(task.ID); a != nil && adapterDead(a) {
			_ = tr.agentMgr.Close(task.ID)
		}
		if task.IsSandbox() {
			tr.recordSandboxToolDenial(task, task.Agent, "execute", runErr.Error(), 0)
		}
		tr.failTask(task.ID, "agent run: "+tr.sandboxSafeErrText(task, runErr.Error()))
		return
	}

	// 正常结束但未达终态：与 claude -p 路径一致的空输出兜底——无任何产出则标 failed，
	// 有产出则经 completeAfterTurn（软完成收紧：未决审批 / 悬挂 tool_use → failed，否则 completed）。
	//
	// ⚠️ 必须先 Flush 流式增量缓冲再判：增量落盘有 200ms 合并窗口（见 core.FlushDeltaWindow），
	// 此刻最后一段正文可能还在内存里。不刷就判会有两个后果，且都是静默的：
	//   1. taskHasContent 读到空 events → 把**有产出的任务误判为 failed**；
	//   2. completeTask 的快照漏掉尾部正文 → task_completed 事件带的内容不完整，
	//      前端重连补拉后看到的就是"回答结尾被截断"。
	tr.flushDelta(task.ID)
	if t, ok := tr.store.Get(task.ID); ok && t.Status != model.TaskCompleted && t.Status != model.TaskFailed {
		if t.Output == "" && !taskHasContent(t) {
			tr.failTask(task.ID, "agent 结束但未产出任何内容")
		} else {
			tr.completeAfterTurn(task.ID, t.Output)
		}
	}

	// 轮结束时可能残留一张"没人应答"的审批卡：本轮已结束 = 那张卡的 owner
	// （挂在 RequestPermission 上的那次调用）随轮结束消失，pending 表里也已没有它。
	// 不清掉它，卡片会一直挂在界面上，用户点下去只能拿到 no pending。
	tr.clearStaleDecision(task.ID)

	// PrintAgent 一次性：轮末关会话并 unwire；ACP 保活：不关（由回收/取消/删任务/关停关）。
	if !keepAlive && tr.agentMgr.Adapter(task.ID) != nil {
		_ = tr.agentMgr.Close(task.ID)
	}
}

// busyRetryLimit / busyRetryDelay "会话忙"（agent.ErrSessionBusy）的轮内退避重试参数。
//
// 正常路径不可达：Start / Resume 都经 submitTurn 串行化（turn_queue.go），同一 task
// 不会有第二轮 Run 并发进入。这是兜底 —— 万一还有别的入口并发占用同一会话，也**绝不能
// 把任务判死**：老代码在这里直接 failTask，于是"重复提交一次"就能把正在跑的任务打成
// failed（而赢的那轮照常跑完，终态→终态被 transition 拦住，任务永远停在 failed）。
const (
	busyRetryLimit = 3
	busyRetryDelay = 300 * time.Millisecond
)

// runAgentTurn 跑一轮 SendPrompt。会话忙（同 task 已有轮次在跑）时退避重试：
// 把"并发提交"当等待信号，而不是任务失败。
// model 是本轮要用的模型（空 = 沿用会话当前路由）；images 是本轮随附的图片（空 = 纯文本）。
func (tr *TaskRunner) runAgentTurn(ctx context.Context, taskID, prompt, turnModel string, images []agent.ImageInput) error {
	for attempt := 0; ; attempt++ {
		// first_model_request 的终点：首次模型请求发出（RunRich → session/prompt → 模型 API）。
		tr.logFirstModelRequest(taskID)
		err := tr.agentMgr.RunRich(ctx, taskID, prompt, turnModel, images)
		if !errors.Is(err, agent.ErrSessionBusy) {
			return err
		}
		if attempt >= busyRetryLimit || ctx.Err() != nil {
			return err
		}
		tr.logger.Warn("agent session busy, retrying turn",
			zap.String("task", taskID), zap.Int("attempt", attempt+1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(busyRetryDelay):
		}
	}
}

// decisionStaleGrace 判定"这张审批卡已经过期"的宽限。
//
// 为什么不能"没有 pending 就是过期"：onPermissionRequest 是**先登记 pending、再展示卡片**
// （Pending 在 pw.mu 里先写入），反过来 show() 也会先写 CurrentDecision 再由 adapter 侧的
// 回调返回。两个方向都有窗口，用"此刻查不到"去清卡会误清一张正在展示的卡 ——
// 那比留一张陈旧卡更糟（用户正在看的那张会凭空消失）。
// 5s 远大于任一窗口（都在微秒级），又远小于人的反应时间，不会误伤。
const decisionStaleGrace = 5 * time.Second

// clearStaleDecision 清掉"卡片还在、但已经不可能被应答"的 CurrentDecision。
//
// 场景（2026-10-23 f74bcb09 会话后期 no pending 刷屏的**服务端根因**）：
//   - ACP 同一轮里，前一条 RequestPermission 被批准后，agent 可能**紧接着**再发一条
//     请求，于是 CurrentDecision 从 req-N 换成 req-N+1；旧卡（req-N）仍留在前端的
//     列表/内存里，点它必然 pending 查无此物；
//   - 轮次结束（completeTask/failTask 之外的路径，例如 agent 自己 end_turn 后再
//     被重放）后 CurrentDecision 没有随轮清理。
//
// 这里只做一件事：任务**不在** waiting_input，或决策 id 与当前展示的 pending 不一致，
// 且已超过宽限期 ⇒ 把 CurrentDecision 清掉并推一次 task_updated，让界面上那张
// 死按钮消失。**不动任务状态**（下一条审批/下一次 setRunning 会各自设置它）。
func (tr *TaskRunner) clearStaleDecision(taskID string) {
	t, ok := tr.store.Get(taskID)
	if !ok || t == nil || t.CurrentDecision == nil {
		return
	}
	// 只处理审批类：choice 卡（路径 B）是**合法持久态**，它的"答案"是普通文本，
	// 不依赖 pending 表，隔天仍可继续选 —— 绝不能因为 pending 里没有就清掉。
	if t.CurrentDecision.Kind != model.DecisionKindApproval {
		return
	}
	if tr.permWireHasPending(taskID, t.CurrentDecision.ID) {
		return
	}
	if age := time.Since(t.CurrentDecision.CreatedAt); age < decisionStaleGrace {
		return
	}
	staleID := t.CurrentDecision.ID
	updated, _ := tr.store.Update(taskID, func(t *model.Task) bool {
		if t.CurrentDecision == nil || t.CurrentDecision.ID != staleID {
			return false // 期间已被换掉/清掉，不覆盖
		}
		t.CurrentDecision = nil
		return true
	})
	if updated == nil {
		return
	}
	tr.logger.Warn("stale approval decision cleared (no pending owns it anymore)",
		zap.String("task", taskID), zap.String("decision", staleID),
		zap.String("status", string(updated.Status)))
	tr.bus.Publish(Event{Type: "task_updated", TaskID: taskID, Task: updated})
}

// permWireHasPending 报告该 task 的 wire 是否仍挂着一个指定 id 的待审批请求。
//
// 语义是**保守 TRUE**：没有 wire（非 ACP 路径 / 会话刚关）时无法证伪，
// 一律当作"可能还有人等"返回 true —— 宁可留一张卡，也不误清。
func (tr *TaskRunner) permWireHasPending(taskID, reqID string) bool {
	ph := tr.permWire(taskID)
	if ph == nil {
		return true
	}
	ph.mu.Lock()
	defer ph.mu.Unlock()
	_, ok := ph.pending[reqID]
	return ok
}

// adapterDead 判断 adapter 底层进程是否已退出/连接断开（adapter.Done 关闭）。
// 死会话复用会直接失败，故 runACP/runACPTurn 在复用前先摘除。
func adapterDead(a agent.AgentAdapter) bool {
	select {
	case <-a.Done():
		return true
	default:
		return false
	}
}

// flushDelta 把该 task 待落盘的流式增量立刻写进 store（无 wire / 无待落盘内容时是空操作）。
//
// 用于所有"要读 task 当前内容做判断"的边界：轮末判空产出、终态快照。
// 增量落盘有 200ms 合并窗口（见 FlushDeltaWindow），不刷就会读到滞后的内容
// —— 而"滞后"在这里等价于"错"，例如把有产出的任务判成 failed。
func (tr *TaskRunner) flushDelta(taskID string) {
	tr.wireMu.Lock()
	w, ok := tr.wires[taskID]
	tr.wireMu.Unlock()
	if !ok || w == nil || w.delta == nil {
		return
	}
	w.delta.Flush()
}

// shouldDiscardWorktreeOnSessionClose 会话关闭时是否立即 Cleanup worktree。
// cancel/delete → 清；reaper/close 且任务仍可 Resume（非 cancelled）→ 保留。
func shouldDiscardWorktreeOnSessionClose(task *model.Task, reason string) bool {
	switch reason {
	case agent.SessionCloseCancel, agent.SessionCloseDelete:
		return true
	}
	if task == nil {
		return true
	}
	return task.Status == model.TaskCancelled
}

// onAgentSessionClosed AgentManager 会话关闭回调：清除并 unwire 该 task 的 wire 句柄，
// 并对保活会话补做延迟到关闭时刻的 worktree 清理（保活期间轮末不清理，避免续问 cwd 丢失）。
// reason 见 agent.SessionClose*；可 Resume 的任务跳过 Cleanup。
func (tr *TaskRunner) onAgentSessionClosed(taskID, reason string) {
	tr.wireMu.Lock()
	w, ok := tr.wires[taskID]
	if ok {
		delete(tr.wires, taskID)
	}
	tr.wireMu.Unlock()
	if w != nil {
		w.delta.Unwire()
		w.perm.Unwire()
		w.tool.Unwire()
		w.usage.Unwire() // nil-safe（agent 不上报用量时 wire 就是 nil）
		w.goal.Unwire()  // nil-safe（agent 没有 goal 事件时 wire 就是 nil）
		w.plan.Unwire()
		w.mode.Unwire()
	}
	// 2.4 沙箱：会话进程确认退出后释放同仓锁；资源默认保留（idle）供后续 Resume 复用。
	// 只有销毁路径（CloseAgentSession delete / 空闲 TTL / 环境失效）才清理资源：
	// 销毁路径在 preCleanupClose 守护内自行按 0.1 顺序清理，onAgentSessionClosed 不抢先做。
	t, ok := tr.store.Get(taskID)
	if (ok && t != nil && t.IsSandbox()) || tr.isSandboxLifecycleTask(taskID) {
		// 2.4 / D1（2026-12-23）：沙箱会话关闭（dead adapter、ACP 空闲回收等）不释放
		// 同仓单会话锁、不销毁资源——租约/ACL/私有根（含 CLI 会话记录）保留到
		// sandbox.idle_ttl，期间续问可 session/load 恢复完整上下文。真正销毁由
		// ReapIdleSandboxTasks（空闲 TTL）或显式删除/取消路径按 0.1 顺序执行。
		return
	}
	// 非 worktree 任务（WorktreePath==ProjectPath，如生产直接跑原目录）不清理，避免误删原项目目录。
	if !tr.cleanupWorktrees || tr.wm == nil {
		return
	}
	if !ok || t == nil || t.WorktreePath == "" || t.WorktreePath == t.ProjectPath {
		return
	}
	// 规划会话的 worktree 里放着需求文档，不随会话关闭删除（见 keepsRequirementWorktree）。
	if keepsRequirementWorktree(t) {
		tr.logger.Info("skip worktree cleanup: requirement worktree holds plan docs",
			zap.String("task", taskID), zap.String("trigger", reason), zap.String("path", t.WorktreePath))
		return
	}
	if !shouldDiscardWorktreeOnSessionClose(t, reason) {
		tr.logger.Info("skip worktree cleanup: task still resumable",
			zap.String("task", taskID), zap.String("trigger", reason),
			zap.String("path", t.WorktreePath), zap.String("status", string(t.Status)))
		return
	}
	project := &model.Project{ID: t.ProjectID, RepoPath: t.ProjectPath}
	if err := tr.wm.Cleanup(context.Background(), project, taskID, t.WorktreePath); err != nil {
		tr.logger.Warn("worktree cleanup failed",
			zap.String("task", taskID), zap.String("trigger", reason),
			zap.String("path", t.WorktreePath), zap.Error(err))
		return
	}
	tr.logger.Info("worktree cleaned",
		zap.String("task", taskID), zap.String("trigger", reason),
		zap.String("path", t.WorktreePath))
}

// CloseAgentSession 关闭 task 的 agent 会话（删除任务时调用，避免保活会话残留为孤儿）。
func (tr *TaskRunner) CloseAgentSession(taskID string) {
	tr.poolMetricFirstRequest.Delete(taskID)
	if t, ok := tr.store.Get(taskID); ok && t != nil && t.IsSandbox() {
		// 2.4：显式删除是销毁触发点（Close/确认退出 → 释放锁 → Cleanup → 私有配置/worktree）。
		_ = tr.DestroySandboxTask(taskID, SandboxDestroyReasonDelete)
		return
	}
	if tr.agentMgr == nil {
		return
	}
	_ = tr.agentMgr.CloseWithReason(taskID, agent.SessionCloseDelete)
}

// DestroySandboxTaskPrivateConfig removes a sandbox task's private root (auth
// copy, private HOME/config) on explicit task destruction. Non-sandbox tasks
// and missing tasks are no-ops; errors are logged without credential values.
func (tr *TaskRunner) DestroySandboxTaskPrivateConfig(taskID string) {
	if tr == nil || tr.store == nil {
		return
	}
	task, ok := tr.store.Get(taskID)
	if !ok || task == nil || !task.IsSandbox() {
		return
	}
	dataRoot := strings.TrimSpace(tr.sandboxDataRoot)
	if dataRoot == "" {
		dataRoot = config.DefaultDataRoot()
	}
	if err := sandbox.RemoveTaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt()); err != nil && tr.logger != nil {
		tr.logger.Warn("sandbox task: remove private config root failed",
			zap.String("task", task.ID), zap.Error(err))
	}
}

// ApplyLiveMode 若该任务有活着的 ACP 会话且实现 ModeSetter，立刻 session/set_mode。
// 无活会话 → nil（下次 Open 经 SessionConfig.Mode + applyMode 落定）。
func (tr *TaskRunner) ApplyLiveMode(ctx context.Context, taskID, modeID string) error {
	if tr.agentMgr == nil || modeID == "" {
		return nil
	}
	adapter := tr.agentMgr.Adapter(taskID)
	if adapter == nil {
		return nil
	}
	setter, ok := adapter.(agent.ModeSetter)
	if !ok {
		return nil
	}
	return setter.SetMode(ctx, modeID)
}

// setWires 登记 ACP 路径的 wire 句柄（供 Intervene 审批决策取 PermissionWire）。
// uh/gh/plh/mh 可为 nil —— 该 agent 不上报对应信息。
func (tr *TaskRunner) setWires(taskID string, dh *DeltaHandle, ph *PermissionWire, th *ToolCallHandle, uh *UsageHandle, gh *GoalHandle, plh *PlanHandle, mh *ModeHandle) {
	tr.wireMu.Lock()
	defer tr.wireMu.Unlock()
	tr.wires[taskID] = &acpWires{delta: dh, perm: ph, tool: th, usage: uh, goal: gh, plan: plh, mode: mh}
}

// clearWires 摘除 task 的 wire 句柄登记（句柄本身的 Unwire 由调用方负责）。
func (tr *TaskRunner) clearWires(taskID string) {
	tr.wireMu.Lock()
	defer tr.wireMu.Unlock()
	delete(tr.wires, taskID)
}

// permWire 返回 task 的 PermissionWire（ACP 审批决策用）；无则 nil。
func (tr *TaskRunner) permWire(taskID string) *PermissionWire {
	tr.wireMu.Lock()
	defer tr.wireMu.Unlock()
	if w, ok := tr.wires[taskID]; ok {
		return w.perm
	}
	return nil
}

// abandonPendingApprovals 摘掉未 settle 的审批（Prompt cancelled / soft-fail 后清孤儿）。
func (tr *TaskRunner) abandonPendingApprovals(taskID string) {
	if ph := tr.permWire(taskID); ph != nil {
		ph.AbandonAll()
	}
}

// toolWire 返回 task 的 ToolCallHandle（ACP 轮末合成闭合用）；无则 nil。
func (tr *TaskRunner) toolWire(taskID string) *ToolCallHandle {
	tr.wireMu.Lock()
	defer tr.wireMu.Unlock()
	if w, ok := tr.wires[taskID]; ok {
		return w.tool
	}
	return nil
}

// clearTurnAutoPass 清空该 task 本 turn 的 approve_turn 记忆。无 wire 时 no-op。
func (tr *TaskRunner) clearTurnAutoPass(taskID string) {
	if ph := tr.permWire(taskID); ph != nil {
		ph.ClearTurnMemory()
	}
}

// isACPPath task 是否走在 ACP 路径（useACP 且 adapter 仍 open）。
func (tr *TaskRunner) isACPPath(taskID string) bool {
	if !tr.useACP || tr.agentMgr == nil {
		return false
	}
	return tr.agentMgr.Adapter(taskID) != nil
}

// injectHookSettings 往 task 的 worktree 写 .claude/settings.json，配置 PreToolUse hook。
// 仅 bypassPermissions 时注入（plan 模式 claude 自身会 ask）。
// 非沙箱保持原行为（失败仅 warn，不阻塞主流程）；沙箱任务 M2-9b 经 Filesystem Service
// 写入并返回错误（调用方 fail-closed）；缺 provider 时同样失败不裸写。
func (tr *TaskRunner) injectHookSettings(task *model.Task) error {
	if tr.permissionMode != "bypassPermissions" || tr.execPath == "" || len(tr.hookTools) == 0 {
		return nil
	}
	if task == nil || task.WorktreePath == "" {
		return nil
	}
	hookCmd := buildHookCmd(tr.execPath, task.ID, tr.port)
	if task.IsSandbox() {
		fs := tr.sandboxFilesystem(task)
		if fs == nil {
			err := errors.New("sandbox hook settings: filesystem service provider is not configured")
			tr.logger.Warn("write hook settings", zap.String("task", task.ID), zap.Error(err))
			return err
		}
		if err := WriteHookSettingsViaFS(context.Background(), fs, task.WorktreePath, hookCmd, tr.hookTools, tr.hookTimeoutSec); err != nil {
			tr.logger.Warn("write hook settings", zap.String("task", task.ID), zap.Error(err))
			return err
		}
		return nil
	}
	if err := WriteHookSettings(task.WorktreePath, hookCmd, tr.hookTools, tr.hookTimeoutSec); err != nil {
		tr.logger.Warn("write hook settings", zap.String("task", task.ID), zap.Error(err))
		return err
	}
	return nil
}

// parseStream 逐行读取 stream-json 并转换状态。返回读取的行数与字节数，
// 供空输出诊断（claude 退出 0 却没产出时，用此区分"stdout 真空"还是"事件被丢"）。
func (tr *TaskRunner) parseStream(taskID string, stdout io.Reader) (lines, bytes int) {
	reader := bufio.NewReaderSize(stdout, 1024*1024) // 1MB 缓冲防长行截断
	pendingToolUses := map[string]string{}           // tool_use id -> tool name，供 tool_result 关联

	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			lines++
			bytes += len(line)
			tr.handleLine(taskID, line, pendingToolUses)
		}
		if err != nil {
			if err != io.EOF {
				tr.logger.Warn("read stream", zap.String("task", taskID), zap.Error(err))
			}
			return lines, bytes
		}
	}
}

func (tr *TaskRunner) handleLine(taskID, line string, pending map[string]string) {
	sl, err := parseStreamLine(line)
	if err != nil || sl == nil {
		return
	}

	switch sl.Type {
	case "system":
		// init 行报告 claude 真实会话 id。首轮可能因坏运行/代理差异未按预生成 uuid 建会话，
		// 这里捕获真实 id 覆盖 ClaudeSessionID，保证后续 --resume 能找到会话（避免 "No conversation found"）。
		if sl.Subtype == "init" && sl.SessionID != "" {
			tr.store.Update(taskID, func(t *model.Task) bool {
				if t.ClaudeSessionID == sl.SessionID {
					return false
				}
				t.ClaudeSessionID = sl.SessionID
				return true
			})
		}
	case "assistant":
		msg, err := sl.extractMessage()
		if err != nil || msg == nil {
			return
		}
		for _, b := range msg.Content {
			switch b.Type {
			case "tool_use":
				// tool_use 出现在流里 = PreToolUse hook 已放行；记 id->name 供 tool_result 关联
				if pending != nil {
					pending[b.ID] = b.Name
				}
				// Claude TodoWrite 等不走 ACP PlanReporter：同一 mutation 里抬升 Task.Plan，
				// 供 composer 上方 sticky（不另插 EventPlan，时间线已有 tool 卡）。
				tr.transition(taskID, "", func(t *model.Task) {
					tr.store.AppendEvent(t, model.TaskEvent{
						Type: model.EventToolUse, ToolName: b.Name, ToolUseID: b.ID, Input: b.Input, At: time.Now(),
					})
					// M1-4：每次工具调用必产 ToolInvocation（print 路径）。
					kind, readOnly := inferToolKindAndReadOnly("claude", b.Name, b.Input)
					appendToolInvocationEvent(t, tr.store, model.ToolInvocationPayload{
						ToolUseID: b.ID, ToolName: b.Name, ToolKind: kind, ReadOnly: readOnly,
						DenialSource: model.DenialSourcePolicy,
					})
					_ = ApplyTodoToolAsPlan(t, b.Name, b.Input)
				})
			case "thinking":
				// thinking 块内容在 b.Thinking（不在 b.Text），空串则跳过
				if strings.TrimSpace(b.Thinking) != "" {
					tr.appendEvent(taskID, model.TaskEvent{Type: model.EventThinking, Text: b.Thinking})
				}
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					tr.appendEvent(taskID, model.TaskEvent{Type: model.EventText, Text: b.Text})
				}
			}
		}
	case "user":
		msg, err := sl.extractMessage()
		if err != nil || msg == nil {
			return
		}
		for _, b := range msg.Content {
			if b.Type == "tool_result" {
				name := ""
				if pending != nil {
					name = pending[b.ToolUseID]
					delete(pending, b.ToolUseID)
				}
				tr.appendEvent(taskID, model.TaskEvent{
					Type: model.EventToolResult, ToolName: name, ToolUseID: b.ToolUseID,
					Result: toolResultText(b), IsError: b.IsError,
				})
			}
		}
	case "result":
		r, err := sl.extractResult()
		if err != nil || r == nil {
			return
		}
		if r.IsError || r.Subtype != "success" {
			tr.failTask(taskID, fmt.Sprintf("result subtype=%s: %s", r.Subtype, r.Result))
			return
		}
		// 路径 B：Claude 文本提问（[CHOICE] 格式）触发，拦截 completeTask 改置 waiting_input。
		// 命中则 claude 进程已 end_turn 退出，天然不耗 token，用户选完走 Resume 续跑。
		if tr.maybePauseForChoice(taskID, r.Result) {
			return
		}
		tr.completeAfterTurn(taskID, r.Result)
	}
}

// Intervene 对 waiting_input 任务投递决策或追加 prompt。
func (tr *TaskRunner) Intervene(taskID string, in model.Intervention) error {
	// ACP 路径（Task 4.4）：审批决策经 PermissionWire.Resolve 投递到 adapter.Approve/Deny。
	// append_prompt 在 ACP 路径不支持 stdin 注入（agent 自行执行工具）；引导用 Resume 续问。
	if tr.isACPPath(taskID) {
		if in.Kind == "decision" {
			ph := tr.permWire(taskID)
			if ph == nil {
				return fmt.Errorf("no pending permission on task %s", taskID)
			}
			if err := ph.Resolve(in.DecisionID, in.Choice); err != nil {
				// 重复投递与"id 根本不存在"是两件事，错误文案必须分开 ——
				// 用户看到的 409 就是这句话本身（见 api.intervene 的 409）。
				//
				// 判据：settled 表里有过这个 reqID ⇒ 它早就批过/拒过/超时了，
				// 这次是**过期卡片**打回来的，不是"没有待审批"。
				if ph.hasSettled(in.DecisionID) {
					return fmt.Errorf("审批 %s 已经处理过了（那张卡是旧的）；这条命令不需要再批一次", in.DecisionID)
				}
				return err
			}
			// 落盘在**成功收下**之后：Resolve 失败 = 干预没发生，不能记（R6 / S3 §2.1）
			tr.RecordIntervention(taskID, in)
			return nil
		}
		return fmt.Errorf("append_prompt not supported on ACP path; use resume")
	}
	if in.Kind == "decision" {
		attempt := 1
		if cur, ok := tr.store.Get(taskID); ok && cur != nil && cur.Attempt > 0 {
			attempt = cur.Attempt
		}
		if err := tr.hooks.ResolveAttempt(taskID, attempt, in.DecisionID, in.Choice); err != nil {
			return err
		}
		// hook 已放行/拒绝，claude 会继续执行；task 从 waiting_input 切回 running。
		// （deny 时 claude 收到拒绝也会继续走别的路，仍是 running 而非卡住）
		tr.setRunning(taskID)
		tr.RecordIntervention(taskID, in)
		return nil
	}
	// append_prompt：写新 user 消息到 claude stdin（stream-json）
	tr.mu.Lock()
	lp, ok := tr.running[taskID]
	tr.mu.Unlock()
	if !ok {
		return fmt.Errorf("task not running: %s", taskID)
	}
	userMsg := buildStreamUserMessage(in.Text)
	if _, err := lp.stdin.Write(append([]byte(userMsg), '\n')); err != nil {
		return fmt.Errorf("write stdin: %w", err)
	}
	tr.setRunning(taskID)
	tr.RecordIntervention(taskID, in)
	return nil
}

// RecordIntervention 把一次干预追加到 Task 记录（R6 / S3 §2.1 M3）。
// 补齐 ID / TaskID / CreatedAt —— 调用方只管业务字段；失败仅记日志不打断主流程：
// 干预投递已经成功，落盘失败不该让用户看到错误（但这是观察项 X6 的旁证）。
func (tr *TaskRunner) RecordIntervention(taskID string, in model.Intervention) {
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	in.TaskID = taskID
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now()
	}
	if _, err := tr.store.Update(taskID, func(t *model.Task) bool {
		t.Interventions = append(t.Interventions, in)
		return true
	}); err != nil {
		tr.logger.Warn("record intervention failed", zap.String("task", taskID), zap.Error(err))
	}
}

// Cancel 取消任务：杀 claude 进程。
//
// 路径 B 的 waiting_input（choice）进程已死、不在 tr.running，直接置 cancelled
// 不依赖杀进程。路径 A 的 waiting_input 进程仍活着，走原杀进程逻辑。
func (tr *TaskRunner) Cancel(taskID string) error {
	// 取消 = 停止：排队中**尚未开跑**的轮次一并作废（turn_queue.go）。否则取消后
	// 它们还会依次跑起来，用户会看到"取消了还在继续"。已在跑的那轮由下面的
	// agentMgr.Cancel / lp.cancel 打断，不走这里。
	if n := tr.flushTurns(taskID); n > 0 {
		tr.logger.Debug("cancel: dropped queued turns", zap.String("task", taskID), zap.Int("count", n))
	}
	// 2.4 沙箱任务：取消只取消当前轮（cancelling→settling→idle），保留 lease/ACL/fs-helper/
	// worktree/会话供后续 Resume 复用；真正销毁由显式删除/TTL 等触发。
	if t, ok := tr.store.Get(taskID); ok && t != nil && t.IsSandbox() {
		return tr.cancelSandboxTask(t)
	}
	// ACP 路径（Task 4.4）：先置 cancelled（终态），再中断 Run；取消即停止，
	// 顺带关闭会话并 unwire（不保活，避免取消后会话残留）。runACPTurn 的 defer 见 cancelled
	// 会再 Close（幂等），worktree 清理由会话关闭回调统一处理。
	if tr.isACPPath(taskID) {
		updated := tr.transition(taskID, model.TaskCancelled, func(t *model.Task) {
			if t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
				now := time.Now()
				t.FinishedAt = &now
			}
		})
		if updated == nil {
			return fmt.Errorf("task not cancellable: %s", taskID)
		}
		_ = tr.agentMgr.Cancel(context.Background(), taskID)
		_ = tr.agentMgr.CloseWithReason(taskID, agent.SessionCloseCancel)
		return nil
	}
	tr.mu.Lock()
	lp, ok := tr.running[taskID]
	tr.mu.Unlock()
	if !ok {
		// 进程已死（路径 B 的 choice waiting_input，或终态任务）：直接置 cancelled
		updated := tr.transition(taskID, model.TaskCancelled, func(t *model.Task) {
			if t.Status == model.TaskWaitingInput || t.Status == model.TaskRunning {
				now := time.Now()
				t.FinishedAt = &now
				return
			}
		})
		if updated != nil {
			return nil
		}
		return fmt.Errorf("task not cancellable: %s", taskID)
	}
	lp.cancel()
	// 必须带上更新后的 task：前端 task_updated 分支要求 msg.task 存在，
	// 裸 TaskID 事件会被归一化层静默丢弃，详情页要刷新才看到 cancelled
	updated, _ := tr.store.Update(taskID, func(t *model.Task) bool {
		if t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
			t.Status = model.TaskCancelled
			now := time.Now()
			t.FinishedAt = &now
			return true
		}
		return false
	})
	tr.bus.Publish(Event{Type: "task_updated", TaskID: taskID, Task: updated})
	if updated != nil && updated.IsSandbox() {
		// 沙箱 print 路径：等待被取消的 claude 进程真正退出后再回收租约/ACL/fs-helper。
		tr.waitSandboxLiveProcExit(taskID, lp)
	}
	if updated != nil {
		tr.finalizeSandboxTaskResources(updated, agent.SessionCloseCancel)
	} else {
		tr.releaseSandboxFS(taskID)
	}
	// 这里直接 Update 绕过了 transition（进程被杀后 run 的收尾会走 failTask，而
	// 终态→终态被 transition 拦截），所以锁要就地释放，别等 run 的 defer 才放。
	tr.releaseTurnLock(taskID)
	return nil
}

// --- 状态转换 ---

func (tr *TaskRunner) setRunning(taskID string) {
	tr.transition(taskID, model.TaskRunning, func(t *model.Task) {
		t.CurrentDecision = nil
		t.Error = ""       // 续问时清掉之前的错误
		t.FinishedAt = nil // 从终态恢复，重新进入运行
		now := time.Now()
		if t.StartedAt == nil {
			t.StartedAt = &now
		}
	})
}

func (tr *TaskRunner) setWaitingInput(taskID, decisionID, toolName, summary string) {
	updated := tr.transition(taskID, model.TaskWaitingInput, func(t *model.Task) {
		t.CurrentDecision = &model.Decision{
			ID: decisionID, Kind: model.DecisionKindApproval,
			ToolName: toolName, Summary: summary,
			Options: []string{"approve", "deny"}, CreatedAt: time.Now(),
		}
	})
	if updated != nil {
		tr.notifyWaitingInput(updated)
	}
}

// setWaitingInputChoice 路径 B：Claude 文本提问触发，进程已 end_turn 退出。
// options 为候选选项列表，question 作为 Summary。ID 生成新 uuid（路径 B 无 tool_use id）。
func (tr *TaskRunner) setWaitingInputChoice(taskID, question string, options []string) {
	updated := tr.transition(taskID, model.TaskWaitingInput, func(t *model.Task) {
		t.CurrentDecision = &model.Decision{
			ID: uuid.New().String(), Kind: model.DecisionKindChoice,
			Summary: question, Options: options, CreatedAt: time.Now(),
		}
	})
	if updated != nil {
		tr.notifyWaitingInput(updated)
	}
}

// maybePauseForChoice 路径 B 的拦截入口：检查 task 最后一个 text 事件是否匹配
// [CHOICE] 提问格式，命中则置 waiting_input(choice) 拦截 completeTask。
//
// 当前已禁用（直接返回 false）：非 Claude 后端（deepseek）对 [CHOICE] 格式遵从不稳定
// 且自创变体，拦截命中率低且误判风险累积。改为纯文本方案拍板协议（见 ChoicePromptSection），
// 模型列方案+★标推荐，任务正常 completed，用户续问回复选择。解析代码 parseChoiceBlock
// 等保留，将来换真 Claude 后端可复活路径 B 弹窗（改回 return 真实判断即可）。
func (tr *TaskRunner) maybePauseForChoice(taskID, fallbackOutput string) bool {
	_ = taskID
	_ = fallbackOutput
	return false
}

// maybePauseForChoiceDisabled 是路径 B 拦截的原始实现，当前未启用（见上方禁用说明）。
// 保留以便将来复活：换真 Claude 后端后，把 maybePauseForChoice 改为调用本函数即可恢复
// [CHOICE] 格式拦截 + waiting_input(choice) + Resume 续跑的弹窗路径。
func (tr *TaskRunner) maybePauseForChoiceDisabled(taskID, fallbackOutput string) bool {
	t, ok := tr.store.Get(taskID)
	if !ok || t == nil {
		return false
	}
	// 取最后一个 text 事件（appendEvent 的 200ms 合并保证提问文本是完整一块）
	var lastText string
	for i := len(t.Events) - 1; i >= 0; i-- {
		if t.Events[i].Type == model.EventText {
			lastText = t.Events[i].Text
			break
		}
	}
	if lastText == "" {
		lastText = fallbackOutput // 兜底：旧任务无 events 或 text 全在 output
	}
	pc, remainder := parseChoiceBlock(lastText)
	if pc == nil {
		return false
	}
	// 命中：若有前导正文，把最后那个 text event 改成只含正文（剥离 CHOICE 块，
	// 避免前端把格式串当回答渲染）。remainder 为空则删掉该空 text event。
	// （只在确实有 text event 且非空时改写；纯 CHOICE 无正文且 lastText 来自 fallback 时跳过。）
	if lastText != "" {
		tr.transition(taskID, "", func(t *model.Task) {
			if len(t.Events) == 0 {
				return
			}
			last := &t.Events[len(t.Events)-1]
			if last.Type != model.EventText {
				return
			}
			if remainder == "" {
				// 纯 CHOICE 块无正文：删掉这个空 text event
				t.Events = t.Events[:len(t.Events)-1]
				return
			}
			last.Text = remainder
		})
	}
	tr.setWaitingInputChoice(taskID, pc.Question, pc.Options)
	return true
}

// notifyWaitingInput 往 IM 原渠道推送「需决策/选择」通知，让手机端也能收到。
// 无 OriginChannel（HTTP/CLI 来源）或未注入 notify 时静默跳过。
// 按 Decision.Kind 分文案：choice 列出候选选项，approval 提示 approve/deny。
//
// 免打扰时段内**只排队、不推送**：决定本身照常产生（它已经在 CurrentDecision /
// 审批列表里），只是不打断你 —— 打开界面时集中呈现。所以这里跳过的是
// 推送这一步，不是审批本身。注意**只有审批走这条门**：任务完成 / 失败回执
// 不在免打扰范围内（它们不要求你此刻做任何事，延后告知反而会让"任务怎么样了"
// 变成一个新的不确定性）。
func (tr *TaskRunner) notifyWaitingInput(t *model.Task) {
	if tr.notify == nil || t.OriginChannel == "" || t.OriginChatID == "" || t.CurrentDecision == nil {
		return
	}
	if tr.inDND() {
		tr.logger.Debug("approval push suppressed by do-not-disturb window",
			zap.String("task", t.ID))
		return
	}
	id := t.ID
	if len(id) > 8 {
		id = id[:8]
	}
	cd := t.CurrentDecision
	var text string
	if cd.Kind == model.DecisionKindChoice {
		var b strings.Builder
		fmt.Fprintf(&b, "❓ 任务 #%s 需要你选择\n%s\n\n", id, cd.Summary)
		for _, opt := range cd.Options {
			fmt.Fprintf(&b, "- %s\n", opt)
		}
		b.WriteString("\n打开 PWA 点击选项选择")
		text = b.String()
	} else {
		summary := cd.Summary
		if summary == "" {
			summary = cd.ToolName
		}
		text = fmt.Sprintf("⚠️ 任务 #%s 需要决策\n%s\n\n回复 /approve 或 /deny，或打开 PWA 处理", id, summary)
	}
	tr.notify(t, text)
}

func (tr *TaskRunner) appendOutput(taskID, text string) {
	tr.transition(taskID, "", func(t *model.Task) {
		t.Output = t.Output + text
	})
}

// emitHookPermissionPending M1-4：print/hook 路径权限请求到达时产 ToolInvocation + Evaluation。
func (tr *TaskRunner) emitHookPermissionPending(taskID, toolUseID, toolName string) {
	if tr == nil || tr.store == nil || taskID == "" || toolUseID == "" {
		return
	}
	kind, readOnly := inferToolKindAndReadOnly("claude", toolName, nil)
	payload := model.ToolInvocationPayload{
		ToolUseID: toolUseID, ReqID: toolUseID, ToolName: toolName, ToolKind: kind,
		ReadOnly: readOnly, DenialSource: model.DenialSourcePolicy,
	}
	_, _ = tr.store.Update(taskID, func(t *model.Task) bool {
		appendToolInvocationEvent(t, tr.store, payload)
		appendPermissionEvaluationEvent(tr.store, t, model.PermissionEvaluationPayload{
			ReqID: toolUseID, ToolUseID: toolUseID, ToolName: toolName, ToolKind: kind,
			Verdict: sandbox.InLease.String(), Reason: "hook_request",
			ReadOnly: readOnly, DenialSource: model.DenialSourcePolicy,
		})
		return true
	})
}

// emitHookPermissionDecision M1-4：print/hook 路径最终决策（allow/deny/timeout）落 PermissionDecision。
func (tr *TaskRunner) emitHookPermissionDecision(taskID, decisionID, toolName, decision, reason string) {
	if tr == nil || tr.store == nil || taskID == "" || decisionID == "" {
		return
	}
	kind, readOnly := inferToolKindAndReadOnly("claude", toolName, nil)
	dec := model.PermissionDecisionManualAllow
	if decision != "allow" {
		dec = model.PermissionDecisionManualDeny
	}
	_, _ = tr.store.Update(taskID, func(t *model.Task) bool {
		appendPermissionDecisionEvent(tr.store, t, model.PermissionDecisionPayload{
			ReqID: decisionID, ToolUseID: decisionID, ToolName: toolName, ToolKind: kind,
			Decision: dec, Source: model.DenialSourcePolicy, Reason: reason, ReadOnly: readOnly,
		})
		return true
	})
}

// emitHookTimeoutNotice 记录 hook 路径的 timeout_notice 事件（与 PermissionWire 同构）。
func (tr *TaskRunner) emitHookTimeoutNotice(taskID, decisionID, toolName, summary, kind string, waited, maxWait time.Duration) {
	if tr == nil || tr.store == nil || taskID == "" || decisionID == "" {
		return
	}
	msg := summary
	if kind == "expired" {
		msg = approvalTimeoutError(maxWait, toolName)
	} else if msg == "" {
		msg = fmt.Sprintf("审批等待已超过 %s，仍在等待人工决定（不自动拒绝）", humanDuration(waited))
	}
	_, _ = tr.store.Update(taskID, func(t *model.Task) bool {
		tr.store.AppendEvent(t, model.TaskEvent{
			Type:      model.EventApprovalTimeoutNotice,
			ToolName:  toolName,
			ToolUseID: decisionID,
			Text:      msg,
			Input: eventPayload(model.ApprovalTimeoutNoticePayload{
				ReqID:          decisionID,
				ToolUseID:      decisionID,
				ToolName:       toolName,
				Kind:           kind,
				WaitedSeconds:  int64(waited / time.Second),
				MaxWaitSeconds: int64(maxWait / time.Second),
				Message:        msg,
			}),
			At: time.Now(),
		})
		return true
	})
}

// appendEvent 往 task.Events 追加一个执行事件并推送。
// text 类型做 200ms 合并(最后一个 event 是 text 且在 200ms 内则拼接,减少事件数与写盘);
// tool_use/tool_result 直接新增。seq 由 store.AppendEvent 统一分配（单调 + 按上限裁剪）。
func (tr *TaskRunner) appendEvent(taskID string, ev model.TaskEvent) {
	now := time.Now()
	ev.At = now
	tr.transition(taskID, "", func(t *model.Task) {
		// text 合并:最后一个 event 是 text 且 200ms 内
		if ev.Type == model.EventText && len(t.Events) > 0 {
			last := &t.Events[len(t.Events)-1]
			if last.Type == model.EventText && now.Sub(last.At) < 200*time.Millisecond {
				last.Text += ev.Text
				last.At = now
				return
			}
		}
		tr.store.AppendEvent(t, ev)
	})
}

func (tr *TaskRunner) completeTask(taskID, output string) {
	// 先落盘待写的流式增量，再取终态快照。
	//
	// 收口在这里（而不是只依赖各调用点自觉）是因为终态快照会被发成 task_updated/
	// task_completed 事件推给前端、也会被重连补拉直接读走 —— 它一旦漏掉尾部正文，
	// 用户看到的就是"回答结尾被截断"，而磁盘上与内存里其实都是完整的。
	// 放在唯一的完成入口，才不会有新的调用点漏掉这一步。
	tr.flushDelta(taskID)
	updated := tr.transition(taskID, model.TaskCompleted, func(t *model.Task) {
		// output 为空时保留 wire 已累积进 task 的正文：调用点传空串表示"用当前的"，
		// 而 flushDelta 刚把缓冲并进 t.Output，此处不能再用空串把它覆盖掉。
		if output != "" {
			t.Output = output
		}
		t.CurrentDecision = nil
		now := time.Now()
		t.FinishedAt = &now
	})
	tr.notifyFinished(updated, "✅ 任务完成")
	tr.triggerMemoryExtract(updated)
	// R3 / AC-3.1~3.3：任务已合法 completed 之后追加「规划文档产物」判据。
	// 只写 Task.ArtifactCheck、不改终态；未声明产物的节点原样返回（AC-4.4）。
	// 放在 notifyFinished 之后，是为了不改变「任务完成」通知本身的语义。
	updated = tr.evaluateNodeArtifact(updated)
	// 起草 AC 的会话是纯编排会话：交出一份 AC 草案就结束了，没有续问价值。
	//
	// 但它会一直占着项目并发槽（MaxConcurrentPerProject）直到 reaper 空闲回收 ——
	// 而紧接着要起的「自动重跑拆分」在同一项目下，会卡在 sem acquire 上无限等待：
	// 日志里只有一句 open: before sem acquire，任务停在 pending，用户看到的是
	// 「拆分又不动了」。所以这里主动关掉，把槽让给下一环。
	if IsAcceptanceDraftTask(updated) && tr.agentMgr != nil {
		_ = tr.agentMgr.CloseWithReason(taskID, agent.SessionCloseOther)
	}
	// 长路径回流：Fix 完成建重验；重验完成 Resolve Issue（须在调度前，以便新 planned 被拉起）。
	if tr.requirements != nil {
		tr.requirements.OnTaskCompleted(updated)
		// 规划会话收尾：四章文档 → draft 节点（幂等、不派活）。放在这里而不是
		// OnTaskCompleted 里，是因为那不是验收回流，是「文档 → 执行侧」的搬运。
		tr.syncPlanDocsAfterTurn(updated)
	}
	// 长路径：依赖刚满足的 planned 自动激活并启动（ADR-0021 P2 DAG 调度）。
	tr.scheduleReadyDependents(updated)
	// 终态漏斗收口：全部执行票终态且计划有 AC → testing（design §3.2）。
	// 必须在回流与派活都跑完后判，避免把刚拉起的 planned 当成「全终态」。
	tr.refreshAcceptanceStage(updated)
}

// scheduleReadyDependents 在某 Task 完成后，启动同需求下依赖已齐的 planned。
//
// 两条唤醒路径（去重后一起过门禁）：
//  1. 票级 DependsOn 明确指向刚完成者：保留 DAG 语义，test 票等齐多个前置才开跑；
//  2. 节点顺序兜底：同节点剩余票 → pinned plan 里紧邻的下一个节点。
//
// 路径 2 是给从 tasks.md 导入的串行计划用的：节点表没写票级依赖时 N2/N3 的
// DependsOn 是空的，只认票级依赖的完成回调会在 N1 之后永久停摆 —— 页面看着
// 像「卡住」，实际是没人再去激活下一张票。节点顺序则始终写在 plan 里。
func (tr *TaskRunner) scheduleReadyDependents(completed *model.Task) {
	if completed == nil || completed.RequirementID == "" {
		return
	}
	// R3：节点产物不通过（NodeDone=false）时不推进任何下游 —— 既包括票级 DependsOn，
	// 也包括节点顺序兜底（后者不读 DependsOn，单靠 DepsSatisfied 挡不住）。
	// 无产物任务 ArtifactCheck=nil → NodeDone=true，行为与改动前一致（AC-4.4）。
	if !NodeDone(completed) {
		tr.logger.Info("schedule skipped: node artifact not done",
			zap.String("task", completed.ID),
			zap.String("node", completed.NodeID))
		return
	}
	ready := ReadyPlannedTasks(tr.store, completed.RequirementID)
	if len(ready) == 0 {
		return
	}
	candidates := make([]*model.Task, 0, len(ready))
	seen := make(map[string]bool, len(ready))
	add := func(ts []*model.Task) {
		for _, t := range ts {
			if t == nil || seen[t.ID] {
				continue
			}
			seen[t.ID] = true
			candidates = append(candidates, t)
		}
	}
	// 显式依赖优先：跨节点的 test 票必须等齐所有前置，不能被顺序兜底抢跑。
	// M4-1：显式 DependsOn 可能指向旧 Attempt ID；同一逻辑节点的新 Attempt 完成
	// 同样唤醒下游（按 Node completed 判定）。
	explicit := make([]*model.Task, 0)
	for _, t := range ready {
		if dependsOnCompleted(tr.store, t, completed) {
			explicit = append(explicit, t)
		}
	}
	add(explicit)
	add(plannedByNodeOrder(tr, completed, ready))
	tr.startPlannedTasks(completed.RequirementID, candidates)
}

// taskHasContent 判断任务是否已有用户可见的产出（output 非空，或存在文本/工具调用/结果事件）。
// 用于区分"claude 确实没干活"与"有产出但缺 result 事件"。
func taskHasContent(t *model.Task) bool {
	if t == nil {
		return false
	}
	if t.Output != "" {
		return true
	}
	for _, ev := range t.Events {
		switch ev.Type {
		case model.EventText, model.EventToolUse, model.EventToolResult:
			return true
		}
	}
	return false
}

// truncateErr 截断错误文本到上限（避免 stderr/长错误把任务 Error 撑爆）。
func truncateErr(s string) string {
	const max = 2000
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "\n…(已截断)"
}

func (tr *TaskRunner) failTask(taskID, errMsg string) {
	tr.failTaskWithFailureClass(taskID, errMsg, "")
}

// failTaskWithFailureClass 记录失败并写入结构化失败分类（M4-3）。
// 只有沙箱任务（sandbox_mode_at_start=sandbox）才承认沙箱失败分类；非沙箱任务恒清空，
// 与模式快照对齐（非沙箱失败不得被标成沙箱所致，避免 UI 误报可降级）。
func (tr *TaskRunner) failTaskWithFailureClass(taskID, errMsg, failureClass string) {
	updated := tr.transition(taskID, model.TaskFailed, func(t *model.Task) {
		t.Error = errMsg
		t.CurrentDecision = nil
		if failureClass != "" && t.IsSandbox() {
			t.FailureClass = failureClass
		} else {
			t.FailureClass = ""
		}
		now := time.Now()
		t.FinishedAt = &now
	})
	// 时间线也要看见失败：只写 Error 字段时 UI 事件流几乎只剩用户那一句，
	// 续问后看起来像「从没失败过」（c764d612 首轮未登录失败即如此）。
	tr.appendEvent(taskID, model.TaskEvent{Type: model.EventStatus,
		Text: "任务失败：" + truncateErr(errMsg)})
	tr.logger.Error("task failed", zap.String("task", taskID), zap.String("err", errMsg))
	tr.notifyFinished(updated, "❌ 任务失败: "+errMsg)
	tr.triggerMemoryExtract(updated)
	// 起草 AC 失败也要让出并发槽：失败会话同样挂在 sessions 里等 reaper，
	// 占满 MaxConcurrentPerProject 之后，下一次「起草 / 拆分」会静默停在 pending。
	if IsAcceptanceDraftTask(updated) && tr.agentMgr != nil {
		_ = tr.agentMgr.CloseWithReason(taskID, agent.SessionCloseOther)
	}
	// 长路径：test 失败回流 Issue（与 completeTask 的 OnTaskCompleted 对称）。
	if tr.requirements != nil {
		tr.requirements.OnTaskFailed(updated)
		// blocker Issue 会新建一张 fix 票（planned、无 DependsOn/NodeID）。scheduleReadyDependents
		// 只认票级依赖和节点顺序，且只在「完成」时跑，唤醒不了这张失败回流票 —— 页面看着像
		// 「fix 没自动启动」，实际是没人激活。这里和 completeTask 对称地过一次统一门禁把
		// 刚建好的 fix 票拉起（agent 缺失同样会被 startPlannedTasks 挡住并记录）。
		tr.startPlannedTasks(updated.RequirementID, ReadyPlannedTasks(tr.store, updated.RequirementID))
	}
	tr.refreshAcceptanceStage(updated)
}

// lastDecisionDenied 报告任务最近一次「决策类」干预是否为拒绝（PWA/IM 的 /deny）。
// 只看最后一条 Kind=="decision" 的干预；没有决策干预时返回 false。
// 用于区分 codebuddy 的 prompt cancelled：用户拒绝审批导致对端取消整轮 ≠ 任务失败。
func lastDecisionDenied(t *model.Task) bool {
	if t == nil {
		return false
	}
	for i := len(t.Interventions) - 1; i >= 0; i-- {
		iv := t.Interventions[i]
		if iv.Kind != "decision" {
			continue
		}
		return strings.HasPrefix(iv.Choice, "deny")
	}
	return false
}

// cancelAfterDeny 把因用户拒绝审批而被对端取消的任务落 cancelled（不是 failed）：
// 不写 Error、不触发 OnTaskFailed（否则 test 票会开 blocker Issue / fix 票自愈空转），
// 时间线写一条原因，并经 notifyFinished 回一条 IM 终态通知。
func (tr *TaskRunner) cancelAfterDeny(taskID string) {
	const reason = "已拒绝审批，任务已取消"
	updated := tr.transition(taskID, model.TaskCancelled, func(t *model.Task) {
		t.CurrentDecision = nil
		now := time.Now()
		t.FinishedAt = &now
	})
	if updated == nil {
		return
	}
	tr.appendEvent(taskID, model.TaskEvent{Type: model.EventStatus, Text: "任务已取消：" + reason})
	tr.logger.Info("task cancelled after user deny", zap.String("task", taskID))
	tr.notifyFinished(updated, "⏹ "+reason)
}

// failOrphanedApproval 清算"孤儿审批卡"：任务停在 waiting_input(approval)，
// 但 owner（挂在 channel 上等答复的 agent 进程）已随重启死亡。
//
// 为什么需要它：这类任务既不满足 isResumable（approval 被 `Kind != choice` 排除），
// 又不在交接单的接续名单里（名单是重启发起那一刻的快照，而卡片可能之后才产生），
// 于是谁都不管它。留着就是一张**点了必然 409** 的僵尸卡 —— 用户无法从界面上
// 区分"还没轮到我批"和"这张卡早就没主了"，只能反复点、反复失败。
//
// 与 failTask 的关系：failTask 走 transition 的终态守卫并清 CurrentDecision，
// 语义正好。这里只负责把"为什么失败"说清楚，让用户知道下一步该做什么
// （重新发起一轮），而不是看到一句无信息量的"进程被重启打断"。
func (tr *TaskRunner) failOrphanedApproval(taskID string) {
	tr.failTask(taskID, "服务自重启打断了这轮执行，挂起的审批已失效（原 agent 进程已退出）；"+
		"请重新发起一轮继续")
}

// forceFailTask 强制把 task 置 failed（绕过 transition 的终态守卫），用于续问时原会话丢失等
// 需在终态任务上明确 surface 失败的场景。failTask 经 transition 的终态守卫，对 completed/
// failed/cancelled 任务是 no-op（状态不变、Error 不写、不通知）；续问 Open 失败（会话丢失）时
// task 仍处终态，故走本方法确保状态/Error/通知均落库，由协议层 surface，不静默失败。
func (tr *TaskRunner) forceFailTask(taskID, errMsg string) {
	updated, err := tr.store.Update(taskID, func(t *model.Task) bool {
		t.Status = model.TaskFailed
		t.Error = errMsg
		t.CurrentDecision = nil
		now := time.Now()
		t.FinishedAt = &now
		return true
	})
	if err != nil {
		tr.logger.Error("force fail task", zap.String("task", taskID), zap.String("err", errMsg), zap.Error(err))
		return
	}
	tr.logger.Error("task failed", zap.String("task", taskID), zap.String("err", errMsg))
	tr.bus.Publish(Event{Type: "task_updated", TaskID: taskID, Task: updated})
	if updated != nil && updated.IsSandbox() {
		tr.onSandboxTerminal(updated, model.TaskFailed)
	} else {
		tr.finalizeSandboxTaskResources(updated, agent.SessionCloseOther)
	}
	tr.notifyFinished(updated, "❌ 任务失败: "+errMsg)
	tr.triggerMemoryExtract(updated)
	if tr.requirements != nil {
		tr.requirements.OnTaskFailed(updated)
		// 与 failTask 对称：强制失败同样会为 test 票新建 fix，需拉起。
		tr.startPlannedTasks(updated.RequirementID, ReadyPlannedTasks(tr.store, updated.RequirementID))
	}
	tr.refreshAcceptanceStage(updated)
}

// refreshAcceptanceStage 任务终态漏斗的收口钩子（design §3.2）。
//
// 只在 completeTask / failTask / forceFailTask 三处调用；Cancel 不调用 ——
// 取消 = 放弃执行，把「全票被取消」自动算成 testing 会把放弃伪装成待验收。
func (tr *TaskRunner) refreshAcceptanceStage(t *model.Task) {
	if tr == nil || tr.requirements == nil || t == nil || t.RequirementID == "" {
		return
	}
	tr.requirements.RefreshAcceptanceStage(t.RequirementID)
}

// notifyFinished 往 IM 原渠道推送任务终态通知。
// 无 OriginChannel 或未注入 notify 时静默跳过；output 截断避免超长消息。
func (tr *TaskRunner) notifyFinished(t *model.Task, prefix string) {
	if tr.notify == nil || t == nil || t.OriginChannel == "" || t.OriginChatID == "" {
		return
	}
	id := t.ID
	if len(id) > 8 {
		id = id[:8]
	}
	out := t.Output
	if len(out) > 500 {
		out = out[:500] + "..."
	}
	text := prefix + " #" + id
	if out != "" {
		text += "\n\n" + out
	}
	tr.notify(t, text)
}

// transition 更新任务状态并发布事件。targetStatus 空表示只改字段（如 appendOutput）。
// 返回更新后的 task 副本（供调用方做通知等后续动作）；无变更或出错时返回 nil。
func (tr *TaskRunner) transition(taskID string, target model.TaskStatus, mutator func(*model.Task)) *model.Task {
	updated, err := tr.store.Update(taskID, func(t *model.Task) bool {
		if target != "" {
			// waiting_input 与 running 之间可反复切换；completed/failed/cancelled 是终态。
			// 但 Resume 续问会把终态任务重新置 running（setRunning 的 mutator 会清 FinishedAt
			// 重新进入运行），故 终态→running 放行，让续问的状态流转与失败真正落库/推送；
			// 终态→终态 仍拦截（防止 stray completeTask/failTask 重复完成或覆盖历史终态）。
			if t.Status == model.TaskCompleted || t.Status == model.TaskFailed || t.Status == model.TaskCancelled {
				if target != model.TaskRunning {
					return false
				}
			}
			t.Status = target
			// M4-3：失败分类只反映最近一次失败；重新进入运行/排队态时清空。
			if target == model.TaskRunning || target == model.TaskPending || target == model.TaskPlanned {
				t.FailureClass = ""
			}
		}
		mutator(t)
		return true
	})
	if err != nil {
		return nil
	}
	// 项目级执行锁：waiting_input（approval/choice 两种都算）与终态都意味着
	// 本 turn 不再独占工作目录 —— 状态已落盘，立即释放给排队中的下一轮（AC-6.2）。
	// 终态分支顺带覆盖 Cancel / 删除等不经过 run 收尾的路径。
	switch target {
	case model.TaskWaitingInput, model.TaskCompleted, model.TaskFailed, model.TaskCancelled:
		tr.releaseTurnLock(taskID)
	}
	// Feedback P0：Task 进入终态 = 最后一个 Turn 的结束边界，捕获快照（幂等）。
	// 此时 Agent 进程已退出（completeTask/failTask 均在流解析/Run 返回之后调用），
	// 读盘无竞态。同时清空 approve_turn 记忆（轮末作废）。
	if target == model.TaskCompleted || target == model.TaskFailed || target == model.TaskCancelled {
		tr.captureTurnEnd(taskID)
		tr.clearTurnAutoPass(taskID)
		// 2.4：沙箱任务终态只回 idle（保留会话/租约/ACL/fs-helper/worktree/锁供续问复用），
		// 不在此 Close/Cleanup；真正销毁走显式删除/TTL/孤儿/环境失效的 DestroySandboxTask。
		// 非沙箱保持原行为（仅 releaseSandboxFS + cleanup no-op，不强制关会话）。
		if updated != nil && updated.IsSandbox() {
			tr.onSandboxTerminal(updated, target)
			// 沙箱标题会话要用已物化租约：终态 idle 保活期内再异步生成，不阻塞收尾。
			tr.GenerateTitleAsync(taskID)
		} else {
			tr.finalizeSandboxTaskResources(updated, sandboxCloseReasonForStatus(target))
		}
		if tr.hooks != nil {
			tr.hooks.AbandonTask(taskID)
		}
	}
	evType := "task_updated"
	if target == model.TaskCompleted {
		evType = "task_completed"
	}
	tr.bus.Publish(Event{Type: evType, TaskID: taskID, Task: updated})
	return updated
}

// buildStreamUserMessage 构造 --input-format stream-json 的 user 消息行。
// 格式：{"type":"user","message":{"role":"user","content":[{"type":"text","text":"..."}]}}
func buildStreamUserMessage(text string) string {
	b, _ := json.Marshal(map[string]interface{}{
		"type": "user",
		"message": map[string]interface{}{
			"role": "user",
			"content": []map[string]string{
				{"type": "text", "text": text},
			},
		},
	})
	return string(b)
}

// --- helpers ---

// concurrentBuffer 并发安全的 stderr 收集器。
type concurrentBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func newConcurrentBuffer() *concurrentBuffer { return &concurrentBuffer{} }

func (b *concurrentBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *concurrentBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newTaskID 生成任务 ID（独立函数便于测试）。
func newTaskID() string { return uuid.New().String() }

// worktreePathFor 兼容旧测试：显式 base + projectID + taskID。
func worktreePathFor(base, projectID, taskID string) string {
	p, err := WorktreePathFor(base, &model.Project{ID: projectID, RepoPath: "unused"}, taskID)
	if err != nil {
		return filepath.Join(base, projectID, taskID)
	}
	return p
}
