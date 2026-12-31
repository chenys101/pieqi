package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pieqi/internal/agent/transport"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
	"pieqi/internal/sandbox/pipe"
	"pieqi/internal/store"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/controlpipe/doctoradapter"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

// M5-6：生产沙箱装配（启动前 doctor / AuditStore / sandbox_leases 对账 / Reaper / 任务生命周期）。
// sandbox.enabled=false（默认）不触发本装配；enabled=true 启动前 fail-closed，不静默降级。

const (
	SandboxWiringCodeDoctorInitFailed    = "sandbox_doctor_init_failed"
	SandboxWiringCodeDoctorConfigInvalid = "sandbox_doctor_config_invalid"
	SandboxWiringCodeDoctorFailed        = "sandbox_doctor_failed"
	SandboxWiringCodeDoctorUnhealthy     = "sandbox_doctor_unhealthy"
	// SandboxWiringCodeAccountLocked 沙箱账户被锁定（瞬态，锁定窗口后自动解锁）：
	// 调度器据此退避重试，而不是把整批票 fail-closed。
	SandboxWiringCodeAccountLocked         = "sandbox_account_locked"
	SandboxWiringCodeProviderUnavailable   = "sandbox_provider_unavailable"
	SandboxWiringCodeTransportUnavailable  = "sandbox_transport_unavailable"
	SandboxWiringCodeAuditPathInvalid      = "sandbox_audit_path_invalid"
	SandboxWiringCodeAuditOpenFailed       = "sandbox_audit_open_failed"
	SandboxWiringCodeLeaseStoreFailed      = "sandbox_lease_store_failed"
	SandboxWiringCodeACLBackendUnavailable = "sandbox_acl_backend_unavailable"
	SandboxWiringCodeReconcileFailed       = "sandbox_reconcile_failed"
	SandboxWiringCodeAttemptActivate       = "sandbox_attempt_activate_failed"
	SandboxWiringCodeLeaseMissing          = "sandbox_lease_missing"
	SandboxWiringCodeSecretPolicyMissing   = "sandbox_secret_policy_missing"
	SandboxWiringCodeSecretPolicyFailed    = "sandbox_secret_policy_failed"
	SandboxWiringCodeLeasePlanFailed       = "sandbox_lease_plan_failed"
	SandboxWiringCodeLeaseMaterialize      = "sandbox_lease_materialize_failed"
	SandboxWiringCodeRuntimeClosed         = "sandbox_runtime_closed"
	SandboxWiringCodeCleanupFailed         = "sandbox_cleanup_failed"
	SandboxWiringCodeReadRestampFailed     = "sandbox_read_restamp_failed"
	SandboxWiringCodeAuditWriteFailed      = "sandbox_audit_write_failed"
	SandboxWiringCodeRepoSessionBusy       = sandbox.RepoSessionCodeBusy
	SandboxWiringCodeRepoSessionCanceled   = "sandbox_repo_session_canceled"
	SandboxWiringCodeRepoSessionTimeout    = "sandbox_repo_session_timeout"
)

// DefaultDoctorRefreshInterval 显式启用后台 doctor 缓存续期（DoctorRefreshInterval>0）
// 且未指定周期时的默认值 10m。缓存有效时只续期审计、不拉起真实 srt-win 沙箱子进程。
const DefaultDoctorRefreshInterval = 10 * time.Minute

// SandboxWiringError 沙箱生产装配的结构化错误（fail-closed）。
type SandboxWiringError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
	Err    error  `json:"-"`
}

func (e *SandboxWiringError) Error() string {
	if e == nil {
		return "sandbox wiring failed"
	}
	msg := "sandbox wiring failed [" + e.Code + "]"
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return sandbox.RedactAuditString(msg)
}

func (e *SandboxWiringError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// SandboxWiringErrorCode 提取装配结构化错误码。
func SandboxWiringErrorCode(err error) string {
	var we *SandboxWiringError
	if errors.As(err, &we) {
		return we.Code
	}
	return ""
}

// SandboxWiringOptions 生产装配输入；所有外部依赖可注入（测试用 fake/临时目录，不跑真实 srt-win）。
type SandboxWiringOptions struct {
	Enabled  bool
	DataRoot string
	Logger   *zap.Logger
	// LeaseRepo 必填：pieqi.db 的 sandbox_leases 持久化仓库（TaskStore.Backend() 实现）。
	LeaseRepo store.SandboxLeaseRepo
	// ActiveAttempts 启动时仍活跃的 Attempt（不误伤；空表示无活跃，全部租约视为孤儿）。
	ActiveAttempts []sandbox.ActiveAttempt
	// AuditDir 默认 <DataRoot>/sandbox/audit。
	AuditDir string
	// AuditOpener 可注入（默认 sandbox.OpenAuditStore）。
	AuditOpener func(sandbox.AuditStoreOptions) (*sandbox.AuditStore, error)
	// ACLBackend 必填（或通过 ACLBackendFactory 构造）：生产为 srt-win adapter，测试为 FakeACLBackend。
	// ACLBackendFactory 可注入：ACLBackend 为空时调用；返回 nil/错误 fail-closed（不伪造 SID/不跑真实 srt-win）。
	ACLBackendFactory func() (sandbox.ACLBackend, error)
	ACLBackend        sandbox.ACLBackend
	// DoctorProbes 显式探针集合（测试 fake）；nil 时用 DoctorProbeBuilder 或默认真实探针。
	DoctorProbes []doctor.Probe
	// DoctorProbeBuilder 可注入探针构造（生产默认 RealWindowsProbes）。
	DoctorProbeBuilder func(ctx context.Context, opts SandboxWiringOptions) ([]doctor.Probe, error)
	// M5-6 真实 doctor 探针配置注入（enabled=true 默认探针构建器使用）：
	// FSHelperExe/Args 复用 provider 配置（PIEQI_SANDBOX_FSHELPER_PATH 或当前 pieqi exe + fs-helper）；
	// ControlPlanePipeName 来自 sandbox.control_plane_pipe / PIEQI_SANDBOX_CONTROL_PIPE_NAME；
	// SrtWinPath/SandboxSID/HolderPID 复用 ACL/provider 配置。缺/非法即 fail-closed。
	DoctorFSHelperExe          string
	DoctorFSHelperArgs         []string
	DoctorTokenProbeExe        string
	DoctorControlPlanePipeName string
	DoctorSrtWinPath           string
	DoctorSandboxSID           string
	DoctorHolderPID            int
	// DoctorRealProbeConfig 可选完整覆盖（测试注入 fake runner/reachability/dial）；
	// 未提供时从上面字段构造，TempRoot 始终落在 <DataRoot>/sandbox/doctor-tmp。
	DoctorRealProbeConfig *doctor.RealProbeConfig
	// DoctorProbeTimeout bounds each real doctor probe; <=0 keeps the
	// RealWindowsProbes default. Production injects
	// PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT (fail-closed on invalid values).
	DoctorProbeTimeout time.Duration
	// DoctorRequiredChecks 默认 StandardProbeSpecs 中全部 Required 项。
	DoctorRequiredChecks []string
	// AllowNetworkEgress 显式放开沙箱出站网络（sandbox.allow_network_egress）：
	// true 时不注册/不要求 network.outbound_denied 探针（该探针断言外连被拒，
	// 放开后必然 FAIL → doctor unhealthy → fail-closed）。默认 false 保持阻断。
	AllowNetworkEgress bool
	// DoctorListeners 注入监听/隧道配置（敏感端口告警）。
	DoctorListeners *doctor.PortConfig
	// DoctorCache 覆盖 doctor 结果缓存（生产默认 <DataRoot>/sandbox/doctor-cache.json，
	// 使热路径 EnsureFresh(ctx,false) 命中缓存，避免每任务 ~6s 全量探针）。
	DoctorCache doctor.CacheStore
	// DoctorRefreshInterval 后台 doctor 缓存续期周期；<=0（默认）禁用后台周期刷新，
	// 避免空闲时周期性执行真实 srt-win 探针（会触发终端安全软件派生不回收的水印进程）。
	// 显式设为 >0 时启动后台刷新，周期仅检查缓存有效性，缓存有效时不触发真实 srt-win 探针。
	DoctorRefreshInterval time.Duration
	// DoctorCacheTTL 可选：doctor 结果缓存 TTL；<=0 使用 doctor 默认值(5m)，
	// 上限 doctor.MaxCacheTTL(1h)。调大可减少任务热路径触发的真实 srt-win 探针频率。
	DoctorCacheTTL time.Duration
	// SandboxdProbe / SandboxdEnsure 控制面（sandboxd）自愈钩子（2026-12-31）：
	// Probe 轻量探测控制面管道可达性；Ensure 负责拉起本机 sandboxd 并等待就绪。
	// 两者均注入时生效（生产由 cmd/pieqi 注入；测试注入 fake）；nil 禁用自愈，
	// 保持原 fail-closed 语义。SandboxdWatchdogInterval<=0 用默认周期。
	SandboxdProbe            func(ctx context.Context) error
	SandboxdEnsure           func(ctx context.Context) error
	SandboxdWatchdogInterval time.Duration
	// DoctorAuditSink 覆盖 doctor 审计 sink（默认写 AuditStore）。
	DoctorAuditSink doctor.AuditSink
	// Provider 直接注入 fs-helper provider；否则用 ProviderFactory / ProviderBuilder / HelperExe 构造
	// （生产默认用 HelperExe + "fs-helper" 构造真实 fs-helper-backed SandboxFSProvider）。
	Provider        *SandboxFSProvider
	ProviderFactory func(ctx context.Context, rt *SandboxRuntime) (*SandboxFSProvider, error)
	ProviderBuilder func(ctx context.Context, rt *SandboxRuntime) (*SandboxFSProvider, error)
	HelperExe       string
	HelperArgs      []string
	HostEnv         []string
	Now             func() time.Time
	// SecretDenyPolicy 必填（任务启动自动物化时）：返回该任务的显式秘密 deny-read/deny-write 规格；
	// nil 时任务启动 fail-closed（sandbox_secret_policy_missing），不生成/物化 LeasePlan。
	SecretDenyPolicy func(task *model.Task) ([]sandbox.DenySpec, error)
	// LeaseWriteRoots 可选：自定义任务写入根；nil 默认 task.WorktreePath。
	LeaseWriteRoots func(task *model.Task) ([]string, error)
	// 沙箱 ACP Named Pipe 传输配置（3.2 前置：生产由 cmd/pieqi 从同一 env/当前令牌解析）。
	// 沙箱任务实际打开 ACP 传输时缺任一项或不合法即 fail-closed（绝不回退 LocalTransport）。
	TransportSrtWinPath string
	TransportUserSID    string
	TransportSandboxSID string
	TransportHolderPID  uint32
	// NewSandboxTransportFactory 测试接缝；nil 使用 pipe.NewSandboxFactory。
	NewSandboxTransportFactory func(pipe.SandboxConfig) transport.Factory
	// LeaseTTL / LeaseMaxUses 可选：自动生成租约的 TTL（整秒）/次数上限；默认 0。
	LeaseTTL     time.Duration
	LeaseMaxUses int
	// RepoSessionLockTimeout same-repo session lock wait limit (<=0 uses default 10m queue wait).
	RepoSessionLockTimeout time.Duration
	// AllowConcurrentRepo 个人开发并发模式：为 true 时跳过同仓单会话锁，
	// 允许同仓多个沙箱/非沙箱会话并行执行。
	AllowConcurrentRepo bool
	// SandboxIdleTTL idle sandbox resource destruction TTL (<=0 uses DefaultSandboxIdleTTL 15m,
	// aligned with ACP idle reaper / pieqi.acp.idle_timeout).
	SandboxIdleTTL time.Duration
	// SandboxCancelSettleTimeout cancel settle wait limit (<=0 uses DefaultSandboxCancelSettleTimeout 5s).
	SandboxCancelSettleTimeout time.Duration
	// ExtraCloser 可选：与 runtime 生命周期绑定的额外资源释放（如 doctor 独立 holder 进程）；
	// runtime.Close() 时调用且幂等。
	ExtraCloser func() error
	// Phase 2 预热租约池（feature flag 默认关闭）：PoolEnabled=true 且 PoolSize>0 才启用；
	// PoolRepo 必填（与 sandbox_leases 同一 SQLite 实例的 sandbox_pool_leases 仓库）；
	// PoolTTL<=0 使用 DefaultSandboxPoolTTL(10m)，建议小于 acp idle_timeout。
	PoolEnabled bool
	PoolSize    int
	PoolTTL     time.Duration
	PoolRepo    store.SandboxPoolRepo
}

// SandboxRuntime 已装配的沙箱运行时（持有 AuditStore/租约/Reaper/provider/doctor）。
type SandboxRuntime struct {
	logger                     *zap.Logger
	dataRoot                   string
	doctor                     *doctor.Doctor
	lastReport                 doctor.Report
	audit                      *sandbox.AuditStore
	auditSink                  sandbox.AuditSink
	leases                     *sandbox.PersistentLeaseManager
	attempts                   *sandbox.AttemptRegistry
	secrets                    *sandbox.SecretDenyManager
	apply                      *sandbox.LeaseApplyService
	reaper                     *sandbox.Reaper
	provider                   *SandboxFSProvider
	helperExe                  string
	helperArgs                 []string
	hostEnv                    []string
	secretDenyPolicy           func(task *model.Task) ([]sandbox.DenySpec, error)
	leaseWriteRoots            func(task *model.Task) ([]string, error)
	transportSrtWinPath        string
	transportUserSID           string
	transportSandboxSID        string
	transportHolderPID         uint32
	allowNetworkEgress         bool
	newSandboxTransportFactory func(pipe.SandboxConfig) transport.Factory
	leaseTTL                   time.Duration
	leaseMaxUses               int
	repoSessionLocks           *sandbox.RepoSessionLockSet
	repoSessionMu              sync.Mutex
	repoSessionHeld            map[string]*repoSessionHold
	repoSessionTO              time.Duration
	allowConcurrentRepo        bool
	idleTTL                    time.Duration
	cancelSettleTO             time.Duration
	idleReaperMu               sync.Mutex
	idleReaperStop             chan struct{}
	idleReaperWG               sync.WaitGroup
	doctorRefreshMu            sync.Mutex
	doctorRefreshStop          chan struct{}
	doctorRefreshWG            sync.WaitGroup
	doctorRefreshInterval      time.Duration
	// 控制面（sandboxd）自愈：probe/ensure 由 cmd/pieqi 注入，nil 表示禁用（测试默认）。
	sandboxdProbe            func(context.Context) error
	sandboxdEnsure           func(context.Context) error
	sandboxdWatchdogInterval time.Duration
	sandboxdNow              func() time.Time
	sandboxdHealCooldownDur  time.Duration
	sandboxdHealMu           sync.Mutex
	sandboxdLastHeal         time.Time
	sandboxdWatchdogMu       sync.Mutex
	sandboxdWatchdogStop     chan struct{}
	sandboxdWatchdogWG       sync.WaitGroup
	// Phase 2 预热租约池：nil = 未启用（flag 默认关闭）。
	pool        *PreparedLeasePool
	poolSize    int
	poolMu      sync.Mutex
	poolProv    *sandboxPoolProvisioner
	poolTR      *TaskRunner
	extraCloser func() error
	mu          sync.Mutex
	closed      bool
}

type repoSessionHold struct {
	taskID string
	lease  *sandbox.RepoSessionLock
}

// doctorAuditAdapter 把 sandboxd/doctor 的 AuditRecord 适配到 internal/sandbox.AuditSink（M2-12b）。
type doctorAuditAdapter struct {
	sink sandbox.AuditSink
}

func (a doctorAuditAdapter) WriteAudit(ctx context.Context, rec doctor.AuditRecord) error {
	if a.sink == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeAuditWriteFailed, Detail: "audit sink is nil"}
	}
	b, err := json.Marshal(rec.Payload)
	if err != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeAuditWriteFailed, Detail: "marshal doctor audit payload", Err: err}
	}
	var payload map[string]any
	if err := json.Unmarshal(b, &payload); err != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeAuditWriteFailed, Detail: "decode doctor audit payload", Err: err}
	}
	srec := sandbox.AuditRecord{
		EventID:         rec.EventID,
		Timestamp:       rec.TS,
		EventType:       rec.EventType,
		Source:          model.DenialSource(rec.DenialSource),
		SourceChannel:   rec.SourceChannel,
		Operation:       rec.Operation,
		Verdict:         rec.Verdict,
		ReasonCode:      rec.ReasonCode,
		Backend:         rec.Backend,
		ContractVersion: rec.ContractVersion,
		PolicyVersion:   rec.PolicyVersion,
		Payload:         payload,
	}
	if err := a.sink.Record(srec); err != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeAuditWriteFailed, Err: err}
	}
	return nil
}

func validateSandboxPrivateDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("private dir is required")
	}
	res, err := sandbox.ResolvePath(dir, sandbox.ResolveOptions{})
	if err != nil {
		return err
	}
	if res.IsReparse {
		return errors.New("reparse point/junction path rejected for sandbox private dir")
	}
	if st, err := os.Lstat(dir); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return errors.New("symlink rejected for sandbox private dir")
		}
		if !st.IsDir() {
			return errors.New("sandbox private dir path exists and is not a directory")
		}
	}
	return nil
}

func doctorReportFailureDetail(rep doctor.Report) string {
	if rep.Canceled {
		return "doctor canceled"
	}
	if len(rep.Checks) == 0 {
		return "doctor has no checks"
	}
	for _, c := range rep.Checks {
		if c.Required && c.Status != doctor.StatusPass {
			reason := c.ReasonCode
			if reason == "" {
				reason = "required_check_failed"
			}
			return fmt.Sprintf("required probe %s status=%s reason=%s", c.Name, c.Status, reason)
		}
	}
	for _, c := range rep.Checks {
		if c.Status != doctor.StatusPass {
			reason := c.ReasonCode
			if reason == "" {
				reason = "check_failed"
			}
			return fmt.Sprintf("probe %s status=%s reason=%s", c.Name, c.Status, reason)
		}
	}
	return "doctor health=" + rep.Health
}

// doctorFailureCode 区分「账户锁定」与其他 doctor 失败：锁定是瞬态
// （锁定持续时间后自动解锁），调度器应退避重试而非整批 fail-closed。
// 判据来自 doctor 源头对 token probe 错误文本的分类（token_probe_account_locked）。
func doctorFailureCode(rep doctor.Report) (string, string) {
	detail := doctorReportFailureDetail(rep)
	if strings.Contains(detail, "token_probe_account_locked") {
		return SandboxWiringCodeAccountLocked, detail
	}
	return SandboxWiringCodeDoctorUnhealthy, detail
}

func doctorReportHealthy(rep doctor.Report) bool {
	return !rep.Canceled && rep.Health == doctor.HealthHealthy && rep.Summary.Total > 0 && rep.Summary.RequiredFailed == 0
}

func defaultSandboxDoctorRequiredChecks() []string {
	var out []string
	for _, s := range doctor.StandardProbeSpecs() {
		if s.Required {
			out = append(out, s.Name)
		}
	}
	return out
}

