package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
	"pieqi/internal/store"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"go.uber.org/zap"
)

func autoLeaseTestPolicy(specs ...sandbox.DenySpec) func(*model.Task) ([]sandbox.DenySpec, error) {
	return func(*model.Task) ([]sandbox.DenySpec, error) {
		return append([]sandbox.DenySpec(nil), specs...), nil
	}
}

func autoLeaseProviderBuilder() func(context.Context, *SandboxRuntime) (*SandboxFSProvider, error) {
	return func(_ context.Context, rt *SandboxRuntime) (*SandboxFSProvider, error) {
		return NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
			HelperExe:    os.Args[0],
			HelperArgs:   testHelperProcessArgs(),
			HostEnv:      append([]string(nil), os.Environ()...),
			CallTimeout:  15 * time.Second,
			TokenFactory: noRestrictedTokenForTest,
			PlanFor:      rt.PlanForTask,
			Attempts:     rt.attempts,
		}), nil
	}
}

func autoLeaseWiringOpts(store *TaskStore, dataRoot string, backend sandbox.ACLBackend, policy func(*model.Task) ([]sandbox.DenySpec, error)) SandboxWiringOptions {
	opts := baseWiringOpts(store, dataRoot, backend, wiringFakeProbes(nil))
	opts.Provider = nil
	opts.ProviderBuilder = autoLeaseProviderBuilder()
	opts.SecretDenyPolicy = policy
	return opts
}

