// Package agent: manager.go 实现 AgentManager——承担 TaskRunner 的 agent 调度职责
// （多会话生命周期 / 每项目并发上限 / ACP 不可用时透明回退），让调用方（core 的 Wire*
// 连接器）只依赖 AgentAdapter 接口，底层 ACP / claude -p 切换对调用方无感。
//
// 设计要点与依赖方向：
//   - 不 import pieqi/internal/core：AgentManager 只做 adapter 生命周期与并发控制，
//     事件路由（EventBus/TaskStore/IM 通知）由 core 侧 Wire* 连接器在拿到的 adapter 上
//     注册回调完成。保持 core→agent 单向依赖——agent 若反向 import core 会形成循环依赖。
//   - 工厂可注入：primary/fallback 为 adapterFactory，测试用 fake 替换；生产路径由
//     NewAgentManager 按 cfg.UseACP 构建（true→ACP 主 + Print 回退；false→仅 Print）。
//   - 透明回退（Task 4.3）：primary 工厂失败、或其 NewSession 失败时，自动切到 fallback
//     工厂，并经 onFallback hook 异步通知调用方记录回退事件（不阻塞 Open）。
//   - 每项目并发上限：用 agent 包内本地定义的 semaphore（与 core 包的互不相干）按
//     projectID 限流；MaxConcurrent<=0 时不限制。
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"pieqi/internal/agent/transport"
	"pieqi/internal/config"

	"go.uber.org/zap"
)

// ErrSessionBusy 同一 task 的会话已被并发占用：Open 撞上已登记的会话，或 Run 撞上
// 进行中的 prompt turn。
//
// 这是**并发提交**的信号，不是任务本身失败 —— 调用方应排队/重试（TaskRunner 经
// submitTurn 串行化；兜底见 core 的 runAgentTurn 退避重试），绝不能据此把任务判死
// （历史 bug：并发 Resume 撞出该错误 → failTask → 正在正常跑的任务被打成 failed，
// 终态→终态又被 transition 拦住，任务永远停在 failed）。
var ErrSessionBusy = errors.New("agent: session busy")

// ErrSessionNotPooled 表示目标会话不存在、不是池化待命会话、或已被认领/关闭：
// ClaimPooledSession 只接受「池预置且尚未被认领」的会话，且每个会话只能认领一次（I3）。
var ErrSessionNotPooled = errors.New("agent: session is not a claimable pooled session")

// AgentKind 标识 adapter 底层类型（诊断/回退事件记录用）。
type AgentKind string

const (
	AgentKindACP   AgentKind = "acp"
	AgentKindPrint AgentKind = "print"
)

// ManagerConfig AgentManager 配置。
type ManagerConfig struct {
	UseACP        bool             // true=优先 ACP（失败回退 PrintAgent）；false=直接用 PrintAgent
	MaxConcurrent int              // 每项目并发上限；<=0 不限制
	ACPConfig     config.ACPConfig // ACP 工厂参数（UseACP=true 时用）
	PrintConfig   PrintConfig      // PrintAgent 工厂参数
	IdleTimeout   time.Duration    // ACP 会话空闲回收阈值：轮间保活、超过该时长无对话优雅关闭（避免孤儿进程）；<=0 禁用
	// TransportFactory 可选：ACP 传输工厂（沙箱注入 SandboxPipeTransport）。
	// nil 时使用 transport.LocalFactory（本地 stdio，非沙箱默认）。
	TransportFactory transport.Factory
}

// adapterFactory 创建一个 AgentAdapter + 它的 Kind。可注入（测试用）。
type adapterFactory func() (AgentAdapter, AgentKind, error)