// resolveSandboxDoctorRealProbeConfig 将生产装配配置映射为 doctor.RealWindowsProbes 输入。
// 缺失/非法配置 fail-closed（错误文本不拼接路径/pipe 原文），且不创建任何目录。
func resolveSandboxDoctorRealProbeConfig(opts SandboxWiringOptions) (doctor.RealProbeConfig, error) {
	dataRoot := strings.TrimSpace(opts.DataRoot)
	if dataRoot == "" {
		return doctor.RealProbeConfig{}, errors.New("data root required for real doctor probes")
	}
	tempRoot := filepath.Join(dataRoot, "sandbox", "doctor-tmp")
	if opts.DoctorRealProbeConfig != nil {
		cfg := *opts.DoctorRealProbeConfig
		cfg.FSHelperArgs = append([]string(nil), cfg.FSHelperArgs...)
		if cfg.Timeout <= 0 && opts.DoctorProbeTimeout > 0 {
			cfg.Timeout = opts.DoctorProbeTimeout
		}
		if strings.TrimSpace(cfg.TempRoot) == "" {
			cfg.TempRoot = tempRoot
		}
		return cfg, nil
	}
	pipeName := strings.TrimSpace(opts.DoctorControlPlanePipeName)
	if pipeName == "" {
		return doctor.RealProbeConfig{}, errors.New("doctor control plane pipe name is not configured (fail-closed)")
	}
	if err := controlpipe.ValidatePipeName(pipeName); err != nil {
		// 不回传 err 详情，避免把配置原值写入错误/日志。
		return doctor.RealProbeConfig{}, errors.New("doctor control plane pipe name is invalid (fail-closed)")
	}
	helperExe := strings.TrimSpace(opts.DoctorFSHelperExe)
	if helperExe == "" {
		return doctor.RealProbeConfig{}, errors.New("doctor fs-helper executable is not configured (fail-closed)")
	}
	if err := sandbox.ValidateExecutable(helperExe); err != nil {
		return doctor.RealProbeConfig{}, fmt.Errorf("doctor fs-helper executable is unavailable: %w", err)
	}
	tokenProbeExe := strings.TrimSpace(opts.DoctorTokenProbeExe)
	if tokenProbeExe == "" {
		// 复用同一个 pieqi 可执行文件（其含 sandbox-token-probe 子命令）。
		tokenProbeExe = helperExe
	}
	if err := sandbox.ValidateExecutable(tokenProbeExe); err != nil {
		return doctor.RealProbeConfig{}, fmt.Errorf("doctor token probe executable is unavailable: %w", err)
	}
	return doctor.RealProbeConfig{
		SrtWinPath:           strings.TrimSpace(opts.DoctorSrtWinPath),
		TempRoot:             tempRoot,
		HolderPID:            opts.DoctorHolderPID,
		SandboxSID:           strings.TrimSpace(opts.DoctorSandboxSID),
		FSHelperExe:          helperExe,
		FSHelperArgs:         append([]string(nil), opts.DoctorFSHelperArgs...),
		TokenProbeExe:        tokenProbeExe,
		ControlPlanePipeName: pipeName,
		Timeout:              opts.DoctorProbeTimeout,
		AllowNetworkEgress:   opts.AllowNetworkEgress,
	}, nil
}

func defaultSandboxDoctorProbes(ctx context.Context, opts SandboxWiringOptions) ([]doctor.Probe, error) {
	_ = ctx
	cfg, err := resolveSandboxDoctorRealProbeConfig(opts)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.TempRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create doctor temp root: %w", err)
	}
	return doctor.RealWindowsProbes(cfg)
}

func buildSandboxDoctor(ctx context.Context, opts SandboxWiringOptions, auditSink doctor.AuditSink) (*doctor.Doctor, error) {
	probes := opts.DoctorProbes
	var err error
	if probes == nil {
		if opts.DoctorProbeBuilder != nil {
			probes, err = opts.DoctorProbeBuilder(ctx, opts)
		} else {
			probes, err = defaultSandboxDoctorProbes(ctx, opts)
		}
		if err != nil {
			return nil, err
		}
	}
	reg := doctor.NewRegistry()
	for _, p := range probes {
		if p == nil {
			return nil, errors.New("nil doctor probe")
		}
		if err := reg.Register(p); err != nil {
			return nil, err
		}
	}
	required := opts.DoctorRequiredChecks
	if required == nil {
		required = defaultSandboxDoctorRequiredChecks()
		if opts.AllowNetworkEgress {
			// 出站网络已放开：network.outbound_denied 探针不注册，也不能留在
			// 必填清单里（否则 doctor 会以 probe_missing 判 unhealthy）。
			filtered := required[:0:0]
			for _, n := range required {
				if n != doctor.ProbeNetworkOutboundDenied {
					filtered = append(filtered, n)
				}
			}
			required = filtered
		}
	}
	cache := opts.DoctorCache
	// 仅生产真实探针路径默认挂文件缓存；注入 fake 探针的测试保持每次 live 重验语义。
	if cache == nil && opts.DoctorProbes == nil && opts.DoctorProbeBuilder == nil && strings.TrimSpace(opts.DataRoot) != "" {
		cache = doctor.NewFileCache(filepath.Join(opts.DataRoot, "sandbox", "doctor-cache.json"))
	}
	cfg := doctor.Config{
		Registry:            reg,
		AuditSink:           auditSink,
		Cache:               cache,
		Backend:             string(model.SandboxBackendSrtWin),
		PolicyVersion:       model.SandboxPolicyVersion,
		Listeners:           opts.DoctorListeners,
		CacheTTL:            opts.DoctorCacheTTL,
		RequiredChecks:      required,
		DefaultProbeTimeout: opts.DoctorProbeTimeout,
		Now:                 opts.Now,
	}
	return doctor.New(cfg)
}