func makeAutoLeaseTask(t *testing.T, store *TaskStore, work string) *model.Task {
	t.Helper()
	task, err := store.Create(&model.Task{
		ProjectID: "p-auto", ProjectPath: work, WorktreePath: work,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func newAutoLeaseSecretDir(t *testing.T) (string, sandbox.DenySpec) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, sandbox.DenySpec{Path: dir, DenyRead: true, DenyWrite: true, Reason: "credential"}
}

func TestSandboxAutoLease_MaterializeOrderPersistenceAndDigest(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec))
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer rt.Close()
	task := makeAutoLeaseTask(t, store, work)
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	plan, err := rt.PlanForTask(task)
	if err != nil {
		t.Fatalf("PlanForTask: %v", err)
	}
	if plan.Revision == 0 || len(plan.Grants) != 4 {
		t.Fatalf("auto lease plan=%+v", plan)
	}
	// 物化顺序：secret deny 必须在任何 allow grant_write 之前。
	calls := backend.Calls()
	firstAllow, lastDeny, denyCount := -1, -1, 0
	for i, c := range calls {
		switch c.Op {
		case sandbox.ACLOpGrantDenyRead, sandbox.ACLOpGrantDenyWrite:
			denyCount++
			lastDeny = i
		case sandbox.ACLOpGrantWrite:
			if firstAllow < 0 {
				firstAllow = i
			}
		}
	}
	if denyCount < 2 || firstAllow < 0 || lastDeny >= firstAllow {
		t.Fatalf("materialize order wrong (deny must precede allow): calls=%+v", calls)
	}
	if !rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatal("secret deny holder not materialized")
	}
	// sandbox_leases 持久化：revision 对齐、行绑定 task/attempt/principal/path。
	rows, savedRev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || savedRev != plan.Revision || len(rows) != 4 {
		t.Fatalf("persisted rows=%d rev=%d err=%v (plan rev=%d)", len(rows), savedRev, err, plan.Revision)
	}
	writeRows, readRows := 0, 0
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, task.ID, 1)
	for _, r := range rows {
		if r.TaskID != task.ID || r.Attempt != 1 || r.Principal != sandbox.AttemptPrincipal(task.ID, 1) ||
			r.State != string(sandbox.LeaseActive) {
			t.Fatalf("persisted row wrong: %+v", r)
		}
		switch {
		case r.Resource == "path:"+work:
			writeRows++
		case strings.Contains(strings.ToLower(r.Resource), strings.ToLower(task.ID)) && strings.Contains(strings.ToLower(r.Resource), "attempt-1"):
			readRows++
		default:
			t.Fatalf("persisted row has unexpected resource: %+v", r)
		}
	}
	if writeRows != 3 || readRows != 1 {
		t.Fatalf("persisted rows write=%d read=%d want 3/1 (%+v private=%s)", writeRows, readRows, rows, privateRoot)
	}
	// ContractPlan / PlanDigest 与 M5-1/M5-2b 握手口径一致。
	cplan, err := rt.leases.ContractPlan()
	if err != nil {
		t.Fatalf("ContractPlan: %v", err)
	}
	if cplan.Revision != plan.Revision || len(cplan.Grants) != 4 {
		t.Fatalf("contract plan=%+v", cplan)
	}
	if werr := contract.ValidateLeasePlan(cplan); werr != nil {
		t.Fatalf("contract validate: %+v", werr)
	}
	digest, err := contract.PlanDigest(cplan)
	if err != nil || digest == "" {
		t.Fatalf("PlanDigest=%q err=%v", digest, err)
	}
	state, werr := contract.ApplyLeasePlanState(
		contract.AppliedLeasePlanState{Revision: cplan.Revision, Digest: digest},
		contract.ApplyLeasePlanRequest{RequestID: "auto-lease-hs", Plan: cplan, ExpectedAppliedRevision: cplan.Revision})
	if werr != nil || state.Revision != cplan.Revision || state.Digest != digest {
		t.Fatalf("handshake state=%+v werr=%+v", state, werr)
	}
	// provider/fs-helper 在物化之后才可启动；真实同句柄 FilesystemService 可在租约内写入、租约外拒绝。
	tf, err := rt.provider.TaskFilesystemFor(task)
	if err != nil || tf == nil || !tf.IsFsHelperBacked() {
		t.Fatalf("provider TaskFilesystemFor: tf=%v err=%v", tf, err)
	}
	inside := filepath.Join(work, "inside.txt")
	if _, err := tf.WriteFile(context.Background(), inside, []byte("ok")); err != nil {
		t.Fatalf("write inside lease via fs-helper: %v", err)
	}
	if b, err := os.ReadFile(inside); err != nil || string(b) != "ok" {
		t.Fatalf("inside file not written: %q err=%v", string(b), err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if _, err := tf.WriteFile(context.Background(), outside, []byte("no")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside write err=%v want %s", err, sandbox.FsCodeOutOfLease)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("outside file created: %v", err)
	}
	// 重开 PersistentLeaseManager：revision/plan/digest 保持。
	reopened, err := sandbox.OpenPersistentLeaseManager(store.SandboxLeaseRepo(), time.Now)
	if err != nil {
		t.Fatalf("reopen lease manager: %v", err)
	}
	if reopened.CurrentRevision() != plan.Revision || len(reopened.Plan().Grants) != 4 {
		t.Fatalf("reopened rev=%d plan=%+v", reopened.CurrentRevision(), reopened.Plan())
	}
	reopenedPlan, err := reopened.ContractPlan()
	if err != nil {
		t.Fatal(err)
	}
	reopenedDigest, err := contract.PlanDigest(reopenedPlan)
	if err != nil || reopenedDigest != digest {
		t.Fatalf("reopened digest=%q want %q err=%v", reopenedDigest, digest, err)
	}
}

func TestSandboxAutoLease_MissingProviderBackendPolicyFailClosed(t *testing.T) {
	// 缺 ACL backend：装配阶段 fail-closed。
	store, dataRoot := newWiringTestStore(t)
	opts := autoLeaseWiringOpts(store, dataRoot, nil, autoLeaseTestPolicy())
	if rt, err := AssembleSandboxRuntime(context.Background(), opts); rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("missing backend rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
	// 缺 provider：装配阶段 fail-closed。
	store, dataRoot = newWiringTestStore(t)
	opts = autoLeaseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
	opts.ProviderBuilder = nil
	opts.HelperExe = filepath.Join(dataRoot, "missing-fs-helper.exe")
	if rt, err := AssembleSandboxRuntime(context.Background(), opts); rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeProviderUnavailable {
		t.Fatalf("missing provider rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}

	// 任务启动期缺 secret policy：fail-closed，无 agent/无卡/无 hook settings/无 lease/ACL。
	for _, tc := range []struct {
		name   string
		mutate func(rt *SandboxRuntime)
		policy func(*model.Task) ([]sandbox.DenySpec, error)
		code   string
	}{
		{"secret-policy", nil, nil, SandboxWiringCodeSecretPolicyMissing},
		{"provider", func(rt *SandboxRuntime) { rt.provider = nil }, autoLeaseTestPolicy(), SandboxWiringCodeProviderUnavailable},
		{"provider-helper-missing", func(rt *SandboxRuntime) {
			rt.provider = NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
				HelperExe: filepath.Join(t.TempDir(), "missing-helper.exe"),
				PlanFor:   rt.PlanForTask,
			})
		}, autoLeaseTestPolicy(), SandboxWiringCodeProviderUnavailable},
		{"backend", func(rt *SandboxRuntime) { rt.apply.Backend = nil }, autoLeaseTestPolicy(), SandboxWiringCodeACLBackendUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newWiringTestStore(t)
			backend := sandbox.NewFakeACLBackend()
			opts := autoLeaseWiringOpts(store, dataRoot, backend, tc.policy)
			rt, err := AssembleSandboxRuntime(context.Background(), opts)
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			if tc.mutate != nil {
				tc.mutate(rt)
			}
			runner := newWiringRunner(store)
			rt.AttachTaskRunner(runner)
			work := t.TempDir()
			task := makeAutoLeaseTask(t, store, work)
			runner.run(context.Background(), task, "")
			got, _ := store.Get(task.ID)
			if got == nil || got.Status != model.TaskFailed {
				t.Fatalf("status=%v want failed", got)
			}
			if got.FailureClass != model.FailureClassSandboxInitFailed {
				t.Fatalf("FailureClass=%q want %s", got.FailureClass, model.FailureClassSandboxInitFailed)
			}
			if !strings.Contains(got.Error, tc.code) {
				t.Fatalf("Error=%q want code %q", got.Error, tc.code)
			}
			if got.CurrentDecision != nil {
				t.Fatalf("must not show approval card: %+v", got.CurrentDecision)
			}
			if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
				t.Fatalf("hook settings written despite failure: %v", err)
			}
			if rt.leases.CurrentRevision() != 0 || len(rt.leases.Plan().Grants) != 0 {
				t.Fatalf("lease/revision advanced: rev=%d plan=%+v", rt.leases.CurrentRevision(), rt.leases.Plan())
			}
			if len(backend.Entries()) != 0 || len(rt.secrets.Snapshot()) != 0 {
				t.Fatalf("ACL/secret state leaked: entries=%+v secrets=%+v", backend.Entries(), rt.secrets.Snapshot())
			}
			if rows, rev, _ := store.SandboxLeaseRepo().ListSandboxLeases(); len(rows) != 0 || rev != 0 {
				t.Fatalf("persisted lease rows leaked: rows=%d rev=%d", len(rows), rev)
			}
		})
	}
}