// AgentManager 管理多个 task 的 agent 会话：按 projectID 限流、ACP/Print 工厂切换与
// 透明回退、Run/Cancel/Close 生命周期。本身不碰 EventBus/TaskStore（由 core 侧 Wire*
// 连接器在 Open 返回的 adapter 上注册回调完成事件路由）。
type AgentManager struct {
	logger     *zap.Logger
	cfg        ManagerConfig
	primary    adapterFactory                        // 默认按 cfg 构建：UseACP=true→ACP，false→Print
	fallback   adapterFactory                        // primary 失败时回退；UseACP=true 时为 Print 工厂，否则 nil
	onFallback func(taskID string, primaryErr error) // 回退事件回调（可选，调用方注入记录回退事件）

	// agentFactories 按 agent 名注册的会话工厂（多 agent：新任务页可选 agent）。
	//
	// 非空时 Open 按 cfg.Agent 选工厂（未指定取 defaultAgent，未知名取 defaultAgent 兜底）；
	// 为空时保持单 agent 语义（一律走 primary）。fallback 语义不变——它描述的是
	// 「primary 打不开时换哪种传输」，与「用哪个 agent」正交。
	agentFactories map[string]adapterFactory
	defaultAgent   string

	// onSessionClosed 会话关闭回调（可选，调用方注入清理会话级资源，如 TaskRunner 的 wires）。
	// 在 Close 的 closeOnce 内触发，恰好一次；reason 区分 reaper / cancel / delete / close。
	onSessionClosed func(taskID, reason string)

	// slotWaitObserver 观察一次「开始等项目并发槽 → 拿到槽」的窗口（可选）。
	// 只在槽满排队时触发（未等待不打点）；指标口径见
	// internal/core/sandbox_pool_metrics.go 的 project_slot_wait。
	slotWaitObserver func(taskID, projectID string, start, end time.Time)

	mu       sync.Mutex
	sessions map[string]*managedSession // taskID -> session
	projSems sync.Map                   // projectID -> *semaphore

	reaperMu   sync.Mutex
	reaperStop chan struct{} // StartReaper 的停止信号；nil=未启动
}

// managedSession 一个 task 的 agent 会话（不导出）。
//
// runMu 保护 running/runCancel，使 Run 与 Cancel/Close 之间串行化对"当前是否在跑一轮
// prompt"的读写。sem 在 Open 成功时 acquire，Close 时 release；全失败路径由 Open 释放。
type managedSession struct {
	taskID    string
	projectID string
	adapter   AgentAdapter
	kind      AgentKind
	sessionID string
	fellBack  bool
	sem       *semaphore

	// pooled 标记池预置会话（Prepared Lease，Phase 2）：不占并发槽、CloseIdle 跳过、
	// 只能经 ClaimPooledSession 认领一次（认领后置 false 并附上并发槽）。
	// closed 在 CloseWithReason 的 closeOnce 内经 m.mu 置位：与 ClaimPooledSession 的
	// 「取槽后挂回会话」互斥，避免把并发槽挂到已关闭会话上泄漏。
	pooled bool
	closed bool

	// lastActivity 最近一次 Run（prompt turn）开始/结束的时间；空闲回收器据此判断会话是否闲置。
	lastActivity time.Time

	runMu     sync.Mutex
	running   bool
	runCancel context.CancelFunc // Run 期间设置，Cancel/Close 经它中断 SendPrompt

	closeOnce sync.Once // 守护 Close 幂等
}

// NewAgentManager 创建 AgentManager。
// logger 为 nil 时用 zap.NewNop()。primary/fallback 工厂按 cfg 构建：
//   - UseACP=true：primary=NewACPAgent（KindACP），fallback=NewPrintAgent（KindPrint）
//   - UseACP=false：primary=NewPrintAgent（KindPrint），fallback=nil
func NewAgentManager(cfg ManagerConfig, logger *zap.Logger) *AgentManager {
	if logger == nil {
		logger = zap.NewNop()
	}
	m := &AgentManager{
		logger:   logger,
		cfg:      cfg,
		sessions: make(map[string]*managedSession),
	}
	if cfg.UseACP {
		m.primary = func() (AgentAdapter, AgentKind, error) {
			return NewACPAgent(cfg.ACPConfig, logger, cfg.TransportFactory), AgentKindACP, nil
		}
		m.fallback = func() (AgentAdapter, AgentKind, error) {
			return NewPrintAgent(cfg.PrintConfig, logger), AgentKindPrint, nil
		}
	} else {
		m.primary = func() (AgentAdapter, AgentKind, error) {
			return NewPrintAgent(cfg.PrintConfig, logger), AgentKindPrint, nil
		}
		m.fallback = nil
	}
	return m
}

// SetFallbackHook 注入回退事件回调（可选）。发生透明回退时异步调用，参数为触发回退的
// primary 失败错误，供调用方记录回退事件/告警。
func (m *AgentManager) SetFallbackHook(fn func(taskID string, primaryErr error)) {
	m.onFallback = fn
}

// 会话关闭触发方（onSessionClosed 的 reason；TaskRunner 据之决定是否 Cleanup worktree）。
const (
	SessionCloseReaper = "reaper" // 空闲回收
	SessionCloseCancel = "cancel" // 用户取消
	SessionCloseDelete = "delete" // 删任务
	SessionCloseOther  = "close"  // 其它 Close / CloseAll
	// SessionClosePooled 池租约回收/预置失败时关闭尚未认领的池化会话（无任务记录）。
	SessionClosePooled = "pooled"
)

