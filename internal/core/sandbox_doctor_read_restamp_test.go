package core

import (
	"context"
	"sync/atomic"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
)

// wiringDoctorWipingReadsProbes 模拟真实 doctor 探针 cleanupGrant 的副作用：
// `srt-win acl revoke --holder-pid <shared-holder>` 按 holder 全量清掉会话读授权
// （含所有任务已物化的 OperationRead 租约）。探针本身返回健康结果。
func wiringDoctorWipingReadsProbes(backend *sandbox.FakeACLBackend, wipes *atomic.Int32) []doctor.Probe {
	specs := doctor.StandardProbeSpecs()
	out := make([]doctor.Probe, 0, len(specs))
	for i, spec := range specs {
		s := spec
		wipe := i == 0
		out = append(out, doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
			if wipe {
				backend.RevokeHolderSessionReads()
				if wipes != nil {
					wipes.Add(1)
				}
			}
			return doctor.Outcome{
				Status:       doctor.StatusPass,
				Evidence:     "fake pass",
				DenialSource: s.DenialSource,
				Samples:      []doctor.SampleSummary{{Name: s.Name, Expected: "ok", Observed: "ok", Count: 1, OK: true}},
			}
		}))
	}
	return out
}

// 回归：任何 doctor 调用（含 EnsureTaskReady 每次重验）都不得让已物化任务的私有根
// 读授权丢失；多任务下 doctor 抹掉的读授权也必须全局恢复。修复前第二次
// EnsureTaskReady 走 Materialize fastPath 跳过 GrantRead，读 ACE 缺失 → 红。
func TestSandboxDoctor_ReadLeaseRestoredAfterEnsureTaskReadyAndMultiTask(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	backend := sandbox.NewFakeACLBackend()
	var wipes atomic.Int32
	opts := baseWiringOpts(store, dataRoot, backend, wiringDoctorWipingReadsProbes(backend, &wipes))
	opts.SecretDenyPolicy = autoLeaseTestPolicy()
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()

	mkTask := func(name string) *model.Task {
		work := t.TempDir()
		task, err := store.Create(&model.Task{
			ProjectID: "p-" + name, ProjectPath: work, WorktreePath: work,
			Prompt: name, Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox,
		})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	assertReadACE := func(stage string, task *model.Task) {
		t.Helper()
		principal := sandbox.AttemptPrincipal(task.ID, task.EffectiveAttempt())
		root := sandbox.TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())
		if !backend.HasEntry(principal, root, sandbox.ACLAccessRead) {
			t.Fatalf("%s: read lease missing for private root (%s / %s); entries=%+v", stage, principal, root, backend.Entries())
		}
		for _, e := range backend.Entries() {
			if e.Principal == principal && e.Path == root && e.Access == sandbox.ACLAccessWrite {
				t.Fatalf("%s: private root must stay read-only (auth/models/settings unwritable): %+v", stage, e)
			}
		}
	}

	taskA := mkTask("restamp-a")
	if err := rt.EnsureTaskReady(context.Background(), taskA); err != nil {
		t.Fatalf("EnsureTaskReady A #1: %v", err)
	}
	assertReadACE("after EnsureTaskReady A #1", taskA)

	// doctor cleanupGrant 等价 holder 级 revoke：读 ACE 被清空。
	backend.RevokeHolderSessionReads()
	if backend.HasEntry(sandbox.AttemptPrincipal(taskA.ID, 1), sandbox.TaskPrivateRoot(dataRoot, taskA.ID, 1), sandbox.ACLAccessRead) {
		t.Fatal("test precondition: simulated holder revoke did not clear read grant")
	}
	before := wipes.Load()
	if err := rt.EnsureTaskReady(context.Background(), taskA); err != nil {
		t.Fatalf("EnsureTaskReady A #2: %v", err)
	}
	if wipes.Load() <= before {
		t.Fatal("doctor probes did not run on second EnsureTaskReady")
	}
	assertReadACE("after EnsureTaskReady A #2 (doctor wipe + restamp)", taskA)

	// 多任务：doctor 再次清空所有任务读授权；EnsureTaskReady(B) 后 A/B 读授权都必须在。
	taskB := mkTask("restamp-b")
	if err := rt.EnsureTaskReady(context.Background(), taskB); err != nil {
		t.Fatalf("EnsureTaskReady B: %v", err)
	}
	assertReadACE("after EnsureTaskReady B (task A global restore)", taskA)
	assertReadACE("after EnsureTaskReady B (task B materialize)", taskB)
}