func TestSandboxAutoLease_SecretErrorRedactedNoPartialState(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	secret := "sk-AUTOSECRET1234567890"
	backend.SetFailure(func(op, principal, path string) error {
		if op == sandbox.ACLOpGrantWrite {
			return errors.New("allow backend failed token=" + secret)
		}
		return nil
	})
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)
	task := makeAutoLeaseTask(t, store, work)
	runner.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskFailed || got.FailureClass != model.FailureClassSandboxInitFailed {
		t.Fatalf("task=%+v want failed/%s", got, model.FailureClassSandboxInitFailed)
	}
	if !strings.Contains(got.Error, SandboxWiringCodeLeaseMaterialize) {
		t.Fatalf("Error=%q want code %s", got.Error, SandboxWiringCodeLeaseMaterialize)
	}
	if strings.Contains(got.Error, secret) {
		t.Fatalf("task error leaked secret: %q", got.Error)
	}
	for _, ev := range got.Events {
		if strings.Contains(ev.Text, secret) {
			t.Fatalf("task event leaked secret: %+v", ev)
		}
	}
	if got.CurrentDecision != nil {
		t.Fatalf("must not show approval card: %+v", got.CurrentDecision)
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings written despite failure: %v", err)
	}
	if rt.leases.CurrentRevision() != 0 || len(rt.leases.Plan().Grants) != 0 {
		t.Fatalf("revision/plan advanced on failure: rev=%d plan=%+v", rt.leases.CurrentRevision(), rt.leases.Plan())
	}
	if len(backend.Entries()) != 0 || len(rt.secrets.Snapshot()) != 0 {
		t.Fatalf("partial ACL/secret state leaked: entries=%+v secrets=%+v", backend.Entries(), rt.secrets.Snapshot())
	}

	// 秘密 deny 路径非法：结构化失败传播且不推进 revision。
	store2, dataRoot2 := newWiringTestStore(t)
	work2 := t.TempDir()
	badPolicy := autoLeaseTestPolicy(sandbox.DenySpec{Path: "", DenyRead: true})
	backend2 := sandbox.NewFakeACLBackend()
	rt2, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store2, dataRoot2, backend2, badPolicy))
	if err != nil {
		t.Fatal(err)
	}
	defer rt2.Close()
	runner2 := newWiringRunner(store2)
	rt2.AttachTaskRunner(runner2)
	task2 := makeAutoLeaseTask(t, store2, work2)
	runner2.run(context.Background(), task2, "")
	got2, _ := store2.Get(task2.ID)
	if got2 == nil || got2.Status != model.TaskFailed || got2.FailureClass != model.FailureClassSandboxInitFailed {
		t.Fatalf("bad secret path task=%+v", got2)
	}
	if !strings.Contains(got2.Error, sandbox.ReasonInvalidPath) {
		t.Fatalf("Error=%q want %s", got2.Error, sandbox.ReasonInvalidPath)
	}
	if rt2.leases.CurrentRevision() != 0 || len(backend2.Entries()) != 0 || len(rt2.secrets.Snapshot()) != 0 {
		t.Fatalf("bad secret path leaked state: rev=%d entries=%+v secrets=%+v",
			rt2.leases.CurrentRevision(), backend2.Entries(), rt2.secrets.Snapshot())
	}
	if _, err := os.Stat(filepath.Join(work2, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings written despite bad secret path: %v", err)
	}
}

