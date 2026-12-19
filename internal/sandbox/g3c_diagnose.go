package sandbox

import (
	"context"
	"os"
	"strings"
	"time"
)

// G3-C opt-in 覆盖率诊断（宿主侧执行 + 纯映射）。
//
// 边界（不可放宽，与 g3c_audit.go 一致）：
//   - 只读观测宿主事实（审计策略子类状态 / 目标 SACL 状态 / 时间窗内 4656 Failure 计数）
//     + 对隔离探针目录内探针文件发起「预期被拒」的写打开尝试；不修改审计策略/SACL/注册表/服务；
//   - 只统计 4656 Failure 事件条数（不读/不落原始事件内容，不落路径明文）；
//   - 4656 无法可靠归属到具体 TaskID/Attempt，窗口内可能混入其它进程的事件 →
//     结论只是 opt-in 诊断参考，不是权威 OS 拒绝事件，不替代 G3-A/G3-B1；
//   - 写入走 g3c_coverage 记录（denial_source=policy、g3c_authoritative_os=false），
//     永不伪造 windows_wfp_audit / windows_audit / network_proxy。

// G3-C 诊断错误短码（G3CDiagnosticObservation.ErrorCode / g3c_skip_reason）。
const (
	G3CErrorProbeUnavailable      = "host_probe_unavailable"
	G3CErrorProbeDirMissing       = "probe_dir_missing"
	G3CErrorProbeDirInvalid       = "probe_dir_invalid"
	G3CErrorPolicyQueryFailed     = "audit_policy_query_failed"
	G3CErrorSACLQueryFailed       = "sacl_query_failed"
	G3CErrorProbePrepareFailed    = "probe_prepare_failed"
	G3CErrorProbeNotDenied        = "probe_not_denied"
	G3CErrorSecurityLogUnreadable = "security_log_unreadable"
	G3CErrorDiagnosticCanceled    = "diagnostic_canceled"
	G3CSkipAuditPolicyDisabled    = "audit_policy_disabled"
	G3CSkipSACLNotConfigured      = "sacl_not_configured"
	G3CSkipNoProbeAttempted       = "no_probe_attempted"
)

const (
	G3CDefaultSamples   = 3
	G3CMaxSamples       = 50
	G3CDefaultSettle    = 2 * time.Second
	g3cTriggerClockSkew = time.Second
)

// G3CDiagnosticObservation 一次 G3-C 诊断的宿主观测事实（只含 bool/计数/短码，不含路径/原始事件）。
type G3CDiagnosticObservation struct {
	PolicyEnabled    bool
	SaclConfigured   bool
	Attempts         int
	ObservedEvents   int
	ErrorCode        string
	Probe            string
	AuditPolicy      string
	AuditSubcategory string
}

// G3CDiagnosticOptions 一次诊断参数。
type G3CDiagnosticOptions struct {
	ProbeDir         string
	Samples          int
	Settle           time.Duration
	Probe            string
	AuditPolicy      string
	AuditSubcategory string
}

// G3CHostProbe 宿主侧 G3-C 诊断原语（Windows 实现见 g3c_probe_windows.go；测试注入 fake）。
//   - PolicyFailureEnabled: 查询审计子类当前是否启用 Failure 审计（只读）；
//   - SACLFailureAuditConfigured: 只读查询目标对象 SACL 是否含 Failure 审计 ACE；
//   - PrepareProbeFile: 在隔离探针目录创建探针文件并设置预期被拒的写访问；
//   - TriggerDeniedOpen: 对探针文件发起一次写打开，预期 ERROR_ACCESS_DENIED（返回 nil 表示被拒）；
//   - Count4656Failure: 统计 [start,end] 窗口内 Security 日志 4656 Failure 事件条数（只计数）。
type G3CHostProbe interface {
	PolicyFailureEnabled(policy, subcategory string) (bool, error)
	SACLFailureAuditConfigured(path string) (bool, error)
	PrepareProbeFile(dir string) (probeFile string, cleanup func(), err error)
	TriggerDeniedOpen(probeFile string) error
	Count4656Failure(start, end time.Time) (int, error)
}

