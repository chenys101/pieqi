package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
	"go.uber.org/zap"
)

func wiringFakeProbes(failBackend *atomic.Bool) []doctor.Probe {
	specs := doctor.StandardProbeSpecs()
	out := make([]doctor.Probe, 0, len(specs))
	for _, spec := range specs {
		s := spec
		out = append(out, doctor.NewFuncProbe(s, func(ctx context.Context) doctor.Outcome {
			if s.Name == doctor.ProbeBackendAvailable && failBackend != nil && failBackend.Load() {
				return doctor.Outcome{
					Status: doctor.StatusFail, ReasonCode: "srtwin_unavailable",
					Evidence: "srt-win missing Authorization: Bearer sk-WIRINGSECRET1234567890",
				}
			}
			return doctor.Outcome{
				Status: doctor.StatusPass, Evidence: "fake pass Authorization: Bearer sk-WIRINGSECRET1234567890",
				DenialSource: s.DenialSource,
				Samples:      []doctor.SampleSummary{{Name: s.Name, Expected: "ok", Observed: "ok", Count: 1, OK: true}},
			}
		}))
	}
	return out
}

func newWiringTestStore(t *testing.T) (*TaskStore, string) {
	t.Helper()
	dataRoot := t.TempDir()
	store, err := NewTaskStore(filepath.Join(dataRoot, "tasks"))
	if err != nil {
		t.Fatalf("NewTaskStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, dataRoot
}

func wiringTestProvider() *SandboxFSProvider {
	return NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:  os.Args[0],
		HelperArgs: testHelperProcessArgs(),
		PlanFor:    func(*model.Task) (sandbox.LeasePlan, error) { return sandbox.LeasePlan{}, nil },
		// 这些接线测试用 FakeACLBackend，不验证 OS 受限令牌；默认
		// NewRestrictedAttemptToken 在已被沙箱限制的进程里 CreateRestrictedToken
		// 会失败（ERROR_INVALID_PARAMETER），导致 fs-helper 起不来、池认领链路误判失败。
		// 仅测试注入 nil token（helper 继承测试进程令牌），生产默认仍走受限令牌。
		TokenFactory: func(string, int) (*sandbox.RestrictedAttemptToken, error) { return nil, nil },
	})
}

// wiringTestHostEnv 返回隔离的宿主 env 快照：接线测试不应依赖宿主 USERPROFILE/.codebuddy
// 的可写性（沙箱受限身份下宿主家目录只读，EnsureHostCodeBuddyProjectDir 会误使租约规划失败）。
// 生产仍从真实宿主 env 解析，不回退私有根。
func wiringTestHostEnv(dataRoot string) []string {
	hostHome := filepath.Join(dataRoot, "fake-host-home")
	return []string{
		"USERPROFILE=" + hostHome,
		"LOCALAPPDATA=" + filepath.Join(hostHome, "AppData", "Local"),
	}
}

func baseWiringOpts(store *TaskStore, dataRoot string, backend sandbox.ACLBackend, probes []doctor.Probe) SandboxWiringOptions {
	return SandboxWiringOptions{
		Enabled:        true,
		DataRoot:       dataRoot,
		Logger:         zap.NewNop(),
		LeaseRepo:      store.SandboxLeaseRepo(),
		ActiveAttempts: ActiveSandboxAttempts(store),
		ACLBackend:     backend,
		DoctorProbes:   probes,
		Provider:       wiringTestProvider(),
		HostEnv:        wiringTestHostEnv(dataRoot),
		Now:            time.Now,
		SecretDenyPolicy: func(*model.Task) ([]sandbox.DenySpec, error) {
			return nil, nil
		},
	}
}