// AssembleSandboxRuntime 按生产顺序装配沙箱运行时（fail-closed）。
// Enabled=false 时立即返回 (nil, nil)，不产生任何目录/DB/探针/Reaper 副作用。
func AssembleSandboxRuntime(ctx context.Context, opts SandboxWiringOptions) (*SandboxRuntime, error) {
	if !opts.Enabled {
		return nil, nil
	}
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	dataRoot := strings.TrimSpace(opts.DataRoot)
	if dataRoot == "" {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeAuditPathInvalid, Detail: "data root is required"}
	}
	auditDir := strings.TrimSpace(opts.AuditDir)
	if auditDir == "" {
		auditDir = filepath.Join(dataRoot, "sandbox", "audit")
	}
	// 先校验/解析 ACL 后端与默认 provider 可执行文件（失败时不创建审计目录/库，fail-closed 无副作用）。
	aclBackend := opts.ACLBackend
	if aclBackend == nil && opts.ACLBackendFactory != nil {
		b, berr := opts.ACLBackendFactory()
		if berr != nil {
			return nil, &SandboxWiringError{Code: SandboxWiringCodeACLBackendUnavailable, Detail: "sandbox acl backend is unavailable", Err: berr}
		}
		aclBackend = b
	}
	if aclBackend == nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeACLBackendUnavailable, Detail: "sandbox acl backend is not configured"}
	}
	if opts.Provider == nil && opts.ProviderFactory == nil && opts.ProviderBuilder == nil {
		if err := sandbox.ValidateExecutable(opts.HelperExe); err != nil {
			return nil, &SandboxWiringError{Code: SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider unavailable", Err: err}
		}
	}
	// 默认真实 doctor 探针配置在创建任何审计目录/临时目录前校验（fail-closed、无落盘副作用）；
	// 显式注入 DoctorProbes/DoctorProbeBuilder 的测试/自定义接缝跳过真实配置要求。
	if opts.DoctorProbes == nil && opts.DoctorProbeBuilder == nil {
		if _, cfgErr := resolveSandboxDoctorRealProbeConfig(opts); cfgErr != nil {
			return nil, &SandboxWiringError{
				Code:   SandboxWiringCodeDoctorConfigInvalid,
				Detail: "sandbox doctor real probe config invalid (fail-closed)",
				Err:    cfgErr,
			}
		}
	}
	if err := validateSandboxPrivateDir(auditDir); err != nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeAuditPathInvalid, Detail: "audit dir validation failed", Err: err}
	}
	opener := opts.AuditOpener
	if opener == nil {
		opener = sandbox.OpenAuditStore
	}
	audit, err := opener(sandbox.AuditStoreOptions{Dir: auditDir, Logger: logger})
	if err != nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeAuditOpenFailed, Detail: "open audit store", Err: err}
	}
	cleanupOnErr := func() {
		if audit != nil {
			_ = audit.Close()
		}
	}
	if opts.LeaseRepo == nil {
		cleanupOnErr()
		return nil, &SandboxWiringError{Code: SandboxWiringCodeLeaseStoreFailed, Detail: "sandbox_leases repository is unavailable"}
	}
	leases, err := sandbox.OpenPersistentLeaseManager(opts.LeaseRepo, opts.Now)
	if err != nil {
		cleanupOnErr()
		return nil, &SandboxWiringError{Code: SandboxWiringCodeLeaseStoreFailed, Detail: "open persistent lease manager", Err: err}
	}
	attempts := sandbox.NewAttemptRegistry()
	leases.SetAttemptRegistry(attempts)
	secrets := sandbox.NewSecretDenyManager(aclBackend)
	apply := sandbox.NewLeaseApplyService(leases, aclBackend)
	apply.Secrets = secrets
	apply.Attempts = attempts
	reaper := sandbox.NewReaper(aclBackend, leases)
	reaper.Secrets = secrets
	reaper.Attempts = attempts

	reconcileCtx := ctx
	if reconcileCtx == nil {
		reconcileCtx = context.Background()
	}
	reconcileReport, err := sandbox.ReconcileLeasesOnStartup(reconcileCtx, leases, attempts, reaper, opts.ActiveAttempts)
	if err != nil {
		cleanupOnErr()
		return nil, &SandboxWiringError{Code: SandboxWiringCodeReconcileFailed, Detail: "startup lease/attempt reconcile failed", Err: err}
	}
	// 2.4：重启孤儿对账同时清理孤儿 Attempt 的私有配置根（auth 副本等），避免残留。
	for _, id := range reconcileReport.OrphanAttempts {
		if rerr := sandbox.RemoveTaskPrivateRoot(dataRoot, id.TaskID, id.Attempt); rerr != nil {
			logger.Warn("sandbox orphan private root cleanup failed",
				zap.String("task", id.TaskID), zap.Int("attempt", id.Attempt), zap.Error(rerr))
		}
	}

	auditSink := opts.DoctorAuditSink
	if auditSink == nil {
		auditSink = doctorAuditAdapter{sink: audit}
	}
	doc, err := buildSandboxDoctor(reconcileCtx, opts, auditSink)
	if err != nil {
		cleanupOnErr()
		return nil, &SandboxWiringError{Code: SandboxWiringCodeDoctorInitFailed, Detail: "init doctor", Err: err}
	}
	rep, err := doc.EnsureFreshForStartup(reconcileCtx)
	if err != nil {
		cleanupOnErr()
		return nil, &SandboxWiringError{Code: SandboxWiringCodeDoctorFailed, Detail: "doctor startup check failed", Err: err}
	}
	if !doctorReportHealthy(rep) {
		cleanupOnErr()
		code, detail := doctorFailureCode(rep)
		return nil, &SandboxWiringError{Code: code, Detail: detail}
	}

	idleTTL := opts.SandboxIdleTTL
	if idleTTL <= 0 {
		idleTTL = DefaultSandboxIdleTTL
	}
	settleTO := opts.SandboxCancelSettleTimeout
	if settleTO <= 0 {
		settleTO = DefaultSandboxCancelSettleTimeout
	}
	rt := &SandboxRuntime{
		logger:                     logger,
		dataRoot:                   dataRoot,
		doctor:                     doc,
		lastReport:                 rep,
		audit:                      audit,
		auditSink:                  audit,
		leases:                     leases,
		attempts:                   attempts,
		secrets:                    secrets,
		apply:                      apply,
		reaper:                     reaper,
		helperExe:                  opts.HelperExe,
		helperArgs:                 append([]string(nil), opts.HelperArgs...),
		hostEnv:                    append([]string(nil), opts.HostEnv...),
		secretDenyPolicy:           opts.SecretDenyPolicy,
		leaseWriteRoots:            opts.LeaseWriteRoots,
		transportSrtWinPath:        opts.TransportSrtWinPath,
		transportUserSID:           opts.TransportUserSID,
		transportSandboxSID:        opts.TransportSandboxSID,
		transportHolderPID:         opts.TransportHolderPID,
		allowNetworkEgress:         opts.AllowNetworkEgress,
		newSandboxTransportFactory: opts.NewSandboxTransportFactory,
		leaseTTL:                   opts.LeaseTTL,
		leaseMaxUses:               opts.LeaseMaxUses,
		repoSessionLocks:           sandbox.NewRepoSessionLockSet(dataRoot),
		repoSessionHeld:            make(map[string]*repoSessionHold),
		repoSessionTO:              opts.RepoSessionLockTimeout,
		allowConcurrentRepo:        opts.AllowConcurrentRepo,
		idleTTL:                    idleTTL,
		cancelSettleTO:             settleTO,
		doctorRefreshInterval:      opts.DoctorRefreshInterval,
		sandboxdProbe:              opts.SandboxdProbe,
		sandboxdEnsure:             opts.SandboxdEnsure,
		sandboxdWatchdogInterval:   opts.SandboxdWatchdogInterval,
		sandboxdNow:                opts.Now,
		extraCloser:                opts.ExtraCloser,
	}
	if opts.PoolEnabled && opts.PoolSize > 0 {
		if opts.PoolRepo == nil {
			cleanupOnErr()
			return nil, &SandboxWiringError{Code: SandboxWiringCodeLeaseStoreFailed, Detail: "sandbox pool repository is unavailable"}
		}
		poolTTL := opts.PoolTTL
		if poolTTL <= 0 {
			poolTTL = DefaultSandboxPoolTTL
		}
		pool, perr := NewPreparedLeasePool(opts.PoolRepo, poolTTL, opts.Now)
		if perr != nil {
			cleanupOnErr()
			return nil, &SandboxWiringError{Code: SandboxWiringCodeLeaseStoreFailed, Detail: "open sandbox pool", Err: perr}
		}
		rt.pool = pool
		rt.poolSize = opts.PoolSize
	}
	if opts.Provider != nil {
		rt.provider = opts.Provider
	} else if opts.ProviderFactory != nil || opts.ProviderBuilder != nil {
		factory := opts.ProviderFactory
		if factory == nil {
			factory = opts.ProviderBuilder
		}
		p, perr := factory(reconcileCtx, rt)
		if perr != nil || p == nil {
			cleanupOnErr()
			if perr == nil {
				perr = errors.New("provider factory returned nil provider")
			}
			return nil, &SandboxWiringError{Code: SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider unavailable", Err: perr}
		}
		rt.provider = p
	} else {
		p, perr := rt.buildDefaultProvider()
		if perr != nil {
			cleanupOnErr()
			return nil, &SandboxWiringError{Code: SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider unavailable", Err: perr}
		}
		rt.provider = p
	}
	logger.Info("sandbox runtime assembled",
		zap.String("doctor_health", rep.Health),
		zap.Uint64("lease_revision", leases.CurrentRevision()),
		zap.Int("checks", rep.Summary.Total),
		zap.Duration("sandbox_idle_ttl", rt.idleTTL),
		zap.Bool("pool_enabled", rt.pool != nil),
		zap.Int("pool_size", rt.poolSize),
		zap.String("highest_warning", rep.HighestWarningSeverity))
	return rt, nil
}

func (rt *SandboxRuntime) buildDefaultProvider() (*SandboxFSProvider, error) {
	if rt == nil {
		return nil, errors.New("sandbox runtime is nil")
	}
	exe := strings.TrimSpace(rt.helperExe)
	if err := sandbox.ValidateExecutable(exe); err != nil {
		return nil, fmt.Errorf("fs-helper executable unavailable: %w", err)
	}
	return NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:  exe,
		HelperArgs: append([]string(nil), rt.helperArgs...),
		HostEnv:    append([]string(nil), rt.hostEnv...),
		PlanFor:    rt.PlanForTask,
		Attempts:   rt.attempts,
		BaseDir: func(task *model.Task) string {
			if task == nil {
				return ""
			}
			return task.WorktreePath
		},
		// 宿主声明的工作区路径可能整体落在 junction 之下（如被迁移的 profile /
		// 默认工作区 ~/.pieqi/workspace）：只授权 worktree/project 路径自身的 reparse
		// 祖先链（链接路径与真实目标双授）；工作区内部由 agent 新建的 junction 仍拒绝。
		AuthorizedReparsePaths: func(task *model.Task) []string {
			if task == nil {
				return nil
			}
			out := sandbox.AuthorizedReparseAncestors(task.WorktreePath)
			out = append(out, sandbox.AuthorizedReparseAncestors(task.ProjectPath)...)
			out = append(out, rt.codeBuddyAuthorizedReparsePaths(task)...)
			return out
		},
		Forbidden: func(task *model.Task) *sandbox.ForbiddenSet {
			if task == nil {
				return nil
			}
			return sandbox.NewWorktreeForbiddenSet(task.WorktreePath)
		},
		ReadRoots: func(task *model.Task) []string {
			if task == nil {
				return nil
			}
			roots, err := rt.taskReadRoots(task, false)
			if err != nil {
				return nil
			}
			return roots
		},
		SecretDenies: rt.secrets,
	}), nil
}

