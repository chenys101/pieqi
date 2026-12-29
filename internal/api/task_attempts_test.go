package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/core"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"github.com/chenys101/pieqi/sandboxd/doctor"
)

type attemptRespDTO struct {
	Task           *model.Task           `json:"task"`
	TaskID         string                `json:"task_id"`
	LogicalTaskID  string                `json:"logical_task_id"`
	Attempt        int                   `json:"attempt"`
	PreviousTaskID string                `json:"previous_task_id"`
	Idempotent     bool                  `json:"idempotent"`
	AttemptBaseRef *model.AttemptBaseRef `json:"attempt_base_ref"`
	Error          string                `json:"error"`
	Code           string                `json:"code"`
}

func seedFailedAttemptTask(t *testing.T, env *g5g6APITestEnv, projectPath string) *model.Task {
	t.Helper()
	task, err := env.store.Create(&model.Task{
		Source: model.SourceHTTP, Agent: "claude",
		ProjectID: "p", ProjectPath: projectPath, WorktreePath: projectPath,
		Prompt: "retry me", Title: "retry me",
		Status: model.TaskFailed, Attempt: 1, Error: "boom",
	})
	if err != nil {
		t.Fatalf("seed failed task: %v", err)
	}
	return task
}

func apiInitGitRepo(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-m", "init")
	return dir
}

