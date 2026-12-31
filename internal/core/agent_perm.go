// Package core 的权限审批连接器：把 AgentAdapter 的 OnPermissionRequest 回调接到
// 任务状态机 + EventBus + IM 通知，构成 M3 协议级人工审批链路。
//
// 设计要点（仿 M2 的 WireContentDelta 连接器范式：core→agent 单向，一个 wire 绑一个 taskID）：
//   - 收到 agent.PermissionRequest 时把 task 置 waiting_input(approval)，建 Decision，
//     经 store.Update 持久化 + Publish task_updated（PWA 弹审批卡片，前端已支持 approve/deny），
//     并经 notify 回调往 IM 原渠道推送（仿 TaskRunner.notifyWaitingInput 文案）。
//   - 记录 reqID→options，供 Resolve 把用户的 approve/deny 映射为 ACP 的 allow/reject 选项 ID。
//   - 启动超时定时器（取 pieqi.hook_timeout，默认 2h；超时前 5min 经 IM 提醒）：
//     到期调 adapter.Deny + IM 通知超时，task 置回 running（agent 收到 Cancelled 后会改走
//     它路，与 Phase 1 hook 超时语义一致）。
//   - Resolve 成功后 task 回 running，停掉定时器。
//
// 依赖方向：core → agent（单向）。internal/agent 不 import internal/core，无循环。
// M3 只让 PermissionWire.Resolve 可调用且单测覆盖；Intervene 路由（ACP Resolve vs hooks.Resolve）
// 留给 M4 的 AgentManager 决定。
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// defaultPermissionTimeout WirePermission 未显式配置超时时的兜底。
//
// 生产值来自 pieqi.hook_timeout（默认 2h，见 config.SetDefault）；S2c 起它是**提醒间隔**
// （到点发提醒但不拒绝），总等待上限见 approval_max_wait / DefaultApprovalMaxWait。
const defaultPermissionTimeout = 2 * time.Hour

// 审批决策的三种判定结果（PermissionWire.Resolve / resolveLocked 的返回值）。
//
// 为什么要把「已经批过了」与「根本没这条审批」分开：两者在 pending 表里是**同一种形状**
// （查不到 entry），但对用户来说是两件相反的事 ——
//   - 已批过 = 那条命令**已经执行了**，第二下发起的同一条命令没有载体，
//     若回给 agent 一个 Cancelled，agent 会以为自己被拒绝（实测表现为用户重复点击
//     「批准」后，命令真的没跑，而界面看不出为什么）；
//   - 已拒绝/超时 = agent 已经收到否定的答复，此时补一个 Cancelled 只是在重复告知。
//
// 这两条以前都落进"no pending permission"（HTTP 409），于是日志与界面上全是
// 2026-10-23 f74bcb09 那次会话里的 "no pending"，而真相是"你已经批过了"。
const (
	// PermResolveMissing 从来没有过这个 reqID（或它属于别的 wire）。这是**调用方**的问题：
	// 前端拿着陈旧/串任务的 decision_id 回投。
	PermResolveMissing = "missing"
	// PermResolveApproved 该 reqID 已经批过（含会话内免审/自动放行）。相同命令需放行。
	PermResolveApproved = "approved"
	// PermResolveDenied 该 reqID 已拒绝（人工拒绝或超时）。
	PermResolveDenied = "denied"
)

// resolveResult Resolve 的细粒度结果。
type resolveResult struct {
	reqID  string
	status string // 上面三个常量之一
	timed  bool   // 超时（与人工拒绝同属 denied，但日志要能区分）
}

// PermissionWire WirePermission 返回的句柄。持有审批链路所需的依赖与 pending 表。
// 调用方在任务结束/取消时 Unwire 拆卸，避免回调悬挂。
type PermissionWire struct {
	adapter agent.AgentAdapter
	bus     *EventBus
	store   *TaskStore
	taskID  string
	notify  func(*model.Task, string)
	timeout time.Duration // 提醒间隔（pieqi.hook_timeout）
	maxWait time.Duration // 等待总上限（pieqi.approval_max_wait；<=0 用 DefaultApprovalMaxWait）
	// now/schedule 可注入时钟与定时器（S2c 测试用 fake 时钟/定时器）。
	now      func() time.Time
	schedule permScheduler
	logger   *zap.Logger

	// auditSink 独立审计通道（M2-12a，默认 nil = 不改变现状）。
	// G3-A 策略事件放行/拒绝前同步落库；写失败 fail-closed。
	auditSink sandbox.AuditSink

	// autoApprove 免审名单：ToolKind 命中即自动放行（选首个 allow 选项调 adapter.Approve），
	// 不置 waiting_input、不弹卡、不推 IM、不启动超时定时器。空 = 关闭（全部走人工审批）。
	autoApprove map[string]struct{}

	// sandboxEngine 沙箱判定 backend（M1-1）。默认 NoSandbox：Check 恒 InLease。
	sandboxEngine sandbox.Sandbox
	// taskResolver 任务级权限解析器（员工 P1-B：带任务级 MCP 只读白名单的副本；
	// nil = 用 sandbox.DefaultResolver()）。只读本字段，不改全局 Resolver。
	taskResolver *sandbox.Resolver
	// legacyChain 仅作回退开关（默认 false：走新链路 Classify→ForbiddenPolicy→LeaseCheck→autoApprove）。
	// 即使为 true，ForbiddenPolicy 仍恒执行（不得默认关闭 Forbidden）。
	legacyChain bool

	// sessionAlways 是用户在本次会话里点过"同类免审"的 ToolKind 集合。
	//
	// 为什么不让 agent 自己去记（ACP 的 allow_always / qodercli 的
	// proceed_always_and_save）：那等于把"这条以后都不用问了"写进 agent 的配置，
	// 而 pieqi 的 L2/L3 硬边界（model.RiskLevel.AutoApprovable）判据是**每一笔都要有人看**。
	// 透传 allow_always 之后 agent 不再发 RequestPermission，pieqi 连拦截的机会都没有 ——
	// 一次点击就把门禁从"人审"降级成"上次我点过"，而且跨会话、跨任务生效，无人能撤销。
	//
	// 所以这份记账留在 wire 里：受 pw.mu 保护、不落盘、随 wire.Unwire/会话销毁而消失。
	// 语义是"这个任务这一轮会话内，同类操作我认了"。
	//
	// ⚠️ 2026-10-31：`execute` / `other` / `delete` / `switch_mode` **不再**进这个集合
	// （见 kindSessionRememberable）。shell 的"同类"改记 sessionRecipes（命令配方），
	// 否则一次对 `rm -rf` 的「同类免审」会把本会话所有 shell 全放行。
	sessionAlways map[string]struct{}

	// sessionRecipes 是用户本会话点过「同类免审」的 shell 命令配方集合。
	// 配方由 agent.ShellRecipes 归一（如 `go test`、`npx vitest`），见 shell_recipe.go。
	// 与 sessionAlways 同生命周期：不落盘、随 Unwire 消失。
	sessionRecipes map[string]struct{}

	// turnAlways / turnRecipes 是用户在本 turn 点过「本轮同类免审」(approve_turn) 的集合。
	// 与 session 记忆同形、同硬边界（kindSessionRememberable / RecipeRememberable），
	// 但生命周期更短：新 EventUser（下一 turn）、终态转换、Unwire 时 ClearTurnMemory。
	// turnN 记录写入时的 CurrentTurnCount，供日志与诊断；命中判据靠 Clear 边界，不跨 turn。
	turnN       int
	turnAlways  map[string]struct{}
	turnRecipes map[string]struct{}

	// trustedRecipes 来自 Settings.TrustedRecipes（跨任务、落盘）。
	// 建会话时拷入；改设置只影响之后新建的会话（与 autoApprove 同纪律）。
	trustedRecipes map[string]struct{}

	// localExecuteOK 来自 Settings.AutoApproveLocalExecute（ADR-0020）。
	// true 时对本机回环 curl/wget 探活免审；建会话时拷入。
	localExecuteOK bool

	// mu 守护 pending 与 closed。每个 pending entry 自带 done 标志，
	// 保证 Resolve 与超时定时器之间只有一个能真正驱动 adapter（先到先得）。
	mu      sync.Mutex
	pending map[string]*permPending // reqID -> entry
	closed  bool

	// 并发审批排队（P5 修复）：task.CurrentDecision 是单槽位（前端单卡），并发到达的多个
	// 审批请求若都往里写会互相覆盖 → 被覆盖的请求在 UI 不可见、任务假死到超时。这里让任一
	// 时刻只有一个请求进 CurrentDecision（displayed），其余进 queue，当前卡被 Resolve/超时
	// 处理后才逐个提升展示，保证每个挂起审批最终都被用户看到。
	displayed string   // 当前已展示进 CurrentDecision 的 reqID；空 = 无展示
	queue     []string // 等待展示的 reqID（FIFO）

	// settled 已结算的请求（reqID → 结果）。**有界**FIFO，超过 settledMax 淘汰最旧。
	//
	// 为什么非要留痕：pending 只在"等人回"的窗口里有 entry，一旦批完就删；而前端手里的
	// 那张卡不会随 task_updated 立刻消失（网络抖动、断线重连拿到的旧快照、用户手慢）。
	// 于是"同一个 reqID 再投一次"是**常态**，不是异常。没有这张表就分不清
	// "你早就批过了"与"这个 id 根本不存在"，只能一律回 409 no pending ——
	// 2026-10-23 f74bcb09 会话后期 16 条 no pending 全属前者。
	//
	// 只存 reqID/结论/工具名，不存 options/RawInput：这里要回答的是"批过没有"，
	// 不是"再批一次"（重放一次 allow 的意义在 approve_same 分支里单独论证）。
	settled map[string]*settledPerm
	order   []string // settled 的插入顺序（FIFO 淘汰用）

	// timeoutCooldown 超时后的同指纹短冷却：指纹 → 冷却截止时刻。
	// 打断"超时 deny → agent 立刻再挂同类 execute → 再等 30m"的连锁（一周日志主痛点）。
	timeoutCooldown map[string]time.Time

	// onApproved 审批 settled(approve) 后回调（含免审自动放行）。
	// ACP 下 reqID≈ToolCallID，供 ToolCallHandle 启动 result 看门狗。
	// 在释放 pw.mu 之后调用，避免与 tool wire 锁顺序纠缠。
	onApproved func(toolCallID string)

	// onApprovalExpired 审批等待达总上限（approval timeout）时回调（TaskRunner 走 failTask）。
	onApprovalExpired func(taskID, reqID, toolTitle string, waited, maxWait time.Duration)

	// scopedSessions 沙箱 OutOfLease 的 scoped session（M0-0 §6 / M3-1）：
	// approve_session / approve_turn 在 OutOfLease 上批准的 scope 只在同一 Attempt +
	// TTL 内自动放行同一 (CanonicalOp, Resources)，不跨 Attempt，不扩大 scope。
	// 非沙箱模式不使用本表（保持 v1 session/turn 语义不变）。
	scopedSessions map[string]scopedSessionEntry
	// scopedNow 测试注入时钟；nil 用 time.Now。
	scopedNow func() time.Time
}

// sandboxScopedSessionTTL 沙箱 OutOfLease scoped session 的 TTL（M0-0 §6 "绑 Attempt + TTL"）。
// 任务结束/Attempt 变化/wire 拆卸同样失效；TTL 是额外上界。
const sandboxScopedSessionTTL = 30 * time.Minute

// scopedSessionEntry 一条沙箱 OutOfLease scoped session 记忆。
type scopedSessionEntry struct {
	// M4-2：scoped session 绑定完整执行身份 (LogicalTaskID, TaskID, Attempt)，不跨 Attempt/任务。
	logicalTaskID string
	taskID        string
	attempt       int
	turnScoped    bool
	expiresAt     time.Time
}

// permissionTimeoutCooldown 超时后同指纹冷却窗口。
const permissionTimeoutCooldown = 60 * time.Second

// settledMax settled 表上限。审批是低频动作（一场会话几十到上百次），256 足够覆盖
// "用户还在看那一屏卡"的窗口；再往上加只是让内存随会话长度无界增长。
const settledMax = 256

// settledPerm 一个已结算请求的结论。
type settledPerm struct {
	toolTitle string
	toolKind  string   // ACP ToolKind；"已拒绝后又要批"时用它补一次同类免审
	recipes   []string // shell 配方；approve_same 补偿时优先按配方记账
	kind      string   // PermResolveApproved / PermResolveDenied
	timed     bool     // 超时（仅 denied 有意义）
}

// permPending 一个待审批请求的本地状态。
type permPending struct {
	reqID           string
	req             agent.PermissionRequest  // 原始/已分类请求快照（M1-4 decision 事件发射用）
	toolTitle       string                   // 工具名（展示卡标题），排队提升时复用
	toolKind        string                   // ACP ToolKind，排队提升时复用（决定 risk，见 RiskOfKind）
	recipes         []string                 // 从 RawInput 抽出的 shell 配方（可空）
	outOfLease      bool                     // 该请求判定为 OutOfLease（决定 approve_session 是否记 scoped session）
	outOfLeasePaths []string                 // OutOfLease 越界目标路径（卡片展示；空 = 非越界/无）
	grantRoots      []string                 // OutOfLease 批准后将扩权的目录根（卡片展示）
	attempt         int                      // 卡片生成时的任务 Attempt（scoped session 绑定用）
	segments        []model.DecisionSegment  // 复合命令分段风险（len<2 时为空）
	summary         string                   // 决策摘要（buildPermSummary 结果），排队提升时复用
	options         []agent.PermissionOption // 记录的 ACP 选项，供 Resolve 映射 approve/deny
	timer           permTimer                // 总等待上限定时器；到期以 approval timeout 终止
	remind          permTimer                // 提醒定时器（每隔 timeout 提醒，不拒绝）；与 timer 同生共灭
	done            bool                     // 已被 Resolve 或到期处理（先到先得，另一方放弃）
	// shownAt 是本请求**真正展示给用户**的时刻（show() 里赋值）。
	//
	// 为什么需要它（而不是复用 setWaitingApproval 的时间）：排队中的请求不会被立刻展示，
	// 它可能等前一张卡处理完才提升。用"入队时刻"算等待时长会把队列等待也算进去，
	// 掩盖"卡片到底什么时候才可见"。只用于日志与诊断。
	shownAt  time.Time
	deadline time.Time // shownAt + maxWait（总等待上限）
}

