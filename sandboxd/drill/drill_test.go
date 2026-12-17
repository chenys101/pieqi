package drill

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/doctor"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
)

func newDrill(t *testing.T, cfg Config) *Harness {
	t.Helper()
	if cfg.RootDir == "" {
		cfg.RootDir = t.TempDir()
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func must(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func blockingDrain(ctx context.Context, pid int, timeout time.Duration) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestDrill_FullLifecycleFlow(t *testing.T) {
	ctx := context.Background()
	h := newDrill(t, Config{
		VerifySignature: func(path string) (SignatureStatus, error) {
			return SignatureStatus{Signed: true, Publisher: "CN=Pieqi Drill", Hash: "sha256:drill"}, nil
		},
		ExpectedPublisher: "CN=Pieqi Drill",
		ExpectedHash:      "sha256:drill",
	})

	if st := h.State(); st.State != lifecycle.StateNotInstalled {
		t.Fatalf("initial state = %s, want not_installed", st.State)
	}
	if err := h.Manager().Start(ctx); !errors.Is(err, lifecycle.ErrNotInstalled) {
		t.Fatalf("Start before install err=%v", err)
	}
	if err := h.Manager().EnableAutostart(ctx, h.DefaultAutostartSpec()); !errors.Is(err, lifecycle.ErrNotInstalled) {
		t.Fatalf("EnableAutostart before install err=%v", err)
	}
	if err := h.Manager().Upgrade(ctx, lifecycle.VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion()}, time.Second); !errors.Is(err, lifecycle.ErrNotInstalled) {
		t.Fatalf("Upgrade before install err=%v", err)
	}

	// 安装（签名 preflight）→ consent_required；不写自启、不启动、无同意。
	must(t, h.InstallGuarded(), "InstallGuarded")
	st := h.State()
	if st.State != lifecycle.StateConsentRequired || st.Consent != nil || st.PID != 0 || st.AutostartRegistered {
		t.Fatalf("after install state = %+v", st)
	}
	if !h.PayloadExists() {
		t.Fatal("payload manifest missing after install")
	}
	manifest, err := h.PayloadManifest()
	must(t, err, "PayloadManifest")
	if manifest["version"] != version.Version {
		t.Fatalf("manifest version=%v want %s", manifest["version"], version.Version)
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); ok {
		t.Fatal("autostart registered before consent")
	}
	if err := h.Manager().Start(ctx); !errors.Is(err, lifecycle.ErrConsentRequired) {
		t.Fatalf("Start without consent err=%v", err)
	}
	if err := h.Manager().EnableAutostart(ctx, h.DefaultAutostartSpec()); !errors.Is(err, lifecycle.ErrConsentRequired) {
		t.Fatalf("EnableAutostart without consent err=%v", err)
	}

	// consent_required 允许 repair（保持无同意、重写 manifest）。
	must(t, os.RemoveAll(filepath.Join(h.RootDir(), "payload")), "remove payload")
	must(t, h.Manager().Repair(ctx), "Repair in consent_required")
	if h.State().State != lifecycle.StateConsentRequired || h.State().Consent != nil || !h.PayloadExists() {
		t.Fatalf("repair in consent_required state=%+v payload=%v", h.State(), h.PayloadExists())
	}

	// 显式同意 → installed；自启注册。
	must(t, h.Manager().GrantConsent(lifecycle.ConsentVersion, h.Now()), "GrantConsent")
	st = h.State()
	if st.State != lifecycle.StateInstalled || st.Consent == nil || st.Consent.User != DefaultUser {
		t.Fatalf("after consent state=%+v", st)
	}
	must(t, h.Manager().EnableAutostart(ctx, h.DefaultAutostartSpec()), "EnableAutostart")
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart not registered after consent")
	}
	if !h.State().AutostartRegistered {
		t.Fatalf("autostart not persisted: %+v", h.State())
	}

	// 健康正反探针：全部 pass 为 healthy；必需探针失败为 unhealthy 且缓存清空。
	rep, err := h.RunDoctorLive(ctx)
	must(t, err, "doctor healthy")
	if rep.Health != doctor.HealthHealthy || rep.Summary.RequiredFailed != 0 || rep.Summary.Total != len(doctor.StandardProbeSpecs()) {
		t.Fatalf("healthy report = health=%s summary=%+v", rep.Health, rep.Summary)
	}
	if len(h.Cache().Data()) == 0 {
		t.Fatal("healthy doctor result not cached")
	}
	rep2, err := h.Doctor().EnsureFresh(ctx, false)
	must(t, err, "doctor cached")
	if !rep2.Cached || rep2.CacheStatus != "hit" {
		t.Fatalf("expected cache hit, got cached=%v status=%q", rep2.Cached, rep2.CacheStatus)
	}
	if _, ok := h.LastAuditRecord(); !ok {
		t.Fatal("doctor audit record missing")
	}
	must(t, h.VerifyVersionConsistency(), "VerifyVersionConsistency")

	h.SetProbeStatus(doctor.ProbeBackendAvailable, doctor.StatusFail)
	rep, err = h.RunDoctorLive(ctx)
	must(t, err, "doctor unhealthy live")
	if rep.Health != doctor.HealthUnhealthy || rep.Summary.RequiredFailed == 0 {
		t.Fatalf("unhealthy report = health=%s summary=%+v", rep.Health, rep.Summary)
	}
	if len(h.Cache().Data()) != 0 {
		t.Fatal("unhealthy doctor result must clear cache")
	}
	rep2, err = h.Doctor().EnsureFresh(ctx, false)
	must(t, err, "doctor after failure")
	if rep2.Cached || rep2.Health != doctor.HealthUnhealthy {
		t.Fatalf("failed doctor result must not be bypassed by cache: cached=%v health=%s", rep2.Cached, rep2.Health)
	}
	h.SetProbeStatus(doctor.ProbeBackendAvailable, doctor.StatusPass)
	h.SetProbeStatus(doctor.ProbeACLSecretReadDenied, doctor.StatusFail)
	rep, err = h.RunDoctorLive(ctx)
	must(t, err, "doctor negative probe fail")
	if rep.Health != doctor.HealthUnhealthy {
		t.Fatalf("negative probe failure must be unhealthy: %s", rep.Health)
	}
	h.SetAllProbesPass()
	rep, err = h.RunDoctorLive(ctx)
	must(t, err, "doctor recovered")
	if rep.Health != doctor.HealthHealthy {
		t.Fatalf("doctor did not recover: %s", rep.Health)
	}

	// 缺健康时启动门 fail-closed：不调用 Process.Start。
	h.SetProbeStatus(doctor.ProbeBackendAvailable, doctor.StatusFail)
	if err := h.StartWithDoctorGate(ctx); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("StartWithDoctorGate unhealthy err=%v", err)
	}
	if h.State().State != lifecycle.StateInstalled || h.Process().StartCount() != 0 {
		t.Fatalf("unhealthy start mutated state/process: %+v starts=%d", h.State(), h.Process().StartCount())
	}
	h.SetAllProbesPass()
	must(t, h.StartWithDoctorGate(ctx), "StartWithDoctorGate healthy")
	st = h.State()
	if st.State != lifecycle.StateRunning || st.PID <= 0 {
		t.Fatalf("after start state=%+v", st)
	}
	pid := st.PID
	must(t, h.Manager().Start(ctx), "idempotent Start")
	if h.State().PID != pid || h.Process().StartCount() != 1 {
		t.Fatalf("idempotent start changed pid/count: %+v starts=%d", h.State(), h.Process().StartCount())
	}

	// 升级版本兼容门：同版本幂等；契约不符/跨 major/降级拒绝且不改状态。
	current := lifecycle.CurrentVersionInfo()
	must(t, h.Manager().Upgrade(ctx, current, time.Second), "same-version upgrade")
	if h.State().State != lifecycle.StateRunning || h.State().PID != pid {
		t.Fatalf("same-version upgrade changed state: %+v", h.State())
	}
	if err := h.Manager().Upgrade(ctx, lifecycle.VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion() + 1}, time.Second); !errors.Is(err, lifecycle.ErrContractIncompatible) {
		t.Fatalf("contract mismatch err=%v", err)
	}
	if err := h.Manager().Upgrade(ctx, lifecycle.VersionInfo{Version: "1.0.0", ContractVersion: version.ContractVersion()}, time.Second); !errors.Is(err, lifecycle.ErrVersionIncompatible) {
		t.Fatalf("major bump err=%v", err)
	}
	if err := h.Manager().Upgrade(ctx, lifecycle.VersionInfo{Version: "0.0.1", ContractVersion: version.ContractVersion()}, time.Second); !errors.Is(err, lifecycle.ErrDowngradeNotAllowed) {
		t.Fatalf("downgrade err=%v", err)
	}
	if st := h.State(); st.State != lifecycle.StateRunning || st.PID != pid || st.InstalledVersion != version.Version {
		t.Fatalf("rejected upgrades changed state: %+v", st)
	}

	// 升级 drain 超时 abort：回到 running、旧进程/版本/自启保留。
	target := lifecycle.VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion()}
	h.Process().DrainFunc = blockingDrain
	if err := h.Manager().Upgrade(ctx, target, 20*time.Millisecond); !errors.Is(err, lifecycle.ErrDrainTimeout) {
		t.Fatalf("upgrade drain timeout err=%v", err)
	}
	st = h.State()
	if st.State != lifecycle.StateRunning || st.PID != pid || st.InstalledVersion != version.Version || st.PreviousVersion != "" {
		t.Fatalf("after upgrade abort state=%+v", st)
	}
	if !h.Process().Alive(pid) {
		t.Fatal("old process should stay alive after drain timeout abort")
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart lost after upgrade abort")
	}

	// 正常升级 → installed，记录 previous，manifest/自启更新。
	h.Process().DrainFunc = nil
	must(t, h.Manager().Upgrade(ctx, target, 100*time.Millisecond), "Upgrade")
	st = h.State()
	if st.State != lifecycle.StateInstalled || st.PID != 0 || st.InstalledVersion != "0.2.0" || st.PreviousVersion != version.Version || st.ContractVersion != version.ContractVersion() {
		t.Fatalf("after upgrade state=%+v", st)
	}
	if h.Process().Alive(pid) {
		t.Fatal("old process should be stopped after upgrade")
	}
	manifest, err = h.PayloadManifest()
	must(t, err, "PayloadManifest after upgrade")
	if manifest["version"] != "0.2.0" {
		t.Fatalf("manifest after upgrade=%v", manifest["version"])
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart lost after upgrade")
	}
	must(t, h.VerifyVersionConsistency(), "VerifyVersionConsistency after upgrade")

	// 回滚 drain 超时 abort，然后正常回滚到 previous；重复回滚拒绝。
	must(t, h.Manager().Start(ctx), "Start before rollback")
	pid2 := h.State().PID
	h.Process().DrainFunc = blockingDrain
	if err := h.Manager().Rollback(ctx, 20*time.Millisecond); !errors.Is(err, lifecycle.ErrDrainTimeout) {
		t.Fatalf("rollback drain timeout err=%v", err)
	}
	st = h.State()
	if st.State != lifecycle.StateRunning || st.PID != pid2 || st.InstalledVersion != "0.2.0" || st.PreviousVersion != version.Version {
		t.Fatalf("after rollback abort state=%+v", st)
	}
	h.Process().DrainFunc = nil
	must(t, h.Manager().Rollback(ctx, 100*time.Millisecond), "Rollback")
	st = h.State()
	if st.State != lifecycle.StateInstalled || st.InstalledVersion != version.Version || st.PreviousVersion != "" || h.Process().Alive(pid2) {
		t.Fatalf("after rollback state=%+v alive=%v", st, h.Process().Alive(pid2))
	}
	if err := h.Manager().Rollback(ctx, 100*time.Millisecond); !errors.Is(err, lifecycle.ErrNoRollbackTarget) {
		t.Fatalf("second rollback err=%v", err)
	}
	manifest, err = h.PayloadManifest()
	must(t, err, "PayloadManifest after rollback")
	if manifest["version"] != version.Version {
		t.Fatalf("manifest after rollback=%v", manifest["version"])
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart lost after rollback")
	}

	// repair 幂等：恢复 manifest，保持 consent/autostart/installed。
	store, err := lifecycle.NewStore(h.RootDir())
	must(t, err, "NewStore")
	must(t, store.RemovePayload(), "RemovePayload")
	must(t, h.Manager().Repair(ctx), "Repair")
	if !h.PayloadExists() || h.State().State != lifecycle.StateInstalled || h.State().Consent == nil {
		t.Fatalf("repair state=%+v payload=%v", h.State(), h.PayloadExists())
	}
	must(t, h.Manager().Repair(ctx), "Repair idempotent")
	if !h.PayloadExists() || h.State().State != lifecycle.StateInstalled {
		t.Fatalf("second repair state=%+v payload=%v", h.State(), h.PayloadExists())
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart lost after repair")
	}

	// 卸载 drain 超时 abort：运行/自启/payload/consent 保留；正常卸载清理干净且幂等。
	must(t, h.Manager().Start(ctx), "Start before uninstall")
	pid3 := h.State().PID
	h.Process().DrainFunc = blockingDrain
	if err := h.Manager().Uninstall(ctx, 20*time.Millisecond); !errors.Is(err, lifecycle.ErrDrainTimeout) {
		t.Fatalf("uninstall drain timeout err=%v", err)
	}
	st = h.State()
	if st.State != lifecycle.StateRunning || st.PID != pid3 || st.Consent == nil || !h.PayloadExists() {
		t.Fatalf("after uninstall abort state=%+v payload=%v", st, h.PayloadExists())
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart lost after uninstall abort")
	}
	h.Process().DrainFunc = nil
	must(t, h.Manager().Uninstall(ctx, 100*time.Millisecond), "Uninstall")
	st = h.State()
	if st.State != lifecycle.StateNotInstalled || st.PID != 0 || st.Consent != nil || h.PayloadExists() {
		t.Fatalf("after uninstall state=%+v payload=%v", st, h.PayloadExists())
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); ok {
		t.Fatal("autostart still registered after uninstall")
	}
	if _, err := os.Stat(h.StatePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file still exists after uninstall: %v", err)
	}
	must(t, h.Manager().Uninstall(ctx, time.Second), "Uninstall idempotent")

	// 重装幂等：再次 install -> consent -> repair -> uninstall。
	must(t, h.InstallAndConsent(), "reinstall InstallAndConsent")
	if st := h.State(); st.State != lifecycle.StateInstalled || st.Consent == nil {
		t.Fatalf("reinstall state=%+v", st)
	}
	must(t, h.Manager().Repair(ctx), "reinstall Repair")
	must(t, h.Manager().Uninstall(ctx, time.Second), "reinstall Uninstall")
	if st := h.State(); st.State != lifecycle.StateNotInstalled {
		t.Fatalf("after reinstall uninstall state=%+v", st)
	}
	must(t, h.VerifyVersionConsistency(), "final VerifyVersionConsistency")
}

