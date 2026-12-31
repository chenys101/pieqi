// sessionadapter.go 把中性 AgentSession 桥接成现有 AgentAdapter 形状，并在其上提供
// session 驱动的 AgentManager 工厂——让现有 TaskRunner.runACP 状态机 / Wire* / reaper /
// 每项目并发信号量全部复用，任务驱动切到 agent.Open("claude"|"qoder")（multi-agent 修订版
// Step 3/4 的接线层）。
//
// 语义映射（与 ACPAgent 对齐，见 acp.go 注释）：
//   - NewSession → agent.Open(OpenParams{Agent, Cwd, ResumeFrom})（懒建桥会话；qoder 懒 spawn）
//   - SendPrompt → sess.Prompt（阻塞到 turn_end；桥权限挂起期间经 RespondPermission 放行）
//   - OnContentDelta / OnPermissionRequest / OnToolCallUpdate → OnEvent 翻译
//   - Approve / Deny → sess.RespondPermission
//   - Done → 会话事件流终止（桥崩 / 关停）；正常多轮保活不关
//   - RealSessionID → 桥会话的 SDK resume id（turn_end 后才有；无则回退 sessionID）
package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"pieqi/internal/agent/transport"

	"go.uber.org/zap"
)

// AgentKindSession 标识 sessionBackedAdapter（agent.Open 工厂驱动的会话）。
const AgentKindSession AgentKind = "session"

// 合成权限选项（**仅**用于底层不带选项的会话，如 claude 桥）。
// claude 桥的 RespondPermission(allow, optionID) 只认 allow、无 optionId 概念，
// 故给它一个 allow_once，让 PermissionWire.Resolve 的 approve 走到 Approve、
// deny 落到 Deny（pickRejectOption 无匹配 → callAdapterDeny → RespondPermission(allow=false)）。
//
// ACP 系会话（qoder）自带真实选项，必须原样透传，**不要**用这个覆盖 ——
// 详见 onEvent 的 EventPermissionNeeded 分支注释。
var sessionPermOptions = []PermissionOption{
	{ID: "allow", Name: "允许", Kind: PermissionOptionAllowOnce},
}

// sessionBackedAdapter 把 AgentSession 桥接成 AgentAdapter。
var (
	_ AgentAdapter = (*sessionBackedAdapter)(nil)
	_ PlanReporter = (*sessionBackedAdapter)(nil)
)

type sessionBackedAdapter struct {
	name             string
	open             func(ctx context.Context, p OpenParams) (AgentSession, error)
	logger           *zap.Logger
	transportFactory transport.Factory

	mu      sync.Mutex
	sess    AgentSession
	sid     string
	onDelta ContentDeltaFunc
	onPerm  PermissionRequestFunc
	onTool  ToolCallUpdateFunc
	// onUsage 用量回调。与上面三个一样必须**显式转发**：TaskRunner 拿到的 adapter
	// 是本类型（不是底层 AgentSession），WireUsage 靠类型断言找 UsageReporter；
	// 不实现这个接口，用量就会静默丢掉（2026-10-09 实测踩过：日志里 acp usage update
	// 一直在打，任务文件里 usage 却恒为空）。
	onUsage UsageUpdateFunc
	// onGoal goal 状态回调（当前仅 claude 桥有该事件）。
	// 与 onUsage 同一条纪律：WireGoal 靠类型断言找 GoalReporter，这里不实现就静默丢。
	onGoal GoalUpdateFunc
	// onPlan Agent Plan 回调（cursor/create_plan、ACP session/update plan）。
	// 与 onUsage 同一条纪律：WirePlan 靠类型断言找 PlanReporter；这里不实现时
	// create_plan 日志仍显示 accepted，但 Task.Plan 永不落库、前端 sticky 空白。
	onPlan PlanUpdateFunc

	done     chan struct{}
	doneOnce sync.Once

	// bootstrap 预置期 Bootstrap 隔离标志（见 BootstrapModeSetter）。NewSession 建立底层会话时
	// 补设；底层不支持该隔离时 fail-closed（关闭会话并返回 ErrBootstrapMode）。
	bootstrap atomic.Bool
}

// newSessionBackedAdapter 创建桥接 adapter。open 为 nil 时用全局 agent.Open。
func newSessionBackedAdapter(name string, open func(context.Context, OpenParams) (AgentSession, error)) *sessionBackedAdapter {
	if open == nil {
		open = Open
	}
	return &sessionBackedAdapter{name: name, open: open, done: make(chan struct{})}
}

