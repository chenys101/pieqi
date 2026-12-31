package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
)

// selfHealFakeProbes 构造 fake 探针：down=true 时 controlplane.reachable 失败
// （reason=controlplane_timeout，等价 sandboxd 进程消失），其余探针恒 pass。
func selfHealFakeProbes(down *atomic.Bool) []doctor.Probe {
	specs := doctor.StandardProbeSpecs()
	out := make([]doctor.Probe, 0, len(specs))
	for _, spec := range specs {
		s := spec
		out = append(out, doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
			if s.Name == doctor.ProbeControlPlaneReachable && down != nil && down.Load() {
				return doctor.Outcome{
					Status:     doctor.StatusFail,
					ReasonCode: "controlplane_timeout",
					Evidence:   "control-plane pipe dial timed out",
				}
			}
			return doctor.Outcome{
				Status: doctor.StatusPass, Evidence: "fake pass",
				DenialSource: s.DenialSource,
				Samples:      []doctor.SampleSummary{{Name: s.Name, Expected: "ok", Observed: "ok", Count: 1, OK: true}},
			}
		}))
	}
	return out
}

// 控制面掉线时（doctor controlplane_timeout），任务启动前的 doctor 校验应自动拉起
// sandboxd 并复验通过，而不是直接把任务 fail-fast（2026-12-31 事故）。
func TestSandboxdSelfHeal_DoctorControlPlaneDownHealsAndRetries(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	down := &atomic.Bool{}
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), selfHealFakeProbes(down)))
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()

	var ensureCalls atomic.Int32
	rt.sandboxdEnsure = func(ctx context.Context) error {
		ensureCalls.Add(1)
		down.Store(false) // 模拟 sandboxd 被拉起后管道恢复可达
		return nil
	}
	down.Store(true)

	if err := rt.ensureDoctorFresh(context.Background()); err != nil {
		t.Fatalf("ensureDoctorFresh after self-heal should pass, got %v", err)
	}
	if got := ensureCalls.Load(); got != 1 {
		t.Fatalf("sandboxd self-heal ensure calls=%d want 1", got)
	}
}

// 自愈拉起失败时必须保持 fail-closed：仍返回 doctor_unhealthy（含 controlplane 失败原因）。
func TestSandboxdSelfHeal_EnsureFailureKeepsFailClosed(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	down := &atomic.Bool{}
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), selfHealFakeProbes(down)))
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()

	var ensureCalls atomic.Int32
	rt.sandboxdEnsure = func(ctx context.Context) error {
		ensureCalls.Add(1)
		return errors.New("sandboxd binary missing")
	}
	down.Store(true)

	err = rt.ensureDoctorFresh(context.Background())
	if err == nil {
		t.Fatal("ensureDoctorFresh must stay fail-closed when self-heal fails")
	}
	if code := SandboxWiringErrorCode(err); code != SandboxWiringCodeDoctorUnhealthy {
		t.Fatalf("code=%q want %q", code, SandboxWiringCodeDoctorUnhealthy)
	}
	if !strings.Contains(err.Error(), doctor.ProbeControlPlaneReachable) {
		t.Fatalf("error must name failed probe: %v", err)
	}
	if got := ensureCalls.Load(); got != 1 {
		t.Fatalf("sandboxd self-heal ensure calls=%d want 1", got)
	}
}