// Close 关闭沙箱运行时（provider helper、AuditStore；幂等）。
func (rt *SandboxRuntime) Close() error {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return nil
	}
	rt.closed = true
	provider := rt.provider
	audit := rt.audit
	extraCloser := rt.extraCloser
	rt.mu.Unlock()
	rt.stopDoctorCacheRefresher()
	rt.stopSandboxdWatchdog()
	rt.stopIdleReaper()
	rt.stopPoolProvisioner()
	rt.recyclePoolLeasesOnShutdown()
	rt.releaseAllRepoSessionLocks()
	if provider != nil {
		provider.Close()
	}
	var errs []error
	if audit != nil {
		if err := audit.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if extraCloser != nil {
		if err := extraCloser(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ReleaseAuditWriterLockForHandoff 自重启交接前释放审计库独占写者锁，让替代
// 实例能在本进程等待其报到期间打开审计库（见 sandbox.AuditStore 同名方法）。
func (rt *SandboxRuntime) ReleaseAuditWriterLockForHandoff() error {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	audit := rt.audit
	rt.mu.Unlock()
	if audit == nil {
		return nil
	}
	return audit.ReleaseWriterLockForHandoff()
}

// ReacquireAuditWriterLockAfterFailedHandoff 新实例未就绪、本进程回滚继续服务时
// 重新取得审计库独占写者锁。
func (rt *SandboxRuntime) ReacquireAuditWriterLockAfterFailedHandoff() error {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	audit := rt.audit
	rt.mu.Unlock()
	if audit == nil {
		return nil
	}
	return audit.ReacquireWriterLockAfterFailedHandoff()
}

// AuditHealth 返回审计库健康（异步丢弃/写失败计数）。
func (rt *SandboxRuntime) AuditHealth() sandbox.AuditHealth {
	if rt == nil || rt.audit == nil {
		return sandbox.AuditHealth{}
	}
	return rt.audit.Health()
}

// RunDoctorReport 复用现有 sandboxd doctor 跑一次实时报告（员工健康诊断用）。
// 运行期 doctor 调用后同样恢复已物化任务的读租约（与 selftest 一致）。
func (rt *SandboxRuntime) RunDoctorReport(ctx context.Context) (doctor.Report, error) {
	if rt == nil {
		return doctor.Report{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is nil"}
	}
	rt.mu.Lock()
	closed := rt.closed
	doc := rt.doctor
	rt.mu.Unlock()
	if closed || doc == nil {
		return doctor.Report{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is closed"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rep, runErr := doc.Run(ctx)
	restampErr := rt.restampReadGrantsAfterDoctor()
	if runErr != nil {
		return rep, errors.Join(runErr, restampErr)
	}
	return rep, restampErr
}

// DoctorSelfTestProvider 返回可注入 sandboxd controlpipe.Server.Config.SelfTestProvider 的
// doctor 报告适配器（仅构造，不启动/安装 daemon、不创建命名管道、不访问运行中服务）。
// 真实控制面宿主启动点（sandboxd daemon/M5-3 安装器）尚未接线；调用方显式注入后才生效，
// 未注入时 controlpipe 保持 selftest_unavailable fail-closed。runtime 为 nil/已关闭时
// provider 执行返回结构化错误（由 controlpipe 映射为通用 selftest_failed）。
func (rt *SandboxRuntime) DoctorSelfTestProvider() *doctoradapter.DoctorSelfTestProvider {
	runner := doctoradapter.DoctorRunnerFunc(func(ctx context.Context) (doctor.Report, error) {
		if rt == nil {
			return doctor.Report{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is nil"}
		}
		rt.mu.Lock()
		closed := rt.closed
		doc := rt.doctor
		rt.mu.Unlock()
		if closed || doc == nil {
			return doctor.Report{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is closed"}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		rep, runErr := doc.Run(ctx)
		// selftest 同样会触发探针 cleanupGrant（按 holder 清会话读授权），
		// 运行期 doctor 调用后必须恢复已物化任务的读租约。
		restampErr := rt.restampReadGrantsAfterDoctor()
		if runErr != nil {
			return rep, errors.Join(runErr, restampErr)
		}
		return rep, restampErr
	})
	return doctoradapter.NewDoctorSelfTestProvider(runner)
}

// AttachTaskRunner 把审计 sink、fs-helper provider、任务前 doctor 门与终态回收接到 runner。
func (rt *SandboxRuntime) AttachTaskRunner(tr *TaskRunner) {
	if rt == nil || tr == nil {
		return
	}
	tr.SetAuditSink(rt.audit)
	if rt.provider != nil {
		tr.SetSandboxFSProvider(rt.provider)
	}
	tr.SetSandboxPreStartGate(rt.EnsureTaskReady)
	tr.SetSandboxLeaseMaterialize(rt.MaterializeTaskLease)
	tr.SetSandboxTaskCleanup(rt.CleanupTask)
	tr.SetSandboxRepoSessionRelease(rt.ReleaseTaskRepoSessionLock)
	tr.ConfigureSandboxLifecycle(rt.idleTTL, rt.cancelSettleTO)
	tr.SetSandboxHasResources(rt.HasTaskResources)
	tr.SetSandboxAttemptRetired(rt.IsTaskAttemptRetired)
	tr.SetSandboxDataRoot(rt.dataRoot)
	tr.SetAllowConcurrentRepo(rt.allowConcurrentRepo)
	tr.sandboxHostEnv = append([]string(nil), rt.hostEnv...)
	// Phase 2：池认领/回收路径需要同仓会话锁与 CleanupLeaseArtifacts 的运行时句柄。
	tr.sandboxPoolMu.Lock()
	tr.sandboxRT = rt
	tr.sandboxPoolMu.Unlock()
	// 审批链沙箱判定（2026-12-22）：仅对沙箱任务注入 LeaseSandbox——租约内读写/命令
	// 直接放行（InLease→自动免卡），越界写判 OutOfLease 强制人工卡，获批后经
	// Applier（LeaseApplyService）扩租约并物化 ACL。非沙箱任务保持 NoSandbox 不变。
	tr.SetPermissionWireDecorator(func(task *model.Task, pw *PermissionWire) {
		if task != nil && pw != nil && task.IsSandbox() {
			if sb := rt.PermissionSandbox(); sb != nil {
				pw.SetSandbox(sb)
			}
		}
	})
	// 启动对账放到后台异步执行：旧实例遗留的终态 worktree 清理可能耗时数十秒，
	// 同步做会把监听就绪拖过 self-restart handoff 超时（2026-12-31）。
	tr.StartReconcileTerminalSandboxTasksOnStartup()
	rt.attachPoolRuntime(tr)
	rt.startIdleReaper(tr)
	// 后台周期 doctor 缓存刷新默认关闭（DoctorRefreshInterval<=0）：空闲时不再周期性
	// 执行真实 srt-win 探针，避免终端安全软件（SkyGuard）为每个存活的沙箱会话派生
	// 不回收的水印进程（EndpointWaterMark.exe）。仅在显式配置 >0 时启用。
	if rt.doctorRefreshInterval > 0 {
		rt.startDoctorCacheRefresher()
	}
	// 控制面自愈看门狗：SandboxdProbe/SandboxdEnsure 均注入时启动（生产默认启用）。
	rt.startSandboxdWatchdog()
}

// PermissionSandbox 返回审批链用的沙箱判定 backend：Manager=持久租约管理器，
// Applier=租约物化服务（OutOfLease 获批后扩租约并落 ACL）。
func (rt *SandboxRuntime) PermissionSandbox() sandbox.Sandbox {
	if rt == nil || rt.leases == nil {
		return nil
	}
	sb := sandbox.NewLeaseSandbox(rt.leases)
	if rt.apply != nil {
		sb.Applier = rt.apply
	}
	return sb
}

// AttachFeedbackStore 为 checkpoint/rewind 写入注入 fs-helper-backed provider。
func (rt *SandboxRuntime) AttachFeedbackStore(fs *FeedbackStore) {
	if rt == nil || fs == nil || rt.provider == nil {
		return
	}
	fs.SetSandboxFSProvider(rt.provider)
}

// AttachRequirementStore 为需求 worktree 管理面写入注入 fs-helper-backed provider。
func (rt *SandboxRuntime) AttachRequirementStore(rs *RequirementStore) {
	if rt == nil || rs == nil || rt.provider == nil {
		return
	}
	rs.SetSandboxFSProvider(rt.provider)
}

// SandboxLifecycleTimings returns the effective idle TTL and cancel settle timeout
// configured on this runtime (diagnostics/tests).
func (rt *SandboxRuntime) SandboxLifecycleTimings() (idleTTL, cancelSettleTimeout time.Duration) {
	if rt == nil {
		return 0, 0
	}
	return rt.idleTTL, rt.cancelSettleTO
}

// IsTaskAttemptRetired reports whether task's current attempt identity is retired
// (idle TTL/delete/env destroy, superseded Attempt+1, or restart orphan reconcile).
func (rt *SandboxRuntime) IsTaskAttemptRetired(task *model.Task) bool {
	if rt == nil || task == nil || !task.IsSandbox() || rt.attempts == nil {
		return false
	}
	id := sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, task.EffectiveAttempt())
	return rt.attempts.IsRetired(id)
}

// HasTaskResources reports whether the task currently has active lease or secret deny
// resources retained in this runtime (used for env-invalid destroy decisions).
func (rt *SandboxRuntime) HasTaskResources(task *model.Task) bool {
	if rt == nil || task == nil || !task.IsSandbox() {
		return false
	}
	if _, err := rt.PlanForTask(task); err == nil {
		return true
	}
	if rt.secrets != nil && rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, task.EffectiveAttempt())) {
		return true
	}
	// acquireRepoSessionLock 可能早于 lease 物化建立（如 worktree 创建失败/agent open
	// 前失败）：锁也是保留资源，必须让启动失败路径进入销毁以释放它。
	rt.repoSessionMu.Lock()
	for _, hold := range rt.repoSessionHeld {
		if hold != nil && hold.taskID == task.ID {
			rt.repoSessionMu.Unlock()
			return true
		}
	}
	rt.repoSessionMu.Unlock()
	return false
}

// startIdleReaper starts the background idle TTL sweeper for attached task runners
// (idempotent). Interval is idleTTL/3 (aligned with ACP idle reaper cadence).
func (rt *SandboxRuntime) startIdleReaper(tr *TaskRunner) {
	if rt == nil || tr == nil {
		return
	}
	ttl := rt.idleTTL
	if ttl <= 0 {
		ttl = DefaultSandboxIdleTTL
	}
	rt.idleReaperMu.Lock()
	if rt.idleReaperStop != nil {
		rt.idleReaperMu.Unlock()
		return
	}
	stop := make(chan struct{})
	rt.idleReaperStop = stop
	rt.idleReaperMu.Unlock()
	interval := ttl / 3
	if interval > 5*time.Minute {
		// D1：沙箱保留期可能很长（如 5 天），回收扫描 tick 封顶 5m，保证销毁延迟有界。
		interval = 5 * time.Minute
	}
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	rt.idleReaperWG.Add(1)
	go func() {
		defer rt.idleReaperWG.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-t.C:
				tr.ReapIdleSandboxTasks(now)
			}
		}
	}()
}

func (rt *SandboxRuntime) stopIdleReaper() {
	if rt == nil {
		return
	}
	rt.idleReaperMu.Lock()
	stop := rt.idleReaperStop
	rt.idleReaperStop = nil
	rt.idleReaperMu.Unlock()
	if stop != nil {
		close(stop)
	}
	rt.idleReaperWG.Wait()
}

// startDoctorCacheRefresher 按显式配置（DoctorRefreshInterval>0）后台续期 doctor 结果缓存。
// 默认不启动（见 TaskRunner 装配处）：实测每个存活超过 1~2 秒的 srt-win 沙箱会话都会被
// 终端安全软件派生一个不回收的水印进程，空闲期周期刷新会持续制造泄漏。
// 刷新失败只令缓存失效（下一个任务 live 重验、fail-closed），不在此处拒绝任务，
// 符合「过期不拒绝，但要避免过期」的口径。
func (rt *SandboxRuntime) startDoctorCacheRefresher() {
	if rt == nil || rt.doctor == nil {
		return
	}
	rt.doctorRefreshMu.Lock()
	if rt.doctorRefreshStop != nil {
		rt.doctorRefreshMu.Unlock()
		return
	}
	interval := rt.doctorRefreshInterval
	if interval <= 0 {
		interval = DefaultDoctorRefreshInterval
	}
	stop := make(chan struct{})
	rt.doctorRefreshStop = stop
	rt.doctorRefreshWG.Add(1)
	rt.doctorRefreshMu.Unlock()
	go func() {
		defer rt.doctorRefreshWG.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				rt.refreshDoctorCache()
			}
		}
	}()
}

func (rt *SandboxRuntime) refreshDoctorCache() {
	if rt == nil || rt.doctor == nil {
		return
	}
	rt.mu.Lock()
	closed := rt.closed
	rt.mu.Unlock()
	if closed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 非强制：缓存有效时只写审计、不跑真实探针；缓存过期/失效/指纹变化时
	// EnsureFresh 仍会自动 live 活探并失效缓存，fail-closed 语义不变。
	rep, docErr := rt.doctor.EnsureFresh(ctx, false)
	// doctor 探针 cleanupGrant 会执行 `srt-win acl revoke --holder-pid`，
	// 按 holder 全量清空会话级读授权；与 EnsureTaskReady 同口径，刷新后必须重授。
	// 缓存命中时本步为幂等重授，不引入额外安全副作用。
	restampErr := rt.restampReadGrantsAfterDoctor()
	rt.mu.Lock()
	rt.lastReport = rep
	rt.mu.Unlock()
	if docErr != nil || restampErr != nil || !doctorReportHealthy(rep) {
		if rt.logger != nil {
			rt.logger.Warn("doctor background cache refresh did not pass",
				zap.Error(errors.Join(docErr, restampErr)),
				zap.String("health", string(rep.Health)),
				zap.String("cache_status", rep.CacheStatus))
		}
		return
	}
	if rt.logger != nil {
		rt.logger.Debug("doctor background cache refreshed",
			zap.String("health", string(rep.Health)),
			zap.String("cache_status", rep.CacheStatus))
	}
}

func (rt *SandboxRuntime) stopDoctorCacheRefresher() {
	if rt == nil {
		return
	}
	rt.doctorRefreshMu.Lock()
	stop := rt.doctorRefreshStop
	rt.doctorRefreshStop = nil
	rt.doctorRefreshMu.Unlock()
	if stop != nil {
		close(stop)
	}
	rt.doctorRefreshWG.Wait()
}

// PlanForTask 返回任务当前 Attempt 的活跃 LeasePlan（按任务/Attempt/LogicalTaskID 过滤）。
func (rt *SandboxRuntime) PlanForTask(task *model.Task) (sandbox.LeasePlan, error) {
	if rt == nil {
		return sandbox.LeasePlan{}, &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is nil"}
	}
	if task == nil || !task.IsSandbox() {
		return sandbox.LeasePlan{}, errors.New("sandbox lease plan: task is not in sandbox mode")
	}
	plan := rt.leases.Plan()
	attempt := task.EffectiveAttempt()
	logical := task.EffectiveLogicalTaskID()
	out := sandbox.LeasePlan{Revision: plan.Revision}
	for _, g := range plan.Grants {
		if g.TaskID != task.ID || model.NormalizeAttempt(g.Attempt) != attempt {
			continue
		}
		if logical != "" {
			gtLogical := g.LogicalTaskID
			if strings.TrimSpace(gtLogical) == "" {
				gtLogical = g.TaskID
			}
			if gtLogical != logical {
				continue
			}
		}
		out.Grants = append(out.Grants, g)
	}
	if len(out.Grants) == 0 {
		return sandbox.LeasePlan{}, &SandboxWiringError{
			Code:   SandboxWiringCodeLeaseMissing,
			Detail: fmt.Sprintf("no active lease for task %s attempt %d", task.ID, attempt),
		}
	}
	return out, nil
}

func wrapLeasePlanError(err error) error {
	if err == nil {
		return nil
	}
	if code := sandbox.LeasePlanErrorCode(err); code != "" {
		return &SandboxWiringError{Code: code, Detail: "generate sandbox lease plan failed", Err: redactSandboxPolicyError(err)}
	}
	if code := sandbox.ReasonCode(err); code != "" {
		return &SandboxWiringError{Code: SandboxWiringCodeLeasePlanFailed, Detail: "generate sandbox lease plan failed [" + code + "]", Err: redactSandboxPolicyError(err)}
	}
	return &SandboxWiringError{Code: SandboxWiringCodeLeasePlanFailed, Detail: "generate sandbox lease plan failed", Err: redactSandboxPolicyError(err)}
}

func (rt *SandboxRuntime) leasePlanPolicy(specs []sandbox.DenySpec) sandbox.LeasePlanPolicy {
	var resolveOpts sandbox.ResolveOptions
	if rt.secrets != nil {
		resolveOpts = rt.secrets.ResolveOptions
	}
	fetched := append([]sandbox.DenySpec(nil), specs...)
	return sandbox.LeasePlanPolicy{
		WriteRoots: rt.leaseWriteRoots,
		// 显式只读租约：srt-sandbox 与宿主是不同安全主体，私有根内的只读副本
		// （auth/models/settings）必须由本 Attempt 的 read ACE 保证可读，不能依赖
		// dataRoot 父目录继承的偶然 ACL（C: 用户目录无继承读 ACE 直接失败；宽继承
		// 又会导致跨任务可读）。物化前预建私有根，使 srt-win acl grant read 的继承
		// ACE 能覆盖随后 BuildTaskEnv 拷贝出的文件。
		ReadRoots: func(task *model.Task) ([]string, error) {
			if task == nil || !task.IsSandbox() {
				return nil, nil
			}
			roots, err := rt.taskReadRoots(task, true)
			if err != nil {
				return nil, fmt.Errorf("prepare sandbox private root: %w", err)
			}
			return roots, nil
		},
		SharedPaths: func(task *model.Task) ([]string, error) {
			if task == nil || !task.IsSandbox() {
				return nil, nil
			}
			shared, err := rt.codeBuddySharedPaths(task)
			if err != nil {
				return nil, err
			}
			// 宿主级只读根（Go 模块缓存 / cursor CLI 目录）跨任务共享，租约里必须标
			// Shared 才能与并发的池预置/其他沙箱任务共存，否则撞 cross_attempt_root。
			shared = append(shared, rt.sharedReadRootsForLease(task)...)
			return shared, nil
		},
		Layout: func(task *model.Task) (sandbox.LayoutKind, error) {
			return sandboxTaskLayout(task, false)
		},
		SecretDenies: func(*model.Task) ([]sandbox.DenySpec, error) {
			return append([]sandbox.DenySpec(nil), fetched...), nil
		},
		ResolveOptions: resolveOpts,
		TTL:            rt.leaseTTL,
		MaxUses:        rt.leaseMaxUses,
		PolicyVersion:  model.SandboxPolicyVersion,
	}
}

func sandboxRepoSessionAttemptKey(task *model.Task) string {
	if task == nil {
		return ""
	}
	return fmt.Sprintf("%s#%d", task.ID, task.EffectiveAttempt())
}

// acquireRepoSessionLock takes the canonical git-common-dir same-repo lock
// before lease materialization. Re-entrant for the same task/attempt (returns
// false when already held); a different attempt/task queues and then fails
// closed with sandbox_repo_session_busy.
func (rt *SandboxRuntime) acquireRepoSessionLock(ctx context.Context, task *model.Task) (bool, error) {
	if rt == nil || task == nil || !task.IsSandbox() {
		return false, nil
	}
	if rt.allowConcurrentRepo {
		// 个人开发并发模式：不取同仓独占锁，多个沙箱/非沙箱会话可并行。
		return false, nil
	}
	key := sandboxRepoSessionAttemptKey(task)
	rt.repoSessionMu.Lock()
	if _, ok := rt.repoSessionHeld[key]; ok {
		rt.repoSessionMu.Unlock()
		return false, nil
	}
	locks := rt.repoSessionLocks
	timeout := rt.repoSessionTO
	rt.repoSessionMu.Unlock()
	if locks == nil {
		return false, &SandboxWiringError{Code: SandboxWiringCodeRepoSessionBusy, Detail: "sandbox repo session lock set is not configured"}
	}
	path := strings.TrimSpace(task.ProjectPath)
	if path == "" {
		path = strings.TrimSpace(task.WorktreePath)
	}
	if path == "" {
		return false, &SandboxWiringError{Code: SandboxWiringCodeRepoSessionBusy, Detail: "sandbox task has no path for repo session lock"}
	}
	lease, err := locks.Acquire(ctx, path, task.ID, timeout)
	if err != nil {
		code := sandbox.RepoSessionErrorCode(err)
		switch {
		case code != "":
		case errors.Is(err, context.Canceled):
			return false, &SandboxWiringError{Code: SandboxWiringCodeRepoSessionCanceled, Detail: "sandbox repo session lock wait canceled", Err: err}
		case errors.Is(err, context.DeadlineExceeded):
			return false, &SandboxWiringError{Code: SandboxWiringCodeRepoSessionTimeout, Detail: "sandbox repo session lock wait context deadline exceeded", Err: err}
		default:
			code = SandboxWiringCodeRepoSessionBusy
		}
		return false, &SandboxWiringError{Code: code, Detail: "acquire sandbox repo session lock failed", Err: err}
	}
	rt.repoSessionMu.Lock()
	if rt.repoSessionHeld == nil {
		rt.repoSessionHeld = make(map[string]*repoSessionHold)
	}
	if _, exists := rt.repoSessionHeld[key]; exists {
		rt.repoSessionMu.Unlock()
		_ = lease.Release()
		return false, nil
	}
	rt.repoSessionHeld[key] = &repoSessionHold{taskID: task.ID, lease: lease}
	rt.repoSessionMu.Unlock()
	return true, nil
}

// releaseRepoSessionLock releases the lock for this task/attempt (idempotent).
func (rt *SandboxRuntime) releaseRepoSessionLock(task *model.Task) {
	if rt == nil || task == nil {
		return
	}
	key := sandboxRepoSessionAttemptKey(task)
	rt.repoSessionMu.Lock()
	hold := rt.repoSessionHeld[key]
	delete(rt.repoSessionHeld, key)
	rt.repoSessionMu.Unlock()
	if hold != nil && hold.lease != nil {
		_ = hold.lease.Release()
	}
}

// ReleaseTaskRepoSessionLock releases all held same-repo locks belonging to
// taskID. Called on terminal state (idle retains resources for resume without
// blocking same-repo tasks) and after agent session process exit is confirmed so
// terminal cleanup (e.g. host git worktree remove) sees no active sandbox session.
func (rt *SandboxRuntime) ReleaseTaskRepoSessionLock(taskID string) {
	if rt == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	var leases []*sandbox.RepoSessionLock
	rt.repoSessionMu.Lock()
	for key, hold := range rt.repoSessionHeld {
		if hold != nil && hold.taskID == taskID {
			if hold.lease != nil {
				leases = append(leases, hold.lease)
			}
			delete(rt.repoSessionHeld, key)
		}
	}
	rt.repoSessionMu.Unlock()
	for _, lease := range leases {
		_ = lease.Release()
	}
}

func (rt *SandboxRuntime) releaseAllRepoSessionLocks() {
	if rt == nil {
		return
	}
	rt.repoSessionMu.Lock()
	held := rt.repoSessionHeld
	rt.repoSessionHeld = make(map[string]*repoSessionHold)
	rt.repoSessionMu.Unlock()
	for _, hold := range held {
		if hold != nil && hold.lease != nil {
			_ = hold.lease.Release()
		}
	}
}

// resolveTaskDenySpecs 组合显式 secret deny 策略与布局 deny overlay（确保占位存在），
// 供 LeasePlan 物化与沙箱 ACP 传输的 --deny-write/--deny-read 参数共用同一份规格。
func (rt *SandboxRuntime) resolveTaskDenySpecs(task *model.Task) ([]sandbox.DenySpec, error) {
	policy := rt.secretDenyPolicy
	if policy == nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeSecretPolicyMissing, Detail: "sandbox explicit secret deny policy is not configured"}
	}
	specs, err := policy(task)
	if err != nil {
		return nil, &SandboxWiringError{Code: SandboxWiringCodeSecretPolicyFailed, Detail: "resolve sandbox secret deny policy failed", Err: redactSandboxPolicyError(err)}
	}
	layout, err := sandboxTaskLayout(task, false)
	if err != nil {
		code := sandbox.LayoutCodeWorktreeRequired
		if le, ok := err.(*sandbox.LayoutError); ok && le.Code != "" {
			code = le.Code
		}
		return nil, &SandboxWiringError{Code: code, Detail: "sandbox task layout invalid", Err: err}
	}
	overlay, err := sandbox.OverlayForTask(task, layout)
	if err != nil {
		return nil, &SandboxWiringError{Code: sandbox.LayoutCodeWorktreeRequired, Detail: "resolve sandbox write overlay failed", Err: err}
	}
	applyOverlay := layout == sandbox.LayoutWorktree
	if !applyOverlay {
		root := task.ProjectPath
		if strings.TrimSpace(root) == "" {
			root = task.WorktreePath
		}
		if st, serr := os.Stat(filepath.Join(root, ".git")); serr == nil && st.IsDir() {
			applyOverlay = true
		}
	}
	if applyOverlay {
		if err := overlay.EnsurePlaceholders(); err != nil {
			return nil, &SandboxWiringError{Code: SandboxWiringCodeLeasePlanFailed, Detail: "ensure sandbox deny overlay placeholders failed", Err: err}
		}
		specs = append(specs, overlay.DenySpecs()...)
	}
	return append([]sandbox.DenySpec(nil), specs...), nil
}

