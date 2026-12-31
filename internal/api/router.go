package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/workflow"

	"github.com/gin-gonic/gin"
)

// Server 监控/干预 HTTP API。挂在主进程 gin router 上。
type Server struct {
	cfg          *config.Config
	store        *core.TaskStore
	requirements *core.RequirementStore // ADR-0021 P0；nil-safe（未接线时空列表 / 503）
	workflows    *workflow.Registry     // 流程包；nil-safe
	runner       *core.TaskRunner
	hooks        *core.HookService
	bus          *core.EventBus
	skills       *core.SkillScanner
	commands     *core.CommandScanner
	auth         *auth.Service       // wired by SetAuth; nil-safe for legacy tests
	tunnel       *auth.TunnelManager // wired by SetAuth; nil-safe for legacy tests

	// FileChange 派生短缓存（/file + /artifacts 共用；见 file_changes_cache.go）。
	fcMu    sync.Mutex
	fcCache map[string]fileChangesEntry

	// Feedback（p0-design.md §5）：Checkpoint/Rewind 与 Preview；
	// wired by SetFeedback; nil-safe（未接线时端点返回降级响应）。
	feedback *core.FeedbackStore
	preview  *core.PreviewManager

	// P1 Checks 重跑 runner（p1-design.md §5）；nil-safe（未接线时仅事件流派生）。
	checks *core.CheckRunner

	// Feedback P2（p2-design.md）：推送注册表；
	// wired by SetPushRegistry; nil-safe（未接线时端点降级响应）。
	//
	// 视觉采集（console/network）已于 2026-10-15 整体移除，见 ADR-0012/0013。
	push *core.PushRegistry

	// Lark Device Flow (扫码一键创建飞书应用)。wired by SetLarkReg;
	// nil-safe for tests that don't exercise larkreg routes.
	larkRegRunner     larkRegRunner
	larkRegState      *larkRegState
	larkRegCredPath   string
	larkConfigApplier larkConfigApplier // wired by SetLarkConfigApplier; nil-safe
	// 机器人绑定记录（复数，D1 定案）。wired by SetBotStore; nil-safe
	// （未接线时 /api/bots 返回空列表 / 503）。
	bots *core.BotStore
	// 员工记忆存储（P1-A）。wired by SetBotMemoryStore；nil 时从 bots.Dir() 派生。
	memory *core.BotMemoryStore
	// 渠道运行态提供者（员工 P1-C / AC-21.1）；nil = 未接入运行态（按 unknown 展示）。
	channelHealth core.ChannelHealthProvider
	// MCP 注册表（员工 P1-B）。wired by SetMCPServerRegistry；nil = 端点未挂载。
	mcpServers *core.MCPRegistry
	// mcpTester 测试连接实现（默认 core.TestMCPConnection；单测可注入替身）。
	mcpTester mcpTestFunc
	// 健康诊断复用现有 doctor 的实时报告（main.go 接线；nil = 未接入运行态）。
	sandboxDoctor SandboxDoctorRunner
	// 模型单项测试实现（默认 agent.ListAgentModels；单测可注入替身）。
	modelTester modelTestFunc
	// 异常任务运行时状态与阈值（P1-D / TK-15）。runtimeProvider nil = 用 runner。
	runtimeMu       sync.Mutex
	runtimeProvider core.AgentRuntimeProvider
	runtimeCfg      core.AgentRuntimeConfig
	runtimeTracker  *core.AgentRuntimeTracker

	// 员工对话入口（Web 对话与 IM 共用 bot_flow）。wired by SetBotFlow；
	// nil 时 handler 按 s.bots/s.store/s.runner 组装（测试 / 旧装配兼容）。
	botFlow   *core.BotFlow
	botFlowMu sync.Mutex

	// botChanged 在机器人记录增删后回调，让渠道控制器重建运行中的实例
	// （否则删掉一台机器人，它的适配器还活着、还在收发消息）。
	// wired by SetBotChangeHook; nil-safe。
	botChanged func()

	// 全局偏好（审批自动放行 / 免打扰 / 事件保留上限）。
	// wired by SetSettingsStore; nil-safe（未接线时 GET 回出厂默认、PATCH 503）。
	settings *core.SettingsStore

	// 诊断日志目录 + 进程启动时刻（导出诊断包时随附元信息）。
	// wired by SetLogDir; 空 = 未接线（导出端点返回 503）。
	logDir    string
	startedAt time.Time

	// 自重启（换二进制 + 重新拉起自己）。wired by SetSelfRestart; nil-safe
	// （未接线时 /api/admin/restart 返回 501）。
	//
	// 存在的理由：pieqi 的用法就是远程自迭代，agent 改完代码要能自己重启验证；
	// 而工作区里的 agent 会话持受限令牌，做不了这件事 —— 只有 pieqi 自己能做。
	hasStaged   hasStagedFunc
	selfRestart restartFunc
	stagingHint stagingHintFunc
	// restartOnly 是"只重启、不换二进制"的编排（wired by SetRestartOnly）。
	// 与 selfRestart 分开接线：它承诺不碰盘上的 exe（见 admin.go 的说明）。
	restartOnly restartOnlyFunc

	// 可被任务选择的 agent 目录（新任务页选择器）。wired by SetAgents。
	// 未接线（nil）时降级为「只有 claude 可选」——这正是本字段上线前的实际行为，
	// 老测试与最小构造路径不必为此改动。
	agents       []agent.AgentInfo
	defaultAgent string
	// agentSource 按**当前**运行期设置现算目录（wired by SetAgentCatalogSource）。
	//
	// 与上面的静态快照并存的原因：agent 启用与否现在存在 settings.json 里、可热改。
	// 只留启动快照会让"在设置页打开 codebuddy"必须重启才生效，而失败方式很隐蔽
	// （设置页显示已开启，选择器里却没有）。
	agentSource func() []agent.AgentInfo
}