// SetOnSessionClosed 注入会话关闭回调（可选）。会话被 Close（含 reaper 空闲回收、Cancel、
// 删任务、服务器关停 CloseAll）关闭时触发；reason 见 SessionClose* 常量。
// TaskRunner 借此 Unwire wires，并按 reason+任务态决定是否延迟 Cleanup worktree。
// 幂等：同一会话的 closeOnce 只触发一次。
func (m *AgentManager) SetOnSessionClosed(fn func(taskID, reason string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onSessionClosed = fn
}

// SetSlotWaitObserver 注入「项目并发槽等待」观测（可选；nil = 关闭）。
// 只在 sem 已满、本次 acquire 确实排队时触发，start/end 是排队前后时刻。
// core.TaskRunner 借此输出 project_slot_wait；本包不定义单位与缺失值口径。
func (m *AgentManager) SetSlotWaitObserver(fn func(taskID, projectID string, start, end time.Time)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.slotWaitObserver = fn
}

func (m *AgentManager) notifySlotWait(taskID, projectID string, start, end time.Time) {
	m.mu.Lock()
	fn := m.slotWaitObserver
	m.mu.Unlock()
	if fn != nil {
		fn(taskID, projectID, start, end)
	}
}

// Open 为 task 创建 agent 会话：取项目并发槽 → 调 primary 工厂创建 adapter 并 NewSession
// （失败时按 4.3 透明回退到 fallback）→ 登记会话。返回的 adapter 由调用方注册回调。
//
// cfg.Cwd 用于 worktree；cfg 整体透传给 NewSession（含 ResumeFrom 续问字段、Agent 选路字段）。
// 已存在同 taskID 的会话返回错误。回退时 fellBack=true。
func (m *AgentManager) Open(ctx context.Context, taskID, projectID string, cfg SessionConfig) (AgentAdapter, bool, error) {
	return m.open(ctx, taskID, projectID, cfg, false)
}

// OpenPooled 为预热租约（Prepared Lease）预置一个待命 agent 会话（点击前）：
// 与 Open 同一条创建路径，但有三处差异：
//   - 不占用项目并发槽（池待命不占槽；认领时由 ClaimPooledSession 取槽）；
//   - 会话标记 pooled=true：CloseIdle 跳过（池自有 TTL/回收管理），且只能被认领一次；
//   - 适配器必须在 NewSession 之前支持并开启 Bootstrap 隔离（I8）：预置期只做
//     initialize/authenticate/session/new 握手，拒绝 prompt / 权限请求 / fs 代读写；
//     适配器不支持时 fail-closed（不回退、不入池）。
func (m *AgentManager) OpenPooled(ctx context.Context, taskID, projectID string, cfg SessionConfig) (AgentAdapter, bool, error) {
	return m.open(ctx, taskID, projectID, cfg, true)
}

func (m *AgentManager) open(ctx context.Context, taskID, projectID string, cfg SessionConfig, pooled bool) (AgentAdapter, bool, error) {
	m.mu.Lock()
	if _, exists := m.sessions[taskID]; exists {
		m.mu.Unlock()
		return nil, false, fmt.Errorf("%w: session already open for task %s", ErrSessionBusy, taskID)
	}
	m.mu.Unlock()

	// 取项目并发槽（MaxConcurrent<=0 时 sem=nil，acquire/release 为 no-op）。
	// 池预置（pooled）不占槽：认领时由 ClaimPooledSession 取槽。
	var sem *semaphore
	if !pooled {
		sem = m.projectSem(projectID)
		m.logger.Debug("open: before sem acquire", zap.String("task", taskID), zap.String("project", projectID))
		if sem != nil {
			// 排队超过 20s 打一条 warn：槽被闲置会话占满时，这里会无限等，
			// 任务停在 pending 且日志里只有一句 before sem acquire ——
			// 现象是「点了没反应」，而原因根本不在调用方。
			done := make(chan struct{})
			go func() {
				select {
				case <-time.After(20 * time.Second):
					m.logger.Warn("agent concurrency slot busy; session queued",
						zap.String("task", taskID),
						zap.String("project", projectID),
						zap.Int("max_concurrent", m.cfg.MaxConcurrent))
				case <-done:
				}
			}()
			start := time.Now()
			contended := len(sem.ch) == cap(sem.ch) // 槽满：本次 acquire 会排队
			sem.acquire()
			close(done)
			if contended {
				m.notifySlotWait(taskID, projectID, start, time.Now())
			}
		}
		m.logger.Debug("open: sem acquired", zap.String("task", taskID), zap.String("project", projectID))
	}

	att, err := m.createAdapterWithFallback(ctx, cfg, pooled)
	if err != nil {
		// 全失败：释放并发槽，不登记会话。
		sem.release()
		return nil, false, err
	}

	// 回退事件回调（异步，不阻塞 Open）。
	if att.fellBack && m.onFallback != nil {
		go m.onFallback(taskID, att.primaryErr)
	}

	sess := &managedSession{
		taskID:    taskID,
		projectID: projectID,
		adapter:   att.adapter,
		kind:      att.kind,
		sessionID: att.sessionID,
		fellBack:  att.fellBack,
		sem:       sem,
		pooled:    pooled,
	}

	m.mu.Lock()
	// 竞态兜底：另一 goroutine 可能在释放 mu 期间登记了同 taskID。清理本侧资源。
	if _, exists := m.sessions[taskID]; exists {
		m.mu.Unlock()
		_ = att.adapter.Close(ctx)
		sem.release()
		return nil, false, fmt.Errorf("%w: session already open for task %s", ErrSessionBusy, taskID)
	}
	m.sessions[taskID] = sess
	m.mu.Unlock()

	return att.adapter, att.fellBack, nil
}

// ClaimPooledSession 把预置的池化会话移交为正式任务的会话（claim commit 的一部分）：
// 认领独占（并发认领者立即 ErrSessionNotPooled）→ 取项目并发槽 → 附上并发槽（此后
// CloseWithReason 正常释放）。仅 OpenPooled 登记且未被认领的会话可被认领一次（I3）。
func (m *AgentManager) ClaimPooledSession(ctx context.Context, taskID, projectID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	sess, ok := m.sessions[taskID]
	if !ok || sess == nil || !sess.pooled {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrSessionNotPooled, taskID)
	}
	// 认领独占：先摘掉 pooled 标记，并发/重复认领立即失败。
	sess.pooled = false
	if strings.TrimSpace(projectID) == "" {
		projectID = sess.projectID
	}
	m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	sem := m.projectSem(projectID)
	start := time.Now()
	contended := sem != nil && len(sem.ch) == cap(sem.ch) // 槽满：本次 acquire 会排队
	sem.acquire()                                         // 可能排队：槽满由调用方/超时控制；池化不承诺无条件 ≤1s
	if contended {
		m.notifySlotWait(taskID, projectID, start, time.Now())
	}

	m.mu.Lock()
	if sess.closed || m.sessions[taskID] != sess {
		m.mu.Unlock()
		sem.release()
		return fmt.Errorf("%w: %s closed during claim", ErrSessionNotPooled, taskID)
	}
	sess.sem = sem
	sess.projectID = projectID
	sess.lastActivity = time.Now() // 认领起算空闲计时
	m.mu.Unlock()
	return nil
}