// MaterializeTaskLease 在沙箱任务/新 Attempt 启动时自动生成并物化 LeasePlan（M5-6 auto-lease）：
//   - 已有该 (TaskID, Attempt) 活跃租约：不重新生成，仅幂等重放 secret deny + allow ACL 并校验 revision；
//   - 尚无租约：按 task/Attempt/worktree/写入范围/显式 secret deny 策略生成 LeasePlan，
//     经 LeaseApplyService.MaterializePlanWithSecrets 严格按「secret deny → allow ACL/lease」
//     顺序原子物化并持久化到 sandbox_leases（单 revision；失败不推进 revision、回滚部分资源）；
//   - 非沙箱任务 no-op（不触发任何沙箱逻辑）；缺 provider/backend/secret policy 结构化 fail-closed。
//
// 锁语义：成功后持有同仓单会话锁到任务终态（I6：同仓同一时刻只有一个执行中的沙箱会话）。
// 池预置阶段必须使用 MaterializePoolLease（短临界区，返回前释放锁），不得调用本函数。
func (rt *SandboxRuntime) MaterializeTaskLease(ctx context.Context, task *model.Task) (retErr error) {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if err := rt.validateLeaseMaterialize(task); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	newlyLocked, lerr := rt.acquireRepoSessionLock(ctx, task)
	if lerr != nil {
		return lerr
	}
	if newlyLocked {
		defer func() {
			if retErr != nil {
				rt.releaseRepoSessionLock(task)
			}
		}()
	}
	return rt.materializeTaskLeaseCore(ctx, task)
}