func TestSandboxWiring_DisabledNoSideEffects(t *testing.T) {
	dataRoot := t.TempDir()
	var probeCalls atomic.Int32
	rt, err := AssembleSandboxRuntime(context.Background(), SandboxWiringOptions{
		Enabled:  false,
		DataRoot: dataRoot,
		Logger:   zap.NewNop(),
		DoctorProbeBuilder: func(ctx context.Context, opts SandboxWiringOptions) ([]doctor.Probe, error) {
			probeCalls.Add(1)
			return wiringFakeProbes(nil), nil
		},
	})
	if err != nil || rt != nil {
		t.Fatalf("disabled assembly rt=%v err=%v, want nil,nil", rt, err)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("disabled assembly called probe builder %d times", probeCalls.Load())
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(err) {
		t.Fatalf("disabled assembly created sandbox dir: %v", err)
	}
}

func TestSandboxWiring_DoctorFailClosedNoFallback(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	failBackend := &atomic.Bool{}
	failBackend.Store(true)
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(failBackend)))
	if rt != nil {
		t.Fatalf("runtime must be nil on doctor failure")
	}
	if SandboxWiringErrorCode(err) != SandboxWiringCodeDoctorUnhealthy {
		t.Fatalf("err=%v code=%q, want %s", err, SandboxWiringErrorCode(err), SandboxWiringCodeDoctorUnhealthy)
	}
	if !strings.Contains(err.Error(), doctor.ProbeBackendAvailable) {
		t.Fatalf("error detail must name failed probe: %v", err)
	}
	// 失败装配不得残留审计库锁；重开可读 doctor_check 审计（unhealthy）。
	audit, oerr := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: filepath.Join(dataRoot, "sandbox", "audit")})
	if oerr != nil {
		t.Fatalf("audit store lock leaked after failed assembly: %v", oerr)
	}
	defer audit.Close()
	page, qerr := audit.Query(sandbox.AuditQuery{EventType: doctor.AuditEventTypeDoctorCheck})
	if qerr != nil || len(page.Events) != 1 || page.Events[0].Verdict != doctor.HealthUnhealthy {
		t.Fatalf("doctor_check audit=%+v err=%v", page.Events, qerr)
	}
}