// adapterAttempt createAdapterWithFallback 的结果。
type adapterAttempt struct {
	adapter    AgentAdapter
	kind       AgentKind
	sessionID  string
	fellBack   bool
	primaryErr error // 触发回退的 primary 失败错误；未回退时为 nil
}

// createAdapterWithFallback 调 primary 工厂创建 adapter 并 NewSession；若 primary 工厂失败
// 或其 NewSession 失败，且有 fallback 工厂，则回退到 fallback。
//
// cfg 整体透传给 primary/fallback 的 NewSession（含 ResumeFrom 续问字段，回退路径也支持 resume）。
// 返回 att（含 adapter/kind/sessionID/fellBack/primaryErr）与 err（全失败时非 nil）。
// 调用方负责在 err != nil 时释放并发槽（本方法不碰 sem，避免双重释放）；在 err == nil 时
// 登记 session。primary NewSession 失败时先 Close primary adapter 再回退，防资源泄漏。
func (m *AgentManager) createAdapterWithFallback(ctx context.Context, cfg SessionConfig, pooled bool) (adapterAttempt, error) {
	m.logger.Debug("fallback: before primaryFor", zap.String("agent", cfg.Agent), zap.String("task", cfg.TaskID))
	primaryFactory, err := m.primaryFor(cfg.Agent)
	if err != nil {
		// 显式指定了某个 agent 却未注册（未启用/已关闭）：**绝不回退到默认 agent**。
		// 那会让 dsh 任务被 claude 接管（甚至拿 dsh 的会话 id 去 claude --resume），
		// 从事件流上完全看不出跑错了 agent。错误必须直接 surface。
		return adapterAttempt{primaryErr: err}, err
	}
	primaryAdapter, primaryKind, perr := primaryFactory()
	m.logger.Debug("fallback: after primaryFor", zap.String("agent", cfg.Agent), zap.Bool("factory_ok", perr == nil))
	if perr == nil && pooled {
		// 池预置：必须在 NewSession 之前开启 Bootstrap 隔离（I8），否则握手/待命期
		// 任何权限请求会走「无回调自动放行」且无隔离可依赖。不支持则 fail-closed。
		if setter, ok := primaryAdapter.(BootstrapModeSetter); !ok || !setter.SetBootstrapMode(true) {
			_ = primaryAdapter.Close(ctx)
			return adapterAttempt{primaryErr: ErrBootstrapMode}, ErrBootstrapMode
		}
	}
	if perr == nil {
		m.logger.Debug("fallback: before NewSession", zap.String("task", cfg.TaskID), zap.String("cwd", cfg.Cwd), zap.String("model", cfg.Model))
		sid, nerr := primaryAdapter.NewSession(ctx, cfg)
		m.logger.Debug("fallback: after NewSession", zap.String("task", cfg.TaskID), zap.String("sid", sid), zap.Bool("ok", nerr == nil))
		if nerr == nil {
			return adapterAttempt{adapter: primaryAdapter, kind: primaryKind, sessionID: sid}, nil
		}
		// primary NewSession 失败：关闭 primary adapter，转入下面的回退逻辑（统一用 perr 记 primary 失败原因）。
		_ = primaryAdapter.Close(ctx)
		perr = fmt.Errorf("agent: primary new session: %w", nerr)
	}

	// 到这里 perr != nil（primary 工厂失败 或 其 NewSession 失败）。
	// 沙箱任务 fail-closed：绝不回退到 PrintAgent 等非沙箱传输，直接 surface 错误。
	// 池预置同理：回退传输（print 等）不支持 Bootstrap 隔离，不得入池。
	if cfg.Sandbox || pooled {
		return adapterAttempt{primaryErr: perr}, perr
	}
	if m.fallback == nil {
		return adapterAttempt{primaryErr: perr}, perr
	}

	fbAdapter, fbKind, ferr := m.fallback()
	if ferr != nil {
		return adapterAttempt{primaryErr: perr}, fmt.Errorf("agent: primary failed (%v); fallback factory: %w", perr, ferr)
	}
	fbSid, ferr2 := fbAdapter.NewSession(ctx, cfg)
	if ferr2 != nil {
		_ = fbAdapter.Close(ctx)
		return adapterAttempt{primaryErr: perr}, fmt.Errorf("agent: primary failed (%v); fallback new session: %w", perr, ferr2)
	}
	return adapterAttempt{adapter: fbAdapter, kind: fbKind, sessionID: fbSid, fellBack: true, primaryErr: perr}, nil
}