// MaterializePoolLease 池预置（Prepared Lease）的物化入口：与 MaterializeTaskLease 共用同一
// 物化核心（同一 fail-closed 语义），区别只在同仓会话锁的生命周期——只在物化短临界区持有，
// 返回前（成功或失败）立即释放，ready 待命态不持锁（I6：待命 Lease 不得持有同仓锁，否则
// 一个空闲 Lease 就堵死整个仓库）。仅限池预置使用；普通任务仍走 MaterializeTaskLease /
// EnsureTaskReady 把锁持有到终态。
func (rt *SandboxRuntime) MaterializePoolLease(ctx context.Context, task *model.Task) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if err := rt.validateLeaseMaterialize(task); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	newlyLocked, lerr := rt.acquireRepoSessionLock(ctx, task)
	if lerr != nil {
		return lerr
	}
	if newlyLocked {
		// 池预置：物化结束（无论成败）立即释放同仓锁，ready 态不持锁。
		defer rt.releaseRepoSessionLock(task)
	}
	return rt.materializeTaskLeaseCore(ctx, task)
}

// validateLeaseMaterialize 是物化前的无锁前置校验（不写任何状态/ACL）：运行时未关闭，
// 租约存储 / apply 服务 / secret 策略 / provider 已配置，且 provider 自检通过。
func (rt *SandboxRuntime) validateLeaseMaterialize(task *model.Task) error {
	rt.mu.Lock()
	closed := rt.closed
	provider := rt.provider
	apply := rt.apply
	leases := rt.leases
	secrets := rt.secrets
	policy := rt.secretDenyPolicy
	rt.mu.Unlock()
	if closed {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is closed"}
	}
	if leases == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeLeaseStoreFailed, Detail: "sandbox lease manager is not configured"}
	}
	if apply == nil || apply.Backend == nil || secrets == nil || secrets.Backend == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeACLBackendUnavailable, Detail: "sandbox acl/lease apply service is not configured"}
	}
	if provider == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider is not configured"}
	}
	if verr := provider.ValidateConfigured(task); verr != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider is not ready", Err: verr}
	}
	if policy == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeSecretPolicyMissing, Detail: "sandbox explicit secret deny policy is not configured"}
	}
	return nil
}

// materializeTaskLeaseCore 是 LeasePlan 物化本体（调用方已按其场景持有同仓会话锁：
// 普通任务持锁到终态，池预置只在物化期间持有）。顺序与失败语义：
//   - resolveTaskDenySpecs → 生成/补齐 layout deny overlay（写仓库元数据，须在锁内）；
//   - 已有活跃 plan：幂等重放 secret deny + 缺失 ACL（fastPath 时跳过）；
//   - 无 plan：PlanLeaseForTask + MaterializePlanWithSecrets 原子物化；
//   - ensureSharedRoots：仓库共享根（.git/objects 等）持久写授权，每仓一次；写仓库元数据，须在锁内。
func (rt *SandboxRuntime) materializeTaskLeaseCore(ctx context.Context, task *model.Task) error {
	rt.mu.Lock()
	apply := rt.apply
	secrets := rt.secrets
	rt.mu.Unlock()
	matStart := time.Now()
	specs, err := rt.resolveTaskDenySpecs(task)
	if err != nil {
		return err
	}
	if rt.logger != nil {
		rt.logger.Debug("sandbox MaterializeTaskLease: resolveDenySpecs", zap.Duration("elapsed", time.Since(matStart)), zap.Int("specs", len(specs)))
	}
	attempt := task.EffectiveAttempt()
	holder := sandbox.SecretHolder(task.ID, attempt)
	secretsMap := map[string][]sandbox.DenySpec{}
	if len(specs) > 0 || secrets != nil {
		// Always include the holder (even empty specs) so policy/spec shrink to empty
		// reconciles and releases stale secret deny targets instead of fast-pathing.
		secretsMap[holder] = append([]sandbox.DenySpec(nil), specs...)
	}
	if existing, perr := rt.PlanForTask(task); perr == nil {
		fastPath := apply.IsPlanMaterialized(existing)
		if fastPath {
			if secrets != nil {
				fastPath = secrets.HolderMatches(holder, secretsMap[holder]...)
			} else if len(secretsMap[holder]) > 0 {
				fastPath = false
			}
		}
		if !fastPath {
			step := time.Now()
			if _, aerr := apply.ApplyPlanWithSecrets(existing, secretsMap); aerr != nil {
				return &SandboxWiringError{Code: SandboxWiringCodeLeaseMaterialize, Detail: "materialize existing sandbox lease plan failed", Err: redactSandboxPolicyError(aerr)}
			}
			if rt.logger != nil {
				rt.logger.Debug("sandbox MaterializeTaskLease: applyExisting", zap.Duration("elapsed", time.Since(step)))
			}
		}
		step := time.Now()
		if err := rt.ensureSharedRoots(task); err != nil {
			return &SandboxWiringError{Code: SandboxWiringCodeLeaseMaterialize, Detail: "ensure sandbox shared roots failed", Err: err}
		}
		if rt.logger != nil {
			rt.logger.Debug("sandbox MaterializeTaskLease: ensureSharedRoots", zap.Duration("elapsed", time.Since(step)))
		}
		return nil
	} else if SandboxWiringErrorCode(perr) != SandboxWiringCodeLeaseMissing {
		return perr
	}
	step := time.Now()
	plan, _, gerr := sandbox.PlanLeaseForTask(task, rt.leasePlanPolicy(specs))
	if gerr != nil {
		return wrapLeasePlanError(gerr)
	}
	if _, merr := apply.MaterializePlanWithSecrets(plan, secretsMap); merr != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeLeaseMaterialize, Detail: "materialize sandbox lease plan failed", Err: redactSandboxPolicyError(merr)}
	}
	if rt.logger != nil {
		rt.logger.Debug("sandbox MaterializeTaskLease: planAndMaterialize", zap.Duration("elapsed", time.Since(step)))
	}
	step = time.Now()
	if err := rt.ensureSharedRoots(task); err != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeLeaseMaterialize, Detail: "ensure sandbox shared roots failed", Err: err}
	}
	if rt.logger != nil {
		rt.logger.Debug("sandbox MaterializeTaskLease: ensureSharedRoots", zap.Duration("elapsed", time.Since(step)))
	}
	return nil
}

// ensureSharedRoots persistently grants repo shared git roots once per repo
// (ledger under dataRoot). Shared roots are not part of task LeasePlan, not
// claimed by AttemptRegistry, and never forgotten by task cleanup.
func (rt *SandboxRuntime) ensureSharedRoots(task *model.Task) error {
	if rt == nil || task == nil || rt.apply == nil || rt.apply.Backend == nil {
		return nil
	}
	repo := strings.TrimSpace(task.ProjectPath)
	if repo == "" {
		return nil
	}
	if st, err := os.Stat(filepath.Join(repo, ".git")); err != nil || !st.IsDir() {
		return nil
	}
	ledger, err := sandbox.OpenSharedRootLedger(filepath.Join(rt.dataRoot, "sandbox", "shared_roots.json"))
	if err != nil {
		return err
	}
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return err
	}
	// 仓库可能整体位于 junction 之下：共享根用真实路径授权，与 transport --write-root 同源。
	absRepo = sandbox.CanonicalHostPath(absRepo)
	principal := "shared-root:" + strings.ToLower(filepath.Clean(absRepo))
	_, err = ledger.EnsureSharedRoots(context.Background(), rt.apply.Backend, absRepo, principal)
	return err
}