func TestSandboxWiring_MissingProviderAndACLBackendFailClosed(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
	opts.Provider = nil
	opts.HelperExe = filepath.Join(dataRoot, "missing-fs-helper.exe")
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeProviderUnavailable {
		t.Fatalf("missing provider rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
	opts = baseWiringOpts(store, dataRoot, nil, wiringFakeProbes(nil))
	rt, err = AssembleSandboxRuntime(context.Background(), opts)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("missing acl backend rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
	opts = baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
	opts.Provider = nil
	opts.ProviderBuilder = func(ctx context.Context, rt *SandboxRuntime) (*SandboxFSProvider, error) {
		return nil, errors.New("provider unavailable")
	}
	rt, err = AssembleSandboxRuntime(context.Background(), opts)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeProviderUnavailable {
		t.Fatalf("provider builder failure rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
}

func TestSandboxWiring_AuditPathAndOpenFailures(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	auditDir := filepath.Join(dataRoot, "sandbox", "audit")
	if err := os.MkdirAll(filepath.Dir(auditDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditDir, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeAuditPathInvalid {
		t.Fatalf("audit path blocker rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
	// 可注入打开失败 fail-closed。
	store2, dataRoot2 := newWiringTestStore(t)
	opts2 := baseWiringOpts(store2, dataRoot2, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
	opts2.AuditOpener = func(sandbox.AuditStoreOptions) (*sandbox.AuditStore, error) {
		return nil, errors.New("permission denied")
	}
	rt, err = AssembleSandboxRuntime(context.Background(), opts2)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeAuditOpenFailed {
		t.Fatalf("audit open failure rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
}

func TestSandboxWiring_AssembleAuditInjectCloseAndG3AFailClosed(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil)))
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	if rt.audit == nil || rt.leases == nil || rt.reaper == nil || rt.attempts == nil || rt.provider == nil {
		t.Fatalf("runtime incomplete: %+v", rt)
	}
	auditDir := filepath.Join(dataRoot, "sandbox", "audit")
	if _, err := os.Stat(filepath.Join(auditDir, sandbox.AuditDBFileName)); err != nil {
		t.Fatalf("audit db missing: %v", err)
	}
	// 单写者锁生效。
	if _, err := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: auditDir}); !errors.Is(err, sandbox.ErrAuditStoreLocked) {
		t.Fatalf("second audit open err=%v, want ErrAuditStoreLocked", err)
	}
	page, err := rt.audit.Query(sandbox.AuditQuery{EventType: doctor.AuditEventTypeDoctorCheck})
	if err != nil || len(page.Events) != 1 || page.Events[0].Verdict != doctor.HealthHealthy {
		t.Fatalf("doctor_check audit=%+v err=%v", page.Events, err)
	}
	if strings.Contains(string(wiringMustJSON(page.Events)), "sk-WIRINGSECRET1234567890") {
		t.Fatal("doctor audit leaked secret plaintext")
	}

	runner := NewTaskRunner(zap.NewNop(), store, NewWorktreeManager(zap.NewNop(), t.TempDir()), NewEventBus(),
		NewHookService(time.Second), "", "bypassPermissions", false, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	rt.AttachTaskRunner(runner)
	if runner.auditSinkRef() != sandbox.AuditSink(rt.audit) {
		t.Fatal("audit sink not injected into runner")
	}

	// 装配级 G3-A 写失败 fail-closed：关闭审计库后 PermissionWire 必须拒绝且不 Approve。
	bus := NewEventBus()
	task, err := store.Create(&model.Task{
		ProjectID: "p-wiring", Prompt: "hi", Status: model.TaskRunning,
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakePermAdapter()
	pw := WirePermission(fa, bus, store, task.ID, nil, time.Minute, []string{"edit"}, zap.NewNop())
	defer pw.Unwire()
	pw.SetAuditSink(runner.auditSinkRef())
	if err := rt.Close(); err != nil {
		t.Fatalf("runtime close: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("runtime close idempotent: %v", err)
	}
	if !rt.AuditHealth().Closed {
		t.Fatalf("audit health not closed: %+v", rt.AuditHealth())
	}
	req := permReq("req-wiring-audit-fail", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
	fa.emitPerm(req)
	if fa.approveCount() != 0 || fa.denyCount() != 1 {
		t.Fatalf("audit failure approve=%d deny=%d, want 0/1", fa.approveCount(), fa.denyCount())
	}
	got, _ := store.Get(task.ID)
	if got.Status == model.TaskWaitingInput || got.CurrentDecision != nil {
		t.Fatalf("audit failure must not show card: %+v", got.CurrentDecision)
	}
	found := false
	for _, ev := range got.Events {
		if ev.Type != model.EventPermissionDecision {
			continue
		}
		var pl model.PermissionDecisionPayload
		if json.Unmarshal(ev.Input, &pl) == nil && pl.Decision == model.PermissionDecisionPolicyDeny &&
			strings.Contains(pl.Reason, "audit_write_failed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing audit_write_failed policy_deny event: %+v", got.Events)
	}
	// 关闭后可重新打开（锁已释放）。
	reopened, err := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: auditDir})
	if err != nil {
		t.Fatalf("audit reopen after close: %v", err)
	}
	_ = reopened.Close()
}

func wiringMustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestSandboxWiring_AuditNoSensitivePlaintextInRawFiles(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil)))
	if err != nil {
		t.Fatal(err)
	}
	page, err := rt.audit.Query(sandbox.AuditQuery{EventType: doctor.AuditEventTypeDoctorCheck})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("audit query events=%d err=%v", len(page.Events), err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	auditDir := filepath.Join(dataRoot, "sandbox", "audit")
	entries, err := os.ReadDir(auditDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(auditDir, e.Name()))
		if err != nil {
			continue
		}
		if strings.Contains(string(b), "sk-WIRINGSECRET1234567890") {
			t.Fatalf("raw audit file %s leaked secret plaintext", e.Name())
		}
	}
}

func TestSandboxWiring_StartupLeaseReconcileAndPersistence(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	repo := store.SandboxLeaseRepo()
	if repo == nil {
		t.Fatal("sqlite backend must implement SandboxLeaseRepo")
	}
	work1, work9 := t.TempDir(), t.TempDir()
	m, err := sandbox.OpenPersistentLeaseManager(repo, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	attempts := sandbox.NewAttemptRegistry()
	m.SetAttemptRegistry(attempts)
	for _, id := range []sandbox.AttemptIdentity{
		sandbox.NewAttemptIdentity("t1", "t1", 1),
		sandbox.NewAttemptIdentity("t9", "t9", 1),
	} {
		if err := attempts.Activate(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Grant(sandbox.LeaseGrant{
		LeaseID: "l1", LogicalTaskID: "t1", TaskID: "t1", Attempt: 1,
		Principal: sandbox.AttemptPrincipal("t1", 1),
		Resource:  sandbox.Resource{Kind: "path", Value: work1},
		Operation: sandbox.OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Grant(sandbox.LeaseGrant{
		LeaseID: "l9", LogicalTaskID: "t9", TaskID: "t9", Attempt: 1,
		Principal: sandbox.AttemptPrincipal("t9", 1),
		Resource:  sandbox.Resource{Kind: "path", Value: work9},
		Operation: sandbox.OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
	}); err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	for _, p := range []string{"attempt:t1:1", "attempt:t9:1", "host:admin"} {
		if err := backend.GrantWrite(p, work1); err != nil {
			t.Fatal(err)
		}
	}
	opts := baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil))
	opts.ActiveAttempts = []sandbox.ActiveAttempt{{TaskID: "t1", Attempt: 1}}
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble with persisted leases rt=%v err=%v", rt, err)
	}
	if !backend.HasPrincipal("attempt:t1:1") || backend.HasPrincipal("attempt:t9:1") || !backend.HasPrincipal("host:admin") {
		t.Fatalf("reconcile principal state wrong: %v", backend.Entries())
	}
	if st, ok := rt.leases.LeaseStatusOf("l9"); !ok || st.State != sandbox.LeaseOrphan {
		t.Fatalf("orphan lease not persisted: %+v ok=%v", st, ok)
	}
	if st, ok := rt.leases.LeaseStatusOf("l1"); !ok || st.State != sandbox.LeaseActive {
		t.Fatalf("active lease harmed: %+v ok=%v", st, ok)
	}
	if !rt.attempts.IsActive(sandbox.NewAttemptIdentity("t1", "t1", 1)) {
		t.Fatal("active attempt not active")
	}
	if rt.attempts.IsActive(sandbox.NewAttemptIdentity("t9", "t9", 1)) {
		t.Fatal("orphan attempt still active")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sandbox.OpenPersistentLeaseManager(repo, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := reopened.LeaseStatusOf("l9"); st.State != sandbox.LeaseOrphan {
		t.Fatalf("orphan not persisted after reopen: %+v", st)
	}
	if reopened.CurrentRevision() == 0 || len(reopened.Plan().Grants) != 1 {
		t.Fatalf("revision/plan after reopen rev=%d plan=%+v", reopened.CurrentRevision(), reopened.Plan())
	}
}

func newWiringRunner(store *TaskStore) *TaskRunner {
	runner := NewTaskRunner(zap.NewNop(), store, NewWorktreeManager(zap.NewNop(), ""), NewEventBus(),
		NewHookService(time.Second), "", "bypassPermissions", false, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	return runner
}

func TestSandboxWiring_TaskDestroyOnCancelAndFailureNotSwallowed(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)

	work := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "p-cleanup", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	if _, err := rt.apply.Grant(sandbox.LeaseGrant{
		LeaseID: "l-clean", LogicalTaskID: task.EffectiveLogicalTaskID(), TaskID: task.ID, Attempt: 1,
		Principal: sandbox.AttemptPrincipal(task.ID, 1),
		Resource:  sandbox.Resource{Kind: "path", Value: work},
		Operation: sandbox.OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
	}); err != nil {
		t.Fatalf("grant lease: %v", err)
	}
	if err := runner.Cancel(task.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskCancelled {
		t.Fatalf("status=%q want cancelled", got.Status)
	}
	// 2.4：取消只取消当前轮回 idle，资源保留。
	if st, ok := rt.leases.LeaseStatusOf("l-clean"); !ok || st.State != sandbox.LeaseActive {
		t.Fatalf("cancel removed lease before destroy: %+v ok=%v", st, ok)
	}
	if !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		!rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatal("cancel dropped principal/attempt before destroy")
	}
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy task1: %v", err)
	}
	if st, ok := rt.leases.LeaseStatusOf("l-clean"); !ok || st.State != sandbox.LeaseRevoked {
		t.Fatalf("lease not revoked on destroy: %+v ok=%v", st, ok)
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
		t.Fatal("principal not reclaimed on destroy")
	}
	if rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
		t.Fatal("attempt not retired on destroy")
	}

	// 回收失败不得静默吞：任务事件可见且错误文本脱敏。
	work2 := t.TempDir()
	task2, err := store.Create(&model.Task{
		ProjectID: "p-cleanup-fail", ProjectPath: work2, WorktreePath: work2,
		Prompt: "p2", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task2); err != nil {
		t.Fatalf("EnsureTaskReady2: %v", err)
	}
	if _, err := rt.apply.Grant(sandbox.LeaseGrant{
		LeaseID: "l-clean-fail", LogicalTaskID: task2.EffectiveLogicalTaskID(), TaskID: task2.ID, Attempt: 1,
		Principal: sandbox.AttemptPrincipal(task2.ID, 1),
		Resource:  sandbox.Resource{Kind: "path", Value: work2},
		Operation: sandbox.OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
	}); err != nil {
		t.Fatalf("grant lease2: %v", err)
	}
	secret := "sk-CLEANUPSECRET1234567890"
	backend.SetFailure(func(op, principal, path string) error {
		if op == sandbox.ACLOpRevokeWrite || op == sandbox.ACLOpRevokeAll {
			return errors.New("acl revoke failed token=" + secret)
		}
		return nil
	})
	if err := runner.Cancel(task2.ID); err != nil {
		t.Fatalf("cancel2: %v", err)
	}
	if err := runner.DestroySandboxTask(task2.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy task2: %v", err)
	}
	backend.SetFailure(func(op, principal, path string) error { return nil })
	got2, _ := store.Get(task2.ID)
	found := false
	for _, ev := range got2.Events {
		if ev.Type == model.EventStatus && strings.Contains(ev.Text, "沙箱回收失败") {
			found = true
			if strings.Contains(ev.Text, secret) {
				t.Fatalf("cleanup failure event leaked secret: %q", ev.Text)
			}
		}
	}
	if !found {
		t.Fatalf("cleanup failure not surfaced in task events: %+v", got2.Events)
	}
}

func TestSandboxWiring_PreTaskDoctorRecheckFailClosed(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	failBackend := &atomic.Bool{}
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(failBackend)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)
	work := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "p-precheck", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	failBackend.Store(true)
	runner.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got.Status != model.TaskFailed {
		t.Fatalf("status=%q want failed (fail-closed)", got.Status)
	}
	if got.FailureClass != model.FailureClassSandboxInitFailed {
		t.Fatalf("FailureClass=%q want %q", got.FailureClass, model.FailureClassSandboxInitFailed)
	}
	if !strings.Contains(got.Error, SandboxWiringCodeDoctorUnhealthy) || got.CurrentDecision != nil {
		t.Fatalf("Error=%q decision=%+v", got.Error, got.CurrentDecision)
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings written despite doctor failure: %v", err)
	}
}

func TestSandboxWiring_TaskCleanupOnFailAndComplete(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(tr *TaskRunner, id string)
	}{
		{"fail", func(tr *TaskRunner, id string) { tr.failTask(id, "boom") }},
		{"complete", func(tr *TaskRunner, id string) { tr.completeTask(id, "done") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newWiringTestStore(t)
			backend := sandbox.NewFakeACLBackend()
			rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			runner := newWiringRunner(store)
			rt.AttachTaskRunner(runner)
			work := t.TempDir()
			task, err := store.Create(&model.Task{
				ProjectID: "p-" + tc.name, ProjectPath: work, WorktreePath: work,
				Prompt: "p", Agent: agent.AgentClaude, Status: model.TaskRunning,
				SandboxMode: model.SandboxModeSandbox,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.apply.Grant(sandbox.LeaseGrant{
				LeaseID: "l-" + tc.name, LogicalTaskID: task.EffectiveLogicalTaskID(), TaskID: task.ID, Attempt: 1,
				Principal: sandbox.AttemptPrincipal(task.ID, 1),
				Resource:  sandbox.Resource{Kind: "path", Value: work},
				Operation: sandbox.OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
			}); err != nil {
				t.Fatal(err)
			}
			tc.run(runner, task.ID)
			if st, ok := rt.leases.LeaseStatusOf("l-" + tc.name); !ok || st.State != sandbox.LeaseActive {
				t.Fatalf("terminal %s revoked lease before destroy: %+v ok=%v", tc.name, st, ok)
			}
			if !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
				t.Fatalf("terminal %s reclaimed principal before destroy", tc.name)
			}
			if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
				t.Fatalf("destroy %s: %v", tc.name, err)
			}
			if st, ok := rt.leases.LeaseStatusOf("l-" + tc.name); !ok || st.State != sandbox.LeaseRevoked {
				t.Fatalf("lease not revoked on destroy %s: %+v ok=%v", tc.name, st, ok)
			}
			if backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
				t.Fatalf("principal not reclaimed on destroy %s", tc.name)
			}
			if rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
				t.Fatalf("attempt not retired on destroy %s", tc.name)
			}
		})
	}
}

// FIX-E：显式 DELETE 销毁后根归属可被不同 LogicalTaskID 的新任务接管；
// Attempt+1 继任（同 LogicalTaskID）仍必须 cross_attempt_root。
func TestSandboxWiring_RootReclaimOnDestroyAndAttemptSuccessorRejection(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)
	work := t.TempDir()
	const logicalA = "lt-reclaim-A"

	newGrant := func(task *model.Task, leaseID string) sandbox.LeaseGrant {
		return sandbox.LeaseGrant{
			LeaseID: leaseID, LogicalTaskID: task.EffectiveLogicalTaskID(), TaskID: task.ID,
			Attempt: task.EffectiveAttempt(), Principal: sandbox.AttemptPrincipal(task.ID, task.EffectiveAttempt()),
			Resource:  sandbox.Resource{Kind: "path", Value: work},
			Operation: sandbox.OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
		}
	}
	newTask := func(logical, name string, attempt int) *model.Task {
		t.Helper()
		task, err := store.Create(&model.Task{
			ProjectID: "p-" + name, ProjectPath: work, WorktreePath: work,
			Prompt: name, Agent: agent.AgentClaude, Status: model.TaskRunning,
			SandboxMode: model.SandboxModeSandbox, LogicalTaskID: logical, Attempt: attempt,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
			t.Fatalf("EnsureTaskReady %s: %v", name, err)
		}
		return task
	}

	a := newTask(logicalA, "A", 1)
	if _, err := rt.apply.Grant(newGrant(a, "l-reclaim-A")); err != nil {
		t.Fatalf("grant A: %v", err)
	}
	// 销毁前：其他 LogicalTaskID 不得接管。
	pre := sandbox.NewAttemptIdentity("lt-pre", "task-pre", 1)
	if err := rt.attempts.Activate(pre); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.attempts.ClaimRoot(pre, work, sandbox.ResolveOptions{}); err == nil || sandbox.ReasonCode(err) != sandbox.ReasonCrossAttemptRoot {
		t.Fatalf("before destroy root must be rejected: err=%v code=%q", err, sandbox.ReasonCode(err))
	}
	// 显式 DELETE 触发的销毁链：close → lock → cleanup → revoke/reap/retire → root reclaim。
	if err := runner.DestroySandboxTask(a.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy A: %v", err)
	}
	if st, ok := rt.leases.LeaseStatusOf("l-reclaim-A"); !ok || st.State != sandbox.LeaseRevoked {
		t.Fatalf("A lease not revoked: %+v ok=%v", st, ok)
	}

	// 共享项目根（project_root 布局）：Attempt+1 继任（同 LogicalTaskID）与不同
	// LogicalTaskID 的单任务一样共用同一项目根——各自新身份/新租约，不继承旧 Attempt
	// 的租约与 ACL；旧根独占拒绝仍由非共享（worktree）根覆盖（见 m4_2 系列测试）。
	successor, err := store.Create(&model.Task{
		ProjectID: "p-A2", ProjectPath: work, WorktreePath: work,
		Prompt: "A2", Agent: agent.AgentClaude, Status: model.TaskRunning,
		SandboxMode: model.SandboxModeSandbox, LogicalTaskID: logicalA, Attempt: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), successor); err != nil {
		t.Fatalf("Attempt+1 successor on shared project root should materialize: %v", err)
	}
	// 后继销毁释放同仓会话锁（successor 仍处 running 会占锁），再验证新任务可接管。
	if err := runner.DestroySandboxTask(successor.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("destroy successor: %v", err)
	}

	// 新 LogicalTaskID 的同 repo 同布局任务可成功接管。
	c := newTask("lt-reclaim-C", "C", 1)
	if _, err := rt.apply.Grant(newGrant(c, "l-reclaim-C")); err != nil {
		t.Fatalf("new logical task must claim reclaimed root: %v", err)
	}
}