func TestDrill_CrashRecoveryAndCorruption(t *testing.T) {
	ctx := context.Background()
	h := newDrill(t, Config{})
	must(t, h.InstallAndConsent(), "InstallAndConsent")
	must(t, h.Manager().EnableAutostart(ctx, h.DefaultAutostartSpec()), "EnableAutostart")
	must(t, h.Manager().Start(ctx), "Start")
	pid := h.State().PID
	if pid <= 0 {
		t.Fatalf("invalid pid %d", pid)
	}

	// running 进程崩溃：重启后陈旧 PID 对账为 stopped，保留同意/自启。
	h.Process().SetAlive(pid, false)
	must(t, h.Reopen(), "Reopen after running crash")
	st := h.State()
	if st.State != lifecycle.StateStopped || st.PID != 0 || st.Consent == nil || st.LastError != "stale_pid_recovered" {
		t.Fatalf("after running crash state=%+v", st)
	}
	if _, ok, _ := h.Autostart().Status(ctx, DefaultUser); !ok {
		t.Fatal("autostart lost after stale pid recovery")
	}

	// ProcessExit：错误 PID 拒绝，正确 PID 转 stopped。
	must(t, h.Manager().Start(ctx), "Start before ProcessExit")
	pid2 := h.State().PID
	if err := h.Manager().ProcessExit(pid2 + 1); err == nil {
		t.Fatal("ProcessExit with wrong pid must fail")
	}
	must(t, h.Manager().ProcessExit(pid2), "ProcessExit")
	if st := h.State(); st.State != lifecycle.StateStopped || st.PID != 0 {
		t.Fatalf("after ProcessExit state=%+v", st)
	}
	if err := h.Manager().ProcessExit(pid2); !errors.Is(err, lifecycle.ErrIllegalTransition) {
		t.Fatalf("second ProcessExit err=%v", err)
	}

	consent := &lifecycle.ConsentRecord{Version: lifecycle.ConsentVersion, User: DefaultUser, GrantedAt: h.Now()}
	base := lifecycle.PersistedState{
		SchemaVersion:         lifecycle.SchemaVersion,
		State:                 lifecycle.StateDraining,
		InstalledVersion:      version.Version,
		ContractVersion:       version.ContractVersion(),
		PID:                   777,
		Consent:               consent,
		LastError:             "draining",
		AutostartMechanism:    lifecycle.RecommendedAutostartMechanism,
		AutostartRegistered:   true,
		AutostartExecutable:   h.ExecutablePath(),
		AutostartDelayedStart: true,
	}

	// draining 进程崩溃：重启后对账为 stopped。
	must(t, h.Close(), "Close before draining crash")
	must(t, h.SaveState(base), "SaveState draining")
	must(t, h.Reopen(), "Reopen draining crash")
	if st := h.State(); st.State != lifecycle.StateStopped || st.PID != 0 || st.LastError != "stale_pid_recovered" || st.Consent == nil {
		t.Fatalf("after draining crash state=%+v", st)
	}

	// draining 进程仍存活：保持 draining/PID。
	must(t, h.Close(), "Close before alive draining")
	alive := base
	alive.PID = 555
	must(t, h.SaveState(alive), "SaveState alive draining")
	h.Process().SetAlive(555, true)
	must(t, h.Reopen(), "Reopen alive draining")
	if st := h.State(); st.State != lifecycle.StateDraining || st.PID != 555 {
		t.Fatalf("alive draining state=%+v", st)
	}
	h.Process().SetAlive(555, false)

	// 状态文件损坏：隔离 + fail-closed 回落 not_installed，无同意、不自动启动。
	must(t, h.Close(), "Close before corrupt state")
	must(t, h.CorruptStateFile(), "CorruptStateFile")
	must(t, h.Reopen(), "Reopen corrupt state")
	if !h.Manager().RecoveredFromCorruption() {
		t.Fatal("manager did not report corruption recovery")
	}
	st = h.State()
	if st.State != lifecycle.StateNotInstalled || st.Consent != nil || st.PID != 0 {
		t.Fatalf("after corrupt recovery state=%+v", st)
	}
	if err := h.Manager().Start(ctx); !errors.Is(err, lifecycle.ErrNotInstalled) {
		t.Fatalf("Start after corrupt recovery err=%v", err)
	}
	if err := h.Manager().EnableAutostart(ctx, h.DefaultAutostartSpec()); !errors.Is(err, lifecycle.ErrNotInstalled) {
		t.Fatalf("EnableAutostart after corrupt recovery err=%v", err)
	}
	entries, err := os.ReadDir(h.RootDir())
	must(t, err, "ReadDir root")
	quarantined := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "lifecycle-state.json.corrupt.") {
			quarantined = true
		}
	}
	if !quarantined {
		t.Fatal("corrupt state file was not quarantined")
	}
	must(t, h.InstallAndConsent(), "recover after corruption")

	// 陈旧锁（owner PID 已死）可回收；存活 owner 锁拒绝并 fail-closed。
	must(t, h.Close(), "Close before stale lock")
	must(t, h.WriteLockOwner(4242, "stale-token"), "WriteLockOwner stale")
	h.SetProbePIDAlive(4242, false)
	must(t, h.Reopen(), "Reopen stale lock")
	if st := h.State(); st.State != lifecycle.StateInstalled || st.Consent == nil {
		t.Fatalf("state after stale lock recovery=%+v", st)
	}
	must(t, h.Close(), "Close before live lock")
	must(t, h.WriteLockOwner(100, "live-token"), "WriteLockOwner live")
	h.SetProbePIDAlive(100, true)
	if err := h.Reopen(); !errors.Is(err, lifecycle.ErrAlreadyRunning) {
		t.Fatalf("Reopen with live lock err=%v, want ErrAlreadyRunning", err)
	}
	h.SetProbePIDAlive(100, false)
	must(t, h.Reopen(), "Reopen after live owner died")
}

