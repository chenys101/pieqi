package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

// 共享项目根（project_root 布局）：多个单任务/多条 IM 消息直接在同一项目根里跑，
// 同 canonical 根允许多个不同 LogicalTaskID 的 Attempt 共同持有；包含/别名与独占根仍拒绝。

func TestSharedProjectRoot_CoexistsAcrossSingleTasks(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	a := NewAttemptIdentity("lt-a", "task-a", 1)
	b := NewAttemptIdentity("lt-b", "task-b", 1)
	c := NewAttemptIdentity("lt-c", "task-c", 1)
	for _, id := range []AttemptIdentity{a, b, c} {
		if err := reg.Activate(id); err != nil {
			t.Fatalf("activate %v: %v", id.TaskID, err)
		}
	}
	if _, err := reg.ClaimSharedRoot(a, root, ResolveOptions{}); err != nil {
		t.Fatalf("claim a shared root: %v", err)
	}
	if _, err := reg.ClaimSharedRoot(b, root, ResolveOptions{}); err != nil {
		t.Fatalf("two single tasks must share the same project root: %v", err)
	}
	// 双方在自己的共享根内写目标都放行（不被对方的 shared claim 判成跨 Attempt 根）。
	for _, id := range []AttemptIdentity{a, b} {
		if err := reg.CheckRoot(id, filepath.Join(root, "file.txt"), ResolveOptions{}); err != nil {
			t.Fatalf("%s write inside shared root rejected: %v", id.TaskID, err)
		}
	}
	// 独占 claim 同路径仍拒绝（fail-closed）。
	if _, err := reg.ClaimRoot(c, root, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("exclusive claim on shared root err=%v code=%q", err, ReasonCode(err))
	}
	// 共享 claim 的子目录/父目录（包含关系）仍拒绝。
	if _, err := reg.ClaimSharedRoot(c, sub, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("nested shared claim must be rejected, err=%v code=%q", err, ReasonCode(err))
	}
	// 子目录内写入对非持有者仍拒绝。
	if err := reg.CheckRoot(c, filepath.Join(root, "x.txt"), ResolveOptions{}); err == nil {
		t.Fatal("third attempt write into shared root must be rejected")
	}
}

