// Package a1e2e 提供 M3-1 A1 卡片等价性的隔离真机测试装配（Go 测试 server harness）。
//
// 用途：启动一个进程内 server，挂**真实** internal/api 路由与 auth 中间件，但：
//   - 监听 127.0.0.1:0（随机端口；显式拒绝 3000）；
//   - PIEQI_HOME / 数据根 / SQLite 全部落在调用方给的临时目录；
//   - agent 会话由 fake AgentAdapter/fake AgentManager 驱动（不 spawn 真实 agent）；
//   - 沙箱能力只注入测试替身：LeaseSandbox + MemoryLeaseManager（可控 LeasePlan）
//   - MemoryAuditSink；
//   - 不经配置/生产路由暴露后门：控制面仅挂在 /__a1/*，需要本次运行随机生成的
//     X-A1-Control-Token；生产 cmd/pieqi 不 import 本包。
//
// 浏览器（Playwright）通过 package 输出的 BaseURL 访问真实 API + 前端；本包不读取
// 真实 ~/.pieqi，不访问运行中的 pieqi/3000，不执行真实 srt-win/MCP/机器级命令。
package a1e2e

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pieqi/internal/a1fixture"
	"pieqi/internal/agent"
	"pieqi/internal/api"
	"pieqi/internal/auth"
	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// ControlHeader 控制面鉴权头名。
const ControlHeader = "X-A1-Control-Token"

// Config 隔离 harness 启动参数。
type Config struct {
	// DataRoot 必填：本次隔离运行的数据根（调用方负责最终删除）。
	// 不能是真实 ~/.pieqi，也不能位于其内部。
	DataRoot string
	// WebDist 可选：生产前端构建产物目录（临时生成，结束删除）；空 = 只提供 API。
	WebDist string
	// ControlToken 可选：控制面随机令牌；空则由 New 随机生成（32 hex）。
	ControlToken string
}

// Card 是 Decision 的观测投影（卡片序列逐条比较用）。
type Card struct {
	ID       string                  `json:"id"`
	Kind     string                  `json:"kind"`
	Risk     string                  `json:"risk"`
	ToolName string                  `json:"tool_name"`
	Summary  string                  `json:"summary"`
	Options  []string                `json:"options"`
	Segments []model.DecisionSegment `json:"segments,omitempty"`
}

// ApproveCall 记录 fake adapter 收到的 Approve(reqID, optionID)。
type ApproveCall struct {
	ReqID    string `json:"req_id"`
	OptionID string `json:"option_id"`
}

