package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func envValueForTest(env []string, key string) string {
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		if strings.EqualFold(kv[:i], key) {
			return kv[i+1:]
		}
	}
	return ""
}

func containsCleanPath(list []string, want string) bool {
	want = filepath.Clean(want)
	for _, p := range list {
		if strings.EqualFold(filepath.Clean(p), want) {
			return true
		}
	}
	return false
}

// TestSandboxReadRoots_IncludeHostGoModCache ReadRoots 与 BuildTaskEnv 用同一 hostEnv
// 解析出同值 GOMODCACHE，并把它加入任务只读租约根（只读，不写）。
func TestSandboxReadRoots_IncludeHostGoModCache(t *testing.T) {
	base := t.TempDir()
	dataRoot := filepath.Join(base, "data")
	workDir := filepath.Join(base, "worktree")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hostMod := filepath.Join(base, "host-mod")
	if err := os.MkdirAll(hostMod, 0o755); err != nil {
		t.Fatal(err)
	}
	hostEnv := []string{"GOMODCACHE=" + hostMod, "USERPROFILE=" + filepath.Join(base, "home")}
	task := &model.Task{
		ID: "task-gomod", Attempt: 1,
		SandboxMode:  model.SandboxModeSandbox,
		ProjectPath:  workDir,
		WorktreePath: workDir,
	}
	rt := &SandboxRuntime{dataRoot: dataRoot, hostEnv: hostEnv}

	te, err := sandbox.BuildTaskEnv(sandbox.TaskEnvOptions{
		TaskID: task.ID, Attempt: 1, WorkDir: workDir,
		DataRoot: dataRoot, HostEnv: hostEnv,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	envMod := envValueForTest(te.Env, "GOMODCACHE")
	if !strings.EqualFold(filepath.Clean(envMod), filepath.Clean(hostMod)) {
		t.Fatalf("BuildTaskEnv GOMODCACHE=%q, want %q", envMod, hostMod)
	}

	roots, err := rt.taskReadRoots(task, false)
	if err != nil {
		t.Fatalf("taskReadRoots: %v", err)
	}
	if !containsCleanPath(roots, hostMod) {
		t.Fatalf("taskReadRoots=%v, want host GOMODCACHE %q", roots, hostMod)
	}
	// 租约计划 ReadRoots 闭包走同一路径。
	policy := rt.leasePlanPolicy(nil)
	if policy.ReadRoots == nil {
		t.Fatal("leasePlanPolicy.ReadRoots is nil")
	}
	planRoots, err := policy.ReadRoots(task)
	if err != nil {
		t.Fatalf("policy.ReadRoots: %v", err)
	}
	if !containsCleanPath(planRoots, hostMod) {
		t.Fatalf("policy.ReadRoots=%v, want host GOMODCACHE %q", planRoots, hostMod)
	}
	if !containsCleanPath(planRoots, envMod) {
		t.Fatalf("policy.ReadRoots=%v missing BuildTaskEnv GOMODCACHE %q", planRoots, envMod)
	}
}

func TestSandboxReadRoots_GoModCacheDerivedFromUserProfileOrHome(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "worktree")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		env  func(home string) []string
	}{
		{"USERPROFILE", func(home string) []string { return []string{"USERPROFILE=" + home} }},
		{"HOME", func(home string) []string { return []string{"HOME=" + home} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Join(base, "home-"+tc.name)
			mod := filepath.Join(home, "go", "pkg", "mod")
			if err := os.MkdirAll(mod, 0o755); err != nil {
				t.Fatal(err)
			}
			hostEnv := tc.env(home)
			task := &model.Task{
				ID: "task-home", Attempt: 1,
				SandboxMode:  model.SandboxModeSandbox,
				ProjectPath:  workDir,
				WorktreePath: workDir,
			}
			rt := &SandboxRuntime{dataRoot: filepath.Join(base, "data"), hostEnv: hostEnv}
			roots, err := rt.taskReadRoots(task, false)
			if err != nil {
				t.Fatalf("taskReadRoots: %v", err)
			}
			if !containsCleanPath(roots, mod) {
				t.Fatalf("taskReadRoots=%v, want derived %q", roots, mod)
			}
			te, err := sandbox.BuildTaskEnv(sandbox.TaskEnvOptions{
				TaskID: task.ID, Attempt: 1, WorkDir: workDir,
				DataRoot: rt.dataRoot, HostEnv: hostEnv,
			})
			if err != nil {
				t.Fatalf("BuildTaskEnv: %v", err)
			}
			if got := envValueForTest(te.Env, "GOMODCACHE"); !strings.EqualFold(filepath.Clean(got), filepath.Clean(mod)) {
				t.Fatalf("BuildTaskEnv GOMODCACHE=%q, want %q", got, mod)
			}
		})
	}
}

