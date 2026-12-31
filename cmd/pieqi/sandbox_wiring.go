package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pieqi/internal/config"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

// M5-6 生产 provider/ACL 接线环境变量（仅 sandbox.enabled=true 的启动装配读取）。
const (
	sandboxEnvUserSID            = "PIEQI_SANDBOX_USER_SID"
	sandboxEnvSrtWinPath         = "PIEQI_SANDBOX_SRTWIN_PATH"
	sandboxEnvSrtWinOverride     = "PIEQI_SANDBOX_SRTWIN_OVERRIDE"
	sandboxEnvFSHelperPath       = "PIEQI_SANDBOX_FSHELPER_PATH"
	sandboxEnvHolderPID          = "PIEQI_SANDBOX_HOLDER_PID"
	sandboxEnvDenyHolder         = "PIEQI_SANDBOX_DENY_HOLDER_PID"
	sandboxEnvControlPipe        = "PIEQI_SANDBOX_CONTROL_PIPE_NAME"
	sandboxEnvDoctorProbeTimeout = "PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT"

	// sandboxDefaultSrtWinPath 与 sandboxd/trust 的 legacy 默认路径及文档一致。
	sandboxDefaultSrtWinPath = sandbox.DefaultLegacySrtWinPath
)

// sandboxDoctorPortConfig 把当前监听/隧道配置注入 doctor 敏感端口告警分析（不 bind/dial/scan）。
func sandboxDoctorPortConfig(cfg *config.Config) *doctor.PortConfig {
	if cfg == nil {
		return nil
	}
	authMode := "loopback"
	if cfg.Auth.Access.Enabled {
		authMode = "cf_access"
	} else if strings.TrimSpace(cfg.Auth.Cloudflared.Mode) != "" {
		authMode = "token"
	}
	mode := strings.TrimSpace(cfg.Auth.Cloudflared.Mode)
	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	return &doctor.PortConfig{
		Listeners: []doctor.ListenerInfo{{
			Name:      "server",
			Kind:      "http",
			Address:   addr,
			Port:      cfg.Server.Port,
			Sensitive: true,
			AuthMode:  authMode,
		}},
		CloudTunnelEnabled: mode != "",
		CloudTunnelMode:    mode,
	}
}

// sandboxWiringDeps 生产沙箱装配的可注入依赖（Deps）：
//   - 生产默认全部构造真实类型（SrtWinACLBackend / fs-helper-backed SandboxFSProvider），
//     缺配置/格式非法/可执行不可用一律 fail-closed，绝不默认退回 fake；
//   - 测试可注入 fake CLI runner / ProviderFactory / ACLBackendFactory / fake doctor probes，
//     不执行真实 srt-win、不修改系统、不启动机器级服务。
type sandboxWiringDeps struct {
	Getenv                func(string) string
	CurrentUserSID        func() (string, error)
	ACLRunner             sandbox.ACLCommandRunner
	ACLBackendFactory     func() (sandbox.ACLBackend, error)
	TrustVerifier         sandbox.TrustVerifier
	SrtWinResolver        sandbox.SrtWinResolver
	SrtContractReader     sandbox.SrtRegistryReader
	SIDDiscoverer         func(srtWinPath string) (string, error)
	SIDProvider           func(srtWinPath string) (string, error)
	ProviderFactory       func(ctx context.Context, rt *core.SandboxRuntime) (*core.SandboxFSProvider, error)
	SecretPolicyBuilder   func(*config.Config, string) (func(*model.Task) ([]sandbox.DenySpec, error), error)
	DoctorProbes          []doctor.Probe
	DoctorProbeBuilder    func(ctx context.Context, opts core.SandboxWiringOptions) ([]doctor.Probe, error)
	DoctorRealProbeConfig *doctor.RealProbeConfig
	// DoctorHolderStarter 测试接缝：启动 doctor 独立 holder 进程，返回 (pid, closer, error)；
	// nil 时使用 `pieqi sandbox-holder` 真实子进程。
	DoctorHolderStarter func() (int, func(), error)
	// HostEnv 可选：宿主环境快照（默认 os.Environ()）；测试注入隔离 USERPROFILE/LOCALAPPDATA。
	HostEnv []string
	Now     func() time.Time
	// SandboxdProbe / SandboxdEnsure 控制面自愈测试接缝（nil 时真实环境用生产默认：
	// 按配置管道 Dial 探测 + 拉起同目录 sandboxd.exe）。
	SandboxdProbe  func(ctx context.Context) error
	SandboxdEnsure func(ctx context.Context) error
}

func defaultSandboxTrustVerifier() sandbox.TrustVerifier {
	return sandbox.SrtWinTrustVerifier{}
}

func defaultSandboxSIDDiscoverer(srtWinPath string) (string, error) {
	return sandbox.DiscoverSandboxSID(srtWinPath, 10*time.Second)
}