func TestSandboxAutoLease_TerminalStatesRetainUntilDestroy(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(tr *TaskRunner, id string)
	}{
		{"cancel", func(tr *TaskRunner, id string) { _ = tr.Cancel(id) }},
		{"fail", func(tr *TaskRunner, id string) { tr.failTask(id, "boom") }},
		{"complete", func(tr *TaskRunner, id string) { tr.completeTask(id, "done") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, dataRoot := newWiringTestStore(t)
			work := t.TempDir()
			_, spec := newAutoLeaseSecretDir(t)
			backend := sandbox.NewFakeACLBackend()
			rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			runner := newWiringRunner(store)
			rt.AttachTaskRunner(runner)
			task := makeAutoLeaseTask(t, store, work)
			if _, err := store.Update(task.ID, func(t *model.Task) bool {
				t.Status = model.TaskRunning
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
				t.Fatalf("EnsureTaskReady: %v", err)
			}
			if len(rt.leases.Plan().Grants) != 4 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
				t.Fatalf("precondition materialize missing: plan=%+v entries=%+v", rt.leases.Plan(), backend.Entries())
			}
			tc.run(runner, task.ID)
			got, _ := store.Get(task.ID)
			if got == nil || got.Status == model.TaskRunning {
				t.Fatalf("task status=%v want terminal", got)
			}
			// 2.4：终态只回 idle，保留 lease/ACL/secret/attempt 供续问复用。
			if len(rt.leases.Plan().Grants) != 4 {
				t.Fatalf("terminal %s revoked lease without destroy: %+v", tc.name, rt.leases.Plan())
			}
			if !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
				!rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
				t.Fatalf("terminal %s dropped ACL/secret without destroy: entries=%+v secrets=%+v",
					tc.name, backend.Entries(), rt.secrets.Snapshot())
			}
			if !rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
				t.Fatalf("terminal %s retired attempt without destroy", tc.name)
			}
			if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
				t.Fatalf("terminal %s phase=%q want idle", tc.name, ph)
			}
			// 显式销毁才执行 0.1 清理顺序（泄露 hook/锁/ACL/secret/retire）。
			if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
				t.Fatalf("DestroySandboxTask: %v", err)
			}
			if len(rt.leases.Plan().Grants) != 0 {
				t.Fatalf("lease not revoked on destroy %s: %+v", tc.name, rt.leases.Plan())
			}
			if backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) {
				t.Fatalf("principal not reclaimed on destroy %s: %+v", tc.name, backend.Entries())
			}
			if rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
				t.Fatalf("secret holder not released on destroy %s", tc.name)
			}
			if rt.attempts.IsActive(sandbox.NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)) {
				t.Fatalf("attempt not retired on destroy %s", tc.name)
			}
		})
	}
}