func TestSandboxReadRoots_MissingHostGoModCacheFallsBackAndOmitted(t *testing.T) {
	base := t.TempDir()
	dataRoot := filepath.Join(base, "data")
	workDir := filepath.Join(base, "worktree")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "no-such-mod")
	hostEnv := []string{"GOMODCACHE=" + missing}
	task := &model.Task{
		ID: "task-missing", Attempt: 1,
		SandboxMode:  model.SandboxModeSandbox,
		ProjectPath:  workDir,
		WorktreePath: workDir,
	}
	rt := &SandboxRuntime{dataRoot: dataRoot, hostEnv: hostEnv}

	roots, err := rt.taskReadRoots(task, false)
	if err != nil {
		t.Fatalf("taskReadRoots: %v", err)
	}
	if containsCleanPath(roots, missing) {
		t.Fatalf("missing host cache must not be a read root: %v", roots)
	}
	te, err := sandbox.BuildTaskEnv(sandbox.TaskEnvOptions{
		TaskID: task.ID, Attempt: 1, WorkDir: workDir,
		DataRoot: dataRoot, HostEnv: hostEnv,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	got := envValueForTest(te.Env, "GOMODCACHE")
	if !strings.HasPrefix(strings.ToLower(filepath.Clean(got)), strings.ToLower(filepath.Clean(te.TmpDir))) {
		t.Fatalf("GOMODCACHE fallback=%q must be under private tmp %q", got, te.TmpDir)
	}
}

// 2026-12-31：GOMODCACHE 只读根是 host 级共享资源。池预置租约与冷启动任务并发物化时，
// 两个 Attempt 都会拿到同一 GOMODCACHE 读根 grant；若未标 Shared，第二个会撞
// cross_attempt_root（edd526f7 失败根因）。这里验证它标了 Shared 且两个计划可共存登记。
func TestSandboxLeasePlan_GoModCacheReadRootIsSharedAndCoexists(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hostMod := filepath.Join(base, "host-mod")
	if err := os.MkdirAll(hostMod, 0o755); err != nil {
		t.Fatal(err)
	}
	rt := &SandboxRuntime{
		dataRoot: filepath.Join(base, "data"),
		hostEnv:  []string{"GOMODCACHE=" + hostMod, "USERPROFILE=" + filepath.Join(base, "home")},
	}
	policy := rt.leasePlanPolicy(nil)
	reg := sandbox.NewAttemptRegistry()
	for _, id := range []string{"pool-lease-1", "task-cold-1"} {
		task := &model.Task{
			ID: id, LogicalTaskID: id, Attempt: 1,
			SandboxMode:  model.SandboxModeSandbox,
			ProjectPath:  workDir,
			WorktreePath: workDir,
			Agent:        "codex", // 非 codebuddy：只验证 host 级共享读根
		}
		plan, _, err := sandbox.PlanLeaseForTask(task, policy)
		if err != nil {
			t.Fatalf("plan %s: %v", id, err)
		}
		foundModGrant := false
		for _, g := range plan.Grants {
			if strings.EqualFold(filepath.Clean(g.Resource.Value), filepath.Clean(hostMod)) {
				foundModGrant = true
				if !g.Shared {
					t.Fatalf("%s: GOMODCACHE grant must be Shared=true: %+v", id, g)
				}
			}
		}
		if !foundModGrant {
			t.Fatalf("%s: plan missing GOMODCACHE read grant", id)
		}
		ai := sandbox.NewAttemptIdentity(task.LogicalTaskID, task.ID, task.Attempt)
		if err := reg.Activate(ai); err != nil {
			t.Fatalf("activate %s: %v", id, err)
		}
		for _, g := range plan.Grants {
			gi := sandbox.NewAttemptIdentity(g.LogicalTaskID, g.TaskID, g.Attempt)
			var cerr error
			if g.Shared {
				_, cerr = reg.ClaimSharedRoot(gi, g.Resource.Value, sandbox.ResolveOptions{})
			} else {
				_, cerr = reg.ClaimRoot(gi, g.Resource.Value, sandbox.ResolveOptions{})
			}
			if cerr != nil {
				t.Fatalf("%s: claim grant %s (shared=%v): %v", id, g.Resource.Value, g.Shared, cerr)
			}
		}
	}
}