func defaultSandboxWiringDeps() sandboxWiringDeps {
	return sandboxWiringDeps{
		Getenv:         os.Getenv,
		CurrentUserSID: sandbox.CurrentUserSID,
		TrustVerifier:  defaultSandboxTrustVerifier(),
		SIDDiscoverer:  defaultSandboxSIDDiscoverer,
		Now:            time.Now,
	}
}

func sandboxWiringGetenv(deps sandboxWiringDeps, key string) string {
	if deps.Getenv != nil {
		return deps.Getenv(key)
	}
	return os.Getenv(key)
}

// sandboxIdleTTLEffective 返回沙箱空闲资源保留期：sandbox.idle_ttl>0 优先，
// 否则回退 pieqi.acp.idle_timeout（旧行为；<=0 时由 core 使用默认 15m）。
func sandboxIdleTTLEffective(cfg *config.Config) time.Duration {
	if cfg == nil {
		return 0
	}
	if cfg.Sandbox.IdleTTL > 0 {
		return cfg.Sandbox.IdleTTL
	}
	return cfg.Pieqi.ACP.IdleTimeout
}

func parseSandboxHolderPID(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errors.New("holder pid is empty")
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, errors.New("holder pid must be a positive integer")
	}
	return n, nil
}

func sandboxTrustFailureError(err error) error {
	code := sandbox.TrustErrorCode(err)
	if code == "" {
		code = "unverified"
	}
	return fmt.Errorf("srt-win trust verification failed (%s; fail-closed)", code)
}

func sandboxResolverFailureError(err error) error {
	code := sandbox.ResolverErrorCode(err)
	if code == "" {
		code = "srt_unresolved"
	}
	return fmt.Errorf("srt-win deployment resolution failed (%s; fail-closed)", code)
}

func sandboxSIDFailureCode(err error) string {
	if code := sandbox.SIDErrorCode(err); code != "" {
		return code
	}
	if code := sandbox.TrustErrorCode(err); code != "" {
		return code
	}
	return sandbox.SIDCodeDiscoveryFailed
}

// resolveSandboxUserSID 解析沙箱主体账户 SID：PIEQI_SANDBOX_USER_SID 显式优先
// （仍过共享宽泛主体拒绝校验）；未设置时从已安装的 srt-win（status）发现。
// 缺失/非法/发现失败一律 fail-closed，错误文本不含 SID/路径明文（不伪造 SID）。
//
// 无论是否显式配置 SID，首次执行 srt-win 前都必须先通过信任验证（路径/reparse/
// 句柄身份/SHA-256 允许清单/Owner+DACL）；验证失败时不得执行 srt-win status。
func resolveSandboxUserSID(getenv func(string) string, srtWinPath string, verifier sandbox.TrustVerifier, discoverer func(string) (string, error)) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if verifier == nil {
		verifier = defaultSandboxTrustVerifier()
	}
	if discoverer == nil {
		discoverer = defaultSandboxSIDDiscoverer
	}
	if _, err := verifier.Verify(srtWinPath); err != nil {
		return "", sandboxTrustFailureError(err)
	}
	return resolveSandboxUserSIDVerified(getenv, srtWinPath, discoverer)
}

// resolveSandboxUserSIDVerified 假定 srt-win 已经完成信任验证（统一 resolver
// 一次解析并校验），只做 SID 来源选择、共享宽泛主体校验与结构化失败码。
func resolveSandboxUserSIDVerified(getenv func(string) string, srtWinPath string, discoverer func(string) (string, error)) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if discoverer == nil {
		discoverer = defaultSandboxSIDDiscoverer
	}
	if sid := strings.TrimSpace(getenv(sandboxEnvUserSID)); sid != "" {
		if err := sandbox.ValidateSandboxSID(sid); err != nil {
			return "", fmt.Errorf("PIEQI_SANDBOX_USER_SID is invalid (%s; fail-closed)", sandboxSIDFailureCode(err))
		}
		return sid, nil
	}
	sid, err := discoverer(srtWinPath)
	if err != nil {
		return "", fmt.Errorf("sandbox user SID is unavailable (%s; fail-closed)", sandboxSIDFailureCode(err))
	}
	sid = strings.TrimSpace(sid)
	if err := sandbox.ValidateSandboxSID(sid); err != nil {
		return "", fmt.Errorf("discovered sandbox user SID is invalid (%s; fail-closed)", sandboxSIDFailureCode(err))
	}
	return sid, nil
}

func resolveDefaultSrtWinDeployment(getenv func(string) string, verifier sandbox.TrustVerifier, reader sandbox.SrtRegistryReader) (sandbox.ResolvedSrtWin, error) {
	if verifier == nil {
		verifier = defaultSandboxTrustVerifier()
	}
	resolver := sandbox.NewDefaultSrtWinResolver(sandbox.SrtWinResolverOptions{
		Getenv:        getenv,
		Registry:      reader,
		TrustVerifier: verifier,
	})
	return resolver.Resolve()
}