// ClassifyG3CCoverage 把宿主观测事实映射为 g3c_coverage 记录输入（纯函数）。
//
// 映射顺序与语义：
//   - 诊断错误 → error + skip_reason=错误短码；
//   - 审计策略未启用 Failure → skipped ("audit_policy_disabled")；
//   - SACL 无 Failure 审计 ACE（含未被继承到探针文件）→ skipped ("sacl_not_configured")；
//   - 未发起探针 → skipped ("no_probe_attempted")；
//   - 已触发但窗口内 0 条 4656 Failure → not_covered（sample=attempts, covered=0）；
//   - 窗口内观测到事件 → covered（covered=min(observed, attempts)，不超过 sample）。
func ClassifyG3CCoverage(obs G3CDiagnosticObservation) G3CCoverageInput {
	in := G3CCoverageInput{
		Probe:            obs.Probe,
		AuditPolicy:      obs.AuditPolicy,
		AuditSubcategory: obs.AuditSubcategory,
		PolicyEnabled:    obs.PolicyEnabled,
		SaclConfigured:   obs.SaclConfigured,
	}
	if code := sanitizeG3CCode(obs.ErrorCode, 80); code != "" {
		in.Status = G3CCoverageStatusError
		in.SkipReason = code
		return in
	}
	if !obs.PolicyEnabled {
		in.Status = G3CCoverageStatusSkipped
		in.SkipReason = G3CSkipAuditPolicyDisabled
		return in
	}
	if !obs.SaclConfigured {
		in.Status = G3CCoverageStatusSkipped
		in.SkipReason = G3CSkipSACLNotConfigured
		return in
	}
	if obs.Attempts <= 0 {
		in.Status = G3CCoverageStatusSkipped
		in.SkipReason = G3CSkipNoProbeAttempted
		return in
	}
	sample := obs.Attempts
	if sample > G3CMaxSamples {
		sample = G3CMaxSamples
	}
	covered := obs.ObservedEvents
	if covered < 0 {
		covered = 0
	}
	if covered > sample {
		covered = sample
	}
	in.SampleCount = sample
	in.CoveredCount = covered
	if covered > 0 {
		in.Status = G3CCoverageStatusCovered
	} else {
		in.Status = G3CCoverageStatusNotCovered
	}
	return in
}

// RunG3CHostDiagnostic 用真实宿主探针执行一次 G3-C 覆盖率诊断（只读 + 隔离探针文件写打开尝试）。
func RunG3CHostDiagnostic(ctx context.Context, opts G3CDiagnosticOptions) G3CDiagnosticObservation {
	return runG3CDiagnosticWith(ctx, newG3CHostProbe(), opts)
}

// runG3CDiagnosticWith 可注入 probe 的诊断主流程（单测用 fake）。
func runG3CDiagnosticWith(ctx context.Context, probe G3CHostProbe, opts G3CDiagnosticOptions) G3CDiagnosticObservation {
	obs := G3CDiagnosticObservation{
		Probe:            strings.TrimSpace(opts.Probe),
		AuditPolicy:      strings.TrimSpace(opts.AuditPolicy),
		AuditSubcategory: strings.TrimSpace(opts.AuditSubcategory),
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if probe == nil {
		obs.ErrorCode = G3CErrorProbeUnavailable
		return obs
	}
	if ctx.Err() != nil {
		obs.ErrorCode = G3CErrorDiagnosticCanceled
		return obs
	}
	dir := strings.TrimSpace(opts.ProbeDir)
	if dir == "" {
		obs.ErrorCode = G3CErrorProbeDirMissing
		return obs
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		obs.ErrorCode = G3CErrorProbeDirInvalid
		return obs
	}

	// 1) 审计策略是否启用 Failure（只读）。
	enabled, err := probe.PolicyFailureEnabled(obs.AuditPolicy, obs.AuditSubcategory)
	if err != nil {
		obs.ErrorCode = G3CErrorPolicyQueryFailed
		return obs
	}
	obs.PolicyEnabled = enabled

	// 2) 目标目录 SACL 是否配置 Failure 审计 ACE（只读）。
	sacl, err := probe.SACLFailureAuditConfigured(dir)
	if err != nil {
		if enabled {
			obs.ErrorCode = G3CErrorSACLQueryFailed
		}
		return obs
	}
	obs.SaclConfigured = sacl
	if !enabled || !sacl {
		return obs
	}

	// 3) 在隔离探针目录准备探针文件（预期被拒的写访问）。
	probeFile, cleanup, err := probe.PrepareProbeFile(dir)
	if err != nil {
		obs.ErrorCode = G3CErrorProbePrepareFailed
		return obs
	}
	if cleanup != nil {
		defer cleanup()
	}

	// 3.1) 探针文件必须真正继承到 Failure 审计 ACE，否则触发也不会产生 4656。
	fileSacl, err := probe.SACLFailureAuditConfigured(probeFile)
	if err != nil {
		obs.ErrorCode = G3CErrorSACLQueryFailed
		return obs
	}
	if !fileSacl {
		obs.SaclConfigured = false
		return obs
	}

	// 4) 发起已知失败句柄打开尝试（每次都应被拒）。
	samples := opts.Samples
	if samples <= 0 {
		samples = G3CDefaultSamples
	}
	if samples > G3CMaxSamples {
		samples = G3CMaxSamples
	}
	start := time.Now().UTC().Add(-g3cTriggerClockSkew)
	for i := 0; i < samples; i++ {
		if ctx.Err() != nil {
			obs.ErrorCode = G3CErrorDiagnosticCanceled
			return obs
		}
		obs.Attempts++
		if err := probe.TriggerDeniedOpen(probeFile); err != nil {
			obs.ErrorCode = G3CErrorProbeNotDenied
			return obs
		}
	}

	// 5) 等待审计子系统落盘后只计数窗口内 4656 Failure。
	if err := g3cSleep(ctx, opts.Settle); err != nil {
		obs.ErrorCode = G3CErrorDiagnosticCanceled
		return obs
	}
	end := time.Now().UTC()
	count, err := probe.Count4656Failure(start, end)
	if err != nil {
		obs.ErrorCode = G3CErrorSecurityLogUnreadable
		return obs
	}
	obs.ObservedEvents = count
	return obs
}

func g3cSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