// 两次拉起尝试之间有冷却，避免故障窗口内每任务反复拉进程。
func TestSandboxdSelfHeal_CooldownPreventsStorm(t *testing.T) {
	rt := &SandboxRuntime{}
	fakeNow := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	rt.sandboxdNow = func() time.Time { return fakeNow }
	var ensureCalls atomic.Int32
	rt.sandboxdEnsure = func(ctx context.Context) error {
		ensureCalls.Add(1)
		return errors.New("boom")
	}

	if rt.tryHealSandboxd(context.Background()) {
		t.Fatal("first heal attempt must fail (ensure returns error)")
	}
	fakeNow = fakeNow.Add(3 * time.Second) // 仍在冷却内
	if rt.tryHealSandboxd(context.Background()) {
		t.Fatal("heal within cooldown must be skipped")
	}
	if got := ensureCalls.Load(); got != 1 {
		t.Fatalf("ensure calls within cooldown=%d want 1", got)
	}
	fakeNow = fakeNow.Add(defaultSandboxdHealCooldown)
	if rt.tryHealSandboxd(context.Background()) {
		t.Fatal("heal after cooldown must still fail (ensure returns error)")
	}
	if got := ensureCalls.Load(); got != 2 {
		t.Fatalf("ensure calls after cooldown=%d want 2", got)
	}
}

// 看门狗周期探测：不可达时拉起并复探；恢复后不再触发拉起。
func TestSandboxdSelfHeal_WatchdogTick(t *testing.T) {
	rt := &SandboxRuntime{}
	var down atomic.Bool
	down.Store(true)
	rt.sandboxdProbe = func(ctx context.Context) error {
		if down.Load() {
			return errors.New("control plane unreachable")
		}
		return nil
	}
	var ensureCalls atomic.Int32
	rt.sandboxdEnsure = func(ctx context.Context) error {
		ensureCalls.Add(1)
		down.Store(false)
		return nil
	}

	rt.sandboxdWatchdogTick()
	if got := ensureCalls.Load(); got != 1 {
		t.Fatalf("watchdog tick ensure calls=%d want 1", got)
	}
	if down.Load() {
		t.Fatal("ensure should have restored control plane")
	}
	// 已恢复：后续 tick 不再拉起。
	rt.sandboxdWatchdogTick()
	if got := ensureCalls.Load(); got != 1 {
		t.Fatalf("healthy tick must not ensure, calls=%d want 1", got)
	}
}

// 看门狗启停：启动后按周期探测并可在 Close/stop 时优雅退出（不泄漏 goroutine）。
func TestSandboxdSelfHeal_WatchdogStartsAndStops(t *testing.T) {
	rt := &SandboxRuntime{}
	rt.sandboxdWatchdogInterval = 5 * time.Millisecond
	var probes atomic.Int32
	rt.sandboxdProbe = func(ctx context.Context) error {
		probes.Add(1)
		return nil
	}
	rt.sandboxdEnsure = func(ctx context.Context) error { return nil }

	rt.startSandboxdWatchdog()
	// 幂等：重复启动不叠加 goroutine 计时器。
	rt.startSandboxdWatchdog()
	deadline := time.Now().Add(2 * time.Second)
	for probes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if probes.Load() == 0 {
		t.Fatal("watchdog did not tick")
	}
	rt.stopSandboxdWatchdog()
	after := probes.Load()
	time.Sleep(30 * time.Millisecond)
	if probes.Load() != after {
		t.Fatalf("watchdog kept probing after stop: before=%d after=%d", after, probes.Load())
	}
}

// doctorReportControlPlaneDown 归类：只认可达性类失败，其他原因/健康报告不触发自愈。
func TestSandboxdSelfHeal_ReportClassification(t *testing.T) {
	mk := func(status, reason string) doctor.Report {
		return doctor.Report{Checks: []doctor.CheckResult{{
			Name: doctor.ProbeControlPlaneReachable, Status: status, ReasonCode: reason,
		}}}
	}
	cases := []struct {
		name string
		rep  doctor.Report
		want bool
	}{
		{"timeout", mk(doctor.StatusFail, "controlplane_timeout"), true},
		{"unreachable", mk(doctor.StatusFail, "controlplane_unreachable"), true},
		{"invalid-config", mk(doctor.StatusFail, "controlplane_invalid_config"), false},
		{"not-configured", mk(doctor.StatusFail, "controlplane_not_configured"), false},
		{"pass", mk(doctor.StatusPass, ""), false},
		{"no-checks", doctor.Report{}, false},
	}
	for _, tc := range cases {
		if got := doctorReportControlPlaneDown(tc.rep); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