// overlayHostEnvFromGetenv 用注入的 Getenv（测试 mapGetenv/自定义）覆盖宿主路径类 env 键；
// 生产 Getenv=os.Getenv 与 os.Environ 同源，行为一致。空值不覆盖（保持机器真实值，避免误伤）。
func overlayHostEnvFromGetenv(hostEnv []string, getenv func(string) string) []string {
	if getenv == nil {
		return hostEnv
	}
	keys := map[string]string{
		"USERPROFILE":          getenv("USERPROFILE"),
		"HOME":                 getenv("HOME"),
		"LOCALAPPDATA":         getenv("LOCALAPPDATA"),
		"CODEBUDDY_CONFIG_DIR": getenv("CODEBUDDY_CONFIG_DIR"),
	}
	overridden := false
	for _, v := range keys {
		if strings.TrimSpace(v) != "" {
			overridden = true
			break
		}
	}
	if !overridden {
		return hostEnv
	}
	out := make([]string, 0, len(hostEnv)+len(keys))
	for _, kv := range hostEnv {
		if i := strings.IndexByte(kv, '='); i > 0 {
			k := strings.ToUpper(kv[:i])
			skip := false
			for want, v := range keys {
				if strings.TrimSpace(v) != "" && k == want {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range keys {
		if strings.TrimSpace(v) != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// productionSandboxACLBackend 构造生产 srt-win ACL adapter（默认依赖）。
func productionSandboxACLBackend() (sandbox.ACLBackend, error) {
	return productionSandboxACLBackendWith(os.Getenv, nil, os.Getpid(), nil, nil)
}

// productionSandboxACLBackendWithResolved 使用已统一解析并校验的部署结果构造
// 真实 *sandbox.SrtWinACLBackend（只构造，不执行命令）。
func productionSandboxACLBackendWithResolved(resolved sandbox.ResolvedSrtWin, getenv func(string) string, runner sandbox.ACLCommandRunner, defaultHolderPID int, sid string) (sandbox.ACLBackend, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	binary := strings.TrimSpace(resolved.Path)
	if err := sandbox.ValidateExecutable(binary); err != nil {
		return nil, errors.New("srt-win executable is unavailable (fail-closed)")
	}
	sid = strings.TrimSpace(sid)
	if err := sandbox.ValidateSandboxSID(sid); err != nil {
		return nil, fmt.Errorf("sandbox user SID is invalid (%s; fail-closed)", sandboxSIDFailureCode(err))
	}
	holderPID := defaultHolderPID
	if raw := strings.TrimSpace(getenv(sandboxEnvHolderPID)); raw != "" {
		p, err := parseSandboxHolderPID(raw)
		if err != nil {
			return nil, errors.New("PIEQI_SANDBOX_HOLDER_PID is invalid (fail-closed)")
		}
		holderPID = p
	}
	if holderPID <= 0 {
		return nil, errors.New("sandbox holder pid is invalid (fail-closed)")
	}
	denyHolderPID := holderPID
	if raw := strings.TrimSpace(getenv(sandboxEnvDenyHolder)); raw != "" {
		p, err := parseSandboxHolderPID(raw)
		if err != nil {
			return nil, errors.New("PIEQI_SANDBOX_DENY_HOLDER_PID is invalid (fail-closed)")
		}
		denyHolderPID = p
	}
	backend := sandbox.NewSrtWinACLBackend(binary, strconv.Itoa(holderPID), sid, runner)
	backend.DenyHolderPID = strconv.Itoa(denyHolderPID)
	return backend, nil
}

// productionSandboxACLBackendWith 兼容入口：先统一解析/校验 srt-win 部署
// （registry → legacy → fail-closed；env override 需显式开关），再解析 SID 并构造。
// 生产装配直接复用一次解析结果（见 assembleSandboxRuntimeForServerWithDeps）。
func productionSandboxACLBackendWith(getenv func(string) string, runner sandbox.ACLCommandRunner, defaultHolderPID int, verifier sandbox.TrustVerifier, discoverer func(string) (string, error)) (sandbox.ACLBackend, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	resolved, err := resolveDefaultSrtWinDeployment(getenv, verifier, nil)
	if err != nil {
		return nil, sandboxResolverFailureError(err)
	}
	sid, err := resolveSandboxUserSID(getenv, resolved.Path, verifier, discoverer)
	if err != nil {
		return nil, err
	}
	return productionSandboxACLBackendWithResolved(resolved, getenv, runner, defaultHolderPID, sid)
}

// resolveSandboxFSHelper 解析真实 fs-helper 可执行入口：
//   - PIEQI_SANDBOX_FSHELPER_PATH 显式覆盖入口（仍以 fs-helper 子命令参数启动，兼容 pieqi 二进制）；
//   - 缺省使用当前 pieqi 可执行文件（execPath）；
//   - 缺路径/不存在/非目录/不可执行 => fail-closed（错误不含路径明文）。
func resolveSandboxFSHelper(execPath string, getenv func(string) string) (string, []string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	exe := strings.TrimSpace(getenv(sandboxEnvFSHelperPath))
	if exe == "" {
		exe = strings.TrimSpace(execPath)
	}
	if exe == "" {
		return "", nil, errors.New("fs-helper executable path is missing (set PIEQI_SANDBOX_FSHELPER_PATH or run from pieqi executable; fail-closed)")
	}
	if err := sandbox.ValidateExecutable(exe); err != nil {
		return "", nil, fmt.Errorf("fs-helper executable unavailable: %w", err)
	}
	return exe, []string{"fs-helper"}, nil
}

// sandboxDoctorWiringConfig 是 cmd/pieqi 注入给 core 默认真实 doctor 探针构建器的输入映射。
type sandboxDoctorWiringConfig struct {
	FSHelperExe          string
	FSHelperArgs         []string
	TokenProbeExe        string
	ControlPlanePipeName string
	SrtWinPath           string
	SandboxSID           string
	SrtWinSource         sandbox.SrtWinSource
	HolderPID            int
	ProbeTimeout         time.Duration
}

// resolveSandboxControlPipeName 解析真实 controlplane.reachable 探针的本地 pipe 名：
// 环境变量 PIEQI_SANDBOX_CONTROL_PIPE_NAME 优先，否则 sandbox.control_plane_pipe；
// 默认空/非法一律 fail-closed（错误不含配置原值）。
func resolveSandboxControlPipeName(cfg *config.Config, getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	raw := strings.TrimSpace(getenv(sandboxEnvControlPipe))
	if raw == "" && cfg != nil {
		raw = strings.TrimSpace(cfg.Sandbox.ControlPlanePipeName)
	}
	if raw == "" {
		return "", errors.New("sandbox control plane pipe name is not configured (set sandbox.control_plane_pipe or PIEQI_SANDBOX_CONTROL_PIPE_NAME; fail-closed)")
	}
	if err := controlpipe.ValidatePipeName(raw); err != nil {
		return "", errors.New("sandbox control plane pipe name is invalid (fail-closed)")
	}
	return raw, nil
}

// resolveSandboxDoctorWiringConfig 把 provider/ACL 配置复用到真实 doctor 探针字段映射：
// fs-helper exe/args 来自 provider 解析结果；control plane pipe 来自配置/env；
// srt-win 路径/sandbox SID/holder PID 与 ACL/provider 使用同一来源。
func resolveSandboxDoctorWiringConfig(cfg *config.Config, getenv func(string) string, helperExe string, helperArgs []string, defaultHolderPID int, defaultTokenProbeExe string, verifier sandbox.TrustVerifier, discoverer func(string) (string, error)) (sandboxDoctorWiringConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	srtWin := strings.TrimSpace(getenv(sandboxEnvSrtWinPath))
	if srtWin == "" {
		srtWin = sandboxDefaultSrtWinPath
	}
	sid, sidErr := resolveSandboxUserSID(getenv, srtWin, verifier, discoverer)
	if sidErr != nil {
		return sandboxDoctorWiringConfig{}, sidErr
	}
	return resolveSandboxDoctorWiringConfigWith(cfg, getenv, helperExe, helperArgs, defaultHolderPID, defaultTokenProbeExe, srtWin, sid, "")
}

// resolveSandboxDoctorWiringConfigResolved 复用统一 resolver 一次解析并校验的
// srt-win 部署与 SID 结果，不再二次解析或访问注册表/执行 srt-win。
func resolveSandboxDoctorWiringConfigResolved(cfg *config.Config, getenv func(string) string, helperExe string, helperArgs []string, defaultHolderPID int, defaultTokenProbeExe string, resolved sandbox.ResolvedSrtWin, sid string) (sandboxDoctorWiringConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	return resolveSandboxDoctorWiringConfigWith(cfg, getenv, helperExe, helperArgs, defaultHolderPID, defaultTokenProbeExe, strings.TrimSpace(resolved.Path), strings.TrimSpace(sid), resolved.Source)
}

func resolveSandboxDoctorWiringConfigWith(cfg *config.Config, getenv func(string) string, helperExe string, helperArgs []string, defaultHolderPID int, defaultTokenProbeExe string, srtWin string, sid string, source sandbox.SrtWinSource) (sandboxDoctorWiringConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	holderPID := defaultHolderPID
	if raw := strings.TrimSpace(getenv(sandboxEnvHolderPID)); raw != "" {
		p, err := parseSandboxHolderPID(raw)
		if err != nil {
			return sandboxDoctorWiringConfig{}, errors.New("PIEQI_SANDBOX_HOLDER_PID is invalid (fail-closed)")
		}
		holderPID = p
	}
	probeTimeout := time.Duration(0)
	if raw := strings.TrimSpace(getenv(sandboxEnvDoctorProbeTimeout)); raw != "" {
		d, perr := time.ParseDuration(raw)
		if perr != nil || d <= 0 {
			return sandboxDoctorWiringConfig{}, errors.New("PIEQI_SANDBOX_DOCTOR_PROBE_TIMEOUT is invalid (fail-closed)")
		}
		probeTimeout = d
	}
	pipeName, err := resolveSandboxControlPipeName(cfg, getenv)
	if err != nil {
		return sandboxDoctorWiringConfig{}, err
	}
	tokenProbeExe := strings.TrimSpace(defaultTokenProbeExe)
	if tokenProbeExe == "" || sandbox.ValidateExecutable(tokenProbeExe) != nil {
		tokenProbeExe = strings.TrimSpace(helperExe)
	}
	if tokenProbeExe == "" || sandbox.ValidateExecutable(tokenProbeExe) != nil {
		return sandboxDoctorWiringConfig{}, errors.New("sandbox token probe executable is unavailable (fail-closed)")
	}
	return sandboxDoctorWiringConfig{
		FSHelperExe:          strings.TrimSpace(helperExe),
		FSHelperArgs:         append([]string(nil), helperArgs...),
		TokenProbeExe:        tokenProbeExe,
		ControlPlanePipeName: pipeName,
		SrtWinPath:           srtWin,
		SandboxSID:           sid,
		SrtWinSource:         source,
		HolderPID:            holderPID,
		ProbeTimeout:         probeTimeout,
	}, nil
}

// startSandboxDoctorHolder 启动/获取 doctor 探针的独立 holder 作用域，并强制其 PID
// 不为运行时 holder（否则 doctor 的 acl revoke --holder-pid 会清掉运行时读租约）。
// starter 为测试接缝；nil 时启动真实 `pieqi sandbox-holder` 子进程。
func startSandboxDoctorHolder(holderExe string, runtimeHolderPID int, starter func() (int, func(), error)) (int, func(), error) {
	var (
		pid    int
		closer func()
		err    error
	)
	if starter != nil {
		pid, closer, err = starter()
	} else {
		hp, serr := sandbox.StartHolderProcess(holderExe, "sandbox-holder")
		if serr != nil {
			err = serr
		} else {
			pid = hp.PID()
			closer = func() { _ = hp.Close() }
		}
	}
	if err != nil || pid <= 0 || pid == runtimeHolderPID {
		if closer != nil {
			closer()
		}
		if err == nil {
			err = errors.New("doctor holder pid is invalid or reuses runtime holder pid (fail-closed)")
		}
		return 0, nil, err
	}
	return pid, closer, nil
}

// canonicalSandboxWiringDataRoot 把宿主数据根解析为真实路径（跟随 junction/symlink）。
//
// 宿主数据根（默认 ~/.pieqi）可能被用户迁到别的盘并以 junction 挂回（本机即如此），
// 而沙箱路径策略拒绝未授权 reparse 祖先：audit 目录、doctor 临时根、任务私有根、
// lease 写根全部从 dataRoot 派生，不规范化就会在装配/租约物化时被
// unauthorized_reparse_point 拒绝。这里在装配入口一次规范化，让所有沙箱自有路径
// 落在真实路径上（宿主数据根本身由宿主配置，不是 agent 输入）。解析失败 fail-closed。
func canonicalSandboxWiringDataRoot(dataRoot string) (string, error) {
	root := strings.TrimSpace(dataRoot)
	if root == "" {
		return "", errors.New("sandbox data root is empty (fail-closed)")
	}
	// 注意：Go 的 filepath.EvalSymlinks 在 Windows 上不解析 junction（本机 ~/.pieqi 即
	// junction）；sandbox.ResolveHostRealPath 走句柄最终路径，junction/symlink 一并跟随。
	resolved, err := sandbox.ResolveHostRealPath(root)
	if err != nil {
		return "", errors.New("sandbox data root is not resolvable (fail-closed)")
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", errors.New("sandbox data root is not absolute (fail-closed)")
	}
	return filepath.Clean(abs), nil
}

// sandboxTaskLeaseWriteRoots 返回任务 LeasePlan 的写根：worktree（默认写根）+ 任务状态写根。
// CodeBuddy 任务的状态写根为宿主 ~/.codebuddy/projects/<当前项目 slug> + 私有 tmp（不授写私有配置）；
// 其他 agent 保持私有状态子目录行为。回调执行时宿主预建这些目录，使后续 LeasePlan 物化与
// 生产 TransportFactory 的 --write-root 自动覆盖它们。
func sandboxTaskLeaseWriteRoots(dataRoot string, hostEnvArg ...[]string) func(task *model.Task) ([]string, error) {
	var hostEnv []string
	if len(hostEnvArg) > 0 {
		hostEnv = hostEnvArg[0]
	}
	return func(task *model.Task) ([]string, error) {
		if task == nil {
			return nil, errors.New("sandbox lease write roots: task is nil")
		}
		stateRoots, err := sandbox.TaskStateWriteRootsForTask(dataRoot, hostEnv, task)
		if err != nil {
			return nil, err
		}
		roots := make([]string, 0, 1+len(stateRoots))
		roots = append(roots, strings.TrimSpace(task.WorktreePath))
		roots = append(roots, stateRoots...)
		return roots, nil
	}
}

// sandboxSecretPolicyBuilder 可注入（测试可替换）；生产默认为配置驱动构建器。
var sandboxSecretPolicyBuilder = core.BuildSandboxSecretDenyPolicy

// assembleSandboxRuntimeForServer 是 main 的生产装配入口；enabled=false 时直接返回 (nil, nil)，
// 不读 env、不建目录、不构造 provider/ACL、不调用工厂。
func assembleSandboxRuntimeForServer(ctx context.Context, cfg *config.Config, dataRoot string, logger *zap.Logger, store *core.TaskStore, execPath string) (*core.SandboxRuntime, error) {
	return assembleSandboxRuntimeForServerWithDeps(ctx, cfg, dataRoot, logger, store, execPath, defaultSandboxWiringDeps())
}

func assembleSandboxRuntimeForServerWithDeps(ctx context.Context, cfg *config.Config, dataRoot string, logger *zap.Logger, store *core.TaskStore, execPath string, deps sandboxWiringDeps) (*core.SandboxRuntime, error) {
	if cfg == nil || !cfg.Sandbox.Enabled {
		return nil, nil
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	if store == nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeLeaseStoreFailed, Detail: "task store is nil"}
	}
	canonicalRoot, rootErr := canonicalSandboxWiringDataRoot(dataRoot)
	if rootErr != nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeAuditPathInvalid, Detail: rootErr.Error()}
	}
	dataRoot = canonicalRoot
	getenv := deps.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	verifier := deps.TrustVerifier
	if verifier == nil {
		verifier = defaultSandboxTrustVerifier()
	}
	sidProvider := deps.SIDProvider
	if sidProvider == nil {
		sidProvider = deps.SIDDiscoverer
	}
	if sidProvider == nil {
		sidProvider = defaultSandboxSIDDiscoverer
	}
	resolver := deps.SrtWinResolver
	if resolver == nil {
		resolver = sandbox.NewDefaultSrtWinResolver(sandbox.SrtWinResolverOptions{
			Getenv:        getenv,
			Registry:      deps.SrtContractReader,
			TrustVerifier: verifier,
		})
	}
	// 统一解析一次并校验：registry → legacy → fail-closed；显式 override 仍需
	// 完整路径/信任/ACL 校验。结果同时传给 ACL backend / doctor / Transport。
	resolveDeployment := func() (sandbox.ResolvedSrtWin, string, error) {
		resolved, rerr := resolver.Resolve()
		if rerr != nil {
			return sandbox.ResolvedSrtWin{}, "", sandboxResolverFailureError(rerr)
		}
		logger.Info("sandbox srt-win resolved",
			zap.String("source", string(resolved.Source)),
			zap.String("version", resolved.Version))
		if resolved.Warning != "" {
			logger.Warn("sandbox srt-win resolution warning",
				zap.String("source", string(resolved.Source)),
				zap.String("warning", resolved.Warning))
		}
		sid, serr := resolveSandboxUserSIDVerified(getenv, resolved.Path, sidProvider)
		if serr != nil {
			return sandbox.ResolvedSrtWin{}, "", serr
		}
		return resolved, sid, nil
	}
	var resolvedSrt sandbox.ResolvedSrtWin
	var sandboxSID string
	var backend sandbox.ACLBackend
	var err error
	if deps.ACLBackendFactory != nil {
		backend, err = deps.ACLBackendFactory()
		if err != nil {
			return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeACLBackendUnavailable, Detail: "sandbox acl backend unavailable (fail-closed)", Err: err}
		}
	} else {
		resolvedSrt, sandboxSID, err = resolveDeployment()
		if err != nil {
			return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeACLBackendUnavailable, Detail: err.Error()}
		}
		backend, err = productionSandboxACLBackendWithResolved(resolvedSrt, getenv, deps.ACLRunner, os.Getpid(), sandboxSID)
		if err != nil {
			return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeACLBackendUnavailable, Detail: err.Error()}
		}
	}
	if backend == nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeACLBackendUnavailable, Detail: "sandbox acl backend unavailable (fail-closed)"}
	}
	if deps.ACLBackendFactory == nil && strings.TrimSpace(sandboxWiringGetenv(deps, sandboxEnvDenyHolder)) == "" {
		logger.Debug("sandbox deny holder will be wired to an independent long-lived holder process")
	}
	// M5-6 secret-policy：enabled=true 时必须从生产配置构造显式秘密 deny 策略并注入；
	// 配置缺失/空/非法返回结构化错误（fail-closed，不进入后续审计/doctor/租约装配）。
	policyBuilder := deps.SecretPolicyBuilder
	if policyBuilder == nil {
		policyBuilder = sandboxSecretPolicyBuilder
	}
	secretPolicy, err := policyBuilder(cfg, dataRoot)
	if err != nil {
		return nil, err
	}
	helperExe, helperArgs, err := resolveSandboxFSHelper(execPath, getenv)
	if err != nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeProviderUnavailable, Detail: "sandbox filesystem provider unavailable", Err: err}
	}
	if deps.ACLBackendFactory != nil {
		resolvedSrt, sandboxSID, err = resolveDeployment()
		if err != nil {
			return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeDoctorConfigInvalid, Detail: "sandbox doctor wiring config invalid (fail-closed)", Err: err}
		}
	}
	doctorCfg, err := resolveSandboxDoctorWiringConfigResolved(cfg, getenv, helperExe, helperArgs, os.Getpid(), execPath, resolvedSrt, sandboxSID)
	if err != nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeDoctorConfigInvalid, Detail: "sandbox doctor wiring config invalid (fail-closed)", Err: err}
	}
	// 3.2 前置：沙箱 ACP Named Pipe 传输需当前宿主用户 SID（pipe DACL 全权限 ACE）；
	// 取不到/格式非法即启动 fail-closed（绝不回退 LocalTransport）。
	userSIDFn := deps.CurrentUserSID
	if userSIDFn == nil {
		userSIDFn = sandbox.CurrentUserSID
	}
	userSID, uerr := userSIDFn()
	userSID = strings.TrimSpace(userSID)
	if uerr != nil || userSID == "" {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeTransportUnavailable, Detail: "sandbox host user SID unavailable (fail-closed)", Err: uerr}
	}
	if verr := sandbox.ValidateSandboxSID(userSID); verr != nil {
		return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeTransportUnavailable, Detail: "sandbox host user SID format is invalid (fail-closed)", Err: verr}
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	hostEnv := deps.HostEnv
	if hostEnv == nil {
		hostEnv = os.Environ()
	}
	hostEnv = overlayHostEnvFromGetenv(hostEnv, deps.Getenv)
	opts := core.SandboxWiringOptions{
		Enabled:                    true,
		DataRoot:                   dataRoot,
		Logger:                     logger,
		LeaseRepo:                  store.SandboxLeaseRepo(),
		ActiveAttempts:             core.ActiveSandboxAttempts(store),
		AuditDir:                   filepath.Join(dataRoot, "sandbox", "audit"),
		ACLBackend:                 backend,
		DoctorListeners:            sandboxDoctorPortConfig(cfg),
		DoctorFSHelperExe:          doctorCfg.FSHelperExe,
		DoctorFSHelperArgs:         doctorCfg.FSHelperArgs,
		DoctorTokenProbeExe:        doctorCfg.TokenProbeExe,
		DoctorControlPlanePipeName: doctorCfg.ControlPlanePipeName,
		DoctorSrtWinPath:           doctorCfg.SrtWinPath,
		DoctorSandboxSID:           doctorCfg.SandboxSID,
		DoctorHolderPID:            doctorCfg.HolderPID,
		DoctorProbeTimeout:         doctorCfg.ProbeTimeout,
		AllowNetworkEgress:         cfg.Sandbox.AllowNetworkEgress,
		AllowConcurrentRepo:        cfg.Sandbox.AllowConcurrentRepo,
		HelperExe:                  helperExe,
		HelperArgs:                 helperArgs,
		HostEnv:                    hostEnv,
		Now:                        nowFn,
		SecretDenyPolicy:           secretPolicy,
		// 写根 = 任务 worktree + 任务状态写根：CodeBuddy 授写宿主 ~/.codebuddy/projects/<slug>
		// （含 memory/）+ 私有 tmp；非 CodeBuddy 保持私有状态子目录。绝不授写整个私有根或宿主 ~/.codebuddy。
		LeaseWriteRoots: sandboxTaskLeaseWriteRoots(dataRoot, hostEnv),
		// 3.2 前置：沙箱 ACP Named Pipe 传输配置（srt-win 路径/SID/holder 与 ACL 后端同源）。
		TransportSrtWinPath: doctorCfg.SrtWinPath,
		TransportUserSID:    userSID,
		TransportSandboxSID: doctorCfg.SandboxSID,
		TransportHolderPID:  uint32(doctorCfg.HolderPID),
		// D1：沙箱空闲资源保留期独立于 ACP 进程空闲回收（pieqi.acp.idle_timeout）；
		// sandbox.idle_ttl<=0 时回退旧行为（与 ACP idle reaper 对齐）。
		SandboxIdleTTL: sandboxIdleTTLEffective(cfg),
		// Phase 2 预热租约池（feature flag 默认关闭；pool_enabled=true 且 pool_size>0 才启用）。
		PoolEnabled: cfg.Sandbox.PoolEnabled,
		PoolSize:    cfg.Sandbox.PoolSize,
		PoolTTL:     cfg.Sandbox.PoolTTL,
		PoolRepo:    store.SandboxPoolRepo(),
	}
	if v := strings.TrimSpace(sandboxWiringGetenv(deps, "PIEQI_SANDBOX_CANCEL_SETTLE_TIMEOUT")); v != "" {
		if d, perr := time.ParseDuration(v); perr == nil && d > 0 {
			opts.SandboxCancelSettleTimeout = d
		} else {
			logger.Warn("ignore invalid PIEQI_SANDBOX_CANCEL_SETTLE_TIMEOUT (duration required)",
				zap.String("value_len", strconv.Itoa(len(v))))
		}
	}
	if deps.ProviderFactory != nil {
		opts.ProviderFactory = deps.ProviderFactory
	}
	if deps.DoctorProbes != nil {
		opts.DoctorProbes = deps.DoctorProbes
	}
	if deps.DoctorProbeBuilder != nil {
		opts.DoctorProbeBuilder = deps.DoctorProbeBuilder
	}
	if deps.DoctorRealProbeConfig != nil {
		opts.DoctorRealProbeConfig = deps.DoctorRealProbeConfig
	}
	// D1/池化（2026-12-25）：deny stamp 必须使用独立长存活 holder。srt-win `acl restore`
	// 在 holder 仍有任何 grant 记录时拒绝（fail-closed）；若 deny 与 grant 复用主进程
	// holder，池预置/其他任务的 persistent grant 会让任务清理的 deny restore 失败。
	// 生产默认启动独立 `pieqi sandbox-holder` 子进程作为 deny holder（测试注入
	// ACLBackendFactory/ACLRunner 时不启动子进程）。
	var denyHolderCloser func()
	if sb, ok := backend.(*sandbox.SrtWinACLBackend); ok && deps.ACLBackendFactory == nil && deps.ACLRunner == nil {
		if strings.TrimSpace(sandboxWiringGetenv(deps, sandboxEnvDenyHolder)) == "" {
			holderExe := strings.TrimSpace(execPath)
			if holderExe == "" {
				holderExe = doctorCfg.TokenProbeExe
			}
			hp, herr := sandbox.StartHolderProcess(holderExe, "sandbox-holder")
			if herr != nil || hp == nil || hp.PID() <= 0 || hp.PID() == doctorCfg.HolderPID {
				if hp != nil {
					_ = hp.Close()
				}
				return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeDoctorConfigInvalid, Detail: "sandbox deny holder unavailable (fail-closed)", Err: herr}
			}
			sb.DenyHolderPID = strconv.Itoa(hp.PID())
			denyHolderCloser = func() { _ = hp.Close() }
			logger.Info("sandbox deny holder wired", zap.Int("pid", hp.PID()))
		}
	}
	// doctor 真实探针使用独立 holder 进程：srt-win `acl revoke --holder-pid` 按 holder
	// 全量释放会话读授权，若与运行时 ACL holder（主进程 pid）相同，每次 doctor 都会
	// 抹掉所有已物化任务的读租约（私有根 auth/models/settings 不可读）。仅对默认真实
	// 探针装配启动独立 holder；注入 fake probes/config 的测试不启动子进程。
	useRealDoctorProbes := deps.DoctorProbes == nil && deps.DoctorProbeBuilder == nil && deps.DoctorRealProbeConfig == nil
	// 控制面（sandboxd）自愈接线：测试可经 deps 注入 fake；真实环境（无 fake 探针/
	// fake ACL backend）按配置管道探测并在不可达时拉起同目录 sandboxd.exe。
	if deps.SandboxdProbe != nil || deps.SandboxdEnsure != nil {
		opts.SandboxdProbe = deps.SandboxdProbe
		opts.SandboxdEnsure = deps.SandboxdEnsure
		opts.SandboxdWatchdogInterval = core.DefaultSandboxdWatchdogInterval
	} else if useRealDoctorProbes && deps.ACLBackendFactory == nil && deps.ACLRunner == nil && strings.TrimSpace(doctorCfg.ControlPlanePipeName) != "" {
		opts.SandboxdProbe = newSandboxdControlPlaneProbe(doctorCfg.ControlPlanePipeName)
		opts.SandboxdEnsure = newSandboxdEnsurer(dataRoot, execPath, doctorCfg.ControlPlanePipeName, logger)
		opts.SandboxdWatchdogInterval = core.DefaultSandboxdWatchdogInterval
	}
	var holderCloser func()
	if useRealDoctorProbes {
		holderExe := strings.TrimSpace(execPath)
		if holderExe == "" {
			holderExe = doctorCfg.TokenProbeExe
		}
		holderPID, closer, herr := startSandboxDoctorHolder(holderExe, doctorCfg.HolderPID, deps.DoctorHolderStarter)
		if herr != nil {
			if denyHolderCloser != nil {
				denyHolderCloser()
			}
			return nil, &core.SandboxWiringError{Code: core.SandboxWiringCodeDoctorConfigInvalid, Detail: "sandbox doctor holder unavailable (fail-closed)", Err: herr}
		}
		holderCloser = closer
		opts.DoctorHolderPID = holderPID
		opts.ExtraCloser = func() error {
			if holderCloser != nil {
				holderCloser()
			}
			if denyHolderCloser != nil {
				denyHolderCloser()
			}
			return nil
		}
	} else if denyHolderCloser != nil {
		opts.ExtraCloser = func() error {
			denyHolderCloser()
			return nil
		}
	}
	rt, aerr := core.AssembleSandboxRuntime(ctx, opts)
	if aerr != nil {
		if holderCloser != nil {
			holderCloser()
		}
		if denyHolderCloser != nil {
			denyHolderCloser()
		}
		return nil, aerr
	}
	return rt, nil
}