// restampReadGrantsAfterDoctor 在 doctor 探针完成后检查并恢复已物化读租约。
// doctor cleanupGrant 的 `srt-win acl revoke --holder-pid` 按 holder 清空所有会话级
// read claim（不只当前任务）；这里按 apply 服务已物化表检查全部读租约，仅重授后端
// 报告已缺失的（保留幂等快路径），保证当前任务与其他 idle 任务的私有根读授权都恢复；
// 失败 fail-closed。
func (rt *SandboxRuntime) restampReadGrantsAfterDoctor() error {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	apply := rt.apply
	rt.mu.Unlock()
	if apply == nil {
		return nil
	}
	if err := apply.RestampReadGrants(); err != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeReadRestampFailed, Detail: "restamp sandbox read grants after doctor failed", Err: redactSandboxPolicyError(err)}
	}
	return nil
}

// EnsureTaskReady 任务运行前重验 doctor（EnsureFreshForStartup）、激活 Attempt 身份并确保
// LeasePlan 已生成/物化（有 worktree 时立即物化；worktree 尚未创建时由 post-worktree 钩子物化）；
// 失败 fail-closed（不启动 agent、不弹卡、不写 hook settings、不降级非沙箱）。
// ensureDoctorFresh 在沙箱任务启动/池预置与池认领门禁前校验 doctor 新鲜度，并恢复被
// doctor 探针 cleanupGrant 抹掉的读租约。不获取同仓锁、不改租约/Attempt/ACL（除幂等
// restamp）。fail-closed：doc 调用失败、restamp 失败或报告不健康都返回错误。
//
// 新鲜度口径（用户 2026-12-25 拍板）：「过期不拒绝任务，但避免过期」——TTL 内命中缓存
// （生产后台每 2 分钟续期，TTL 5 分钟，正常不会过期）；若缓存失效/过期则此处按
// EnsureFresh(false) 的既定语义 live 重验（约 6s，不拒任务、不跳过安全门）。
func (rt *SandboxRuntime) ensureDoctorFresh(ctx context.Context) error {
	if rt == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is not assembled"}
	}
	rt.mu.Lock()
	closed := rt.closed
	doc := rt.doctor
	rt.mu.Unlock()
	if closed || doc == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is closed"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// 热路径用带 TTL 缓存的 EnsureFresh(ctx,false)：schema/fingerprint/版本/TTL/时钟回拨
	// 全量失效或任一失败都会实时重验并清缓存（fail-closed）；启动期仍由
	// EnsureFreshForStartup(force=true) 做一次全量探针。每任务强制 10 探针约 6s，
	// 超过沙箱启动 ≤1s 的硬指标，故热路径不再 force。
	// Doctor 探针 cleanupGrant 会执行 `srt-win acl revoke --holder-pid <holder>`，
	// 按 holder 全量清空会话级读授权（含其他 idle 任务的 OperationRead 租约）。
	// 无论 doctor 是否真的 live 执行，都在其后幂等重授已物化读租约（缓存命中时
	// RestampReadGrants 走内存 + DACL 检查快路径，不发 ACL 命令）。
	docStart := time.Now()
	rep, docErr := doc.EnsureFresh(ctx, false)
	if (docErr != nil || !doctorReportHealthy(rep)) && doctorReportControlPlaneDown(rep) && rt.sandboxdEnsure != nil {
		// 控制面（sandboxd）掉线导致 doctor 不健康：先尝试自愈拉起一次再复验，
		// 避免 sandboxd 被意外终止后每个沙箱任务都在启动前 fail-fast（2026-12-31）。
		// 自愈失败保持原 fail-closed 语义；不伪造探针结果。
		if rt.tryHealSandboxd(ctx) {
			rep, docErr = doc.EnsureFresh(ctx, false)
		}
	}
	docElapsed := time.Since(docStart)
	rt.mu.Lock()
	rt.lastReport = rep
	rt.mu.Unlock()
	restampStart := time.Now()
	restampErr := rt.restampReadGrantsAfterDoctor()
	restampElapsed := time.Since(restampStart)
	if rt.logger != nil {
		rt.logger.Debug("sandbox EnsureTaskReady: doctor",
			zap.Duration("doctor", docElapsed), zap.Duration("restamp", restampElapsed),
			zap.String("cache_status", rep.CacheStatus), zap.String("health", rep.Health))
	}
	if docErr != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeDoctorFailed, Detail: "doctor pre-task check failed", Err: errors.Join(docErr, restampErr)}
	}
	if restampErr != nil {
		return restampErr
	}
	if !doctorReportHealthy(rep) {
		code, detail := doctorFailureCode(rep)
		return &SandboxWiringError{Code: code, Detail: detail}
	}
	return nil
}

func (rt *SandboxRuntime) EnsureTaskReady(ctx context.Context, task *model.Task) (retErr error) {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if rt == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is not assembled"}
	}
	rt.mu.Lock()
	closed := rt.closed
	provider := rt.provider
	policy := rt.secretDenyPolicy
	rt.mu.Unlock()
	if closed || rt.doctor == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is closed"}
	}
	if err := rt.ensureDoctorFresh(ctx); err != nil {
		return err
	}
	// 2.3：在建 worktree/物化前先获取同仓单会话锁（第二会话在此排队，超时返回
	// sandbox_repo_session_busy；失败则在 Activate Attempt / 建 worktree 之前返回）。
	lockStart := time.Now()
	newlyLocked, lerr := rt.acquireRepoSessionLock(ctx, task)
	if rt.logger != nil {
		rt.logger.Debug("sandbox EnsureTaskReady: repoSessionLock", zap.Duration("elapsed", time.Since(lockStart)))
	}
	if lerr != nil {
		return lerr
	}
	if newlyLocked {
		defer func() {
			if retErr != nil {
				rt.releaseRepoSessionLock(task)
			}
		}()
	}
	activateStart := time.Now()
	id := sandbox.AttemptIdentity{
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		TaskID:        task.ID,
		Attempt:       task.EffectiveAttempt(),
	}.Normalize()
	if err := rt.attempts.Activate(id); err != nil {
		return &SandboxWiringError{Code: SandboxWiringCodeAttemptActivate, Detail: "activate attempt failed", Err: err}
	}
	if rt.logger != nil {
		rt.logger.Debug("sandbox EnsureTaskReady: activate", zap.Duration("elapsed", time.Since(activateStart)))
	}
	if provider == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider is not configured"}
	}
	if policy == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeSecretPolicyMissing, Detail: "sandbox explicit secret deny policy is not configured"}
	}
	if _, err := sandboxTaskLayout(task, true); err != nil {
		code := sandbox.LayoutCodeWorktreeRequired
		if le, ok := err.(*sandbox.LayoutError); ok && le.Code != "" {
			code = le.Code
		}
		return &SandboxWiringError{Code: code, Detail: "sandbox task layout precheck failed", Err: err}
	}
	if strings.TrimSpace(task.WorktreePath) != "" {
		matStart := time.Now()
		if err := rt.MaterializeTaskLease(ctx, task); err != nil {
			return err
		}
		if rt.logger != nil {
			rt.logger.Debug("sandbox EnsureTaskReady: materialize", zap.Duration("elapsed", time.Since(matStart)))
		}
	}
	return nil
}

// CleanupTask 任务结束/失败/取消时回收租约/ACL/秘密 holder/Attempt 身份/fs-helper；错误不吞。
func (rt *SandboxRuntime) CleanupTask(task *model.Task) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	if rt == nil {
		return &SandboxWiringError{Code: SandboxWiringCodeRuntimeClosed, Detail: "sandbox runtime is not assembled"}
	}
	attempt := task.EffectiveAttempt()
	defer rt.releaseRepoSessionLock(task)
	var errs []error
	if rt.provider != nil {
		rt.provider.CloseTask(task.ID)
	}
	hasLease := false
	for _, g := range rt.leases.Plan().Grants {
		if g.TaskID == task.ID && model.NormalizeAttempt(g.Attempt) == attempt {
			hasLease = true
			break
		}
	}
	if hasLease && rt.apply != nil {
		if _, err := rt.apply.RevokeTask(task.ID, attempt); err != nil {
			errs = append(errs, fmt.Errorf("revoke lease/ACL: %w", err))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if rt.reaper != nil {
		if _, err := rt.reaper.ReapAttempt(ctx, task.ID, attempt); err != nil {
			errs = append(errs, fmt.Errorf("reap acl/secret: %w", err))
		}
	}
	cancel()
	if rt.attempts != nil {
		rt.attempts.RetireByTask(task.ID, attempt)
	}
	if len(errs) > 0 {
		return &SandboxWiringError{Code: SandboxWiringCodeCleanupFailed, Detail: "sandbox task cleanup failed", Err: errors.Join(errs...)}
	}
	// M4-2 根回收只在全部资源确认回收后发生：revoke/ACL/reap/secret 任一步失败都保留根归属，
	// 跨 Attempt 根相交继续拒绝（fail-closed）。Attempt+1 继任者同 LogicalTaskID，仍被拒绝。
	if rt.attempts != nil {
		rt.attempts.MarkRootsReclaimed(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, attempt))
	}
	return nil
}

// ActiveSandboxAttempts 从任务库推导启动时仍活跃的沙箱 Attempt（running/waiting_input）。
func ActiveSandboxAttempts(store *TaskStore) []sandbox.ActiveAttempt {
	if store == nil {
		return nil
	}
	var out []sandbox.ActiveAttempt
	for _, t := range store.List() {
		if t == nil || !t.IsSandbox() {
			continue
		}
		if t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
			out = append(out, sandbox.ActiveAttempt{TaskID: t.ID, Attempt: t.EffectiveAttempt()})
		}
	}
	return out
}

// SandboxLeaseRepo 返回任务库底层实现的 sandbox_leases 持久化仓库（未实现返回 nil）。
// TaskStore.SandboxLeaseRepo 暴露底层 sandbox_leases 仓库（TaskStore.Backend 实现）。
// 同口径：Phase 2 预热池仓库从同一 SQLite 实例取得；旧 fake Store 未实现时返回 nil。
func (s *TaskStore) SandboxPoolRepo() store.SandboxPoolRepo {
	if s == nil {
		return nil
	}
	backend := s.Backend()
	if backend == nil {
		return nil
	}
	repo, _ := backend.(store.SandboxPoolRepo)
	return repo
}

func (s *TaskStore) SandboxLeaseRepo() store.SandboxLeaseRepo {
	if s == nil {
		return nil
	}
	repo, _ := s.Backend().(store.SandboxLeaseRepo)
	return repo
}