func TestSharedProjectRoot_SameLogicalAttempt2StillExclusiveForWorktree(t *testing.T) {
	root := t.TempDir()
	reg := NewAttemptRegistry()
	a := NewAttemptIdentity("lt-1", "task-1", 1)
	b := NewAttemptIdentity("lt-1", "task-2", 2)
	if err := reg.Activate(a); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(a, root, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Activate(b); err != nil {
		t.Fatal(err)
	}
	// 非共享（worktree 布局）根：跨 Attempt 旧根复用仍拒绝（M4-2 口径不变）。
	if _, err := reg.ClaimRoot(b, root, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("exclusive cross-attempt old root err=%v code=%q", err, ReasonCode(err))
	}
}

func TestPlanLeaseForTask_MarksSharedProjectRootOnly(t *testing.T) {
	work := t.TempDir()
	task := planTestTask("t-shared", 1, work)
	plan, _, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		TTL:          time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Grants) == 0 {
		t.Fatal("no grants")
	}
	for _, g := range plan.Grants {
		if !g.Shared {
			t.Fatalf("project_root layout grant must be shared: %+v", g)
		}
	}
	// 私有状态根（非项目根）不标 shared。
	stateDir := t.TempDir()
	plan2, _, err := PlanLeaseForTask(task, LeasePlanPolicy{
		WriteRoots: func(*model.Task) ([]string, error) {
			return []string{work, stateDir}, nil
		},
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		TTL:          time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range plan2.Grants {
		shared := g.Shared
		if sameResolvedPath(g.Resource.Value, stateDir) && shared {
			t.Fatalf("private state root must not be shared: %+v", g)
		}
		if sameResolvedPath(g.Resource.Value, work) && !shared {
			t.Fatalf("project root must be shared: %+v", g)
		}
	}
}

func TestContainmentPolicy_SharedProjectRootAllowed(t *testing.T) {
	root := t.TempDir()
	pol := &ContainmentPolicy{}
	mk := func(task, op string) LeaseGrant {
		return LeaseGrant{
			LeaseID: "lease-" + task + "-" + op, TaskID: task, Attempt: 1, Principal: AttemptPrincipal(task, 1),
			Resource: Resource{Kind: "path", Value: root}, Operation: Operation(op), PolicyVersion: "v5", Shared: true,
		}
	}
	// 同路径 + 双方 shared：允许共存。
	if err := pol.validateGrantAgainst(mk("t2", "write"), []LeaseGrant{mk("t1", "write")}); err != nil {
		t.Fatalf("shared same path rejected: %v", err)
	}
	// 同路径但对方非 shared：拒绝。
	other := mk("t1", "write")
	other.Shared = false
	if err := pol.validateGrantAgainst(mk("t2", "write"), []LeaseGrant{other}); err == nil {
		t.Fatal("shared vs exclusive same path must be rejected")
	}
}

func TestMemoryLeaseManager_SharedRootGrantPlanAcrossTasks(t *testing.T) {
	root := t.TempDir()
	reg := NewAttemptRegistry()
	mgr := NewMemoryLeaseManager(func() time.Time { return time.Now() })
	mgr.SetAttemptRegistry(reg)
	planFor := func(taskID string) []LeaseGrant {
		id := NewAttemptIdentity("lt-"+taskID, taskID, 1)
		if err := reg.Activate(id); err != nil {
			t.Fatal(err)
		}
		var out []LeaseGrant
		for _, op := range []Operation{OperationWrite, OperationDelete, OperationMove} {
			out = append(out, LeaseGrant{
				LeaseID: "lease:" + taskID + ":1:" + string(op) + ":" + root, LogicalTaskID: id.LogicalTaskID,
				TaskID: taskID, Attempt: 1, Principal: id.Principal(),
				Resource: Resource{Kind: "path", Value: root}, Operation: op,
				PolicyVersion: "v5", Shared: true,
			})
		}
		return out
	}
	if _, err := mgr.GrantPlan(planFor("t1")); err != nil {
		t.Fatalf("first task grant plan: %v", err)
	}
	if _, err := mgr.GrantPlan(planFor("t2")); err != nil {
		t.Fatalf("second single task sharing project root must be allowed: %v", err)
	}
}

// TestSharedRootsForRepo_IncludesRequirementFeatureDateDirs 需求集成分支日期目录
// （feature/<YYYYMMDD> 及其 reflog）必须作为仓库共享写根：需求开发时每张票都要更新
// 集成分支 ref，若不在共享根里就会撞 OutOfLease 审批 + cross_attempt_root。
func TestSharedRootsForRepo_IncludesRequirementFeatureDateDirs(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	for _, dir := range []string{
		filepath.Join(gitDir, "refs", "heads", "feature", "20261229"),
		filepath.Join(gitDir, "refs", "heads", "feature", "20261230"),
		filepath.Join(gitDir, "refs", "heads", "feature", "notdate"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := SharedRootsForRepo(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(gitDir, "objects"),
		filepath.Join(gitDir, "refs", "heads", "task"),
		filepath.Join(gitDir, "logs", "refs", "heads", "task"),
		filepath.Join(gitDir, "refs", "heads", "feature", "20261229"),
		filepath.Join(gitDir, "logs", "refs", "heads", "feature", "20261229"),
		filepath.Join(gitDir, "refs", "heads", "feature", "20261230"),
		filepath.Join(gitDir, "logs", "refs", "heads", "feature", "20261230"),
	}
	for _, p := range want {
		found := false
		for _, r := range roots {
			if sameResolvedPath(p, r) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing shared root %q in %v", p, roots)
		}
	}
	for _, r := range roots {
		if strings.Contains(r, "notdate") {
			t.Fatalf("non-date feature dir must not be granted: %q", r)
		}
	}
}