func (a *sessionBackedAdapter) NewSession(ctx context.Context, cfg SessionConfig) (string, error) {
	a.mu.Lock()
	if a.sess != nil {
		a.mu.Unlock()
		return "", errors.New("session adapter: NewSession already called")
	}
	a.mu.Unlock()

	sess, err := a.open(ctx, OpenParams{Agent: a.name, Cwd: cfg.Cwd, ResumeFrom: cfg.ResumeFrom, TaskID: cfg.TaskID, Model: cfg.Model, Sandbox: cfg.Sandbox, SandboxEnv: cfg.SandboxEnv, SandboxFS: cfg.SandboxFS, MCP: cfg.MCP, TransportFactory: a.transportFactory, Attempt: cfg.Attempt})
	if err != nil {
		return "", err
	}
	sess.OnEvent(a.onEvent)
	a.mu.Lock()
	a.sess = sess
	a.sid = sess.ID()
	bootstrap := a.bootstrap.Load()
	a.mu.Unlock()
	if bootstrap {
		// 预置期隔离：底层会话必须支持，否则 fail-closed（绝不把无隔离会话放进池）。
		setter, ok := sess.(BootstrapModeSetter)
		if !ok || !setter.SetBootstrapMode(true) {
			_ = sess.Close(ctx)
			a.mu.Lock()
			a.sess = nil
			a.sid = ""
			a.mu.Unlock()
			return "", ErrBootstrapMode
		}
	}
	return a.sid, nil
}

// SetBootstrapMode 实现 BootstrapModeSetter：记录预置期隔离状态并透传给已建立的底层会话。
// 会话尚未建立（NewSession 前调用）时只需记录，NewSession 会补设并校验；
// 解除隔离（on=false）永远允许；开启隔离而底层不支持时返回 false。
func (a *sessionBackedAdapter) SetBootstrapMode(on bool) bool {
	if a == nil {
		return false
	}
	a.bootstrap.Store(on)
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return true
	}
	setter, ok := sess.(BootstrapModeSetter)
	if !ok {
		return !on
	}
	return setter.SetBootstrapMode(on)
}

// RealSessionID 返回可续问的真实句柄：桥会话取 SDK resume id（turn_end 后才有），
// 无则回退 sessionID（qoder ACP 的 sessionID 即真实协议 id）。
func (a *sessionBackedAdapter) RealSessionID(sessionID string) string {
	if id := a.ResumeID(); id != "" {
		return id
	}
	return sessionID
}

// ResumeID 暴露底层会话的续问句柄（TaskRunner.refreshResumeID 轮末回写 ACPSessionID 用）。
// 底层是桥会话时返回 SDK resume id（turn_end 后才有）；否则（qoder sessionAdapter）返回 ""。
func (a *sessionBackedAdapter) ResumeID() string {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if r, ok := sess.(interface{ ResumeID() string }); ok {
		return r.ResumeID()
	}
	return ""
}

func (a *sessionBackedAdapter) SendPrompt(ctx context.Context, sessionID, prompt string) error {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return errors.New("session adapter: SendPrompt before NewSession")
	}
	return sess.Prompt(ctx, prompt)
}

// SendRichPrompt 透传带图 prompt（实现 RichPromptSender）。
//
// 之所以要它：TaskRunner 拿到的 AgentAdapter 是 sessionBackedAdapter（不是底层
// AgentSession），若不在这一层转发，RichPromptSender 的类型断言就会失败，
// 于是"agent 明明支持收图、pieqi 却说它不支持"。
//
// ★ 为什么在这里**补一句降级理由**，而不是在 AgentManager 里：
//
//	AgentSession 层的 PromptRich 是**一定存在**的（print 的 sessionAdapter 也实现了它，
//	见 session.go），所以 manager 的 `sess.adapter.(RichPromptSender)` 断言**永远成功** ——
//	错误是从 PromptRich 内部返回的。把理由判断放在 manager 的"断言失败"分支里
//	就永远走不到（实测：那样写测试会红）。理由必须在**错误真正产生的地方**附加。
func (a *sessionBackedAdapter) SendRichPrompt(ctx context.Context, sessionID, prompt string, images []ImageInput) error {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return errors.New("session adapter: SendRichPrompt before NewSession")
	}
	err := sess.PromptRich(ctx, prompt, images)
	if err == nil || !errors.Is(err, ErrImageNotSupported) {
		return err
	}
	// 收不了图：看看底层能不能说清为什么（如"桥不可用、已回退 claude -p"）。
	// 能说清就把通用文案换成人话 —— 用户才知道这是**可重试的降级**而非功能缺陷。
	reason := a.ImagePromptUnavailableReason()
	if reason != "" {
		return fmt.Errorf("%w: 图片发送失败——%s。请稍后重试（桥恢复后自动可用），或去掉图片只发文本",
			ErrImageNotSupported, reason)
	}
	return err
}