func TestSandboxAutoLease_AttemptNextNewLeaseRejectsOld(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work1 := t.TempDir()
	work2 := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)

	src, err := store.Create(&model.Task{
		ID: "task-auto-a1", LogicalTaskID: "lt-auto", Attempt: 1,
		ProjectID: "p-auto-attempt", ProjectPath: t.TempDir(), WorktreePath: work1,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), src); err != nil {
		t.Fatalf("EnsureTaskReady a1: %v", err)
	}
	plan1, err := rt.PlanForTask(src)
	if err != nil {
		t.Fatal(err)
	}
	rev1 := plan1.Revision
	oldLeaseID := plan1.Grants[0].LeaseID
	// 2.4：失败终态只回 idle 保留资源；显式销毁/接替（API Attempt+1 路径）才回收。
	runner.failTask(src.ID, "boom")
	if len(rt.leases.Plan().Grants) != 4 {
		t.Fatalf("failed terminal must retain lease until destroy: %+v", rt.leases.Plan())
	}
	if err := runner.DestroySandboxTask(src.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask old attempt: %v", err)
	}
	if len(rt.leases.Plan().Grants) != 0 {
		t.Fatalf("old lease not revoked on destroy: %+v", rt.leases.Plan())
	}

	res, err := CreateNextAttempt(context.Background(), store, nil, src.ID, AttemptCreateOptions{})
	if err != nil {
		t.Fatalf("CreateNextAttempt: %v", err)
	}
	next := res.Task
	if next == nil || next.ID == src.ID || next.Attempt != 2 || next.LogicalTaskID != "lt-auto" {
		t.Fatalf("new attempt identity wrong: %+v", next)
	}
	if next.WorktreePath != "" || next.AttemptBaseRef == nil || next.AttemptBaseRef.SourceTaskID != src.ID {
		t.Fatalf("new attempt should not inherit worktree/root: %+v", next)
	}
	updatedNext, err := store.Update(next.ID, func(x *model.Task) bool {
		x.WorktreePath = work2
		return true
	})
	if err != nil || updatedNext == nil {
		t.Fatalf("update next worktree: %v", err)
	}
	next = updatedNext
	// 新 Attempt 使用新 worktree/新 lease/新 principal，不继承旧 lease/根。
	if err := rt.EnsureTaskReady(context.Background(), next); err != nil {
		t.Fatalf("EnsureTaskReady a2: %v", err)
	}
	plan2, err := rt.PlanForTask(next)
	if err != nil {
		t.Fatalf("PlanForTask a2: %v", err)
	}
	if plan2.Revision <= rev1 || len(plan2.Grants) != 4 {
		t.Fatalf("new attempt plan=%+v rev1=%d", plan2, rev1)
	}
	nextPrivate := sandbox.TaskPrivateRoot(dataRoot, next.ID, 2)
	nextReads := 0
	for _, g := range plan2.Grants {
		if g.TaskID != next.ID || g.Attempt != 2 || g.LogicalTaskID != "lt-auto" ||
			g.Principal != sandbox.AttemptPrincipal(next.ID, 2) || g.LeaseID == oldLeaseID {
			t.Fatalf("new attempt grant wrong: %+v", g)
		}
		if g.Operation == sandbox.OperationRead {
			if !sameTestPath(g.Resource.Value, nextPrivate) {
				t.Fatalf("new attempt read grant root=%q want %q", g.Resource.Value, nextPrivate)
			}
			nextReads++
			continue
		}
		if !sameTestPath(g.Resource.Value, work2) {
			t.Fatalf("new attempt write grant wrong: %+v", g)
		}
	}
	if nextReads != 1 {
		t.Fatalf("new attempt read grants=%d want 1: %+v", nextReads, plan2.Grants)
	}
	if st, ok := rt.leases.LeaseStatusOf(oldLeaseID); !ok || st.State != sandbox.LeaseRevoked {
		t.Fatalf("old lease not revoked: %+v ok=%v", st, ok)
	}
	// 旧身份/旧 lease 查询拒绝（attempt_inactive），即使伪造旧请求。
	oldCheck := rt.leases.CheckLease(sandbox.LeaseCheckRequest{
		TaskID: src.ID, LogicalTaskID: "lt-auto", Attempt: 1,
		Principal: sandbox.AttemptPrincipal(src.ID, 1),
		Resource:  sandbox.Resource{Kind: "path", Value: work1},
		Operation: sandbox.OperationWrite,
	})
	if oldCheck.Allowed || oldCheck.Verdict != sandbox.OutOfLease {
		t.Fatalf("old attempt lease check must be rejected: %+v", oldCheck)
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(src.ID, 1)) {
		t.Fatalf("old attempt ACL principal not reclaimed: %+v", backend.Entries())
	}
	if !backend.HasPrincipal(sandbox.AttemptPrincipal(next.ID, 2)) {
		t.Fatalf("new attempt ACL principal missing: %+v", backend.Entries())
	}
	if rt.secrets.HasHolder(sandbox.SecretHolder(src.ID, 1)) {
		t.Fatal("old secret holder still held")
	}
	if !rt.secrets.HasHolder(sandbox.SecretHolder(next.ID, 2)) {
		t.Fatal("new secret holder missing")
	}
	// 旧根不能用于新 Attempt（跨 Attempt 根拒绝）。
	if _, err := rt.leases.Grant(sandbox.LeaseGrant{
		LeaseID: "lease-cross-root", LogicalTaskID: "lt-auto", TaskID: next.ID, Attempt: 2,
		Principal: sandbox.AttemptPrincipal(next.ID, 2),
		Resource:  sandbox.Resource{Kind: "path", Value: work1},
		Operation: sandbox.OperationWrite, PolicyVersion: model.SandboxPolicyVersion,
	}); err == nil || sandbox.ReasonCode(err) != sandbox.ReasonCrossAttemptRoot {
		t.Fatalf("new attempt old root err=%v code=%q want %s", err, sandbox.ReasonCode(err), sandbox.ReasonCrossAttemptRoot)
	}
}

