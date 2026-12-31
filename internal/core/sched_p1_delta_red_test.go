package core

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// 改前红：doctor 不健康时，需求票应退回 planned 并由调度门禁跳过，而不是逐票 failed。
func TestDoctorUnhealthy_RequirementTicketDefersToPlanned(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	failBackend := &atomic.Bool{}
	rt, err := AssembleSandboxRuntime(context.Background(), baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(failBackend)))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)
	rs := NewRequirementStore(store.Backend())
	rs.SetTaskStore(store)
	runner.SetRequirementStore(rs)
	repo := t.TempDir()
	req, err := rs.Create(&model.Requirement{Title: "r", ProjectPath: repo, SandboxEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.Create(&model.Task{
		ProjectID: req.ProjectID, RequirementID: req.ID, ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: agent.AgentClaude, Role: model.RoleTest,
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	failBackend.Store(true)
	runner.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskPlanned {
		t.Fatalf("doctor unhealthy must defer requirement ticket to planned, got status=%v error=%q", got.Status, got.Error)
	}
	if len(store.List()) != 1 {
		t.Fatalf("doctor unhealthy must not spawn fix ticket, tasks=%d", len(store.List()))
	}

	planned, err := store.Create(&model.Task{
		ProjectID: req.ProjectID, RequirementID: req.ID, ProjectPath: repo, WorktreePath: repo,
		Prompt: "p2", Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox,
		Status: model.TaskPlanned,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := 0
	runner.startPlannedFn = func(context.Context, *model.Task) { started++ }
	skips := runner.startPlannedTasks(req.ID, []*model.Task{planned})
	if len(skips) != 1 || skips[0].TaskID != planned.ID || skips[0].Reason != "sandbox_doctor_unhealthy" {
		t.Fatalf("skips=%+v, want reason sandbox_doctor_unhealthy", skips)
	}
	if started != 0 {
		t.Fatalf("doctor-unhealthy planned ticket must not start, started=%d", started)
	}
}

// 改前红：同仓沙箱会话锁被占用时，planned 票经 Start 必须保持 planned（Attempt 路径不再直起）。
func TestStart_PlannedSandboxRepoBusyStaysPlanned(t *testing.T) {
	repo := t.TempDir()
	tr, store, _, _ := newTestTaskRunner(t)
	if _, err := store.Create(mixedTask("sb-active", repo, true, model.TaskRunning)); err != nil {
		t.Fatal(err)
	}
	planned, err := store.Create(&model.Task{
		ID: "sb-planned-start", Status: model.TaskPlanned, Prompt: "p", Agent: "codebuddy",
		SandboxMode: model.SandboxModeSandbox,
		ProjectID:   "p-req", ProjectPath: repo, WorktreePath: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), planned)
	time.Sleep(50 * time.Millisecond)
	got, _ := store.Get(planned.ID)
	if got == nil || got.Status != model.TaskPlanned {
		t.Fatalf("busy repo planned ticket must stay planned, got status=%v error=%q", got.Status, got.Error)
	}
}

// 改前红：run 启动前门返回 sandbox_repo_session_busy 时，需求票应退回 planned 并留下等待观测。
func TestRun_RepoSessionBusyDefersToPlannedWithWaitObservation(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	tr.SetClaudeTransport(agent.TransportPrint)
	rs := NewRequirementStore(store.Backend())
	rs.SetTaskStore(store)
	tr.SetRequirementStore(rs)
	tr.SetSandboxPreStartGate(func(context.Context, *model.Task) error {
		return &SandboxWiringError{Code: SandboxWiringCodeRepoSessionBusy, Detail: "holder task active"}
	})
	repo := t.TempDir()
	req, _ := rs.Create(&model.Requirement{Title: "r", ProjectPath: repo, SandboxEnabled: true})
	task, err := store.Create(&model.Task{
		ProjectID: req.ProjectID, RequirementID: req.ID, ProjectPath: repo, WorktreePath: repo,
		Prompt: "p", Agent: agent.AgentClaude, Role: model.RoleTest,
		SandboxMode: model.SandboxModeSandbox, Status: model.TaskRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskPlanned {
		t.Fatalf("repo session busy must defer to planned, got status=%v error=%q", got.Status, got.Error)
	}
	found := false
	for _, ev := range got.Events {
		if ev.Type == model.EventStatus && strings.Contains(ev.Text, "沙箱会话锁") {
			found = true
		}
	}
	if !found {
		t.Fatalf("deferral must record observable wait event, events=%+v", got.Events)
	}
}

// 改前红：默认项目锁等待上限不得仍为 30s（长 turn 期间不应到点就 failed）。
func TestProjectLockDefaultQueueTimeoutLongerThan30s(t *testing.T) {
	if DefaultProjectLockTimeout <= 30*time.Second {
		t.Fatalf("DefaultProjectLockTimeout=%s still fails directly at 30s", DefaultProjectLockTimeout)
	}
}

// 改前红：infra 分类扩展（lock/network 等）表驱动。
func TestIsInfraFailure_ExtendedCategories(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		{"doctor", "sandbox wiring failed [sandbox_doctor_unhealthy]: required probe backend.available reason=token_probe_failed", true},
		{"lock repo session timeout", "sandbox wiring failed [sandbox_repo_session_timeout]: acquire sandbox repo session lock failed", true},
		{"lock project timeout", "project lock timeout: /repo", true},
		{"account lock", "sandbox wiring failed [sandbox_account_locked]: token_probe_account_locked", true},
		{"prompt cancelled", "prompt cancelled", true},
		{"quota", "agent run: acp: prompt: code -32003: Quota exceeded: 429", true},
		{"network", "dial tcp 127.0.0.1:443: connect: connection refused", true},
		{"test FAIL", "test report: FAIL", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isInfraFailure(tc.msg); got != tc.want {
				t.Fatalf("isInfraFailure(%q)=%v want %v", tc.msg, got, tc.want)
			}
		})
	}
}

// 改前红：fix 票启动前应记录环境探针事件（当前完全没有）。
func TestFixTicket_EnvProbeRecorded(t *testing.T) {
	tr, store, _, fake := newACPTestRunner(t, fakeScript{deltaText: "fixed"}, false)
	wt := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "proj-fix", ProjectPath: wt, WorktreePath: wt,
		Prompt: "fix bug", Role: model.RoleFix, Agent: agent.AgentClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, store, task.ID)
	got := getTask(t, store, task.ID)
	found := false
	for _, ev := range got.Events {
		if ev.Type == model.EventStatus && strings.Contains(ev.Text, "环境探针") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fix ticket missing env probe event: %+v", got.Events)
	}
	if fake.runCount() == 0 {
		t.Fatal("env probe must not prevent agent from running")
	}
}