// AuditRecordView 内存审计 sink 记录投影（不伪造 OS 证据）。
type AuditRecordView struct {
	EventType  string `json:"event_type"`
	Verdict    string `json:"verdict,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
	Source     string `json:"source"`
}

// Observation 一条样本在一次运行后的后端观测（从真实 store/adapter/audit 读取）。
type Observation struct {
	TaskID       string                              `json:"task_id"`
	SampleID     string                              `json:"sample_id"`
	Mode         string                              `json:"mode"`
	Status       string                              `json:"status"`
	SandboxMode  string                              `json:"sandbox_mode"`
	HasDecision  bool                                `json:"has_decision"`
	Decision     *Card                               `json:"decision,omitempty"`
	Cards        []Card                              `json:"cards"`
	ApproveCalls []ApproveCall                       `json:"approve_calls"`
	DenyCalls    []string                            `json:"deny_calls"`
	Invocations  []model.ToolInvocationPayload       `json:"invocations"`
	Evaluations  []model.PermissionEvaluationPayload `json:"evaluations"`
	Decisions    []model.PermissionDecisionPayload   `json:"decisions"`
	Audit        []AuditRecordView                   `json:"audit"`
	AuditCount   int                                 `json:"audit_count"`
}

type taskWireConfig struct {
	sandbox sandbox.Sandbox
	sink    sandbox.AuditSink
}

type scenario struct {
	taskID        string
	sample        a1fixture.Sample
	mode          string
	workDir       string
	otherDir      string
	adapter       *fakeAdapter
	lease         *sandbox.MemoryLeaseManager
	audit         *sandbox.MemoryAuditSink
	cards         []Card
	initialStatus string
	createdAt     time.Time
}

// Harness 隔离测试 server 句柄。
type Harness struct {
	cfg          Config
	dataRoot     string
	realDataRoot string
	webDist      string
	webDistReady bool
	controlToken string

	store    *core.TaskStore
	bus      *core.EventBus
	hooks    *core.HookService
	runner   *core.TaskRunner
	mgr      *fakeAgentManager
	authSvc  *auth.Service
	settings *core.SettingsStore

	listener net.Listener
	server   *http.Server
	baseURL  string
	port     int

	mu        sync.Mutex
	scenarios map[string]*scenario

	wireMu      sync.Mutex
	wireConfigs map[string]*taskWireConfig

	closeOnce sync.Once
	prevHome  string
	hadPrev   bool
}

// New 构造 harness 并开始监听 127.0.0.1:0；必须先于任何控制面请求返回 BaseURL。
func New(cfg Config) (*Harness, error) {
	if strings.TrimSpace(cfg.DataRoot) == "" {
		return nil, errors.New("a1e2e: DataRoot is required")
	}
	dataRoot, err := filepath.Abs(strings.TrimSpace(cfg.DataRoot))
	if err != nil {
		return nil, fmt.Errorf("resolve data root: %w", err)
	}
	realRoot := realDataRootPath()
	if sameOrInside(dataRoot, realRoot) {
		return nil, fmt.Errorf("a1e2e: refusing data root %q (real ~/.pieqi %q is forbidden)", dataRoot, realRoot)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "tasks"), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir tasks: %w", err)
	}
	workspaceRoot := filepath.Join(dataRoot, "workspace")
	cacheDir := filepath.Join(dataRoot, "cache")
	if err := os.MkdirAll(workspaceRoot, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir workspace: %w", err)
	}
	token := strings.TrimSpace(cfg.ControlToken)
	if token == "" {
		token = randomHex(16)
	}

	h := &Harness{
		cfg:          cfg,
		dataRoot:     dataRoot,
		realDataRoot: realRoot,
		controlToken: token,
		scenarios:    make(map[string]*scenario),
		wireConfigs:  make(map[string]*taskWireConfig),
	}
	if h.prevHome, h.hadPrev = os.LookupEnv("PIEQI_HOME"); true {
		if err := os.Setenv("PIEQI_HOME", dataRoot); err != nil {
			return nil, fmt.Errorf("set PIEQI_HOME: %w", err)
		}
	}
	core.SetHostGitDataRoot(dataRoot)
	agent.SetModelCatalogDir(cacheDir)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir cache: %w", err)
	}
	// 预置 claude 模型清单磁盘缓存（空清单）：前端会话页会调 /api/agents/claude/models，
	// 有磁盘缓存即不触发任何真实 agent 探测进程。
	if err := writeEmptyModelCatalogCache(filepath.Join(cacheDir, "agent-models-claude.json"), "claude"); err != nil {
		return nil, fmt.Errorf("seed model catalog cache: %w", err)
	}

	store, err := core.NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		return nil, fmt.Errorf("open task store: %w", err)
	}
	bus := core.NewEventBus()
	hooks := core.NewHookService(5 * time.Minute)
	wm := core.NewWorktreeManager(zap.NewNop(), "")
	runner := core.NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	runner.SetUseWorktrees(false)
	mgr := newFakeAgentManager()
	runner.SetAgentManager(mgr, true, 30*time.Minute)
	runner.SetPermissionWireDecorator(h.decoratePermissionWire)

	settings, err := core.NewSettingsStore(filepath.Join(dataRoot, "settings.json"))
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("settings store: %w", err)
	}
	settings.SetFallbackProjectPath(workspaceRoot)
	_ = settings.EnsurePersisted()

	bindings, err := auth.NewBindingStore(filepath.Join(dataRoot, "binding.json"))
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("binding store: %w", err)
	}
	authSvc := &auth.Service{
		Debug:           auth.NewDebugSwitch(false),
		Bindings:        bindings,
		Tokens:          auth.NewTokenStore(),
		Limiter:         auth.NewIPLimiter(1000, time.Minute),
	}

	cfgAPI := &config.Config{}
	cfgAPI.API.Enabled = true
	cfgAPI.Sandbox.Enabled = false // 默认仍 false（不改变产品默认）
	srv := api.NewServer(cfgAPI, store, runner, hooks, bus, nil, nil)
	srv.SetAuth(authSvc, nil)
	srv.SetSettingsStore(settings)

	h.store = store
	h.bus = bus
	h.hooks = hooks
	h.runner = runner
	h.mgr = mgr
	h.authSvc = authSvc
	h.settings = settings
	h.webDist = strings.TrimSpace(cfg.WebDist)
	if h.webDist != "" {
		if abs, err := filepath.Abs(h.webDist); err == nil {
			h.webDist = abs
		}
		if st, err := os.Stat(filepath.Join(h.webDist, "index.html")); err == nil && !st.IsDir() {
			h.webDistReady = true
		}
	}

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	srv.Register(r) // 真实路由 + 真实 auth/CORS/Gzip/Redact 中间件

	ctrl := r.Group("/__a1", h.controlAuthMiddleware())
	ctrl.GET("/meta", h.handleMeta)
	ctrl.GET("/samples", h.handleSamples)
	ctrl.POST("/prepare", h.handlePrepare)
	ctrl.GET("/observe", h.handleObserve)
	ctrl.POST("/cleanup", h.handleCleanup)
	ctrl.POST("/cleanup-all", h.handleCleanupAll)

	h.registerStatic(r)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("listen 127.0.0.1:0: %w", err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port == 0 {
		_ = ln.Close()
		_ = store.Close()
		return nil, errors.New("a1e2e: failed to determine random port")
	}
	if addr.Port == 3000 {
		_ = ln.Close()
		_ = store.Close()
		return nil, errors.New("a1e2e: OS assigned forbidden port 3000; aborting")
	}
	h.listener = ln
	h.port = addr.Port
	h.baseURL = fmt.Sprintf("http://127.0.0.1:%d", addr.Port)
	h.server = &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		_ = h.server.Serve(ln)
	}()
	return h, nil
}

// BaseURL 实际监听地址（http://127.0.0.1:<随机端口>）。
func (h *Harness) BaseURL() string { return h.baseURL }

// Port 实际监听端口（绝不会是 3000）。
func (h *Harness) Port() int { return h.port }

// ControlToken 本次运行控制面令牌。
func (h *Harness) ControlToken() string { return h.controlToken }

// DataRoot 隔离数据根。
func (h *Harness) DataRoot() string { return h.dataRoot }

// WebDistReady 前端静态目录是否可用。
func (h *Harness) WebDistReady() bool { return h.webDistReady }

// Close 清理所有活跃场景、关闭 HTTP server 与 store，并恢复 PIEQI_HOME。
func (h *Harness) Close() error {
	var firstErr error
	h.closeOnce.Do(func() {
		h.mu.Lock()
		for id := range h.scenarios {
			if err := h.cleanupLocked(id); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		h.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if h.server != nil {
			if err := h.server.Shutdown(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		cancel()
		if h.listener != nil {
			_ = h.listener.Close()
		}
		if h.store != nil {
			if err := h.store.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if h.hadPrev {
			_ = os.Setenv("PIEQI_HOME", h.prevHome)
		} else {
			_ = os.Unsetenv("PIEQI_HOME")
		}
	})
	return firstErr
}

func (h *Harness) decoratePermissionWire(task *model.Task, pw *core.PermissionWire) {
	if task == nil || pw == nil {
		return
	}
	h.wireMu.Lock()
	wc := h.wireConfigs[task.ID]
	h.wireMu.Unlock()
	if wc == nil {
		return
	}
	pw.SetSandbox(wc.sandbox)
	pw.SetAuditSink(wc.sink)
}

func (h *Harness) controlAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		got := c.GetHeader(ControlHeader)
		if subtle.ConstantTimeCompare([]byte(got), []byte(h.controlToken)) != 1 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "a1 control token required"})
			return
		}
		c.Next()
	}
}

func (h *Harness) handleMeta(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"ok":                      true,
		"pid":                     os.Getpid(),
		"base_url":                h.baseURL,
		"port":                    h.port,
		"data_root":               h.dataRoot,
		"real_data_root":          h.realDataRoot,
		"web_dist":                h.webDist,
		"web_dist_ready":          h.webDistReady,
		"sandbox_enabled_default": false,
		"control_header":          ControlHeader,
		"control_endpoints": []string{
			"GET /__a1/meta", "GET /__a1/samples",
			"POST /__a1/prepare", "GET /__a1/observe", "POST /__a1/cleanup",
			"POST /__a1/cleanup-all",
		},
	})
}

func (h *Harness) handleSamples(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"samples": a1fixture.Samples()})
}

type prepareRequest struct {
	SampleID string `json:"sample_id"`
	Mode     string `json:"mode"` // off | on
}

type prepareResponse struct {
	TaskID        string `json:"task_id"`
	ReqID         string `json:"req_id"`
	SampleID      string `json:"sample_id"`
	Mode          string `json:"mode"`
	Class         string `json:"class"`
	Desc          string `json:"desc"`
	Action        string `json:"action,omitempty"`
	ExpectedCard  bool   `json:"expected_card"`
	InitialStatus string `json:"initial_status"`
	Cards         []Card `json:"cards"`
}

func findSample(id string) (a1fixture.Sample, bool) {
	for _, s := range a1fixture.Samples() {
		if s.ID == id {
			return s, true
		}
	}
	return a1fixture.Sample{}, false
}

func (h *Harness) handlePrepare(c *gin.Context) {
	var req prepareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	res, err := h.Prepare(req.SampleID, req.Mode)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Prepare 创建一条样本任务并通过 fake adapter 同步触发一次权限请求。
func (h *Harness) Prepare(sampleID, mode string) (*prepareResponse, error) {
	sample, ok := findSample(strings.TrimSpace(sampleID))
	if !ok {
		return nil, fmt.Errorf("unknown sample %q", sampleID)
	}
	if mode != "off" && mode != "on" {
		return nil, fmt.Errorf("mode must be off or on, got %q", mode)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	workDir, err := os.MkdirTemp(filepath.Join(h.dataRoot, "workspace"), "a1-")
	if err != nil {
		return nil, fmt.Errorf("create workspace: %w", err)
	}
	// 新口径（2026-12-22）：OutOfLease 批准要扩租约，扩权根必须真实存在；
	// 样本占位路径 D:/work/proj、D:/work/other 落到真实临时目录。
	otherBase := filepath.Join(h.dataRoot, "other")
	if err := os.MkdirAll(otherBase, 0o700); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("mkdir other base: %w", err)
	}
	otherDir, err := os.MkdirTemp(otherBase, "a1-")
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("create other dir: %w", err)
	}
	sample = a1fixture.Materialize(sample, workDir, otherDir)
	now := time.Now()
	task, err := h.store.Create(&model.Task{
		Source:       model.SourceHTTP,
		Agent:        agent.AgentClaude,
		ProjectID:    "a1-e2e-project",
		ProjectPath:  workDir,
		WorktreePath: workDir,
		Prompt:       fmt.Sprintf("A1 %s (%s)", sample.ID, mode),
		Status:       model.TaskRunning,
		Events: []model.TaskEvent{{
			Type: model.EventUser,
			Text: fmt.Sprintf("A1 %s", sample.ID),
			Seq:  1,
			At:   now,
		}},
	})
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("create task: %w", err)
	}

	sc := &scenario{
		taskID:    task.ID,
		sample:    sample,
		mode:      mode,
		workDir:   workDir,
		otherDir:  otherDir,
		createdAt: now,
	}
	wc := &taskWireConfig{}
	if mode == "on" {
		sc.lease = sandbox.NewMemoryLeaseManager(nil)
		sc.audit = sandbox.NewMemoryAuditSink()
		wc.sandbox = sandbox.NewLeaseSandbox(sc.lease)
		wc.sink = sc.audit
	}
	h.wireMu.Lock()
	h.wireConfigs[task.ID] = wc
	h.wireMu.Unlock()
	h.scenarios[task.ID] = sc

	fail := func(err error) (*prepareResponse, error) {
		_ = h.cleanupLocked(task.ID)
		return nil, err
	}

	// 每条样本自带免审名单（与 core A1 测试同一矩阵）；wire 创建时拷贝快照。
	h.runner.SetAutoApproveTools(append([]string(nil), sample.AutoApprove...))
	h.runner.Start(context.Background(), task)

	var adapter *fakeAdapter
	deadline := time.Now().Add(5 * time.Second)
	for {
		adapter = h.mgr.adapterFor(task.ID)
		if adapter != nil {
			select {
			case <-adapter.started:
				goto started
			case <-time.After(5 * time.Millisecond):
			}
		}
		if time.Now().After(deadline) {
			return fail(errors.New("timeout waiting for fake ACP turn to start"))
		}
	}
started:
	sc.adapter = adapter

	// on 模式：任务已走过启动门（不依赖真实 sandbox 初始化），此处只标记沙箱模式
	// 并注入可控 LeasePlan（授权在 emit 前落定）；不执行真实 srt-win/ACL。
	if mode == "on" {
		if _, err := h.store.Update(task.ID, func(t *model.Task) bool {
			if t.SandboxMode == model.SandboxModeSandbox {
				return false
			}
			t.SandboxMode = model.SandboxModeSandbox
			return true
		}); err != nil {
			return fail(fmt.Errorf("mark sandbox mode: %w", err))
		}
		if sample.LeaseInOn {
			cur, _ := h.store.Get(task.ID)
			req := a1fixture.PermissionRequest(sample)
			agentType := agent.AgentClaude
			if cur != nil && cur.Agent != "" {
				agentType = cur.Agent
			}
			classified := sandbox.DefaultResolver().Apply(req, agentType)
			// 新口径（2026-12-22）：写删移按「写根目录 + PathPrefix + 操作精确匹配」判租约内，
			// 镜像真实 LeasePlan（根目录租约）。补 写/删/移 三条根租约 + 精确资源租约（MCP/fetch 类）。
			root := sandbox.CanonicalHostPath(workDir)
			for _, op := range []sandbox.Operation{sandbox.OperationWrite, sandbox.OperationDelete, sandbox.OperationMove} {
				if _, err := sc.lease.Grant(sandbox.LeaseGrant{
					LeaseID:       "lease-root-" + sample.ID + "-" + string(op),
					LogicalTaskID: task.LogicalTaskID,
					TaskID:        task.ID,
					Attempt:       1,
					Principal:     sandbox.AttemptPrincipal(task.ID, 1),
					Resource:      sandbox.Resource{Kind: "path", Value: root},
					Operation:     op,
					TTL:           time.Hour,
					PolicyVersion: model.SandboxPolicyVersion,
				}); err != nil {
					return fail(fmt.Errorf("seed root lease plan: %w", err))
				}
			}
			if _, err := sc.lease.Grant(sandbox.LeaseGrant{
				LeaseID:       "lease-" + sample.ID,
				LogicalTaskID: task.LogicalTaskID,
				TaskID:        task.ID,
				Attempt:       1,
				Principal:     sandbox.AttemptPrincipal(task.ID, 1),
				Resource:      sandbox.ResourceFromRequest(classified),
				Operation:     sandbox.OperationFromCanonicalOp(classified.CanonicalOp),
				TTL:           time.Hour,
				PolicyVersion: model.SandboxPolicyVersion,
			}); err != nil {
				return fail(fmt.Errorf("seed lease plan: %w", err))
			}
		}
	}

	req := a1fixture.PermissionRequest(sample)
	if err := adapter.emitPerm(req); err != nil {
		return fail(err)
	}

	updated, ok := h.store.Get(task.ID)
	if !ok || updated == nil {
		return fail(errors.New("task disappeared after permission emit"))
	}
	if updated.CurrentDecision != nil {
		sc.cards = append(sc.cards, cardFromDecision(updated.CurrentDecision))
	}
	sc.initialStatus = string(updated.Status)

	return &prepareResponse{
		TaskID:        task.ID,
		ReqID:         req.ReqID,
		SampleID:      sample.ID,
		Mode:          mode,
		Class:         sample.Class,
		Desc:          sample.Desc,
		Action:        sample.Action,
		ExpectedCard:  a1fixture.ExpectedCard(sample, mode),
		InitialStatus: sc.initialStatus,
		Cards:         append([]Card{}, sc.cards...),
	}, nil
}

func (h *Harness) handleObserve(c *gin.Context) {
	taskID := strings.TrimSpace(c.Query("task_id"))
	if taskID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "task_id is required"})
		return
	}
	obs, err := h.Observe(taskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, obs)
}

// Observe 从真实 store/fake adapter/审计 sink 读取当前后端观测。
func (h *Harness) Observe(taskID string) (*Observation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sc, ok := h.scenarios[taskID]
	if !ok || sc == nil {
		return nil, fmt.Errorf("scenario not found for task %s", taskID)
	}
	task, ok := h.store.Get(taskID)
	if !ok || task == nil {
		return nil, fmt.Errorf("task not found: %s", taskID)
	}
	obs := &Observation{
		TaskID:      taskID,
		SampleID:    sc.sample.ID,
		Mode:        sc.mode,
		Status:      string(task.Status),
		SandboxMode: string(task.SandboxMode),
		HasDecision: task.CurrentDecision != nil,
		Cards:       append([]Card(nil), sc.cards...),
	}
	if task.CurrentDecision != nil {
		d := cardFromDecision(task.CurrentDecision)
		obs.Decision = &d
	}
	if sc.adapter != nil {
		obs.ApproveCalls, obs.DenyCalls = sc.adapter.snapshotCalls()
	}
	decodeEventsInto(task, obs)
	if sc.audit != nil {
		recs := sc.audit.Events()
		obs.AuditCount = len(recs)
		for _, r := range recs {
			obs.Audit = append(obs.Audit, AuditRecordView{
				EventType:  r.EventType,
				Verdict:    r.Verdict,
				ReasonCode: r.ReasonCode,
				Source:     string(r.Source),
			})
		}
	}
	if obs.Cards == nil {
		obs.Cards = []Card{}
	}
	if obs.ApproveCalls == nil {
		obs.ApproveCalls = []ApproveCall{}
	}
	if obs.DenyCalls == nil {
		obs.DenyCalls = []string{}
	}
	if obs.Audit == nil {
		obs.Audit = []AuditRecordView{}
	}
	return obs, nil
}

type cleanupRequest struct {
	TaskID string `json:"task_id"`
}

func (h *Harness) handleCleanup(c *gin.Context) {
	var req cleanupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Cleanup(req.TaskID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Harness) handleCleanupAll(c *gin.Context) {
	if err := h.CleanupAll(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Cleanup 取消并删除一个场景任务、清理临时工作区。
func (h *Harness) Cleanup(taskID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cleanupLocked(taskID)
}

// CleanupAll 清理所有活跃场景。
func (h *Harness) CleanupAll() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var firstErr error
	for id := range h.scenarios {
		if err := h.cleanupLocked(id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *Harness) cleanupLocked(taskID string) error {
	if taskID == "" {
		return nil
	}
	sc := h.scenarios[taskID]
	h.wireMu.Lock()
	delete(h.wireConfigs, taskID)
	h.wireMu.Unlock()
	if sc == nil {
		if _, ok := h.store.Get(taskID); ok {
			_ = h.store.Delete(taskID)
		}
		return nil
	}

	if cur, ok := h.store.Get(taskID); ok && cur != nil {
		switch cur.Status {
		case model.TaskRunning, model.TaskWaitingInput, model.TaskPending:
			_ = h.runner.Cancel(taskID)
		}
	}
	if sc.adapter != nil {
		_ = sc.adapter.Close(context.Background())
		select {
		case <-sc.adapter.runDone:
		case <-time.After(1000 * time.Millisecond):
		}
	}
	if _, ok := h.store.Get(taskID); ok {
		_ = h.store.Delete(taskID)
	}
	if sc.workDir != "" {
		_ = os.RemoveAll(sc.workDir)
	}
	if sc.otherDir != "" {
		_ = os.RemoveAll(sc.otherDir)
	}
	delete(h.scenarios, taskID)
	return nil
}

func cardFromDecision(d *model.Decision) Card {
	if d == nil {
		return Card{}
	}
	return Card{
		ID:       d.ID,
		Kind:     string(d.Kind),
		Risk:     string(d.Risk),
		ToolName: d.ToolName,
		Summary:  d.Summary,
		Options:  append([]string(nil), d.Options...),
		Segments: append([]model.DecisionSegment(nil), d.Segments...),
	}
}

func decodeEventsInto(task *model.Task, obs *Observation) {
	obs.Invocations = []model.ToolInvocationPayload{}
	obs.Evaluations = []model.PermissionEvaluationPayload{}
	obs.Decisions = []model.PermissionDecisionPayload{}
	if task == nil {
		return
	}
	for _, ev := range task.Events {
		switch ev.Type {
		case model.EventToolInvocation:
			var p model.ToolInvocationPayload
			if json.Unmarshal(ev.Input, &p) == nil {
				obs.Invocations = append(obs.Invocations, p)
			}
		case model.EventPermissionEvaluation:
			var p model.PermissionEvaluationPayload
			if json.Unmarshal(ev.Input, &p) == nil {
				obs.Evaluations = append(obs.Evaluations, p)
			}
		case model.EventPermissionDecision:
			var p model.PermissionDecisionPayload
			if json.Unmarshal(ev.Input, &p) == nil {
				obs.Decisions = append(obs.Decisions, p)
			}
		}
	}
}

func (h *Harness) registerStatic(r *gin.Engine) {
	r.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/internal/") ||
			strings.HasPrefix(path, "/__a1/") || strings.HasPrefix(path, "/webhook/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		if !h.webDistReady {
			c.JSON(http.StatusNotFound, gin.H{"error": "a1e2e: frontend dist not configured"})
			return
		}
		clean := filepath.Clean("/" + path)
		rel := strings.TrimPrefix(clean, "/")
		if rel != "" && rel != "." {
			p := filepath.Join(h.webDist, filepath.FromSlash(rel))
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				http.ServeFile(c.Writer, c.Request, p)
				return
			}
		}
		http.ServeFile(c.Writer, c.Request, filepath.Join(h.webDist, "index.html"))
	})
}

func writeEmptyModelCatalogCache(path, agentName string) error {
	payload := map[string]any{
		"agent":     agentName,
		"probed_at": time.Now().UTC(),
		"options":   []any{},
		"current":   "",
		"modes":     []any{},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// realDataRootPath 返回本机真实 ~/.pieqi（禁写参照；不受当前 PIEQI_HOME 影响）。
func realDataRootPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".pieqi")
	}
	return ""
}

func sameOrInside(path, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	p := strings.ToLower(filepath.Clean(path))
	r := strings.ToLower(filepath.Clean(root))
	if p == r {
		return true
	}
	return strings.HasPrefix(p, r+string(filepath.Separator))
}

func randomHex(n int) string {
	if n <= 0 {
		n = 16
	}
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