// NewServer 创建 API 服务。
func NewServer(cfg *config.Config, store *core.TaskStore, runner *core.TaskRunner, hooks *core.HookService, bus *core.EventBus, skills *core.SkillScanner, commands *core.CommandScanner) *Server {
	return &Server{
		cfg:       cfg,
		store:     store,
		runner:    runner,
		hooks:     hooks,
		bus:       bus,
		skills:    skills,
		commands:  commands,
		startedAt: time.Now(),
	}
}

// SetAuth wires the auth service and tunnel manager. Called by main.go
// after NewServer. nil-safe: legacy tests that don't call SetAuth leave
// these nil, and the handlers/middlewares nil-check before use.
func (s *Server) SetAuth(svc *auth.Service, tunnel *auth.TunnelManager) {
	s.auth = svc
	s.tunnel = tunnel
}

// SetRequirementStore wires Collaboration Plane requirement CRUD (ADR-0021 P0).
// nil-safe：未接线时 GET 返回空列表，写接口 503。
func (s *Server) SetRequirementStore(rs *core.RequirementStore) {
	s.requirements = rs
}

// SetFeedback wires the feedback store and preview manager (Feedback P0).
// Called by main.go after NewServer; nil-safe for tests that don't exercise
// feedback/preview routes.
func (s *Server) SetFeedback(fs *core.FeedbackStore, pm *core.PreviewManager) {
	s.feedback = fs
	s.preview = pm
}

// SetCheckRunner wires the check rerun runner (Feedback P1). nil-safe.
func (s *Server) SetCheckRunner(cr *core.CheckRunner) {
	s.checks = cr
}

// SetPushRegistry wires the evidence push registry (Feedback P2). nil-safe.
func (s *Server) SetPushRegistry(pr *core.PushRegistry) {
	s.push = pr
}

// SetBotStore 注入机器人绑定存储（main.go 调用）。nil-safe：未接线时
// GET /api/bots 返回空列表，写接口返回 503。
func (s *Server) SetBotStore(bs *core.BotStore) {
	s.bots = bs
}

// SetChannelHealthProvider 注入渠道运行态提供者（员工 P1-C；main.go 调用）。nil-safe。
func (s *Server) SetChannelHealthProvider(p core.ChannelHealthProvider) {
	s.channelHealth = p
}

// SetMCPServerRegistry 注入 MCP 注册表（员工 P1-B；main.go 调用）。nil-safe。
func (s *Server) SetMCPServerRegistry(reg *core.MCPRegistry) {
	s.mcpServers = reg
}

// SetMCPTester 注入 MCP 测试连接实现（单测 / 诊断用；nil 用 core.TestMCPConnection）。
func (s *Server) SetMCPTester(fn func(context.Context, model.MCPServer) core.MCPTestResult) {
	if fn == nil {
		s.mcpTester = nil
		return
	}
	s.mcpTester = fn
}

// SetBotChangeHook 注入「机器人记录已变」回调（main.go 传渠道控制器的 Rebuild）。
// nil-safe：未接线时记录照常落盘，只是运行中的实例不会即时跟随。
func (s *Server) SetBotChangeHook(f func()) {
	s.botChanged = f
}