// SupportsImagePrompt 实现 ImagePromptCapable：问底层会话能不能收图。
//
// 底层说不出个所以然（未实现该能力）时返回 false —— 保守侧，
// 让 UI 隐藏入口，而不是让用户传了图再收到一个运行时错误。
func (a *sessionBackedAdapter) SupportsImagePrompt() bool {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if capable, ok := sess.(interface{ SupportsImagePrompt() bool }); ok {
		return capable.SupportsImagePrompt()
	}
	return false
}

// ImagePromptUnavailableReason 实现 ImagePromptUnavailableReason：透传底层的降级说明。
//
// 与 SupportsImagePrompt 同一模式（都要显式转发，否则上层拿不到）：
// 底层是 claude 的 print 回退时，这里会给出"桥不可用、本次已回退"这类**可行动**的理由，
// 而不是让用户对着一个类型名发懵。
func (a *sessionBackedAdapter) ImagePromptUnavailableReason() string {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if r, ok := sess.(interface{ ImagePromptUnavailableReason() string }); ok {
		return r.ImagePromptUnavailableReason()
	}
	return ""
}

// SetTurnModel 把本轮模型选择下传给底层会话（仅支持该能力的会话，即 ACP 系）。
// 与 ResumeID 同一模式：向上透传一个可选能力，不支持就当没发生。
func (a *sessionBackedAdapter) SetTurnModel(model string) {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if setter, ok := sess.(interface{ SetTurnModel(string) }); ok {
		setter.SetTurnModel(model)
	}
}

func (a *sessionBackedAdapter) OnContentDelta(fn ContentDeltaFunc) {
	a.mu.Lock()
	a.onDelta = fn
	a.mu.Unlock()
}

func (a *sessionBackedAdapter) OnPermissionRequest(fn PermissionRequestFunc) {
	a.mu.Lock()
	a.onPerm = fn
	a.mu.Unlock()
}

func (a *sessionBackedAdapter) OnToolCallUpdate(fn ToolCallUpdateFunc) {
	a.mu.Lock()
	a.onTool = fn
	a.mu.Unlock()
}

// OnUsageUpdate 实现 UsageReporter：转发用量回调。
//
// 为什么这里**必须**再声明一次（而不是靠底层 AgentSession 自动生效）：
// TaskRunner 持有的 adapter 是 sessionBackedAdapter，WireUsage 对它做
// `adapter.(agent.UsageReporter)` 断言。本类型不实现 => 断言失败 => WireUsage
// 返回 nil => 用量永不落库，而**日志里却一切正常**（ACP 层的 usage update 照打）。
// 这是"链路中段少一环"式的静默失效，单测用直接实现该接口的 fake 抓不到。
func (a *sessionBackedAdapter) OnUsageUpdate(fn UsageUpdateFunc) {
	a.mu.Lock()
	a.onUsage = fn
	a.mu.Unlock()
}

// OnGoalUpdate 实现 GoalReporter：转发 goal 回调。
//
// 与 OnUsageUpdate 同样的"链路中段"风险：TaskRunner 持有的是本类型，
// WireGoal 对它做 `adapter.(agent.GoalReporter)` 断言；这里不实现，
// 断言失败、WireGoal 返回 nil，goal 状态静默消失且**日志里一切正常**。
func (a *sessionBackedAdapter) OnGoalUpdate(fn GoalUpdateFunc) {
	a.mu.Lock()
	a.onGoal = fn
	a.mu.Unlock()
}

// OnPlanUpdate 实现 PlanReporter：转发 plan 回调。
//
// 与 OnUsageUpdate / OnGoalUpdate 同一纪律：WirePlan 对 sessionBackedAdapter 做
// PlanReporter 断言；漏实现 ⇒ WirePlan 返回 nil ⇒ cursor/create_plan 只写扩展应答日志、
// Task.Plan 永不落库（2026-11-01 任务 384e5205 复现）。
func (a *sessionBackedAdapter) OnPlanUpdate(fn PlanUpdateFunc) {
	a.mu.Lock()
	a.onPlan = fn
	a.mu.Unlock()
}

func (a *sessionBackedAdapter) Approve(ctx context.Context, reqID, optionID string) error {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return errors.New("session adapter: Approve before NewSession")
	}
	return sess.RespondPermission(ctx, reqID, true, optionID)
}

func (a *sessionBackedAdapter) Deny(ctx context.Context, reqID string) error {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return errors.New("session adapter: Deny before NewSession")
	}
	return sess.RespondPermission(ctx, reqID, false, "")
}