// primaryFor 解析本轮该用哪个 agent 的 primary 工厂（多 agent 选择）。
//
// 未注册任何 agent 工厂（单 agent 语义）时直接返回 m.primary，行为与改造前完全一致。
// 注册了（多 agent）时按 cfg 里的 agent 名取；空名取 defaultAgent。
//
// 显式指定但未注册的 agent **返回错误**，不落回 defaultAgent：调用方（TaskRunner）
// 会把它 surface 成"续问失败/agent 未启用"。静默换 agent 是比失败严重得多的错误 ——
// 用户明确选了 dsh 却跑 claude，从事件流上 indistinguishable，还会拿错会话 id 去 resume。
func (m *AgentManager) primaryFor(agent string) (adapterFactory, error) {
	m.mu.Lock()
	factories, def, primary := m.agentFactories, m.defaultAgent, m.primary
	m.mu.Unlock()

	if len(factories) == 0 {
		return primary, nil
	}
	if agent == "" {
		agent = def
	}
	if f, ok := factories[agent]; ok {
		return f, nil
	}
	if agent == def {
		// 默认 agent 自身缺失（配置异常）：仍走 primary，保持单 agent 语义。
		return primary, nil
	}
	names := make([]string, 0, len(factories))
	for n := range factories {
		names = append(names, n)
	}
	return nil, fmt.Errorf("agent %q 未启用或未注册（当前可用: %v）；请在设置中启用后再试", agent, names)
}

// SetAvailableAgents 按运行期设置更新可被任务选择的 agent 目录（热应用）。
//
// 与 NewMultiAgentSessionManager 用同一套工厂；settings 变更后调用它，
// 否则 /api/agents 已经显示新 agent，而分发仍按启动时的旧名单走。
func (m *AgentManager) SetAvailableAgents(available []string, defaultAgent string) {
	if len(available) == 0 {
		return
	}
	factories := make(map[string]adapterFactory, len(available))
	tf := m.cfg.TransportFactory
	for _, name := range available {
		n := name // 闭包捕获副本
		factories[n] = func() (AgentAdapter, AgentKind, error) {
			a := newSessionBackedAdapter(n, nil)
			a.transportFactory = tf
			return a, AgentKindSession, nil
		}
	}
	m.SetAgentFactories(factories, defaultAgent)
}

