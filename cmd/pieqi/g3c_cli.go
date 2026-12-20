package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/config"
	"pieqi/internal/sandbox"
)

// M3-7 生产接线：`pieqi sandbox g3c diagnose` 是 sandbox.g3c_audit.enabled 的唯一生产消费方。
//   - enabled=false（默认）：不建目录、不打开审计库、不写任何记录（零副作用退出 0）；
//   - enabled=true：在显式隔离的 --data-root 下打开 AuditStore，做宿主只读观测 +
//     隔离探针文件的已知失败句柄打开 + 时间窗内 4656 Failure 计数，
//     经 G3CCoverageRecorder 写入一条 g3c_coverage 记录并回读 G3CCoverageStats 核对；
//   - 必须显式给 --data-root 与 --probe-dir（不默认读/写真实 ~/.pieqi）；
//   - 非阻断：记录失败只体现在 recorder/store Health，不改变系统审计策略/SACL（变更由提权 runbook 步骤完成）。
var g3cHostDiagnostic = sandbox.RunG3CHostDiagnostic

// g3cSyncAuditSink 让 g3c_coverage 在 CLI 诊断中同步落库（便于当场回读统计）。
// 故意不实现 AsyncAuditSink：G3CCoverageRecorder 走 sink.Record 同步路径。
type g3cSyncAuditSink struct {
	store *sandbox.AuditStore
}

func (s g3cSyncAuditSink) Record(rec sandbox.AuditRecord) error {
	return s.store.Record(rec)
}

type g3cDiagnoseOutput struct {
	Diagnose            bool                      `json:"diagnose"`
	Enabled             bool                      `json:"enabled"`
	AuditWritten        bool                      `json:"audit_written"`
	Status              string                    `json:"status,omitempty"`
	PolicyEnabled       bool                      `json:"policy_enabled"`
	SaclConfigured      bool                      `json:"sacl_configured"`
	Attempts            int                       `json:"attempts"`
	Observed4656Failure int                       `json:"observed_4656_failure"`
	ErrorCode           string                    `json:"error_code,omitempty"`
	SkipReason          string                    `json:"skip_reason,omitempty"`
	Recorded            bool                      `json:"recorded"`
	EventType           string                    `json:"event_type,omitempty"`
	CoverageVersion     string                    `json:"g3c_coverage_version,omitempty"`
	Stats               sandbox.G3CCoverageStats  `json:"stats"`
	RecorderHealth      sandbox.G3CCoverageHealth `json:"recorder_health"`
	StoreHealth         sandbox.AuditHealth       `json:"store_health"`
}

func runSandboxG3C(args []string, out, errOut io.Writer) int {
	if len(args) < 1 || args[0] != "diagnose" {
		fmt.Fprintln(errOut, "usage: pieqi sandbox g3c diagnose --config <isolated.yaml> --data-root <isolated-dir> --probe-dir <isolated-probe-dir> [--samples 3] [--settle 2s] [--task-id ID] [--json]")
		return 2
	}
	return sandboxG3CDiagnose(args[1:], out, errOut)
}