// RespondPermission 直接透传审批（AgentSession 原生形态）。
func (a *sessionBackedAdapter) RespondPermission(ctx context.Context, reqID string, allow bool, optionID string) error {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return errors.New("session adapter: RespondPermission before NewSession")
	}
	return sess.RespondPermission(ctx, reqID, allow, optionID)
}

func (a *sessionBackedAdapter) Cancel(ctx context.Context, sessionID string) error {
	a.mu.Lock()
	sess := a.sess
	a.mu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.Cancel(ctx)
}

// InjectToolResult 不适用：session 路径工具结果由 agent 自驱（桥内子进程自行执行），
// 与评估文档 §2.1 的取舍一致（AgentSession 不暴露 InjectToolResult）。no-op 满足接口。
func (a *sessionBackedAdapter) InjectToolResult(ctx context.Context, sessionID, toolCallID, result string, isError bool) error {
	return nil
}

func (a *sessionBackedAdapter) Close(ctx context.Context) error {
	a.mu.Lock()
	sess := a.sess
	a.sess = nil
	a.mu.Unlock()
	a.markDone()
	if sess == nil {
		return nil
	}
	return sess.Close(ctx)
}

// Done 会话终止信号：桥崩（Error 事件）/ 关停时关闭。正常多轮保活不关。
func (a *sessionBackedAdapter) Done() <-chan struct{} { return a.done }

func (a *sessionBackedAdapter) markDone() { a.doneOnce.Do(func() { close(a.done) }) }

// onEvent 把中性事件翻译成 AgentAdapter 回调。
func (a *sessionBackedAdapter) onEvent(ev Event) {
	if a.bootstrap.Load() {
		// 预置期 Bootstrap 隔离（I8）：丢弃一切事件；若对端误发权限请求必须立即拒绝
		// （不能静默等待，更不能放行）。
		if ev.Kind == EventPermissionNeeded {
			a.mu.Lock()
			sess := a.sess
			a.mu.Unlock()
			if sess != nil {
				_ = sess.RespondPermission(context.Background(), ev.Permission.ReqID, false, "")
			}
		}
		return
	}
	switch ev.Kind {
	case EventTextDelta:
		a.emitDelta(ContentDelta{SessionID: a.sid, Text: ev.Text, IsThought: false})
	case EventThinkingDelta:
		a.emitDelta(ContentDelta{SessionID: a.sid, Text: ev.Text, IsThought: true})
	case EventUsage:
		// 用量透传（nil 保护：中性事件里的 Usage 是指针，见 Event.Usage 的说明）。
		if ev.Usage != nil {
			u := *ev.Usage
			if u.SessionID == "" {
				u.SessionID = a.sid
			}
			a.emitUsage(u)
		}
	case EventToolStart:
		a.emitTool(ToolCallUpdateInfo{
			SessionID: a.sid, ToolCallID: ev.ToolCallID, Title: ev.ToolTitle,
			Status: "in_progress", IsNew: true, RawInput: ev.RawInput,
			// Images 也要透传（见 Event.Images 的说明）：这是**第二**个中转层，
			// 与 session.go 的 OnToolCallUpdate 一样，漏一个字段就静默丢图。
			Images: ev.Images,
		})
	case EventToolEnd:
		a.emitTool(ToolCallUpdateInfo{
			SessionID: a.sid, ToolCallID: ev.ToolCallID, Title: ev.ToolTitle,
			Status: ev.ToolStatus, IsNew: false, RawOutput: ev.RawOutput,
			Images: ev.Images,
		})
	case EventPermissionNeeded:
		p := ev.Permission
		// ⚠️ 选项必须透传底层 agent 的真实 optionId，不能无条件换成 sessionPermOptions：
		// ACP 的 selected outcome 是**按 optionId 回选**的，agent 只认自己给出的那几个 id
		// （qoder 是 proceed_always / proceed_once / cancel）。塞一个它不认识的 id（历史上的
		// 合成 "allow"），agent 会当作"没有批准"处理 —— 表现就是用户点了"批准"，
		// 工具却回一句 "The user doesn't want to proceed with this tool use"，编辑不落盘。
		//
		// 只有底层确实不带选项（claude 桥只传 allow bool，无 optionId 概念）时才合成兜底，
		// 否则 pickAllowOption 找不到 allow 选项，Resolve("approve") 会直接报错。
		opts := p.Options
		if len(opts) == 0 {
			opts = sessionPermOptions
		}
		a.emitPerm(PermissionRequest{
			ReqID: p.ReqID, SessionID: a.sid, ToolCallID: p.ToolCallID,
			ToolTitle: p.ToolTitle,
			// ToolKind 同样必须透传：PermissionWire 的免审名单是**按 ToolKind 匹配**的，
			// 丢了它等于让所有请求都退化成人工审批（本该自动放行的 edit 也要弹卡）。
			ToolKind: p.ToolKind,
			RawInput: p.RawInput,
			Options:  opts,
		})
	case EventGoalChanged:
		// ev.Goal 为 nil = goal 被清除，**照样要转发**（那是"goal 结束"的唯一信号）。
		a.emitGoal(ev.Goal)
	case EventPlanChanged:
		// 空 PlanEntries = 清空快照，必须转发（与 clearEmittedPlan / WirePlan 同口径）。
		sid := ev.SessionID
		if sid == "" {
			sid = a.sid
		}
		a.emitPlan(PlanUpdate{SessionID: sid, Entries: ev.PlanEntries})
	case EventError:
		a.markDone()
	}
}