// SetAgentFactories 注册可被任务选择的 agent → session 工厂（多 agent 编排）。
// defaultAgent 为 cfg.Agent 为空时的落点。factories 为空时为 no-op
// （保持构造时的单 agent 语义）。
func (m *AgentManager) SetAgentFactories(factories map[string]adapterFactory, defaultAgent string) {
	if len(factories) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.agentFactories = factories
	if defaultAgent != "" {
		m.defaultAgent = defaultAgent
	}
}

// DefaultAgent 返回未指定 agent 时的落点名（单 agent 语义下为空串）。
func (m *AgentManager) DefaultAgent() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.defaultAgent
}

// Run 对已 Open 的 task 发送一轮 prompt。同一 task 同时只允许一个 Run（并发第二个返回
// ErrSessionBusy，调用方应排队而非判死，见 ErrSessionBusy 注释）。
// 内部为该轮派生 cancelable ctx，Cancel/Close 经它中断 SendPrompt。
//
// model 是本轮要用的模型（空 = 不改，沿用会话当前路由）。只有实现 TurnModelSetter 的
// adapter（ACP 系）会消费它；其余 adapter 静默忽略。必须在 SendPrompt **之前**落定 ——
// ACP 侧该轮的路由是在 prompt 入口被定住的，晚设无效。
func (m *AgentManager) Run(ctx context.Context, taskID, prompt, turnModel string) error {
	return m.RunRich(ctx, taskID, prompt, turnModel, nil)
}

// RunRich 与 Run 相同，但可附带本轮要一起发出的图片。
//
// 独立于 Run 而不是改它的签名：Run 的调用点遍布生产与测试替身，加参会逼所有
// 实现方跟着改，而图片是**可选**增强（只有 ACP 系能收）。images 为空时语义与
// Run 完全一致。
//
// 图片与模型选择一样，必须在 SendPrompt **之前**备好：两者都只在 prompt 这一个
// 入口被消费（见 promptOnce）。
func (m *AgentManager) RunRich(ctx context.Context, taskID, prompt, turnModel string, images []ImageInput) error {
	m.mu.Lock()
	sess, ok := m.sessions[taskID]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("agent: no session for task %s", taskID)
	}

	sess.runMu.Lock()
	if sess.running {
		sess.runMu.Unlock()
		return fmt.Errorf("%w: prompt already running for task %s", ErrSessionBusy, taskID)
	}
	sess.lastActivity = time.Now() // 轮开始：重置空闲计时
	runCtx, cancel := context.WithCancel(ctx)
	sess.runCancel = cancel
	sess.running = true
	sess.runMu.Unlock()

	if setter, ok := sess.adapter.(TurnModelSetter); ok {
		setter.SetTurnModel(turnModel)
	}
	var err error
	if len(images) > 0 {
		sender, ok := sess.adapter.(RichPromptSender)
		if !ok {
			// 理论上少见：AgentSession 层（sessionAdapter/*session）都实现了 PromptRich，
			// 故 sessionBackedAdapter 恒满足 RichPromptSender。这里是给"未来某个只实现
			// AgentAdapter 的传输"兜底的 —— 它若收不了图，也没办法解释理由。
			//
			// 注意：**降级理由（桥不可用→回退 print）不在这里**。那种情况下断言是成功的，
			// 错误由 PromptRich 返回，理由在 sessionBackedAdapter.SendRichPrompt 里附带
			// （见那里的说明）。曾把理由判断写在本分支，实测永远不触发。
			err = fmt.Errorf("%w: 当前 agent 传输不支持图片（%T）", ErrImageNotSupported, sess.adapter)
		} else {
			err = sender.SendRichPrompt(runCtx, sess.sessionID, prompt, images)
		}
	} else {
		err = sess.adapter.SendPrompt(runCtx, sess.sessionID, prompt)
	}

	sess.runMu.Lock()
	sess.runCancel = nil
	sess.running = false
	sess.lastActivity = time.Now() // 轮结束：空闲计时重新起算
	sess.runMu.Unlock()
	cancel() // 释放 runCtx 资源（已 cancel 时为 no-op）
	return err
}