func TestSandboxAutoLease_RunACPMaterializesBeforeAgentAndRetainsUntilDestroy(t *testing.T) {
	requireGit(t)
	store, dataRoot := newWiringTestStore(t)
	t.Setenv("PIEQI_HOME", dataRoot)
	repo := initRepo(t, t.TempDir(), "main")
	_, spec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := NewTaskRunner(zap.NewNop(), store, NewWorktreeManager(zap.NewNop(), t.TempDir()), NewEventBus(),
		NewHookService(time.Second), "", "bypassPermissions", false, os.Args[0], 39998, []string{"Bash"}, 60, 0)
	runner.SetClaudeTransport(agent.TransportPrint)
	fake := newFakeAgentRunner(fakeScript{block: true}, false)
	runner.SetAgentManager(fake, true, 0)
	rt.AttachTaskRunner(runner)

	task, err := store.Create(&model.Task{
		ProjectID: "p-auto-acp", ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	runner.Start(context.Background(), task)
	a := waitACPAdapter(t, fake, task.ID)
	<-a.sendPromptStarted

	// agent Open 之前已完成 LeasePlan 生成/物化；fake 收到的 sandboxFS 非空（helper 在物化后启动）。
	call := fake.openCallAt(0)
	if !call.sandbox || call.sandboxFS == nil {
		t.Fatalf("agent opened without sandbox fs after materialization: %+v", call)
	}
	plan, err := rt.PlanForTask(task)
	if err != nil || len(plan.Grants) != 4 {
		t.Fatalf("plan after runACP start=%+v err=%v", plan, err)
	}
	if !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) || !rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("materialization missing before agent: entries=%+v secrets=%+v", backend.Entries(), rt.secrets.Snapshot())
	}
	calls := backend.Calls()
	firstAllow, lastDeny := -1, -1
	for i, c := range calls {
		switch c.Op {
		case sandbox.ACLOpGrantDenyRead, sandbox.ACLOpGrantDenyWrite:
			lastDeny = i
		case sandbox.ACLOpGrantWrite:
			if firstAllow < 0 {
				firstAllow = i
			}
		}
	}
	if lastDeny < 0 || firstAllow < 0 || lastDeny >= firstAllow {
		t.Fatalf("deny before allow violated in runACP path: calls=%+v", calls)
	}
	// 2.4：取消只取消当前轮并回 idle；lease/ACL/secret/会话保留供后续续问复用。
	if err := runner.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitRunACPDone(t, store, task.ID)
	if len(rt.leases.Plan().Grants) != 4 || !backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		!rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("runACP cancel must retain sandbox resources: plan=%+v entries=%+v secrets=%+v",
			rt.leases.Plan(), backend.Entries(), rt.secrets.Snapshot())
	}
	if fake.Adapter(task.ID) == nil {
		t.Fatal("runACP cancel must keep ACP session alive for multi-turn reuse")
	}
	if ph := runner.SandboxLifecyclePhase(task.ID); ph != string(sandboxPhaseIdle) {
		t.Fatalf("runACP cancel phase=%q want idle", ph)
	}
	// 显式销毁才清理 lease/ACL/secret/会话。
	if err := runner.DestroySandboxTask(task.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("DestroySandboxTask: %v", err)
	}
	if len(rt.leases.Plan().Grants) != 0 || backend.HasPrincipal(sandbox.AttemptPrincipal(task.ID, 1)) ||
		rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatalf("runACP destroy cleanup incomplete: plan=%+v entries=%+v secrets=%+v",
			rt.leases.Plan(), backend.Entries(), rt.secrets.Snapshot())
	}
	if fake.Adapter(task.ID) != nil {
		t.Fatal("runACP destroy must close agent session")
	}
}