func TestDrill_SignaturePreflightFailClosed(t *testing.T) {
	// Personal-use default (RequireSignature=false): unsigned requires explicit
	// confirmation, and a nil verifier is treated as unsigned (no real trust
	// call). Strict mode keeps the original ErrSignatureRequired/ErrUnsigned.
	h0 := newDrill(t, Config{})
	if _, err := h0.CheckSignature(); !errors.Is(err, ErrUnsignedConfirmationRequired) {
		t.Fatalf("personal no verifier err=%v", err)
	}
	if err := h0.InstallGuarded(); !errors.Is(err, ErrUnsignedConfirmationRequired) {
		t.Fatalf("InstallGuarded personal no confirmation err=%v", err)
	}
	if h0.State().State != lifecycle.StateNotInstalled || h0.PayloadExists() {
		t.Fatalf("failed signature preflight mutated state=%+v payload=%v", h0.State(), h0.PayloadExists())
	}

	hStrict := newDrill(t, Config{RequireSignature: true})
	if _, err := hStrict.CheckSignature(); !errors.Is(err, ErrSignatureRequired) {
		t.Fatalf("strict no verifier err=%v", err)
	}
	if err := hStrict.InstallGuarded(); !errors.Is(err, ErrSignatureRequired) {
		t.Fatalf("strict InstallGuarded no verifier err=%v", err)
	}

	hPersonalConfirmed := newDrill(t, Config{UnsignedConfirmed: true})
	must(t, hPersonalConfirmed.InstallGuarded(), "InstallGuarded personal unsigned confirmed")
	if hPersonalConfirmed.State().State != lifecycle.StateConsentRequired {
		t.Fatalf("personal unsigned install state=%+v", hPersonalConfirmed.State())
	}

	h1 := newDrill(t, Config{RequireSignature: true, VerifySignature: func(string) (SignatureStatus, error) {
		return SignatureStatus{Signed: false}, nil
	}})
	if err := h1.InstallGuarded(); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("strict unsigned err=%v", err)
	}
	if h1.State().State != lifecycle.StateNotInstalled {
		t.Fatalf("strict unsigned install state=%+v", h1.State())
	}
	h1Personal := newDrill(t, Config{VerifySignature: func(string) (SignatureStatus, error) {
		return SignatureStatus{Signed: false}, nil
	}})
	if err := h1Personal.InstallGuarded(); !errors.Is(err, ErrUnsignedConfirmationRequired) {
		t.Fatalf("personal unsigned unconfirmed err=%v", err)
	}
	h1PersonalConfirmed := newDrill(t, Config{UnsignedConfirmed: true, VerifySignature: func(string) (SignatureStatus, error) {
		return SignatureStatus{Signed: false}, nil
	}})
	must(t, h1PersonalConfirmed.InstallGuarded(), "InstallGuarded personal unsigned verified-unconfirmed gate")

	h2 := newDrill(t, Config{
		VerifySignature: func(string) (SignatureStatus, error) {
			return SignatureStatus{Signed: true, Publisher: "CN=Other", Hash: "sha256:ok"}, nil
		},
		ExpectedPublisher: "CN=Pieqi",
	})
	if err := h2.InstallGuarded(); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("publisher mismatch err=%v", err)
	}

	h3 := newDrill(t, Config{
		VerifySignature: func(string) (SignatureStatus, error) {
			return SignatureStatus{Signed: true, Publisher: "CN=Pieqi", Hash: "sha256:bad"}, nil
		},
		ExpectedPublisher: "CN=Pieqi",
		ExpectedHash:      "sha256:good",
	})
	if err := h3.InstallGuarded(); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("hash mismatch err=%v", err)
	}

	h4 := newDrill(t, Config{
		RequireSignature: true,
		VerifySignature: func(string) (SignatureStatus, error) {
			return SignatureStatus{Signed: true, Publisher: "CN=Pieqi", Hash: "sha256:good"}, nil
		},
		ExpectedPublisher: "CN=Pieqi",
		ExpectedHash:      "sha256:good",
	})
	must(t, h4.InstallGuarded(), "InstallGuarded good signature")
	if h4.State().State != lifecycle.StateConsentRequired {
		t.Fatalf("good signature install state=%+v", h4.State())
	}
}