func TestAPI_CreateAttempt_AuthAndValidation(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	work := filepath.Join(env.home, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	src := seedFailedAttemptTask(t, env, work)
	admin := env.hostHeader(t)

	if code, body := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts", `{"start":false}`, admin); code != http.StatusCreated {
		t.Fatalf("create attempt status=%d body=%s", code, body)
	}
	// 幂等：同一来源 + 同一 key 返回既有 Attempt；不同 key 冲突；无 key 且已有活跃 Attempt → in_progress。
	src2 := seedFailedAttemptTask(t, env, work)
	firstCode, firstBody := env.do(t, "POST", "/api/tasks/"+src2.ID+"/attempts", `{"start":false,"idempotency_key":"api-k1"}`, admin)
	if firstCode != http.StatusCreated {
		t.Fatalf("first idempotent create status=%d body=%s", firstCode, firstBody)
	}
	var first attemptRespDTO
	if err := json.Unmarshal([]byte(firstBody), &first); err != nil {
		t.Fatal(err)
	}
	if first.Task == nil || first.TaskID != first.Task.ID || first.Task.ID == src2.ID ||
		first.LogicalTaskID != src2.ID || first.Attempt != 2 || first.PreviousTaskID != src2.ID ||
		first.Task.AttemptBaseRef == nil || first.Task.Status != model.TaskPlanned {
		t.Fatalf("first attempt response wrong: %+v task=%+v", first, first.Task)
	}
	secondCode, secondBody := env.do(t, "POST", "/api/tasks/"+src2.ID+"/attempts", `{"start":false,"idempotency_key":"api-k1"}`, admin)
	if secondCode != http.StatusOK {
		t.Fatalf("idempotent retry status=%d body=%s", secondCode, secondBody)
	}
	var second attemptRespDTO
	if err := json.Unmarshal([]byte(secondBody), &second); err != nil {
		t.Fatal(err)
	}
	if !second.Idempotent || second.TaskID != first.TaskID || second.Attempt != 2 {
		t.Fatalf("idempotent retry mismatch: %+v", second)
	}
	// 幂等键可通过 Idempotency-Key 请求头传入。
	hdr := env.hostHeader(t)
	hdr["Idempotency-Key"] = "api-k1"
	if code, _ := env.do(t, "POST", "/api/tasks/"+src2.ID+"/attempts", `{"start":false}`, hdr); code != http.StatusOK {
		t.Fatalf("header idempotency retry status=%d want 200", code)
	}
	// 不同 key → 409 conflict。
	if code, body := env.do(t, "POST", "/api/tasks/"+src2.ID+"/attempts", `{"start":false,"idempotency_key":"other"}`, admin); code != http.StatusConflict || !strings.Contains(body, core.AttemptCodeIdempotencyConflict) {
		t.Fatalf("different key status=%d body=%s", code, body)
	}
	// 无 key 且已有活跃 Attempt → 409 attempt_in_progress。
	if code, body := env.do(t, "POST", "/api/tasks/"+src2.ID+"/attempts", `{"start":false}`, admin); code != http.StatusConflict || !strings.Contains(body, core.AttemptCodeInProgress) {
		t.Fatalf("in-progress status=%d body=%s", code, body)
	}
	// 非 failed 来源 → 409 attempt_source_not_failed。
	completed, err := env.store.Create(&model.Task{
		ProjectID: "p", ProjectPath: work, WorktreePath: work, Prompt: "done",
		Status: model.TaskCompleted, Attempt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := env.do(t, "POST", "/api/tasks/"+completed.ID+"/attempts", `{"start":false}`, admin); code != http.StatusConflict || !strings.Contains(body, core.AttemptCodeSourceNotFailed) {
		t.Fatalf("non-failed status=%d body=%s", code, body)
	}
	// 不存在 → 404。
	if code, _ := env.do(t, "POST", "/api/tasks/missing/attempts", `{"start":false}`, admin); code != http.StatusNotFound {
		t.Fatalf("missing status=%d want 404", code)
	}
}

func TestAPI_CreateAttempt_RequirementCopiesNodeAndSandboxGate(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	admin := env.hostHeader(t)
	rs := core.NewRequirementStore(env.store.Backend())
	rs.SetTaskStore(env.store)
	env.srv.SetRequirementStore(rs)
	env.srv.runner.SetRequirementStore(rs)

	repo := apiInitGitRepo(t, filepath.Join(env.home, "repo"))
	req, err := rs.Create(&model.Requirement{
		Title: "attempt api", ProjectPath: repo,
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "impl", Verifiable: true},
			{ID: "ac2", Text: "test", Verifiable: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{
			{NodeID: "N1", Title: "impl", Role: model.RoleBackend, Agent: "claude",
				Prompt: "impl", CoversAC: []string{"ac1"}, Verify: model.VerifyAuto},
			{NodeID: "N2", Title: "test", Role: model.RoleTest, Agent: "claude",
				Prompt: "test", CoversAC: []string{"ac2"}, Verify: model.VerifyHuman,
				DependsOnNodes: []string{"N1"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, "t"); err != nil {
		t.Fatal(err)
	}
	out, err := rs.MaterializePinnedPlan(req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	byNode := map[string]*model.Task{}
	for _, tk := range out.Tasks {
		byNode[tk.NodeID] = tk
	}
	n1, n2 := byNode["N1"], byNode["N2"]
	if n1 == nil || n2 == nil {
		t.Fatal("materialize missing nodes")
	}
	if _, err := env.store.Update(n2.ID, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		x.Error = "n2 failed"
		x.WorktreePath = filepath.Join(repo, ".worktrees", x.ID)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	reqAfter, _ := rs.Get(req.ID)

	code, body := env.do(t, "POST", "/api/tasks/"+n2.ID+"/attempts", `{"start":false}`, admin)
	if code != http.StatusCreated {
		t.Fatalf("requirement attempt status=%d body=%s", code, body)
	}
	var resp attemptRespDTO
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	task := resp.Task
	if task == nil || task.ID == n2.ID || task.LogicalTaskID != n2.LogicalTaskID || task.Attempt != 2 {
		t.Fatalf("new attempt identity wrong: %+v", task)
	}
	if task.NodeID != "N2" || task.RequirementID != req.ID || task.Role != model.RoleTest {
		t.Fatalf("node fields not copied: %+v", task)
	}
	if len(task.CoversAC) != 1 || task.CoversAC[0] != "ac2" || len(task.DependsOn) != 1 || task.DependsOn[0] != n1.ID {
		t.Fatalf("AC/deps not copied: covers=%v deps=%v", task.CoversAC, task.DependsOn)
	}
	if task.Verify != model.VerifyHuman || task.WorktreePath != "" {
		t.Fatalf("verify=%q worktree=%q", task.Verify, task.WorktreePath)
	}
	if task.AttemptBaseRef == nil || task.AttemptBaseRef.BaseRef != reqAfter.IntegrationBranch || task.AttemptBaseRef.Commit == "" {
		t.Fatalf("AttemptBaseRef wrong: %+v want branch %q", task.AttemptBaseRef, reqAfter.IntegrationBranch)
	}
	if task.AttemptBaseRef.SourceTaskID != n2.ID || task.AttemptBaseRef.SourceAttempt != 1 ||
		task.AttemptBaseRef.NodeStatus != model.TaskFailed || task.AttemptBaseRef.NodeCompleted {
		t.Fatalf("AttemptBaseRef source/node state wrong: %+v", task.AttemptBaseRef)
	}

	// 沙箱降级/开启覆盖走 M1-7 能力矩阵门：claude/sdk-bridge 不支持沙箱 → 400，不落库。
	src := seedFailedAttemptTask(t, env, filepath.Join(env.home, "work2"))
	if err := os.MkdirAll(src.ProjectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	code, body = env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts", `{"start":false,"sandbox_mode":"sandbox"}`, admin)
	if code != http.StatusBadRequest || !strings.Contains(body, "sandbox_unsupported_transport") {
		t.Fatalf("sandbox gate status=%d body=%s", code, body)
	}
	for _, tk := range env.store.List() {
		if tk.EffectiveLogicalTaskID() == src.ID && tk.ID != src.ID {
			t.Fatalf("sandbox gate rejected request must not create attempt: %+v", tk)
		}
	}
}

func apiWiringHealthyProbes() []doctor.Probe {
	specs := doctor.StandardProbeSpecs()
	out := make([]doctor.Probe, 0, len(specs))
	for _, spec := range specs {
		s := spec
		out = append(out, doctor.NewFuncProbe(s, func(context.Context) doctor.Outcome {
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

func TestAPI_CreateAttempt_DestroysPreviousSandboxResources(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	admin := env.hostHeader(t)
	// 沙箱任务准入需要 claude print transport（与生产 capability 矩阵一致）。
	env.srv.runner.SetClaudeTransport(agent.TransportPrint)
	if _, err := env.srv.settings.Patch(core.SettingsPatch{Agents: &core.AgentSelection{ClaudeTransport: agent.TransportPrint}}); err != nil {
		t.Fatalf("patch settings transport: %v", err)
	}
	dataRoot := filepath.Join(env.home, "sandbox-data")
	if err := os.MkdirAll(dataRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(env.home, "work-sb")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	rt, err := core.AssembleSandboxRuntime(context.Background(), core.SandboxWiringOptions{
		Enabled:          true,
		DataRoot:         dataRoot,
		LeaseRepo:        env.store.SandboxLeaseRepo(),
		ACLBackend:       backend,
		DoctorProbes:     apiWiringHealthyProbes(),
		SecretDenyPolicy: func(*model.Task) ([]sandbox.DenySpec, error) { return nil, nil },
		ProviderFactory: func(ctx context.Context, r *core.SandboxRuntime) (*core.SandboxFSProvider, error) {
			return core.NewSandboxFSProvider(ctx, core.SandboxFSProviderConfig{
				HelperExe: os.Args[0],
				PlanFor:   r.PlanForTask,
			}), nil
		},
	})
	if err != nil || rt == nil {
		t.Fatalf("assemble sandbox runtime rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	rt.AttachTaskRunner(env.srv.runner)

	src, err := env.store.Create(&model.Task{
		Source: model.SourceHTTP, Agent: "claude", ProjectID: "p-sb",
		ProjectPath: work, WorktreePath: work, Prompt: "retry sandbox",
		Status: model.TaskFailed, Attempt: 1, Error: "boom",
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), src); err != nil {
		t.Fatalf("EnsureTaskReady source: %v", err)
	}
	// 计划包含写根的三条写租约（write/delete/move）；另可能有私有根只读租约（I2 改造后
	// 私有根内 auth 等只读副本由显式 read 租约授权），故按写操作计数而不是总条数。
	plan, planErr := rt.PlanForTask(src)
	if planErr != nil {
		t.Fatalf("source sandbox lease plan=%+v err=%v", plan, planErr)
	}
	writeOps := 0
	for _, g := range plan.Grants {
		switch g.Operation {
		case sandbox.OperationWrite, sandbox.OperationDelete, sandbox.OperationMove:
			if !strings.EqualFold(filepath.Clean(g.Resource.Value), filepath.Clean(work)) {
				t.Fatalf("unexpected write grant: %+v", g)
			}
			writeOps++
		}
	}
	if writeOps != 3 {
		t.Fatalf("source sandbox lease write ops=%d, want 3 (plan=%+v)", writeOps, plan)
	}
	if !backend.HasPrincipal(sandbox.AttemptPrincipal(src.ID, 1)) {
		t.Fatal("source sandbox principal missing before Attempt+1")
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder == nil || holder.TaskID != src.ID {
		t.Fatalf("source sandbox repo lock missing: holder=%+v err=%v", holder, err)
	}
	// 旧 Attempt 私有配置根（auth 副本等）在 Attempt+1 接替时销毁。
	root := sandbox.TaskPrivateRoot(dataRoot, src.ID, 1)
	authCopy := filepath.Join(root, "home", "auth-copy")
	if err := os.MkdirAll(filepath.Dir(authCopy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authCopy, []byte("copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts", `{"start":false}`, admin)
	if code != http.StatusCreated {
		t.Fatalf("create sandbox attempt status=%d body=%s", code, body)
	}
	var resp attemptRespDTO
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task == nil || resp.Task.Attempt != 2 || resp.Task.ID == src.ID ||
		!resp.Task.SandboxMode.IsSandbox() {
		t.Fatalf("sandbox Attempt+1 identity/mode wrong: %+v", resp.Task)
	}
	// Attempt+1 接替必须销毁旧沙箱资源：lease/ACL principal/同仓锁/私有根。
	if _, err := rt.PlanForTask(src); core.SandboxWiringErrorCode(err) != core.SandboxWiringCodeLeaseMissing {
		t.Fatalf("old sandbox lease not revoked: err=%v code=%q", err, core.SandboxWiringErrorCode(err))
	}
	if backend.HasPrincipal(sandbox.AttemptPrincipal(src.ID, 1)) {
		t.Fatal("Attempt+1 did not reclaim old sandbox principal")
	}
	if holder, err := sandbox.RepoSessionActive(dataRoot, work); err != nil || holder != nil {
		t.Fatalf("Attempt+1 did not release old sandbox repo lock: holder=%+v err=%v", holder, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("Attempt+1 did not destroy previous sandbox private root: %v", err)
	}
}

// TestAPI_CreateAttempt_AutoStartRoutesRequirementTicketsThroughScheduler 需求票 Attempt+1
// 的默认自动启动必须走 StartReadyInRequirement 调度门禁（实现并发上限 / 同仓沙箱会话串行），
// 不能直接 Start —— 直起绕过门禁后，同仓多张沙箱 Attempt 同时起跑会在仓库会话锁上等 30s
// 再 fail-closed（sandbox_repo_session_busy）。被门禁挡住的票应保持 planned 等补拉。
func TestAPI_CreateAttempt_AutoStartRoutesRequirementTicketsThroughScheduler(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	admin := env.hostHeader(t)
	rs := core.NewRequirementStore(env.store.Backend())
	rs.SetTaskStore(env.store)
	env.srv.SetRequirementStore(rs)
	env.srv.runner.SetRequirementStore(rs)

	repo := apiInitGitRepo(t, filepath.Join(env.home, "repo"))
	req, err := rs.Create(&model.Requirement{
		Title: "attempt autostart", ProjectPath: repo, SandboxEnabled: true,
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "impl", Verifiable: true},
			{ID: "ac2", Text: "impl2", Verifiable: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageEngineering,
		Nodes: []model.NodeRevision{
			{NodeID: "N1", Title: "impl", Role: model.RoleBackend, Agent: "codebuddy",
				Prompt: "impl", CoversAC: []string{"ac1"}, Verify: model.VerifyAuto},
			{NodeID: "N2", Title: "impl2", Role: model.RoleBackend, Agent: "codebuddy",
				Prompt: "impl2", CoversAC: []string{"ac2"}, Verify: model.VerifyAuto},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, "t"); err != nil {
		t.Fatal(err)
	}
	out, err := rs.MaterializePinnedPlan(req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	byNode := map[string]*model.Task{}
	for _, tk := range out.Tasks {
		byNode[tk.NodeID] = tk
	}
	n1, n2 := byNode["N1"], byNode["N2"]
	if n1 == nil || n2 == nil {
		t.Fatal("materialize missing nodes")
	}
	// N1 失败待重试；N2 作为同仓活跃沙箱实现任务占用仓库会话锁与实现并发槽。
	if _, err := env.store.Update(n1.ID, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		x.Error = "n1 failed"
		x.WorktreePath = filepath.Join(repo, ".worktrees", x.ID)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.Update(n2.ID, func(x *model.Task) bool {
		x.Status = model.TaskRunning
		return true
	}); err != nil {
		t.Fatal(err)
	}

	code, body := env.do(t, "POST", "/api/tasks/"+n1.ID+"/attempts", `{"sandbox_mode":"sandbox"}`, admin)
	if code != http.StatusCreated {
		t.Fatalf("create attempt status=%d body=%s", code, body)
	}
	var resp attemptRespDTO
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task == nil {
		t.Fatalf("missing task in response: %s", body)
	}
	got, _ := env.store.Get(resp.Task.ID)
	if got == nil || got.Status != model.TaskPlanned {
		t.Fatalf("autoStart must be gated and stay planned, got %+v", got)
	}
	if got.SandboxMode != model.SandboxModeSandbox || got.SandboxLayout != "worktree" {
		t.Fatalf("attempt snapshot=%q/%q want sandbox/worktree", got.SandboxMode, got.SandboxLayout)
	}
}