// WirePermission 把一个 AgentAdapter 的 OnPermissionRequest 回调接到任务状态机 + EventBus + IM 通知。
//
// 注册后，adapter 每产出一个权限请求（ACP RequestPermission），回调内：
//  1. 记录 reqID→options；
//  2. task 置 waiting_input，建 Decision{Kind:approval, Options:[approve,deny]}，store.Update 持久化；
//  3. Publish task_updated（PWA 经前端 renderDetail 弹审批卡片）；
//  4. notify 回调往 IM 原渠道推送「需要决策」（仿 notifyWaitingInput 文案）；
//  5. 启动定时器：每隔 timeout 发提醒（不拒绝）；达 maxWait 以 approval timeout 终止。
//
// notify 为 nil 表示无 IM 渠道（HTTP/CLI 来源），跳过 IM 推送。
// timeout<=0 时取 defaultPermissionTimeout（2h，见 pieqi.hook_timeout）。
// autoApprove 为免审名单（按 ACP ToolKind 匹配）：命中的权限请求直接自动放行，不中断等人工审批。
// logger 为 nil 时用 zap.NewNop()（静默）。
//
// 返回 *PermissionWire，调用方经 Resolve 投递用户决策，结束时 Unwire 拆卸。
func WirePermission(adapter agent.AgentAdapter, bus *EventBus, store *TaskStore, taskID string, notify func(*model.Task, string), timeout time.Duration, autoApprove []string, logger *zap.Logger) *PermissionWire {
	if timeout <= 0 {
		timeout = defaultPermissionTimeout
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	pw := &PermissionWire{
		adapter:         adapter,
		bus:             bus,
		store:           store,
		taskID:          taskID,
		notify:          notify,
		timeout:         timeout,
		maxWait:         DefaultApprovalMaxWait,
		now:             time.Now,
		schedule:        defaultPermSchedule,
		logger:          logger,
		pending:         make(map[string]*permPending),
		sessionAlways:   make(map[string]struct{}),
		sessionRecipes:  make(map[string]struct{}),
		turnAlways:      make(map[string]struct{}),
		turnRecipes:     make(map[string]struct{}),
		trustedRecipes:  make(map[string]struct{}),
		settled:         make(map[string]*settledPerm),
		timeoutCooldown: make(map[string]time.Time),
		scopedSessions:  make(map[string]scopedSessionEntry),
		sandboxEngine:   sandbox.NoSandbox{},
	}
	pw.setAutoApprove(autoApprove)
	adapter.OnPermissionRequest(pw.onPermissionRequest)
	// Cursor ACP：Prompt 可能先以 cancelled 收轮，RequestPermission 经 ctx 取消；
	// 若不摘 pending，soft-complete 会把孤儿卡打成 approval unresolved。
	if n, ok := adapter.(agent.PermissionEndedNotifier); ok {
		n.OnPermissionEnded(pw.onPermissionEnded)
	}
	return pw
}

// enrichToolUseFromPerm 用审批请求里的 RawInput 补全已落盘的同 id tool_use。
// ToolCallID 优先；空时退回 ReqID（ACP 下二者通常相同）。
func (pw *PermissionWire) enrichToolUseFromPerm(req agent.PermissionRequest) {
	if pw == nil || pw.store == nil || len(req.RawInput) == 0 {
		return
	}
	id := req.ToolCallID
	if id == "" {
		id = req.ReqID
	}
	if id == "" {
		return
	}
	info := agent.ToolCallUpdateInfo{ToolCallID: id, RawInput: req.RawInput}
	_, _ = pw.store.Update(pw.taskID, func(t *model.Task) bool {
		changed := false
		if mergeToolUseIntoTask(t, info) {
			changed = true
		}
		if attachToolDescription(t, info) {
			changed = true
		}
		if attachToolCommand(t, info) {
			changed = true
		}
		return changed
	})
}

// onPermissionEnded RequestPermission 因 ctx/进程退出结束（未走 Approve/Deny）时摘 pending。
// cancelled=false 预留；当前 ACP 路径只在取消时回调。
func (pw *PermissionWire) onPermissionEnded(reqID string, cancelled bool) {
	if reqID == "" {
		return
	}
	_ = cancelled
	pw.Abandon(reqID)
}

// Abandon 摘掉未 settle 的 pending（不调 adapter.Deny：RPC 侧已 cancelled）。
// 用于 Prompt cancelled / permission ctx 取消后避免孤儿卡与 Resume 连环 unresolved。
// 幂等；不存在的 reqID 为 no-op。
func (pw *PermissionWire) Abandon(reqID string) {
	if pw == nil || reqID == "" {
		return
	}
	pw.mu.Lock()
	if pw.closed {
		pw.mu.Unlock()
		return
	}
	entry, ok := pw.pending[reqID]
	if !ok || entry.done {
		pw.mu.Unlock()
		return
	}
	entry.done = true
	delete(pw.pending, reqID)
	stopPermTimers(entry)
	for i, r := range pw.queue {
		if r == reqID {
			pw.queue = append(pw.queue[:i], pw.queue[i+1:]...)
			break
		}
	}
	wasDisplayed := pw.displayed == reqID
	entryReq := entry.req
	if wasDisplayed {
		// 假装仍是 displayed，让 advance 提升队列或回 running（与 timeout/Resolve 同路径）。
		pw.rememberSettledLocked(reqID, entry.toolTitle, entry.toolKind, entry.recipes, PermResolveDenied, false)
		pw.mu.Unlock()
		if auditErr := pw.auditDecisionForReq(entryReq, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "abandoned"); auditErr != nil {
			pw.logAuditFailure(entryReq, auditErr)
		}
		pw.emitDecisionForReq(entryReq, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "abandoned")
		pw.logger.Info("approval abandoned (permission RPC ended without settle)",
			zap.String("task", pw.taskID),
			zap.String("req", reqID),
			zap.Bool("was_displayed", true),
		)
		if _, ok := pw.advance(reqID); !ok {
			_, _ = pw.forceClearDecision(reqID)
		}
		return
	}
	pw.rememberSettledLocked(reqID, entry.toolTitle, entry.toolKind, entry.recipes, PermResolveDenied, false)
	pw.mu.Unlock()
	if auditErr := pw.auditDecisionForReq(entryReq, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "abandoned"); auditErr != nil {
		pw.logAuditFailure(entryReq, auditErr)
	}
	pw.emitDecisionForReq(entryReq, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "abandoned")

	pw.logger.Info("approval abandoned (permission RPC ended without settle)",
		zap.String("task", pw.taskID),
		zap.String("req", reqID),
		zap.Bool("was_displayed", false),
	)
}

// AbandonAll 摘掉全部未 settle pending（Prompt cancelled / soft-fail 后清孤儿）。
func (pw *PermissionWire) AbandonAll() {
	if pw == nil {
		return
	}
	pw.mu.Lock()
	ids := make([]string, 0, len(pw.pending))
	for id := range pw.pending {
		ids = append(ids, id)
	}
	pw.mu.Unlock()
	for _, id := range ids {
		pw.Abandon(id)
	}
}

// SetTrustedRecipes 写入跨会话可信配方（建会话时由 TaskRunner 调用）。
// 空/nil = 不额外放行任何 L2 命令配方。硬边界配方静默丢弃（防御性，设置页已拦）。
func (pw *PermissionWire) SetTrustedRecipes(recipes []string) {
	set := make(map[string]struct{}, len(recipes))
	for _, r := range recipes {
		r = strings.TrimSpace(r)
		if r == "" || !agent.RecipeRememberable(r) {
			continue
		}
		set[r] = struct{}{}
	}
	pw.mu.Lock()
	pw.trustedRecipes = set
	pw.mu.Unlock()
}

// SetLocalExecuteAutoApprove 打开/关闭本机回环探活免审（ADR-0020）。
func (pw *PermissionWire) SetLocalExecuteAutoApprove(ok bool) {
	pw.mu.Lock()
	pw.localExecuteOK = ok
	pw.mu.Unlock()
}

// SetSandbox 注入沙箱判定 backend（M1-1）。nil 恢复 NoSandbox（Check 恒 InLease）。
// SetMCPReadonlyAllowlist 注入任务级 MCP 只读白名单（基于默认全局白名单的副本，
// 不修改全局 Resolver / sandbox.mcp_readonly_tools）。
func (pw *PermissionWire) SetMCPReadonlyAllowlist(tools []string) {
	if pw == nil {
		return
	}
	pw.mu.Lock()
	if len(tools) == 0 {
		pw.taskResolver = nil
	} else {
		pw.taskResolver = sandbox.DefaultResolver().WithMCPReadonlyTools(tools)
	}
	pw.mu.Unlock()
}

func (pw *PermissionWire) resolverForRequest() *sandbox.Resolver {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	if pw.taskResolver != nil {
		return pw.taskResolver
	}
	return sandbox.DefaultResolver()
}

func (pw *PermissionWire) SetSandbox(sb sandbox.Sandbox) {
	pw.mu.Lock()
	if sb == nil {
		sb = sandbox.NoSandbox{}
	}
	pw.sandboxEngine = sb
	pw.mu.Unlock()
}

// sandboxEngineActive 报告当前注入的沙箱 backend 是否为真实沙箱引擎
// （NoSandbox / nil 视为未启用：审批行为与无沙箱完全一致）。
func sandboxEngineActive(sb sandbox.Sandbox) bool {
	if sb == nil {
		return false
	}
	_, isNo := sb.(sandbox.NoSandbox)
	return !isNo
}

// sandboxBackend 返回当前沙箱 backend（持锁读取）。
func (pw *PermissionWire) sandboxBackend() sandbox.Sandbox {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	return pw.sandboxEngine
}

// grantPrechecker 可选能力：OutOfLease 弹卡前干跑扩租约结构性校验（只读）。
// 命中硬边界（如 cross_attempt_root）→ 直接 policy_deny，不弹「永远批不成」的卡。
type grantPrechecker interface {
	PrecheckGrant(task *model.Task, req agent.PermissionRequest) error
}

// outOfLeaseExplainer 可选能力：沙箱 backend 能给出 OutOfLease 的越界路径与将扩权目录
// （审批卡展示用）。LeaseSandbox 实现；NoSandbox/测试 fake 可不实现。
type outOfLeaseExplainer interface {
	ExplainOutOfLease(task *model.Task, req agent.PermissionRequest) sandbox.OutOfLeaseDetail
}

// SetLegacyPermissionChain 回退到旧分类链（仅作回退开关；ForbiddenPolicy 仍恒执行）。
func (pw *PermissionWire) SetLegacyPermissionChain(legacy bool) {
	pw.mu.Lock()
	pw.legacyChain = legacy
	pw.mu.Unlock()
}

func (pw *PermissionWire) permissionChainSettings() (sandbox.Sandbox, bool) {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	sb := pw.sandboxEngine
	if sb == nil {
		sb = sandbox.NoSandbox{}
	}
	return sb, pw.legacyChain
}

// SetOnApproved 登记批准后回调（方向 A：tool result 看门狗起算点）。nil 清除。
func (pw *PermissionWire) SetOnApproved(fn func(toolCallID string)) {
	pw.mu.Lock()
	pw.onApproved = fn
	pw.mu.Unlock()
}

// setAutoApprove 把免审名单转成 map 供 O(1) 命中判定；空/nil = 关闭免审。
func (pw *PermissionWire) setAutoApprove(tools []string) {
	if len(tools) == 0 {
		pw.autoApprove = nil
		return
	}
	set := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		set[t] = struct{}{}
	}
	pw.autoApprove = set
}