func TestSandboxAutoLease_NonSandboxUnchangedAndRestartReconcile(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	backend := sandbox.NewFakeACLBackend()
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy()))
	if err != nil {
		t.Fatal(err)
	}
	plainWork := t.TempDir()
	plain, err := store.Create(&model.Task{
		ProjectID: "p-plain", ProjectPath: plainWork, WorktreePath: plainWork, Prompt: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), plain); err != nil {
		t.Fatalf("non-sandbox EnsureTaskReady err=%v", err)
	}
	if err := rt.MaterializeTaskLease(context.Background(), plain); err != nil {
		t.Fatalf("non-sandbox MaterializeTaskLease err=%v", err)
	}
	if rt.leases.CurrentRevision() != 0 || len(backend.Entries()) != 0 || len(rt.secrets.Snapshot()) != 0 {
		t.Fatalf("non-sandbox triggered sandbox materialization: rev=%d entries=%+v secrets=%+v",
			rt.leases.CurrentRevision(), backend.Entries(), rt.secrets.Snapshot())
	}

	// 自动生成的活跃 lease 持久化；重启对账只回收孤儿、不误伤活跃。
	work1, work2 := t.TempDir(), t.TempDir()
	task1 := makeAutoLeaseTask(t, store, work1)
	task2 := makeAutoLeaseTask(t, store, work2)
	if err := rt.EnsureTaskReady(context.Background(), task1); err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task2); err != nil {
		t.Fatal(err)
	}
	// 2.4：重启孤儿对账同时清理孤儿 Attempt 私有配置根（不误删活跃 Attempt）。
	root1 := sandbox.TaskPrivateRoot(dataRoot, task1.ID, 1)
	root2 := sandbox.TaskPrivateRoot(dataRoot, task2.ID, 1)
	for _, root := range []string{root1, root2} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	// 仅 task1 仍活跃；task2 视为孤儿。
	backend2 := sandbox.NewFakeACLBackend()
	for _, p := range []string{sandbox.AttemptPrincipal(task1.ID, 1), sandbox.AttemptPrincipal(task2.ID, 1)} {
		if err := backend2.GrantWrite(p, work1); err != nil {
			t.Fatal(err)
		}
	}
	opts2 := autoLeaseWiringOpts(store, dataRoot, backend2, autoLeaseTestPolicy())
	opts2.ActiveAttempts = []sandbox.ActiveAttempt{{TaskID: task1.ID, Attempt: 1}}
	rt2, err := AssembleSandboxRuntime(context.Background(), opts2)
	if err != nil {
		t.Fatalf("reassemble after restart: %v", err)
	}
	defer rt2.Close()
	plan1, err := rt2.PlanForTask(task1)
	if err != nil || len(plan1.Grants) != 4 {
		t.Fatalf("active task lease harmed after reconcile: plan=%+v err=%v", plan1, err)
	}
	if !backend2.HasPrincipal(sandbox.AttemptPrincipal(task1.ID, 1)) {
		t.Fatal("active task ACL principal reclaimed by reconcile")
	}
	if backend2.HasPrincipal(sandbox.AttemptPrincipal(task2.ID, 1)) {
		t.Fatal("orphan task ACL principal not reclaimed")
	}
	if _, err := rt2.PlanForTask(task2); SandboxWiringErrorCode(err) != SandboxWiringCodeLeaseMissing {
		t.Fatalf("orphan task should have no active lease: %v code=%q", err, SandboxWiringErrorCode(err))
	}
	if !rt2.attempts.IsActive(sandbox.NewAttemptIdentity(task1.EffectiveLogicalTaskID(), task1.ID, 1)) {
		t.Fatal("active attempt not restored by reconcile")
	}
	rows, rev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || rev == 0 {
		t.Fatalf("persisted rows after reconcile: rev=%d err=%v", rev, err)
	}
	orphanRows := 0
	for _, r := range rows {
		if r.TaskID == task2.ID && r.State == string(sandbox.LeaseOrphan) {
			orphanRows++
		}
	}
	if orphanRows != 4 {
		t.Fatalf("orphan lease rows=%d want 4 (rows=%+v)", orphanRows, rows)
	}
	if _, err := os.Stat(root2); !os.IsNotExist(err) {
		t.Fatalf("orphan attempt private root not cleaned on startup reconcile: %v", err)
	}
	if _, err := os.Stat(root1); err != nil {
		t.Fatalf("active attempt private root removed by startup reconcile: %v", err)
	}
}

func mustRowsForTask(t *testing.T, ts *TaskStore, taskID string) []store.SandboxLeaseRow {
	t.Helper()
	rows, _, err := ts.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil {
		t.Fatal(err)
	}
	var out []store.SandboxLeaseRow
	for _, r := range rows {
		if r.TaskID == taskID {
			out = append(out, r)
		}
	}
	return out
}