func planGrant(leaseID, taskID string, attempt int) contract.LeaseGrant {
	return contract.LeaseGrant{
		LeaseID:       leaseID,
		LogicalTaskID: taskID,
		TaskID:        taskID,
		Attempt:       attempt,
		Principal:     "attempt:" + taskID + ":" + itoa(attempt),
		Resource:      contract.Resource{Kind: "path", Value: `C:\drill\work\a.txt`},
		Operation:     contract.OperationWrite,
		TTLSeconds:    60,
		MaxUses:       1,
		PolicyVersion: DefaultPolicyVersion,
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestDrill_LeasePlanRevisionAndReconcile(t *testing.T) {
	ctx := context.Background()
	ledger := map[string]bool{
		"attempt:t-active:1": true,
		"attempt:t-old:1":    true,
		"attempt:t-old:2":    true,
		"host:admin":         true,
	}
	ledgerLeases := map[string]bool{
		"attempt:t-active:1": true,
		"attempt:t-old:1":    true,
		"attempt:t-old:2":    true,
	}
	var reconcileCalls int
	h := newDrill(t, Config{
		Reconcile: func(ctx context.Context, active []AttemptRef) (ReconcileReport, error) {
			reconcileCalls++
			keep := make(map[string]bool)
			for _, a := range active {
				attempt := a.Attempt
				if attempt <= 0 {
					attempt = 1
				}
				keep["attempt:"+a.TaskID+":"+itoa(attempt)] = true
			}
			var rep ReconcileReport
			for p := range ledger {
				if !strings.HasPrefix(p, "attempt:") {
					continue
				}
				if keep[p] {
					rep.Kept = append(rep.Kept, p)
					continue
				}
				delete(ledger, p)
				delete(ledgerLeases, p)
				rep.Reclaimed = append(rep.Reclaimed, p)
			}
			rep.Count = len(rep.Reclaimed)
			return rep, nil
		},
	})

	if _, werr := h.ApplyLeasePlan(contract.LeasePlan{Revision: 0}, 0); werr == nil || werr.Code != contract.CodeInvalidRequest {
		t.Fatalf("revision 0 err=%v", werr)
	}
	if h.AppliedLeaseRevision() != 0 {
		t.Fatalf("applied revision changed on invalid plan: %d", h.AppliedLeaseRevision())
	}

	plan1 := contract.LeasePlan{Revision: 1, Grants: []contract.LeaseGrant{
		planGrant("l-active", "t-active", 1),
		planGrant("l-old1", "t-old", 1),
		planGrant("l-old2", "t-old", 2),
	}}
	resp, werr := h.ApplyLeasePlan(plan1, 0)
	if werr != nil || !resp.OK || resp.AppliedRevision != 1 || resp.PlanDigest == "" {
		t.Fatalf("apply rev1 resp=%+v err=%v", resp, werr)
	}
	if h.AppliedLeaseRevision() != 1 {
		t.Fatalf("applied revision=%d want 1", h.AppliedLeaseRevision())
	}
	resp, werr = h.ApplyLeasePlan(plan1, 1)
	if werr != nil || !resp.OK || resp.AppliedRevision != 1 {
		t.Fatalf("idempotent apply rev1 resp=%+v err=%v", resp, werr)
	}
	conflict := plan1
	conflict.Grants = []contract.LeaseGrant{planGrant("l-evil", "t-evil", 1)}
	if _, werr = h.ApplyLeasePlan(conflict, 0); werr == nil || werr.Code != contract.CodeStaleRevision {
		t.Fatalf("same-revision conflict err=%v", werr)
	}
	if h.AppliedLeaseRevision() != 1 {
		t.Fatalf("conflict changed applied revision: %d", h.AppliedLeaseRevision())
	}
	if _, werr = h.ApplyLeasePlan(plan1, 99); werr == nil || werr.Code != contract.CodeStaleRevision {
		t.Fatalf("expected mismatch err=%v", werr)
	}
	plan2 := contract.LeasePlan{Revision: 2, Grants: plan1.Grants}
	resp, werr = h.ApplyLeasePlan(plan2, 1)
	if werr != nil || !resp.OK || resp.AppliedRevision != 2 {
		t.Fatalf("apply rev2 resp=%+v err=%v", resp, werr)
	}
	if _, werr = h.ApplyLeasePlan(plan1, 0); werr == nil || werr.Code != contract.CodeStaleRevision {
		t.Fatalf("lower revision err=%v", werr)
	}

	rep, err := h.Reconcile(ctx, []AttemptRef{{TaskID: "t-active", Attempt: 1}})
	must(t, err, "Reconcile")
	if rep.Count != 2 || len(rep.Reclaimed) != 2 || len(rep.Kept) != 1 || rep.Kept[0] != "attempt:t-active:1" {
		t.Fatalf("reconcile report=%+v", rep)
	}
	if !ledger["attempt:t-active:1"] || !ledger["host:admin"] {
		t.Fatalf("reconcile removed active/non-attempt principals: %+v", ledger)
	}
	if ledger["attempt:t-old:1"] || ledger["attempt:t-old:2"] {
		t.Fatalf("reconcile left orphan principals: %+v", ledger)
	}
	if !ledgerLeases["attempt:t-active:1"] || ledgerLeases["attempt:t-old:1"] || ledgerLeases["attempt:t-old:2"] {
		t.Fatalf("reconcile leases mismatch: %+v", ledgerLeases)
	}
	rep2, err := h.Reconcile(ctx, []AttemptRef{{TaskID: "t-active", Attempt: 1}})
	must(t, err, "Reconcile repeat")
	if rep2.Count != 0 || len(rep2.Reclaimed) != 0 || len(rep2.Kept) != 1 {
		t.Fatalf("repeat reconcile report=%+v", rep2)
	}
	if reconcileCalls != 2 {
		t.Fatalf("reconcile calls=%d want 2", reconcileCalls)
	}

	hNoHook := newDrill(t, Config{})
	if _, err := hNoHook.Reconcile(ctx, nil); !errors.Is(err, ErrReconcileNotConfigured) {
		t.Fatalf("Reconcile without hook err=%v", err)
	}
}