// onPermissionRequest OnPermissionRequest 回调实现：置 waiting_input + 推送 + 启动超时。
//
// 注意：本回调由 adapter 在 RequestPermission 中调用，实现应快速返回（adapter 内部阻塞等 Approve/Deny），
// 不要在此阻塞等待用户决策——用户决策经 Resolve 投递。参考 adapter.PermissionRequestFunc 注释。
func (pw *PermissionWire) onPermissionRequest(req agent.PermissionRequest) {
	// 审批请求常比 session/update 更早/更完整地带上 command（codebuddy Bash：
	// 时间线事件可能仍停在只有 description）。先把缺的键补进已有 tool_use，
	// 再走免审/弹卡——否则即使用户批了，事件流里也永远看不到命令原文。
	pw.enrichToolUseFromPerm(req)

	// M1 两阶段权限链：Classify → ForbiddenPolicy（两模式恒执行）→（沙箱? LeaseCheck）→ autoApprove → 卡片。
	sb, legacy := pw.permissionChainSettings()
	if !legacy {
		agentType := ""
		if pw.store != nil {
			if t, ok := pw.store.Get(pw.taskID); ok && t != nil {
				agentType = t.Agent
			}
		}
		req = pw.resolverForRequest().Apply(req, agentType)
	}
	// M1-4：每次工具调用必产 ToolInvocation（permission 路径兜底，toolcall wire 已有则补全）。
	// M2-12a：若注入 AuditSink，策略事件在放行/拒绝前同步落库；写失败 fail-closed。
	if err := pw.emitInvocationForReq(req); err != nil {
		pw.failClosedAudit(req, err)
		return
	}
	policyVerdict, policyReason := (sandbox.ForbiddenPolicy{}).Evaluate(req)
	verdict := policyVerdict
	reason := policyReason
	forceManual := req.Unclassified
	var currentTask *model.Task
	if pw.store != nil {
		if t, ok := pw.store.Get(pw.taskID); ok {
			currentTask = t
		}
	}
	if policyVerdict != sandbox.Forbidden {
		if sb != nil {
			verdict = sb.Check(currentTask, req)
			if verdict == sandbox.Forbidden {
				reason = "sandbox_forbidden"
			}
		}
	}
	// 沙箱任务禁止启动浏览器 e2e：srt-sandbox 受限令牌下 Chrome 内部子进程会反复
	// LogonUser(srt-sandbox) 失败（4625），10 次/10min 锁死账户并连坐 doctor 探针。
	// 真机 Chrome e2e 必须在宿主侧隔离实例执行；这里直接 policy_deny、不弹卡。
	if verdict != sandbox.Forbidden && currentTask != nil && currentTask.IsSandbox() &&
		sandbox.SandboxBrowserE2EForbidden(req) {
		verdict = sandbox.Forbidden
		reason = sandbox.SandboxBrowserE2EReason
	}
	// 沙箱越界明细（越界路径 + 将扩权目录）：卡片展示与 Grant 落 ACE 同源。
	var oolDetail sandbox.OutOfLeaseDetail
	if verdict == sandbox.OutOfLease {
		if ex, ok := sb.(outOfLeaseExplainer); ok && currentTask != nil {
			oolDetail = ex.ExplainOutOfLease(currentTask, req)
		}
	}
	// 扩租约可行性预检（2026-12-30 0d926059 事故）：cross_attempt_root 等硬边界
	// 人工批准也授不了——批准后 Grant fail-closed deny 会让对端取消整轮（prompt
	// cancelled）连坐任务失败。结构性不可授权 → 直接 policy_deny 不弹卡；
	// runner 层对 prompt cancelled 自动续跑并把原因带给 agent（prompt_cancel_recover.go）。
	if verdict == sandbox.OutOfLease && currentTask != nil {
		if pc, ok := sb.(grantPrechecker); ok {
			if perr := pc.PrecheckGrant(currentTask, req); perr != nil {
				code := sandbox.ReasonCode(perr)
				if code == "" {
					code = "not_grantable"
				}
				verdict = sandbox.Forbidden
				reason = "sandbox_grant_precheck:" + code
			}
		}
	}
	// M1-4：evaluation 与 decision 分离；forbidden 也先产 evaluation 再产 policy_deny decision。
	if err := pw.emitEvaluationForReq(req, verdict, reason, oolDetail); err != nil {
		pw.failClosedAudit(req, err)
		return
	}
	if verdict == sandbox.Forbidden {
		if err := pw.auditDecisionForReq(req, model.PermissionDecisionPolicyDeny, model.DenialSourcePolicy, reason); err != nil {
			pw.failClosedAudit(req, err)
			return
		}
		pw.emitDecisionForReq(req, model.PermissionDecisionPolicyDeny, model.DenialSourcePolicy, reason)
		pw.rejectForbidden(req, reason)
		return
	}
	scopedCovered := false
	if verdict == sandbox.OutOfLease {
		// M0-0 §6 / M3-1：OutOfLease 默认 allow-once；只有用户显式 approve_session /
		// approve_turn 记下的 scoped session（同 Attempt + TTL + 同 scope）才可免卡。
		if pw.scopedSessionCovers(req, currentTask) {
			scopedCovered = true
		} else {
			forceManual = true
		}
	}
	// 沙箱模式「租约内直接跑」（产品口径 2026-12-22）：沙箱引擎生效且任务为沙箱任务、
	// 判定 InLease 时，不论读写 / 是否 unclassified 一律自动放行（decision=auto，
	// reason=sandbox_in_lease），不再走 L0/L1 名单门槛；越界 OutOfLease 仍强制人工卡，
	// Forbidden 已在上面直接拒。
	sandboxInLease := verdict == sandbox.InLease && sandboxEngineActive(sb) &&
		currentTask != nil && currentTask.IsSandbox()
	if sandboxInLease {
		forceManual = false
	}
	// 免审名单命中（如 edit/delete/move 等文件改动类）：直接自动放行——
	// 不置 waiting_input、不弹卡、不推 IM、不启动超时，任务全程不中断。
	// Unclassified / OutOfLease 强制人工（OutOfLease 仅在显式 scoped session 命中时免卡）。
	if !forceManual {
		handled, autoReason, auditErr := pw.tryAutoApprove(req, scopedCovered, sandboxInLease)
		if auditErr != nil {
			pw.failClosedAudit(req, auditErr)
			return
		}
		if handled {
			// 免审也产 decision，标 decision=auto。
			pw.emitDecisionForReq(req, model.PermissionDecisionAuto, model.DenialSourcePolicy, autoReason)
			return
		}
	}
	// 超时冷却：同指纹在窗口内再来 → 直接 deny + settled，打断连锁弹卡。
	if pw.denyIfTimeoutCooldown(req) {
		pw.emitDecisionForReq(req, model.PermissionDecisionTimeoutDeny, model.DenialSourcePolicy, "timeout_cooldown")
		return
	}
	pw.mu.Lock()
	if pw.closed {
		// wire 已拆卸：不再处理，adapter 回调应已被置 nil，这里兜底直接拒。
		pw.mu.Unlock()
		return
	}
	attempt := 1
	if currentTask != nil {
		attempt = currentTask.EffectiveAttempt()
	}
	entry := &permPending{
		reqID:           req.ReqID,
		req:             req,
		toolTitle:       req.ToolTitle,
		toolKind:        req.ToolKind,
		recipes:         recipesFromPermission(req),
		outOfLease:      verdict == sandbox.OutOfLease,
		outOfLeasePaths: append([]string(nil), oolDetail.Paths...),
		grantRoots:      append([]string(nil), oolDetail.GrantRoots...),
		attempt:         attempt,
		segments:        decisionSegmentsFromPermission(req),
		summary:         buildPermSummary(req),
		options:         req.Options,
	}
	pw.pending[req.ReqID] = entry

	// 已有展示中的决策：本请求进队，等当前卡被 Resolve/超时处理后逐个提升（P5 修复，
	// 避免并发审批互相覆盖 CurrentDecision 导致部分审批在 UI 不可见、任务假死到超时）。
	if pw.displayed != "" {
		pw.queue = append(pw.queue, req.ReqID)
		pw.mu.Unlock()
		return
	}
	pw.displayed = req.ReqID
	pw.mu.Unlock()

	if !pw.show(req.ReqID, entry.toolTitle, entry.toolKind, entry.summary, entry.segments, entry.outOfLeasePaths, entry.grantRoots) {
		// task 不存在或已终态：清掉 pending 并 Deny，避免 agent 永久阻塞。
		pw.mu.Lock()
		delete(pw.pending, req.ReqID)
		pw.displayed = ""
		pw.mu.Unlock()
		if err := pw.auditDecisionForReq(req, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "task unavailable"); err != nil {
			pw.logAuditFailure(req, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = pw.adapter.Deny(ctx, req.ReqID)
		cancel()
		pw.emitDecisionForReq(req, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "task unavailable")
	}
}

// rejectForbidden Forbidden 类请求：两模式都直接拒、不产生卡、不置 waiting_input。
//
// 引导类拒绝（如沙箱侧浏览器 e2e 禁启）必须选中 ACP 的 reject 选项而不是 adapter.Deny：
// ACPAgent.Deny 发 Selected=false → toACPOutcome 返回 OutcomeCancelled，agent 会把整轮
// prompt 取消导致任务 failed；选中 reject_once 则是「该工具调用被拒」，agent 可继续跑完
// 本节点并改用宿主侧通道，语义上仍是拒绝、不产生卡。
func (pw *PermissionWire) rejectForbidden(req agent.PermissionRequest, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var err error
	if reason == sandbox.SandboxBrowserE2EReason {
		if rejectID, ok := agent.PickRejectOptionID(req.Options); ok {
			err = pw.adapter.Approve(ctx, req.ReqID, rejectID)
		} else {
			err = pw.adapter.Deny(ctx, req.ReqID)
		}
	} else {
		err = pw.adapter.Deny(ctx, req.ReqID)
	}
	cancel()
	pw.logger.Warn("permission forbidden: denied without card",
		zap.String("task", pw.taskID),
		zap.String("req", req.ReqID),
		zap.String("tool", req.ToolTitle),
		zap.String("tool_kind", req.ToolKind),
		zap.String("reason", reason),
		zap.Error(err),
	)
	pw.rememberSettled(req.ReqID, req.ToolTitle, req.ToolKind, recipesFromPermission(req), PermResolveDenied, false)
}

// tryAutoApprove 免审名单命中判定与放行：ToolKind 在 autoApprove / sessionAlways / turnAlways 中，
// 或本会话/本 turn 已记住的命令配方覆盖本请求全部段时，选首个 allow 选项直接 Approve。
//
// 返回 true 表示已处理（不再走人工审批）；以下情况返回 false，调用方回退到正常人工审批：
//   - 免审名单未命中且配方未覆盖；
//   - 请求只有 reject 选项（无 allow 选项可放行）；
//   - adapter.Approve 失败（如请求已被另一路径解决）——回退走人工审批，由 30min 超时兜底，
//     不会永久卡死。
func (pw *PermissionWire) tryAutoApprove(req agent.PermissionRequest, scopedCovered, sandboxInLease bool) (bool, string, error) {
	// M1-2：Unclassified 默认人工，任何免审路径（kind/配方/可信/本机探活）都不得自动放行。
	// 例外：沙箱租约内（sandboxInLease）按产品口径直接放行（写由 ACL/受限令牌兜底）。
	if req.Unclassified && !sandboxInLease {
		return false, "", nil
	}
	byKind, byTurnKind := pw.autoApproves(req.ToolKind)
	byRecipe := !byKind && pw.sessionRecipesCover(req)
	byTurnRecipe := !byKind && !byRecipe && pw.turnRecipesCover(req)
	byLocal := !byKind && !byRecipe && !byTurnRecipe && pw.localExecuteCovers(req)
	byScoped := scopedCovered && !byKind && !byRecipe && !byTurnRecipe && !byLocal
	if !sandboxInLease && !byKind && !byRecipe && !byTurnRecipe && !byLocal && !byScoped {
		return false, "", nil
	}
	optionID, ok := pickAllowOption(req.Options)
	if !ok {
		// 无 allow 选项无法自动放行：退回人工审批，让用户在卡上看到 reject 选项。
		pw.logger.Debug("auto-approve skipped: no allow option",
			zap.String("task", pw.taskID), zap.String("req", req.ReqID), zap.String("tool_kind", req.ToolKind))
		return false, "", nil
	}
	reason := "auto_approve"
	if sandboxInLease {
		reason = "sandbox_in_lease"
	} else if byScoped {
		reason = "scoped_session"
	}
	// M2-12a：放行前先同步写审计；写失败 fail-closed 直接拒绝，不调 adapter.Approve。
	// 具体 Deny/rememberSettled/任务事件由调用方 failClosedAudit 统一处理（避免重复 Deny）。
	if err := pw.auditDecisionForReq(req, model.PermissionDecisionAuto, model.DenialSourcePolicy, reason); err != nil {
		return true, reason, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := pw.adapter.Approve(ctx, req.ReqID, optionID)
	cancel()
	if err != nil {
		pw.logger.Warn("auto-approve failed, fall back to manual approval",
			zap.String("task", pw.taskID), zap.String("req", req.ReqID),
			zap.String("tool_kind", req.ToolKind), zap.Error(err))
		return false, "", nil
	}
	recipes := recipesFromPermission(req)
	if sandboxInLease {
		pw.logger.Debug("sandbox in-lease auto-approved (no card)",
			zap.String("task", pw.taskID), zap.String("req", req.ReqID),
			zap.String("tool", req.ToolTitle), zap.String("tool_kind", req.ToolKind),
			zap.String("option", optionID))
	} else if byScoped {
		pw.logger.Info("scoped session auto-pass applied",
			zap.String("task", pw.taskID), zap.String("req", req.ReqID),
			zap.String("tool_kind", req.ToolKind), zap.String("option", optionID))
	} else if byTurnKind || byTurnRecipe {
		pw.logger.Info("turn auto-pass applied",
			zap.String("task", pw.taskID),
			zap.Int("turn", pw.currentTurn()),
			zap.String("tool", req.ToolTitle),
			zap.String("tool_kind", req.ToolKind),
			zap.Strings("recipes", recipes),
			zap.String("via", "turn"))
	} else {
		pw.logger.Debug("auto-approved permission (no review)",
			zap.String("task", pw.taskID), zap.String("req", req.ReqID),
			zap.String("tool_kind", req.ToolKind), zap.String("option", optionID),
			zap.Bool("by_recipe", byRecipe),
			zap.Bool("by_local_execute", byLocal))
	}
	// 免审也要留痕：否则"这条 id 怎么查不到"里会混进一批其实已经被自动放行的请求。
	pw.rememberSettled(req.ReqID, req.ToolTitle, req.ToolKind, recipes, PermResolveApproved, false)
	return true, reason, nil
}

// scopedSessionScopeKey 生成 scoped session 的精确 scope 键（规范化 op + 排序资源）。
// 只匹配同一操作与同一资源集合；换路径/换命令不算命中（不扩大授权范围）。
func scopedSessionScopeKey(req agent.PermissionRequest) string {
	res := append([]string(nil), req.Resources...)
	sort.Strings(res)
	return strings.TrimSpace(req.CanonicalOp) + "|" + strings.Join(res, "\x1f")
}

// scopedNowTimeLocked 返回 scoped session 时钟；调用方持 pw.mu。
func (pw *PermissionWire) scopedNowTimeLocked() time.Time {
	if pw.scopedNow != nil {
		return pw.scopedNow()
	}
	return time.Now()
}

// scopedSessionCovers 判断当前请求是否被同一 Attempt、未过期的 OutOfLease scoped session 覆盖。
func (pw *PermissionWire) scopedSessionCovers(req agent.PermissionRequest, task *model.Task) bool {
	if task == nil {
		return false
	}
	attempt := task.EffectiveAttempt()
	key := scopedSessionScopeKey(req)
	pw.mu.Lock()
	defer pw.mu.Unlock()
	if len(pw.scopedSessions) == 0 {
		return false
	}
	now := pw.scopedNowTimeLocked()
	curTaskID := strings.TrimSpace(task.ID)
	if curTaskID == "" {
		curTaskID = strings.TrimSpace(pw.taskID)
	}
	logical := task.EffectiveLogicalTaskID()
	for k, ent := range pw.scopedSessions {
		if ent.expiresAt.IsZero() || !now.Before(ent.expiresAt) {
			delete(pw.scopedSessions, k)
			continue
		}
		if ent.attempt != attempt || ent.taskID != curTaskID || ent.logicalTaskID != logical {
			continue
		}
		if k == key {
			return true
		}
	}
	return false
}

// rememberScopedSession 在 OutOfLease 请求被人工 approve_session / approve_turn 放行后
// 记录一条精确 scope 的 scoped session（绑定 Attempt + TTL；turnScoped 随 turn 清空）。
func (pw *PermissionWire) rememberScopedSession(req agent.PermissionRequest, task *model.Task, turnScoped bool) {
	if task == nil {
		return
	}
	attempt := task.EffectiveAttempt()
	key := scopedSessionScopeKey(req)
	pw.mu.Lock()
	if pw.scopedSessions == nil {
		pw.scopedSessions = make(map[string]scopedSessionEntry)
	}
	taskID := strings.TrimSpace(task.ID)
	if taskID == "" {
		taskID = strings.TrimSpace(pw.taskID)
	}
	pw.scopedSessions[key] = scopedSessionEntry{
		logicalTaskID: task.EffectiveLogicalTaskID(),
		taskID:        taskID,
		attempt:       attempt,
		turnScoped:    turnScoped,
		expiresAt:     pw.scopedNowTimeLocked().Add(sandboxScopedSessionTTL),
	}
	pw.mu.Unlock()
	pw.logger.Info("sandbox scoped session remembered",
		zap.String("task", taskID),
		zap.String("logical_task_id", task.EffectiveLogicalTaskID()),
		zap.Int("attempt", attempt),
		zap.Bool("turn_scoped", turnScoped),
		zap.Duration("ttl", sandboxScopedSessionTTL))
}

// ClearScopedSessions 清空全部 OutOfLease scoped session（任务终态/Attempt 失效边界）。
func (pw *PermissionWire) ClearScopedSessions() {
	if pw == nil {
		return
	}
	pw.mu.Lock()
	pw.scopedSessions = make(map[string]scopedSessionEntry)
	pw.mu.Unlock()
}

// localExecuteCovers Settings 打开本机回环免审，且整条命令通过 LocalExecuteCommand。
func (pw *PermissionWire) localExecuteCovers(req agent.PermissionRequest) bool {
	pw.mu.Lock()
	ok := pw.localExecuteOK
	pw.mu.Unlock()
	if !ok {
		return false
	}
	cmd := commandFromPermRawInput(req.RawInput)
	if cmd == "" {
		return false
	}
	return agent.LocalExecuteCommand(cmd)
}

// rememberSettled 记下一条审批的最终结论（有界 FIFO）。调用方不持 pw.mu 或自行持锁 ——
// 本函数自己加锁，内部调用点都在释放 pw.mu 之后。
// 结论为 approved 时在放锁后触发 onApproved（看门狗起算；deny/timeout 不启）。
func (pw *PermissionWire) rememberSettled(reqID, toolTitle, toolKind string, recipes []string, conclusion string, timed bool) {
	if reqID == "" {
		return
	}
	pw.mu.Lock()
	pw.rememberSettledLocked(reqID, toolTitle, toolKind, recipes, conclusion, timed)
	hook := pw.onApproved
	pw.mu.Unlock()
	if conclusion == PermResolveApproved && hook != nil {
		hook(reqID)
	}
}

// rememberSettledLocked 同 rememberSettled，但要求调用方已持 pw.mu。
func (pw *PermissionWire) rememberSettledLocked(reqID, toolTitle, toolKind string, recipes []string, conclusion string, timed bool) {
	if pw.settled == nil {
		pw.settled = make(map[string]*settledPerm)
	}
	if _, exists := pw.settled[reqID]; !exists {
		pw.order = append(pw.order, reqID)
	}
	pw.settled[reqID] = &settledPerm{
		toolTitle: toolTitle,
		toolKind:  toolKind,
		recipes:   append([]string(nil), recipes...),
		kind:      conclusion,
		timed:     timed,
	}
	for len(pw.order) > settledMax {
		old := pw.order[0]
		pw.order = pw.order[1:]
		delete(pw.settled, old)
	}
}

// autoApproves 该 ToolKind 是否免审：配置名单（由 L0/L1 推导）命中，或用户本次会话/本 turn
// 点过"同类免审"（仅非宽泛 kind，见 kindSessionRememberable）。
// 第二个返回值 byTurn 表示命中的是 turnAlways（供 turn auto-pass 日志区分 via）。
func (pw *PermissionWire) autoApproves(kind string) (hit bool, byTurn bool) {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	if _, ok := pw.autoApprove[kind]; ok {
		return true, false
	}
	if _, ok := pw.sessionAlways[kind]; ok {
		return true, false
	}
	if _, ok := pw.turnAlways[kind]; ok {
		return true, true
	}
	return false, false
}

// sessionRecipesCover 本请求的全部 shell 配方是否已被会话记住 / 全局可信，
// 或单段本身已是 L0/L1 可免审。
//
// 复合命令取「每一段都覆盖」：用户只批过 `go test` 时，`Remove-Item x; go test` 仍弹卡。
func (pw *PermissionWire) sessionRecipesCover(req agent.PermissionRequest) bool {
	// 有 shell 命令原文时按**真实分段**（recipe + 段档位）判定：
	// 不能拿配方指纹（"sed"/"echo"）直接 ClassifyShellCommand —— 指纹丢写标志与
	// 重定向，会把 `sed -i` / `echo x > f` / `echo $(...)` 误判成只读并自动放行。
	if cmd := commandFromPermRawInput(req.RawInput); cmd != "" {
		segs, ok := agent.ClassifyShellCommandSegments(cmd)
		if !ok {
			// 不安全重定向 / 命令替换 / 危险原文：不得按段免审。
			return false
		}
		pw.mu.Lock()
		defer pw.mu.Unlock()
		for _, seg := range segs {
			if _, hit := pw.sessionRecipes[seg.Recipe]; hit {
				continue
			}
			if _, hit := pw.trustedRecipes[seg.Recipe]; hit {
				continue
			}
			if _, hit := pw.autoApprove[seg.Kind]; hit {
				continue
			}
			return false
		}
		return true
	}
	recipes := recipesFromPermission(req)
	if len(recipes) == 0 {
		return false
	}
	pw.mu.Lock()
	defer pw.mu.Unlock()
	for _, r := range recipes {
		if _, ok := pw.sessionRecipes[r]; ok {
			continue
		}
		if _, ok := pw.trustedRecipes[r]; ok {
			continue
		}
		return false
	}
	return true
}

// kindSessionRememberable 哪些 ToolKind 还能按「整类」记进 sessionAlways。
//
// execute/other/delete/switch_mode 太宽：一次点击等于本会话任意 shell/未知操作通行证。
// 它们改走配方记忆。read/search/fetch/think/edit/move 粒度够细，保持原语义。
func kindSessionRememberable(kind string) bool {
	switch kind {
	case "", "execute", "other", "delete", "switch_mode":
		return false
	default:
		return true
	}
}

// rememberSessionApproval 把「同类免审」落到配方集合，必要时再落到 ToolKind。
//
// 优先记可记住的配方；宽泛 kind（execute 等）即使没有配方也不进 sessionAlways。
func (pw *PermissionWire) rememberSessionApproval(kind string, recipes []string) {
	var kept []string
	for _, r := range recipes {
		if agent.RecipeRememberable(r) {
			kept = append(kept, r)
		}
	}
	pw.mu.Lock()
	if pw.sessionRecipes == nil {
		pw.sessionRecipes = make(map[string]struct{})
	}
	for _, r := range kept {
		pw.sessionRecipes[r] = struct{}{}
	}
	kindKept := false
	if kindSessionRememberable(kind) {
		if pw.sessionAlways == nil {
			pw.sessionAlways = make(map[string]struct{})
		}
		pw.sessionAlways[kind] = struct{}{}
		kindKept = true
	}
	pw.mu.Unlock()
	if len(kept) > 0 || kindKept {
		pw.logger.Info("session auto-pass remembered",
			zap.String("task", pw.taskID),
			zap.String("tool_kind", kind),
			zap.Bool("kind_kept", kindKept),
			zap.Strings("recipes", kept))
	}
}

// turnRecipesCover 本请求的全部 shell 配方是否已被本 turn 记住。
// 不含 trustedRecipes（那是跨会话设置）；复合命令取「每一段都覆盖」。
func (pw *PermissionWire) turnRecipesCover(req agent.PermissionRequest) bool {
	recipes := recipesFromPermission(req)
	if len(recipes) == 0 {
		return false
	}
	pw.mu.Lock()
	defer pw.mu.Unlock()
	for _, r := range recipes {
		if _, ok := pw.turnRecipes[r]; !ok {
			return false
		}
	}
	return true
}

// rememberTurnApproval 把「本轮同类免审」落到 turnRecipes / turnAlways。
// 硬边界与 rememberSessionApproval 完全一致；失败不记账由调用方保证（adapter 成功后才调）。
func (pw *PermissionWire) rememberTurnApproval(kind string, recipes []string) {
	var kept []string
	for _, r := range recipes {
		if agent.RecipeRememberable(r) {
			kept = append(kept, r)
		}
	}
	turn := pw.currentTurn()
	pw.mu.Lock()
	pw.turnN = turn
	if pw.turnRecipes == nil {
		pw.turnRecipes = make(map[string]struct{})
	}
	for _, r := range kept {
		pw.turnRecipes[r] = struct{}{}
	}
	kindKept := false
	if kindSessionRememberable(kind) {
		if pw.turnAlways == nil {
			pw.turnAlways = make(map[string]struct{})
		}
		pw.turnAlways[kind] = struct{}{}
		kindKept = true
	}
	pw.mu.Unlock()
	if len(kept) > 0 || kindKept {
		pw.logger.Info("turn auto-pass remembered",
			zap.String("task", pw.taskID),
			zap.Int("turn", turn),
			zap.String("tool_kind", kind),
			zap.Bool("kind_kept", kindKept),
			zap.Strings("recipes", kept))
	}
}

// ClearTurnMemory 清空本 turn 的同类免审记忆。公开方法，供 TaskRunner 在
// 新 EventUser / 终态 / Unwire 边界调用。
func (pw *PermissionWire) ClearTurnMemory() {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	pw.turnAlways = make(map[string]struct{})
	pw.turnRecipes = make(map[string]struct{})
	pw.turnN = 0
	for k, ent := range pw.scopedSessions {
		if ent.turnScoped {
			delete(pw.scopedSessions, k)
		}
	}
}

// currentTurn 当前任务事件流中的 Turn 数（EventUser 条数，1-based 累计；无则 0）。
func (pw *PermissionWire) currentTurn() int {
	t, ok := pw.store.Get(pw.taskID)
	if !ok || t == nil {
		return 0
	}
	return CurrentTurnCount(t.Events)
}

// recipesFromPermission 从权限请求抽出配方指纹列表。
//
// 优先 shell 命令段（复合命令多段）；没有可执行文本时再退到 MCP/工具名
// （ToolTitle，或 RawInput 里的 toolName）。无任何可记配方 → nil。
func recipesFromPermission(req agent.PermissionRequest) []string {
	cmd := commandFromPermRawInput(req.RawInput)
	if cmd != "" {
		if rs := agent.ShellRecipes(cmd); len(rs) > 0 {
			return rs
		}
	}
	if r := agent.ToolRecipe(req.ToolTitle); r != "" {
		return []string{r}
	}
	if r := agent.ToolRecipeFromRawInput(req.RawInput); r != "" {
		return []string{r}
	}
	return nil
}

// decisionSegmentsFromPermission 复合 shell 的分段风险；单段或非 shell → nil（UI 不渲染）。
func decisionSegmentsFromPermission(req agent.PermissionRequest) []model.DecisionSegment {
	cmd := commandFromPermRawInput(req.RawInput)
	if cmd == "" {
		return nil
	}
	segs := agent.ClassifyShellSegments(cmd)
	if len(segs) < 2 {
		return nil
	}
	out := make([]model.DecisionSegment, 0, len(segs))
	for _, s := range segs {
		out = append(out, model.DecisionSegment{
			Text: s.Text,
			Kind: s.Kind,
			Risk: RiskOfKind(s.Kind),
		})
	}
	return out
}

// commandFromPermRawInput 与 agent 侧 commandFromRawInputThenAny 对齐的轻量取命令。
// 放在 core 避免为了一行导出去改 agent API 表面；字段表与 agent.rawInputCommandKeys 同步。
func commandFromPermRawInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range []string{"command", "cmd", "code", "script", "input", "shell"} {
		s, _ := m[k].(string)
		if s != "" {
			return s
		}
	}
	return ""
}

// show 把 reqID 展示为当前决策：置 waiting_input(approval) + Publish + IM 通知 + 启动超时定时器。
// 返回是否成功应用（task 不存在或已终态时为 false，调用方负责 Deny 并清理展示状态）。
func (pw *PermissionWire) show(reqID, toolTitle, toolKind, summary string, segments []model.DecisionSegment, oolPaths, grantRoots []string) bool {
	updated, applied := pw.setWaitingApproval(reqID, toolTitle, toolKind, summary, segments, oolPaths, grantRoots)
	if !applied {
		return false
	}
	// PWA 经 task_updated 自动显示审批卡片（前端 renderDetail 已支持 approve/deny 按钮）。
	pw.bus.Publish(Event{Type: "task_updated", TaskID: pw.taskID, Task: updated})
	// IM 原渠道推送「需要决策」。
	pw.notifyApproval(updated)

	// 启动定时器：每隔 timeout 发提醒（不 Deny），达 maxWait 才以 approval timeout 终止。
	shownAt := pw.nowTime()
	pw.mu.Lock()
	if pw.closed {
		pw.mu.Unlock()
		return true
	}
	if entry, ok := pw.pending[reqID]; ok {
		entry.shownAt = shownAt // 只有真正展示的这一条才记时刻（排队提升也走这里）
		maxWait := pw.effectiveMaxWaitLocked()
		entry.deadline = shownAt.Add(maxWait)
		sched := pw.scheduleLocked()
		if entry.timer == nil {
			entry.timer = sched(maxWait, func() {
				pw.handleTimeout(reqID)
			})
		}
		// 提醒与总上限同生共灭（Resolve / Unwire / 到期都要 Stop，见 stopPermTimers）。
		if entry.remind == nil {
			if d := permReminderDelay(pw.timeout, maxWait); d > 0 {
				entry.remind = sched(d, func() {
					pw.handleReminder(reqID)
				})
			}
		}
	}
	queued := len(pw.queue)
	pw.mu.Unlock()

	// ── 审批生命周期日志①：发起 ──────────────────────────────────────────────
	//
	// 为什么用 Info 而不是 Debug（这是刻意的）：这三个时点（发起 / 确认 / 失败）是
	// "审批点了没反应"这类问题的**唯一可观测面**，而 release 模式下 Debug 不落盘
	// （见 logging.NewLogger）。事件频率低（每次人工审批三条），Info 的代价可忽略。
	//
	// 为什么要带 timeout/queued：排查"等太久"时必须能一眼区分两种情况 ——
	//   ① 卡片早就显示了，只是没人点（timeout 到点才失败）；
	//   ② 卡片卡在队列里根本没显示（queued>0），那用户"等"的其实不是他自己。
	pw.logger.Info("approval shown (waiting for human decision)",
		zap.String("task", pw.taskID),
		zap.String("req", reqID),
		zap.String("tool_kind", toolKind),
		zap.String("tool", toolTitle),
		zap.String("decision_id", decisionIDOf(updated)),
		zap.Duration("timeout", pw.timeout),
		zap.Int("queued_behind", queued),
		zap.Time("shown_at", shownAt),
	)
	return true
}

// decisionIDOf 取任务当前决策的 id（无决策时返回空串）。仅用于日志，nil-safe。
func decisionIDOf(t *model.Task) string {
	if t == nil || t.CurrentDecision == nil {
		return ""
	}
	return t.CurrentDecision.ID
}

// setWaitingApproval 把 task 置 waiting_input(approval) 并建 CurrentDecision。
// 返回更新后的 task 副本与是否应用（task 不存在或已终态时 applied=false）。
func (pw *PermissionWire) setWaitingApproval(reqID, toolTitle, toolKind, summary string, segments []model.DecisionSegment, oolPaths, grantRoots []string) (*model.Task, bool) {
	applied := false
	updated, err := pw.store.Update(pw.taskID, func(t *model.Task) bool {
		// 终态任务不再暂停（与 TaskRunner.transition 语义一致）。
		if t.Status == model.TaskCompleted || t.Status == model.TaskFailed || t.Status == model.TaskCancelled {
			return false
		}
		t.Status = model.TaskWaitingInput
		t.CurrentDecision = &model.Decision{
			ID:   reqID,
			Kind: model.DecisionKindApproval,
			// 标题只放"一屏读得完的一句话"（见 permLabel）：qodercli 把整条命令塞进
			// toolCall.title，原样进标题会让标题栏和摘要栏渲染同一串文本（卡片长度翻倍）。
			// 完整内容始终在 Summary 里 —— 批准前必须能看到它将做什么。
			ToolName: permLabel(toolTitle, toolKind),
			// 风险分级在这里落定：**和自动放行判据共用同一张表**（riskLevelKinds）。
			// 两者必须是同一个真相 —— 若卡片按一张表显示"L3 破坏性"、
			// 而放行逻辑按另一张表认为它可以自动通过，用户看到的强度就是谎言。
			Risk:            RiskOfKind(toolKind),
			Summary:         summary,
			Segments:        append([]model.DecisionSegment(nil), segments...),
			OutOfLeasePaths: append([]string(nil), oolPaths...),
			GrantRoots:      append([]string(nil), grantRoots...),
			// approve_session / approve_turn 只在这里出现 = 只有 ACP 路径支持"同类免审"。
			// hook 路径（claude PreToolUse）的 Resolve 不认这些值，前端按这份列表决定
			// 按钮 —— 用 Options 当能力声明，而不是让前端去猜"这是哪条路径"。
			Options:   []string{"approve", "deny", "approve_session", "approve_turn"},
			CreatedAt: time.Now(),
		}
		applied = true
		return true
	})
	if !applied || updated == nil {
		// 任务不存在或已终态：这次暂停请求不该展示（也不该留下悬挂状态）。
		return nil, false
	}
	if err != nil {
		// 内存已生效（waiting_input + CurrentDecision 都置上了），只是没落盘。
		// **绝不能**当成「不展示」：那会让调用方静默 Deny（用户看不到卡就被拒），
		// 同时内存里留下一个永远没人能 Resolve 的 waiting_input。
		// 内存是运行时唯一真相，卡片照常展示；磁盘留旧快照，重启后由 load() 的
		// 孤儿恢复兜底。
		pw.logger.Warn("persist waiting approval failed (card shown anyway)",
			zap.String("task", pw.taskID), zap.String("req", reqID), zap.Error(err))
	}
	return updated, true
}

// Resolve 投递用户审批决策。由 M4 的 AgentManager.Intervene 路由调用（ACP 路径）。
//
//   - choice="approve"：从记录的 options 选首个 allow（allow_once 优先，次 allow_always）→ adapter.Approve(reqID, optionID)
//   - choice="approve_session"：同 approve，另外把该请求记进本会话免审集合
//     （pieqi 侧记账，不写 agent 配置；见 sessionAlways 的注释）
//   - choice="approve_turn"：同 approve，另外记进本 turn 免审集合（ClearTurnMemory 边界清空）
//   - choice="deny"：选 reject 选项（reject_once 优先）用 Approve 选中；无 reject 选项则 adapter.Deny（→Cancelled）
//
// 成功后 task 回 running（清 CurrentDecision + Publish task_updated），停掉超时定时器。
//
// **幂等**：同一个 decisionID 批第二次（用户重复点、前端卡片过期、断线重连后的旧快照）不再
// 返回 409 "no pending permission"。已批过 ⇒ 这台手机的 agent 确实已经执行过那条命令，
// 这次"同一条命令"没有载体（RequestPermission 早已返回），只能把同一结论再投一次
// （agent 已把它当成本次允许，见 ACP 语义：重复投递被忽略）。
// 已拒绝/超时 ⇒ 同理再投一次拒绝；agent 早已收到"拒绝"，不会执行。
// 只有**从来不存在**的 id 才返回 missing 错误 —— 那才是调用方的问题（串任务/伪造 id）。
func (pw *PermissionWire) Resolve(decisionID, choice string) error {
	if strings.TrimSpace(decisionID) == "" {
		return fmt.Errorf("decision_id is required")
	}
	r, err := pw.resolveLocked(decisionID, choice)
	if err != nil {
		return err
	}
	if r.status == PermResolveMissing {
		return fmt.Errorf("no pending permission for decision %q", decisionID)
	}
	// 推进：有排队审批则提升下一个继续展示（task 仍 waiting_input），否则 task 回 running。
	pw.advance(decisionID)
	return nil
}

// ResolveRepeated 供"同一 decisionID 重复投递"的兜底路径（TaskRunner.Intervene 用）。
//
// 语义与 Resolve 相同，只是把"这在 ACP 里是一次重放"这件事写进日志，并显式返回结果状态，
// 让调用方决定是否算作一次成功的干预。返回 PermResolveMissing 时错误非 nil。
func (pw *PermissionWire) ResolveRepeated(decisionID, choice string) (string, error) {
	if strings.TrimSpace(decisionID) == "" {
		return PermResolveMissing, fmt.Errorf("decision_id is required")
	}
	startedAt := time.Now()
	pw.logger.Info("approval resolve repeated (decision already settled)",
		zap.String("task", pw.taskID),
		zap.String("decision_id", decisionID),
		zap.String("choice", choice),
		zap.Time("at", startedAt),
	)
	r, err := pw.resolveLocked(decisionID, choice)
	if err != nil {
		return r.status, err
	}
	pw.advance(decisionID)
	return r.status, nil
}

// hasSettled 报告 reqID 是否**已经**被批过或拒过（含自动放行）。供调用方在报告
// "no pending" 之前先判断到底是"批过了"还是"从来没有"。
func (pw *PermissionWire) hasSettled(reqID string) bool {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	_, ok := pw.settled[reqID]
	return ok
}

// resolveLocked Resolve 的主体：查表 → 先到先得摘除 → 驱动 adapter → 记 settled。
// 返回值 status 恒为 PermResolveMissing / PermResolveApproved / PermResolveDenied 之一。
func (pw *PermissionWire) resolveLocked(decisionID, choice string) (resolveResult, error) {
	startedAt := time.Now()
	pw.mu.Lock()
	entry, ok := pw.pending[decisionID]

	if !ok {
		// pending 里没有：先看 settled —— 那说明"这条早就处理过了"，不是"不存在"。
		settled, was := pw.settled[decisionID]
		pendingIDs := make([]string, 0, len(pw.pending))
		for k := range pw.pending {
			pendingIDs = append(pendingIDs, k)
		}
		displayed := pw.displayed
		queueLen := len(pw.queue)
		closed := pw.closed
		pw.mu.Unlock()

		if !was {
			// ── 审批生命周期日志③（真正失败）：无此 pending 且从未结算 ───────────
			// 这是"点了批准却没反应"里**唯一**真正该报警的形状：id 不属于本任务，
			// 或前端把另一个任务的 decision_id 投了过来。
			pw.logger.Warn("approval resolve FAILED: unknown decision id",
				zap.String("task", pw.taskID),
				zap.String("decision_id", decisionID),
				zap.String("choice", choice),
				zap.Strings("pending_now", pendingIDs),
				zap.String("displayed_now", displayed),
				zap.Int("queue_len", queueLen),
				zap.Bool("wire_closed", closed),
				zap.Time("resolved_at", startedAt),
			)
			return resolveResult{reqID: decisionID, status: PermResolveMissing},
				fmt.Errorf("no pending permission for decision %q", decisionID)
		}

		// 已结算：把同一结论再投一次（见 Resolve 的幂等说明）。
		pw.logger.Info("approval resolve re-delivered (already settled)",
			zap.String("task", pw.taskID),
			zap.String("decision_id", decisionID),
			zap.String("choice", choice),
			zap.String("settled_as", settled.kind),
			zap.Bool("settled_by_timeout", settled.timed),
			zap.Strings("pending_now", pendingIDs),
			zap.Time("resolved_at", startedAt),
		)
		return pw.redeliverSettled(decisionID, choice, settled)
	}

	if entry.done {
		// 理论到不了这里（done 的 entry 会同时被 delete 并写 settled），保险起见走同一套语义。
		st := &settledPerm{toolTitle: entry.toolTitle, toolKind: entry.toolKind, kind: PermResolveDenied}
		pw.mu.Unlock()
		return pw.redeliverSettled(decisionID, choice, st)
	}

	// 先到先得：标记 done 并摘除 entry，停定时器，确保超时回调不会重复驱动 adapter。
	entry.done = true
	stopPermTimers(entry)
	delete(pw.pending, decisionID)
	shownAt := entry.shownAt
	wasDisplayed := pw.displayed == decisionID
	// 若投递的是排队中（尚未展示）的请求：同样把它移出 queue，避免 advance 之后又把它
	// 提升展示成一个已被处理过的空决策卡（stale client 防御）。
	if pw.displayed != decisionID {
		for i, r := range pw.queue {
			if r == decisionID {
				pw.queue = append(pw.queue[:i], pw.queue[i+1:]...)
				break
			}
		}
	}
	options := entry.options
	toolKind := entry.toolKind
	recipes := append([]string(nil), entry.recipes...)
	reqSnap := entry.req
	pw.mu.Unlock()

	var adapterErr error
	status := PermResolveApproved
	switch choice {
	case "approve", "approve_session", "approve_same", "approve_turn":
		// approve_same：前端在"上一张卡已经批过"的竞态下改投的补偿动作 ——
		// 那条命令本来就应该放行，只是它的审批请求已经没有载体。pieqi 侧记成
		// "本会话同类免审"，让 agent 发起的**下一次**同类请求直接通过（不再等人工）。
		// 这与 approve_session 的落点相同，差别只在语义来源：一个是用户主动授权，
		// 一个是重放补偿。⚠️ approve_same 故意保持 session 作用域，不改成 turn：
		// 补偿若记 turn，轮末 Clear 后无处兑现。
		optionID, ok := pickAllowOption(options)
		if !ok {
			if auditErr := pw.auditDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "no allow option"); auditErr != nil {
				pw.logAuditFailure(reqSnap, auditErr)
			}
			pw.rememberSettled(decisionID, entry.toolTitle, entry.toolKind, recipes, PermResolveDenied, false)
			pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "no allow option")
			return resolveResult{reqID: decisionID, status: PermResolveDenied},
				fmt.Errorf("no allow option to approve for decision %q", decisionID)
		}
		// M2-12a：放行前同步写审计；写失败 fail-closed（拒绝，不调 adapter.Approve）。
		// 沙箱 OutOfLease 获批 = 扩租约（本任务有效）：先经 sandbox.Grant 把目标路径
		// 写进租约并物化 ACL（Apply 服务同步落 ACL），扩租约失败则不放行（fail-closed）。
		if entry.outOfLease {
			var grantTask *model.Task
			if pw.store != nil {
				if t, ok := pw.store.Get(pw.taskID); ok {
					grantTask = t
				}
			}
			if grantTask != nil && grantTask.EffectiveAttempt() == entry.attempt {
				if sb := pw.sandboxBackend(); sb != nil {
					if gerr := sb.Grant(grantTask, reqSnap, sandbox.Scope{}); gerr != nil {
						pw.logger.Warn("sandbox out-of-lease grant failed (deny, fail-closed)",
							zap.String("task", pw.taskID), zap.String("req", reqSnap.ReqID), zap.Error(gerr))
						if auditErr := pw.auditDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "sandbox_grant_failed"); auditErr != nil {
							pw.logAuditFailure(reqSnap, auditErr)
						}
						_ = pw.callAdapterDeny(decisionID)
						pw.rememberSettled(decisionID, entry.toolTitle, entry.toolKind, recipes, PermResolveDenied, false)
						pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "sandbox_grant_failed")
						return resolveResult{reqID: decisionID, status: PermResolveDenied},
							fmt.Errorf("sandbox lease grant failed: %w", gerr)
					}
				}
			}
		}
		if auditErr := pw.auditDecisionForReq(reqSnap, model.PermissionDecisionManualAllow, model.DenialSourcePolicy, "human approved"); auditErr != nil {
			pw.logAuditFailure(reqSnap, auditErr)
			_ = pw.callAdapterDeny(decisionID)
			pw.rememberSettled(decisionID, entry.toolTitle, entry.toolKind, recipes, PermResolveDenied, false)
			pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "audit_write_failed")
			return resolveResult{reqID: decisionID, status: PermResolveDenied}, auditErr
		}
		adapterErr = pw.callAdapterApprove(decisionID, optionID)
		// "同类免审"只在**这次真的放行了**之后记账：approve 失败说明这次没批，
		// 记下去会让以后同类静默通过。
		// 注意回给 agent 的仍是 allow_once —— 会话/turn 内的免审由 pieqi 自己判，
		// agent 侧那份"始终允许"不会被写（理由见 PermissionWire.sessionAlways）。
		// shell / 宽泛 kind 优先记配方，绝不把 execute 记进 Always。
		if adapterErr == nil && choice != "approve" {
			if entry.outOfLease {
				// 沙箱 OutOfLease：v1 按钮保留，但语义收紧为精确 scope + Attempt + TTL 的
				// scoped session（M0-0 §6）；不写非沙箱 session/turn 记忆。
				var curTask *model.Task
				if pw.store != nil {
					if t, ok := pw.store.Get(pw.taskID); ok {
						curTask = t
					}
				}
				if curTask != nil && curTask.EffectiveAttempt() == entry.attempt {
					pw.rememberScopedSession(reqSnap, curTask, choice == "approve_turn")
				}
			} else if choice == "approve_turn" {
				pw.rememberTurnApproval(toolKind, recipes)
			} else {
				pw.rememberSessionApproval(toolKind, recipes)
			}
		}
	case "deny":
		status = PermResolveDenied
		if auditErr := pw.auditDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "human denied"); auditErr != nil {
			pw.logAuditFailure(reqSnap, auditErr)
			_ = pw.callAdapterDeny(decisionID)
			pw.rememberSettled(decisionID, entry.toolTitle, entry.toolKind, recipes, PermResolveDenied, false)
			pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "audit_write_failed")
			return resolveResult{reqID: decisionID, status: PermResolveDenied}, auditErr
		}
		if optID, ok := pickRejectOption(options); ok {
			// 选中 reject 选项即拒绝（ACP Selected outcome 带该 optionId）。
			adapterErr = pw.callAdapterApprove(decisionID, optID)
		} else {
			// 无 reject 选项：投递 Cancelled。
			adapterErr = pw.callAdapterDeny(decisionID)
		}
	default:
		// 非法 choice：**不写 settled**（这次投递没有生效，不能让之后的正确投递被当成重放），
		// 也不推进 —— 但必须把 entry 放回 pending，否则这张卡就真的没人应答了。
		pw.mu.Lock()
		entry.done = false
		pw.pending[decisionID] = entry
		if wasDisplayed {
			pw.displayed = decisionID
		}
		pw.mu.Unlock()
		return resolveResult{reqID: decisionID, status: PermResolveMissing},
			fmt.Errorf("invalid choice %q (want approve/approve_session/approve_turn/approve_same/deny)", choice)
	}
	if adapterErr != nil {
		// adapter 拒绝（请求已被另一路解决 / 会话已关）：按已结算处理，让重复点击
		// 不再落到 no pending 上；结论取"未批准"，因为它确实没被放行。
		if auditErr := pw.auditDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "adapter error"); auditErr != nil {
			pw.logAuditFailure(reqSnap, auditErr)
		}
		pw.rememberSettled(decisionID, entry.toolTitle, entry.toolKind, recipes, PermResolveDenied, false)
		pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "adapter error")
		return resolveResult{reqID: decisionID, status: PermResolveDenied},
			fmt.Errorf("adapter: %w", adapterErr)
	}

	pw.rememberSettled(decisionID, entry.toolTitle, entry.toolKind, recipes, status, false)
	if status == PermResolveApproved {
		pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualAllow, model.DenialSourcePolicy, "human approved")
	} else {
		pw.emitDecisionForReq(reqSnap, model.PermissionDecisionManualDeny, model.DenialSourcePolicy, "human denied")
	}

	pw.logger.Info("approval settled",
		zap.String("task", pw.taskID),
		zap.String("decision_id", decisionID),
		zap.String("choice", choice),
		zap.Bool("was_displayed", wasDisplayed),
		zap.String("tool", entry.toolTitle),
		zap.Time("shown_at", shownAt),
		zap.Time("resolved_at", startedAt),
		zap.Duration("waited", startedAt.Sub(shownAt)),
	)
	return resolveResult{reqID: decisionID, status: status}, nil
}