func sandboxG3CDiagnose(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("sandbox g3c diagnose", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", "", "config yaml path (default: PIEQI_CONFIG or config.yaml)")
	dataRoot := fs.String("data-root", "", "isolated data root (required; real ~/.pieqi is never used implicitly)")
	probeDir := fs.String("probe-dir", "", "isolated probe directory (required)")
	samples := fs.Int("samples", sandbox.G3CDefaultSamples, "known-failing handle-open attempts")
	settle := fs.Duration("settle", sandbox.G3CDefaultSettle, "wait after triggers before counting 4656 Failure")
	taskID := fs.String("task-id", "", "optional task id recorded on the g3c_coverage event")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	res := g3cDiagnoseOutput{Diagnose: true}

	cfgPath := strings.TrimSpace(*configPath)
	if cfgPath == "" {
		cfgPath = os.Getenv("PIEQI_CONFIG")
	}
	if cfgPath == "" {
		cfgPath = "config.yaml"
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(errOut, "load config failed (config path not echoed)")
		return 1
	}
	enabled := cfg != nil && cfg.Sandbox.G3CAudit.Enabled
	res.Enabled = enabled
	if !enabled {
		// 默认关闭：不打开审计库、不建任何目录、不写记录。
		res.AuditWritten = false
		res.EventType = sandbox.AuditEventTypeG3CCoverage
		res.CoverageVersion = sandbox.G3CCoverageVersion
		return writeG3CDiagnoseOutput(out, *asJSON, res, false)
	}

	root := strings.TrimSpace(*dataRoot)
	probe := strings.TrimSpace(*probeDir)
	if root == "" || probe == "" {
		fmt.Fprintln(errOut, "g3c_audit.enabled=true requires explicit --data-root and --probe-dir (isolated paths)")
		return 2
	}
	st, statErr := os.Lstat(root)
	if statErr != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintln(errOut, "invalid --data-root (must be an existing non-symlink directory)")
		return 2
	}
	auditDir := filepath.Join(root, "sandbox", "audit")
	store, err := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: auditDir})
	if err != nil {
		fmt.Fprintln(errOut, "open isolated audit store failed")
		return 1
	}

	recorder := sandbox.NewG3CCoverageRecorder(true, g3cSyncAuditSink{store: store}, nil)
	obs := g3cHostDiagnostic(context.Background(), sandbox.G3CDiagnosticOptions{
		ProbeDir: probe,
		Samples:  *samples,
		Settle:   *settle,
	})
	input := sandbox.ClassifyG3CCoverage(obs)
	input.TaskID = strings.TrimSpace(*taskID)
	input.Attempt = 1
	rec, recorded := recorder.Record(input)

	stats, statsErr := store.G3CCoverageStats(input.TaskID)
	recHealth := recorder.Health()
	storeHealth := store.Health()
	if closeErr := store.Close(); closeErr != nil && statsErr == nil {
		statsErr = closeErr
	}

	res.Status = string(input.Status)
	res.PolicyEnabled = obs.PolicyEnabled
	res.SaclConfigured = obs.SaclConfigured
	res.Attempts = obs.Attempts
	res.Observed4656Failure = obs.ObservedEvents
	res.ErrorCode = obs.ErrorCode
	res.SkipReason = input.SkipReason
	res.Recorded = recorded
	res.AuditWritten = recorded
	res.EventType = sandbox.AuditEventTypeG3CCoverage
	res.CoverageVersion = sandbox.G3CCoverageVersion
	res.Stats = stats
	res.RecorderHealth = recHealth
	res.StoreHealth = storeHealth
	if statsErr != nil {
		fmt.Fprintln(errOut, "g3c coverage stats query failed")
		return 1
	}
	_ = rec
	return writeG3CDiagnoseOutput(out, *asJSON, res, true)
}

func writeG3CDiagnoseOutput(out io.Writer, asJSON bool, res g3cDiagnoseOutput, withStats bool) int {
	if asJSON {
		b, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			fmt.Fprintln(out, err)
			return 1
		}
		_, _ = fmt.Fprintln(out, string(b))
		return 0
	}
	kv := func(k, v string) { _, _ = fmt.Fprintln(out, k+"="+v) }
	kv("G3C_DIAGNOSE", "1")
	kv("ENABLED", boolStr(res.Enabled))
	kv("AUDIT_WRITTEN", boolStr(res.AuditWritten))
	if !res.Enabled {
		kv("NOTE", "sandbox.g3c_audit.enabled is false; no diagnostic executed and no audit record written")
		return 0
	}
	kv("STATUS", res.Status)
	kv("POLICY_ENABLED", boolStr(res.PolicyEnabled))
	kv("SACL_CONFIGURED", boolStr(res.SaclConfigured))
	kv("ATTEMPTS", fmt.Sprintf("%d", res.Attempts))
	kv("OBSERVED_4656_FAILURE", fmt.Sprintf("%d", res.Observed4656Failure))
	if res.ErrorCode != "" {
		kv("ERROR_CODE", res.ErrorCode)
	}
	if res.SkipReason != "" {
		kv("SKIP_REASON", res.SkipReason)
	}
	kv("RECORDED", boolStr(res.Recorded))
	kv("EVENT_TYPE", res.EventType)
	kv("G3C_COVERAGE_VERSION", res.CoverageVersion)
	if withStats {
		kv("STATS_TOTAL", fmt.Sprintf("%d", res.Stats.Total))
		kv("STATS_COVERED", fmt.Sprintf("%d", res.Stats.Covered))
		kv("STATS_NOT_COVERED", fmt.Sprintf("%d", res.Stats.NotCovered))
		kv("STATS_SKIPPED", fmt.Sprintf("%d", res.Stats.Skipped))
		kv("STATS_ERROR", fmt.Sprintf("%d", res.Stats.Error))
		kv("STATS_SAMPLE_COUNT", fmt.Sprintf("%d", res.Stats.SampleCount))
		kv("STATS_COVERED_SAMPLE_COUNT", fmt.Sprintf("%d", res.Stats.CoveredSampleCount))
	}
	kv("RECORDER_HEALTH_FAILURES", fmt.Sprintf("%d", res.RecorderHealth.Failures))
	kv("RECORDER_HEALTH_DEGRADED", boolStr(res.RecorderHealth.Degraded))
	kv("STORE_HEALTH_DROPPED", fmt.Sprintf("%d", res.StoreHealth.Dropped))
	kv("STORE_HEALTH_WRITE_FAILURES", fmt.Sprintf("%d", res.StoreHealth.WriteFailures))
	return 0
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