// SupportsImagePrompt 报告某个 task 的会话当前能否接收图片。
//
// 无会话/无该能力时返回 false —— 调用方（API）据此决定要不要把入口暴露给前端。
// 注意它反映的是**会话建立后**的握手结果：会话还没开时不知道对端会不会声明，
// 只能说"暂时不能"（保守侧）。
func (m *AgentManager) SupportsImagePrompt(taskID string) bool {
	m.mu.Lock()
	sess, ok := m.sessions[taskID]
	m.mu.Unlock()
	if !ok {
		return false
	}
	capable, ok := sess.adapter.(ImagePromptCapable)
	return ok && capable.SupportsImagePrompt()
}

// Cancel 取消 task 正在进行的 prompt turn：先经 runCancel 中断 SendPrompt 的 ctx，
// 再调 adapter.Cancel 协作取消（ACP 发 session/cancel；PrintAgent 杀进程）。
// 无 session 或无 running turn 时 no-op 返回 nil（便于调用方无脑调）。
func (m *AgentManager) Cancel(ctx context.Context, taskID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[taskID]
	m.mu.Unlock()
	if !ok {
		return nil
	}

	sess.runMu.Lock()
	runCancel := sess.runCancel
	sess.runMu.Unlock()
	if runCancel != nil {
		runCancel()
	}
	return sess.adapter.Cancel(ctx, sess.sessionID)
}

// Close 关闭 task 的会话（reason=close）。幂等。详见 CloseWithReason。
func (m *AgentManager) Close(taskID string) error {
	return m.CloseWithReason(taskID, SessionCloseOther)
}

// CloseWithReason 关闭 task 的会话：从登记表移除、中断 running turn、关 adapter、释放并发槽。
// 幂等。无 session 时 no-op。关闭后触发 onSessionClosed(taskID, reason)。
func (m *AgentManager) CloseWithReason(taskID, reason string) error {
	if reason == "" {
		reason = SessionCloseOther
	}
	m.mu.Lock()
	sess, ok := m.sessions[taskID]
	m.mu.Unlock()
	if !ok {
		return nil
	}

	sess.closeOnce.Do(func() {
		sess.runMu.Lock()
		runCancel := sess.runCancel
		sess.runMu.Unlock()
		if runCancel != nil {
			runCancel()
		}
		if err := sess.adapter.Close(context.Background()); err != nil {
			m.logger.Warn("agent session close failed",
				zap.String("task", taskID), zap.String("reason", reason), zap.Error(err))
		}
		// 先结束 adapter.Close 再从登记表摘除并通知外部：并发 CloseWithReason 在 closeOnce
		// 上等待直到进程退出确认完成；回调内再 Close 同 task 已是 no-op（避免重入死锁），
		// 销毁路径也不会因「已摘表但 Close 仍在途」跳过退出确认（2.4 F3）。
		// closed 与 ClaimPooledSession 的「取槽后挂回会话」在 m.mu 下互斥：已关会话不会被
		// 挂上新取的并发槽而泄漏。
		m.mu.Lock()
		sess.closed = true
		sem := sess.sem
		if m.sessions[taskID] == sess {
			delete(m.sessions, taskID)
		}
		fn := m.onSessionClosed
		m.mu.Unlock()
		sem.release()
		if fn != nil {
			fn(taskID, reason)
		}
	})
	return nil
}

// CloseAll 关闭所有会话。幂等。
func (m *AgentManager) CloseAll() error {
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Close(id)
	}
	return nil
}

// session 返回 taskID 对应的会话（无则 nil）。只读引用，调用方需自行同步（runMu/mu）。
func (m *AgentManager) session(taskID string) *managedSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[taskID]
}

// StartReaper 启动后台空闲回收 goroutine：每 interval 扫一次，关闭空闲超过 cfg.IdleTimeout
// 的会话（ACP 保活会话的寿命上限，避免孤儿进程累积）。running 中的会话跳过。
// cfg.IdleTimeout<=0 或 interval<=0 时 no-op。幂等：重复调用复用同一 goroutine。
// 返回后调用方应配合 StopReaper（如服务器关停）停止回收。
func (m *AgentManager) StartReaper(interval time.Duration) {
	if m.cfg.IdleTimeout <= 0 || interval <= 0 {
		return
	}
	m.reaperMu.Lock()
	if m.reaperStop != nil {
		m.reaperMu.Unlock()
		return // 已在跑
	}
	stop := make(chan struct{})
	m.reaperStop = stop
	m.reaperMu.Unlock()

	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-t.C:
				m.CloseIdle(now)
			}
		}
	}()
}