// redeliverSettled 对一个已结算的 reqID 重投同一结论。
//
// 三条判据（都是"保守侧"）：
//   - 已批准 + 又要批 → 幂等成功、不再驱动 adapter；若是 approve_same（前端的补偿动作）
//     额外记一次同类免审，见下。
//     agent 已经执行过这条命令了，此时唯一**错误**的答复是拒绝。
//   - 已拒绝（人工或超时）+ 又要批 → 不再替 agent 补一个允许：RequestPermission 早已
//     返回，这个"批准"没有载体；改为记"同类免审"，让下一次同类请求直接通过，
//     同时把真实结论回报给调用方（否则用户会以为批准生效了）。
//   - 其余（拒绝重投拒绝 / 批过再拒绝）→ 与已发生的结论冲突，只记日志不改状态。
func (pw *PermissionWire) redeliverSettled(decisionID, choice string, settled *settledPerm) (resolveResult, error) {
	wantApprove := choice == "approve" || choice == "approve_session" || choice == "approve_same" || choice == "approve_turn"
	switch {
	case settled.kind == PermResolveApproved && choice == "approve_same":
		// 已批过 + 前端改投 approve_same：这是**用户第二次表达"允许"**，而它唯一的
		// 可兑现效果就是"以后同类直接过"（那条 RequestPermission 早已返回，没有载体）。
		// 这一步不能省成"什么都不做"：省掉它，用户点两次批准后得到的只有一张消失的卡，
		// 而 agent 下一次同类操作照样弹卡 —— 从用户视角看，就是"批了没用"。
		// 补偿故意记 session（不是 turn）：轮末 Clear 后仍要能兑现。
		pw.rememberSessionApproval(settled.toolKind, settled.recipes)
		return resolveResult{reqID: decisionID, status: PermResolveApproved}, nil
	case settled.kind == PermResolveApproved && choice == "approve_turn":
		pw.rememberTurnApproval(settled.toolKind, settled.recipes)
		return resolveResult{reqID: decisionID, status: PermResolveApproved}, nil
	case settled.kind == PermResolveApproved && wantApprove:
		// 已批准：重复投递不会再驱动一次执行，直接回"已经批过了"。
		return resolveResult{reqID: decisionID, status: PermResolveApproved}, nil
	case settled.kind == PermResolveDenied && choice == "approve_turn":
		pw.rememberTurnApproval(settled.toolKind, settled.recipes)
		return resolveResult{reqID: decisionID, status: PermResolveDenied}, nil
	case settled.kind == PermResolveDenied && wantApprove:
		// 已拒绝：没有载体可补，改记同类免审（下一次同类请求自动通过）。
		// approve_same / approve_session / approve 补偿仍记 session。
		pw.rememberSessionApproval(settled.toolKind, settled.recipes)
		return resolveResult{reqID: decisionID, status: PermResolveDenied}, nil
	default:
		return resolveResult{reqID: decisionID, status: settled.kind}, nil
	}
}