// SetSettingsStore 注入全局偏好存储（main.go 调用）。nil-safe：
// 未接线时 GET /api/settings 返回出厂默认，PATCH 返回 503。
func (s *Server) SetSettingsStore(ss *core.SettingsStore) {
	s.settings = ss
}

// SetLogDir 注入日志目录（main.go 调用），供诊断导出端点打包日志。
// nil-safe：未接线时 /api/diagnostics/export 返回 503。
func (s *Server) SetLogDir(dir string) {
	s.logDir = dir
}

// apiAuthMiddleware 返回业务 API 的鉴权中间件，与 /api 主组保持同一套语义：
// wired 了 auth 走 ExternalAuthMiddleware（外网身份+token；内网放行），
// 否则回退 legacy Bearer token（旧测试 / 本地 dev）。
func (s *Server) apiAuthMiddleware(token string) gin.HandlerFunc {
	if s.auth != nil {
		return s.auth.ExternalAuthMiddleware()
	}
	return authMiddleware(token)
}

// Register 在 gin router 上挂 /api/* 与 /internal/* 路由。
func (s *Server) Register(r gin.IRouter) {
	token := ""
	corsAll := true
	var corsOrigins []string
	if s.cfg != nil {
		token = s.cfg.API.Token
		corsOrigins = s.cfg.API.CORSOrigins
		if len(corsOrigins) > 0 {
			corsAll = false
		}
	}

	// 全局 gzip：`GET /api/tasks` 实测 5.42 MB 且原先完全不压缩（见 gzip.go 顶部）。
	// 挂在这里而不是各子组：/api 与 /preview 是分别 Group 出来的，挂一处才不会有
	// "某条路径忘了加"；不该压的路径（/api/ws、preview、file）在 shouldGzip 里集中排除。
	r.Use(GzipMiddleware())

	// 业务 API：wired 了 auth 走 ExternalAuthMiddleware（外网身份+token；内网放行），
	// 否则回退 legacy Bearer token（旧测试与本地 dev 兼容）。
	api := r.Group("/api")
	api.Use(corsMiddleware(corsAll, corsOrigins))
	if s.auth != nil {
		api.Use(s.auth.ExternalAuthMiddleware())
	} else {
		api.Use(authMiddleware(token))
	}
	{
		api.GET("/agents", s.listAgents) // 新任务页 agent 选择器的可选列表
		// M2-1：沙箱路径发现快照（只读，不重新 discover/不写盘）
		api.GET("/sandbox/paths", s.getSandboxPaths)
		// 沙箱真机 e2e 钉版浏览器状态（设置页展示；存在性+钉版哈希，只读）
		api.GET("/e2e-browser/status", s.getE2EBrowserStatus)
		// 某 agent 的可选模型清单（新任务页 / 会话页的模型选择器）。代价是起一次 agent
		// 进程，故按需拉取 + agent 包内缓存，不并进 /agents 让所有 agent 一起付。
		api.GET("/agents/:name/models", s.listAgentModels)
		// 流程包（设置页只读 + 新建需求选用）
		api.GET("/workflows", s.listWorkflows)
		api.GET("/workflows/:id", s.getWorkflow)
		api.POST("/workflows/reload", s.reloadWorkflows)
		api.POST("/workflows/default", s.setDefaultWorkflow)
		// Collaboration Plane（ADR-0021 P0）：需求 CRUD；短路径仍走 /tasks。
		api.GET("/requirements", s.listRequirements)
		api.POST("/requirements", s.createRequirement)
		api.GET("/requirements/capacity", s.getReviewCapacity)
		api.GET("/requirements/:id", s.getRequirement)
		// 仓库体检（P0-4）：建需求时自动跑，这里给「重跑」
		api.GET("/requirements/:id/preflight", s.getRequirementPreflight)
		api.PATCH("/requirements/:id", s.patchRequirement)
		api.DELETE("/requirements/:id", s.deleteRequirement)
		// P1：SplitProposal 暂存 + confirm → planned Task
		api.PUT("/requirements/:id/proposal", s.putRequirementProposal)
		api.GET("/requirements/:id/proposal", s.getRequirementProposal)
		api.DELETE("/requirements/:id/proposal", s.deleteRequirementProposal)
		api.GET("/requirements/:id/suggest-outcome", s.getRequirementSuggestOutcome)
		api.DELETE("/requirements/:id/suggest-outcome", s.deleteRequirementSuggestOutcome)
		api.POST("/requirements/:id/confirm", s.confirmRequirement)
		api.POST("/requirements/:id/suggest", s.suggestRequirementSplit)
		api.POST("/requirements/:id/acceptance/draft", s.draftRequirementAcceptance)
		// requirement.md → 系统 AC 的落地通道（编号 AC-n.m 即下游 covers_ac 的引用键）
		api.POST("/requirements/:id/acceptance/import", s.importRequirementAcceptance)
		// 重扫已完成非实现票报告结论表 → AC 证据（SQLite；机制上线前跑完的票回溯用）
		api.POST("/requirements/:id/acceptance/ingest", s.ingestRequirementAcceptanceResults)
		// 规划会话（主会话）：四章都在这条会话里推进；四份文档落
		// docs/changes/<需求分支末两段>/（年月日/短名），且会话本身在需求分支的 worktree 里跑。
		api.POST("/requirements/:id/session", s.postRequirementSession)
		api.GET("/requirements/:id/docs", s.getRequirementDocs)
		api.GET("/requirements/:id/docs/:name", s.getRequirementDoc)
		api.POST("/requirements/:id/expand", s.expandRequirement)
		api.POST("/requirements/:id/promote", s.promoteRequirement)
		// Plan Engineering（ADR-0023）
		api.GET("/requirements/:id/plan", s.getRequirementPlan)
		api.PUT("/requirements/:id/plan/draft", s.putRequirementPlanDraft)
		api.POST("/requirements/:id/plan/publish", s.publishRequirementPlan)
		// 「确认并开始」的唯一入口：发布 → 物化 → 补 agent → 启动，逐步回报卡在哪
		api.POST("/requirements/:id/plan/start", s.startRequirementPlan)
		api.GET("/requirements/:id/plan/revisions", s.listRequirementPlanRevisions)
		api.POST("/requirements/:id/plan/pin", s.pinRequirementPlan)
		api.POST("/requirements/:id/plan/materialize", s.materializeRequirementPlan)
		// tasks.md → PlanDraft（票 + 节点 + 节点依赖）；物化仍走 materialize 两步
		api.POST("/requirements/:id/plan/import-tasks", s.importPlanFromTasksDoc)
		// 幂等同步（同上，但解析失败当状态回报）：前端在「四章齐 && 还没节点」时调，不派活
		api.POST("/requirements/:id/plan/sync-docs", s.syncPlanDraftFromDocs)
		api.POST("/requirements/:id/plan/changes", s.addRequirementPlanChange)
		// P3：Outcome / Issue 回流
		api.GET("/requirements/:id/outcome", s.getRequirementOutcome)
		api.POST("/requirements/:id/done", s.markRequirementDone)
		api.GET("/requirements/:id/issues", s.listRequirementIssues)
		api.POST("/requirements/:id/issues", s.openRequirementIssue)
		api.POST("/requirements/:id/acceptance/:acId/verify", s.humanVerifyAC)
		// 批量人验 + 交付段 git 能力（P1）：状态只读，合并受约束，回收默认 dry-run。
		api.POST("/requirements/:id/acceptance/verify", s.batchHumanVerifyAC)
		api.GET("/requirements/:id/git", s.getRequirementGit)
		api.POST("/requirements/:id/git/merge", s.mergeRequirementGit)
		api.POST("/requirements/:id/cleanup", s.cleanupRequirementWorktrees)
		api.GET("/requirements/:id/metrics", s.getRequirementMetrics)
		api.POST("/requirements/:id/rework", s.recordRequirementRework)
		api.GET("/requirements/:id/review", s.getRequirementReview)
		api.POST("/issues/:id/confirm-fix", s.confirmIssueFix)
		api.POST("/issues/:id/resolve", s.resolveIssue)

		api.GET("/tasks", s.listTasks)
		api.GET("/tasks/:id", s.getTask)
		// 轨迹导出（纯文本；?format=json 可选结构化分页；只读，不触发执行）
		api.GET("/tasks/:id/trajectory", s.getTaskTrajectory)
		// 该任务会话此刻的能力位（如能否收图）。会话级运行时事实，不进 Task 持久化模型。
		api.GET("/tasks/:id/capabilities", s.taskCapabilities)
		api.POST("/tasks", s.createTask)
		// M4-1：Attempt+1 显式创建（新 TaskID / 同 LogicalTaskID / Attempt+1）。
		api.POST("/tasks/:id/attempts", s.createTaskAttempt)
		// 沙箱票构建产物提升（宿主代拷到 ambient 可执行目录，run-sandbox.mjs 用）
		api.POST("/tasks/:id/e2e-bin", s.postTaskE2EBin)
		api.POST("/tasks/:id/intervene", s.intervene)
		// 会话内切换模型：落库 + 追加一条 model_switch 事件（时间线上的切换记录）。
		// 与 intervene 的 per-turn model 分工见 model_switch.go 顶部。
		api.POST("/tasks/:id/model", s.setTaskModel)
		// 会话内切换 ACP 运行模式（plan/agent/ask…）：落库 + mode_switch 事件；
		// 有活会话时立刻 session/set_mode。
		api.POST("/tasks/:id/mode", s.setTaskMode)
		api.POST("/tasks/:id/cancel", s.cancelTask)
		api.POST("/tasks/:id/start", s.startPlannedTask)
		// planned 开工前改执行 Agent/模型（不启动）
		api.POST("/tasks/:id/planned-config", s.setPlannedConfig)
		api.DELETE("/tasks/:id", s.deleteTask)
		// Feedback P0（p0-design.md §5）：总览 / Diff / Rewind / Preview
		api.GET("/tasks/:id/feedback", s.getFeedback)
		api.GET("/tasks/:id/feedback/diff", s.getFeedbackDiff)
		api.POST("/tasks/:id/rewind", s.postRewind)
		// Feedback P1（p1-design.md §11）：前瞻 Diff / Checks / Outcome / Evidence / Continue
		api.GET("/tasks/:id/approvals/:decisionId/diff", s.getApprovalDiff)
		api.GET("/tasks/:id/checks", s.listChecks)
		api.POST("/tasks/:id/checks/:checkId/rerun", s.rerunCheck)
		api.GET("/tasks/:id/outcome", s.getOutcome)
		api.GET("/tasks/:id/evidence", s.getEvidence)
		api.POST("/tasks/:id/continue", s.postContinue)
		// Feedback P2（p2-design.md §9）：Evidence Push（截图/console/network 子路径
		// 挂 preview wildcard，见 preview.go 分发）
		api.POST("/tasks/:id/push", s.postPush)
		// 文件预览（markdown/pdf 原始内容，file_preview.go）
		api.GET("/tasks/:id/file", s.getTaskFile)
		// 产物清单（agent 产出、可直接打开的文件；artifacts.go）
		api.GET("/tasks/:id/artifacts", s.getTaskArtifacts)
		// 结论正文里引用的**本地图片**（Agent 写 `![x](D:\...\a.png)`，local_image.go）
		api.GET("/tasks/:id/local-image", s.getTaskLocalImage)
		// 工具结果里的图片字节（read_image；按内容寻址的 hash 取，见 attachments.go）
		api.GET("/tasks/:id/attachments/:hash", s.getTaskAttachment)
		// preview 控制端点与代理共用一条 wildcard 路由（见 previewRoute 分发说明）
		api.Any("/tasks/:id/preview/*path", s.previewRoute)
		api.GET("/skills", s.listSkills) // Phase 6 实现，先占位
		api.GET("/commands", s.listCommands)
		// 员工 P1-D：会话管理（按员工/渠道/来源筛选、标题/ID 搜索、服务端分页；
		// PATCH 原地改默认模型）。入口仍是 /tasks，不新建独立页面。
		api.GET("/sessions", s.listSessions)
		api.PATCH("/sessions/:id", s.patchSession)
		api.GET("/ws", s.handleWS) // Phase 5 实现
	}

	// 异常任务检测与处置（员工 P1-D / TK-15）：非管理员 403（adminGate + handler 双保险）。
	for _, prefix := range []string{"/api/abnormal-tasks", "/api/runtime/abnormal-tasks"} {
		r.GET(prefix, corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.listAbnormalTasks)
		r.POST(prefix+"/batch-dispose", corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.postAbnormalBatch)
		r.POST(prefix+"/batch", corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.postAbnormalBatch)
		r.POST(prefix+"/:id/soft-stop", corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.postAbnormalSoftStop)
		r.POST(prefix+"/:id/hard-stop", corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.postAbnormalHardStop)
		r.POST(prefix+"/:id/recycle", corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.postAbnormalRecycle)
		r.POST(prefix+"/:id/action", corsMiddleware(corsAll, corsOrigins), s.adminGate(), s.postAbnormalTaskAction)
	}

	// Preview 代理挂载点：刻意独立于 /api（见 core.PreviewMountPrefix 说明），
	// 使请求不进入被预览项目自身的 /api 代理规则，避免回环 431。
	// 中间件与 /api 组完全一致（CORS + 外网鉴权），保证安全能力不回退。
	previewGrp := r.Group(core.PreviewMountPrefix,
		corsMiddleware(corsAll, corsOrigins), s.apiAuthMiddleware(token))
	previewGrp.Any("/:id/*path", s.previewRoute)

	// Auth (binding) 路由：bind/unbind 仅内网（BindOpGateMiddleware）；
	// status 公开（前端 boot 轮询，无 gate）。
	if s.auth != nil {
		authGrp := r.Group("/api/auth", corsMiddleware(corsAll, corsOrigins), s.auth.BindOpGateMiddleware())
		authGrp.POST("/bind", s.bind)
		authGrp.DELETE("/bind", s.unbind)
		r.GET("/api/auth/status", corsMiddleware(corsAll, corsOrigins), s.authStatus)
	}

	// Tunnel 路由（D3-c 定案：收口匿名 bootstrap，见 IMPLEMENTATION-PLAN §4.2.1）。
	//
	// 所有**变更类**端点（/start /stop /reset /renew）统一走 tunnelMutate：
	// UA 门（仅飞书移动端 + 外网）**加** ExternalAuth（有效 token）。
	//
	// 为什么 /start 也要求 token —— 它曾经只挂 UA 门，理由是"首启还没 token，
	// 要求 token 会死锁"。那个担心的前提是错的：**IM 命令就是 bootstrap**，
	// 它直接调 TunnelManager.Start()，根本不经过 HTTP（见 core.Bridge.handleTunnelCommand）。
	// 于是"只挂 UA 门"实际得到的是一个任何人声明自己是飞书移动端就能自取
	// **管理员代理凭据**的入口 —— 而 token 的可信度完全依赖"只经 IM 交付给管理员"
	// 这条有 adminBinding.Match 把关的通道。把签发挪到可伪造的 UA 声明上，等于绕开它。
	//
	// 功能无损：PWA 面板在**已有 token**（深链带进来）时仍可重启 / 停止 / 续期 / 轮换；
	// token 过期则回落 IM 命令（支持 启动 / 停止 / 续期，RenewToken 在"token 已过期
	// 但隧道仍活着"时会签发全新 token，已覆盖 /reset 的换码场景）。
	// /status /qrcode 保持公开只读（handler 已对 token 做掩码）。
	if s.auth != nil && s.tunnel != nil {
		tunnelMutate := r.Group("/api/tunnel", corsMiddleware(corsAll, corsOrigins),
			s.auth.ExternalAuthMiddleware(), s.auth.TunnelOpGateMiddleware())
		tunnelMutate.POST("/start", s.tunnelStart)
		tunnelMutate.POST("/stop", s.tunnelStop)
		tunnelMutate.POST("/reset", s.tunnelReset)
		tunnelMutate.POST("/renew", s.tunnelRenew)

		r.GET("/api/tunnel/status", corsMiddleware(corsAll, corsOrigins), s.tunnelStatus)
		r.GET("/api/tunnel/qrcode", corsMiddleware(corsAll, corsOrigins), s.tunnelQRCode)
	}

	// Lark Device Flow 路由:扫码一键创建飞书应用。
	// 仅内网(同 bind/unbind 的 BindOpGateMiddleware)—— 防止从公网触发
	// 应用创建流程。不能套 ExternalAuthMiddleware(接入前还没有凭据)。
	if s.auth != nil && s.larkRegRunner != nil {
		larkRegGrp := r.Group("/api/larkreg", corsMiddleware(corsAll, corsOrigins),
			s.auth.BindOpGateMiddleware())
		larkRegGrp.POST("/start", s.larkRegStart)
		larkRegGrp.GET("/poll", s.larkRegPoll)
		larkRegGrp.GET("/status", s.larkRegStatus)
		larkRegGrp.GET("/config", s.larkRegConfig)
		larkRegGrp.POST("/config", s.larkRegConfigUpdate)
	}

	// 机器人绑定记录（复数，D1 定案）。读写**鉴权分层**：
	//   - 读（GET）：与 /api 同套鉴权 —— 手机 / PWA 在外网也要能看列表；
	//     若沿用写接口的 BindOpGate（仅内网），外网一律 403。
	//   - 写（POST/PATCH/DELETE）：BindOpGate（仅内网）—— 绑定是高风险操作。
	// 返回体只有 model.Bot 元数据，不含 app_secret（它在 per-bot 凭据文件里）。
	if s.bots != nil {
		r.GET("/api/bots", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.listBots)
		// 员工 P1-C：角色模板（只读）/ 渠道健康 / 最近活动。与 GET /api/bots 同鉴权（外网可读）。
		r.GET("/api/bots/role-templates", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.listBotRoleTemplates)
		r.GET("/api/bots/:id/channel-health", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.getBotChannelHealth)
		// 健康诊断聚合（员工 P1-D / TK-16）：4 类检查项 {status,message,action}，实时计算。
		// 旧 /health 渠道别名保留兼容字段（health/channel_health/bound/connected）。
		r.GET("/api/bots/:id/health", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.getBotHealth)
		r.GET("/api/bots/:id/health-checks", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.getBotHealth)
		r.GET("/api/bots/:id/health-diagnosis", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.getBotHealth)
		// 模型 / 渠道单项测试入口（延迟 / 可用性，失败可读）。
		for _, p := range []string{"/api/bots/:id/test-model", "/api/bots/:id/model-test", "/api/bots/:id/test/model"} {
			r.POST(p, corsMiddleware(corsAll, corsOrigins), s.apiAuthMiddleware(token), s.postBotModelTest)
		}
		for _, p := range []string{"/api/bots/:id/test-channel", "/api/bots/:id/channel-test", "/api/bots/:id/test/channel"} {
			r.POST(p, corsMiddleware(corsAll, corsOrigins), s.apiAuthMiddleware(token), s.postBotChannelTest)
		}
		r.GET("/api/bots/:id/activity", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.getBotActivity)
		r.GET("/api/bots/:id/recent-activity", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.getBotActivity)
		// 员工 Web 对话入口（P1-D / TK-13）：与 IM 共用 bot_flow（OriginChannel=web）。
		// 外网经 ExternalAuth（token / CF Access）可达 —— 与 POST /api/tasks 同档。
		r.POST("/api/bots/:id/chat", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.postBotChat)
		r.POST("/api/bots/:id/chat/decision", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.postBotChatDecision)
		r.POST("/api/bots/:id/chat/approval", corsMiddleware(corsAll, corsOrigins),
			s.apiAuthMiddleware(token), s.postBotChatDecision)
		if s.auth != nil {
			botsWrite := r.Group("/api/bots", corsMiddleware(corsAll, corsOrigins),
				s.auth.BindOpGateMiddleware())
			botsWrite.POST("", s.createBot)
			botsWrite.PATCH("/:id", s.updateBot)
			botsWrite.DELETE("/:id", s.deleteBot)
			// 39bcf023：明文回显 / 提示词预览 / 调试真跑 —— 均仅内网。
			botsWrite.GET("/:id/prompt", s.getBotPrompt)
			botsWrite.GET("/:id/prompt-preview", s.getBotPromptPreview)
			// 旧调试入口已废弃（AC-22.2/22.6）：仅返回 410 Gone 并指向 /chat。
			botsWrite.POST("/:id/debug", s.deprecatedBotDebug)
			// P1-D：上下文检查器（只读聚合）与轨迹导出（纯文本/分页/流式），仅内网。
			botsWrite.GET("/:id/context", s.getBotContext)
			botsWrite.GET("/:id/trajectory", s.getBotTrajectory)
			botsWrite.GET("/:id/chat/trajectory", s.getBotTrajectory)
			// 员工 P1-A 记忆（AC-12.2 / AC-12.3 / AC-23.2 / AC-23.3）—— 全部仅内网（外网 403）。
			botsWrite.GET("/:id/memory", s.listBotMemory)
			botsWrite.GET("/:id/memory/file", s.getBotMemoryFile)
			botsWrite.PUT("/:id/memory/section", s.editBotMemorySection)
			botsWrite.POST("/:id/memory/section", s.editBotMemorySection)
			botsWrite.GET("/:id/memory/search", s.searchBotMemory)
			botsWrite.POST("/:id/memory/search", s.searchBotMemory)
			botsWrite.GET("/:id/memory/export", s.exportBotMemory)
			botsWrite.POST("/:id/memory/import/preview", s.previewBotMemoryImport)
			botsWrite.POST("/:id/memory/import-preview", s.previewBotMemoryImport)
			botsWrite.POST("/:id/memory/import/apply", s.applyBotMemoryImport)
			botsWrite.POST("/:id/memory/import", s.applyBotMemoryImport)
			botsWrite.POST("/:id/memory/entries", s.addBotMemoryEntry)
		}
	}

	// MCP 注册表（员工 P1-B）：读与 /api 同鉴权，写仅内网（BindOpGate）。
	if s.mcpServers != nil {
		r.GET("/api/mcp-servers", corsMiddleware(corsAll, corsOrigins), s.apiAuthMiddleware(token), s.listMCPServers)
		r.GET("/api/mcp-servers/:id", corsMiddleware(corsAll, corsOrigins), s.apiAuthMiddleware(token), s.getMCPServer)
		if s.auth != nil {
			mcpWrite := r.Group("/api/mcp-servers", corsMiddleware(corsAll, corsOrigins), s.auth.BindOpGateMiddleware())
			mcpWrite.POST("", s.createMCPServer)
			mcpWrite.PUT("/:id", s.updateMCPServer)
			mcpWrite.PATCH("/:id", s.updateMCPServer)
			mcpWrite.DELETE("/:id", s.deleteMCPServer)
			mcpWrite.POST("/:id/test", s.testMCPServer)
		} else {
			api.POST("/mcp-servers", s.createMCPServer)
			api.PUT("/mcp-servers/:id", s.updateMCPServer)
			api.PATCH("/mcp-servers/:id", s.updateMCPServer)
			api.DELETE("/mcp-servers/:id", s.deleteMCPServer)
			api.POST("/mcp-servers/:id/test", s.testMCPServer)
		}
	}

	// hook 子进程回连（仅本地，不走 auth）
	r.POST("/internal/hook", s.hookCallback)

	// 全局偏好（审批自动放行 / 免打扰 / 事件保留上限）。
	// 读写同套鉴权（内网放行 / 外网需有效 token）—— 它是一组不含秘密的偏好值，
	// 而 token 本身就是管理员的代理凭据（见 patchSettings 的注释）。
	{
		api.GET("/settings", s.getSettings)
		api.PATCH("/settings", s.patchSettings)
	}

	// 诊断日志导出：打包最近 7 天日志（+ meta）为 zip。
	// 日志可能含项目路径 / 任务标题，故与 /api 主组同套鉴权。
	api.GET("/diagnostics/export", s.exportDiagnostics)

	// 自重启：换掉自己的二进制并以新版本重新起来（远程自迭代的最后一环）。
	//
	// **仅内网**，与 /api/auth/bind 同档。理由：它等价于本机任意代码执行 ——
	// 能把任意二进制装上并以服务身份常驻，拿到它就等于拿到这台机器。
	// 因此即使 token 与身份都有效，外网请求也一律拒绝（BindOpGateMiddleware 的
	// 语义正是"特权本地操作，外网永远不行"）。
	//
	// 未接线 auth 时（legacy 测试 / 本地 dev）退化为 api 组自身的鉴权，
	// 与其它端点一致，不额外放宽。
	if s.auth != nil {
		adminGrp := r.Group("/api/admin",
			corsMiddleware(corsAll, corsOrigins), s.auth.BindOpGateMiddleware())
		adminGrp.GET("/restart", s.getRestartStatus)
		adminGrp.POST("/restart", s.postRestart)
		// 只重启（不换二进制）：给"服务需要重启但手上没有新产物"这条路径一个
		// 服务端落点，见 postRestartOnly 的说明。
		adminGrp.POST("/restart-only", s.postRestartOnly)
		// 补标题：为所有"有 prompt 但没标题"的任务重跑一次标题生成（见 backfillTitles）。
		// 与 restart 同档（仅内网）：它每条任务起一次 agent 进程，是资源消耗型操作。
		adminGrp.POST("/backfill-titles", s.backfillTitles)
	} else {
		api.GET("/admin/restart", s.getRestartStatus)
		api.POST("/admin/restart", s.postRestart)
		api.POST("/admin/restart-only", s.postRestartOnly)
		api.POST("/admin/backfill-titles", s.backfillTitles)
	}
}

// listSkills 扫描 Claude skills 目录，返回 skill 胶囊列表（REQ-04/05）。
func (s *Server) listSkills(c *gin.Context) {
	if s.skills == nil {
		c.JSON(http.StatusOK, gin.H{"skills": []interface{}{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"skills": s.skills.Scan()})
}

// listCommands 扫描 Claude commands 目录，返回用户自定义命令列表。
func (s *Server) listCommands(c *gin.Context) {
	if s.commands == nil {
		c.JSON(http.StatusOK, gin.H{"commands": []interface{}{}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"commands": s.commands.Scan()})
}