func (a *sessionBackedAdapter) emitDelta(d ContentDelta) {
	a.mu.Lock()
	fn := a.onDelta
	a.mu.Unlock()
	if fn != nil {
		fn(d)
	}
}

func (a *sessionBackedAdapter) emitPerm(p PermissionRequest) {
	a.mu.Lock()
	fn := a.onPerm
	a.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

func (a *sessionBackedAdapter) emitTool(t ToolCallUpdateInfo) {
	a.mu.Lock()
	fn := a.onTool
	a.mu.Unlock()
	if fn != nil {
		fn(t)
	}
}

func (a *sessionBackedAdapter) emitUsage(u UsageInfo) {
	a.mu.Lock()
	fn := a.onUsage
	a.mu.Unlock()
	if fn != nil {
		fn(u)
	}
}

func (a *sessionBackedAdapter) emitGoal(g *GoalSnapshot) {
	a.mu.Lock()
	fn := a.onGoal
	a.mu.Unlock()
	if fn != nil {
		fn(g)
	}
}

func (a *sessionBackedAdapter) emitPlan(u PlanUpdate) {
	a.mu.Lock()
	fn := a.onPlan
	a.mu.Unlock()
	if fn != nil {
		fn(u)
	}
}

// NewAgentSessionManager 以 agent.Open(name) 为 primary 的 AgentManager（#2 默认驱动）。
//
// primary 工厂产出 sessionBackedAdapter（NewSession 时 agent.Open）；fallback=nil——
// agent.Open 内部已做 bridge→print 回退，不需要 AgentManager 层再回退。
// AgentManager 的每项目并发信号量 / reaper 空闲回收 / 会话登记 / onSessionClosed 语义全复用。
func NewAgentSessionManager(name string, cfg ManagerConfig, logger *zap.Logger) *AgentManager {
	if logger == nil {
		logger = zap.NewNop()
	}
	m := &AgentManager{
		logger:   logger,
		cfg:      cfg,
		sessions: make(map[string]*managedSession),
	}
	tf := m.cfg.TransportFactory
	m.primary = func() (AgentAdapter, AgentKind, error) {
		a := newSessionBackedAdapter(name, nil)
		a.transportFactory = tf
		return a, AgentKindSession, nil
	}
	m.fallback = nil
	return m
}

// NewMultiAgentSessionManager 多 agent 版：任务可在 Open 时按 cfg.Agent 选 agent
// （新任务页的 agent 选择器落点），defaultAgent 为未指定时的落点。
//
// 语义与 NewAgentSessionManager 的差异仅限「primary 工厂从哪个 agent 取」：
// 每项目并发信号量 / reaper 空闲回收 / 会话登记 / onSessionClosed 全部共享同一份 ——
// 并发上限仍然是「每项目」而不是「每项目 × 每 agent」，这是刻意的（换 agent 不该偷偷放大并发）。
//
// available 为空时退化为单 agent 管理器（defaultAgent 即唯一 agent）。
// 只有一个 agent 时**也要注册工厂表**：否则显式指定了别的 agent 的任务会静默跑成默认 agent
// （见 AgentManager.primaryFor 的说明）。
func NewMultiAgentSessionManager(available []string, defaultAgent string, cfg ManagerConfig, logger *zap.Logger) *AgentManager {
	if logger == nil {
		logger = zap.NewNop()
	}
	if defaultAgent == "" && len(available) > 0 {
		defaultAgent = available[0]
	}
	m := NewAgentSessionManager(defaultAgent, cfg, logger)
	m.SetAvailableAgents(available, defaultAgent)
	return m
}