// stopPermTimers 停掉一条请求的超时与提醒定时器。
//
// Stop 并发安全；已触发但还没跑到的回调会自己看 entry.done（先到先得闸门），
// 所以这里不需要额外同步。
func stopPermTimers(e *permPending) {
	if e == nil {
		return
	}
	if e.timer != nil {
		e.timer.Stop()
	}
	if e.remind != nil {
		e.remind.Stop()
	}
}

// SetApprovalMaxWait 设置审批等待总上限（<=0 忽略，保持默认 24h）。
func (pw *PermissionWire) SetApprovalMaxWait(d time.Duration) {
	if pw == nil || d <= 0 {
		return
	}
	pw.mu.Lock()
	pw.maxWait = d
	pw.mu.Unlock()
}

// SetOnApprovalExpired 注入审批达总上限时的回调（TaskRunner 用于走 failTask 全链路）。
// nil 时 wire 自身把任务落 failed（测试/独立使用兜底）。
func (pw *PermissionWire) SetOnApprovalExpired(fn func(taskID, reqID, toolTitle string, waited, maxWait time.Duration)) {
	if pw == nil {
		return
	}
	pw.mu.Lock()
	pw.onApprovalExpired = fn
	pw.mu.Unlock()
}

func (pw *PermissionWire) nowTime() time.Time {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	return pw.nowLocked()
}