// StopReaper 停止空闲回收 goroutine（幂等）。
func (m *AgentManager) StopReaper() {
	m.reaperMu.Lock()
	stop := m.reaperStop
	m.reaperStop = nil
	m.reaperMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

// CloseIdle 关闭所有空闲超过 cfg.IdleTimeout 的会话（now 为当前时间；running 中的跳过）。
// 空闲判定：running==false 且 now-lastActivity >= IdleTimeout。
func (m *AgentManager) CloseIdle(now time.Time) {
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()

	for _, id := range ids {
		sess := m.session(id)
		if sess == nil {
			continue // 已被并发 Close
		}
		// 池化待命会话（pooled）由预热池 TTL/回收管理，不走空闲回收：其进程必须活到
		// 认领或池回收（ready 态不持同仓锁也不占并发槽）。
		m.mu.Lock()
		pooled := sess.pooled
		m.mu.Unlock()
		if pooled {
			continue
		}
		sess.runMu.Lock()
		idle := !sess.running && now.Sub(sess.lastActivity) >= m.cfg.IdleTimeout
		sess.runMu.Unlock()
		if idle {
			_ = m.CloseWithReason(id, SessionCloseReaper)
		}
	}
}

// Adapter 返回 task 的 adapter（无则 nil）。
func (m *AgentManager) Adapter(taskID string) AgentAdapter {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[taskID]; ok {
		return s.adapter
	}
	return nil
}

// SessionID 返回 task 的 sessionID（无则 ""）。
func (m *AgentManager) SessionID(taskID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[taskID]; ok {
		return s.sessionID
	}
	return ""
}

// Kind 返回 task 的 adapter Kind（无则 ""）。
func (m *AgentManager) Kind(taskID string) AgentKind {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[taskID]; ok {
		return s.kind
	}
	return ""
}

// FellBack 返回 task 是否走了回退路径（无则 false）。
func (m *AgentManager) FellBack(taskID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[taskID]; ok {
		return s.fellBack
	}
	return false
}

// projectSem 取（或创建）projectID 对应的并发信号量。MaxConcurrent<=0 返回 nil（不限）。
func (m *AgentManager) projectSem(projectID string) *semaphore {
	if m.cfg.MaxConcurrent <= 0 {
		return nil
	}
	v, _ := m.projSems.LoadOrStore(projectID, newSemaphore(m.cfg.MaxConcurrent))
	return v.(*semaphore)
}

// semaphore agent 包内本地定义的计数信号量（不导出；core 包有自己的实现，互不相干）。
// nil 接收者时 acquire/release 为 no-op，便于 MaxConcurrent<=0（不限）路径无分支调用。
type semaphore struct{ ch chan struct{} }

func newSemaphore(n int) *semaphore { return &semaphore{ch: make(chan struct{}, n)} }

func (s *semaphore) acquire() {
	if s == nil {
		return
	}
	s.ch <- struct{}{}
}

func (s *semaphore) release() {
	if s == nil {
		return
	}
	select {
	case <-s.ch:
	default:
	}
}

// ManagerConfigFromPieqi 由 config.PieqiConfig 构建 ManagerConfig。
//
// 把 PieqiConfig.ACP 映射到 ManagerConfig.UseACP/ACPConfig；PrintConfig.PermissionMode 取自
// PieqiConfig.PermissionMode（PrintAgent 回退路径用）；MaxConcurrent 取自 PieqiConfig.MaxConcurrentPerProject。
//
// 消费方（main/wire 层）用法：
//
//	mgr := agent.NewAgentManager(agent.ManagerConfigFromPieqi(cfg.Pieqi), logger)
//	runner.SetAgentManager(mgr, cfg.Pieqi.ACP.UseACP, cfg.Pieqi.HookTimeout)
//
// 注：AgentType/SpawnCommand/InitTimeout 都在 cfg.ACP 里，原样透传给 ACPAgent。
// PrintConfig.Binary 留空（NewPrintAgent 兜底为 "claude"）；Model 留空（claude 自决，由 ~/.claude 维护）；
// SysPrompt 留空（Phase 1 sysPrompt 经 TaskRunner 注入 worktree settings，不经 PrintConfig）。
func ManagerConfigFromPieqi(pieqi config.PieqiConfig) ManagerConfig {
	return ManagerConfig{
		UseACP:        pieqi.ACP.UseACP,
		MaxConcurrent: pieqi.MaxConcurrentPerProject,
		ACPConfig:     pieqi.ACP,
		IdleTimeout:   pieqi.ACP.IdleTimeout, // ACP 会话空闲回收阈值（轮间保活上限；<=0 禁用）
		PrintConfig: PrintConfig{
			PermissionMode: pieqi.PermissionMode,
		},
	}
}