func (pw *PermissionWire) nowLocked() time.Time {
	if pw.now != nil {
		return pw.now()
	}
	return time.Now()
}

func (pw *PermissionWire) effectiveMaxWaitLocked() time.Duration {
	if pw.maxWait > 0 {
		return pw.maxWait
	}
	return DefaultApprovalMaxWait
}

func (pw *PermissionWire) scheduleLocked() permScheduler {
	if pw.schedule != nil {
		return pw.schedule
	}
	return defaultPermSchedule
}

// permReminderDelay 计算首次提醒延时：提醒间隔即 hook_timeout；若间隔不短于总上限则不排提醒
// （总上限定时器直接生效）。返回 <=0 表示不排提醒。
func permReminderDelay(interval, maxWait time.Duration) time.Duration {
	if interval <= 0 || maxWait <= 0 || interval >= maxWait {
		return 0
	}
	return interval
}

// handleReminder 到提醒间隔：只发提醒/通知（timeout_notice），不 Deny、不推进状态。
//
// 与旧语义的差别：旧版在 timeout 到点就 Deny + 回 running，导致 agent 对端取消整轮
// （prompt cancelled）并在夜间空转；现在任务保持 waiting_input（进程活），按间隔重复提醒，
// 直到用户处理或达到总上限（handleTimeout）。
func (pw *PermissionWire) handleReminder(reqID string) {
	pw.mu.Lock()
	entry, ok := pw.pending[reqID]
	if !ok || entry.done || pw.closed {
		pw.mu.Unlock()
		return
	}
	now := pw.nowLocked()
	if now.Before(entry.shownAt) {
		now = entry.shownAt
	}
	maxWait := pw.effectiveMaxWaitLocked()
	elapsed := now.Sub(entry.shownAt)
	remaining := maxWait - elapsed
	if remaining <= 0 {
		pw.mu.Unlock()
		return // 已到点，交给 handleTimeout
	}
	toolTitle := entry.toolTitle
	reqSnap := entry.req
	interval := pw.timeout
	sched := pw.scheduleLocked()
	if interval > 0 && remaining > interval {
		entry.remind = sched(interval, func() {
			pw.handleReminder(reqID)
		})
	} else {
		entry.remind = nil
	}
	pw.mu.Unlock()

	msg := fmt.Sprintf("审批等待已超过 %s，仍在等待人工决定（不自动拒绝）；最晚 %s 后以 approval timeout 终止",
		humanDuration(elapsed), humanDuration(remaining))
	pw.emitTimeoutNotice(reqSnap, "reminder", elapsed, maxWait, msg)
	pw.logger.Warn("approval timeout notice (still waiting for human decision)",
		zap.String("task", pw.taskID),
		zap.String("req", reqID),
		zap.String("tool", toolTitle),
		zap.Duration("waited", elapsed),
		zap.Duration("timeout", pw.timeout),
		zap.Duration("max_wait", maxWait),
		zap.Duration("remaining", remaining),
	)
	t, ok := pw.store.Get(pw.taskID)
	if !ok || t == nil {
		return
	}
	pw.notifyReminder(t, toolTitle, elapsed, remaining)
}

// notifyReminder 经 IM 提醒"审批仍在等待"（不再声称自动拒绝）。
func (pw *PermissionWire) notifyReminder(t *model.Task, toolTitle string, elapsed, remaining time.Duration) {
	if pw.notify == nil || t == nil || t.OriginChannel == "" || t.OriginChatID == "" {
		return
	}
	tool := ""
	if s := strings.TrimSpace(toolTitle); s != "" {
		tool = "（" + s + "）"
	}
	pw.notify(t, fmt.Sprintf("⏳ 任务 #%s 的审批%s已等待 %s 仍未处理，任务保持等待；最晚 %s 后以 approval timeout 终止",
		shortID(t.ID), tool, humanDuration(elapsed), humanDuration(remaining)))
}

// emitTimeoutNotice 记录 timeout_notice 事件（结构化载荷，向后兼容的新增事件类型）。
func (pw *PermissionWire) emitTimeoutNotice(req agent.PermissionRequest, kind string, waited, maxWait time.Duration, msg string) {
	pw.emitTaskEvent(model.TaskEvent{
		Type:      model.EventApprovalTimeoutNotice,
		ToolName:  req.ToolTitle,
		ToolUseID: req.ToolCallID,
		Text:      msg,
		Input: eventPayload(model.ApprovalTimeoutNoticePayload{
			ReqID:          req.ReqID,
			ToolUseID:      req.ToolCallID,
			ToolName:       req.ToolTitle,
			Kind:           kind,
			WaitedSeconds:  int64(waited / time.Second),
			MaxWaitSeconds: int64(maxWait / time.Second),
			Message:        msg,
		}),
	})
}

// humanDuration 把剩余时长压成人话：>=1 分钟按分钟向上取整，否则按秒（最小 1 秒）。
func humanDuration(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%d 分钟", int((d+time.Minute-1)/time.Minute))
	}
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		s = 1
	}
	return fmt.Sprintf("%d 秒", s)
}

// handleTimeout 达总等待上限（approval_max_wait）：显式以 approval timeout 终止任务。
//
// 与旧语义的差别：旧版把 hook_timeout 当上限，到点即 Deny + 回 running，agent 对端
// 取消整轮（prompt cancelled）。现在 hook_timeout 只负责提醒（handleReminder），
// 只有这里才 Deny（释放 agent 进程）、清掉全部挂起审批，并以 infra 错误 failed。
// 先到先得：若已被 Resolve 处理则放弃。
func (pw *PermissionWire) handleTimeout(reqID string) {
	pw.mu.Lock()
	entry, ok := pw.pending[reqID]
	if !ok || entry.done {
		pw.mu.Unlock()
		return
	}
	now := pw.nowLocked()
	if now.Before(entry.shownAt) {
		now = entry.shownAt
	}
	maxWait := pw.effectiveMaxWaitLocked()
	waited := now.Sub(entry.shownAt)
	entry.done = true
	// 任务即将 failed：清掉所有挂起审批（含排队项），停表并收集 reqID 统一 Deny，
	// 避免 agent 进程挂在 channel 上、或留下可点的僵尸卡。
	var denyIDs []string
	for id, e := range pw.pending {
		e.done = true
		stopPermTimers(e)
		denyIDs = append(denyIDs, id)
		pw.rememberSettledLocked(id, e.toolTitle, e.toolKind, e.recipes, PermResolveDenied, id == reqID)
		delete(pw.pending, id)
	}
	pw.queue = nil
	pw.displayed = ""
	shownAt := entry.shownAt
	toolTitle := entry.toolTitle
	reqSnap := entry.req
	pw.mu.Unlock()

	if auditErr := pw.auditDecisionForReq(reqSnap, model.PermissionDecisionTimeoutDeny, model.DenialSourcePolicy, errApprovalTimeoutPrefix); auditErr != nil {
		pw.logAuditFailure(reqSnap, auditErr)
	}
	pw.emitDecisionForReq(reqSnap, model.PermissionDecisionTimeoutDeny, model.DenialSourcePolicy, errApprovalTimeoutPrefix)

	pw.logger.Warn("approval timeout expired (max wait reached)",
		zap.String("task", pw.taskID),
		zap.String("req", reqID),
		zap.Time("shown_at", shownAt),
		zap.Time("timed_out_at", now),
		zap.Duration("waited", waited),
		zap.Duration("timeout", pw.timeout),
		zap.Duration("max_wait", maxWait),
	)

	// 达上限才 Deny：释放挂在 RequestPermission 上的 agent 进程。
	for _, id := range denyIDs {
		_ = pw.callAdapterDeny(id)
	}

	errMsg := approvalTimeoutError(maxWait, toolTitle)
	pw.emitTimeoutNotice(reqSnap, "expired", waited, maxWait, errMsg)

	if t, ok := pw.store.Get(pw.taskID); ok && t != nil {
		pw.notifyTimeout(t, maxWait)
	}

	pw.mu.Lock()
	hook := pw.onApprovalExpired
	pw.mu.Unlock()
	if hook != nil {
		hook(pw.taskID, reqID, toolTitle, waited, maxWait)
		return
	}
	pw.failTaskApprovalTimeout(errMsg)
}

// failTaskApprovalTimeout 无 TaskRunner 回调时的兜底：把任务落 failed 并清卡。
func (pw *PermissionWire) failTaskApprovalTimeout(errMsg string) {
	if pw.store == nil {
		return
	}
	applied := false
	updated, err := pw.store.Update(pw.taskID, func(t *model.Task) bool {
		if t.Status == model.TaskCompleted || t.Status == model.TaskFailed || t.Status == model.TaskCancelled {
			return false
		}
		t.Status = model.TaskFailed
		t.Error = errMsg
		t.CurrentDecision = nil
		now := time.Now()
		t.FinishedAt = &now
		applied = true
		return true
	})
	if !applied || updated == nil {
		return
	}
	if err != nil {
		pw.logger.Warn("persist approval timeout failure failed (publishing anyway)",
			zap.String("task", pw.taskID), zap.Error(err))
	}
	if pw.bus != nil {
		pw.bus.Publish(Event{Type: "task_updated", TaskID: pw.taskID, Task: updated})
	}
}

// advance 在当前展示决策 reqID 被 Resolve 或超时处理完毕后推进：
//   - 有排队请求：提升队首为当前决策继续展示（task 仍 waiting_input，PWA 弹下一张卡，
//     新定时器），返回其 task 副本与 true；
//   - 否则：清空展示并让 task 回 running（现有 backToRunning），返回其结果。
//
// 仅当 reqID 仍是当前展示决策时生效；展示已切换（异常防御）或已关闭时 no-op 返回 nil,false。
// 提升失败（task 已终态等）：该请求无法展示，Deny 掉避免 agent 死等，并清空剩余队列。
func (pw *PermissionWire) advance(reqID string) (*model.Task, bool) {
	pw.mu.Lock()
	if pw.closed || pw.displayed != reqID {
		pw.mu.Unlock()
		return nil, false
	}
	if len(pw.queue) == 0 {
		pw.displayed = ""
		pw.mu.Unlock()
		return pw.backToRunning(reqID)
	}
	next := pw.queue[0]
	pw.queue = pw.queue[1:]
	pw.displayed = next
	toolTitle, toolKind, summary := "", "", ""
	var segments []model.DecisionSegment
	var oolPaths, grantRoots []string
	if e, ok := pw.pending[next]; ok {
		toolTitle, toolKind, summary = e.toolTitle, e.toolKind, e.summary
		segments = e.segments
		oolPaths = e.outOfLeasePaths
		grantRoots = e.grantRoots
	}
	pw.mu.Unlock()

	if pw.show(next, toolTitle, toolKind, summary, segments, oolPaths, grantRoots) {
		t, _ := pw.store.Get(pw.taskID)
		return t, true
	}
	// 提升失败：task 已终态等，无法展示该请求。Deny 它并清空剩余队列（避免 agent 死等）。
	pw.mu.Lock()
	delete(pw.pending, next)
	rest := pw.queue
	pw.queue = nil
	pw.displayed = ""
	for _, r := range rest {
		delete(pw.pending, r)
	}
	pw.mu.Unlock()
	pw.denyRequests(append([]string{next}, rest...))
	return nil, false
}

// denyRequests 对一组 reqID 调 adapter.Deny（带超时上下文），逐个尽力而为。
func (pw *PermissionWire) denyRequests(reqIDs []string) {
	for _, rid := range reqIDs {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = pw.adapter.Deny(ctx, rid)
		cancel()
	}
}

// forceClearDecision 超时 advance 失败时强制清掉 CurrentDecision（及 waiting_input）。
// 与 backToRunning 的差别：不要求 displayed 仍指向该 req —— advance 已失败时 displayed
// 可能已空，但 store 里的卡还在。
func (pw *PermissionWire) forceClearDecision(decisionID string) (*model.Task, bool) {
	applied := false
	updated, err := pw.store.Update(pw.taskID, func(t *model.Task) bool {
		if t.CurrentDecision == nil {
			return false
		}
		if decisionID != "" && t.CurrentDecision.ID != decisionID {
			return false
		}
		t.CurrentDecision = nil
		if t.Status == model.TaskWaitingInput {
			t.Status = model.TaskRunning
		}
		applied = true
		return true
	})
	if !applied || updated == nil {
		return nil, false
	}
	if err != nil {
		pw.logger.Warn("persist force-clear decision failed (publishing anyway)",
			zap.String("task", pw.taskID), zap.String("decision", decisionID), zap.Error(err))
	}
	pw.bus.Publish(Event{Type: "task_updated", TaskID: pw.taskID, Task: updated})
	return updated, true
}

// permissionFingerprint 超时冷却用的指纹：优先 shell 配方，否则 toolKind+摘要。
func permissionFingerprint(recipes []string, toolKind, summary string) string {
	if len(recipes) > 0 {
		cp := append([]string(nil), recipes...)
		sort.Strings(cp) // 配方本身已归一；排序后拼接，顺序无关
		return "recipe:" + strings.Join(cp, "|")
	}
	sum := strings.ToLower(strings.TrimSpace(summary))
	if len(sum) > 160 {
		sum = sum[:160]
	}
	return "kind:" + strings.ToLower(strings.TrimSpace(toolKind)) + ":" + sum
}

// armTimeoutCooldown 超时后为该指纹开启冷却窗。
func (pw *PermissionWire) armTimeoutCooldown(recipes []string, toolKind, summary string) {
	fp := permissionFingerprint(recipes, toolKind, summary)
	if fp == "kind::" || fp == "kind:" {
		return
	}
	until := time.Now().Add(permissionTimeoutCooldown)
	pw.mu.Lock()
	pw.timeoutCooldown[fp] = until
	pw.mu.Unlock()
	pw.logger.Info("approval timeout cooldown armed",
		zap.String("task", pw.taskID),
		zap.String("fingerprint", fp),
		zap.Duration("cooldown", permissionTimeoutCooldown),
	)
}

// denyIfTimeoutCooldown 若命中超时冷却则 Deny + settled，返回 true 表示已处理。
func (pw *PermissionWire) denyIfTimeoutCooldown(req agent.PermissionRequest) bool {
	recipes := recipesFromPermission(req)
	fp := permissionFingerprint(recipes, req.ToolKind, buildPermSummary(req))
	pw.mu.Lock()
	until, ok := pw.timeoutCooldown[fp]
	if ok && time.Now().After(until) {
		delete(pw.timeoutCooldown, fp)
		ok = false
	}
	pw.mu.Unlock()
	if !ok {
		return false
	}
	pw.logger.Info("approval denied by timeout cooldown (same fingerprint)",
		zap.String("task", pw.taskID),
		zap.String("req", req.ReqID),
		zap.String("fingerprint", fp),
		zap.Time("cooldown_until", until),
	)
	if err := pw.auditDecisionForReq(req, model.PermissionDecisionTimeoutDeny, model.DenialSourcePolicy, "timeout_cooldown"); err != nil {
		pw.logAuditFailure(req, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = pw.adapter.Deny(ctx, req.ReqID)
	cancel()
	pw.rememberSettled(req.ReqID, req.ToolTitle, req.ToolKind, recipes, PermResolveDenied, true)
	return true
}

// backToRunning 把 task 从 waiting_input 置回 running（清 CurrentDecision），并 Publish task_updated。
// 仅当 task 仍卡在 decisionID 这个决策上时才改；返回更新后的 task 与是否应用。
func (pw *PermissionWire) backToRunning(decisionID string) (*model.Task, bool) {
	applied := false
	updated, err := pw.store.Update(pw.taskID, func(t *model.Task) bool {
		if t.Status != model.TaskWaitingInput {
			return false
		}
		if t.CurrentDecision == nil || t.CurrentDecision.ID != decisionID {
			return false // 已切到新决策，不覆盖
		}
		t.Status = model.TaskRunning
		t.CurrentDecision = nil
		applied = true
		return true
	})
	if !applied || updated == nil {
		return nil, false
	}
	if err != nil {
		// 同 setWaitingApproval：内存已经回到 running，只是没落盘 —— 照常推送，
		// 否则前端会一直停在上一张审批卡上（状态在内存里已经变了，UI 不同步）。
		pw.logger.Warn("persist back-to-running failed (publishing anyway)",
			zap.String("task", pw.taskID), zap.String("decision", decisionID), zap.Error(err))
	}
	pw.bus.Publish(Event{Type: "task_updated", TaskID: pw.taskID, Task: updated})
	return updated, true
}

// Unwire 拆卸：停所有定时器，Deny 挂起的请求（让 adapter 的 RequestPermission 不再死等），
// 注销回调（恢复 adapter 默认自动放行）。幂等。
func (pw *PermissionWire) Unwire() {
	pw.mu.Lock()
	if pw.closed {
		pw.mu.Unlock()
		return
	}
	pw.closed = true
	entries := pw.pending
	pw.pending = make(map[string]*permPending)
	pw.queue = nil
	pw.displayed = ""
	// turn 记忆随 Unwire 一并作废（会话销毁）。
	pw.turnAlways = make(map[string]struct{})
	pw.turnRecipes = make(map[string]struct{})
	pw.turnN = 0
	pw.scopedSessions = make(map[string]scopedSessionEntry)
	// settled **不在这里清**：拆卸后同一进程里仍可能有卡片残留（前端还没收到
	// task_updated），此时点下去应当得到"这次的审批随会话结束了"，而不是 no pending。
	// settled 本身有界（settledMax），随 wire 一起被 GC。
	pw.mu.Unlock()

	for _, e := range entries {
		stopPermTimers(e)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = pw.adapter.Deny(ctx, e.reqID)
		cancel()
	}
	pw.adapter.OnPermissionRequest(nil)
	if n, ok := pw.adapter.(agent.PermissionEndedNotifier); ok {
		n.OnPermissionEnded(nil)
	}
}

// --- IM 通知文案（仿 TaskRunner.notifyWaitingInput 的 approval 分支） ---

// notifyApproval 往 IM 原渠道推送「需要决策」。无 IM 渠道或无 notify 时静默跳过。
//
// 文案刻意短：手机上这条要能一眼看完"什么任务、什么操作、多重"，然后直接回 /approve。
// 风险等级带上（L2/L3 比"需要决策"更能提示该不该细看），但标题行不再重复工具名
// —— 摘要里通常已有。
func (pw *PermissionWire) notifyApproval(t *model.Task) {
	if pw.notify == nil || t == nil || t.OriginChannel == "" || t.OriginChatID == "" || t.CurrentDecision == nil {
		return
	}
	id := shortID(t.ID)
	summary := t.CurrentDecision.Summary
	if summary == "" {
		summary = t.CurrentDecision.ToolName
	}
	risk := t.CurrentDecision.Risk
	if risk == "" {
		risk = RiskL2 // 与 RiskOfKind / 前端 riskOf 同一条判据：缺省即 L2
	}
	text := fmt.Sprintf("⚠️ 任务 #%s · %s %s\n%s\n\n回复 /approve 或 /deny，或打开 PWA", id, risk, RiskLabel(risk), summary)
	// 沙箱越界：把批准后实际会扩权的目录带进 IM 文本（与卡片同源，避免"批了也不知道扩了哪"）。
	if roots := t.CurrentDecision.GrantRoots; len(roots) > 0 {
		text += "\n将扩权目录：" + strings.Join(roots, ", ")
	} else if paths := t.CurrentDecision.OutOfLeasePaths; len(paths) > 0 {
		text += "\n越界路径（无法扩权）：" + strings.Join(paths, ", ")
	}
	pw.notify(t, text)
}

// notifyTimeout 往 IM 原渠道推送「审批等待达总上限，任务已终止」。
func (pw *PermissionWire) notifyTimeout(t *model.Task, maxWait time.Duration) {
	if pw.notify == nil || t == nil || t.OriginChannel == "" || t.OriginChatID == "" {
		return
	}
	text := fmt.Sprintf("⌛ 任务 #%s 审批等待超过 %s，已终止（approval timeout）", shortID(t.ID), humanDuration(maxWait))
	pw.notify(t, text)
}

// --- adapter 调用包装（带超时上下文） ---

func (pw *PermissionWire) callAdapterApprove(reqID, optionID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return pw.adapter.Approve(ctx, reqID, optionID)
}

func (pw *PermissionWire) callAdapterDeny(reqID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return pw.adapter.Deny(ctx, reqID)
}

// --- 辅助 ---

// buildPermSummary 由 PermissionRequest 构造决策摘要：**全文，不截断**。
//
// 摘要栏是用户点"批准"前唯一能看到"将发生什么"的地方，而飞书那条 `/approve` 就印在同一段
// 文本下面 —— 在这里截断等于让人盲批。长度问题交给前端折叠展示（ApprovalCard/Banner 的
// "展开全文"），不靠删内容解决。
//
// 拼装：`ToolTitle：<RawInput 的人读内容>`（多行时换行接），两者缺一个就只给有的那个；
// 都没有才退到 KindLabel → 原始 JSON → ID。
//
// ⚠️ 不能写成"ToolTitle 非空就直接 return"（2026-10-21 的移动端事故）：
// dsh 的 `tool_call.title` 恒为**工具名**（pwsh / edit），于是那一版卡片上只有 "pwsh"，
// 真正要批的命令原文明明已经在 RawInput 里回填好了，却被这一行抢掉。
//
// **RawInput 不能直接原样倒出来**：那是给机器看的 JSON，用户看到的是
// `{"command":"$p=\"$env:USERPROFILE\\...\"","description":"Check if task file exists",
// "justification":"沙箱两次拒绝...","sandbox_permissions":"danger-full-access"}` 这种
// 转义后的乱码（转义符、字段名、英文说明混在一起，看不到"要执行什么"）。
// dsh 的 ACP 实现恰好不发 title 也不发 kind，一旦走到兜底分支，卡片上就只剩这串 JSON。
func buildPermSummary(req agent.PermissionRequest) string {
	// M2-10：MCP 工具审批卡必须显示 server + tool + 目标路径（如可解析），
	// 不能再只显示被剥成末段的工具名（用户无法判断是哪个 MCP 在操作）。
	if summary, ok := buildMCPSummary(req); ok {
		return summary
	}
	// switch_mode 请示：方案正文在 toolCall.content 文本块里（ACP 协议示例），
	// 不在 RawInput。优先用 ContentText，否则用户只能看到"Ready for implementation"
	// 这种标题，看不到要批准的计划。
	if req.ContentText != "" {
		if req.ToolTitle != "" && req.ToolTitle != req.ContentText {
			return joinToolAndInput(req.ToolTitle, req.ContentText)
		}
		return req.ContentText
	}
	// 工具名和命令**必须都在**卡片上（2026-10-21 用户反馈"移动端审批卡还是看不到具体命令"）：
	// 此前 title 非空就直接 return，而 dsh 的 title 恒为工具名（`pwsh` / `edit`），
	// 于是命令原文虽已回填进 RawInput，却被这一行抢掉了 —— 卡片上只剩"pwsh"三个字母。
	// 现在：title 非空时把 RawInput 的人读内容接在后面（`pwsh：<命令>`）；
	// 接上不了（编辑类没有 command、或不认识的字段）就原样返回 title，行为与旧版一致。
	if req.ToolTitle != "" {
		if s := summaryFromRawInput(req.RawInput); s != "" && s != req.ToolTitle {
			return joinToolAndInput(req.ToolTitle, s)
		}
		return req.ToolTitle
	}
	// ToolTitle 缺失：从 RawInput 里挑人读的内容。
	if s := summaryFromRawInput(req.RawInput); s != "" {
		return s
	}
	if req.ToolKind != "" {
		return KindLabel(req.ToolKind)
	}
	if len(req.RawInput) > 0 {
		const max = 200
		s := string(req.RawInput)
		r := []rune(s)
		if len(r) > max {
			s = string(r[:max]) + "…"
		}
		return s
	}
	return req.ToolCallID
}

// buildMCPSummary 组装 MCP 审批摘要：server + tool + target（目标路径可解析时）。
// 非 MCP 请求返回 ok=false，走原摘要逻辑（非沙箱/非 MCP 行为不变）。
func buildMCPSummary(req agent.PermissionRequest) (string, bool) {
	id, ok := agent.ResolveMCPToolIdentity(req.ToolTitle, req.RawInput)
	if !ok || id.Server == "" || id.Tool == "" {
		return "", false
	}
	parts := []string{"MCP", "server=" + id.Server, "tool=" + id.Tool}
	if target := agent.MCPToolTargetFromRawInput(req.RawInput); target != "" {
		parts = append(parts, "target="+target)
	}
	return strings.Join(parts, " "), true
}

// summaryFromRawInput 从工具入参里挑出**给人看**的内容，而不是把 JSON 原样倒出来。
//
// 各 agent 的入参形态不同，这里按"信息量从高到低"取第一个非空的已知字段：
//   - `command`（shell 工具）：直接就是要执行什么，最重要；
//   - `description`（dsh/claude 的意图说明）：command 缺失时的次选；
//   - `file_path` / `path`（编辑类工具）：要改哪个文件；
//   - `pattern` / `query` / `url`：找什么、访问哪里。
//
// 拼装规则：取到 command 时若同时有 description，把 description 作为前缀
// （"检查任务文件是否存在：<命令>"）—— 说明文字比命令原文更能一眼读懂意图。
// 只有 `file_path` 的编辑类工具把 justification / sandbox_permissions 一起带上
// （"改哪个文件" + "它要求的权限"），其余按 path/filename/pattern/query/url 依次兜底。
// 都不认识则返回空串，由调用方回退到原始 JSON（不认识就不猜）。
func summaryFromRawInput(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	str := func(k string) string {
		s, _ := m[k].(string) // 非字符串（数组/对象）一律视作没有
		return strings.TrimSpace(s)
	}

	command := str("command")
	desc := str("description")

	if command != "" {
		if desc != "" && desc != command {
			return desc + "：" + command
		}
		return command
	}
	// 编辑类工具：优先给"改哪个文件"，但 edit 常同时带 justification / sandbox_permissions
	// （"为什么改""以什么权限改"），那是审批**要看**的信息 —— 只给路径等于把
	// "它凭什么要绕过沙箱"藏起来。多行展示（卡片折叠 3 行 + 展开全文）。
	if fp := str("file_path"); fp != "" {
		d := str("path")
		if d == "" || d == fp {
			d = str("filename")
		}
		var extra []string
		if d != "" && d != fp {
			extra = append(extra, d)
		}
		for _, k := range []string{"justification", "sandbox_permissions"} {
			if v := str(k); v != "" {
				extra = append(extra, k+": "+v)
			}
		}
		if len(extra) == 0 {
			return fp
		}
		return fp + "\n" + strings.Join(extra, "\n")
	}
	for _, k := range []string{"description", "path", "filename", "pattern", "query", "url", "justification"} {
		if v := str(k); v != "" {
			return v
		}
	}
	return ""
}

// joinToolAndInput 把工具名与它的入参拼成卡片摘要。
//
// 单行命令用全角冒号接在工具名后面（`pwsh：git status`）：手机上省一行，
// 而"这是什么工具"与"它要做什么"本来就该在同一行读完。
// 多行命令换行接（`pwsh` 单独一行）：全角冒号后面紧跟换行会显得像被截断。
func joinToolAndInput(tool, input string) string {
	if strings.ContainsAny(input, "\r\n") {
		return tool + "\n" + input
	}
	return tool + "：" + input
}

// permLabelMaxRunes 审批卡标题的长度上限。超过就不如不说 —— 换成人读操作类型。
const permLabelMaxRunes = 40

// permLabel 审批卡标题：title 是"一行、够短"才用它，否则退化成 kind 的人读标签。
//
// 两条路各有得失，这里选"够短就说人话，否则只报类别"：
//   - claude-code / dsh 适配器给的可能是 "Bash" / "pwsh" 这种短名 → 原样保留；
//   - qodercli 给的是整条命令（实测最长 1109 字符，且与摘要栏是同一串文本）→ 只报"执行命令"，
//     完整命令留给摘要栏（可展开），标题不再重复一遍。
//
// 含换行的一律不用 —— 多行命令的**首行**往往没有信息量（`python -c "` 后面才是正文），
// 拿它当标题比只报类别更容易误导。
func permLabel(toolTitle, toolKind string) string {
	if toolTitle == "" || strings.ContainsAny(toolTitle, "\r\n") {
		return KindLabel(toolKind)
	}
	if len([]rune(toolTitle)) <= permLabelMaxRunes {
		return toolTitle
	}
	return KindLabel(toolKind)
}

// pickAllowOption 选首个 allow 选项（allow_once 优先，次 allow_always），返回其 optionId。
// Kind 归一与 OptionId 模糊匹配见 agent.PickAllowOptionID（Cursor 等 hyphen/空 Kind 兼容）。
func pickAllowOption(opts []agent.PermissionOption) (string, bool) {
	return agent.PickAllowOptionID(opts)
}

// pickRejectOption 选首个 reject 选项（reject_once 优先，次 reject_always），返回其 optionId。
func pickRejectOption(opts []agent.PermissionOption) (string, bool) {
	return agent.PickRejectOptionID(opts)
}

// shortID 取任务 ID 的前 8 字符用于 IM 文案（与 notifyWaitingInput/notifyFinished 一致）。
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
