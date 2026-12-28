package core

import (
	"context"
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

	"go.uber.org/zap"
)

func newPoolReconcilerTestRuntime(t *testing.T) (*SandboxRuntime, *sandbox.FakeACLBackend, string) {
	t.Helper()
	ts, dataRoot := newWiringTestStore(t)
	backend := sandbox.NewFakeACLBackend()
	opts := baseWiringOpts(ts, dataRoot, backend, wiringFakeProbes(nil))
	opts.SecretDenyPolicy = autoLeaseTestPolicy()
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble sandbox runtime rt=%v err=%v", rt, err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt, backend, dataRoot
}

// provisionAndReady 把一条池 Lease 推进到 ready（building→ready）。
func provisionAndReady(t *testing.T, pool *PreparedLeasePool, leaseID, project, worktree, privateRoot, layout string) SandboxPoolLease {
	t.Helper()
	key := testPoolKey(project, "claude")
	key.Layout = layout
	if _, err := pool.Provisioning(leaseID, key, project, worktree, privateRoot, 1); err != nil {
		t.Fatalf("Provisioning(%s): %v", leaseID, err)
	}
	l, err := pool.MarkReady(leaseID)
	if err != nil {
		t.Fatalf("MarkReady(%s): %v", leaseID, err)
	}
	return l
}

// CleanupLeaseArtifacts：只回收该 Lease 自己的产物（先停进程、再撤 principal、不碰其他
// principal 的 ACE、删私有根/worktree），完成后池行 recycled；再次调用幂等删除审计行。
func TestCleanupLeaseArtifacts_RemovesOwnArtifactsAndPreservesOthers(t *testing.T) {
	rt, backend, dataRoot := newPoolReconcilerTestRuntime(t)
	pool, err := NewPreparedLeasePool(newFakePoolRepo(), 10*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	const leaseID = "pool-lease-a"
	project := t.TempDir()
	worktree := filepath.Join(t.TempDir(), "wt-a")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, leaseID, 1)
	if err := os.MkdirAll(filepath.Join(privateRoot, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	lease := provisionAndReady(t, pool, leaseID, project, worktree, privateRoot, string(sandbox.LayoutWorktree))

	// 该 Lease 自己的 ACE 与另一个无关任务的 ACE 同时存在。
	principal := sandbox.AttemptPrincipal(leaseID, 1)
	if err := backend.GrantWrite(principal, worktree); err != nil {
		t.Fatal(err)
	}
	otherPrincipal := sandbox.AttemptPrincipal("other-task", 1)
	if err := backend.GrantWrite(otherPrincipal, project); err != nil {
		t.Fatal(err)
	}

	var terminated, removedWorktree atomic.Int32
	deps := PoolReclaimDeps{
		TerminateProcess: func(ctx context.Context, l PoolLeaseArtifacts) error {
			terminated.Add(1)
			// 顺序断言：终止进程必须先于撤销 ACL（否则进程仍可写）。
			if !backend.HasEntry(principal, worktree, sandbox.ACLAccessWrite) {
				t.Errorf("ACL revoked before lease process termination")
			}
			if l.LeaseID != leaseID || l.Layout != string(sandbox.LayoutWorktree) {
				t.Errorf("unexpected artifacts passed to terminator: %+v", l)
			}
			return nil
		},
		RemoveWorktree: func(ctx context.Context, l PoolLeaseArtifacts) error {
			removedWorktree.Add(1)
			if l.WorktreePath != worktree {
				t.Errorf("RemoveWorktree path=%q want %q", l.WorktreePath, worktree)
			}
			return os.RemoveAll(worktree)
		},
	}
	if err := rt.CleanupLeaseArtifacts(context.Background(), PoolLeaseArtifactsFromLease(lease), pool, deps); err != nil {
		t.Fatalf("CleanupLeaseArtifacts: %v", err)
	}
	if terminated.Load() != 1 || removedWorktree.Load() != 1 {
		t.Fatalf("deps calls terminated=%d removedWorktree=%d, want 1/1", terminated.Load(), removedWorktree.Load())
	}
	if backend.HasEntry(principal, worktree, sandbox.ACLAccessWrite) {
		t.Fatalf("lease principal ACE leaked after cleanup: %+v", backend.Entries())
	}
	if !backend.HasEntry(otherPrincipal, project, sandbox.ACLAccessWrite) {
		t.Fatalf("unrelated task ACE was removed by pool lease cleanup: %+v", backend.Entries())
	}
	if _, err := os.Stat(privateRoot); !os.IsNotExist(err) {
		t.Fatalf("private root still present after cleanup: err=%v", err)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("worktree still present after cleanup: err=%v", err)
	}
	if got, ok := pool.Get(leaseID); !ok || got.State != PoolLeaseStateRecycled {
		t.Fatalf("pool lease after cleanup: ok=%v state=%q, want recycled", ok, got.State)
	}

	// 幂等：再次回收只删除已 recycled 的审计行。
	if err := rt.CleanupLeaseArtifacts(context.Background(), PoolLeaseArtifactsFromLease(lease), pool, deps); err != nil {
		t.Fatalf("repeat CleanupLeaseArtifacts: %v", err)
	}
	if _, ok := pool.Get(leaseID); ok {
		t.Fatal("recycled lease row should be deleted on second cleanup")
	}
}

// fail-closed：终止池进程失败时保持 recycling、不撤 ACL、不删私有根，修好后可重试成功。
func TestCleanupLeaseArtifacts_FailClosedKeepsRecyclingThenRetries(t *testing.T) {
	rt, backend, dataRoot := newPoolReconcilerTestRuntime(t)
	pool, err := NewPreparedLeasePool(newFakePoolRepo(), 10*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	const leaseID = "pool-lease-retry"
	project := t.TempDir()
	worktree := filepath.Join(t.TempDir(), "wt-retry")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, leaseID, 1)
	if err := os.MkdirAll(filepath.Join(privateRoot, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	lease := provisionAndReady(t, pool, leaseID, project, worktree, privateRoot, string(sandbox.LayoutWorktree))
	principal := sandbox.AttemptPrincipal(leaseID, 1)
	if err := backend.GrantWrite(principal, worktree); err != nil {
		t.Fatal(err)
	}
	artifacts := PoolLeaseArtifactsFromLease(lease)

	badDeps := PoolReclaimDeps{
		TerminateProcess: func(context.Context, PoolLeaseArtifacts) error {
			return errors.New("process still alive")
		},
		RemoveWorktree: func(context.Context, PoolLeaseArtifacts) error { return nil },
	}
	if err := rt.CleanupLeaseArtifacts(context.Background(), artifacts, pool, badDeps); err == nil {
		t.Fatal("CleanupLeaseArtifacts succeeded with failing terminator, want fail-closed error")
	}
	if got, _ := pool.Get(leaseID); got.State != PoolLeaseStateRecycling {
		t.Fatalf("state=%q after failed terminate, want recycling", got.State)
	}
	if !backend.HasEntry(principal, worktree, sandbox.ACLAccessWrite) {
		t.Fatal("ACL must not be revoked when process termination failed")
	}
	if _, err := os.Stat(privateRoot); err != nil {
		t.Fatalf("private root must be kept on failed cleanup: %v", err)
	}

	// 重试（去掉终止失败）：从 recycling 继续，成功后 recycled。RemoveWorktree 也清掉 worktree。
	okDeps := PoolReclaimDeps{
		TerminateProcess: func(context.Context, PoolLeaseArtifacts) error { return nil },
		RemoveWorktree: func(_ context.Context, l PoolLeaseArtifacts) error {
			return os.RemoveAll(l.WorktreePath)
		},
	}
	if err := rt.CleanupLeaseArtifacts(context.Background(), artifacts, pool, okDeps); err != nil {
		t.Fatalf("retry CleanupLeaseArtifacts: %v", err)
	}
	if got, _ := pool.Get(leaseID); got.State != PoolLeaseStateRecycled {
		t.Fatalf("state=%q after retry, want recycled", got.State)
	}
	if backend.HasEntry(principal, worktree, sandbox.ACLAccessWrite) {
		t.Fatal("lease principal ACE leaked after retry")
	}
}

// 启动对账：building/ready/claiming/失联 claimed/active 回收；活跃任务持有的 claimed 保留；
// recycling 重试；recycled 仅删行；单条失败不阻塞其它 Lease 且保持 recycling。
func TestReconcilePoolLeasesOnStartup_ClassifiesAndReclaims(t *testing.T) {
	rt, backend, dataRoot := newPoolReconcilerTestRuntime(t)
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	pool, err := NewPreparedLeasePool(newFakePoolRepo(), 10*time.Minute, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	mkLease := func(id, layout string) (SandboxPoolLease, string) {
		worktree := project
		if layout != string(sandbox.LayoutProjectRoot) {
			worktree = filepath.Join(t.TempDir(), "wt-"+id)
			if err := os.MkdirAll(worktree, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		privateRoot := sandbox.TaskPrivateRoot(dataRoot, id, 1)
		if err := os.MkdirAll(filepath.Join(privateRoot, "tmp"), 0o700); err != nil {
			t.Fatal(err)
		}
		return provisionAndReady(t, pool, id, project, worktree, privateRoot, layout), privateRoot
	}

	// L1 building
	key := testPoolKey(project, "claude")
	key.Layout = string(sandbox.LayoutProjectRoot)
	l1, err := pool.Provisioning("lease-building", key, project, project, sandbox.TaskPrivateRoot(dataRoot, "lease-building", 1), 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = l1
	// L2 ready（project_root：worktree==project，不删项目根）
	_, privReady := mkLease("lease-ready", string(sandbox.LayoutProjectRoot))
	// L3 claiming
	_, _ = mkLease("lease-claiming", string(sandbox.LayoutWorktree))
	keyWt := testPoolKey(project, "claude")
	keyWt.Layout = string(sandbox.LayoutWorktree)
	if _, ok, cerr := pool.Claim(keyWt); cerr != nil || !ok {
		t.Fatalf("claim for claiming state: ok=%v err=%v", ok, cerr)
	}
	// L4 claimed（不活跃 → 回收）；L5 claimed（活跃任务持有 → 保留）
	claimedA, privClaimedA := mkLease("lease-claimed-dead", string(sandbox.LayoutWorktree))
	if _, ok, cerr := pool.Claim(keyWt); cerr != nil || !ok {
		t.Fatalf("claim dead: ok=%v err=%v", ok, cerr)
	}
	if _, err := pool.MarkClaimed(claimedA.LeaseID, claimedA.Generation+1); err != nil {
		t.Fatalf("MarkClaimed dead: %v", err)
	}
	claimedLive, privClaimedLive := mkLease("lease-claimed-live", string(sandbox.LayoutProjectRoot))
	keyPR := testPoolKey(project, "claude")
	keyPR.Layout = string(sandbox.LayoutProjectRoot)
	if _, ok, cerr := pool.Claim(keyPR); cerr != nil || !ok {
		t.Fatalf("claim live: ok=%v err=%v", ok, cerr)
	}
	// Claim 已推进 generation+1（ready gen → claiming gen）
	if _, err := pool.MarkClaimed(claimedLive.LeaseID, claimedLive.Generation+1); err != nil {
		t.Fatalf("MarkClaimed live: %v", err)
	}
	// L6 recycling（上次回收未完成）
	recyclingLease, _ := mkLease("lease-recycling", string(sandbox.LayoutProjectRoot))
	if _, err := pool.Recycle(recyclingLease.LeaseID, "pool_ttl_expired"); err != nil {
		t.Fatalf("Recycle L6: %v", err)
	}
	// L7 recycled（物理回收完成，仅删行）
	recycledLease, _ := mkLease("lease-recycled", string(sandbox.LayoutProjectRoot))
	if _, err := pool.Recycle(recycledLease.LeaseID, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.MarkRecycled(recycledLease.LeaseID, recycledLease.Generation+1); err != nil {
		t.Fatalf("MarkRecycled L7: %v", err)
	}

	// 活跃任务：lease-claimed-live 仍在任务库（running/waiting_input）
	active := []sandbox.ActiveAttempt{{TaskID: "lease-claimed-live", Attempt: 1}}

	var removed []string
	deps := PoolReclaimDeps{
		TerminateProcess: func(context.Context, PoolLeaseArtifacts) error { return nil },
		RemoveWorktree: func(_ context.Context, l PoolLeaseArtifacts) error {
			removed = append(removed, l.LeaseID)
			return os.RemoveAll(l.WorktreePath)
		},
	}
	report, err := rt.ReconcilePoolLeasesOnStartup(context.Background(), pool, active, deps)
	if err != nil {
		t.Fatalf("ReconcilePoolLeasesOnStartup: %v", err)
	}
	if len(report.Failed) != 0 {
		t.Fatalf("unexpected failures: %+v", report.Failed)
	}
	kept := map[string]bool{}
	for _, id := range report.Kept {
		kept[id] = true
	}
	if len(report.Kept) != 1 || !kept["lease-claimed-live"] {
		t.Fatalf("kept=%v, want only lease-claimed-live", report.Kept)
	}
	recycled := map[string]bool{}
	for _, id := range report.Recycled {
		recycled[id] = true
	}
	for _, want := range []string{"lease-building", "lease-ready", "lease-claiming", "lease-claimed-dead", "lease-recycling"} {
		if !recycled[want] {
			t.Fatalf("recycled=%v missing %s", report.Recycled, want)
		}
	}
	if len(report.Deleted) != 1 || report.Deleted[0] != "lease-recycled" {
		t.Fatalf("deleted=%v, want [lease-recycled]", report.Deleted)
	}
	// project_root 布局的 ready 回收不能删项目根。
	if _, err := os.Stat(project); err != nil {
		t.Fatalf("project root must not be removed by project_root lease cleanup: %v", err)
	}
	// 仅 worktree 布局且有独立 worktree 的 Lease 触发 RemoveWorktree。
	for _, id := range removed {
		if id == "lease-ready" || id == "lease-building" || id == "lease-claiming" || id == "lease-claimed-dead" || id == "lease-recycling" {
			continue
		}
		t.Fatalf("unexpected worktree removal for %s", id)
	}
	// 活跃 Lease 保留：池行还在（claimed）、私有根未删。
	if got, ok := pool.Get("lease-claimed-live"); !ok || got.State != PoolLeaseStateClaimed {
		t.Fatalf("live lease: ok=%v state=%q, want claimed", ok, got.State)
	}
	if _, err := os.Stat(privClaimedLive); err != nil {
		t.Fatalf("live lease private root removed: %v", err)
	}
	// 被回收 Lease：池行已删、私有根已删。
	for _, id := range []string{"lease-claimed-dead"} {
		if _, ok := pool.Get(id); ok {
			t.Fatalf("recycled lease %s row still present", id)
		}
	}
	if _, err := os.Stat(privClaimedA); !os.IsNotExist(err) {
		t.Fatalf("recycled lease private root still present: %v", err)
	}
	_ = privReady

	// 单条失败不阻塞其它：新增两条 ready，其中第一条 RemoveWorktree 失败。
	failLease, _ := mkLease("lease-fail-wt", string(sandbox.LayoutWorktree))
	okLease, _ := mkLease("lease-ok-wt", string(sandbox.LayoutWorktree))
	_ = okLease
	failingDeps := PoolReclaimDeps{
		TerminateProcess: func(context.Context, PoolLeaseArtifacts) error { return nil },
		RemoveWorktree: func(_ context.Context, l PoolLeaseArtifacts) error {
			if l.LeaseID == failLease.LeaseID {
				return errors.New("worktree remove denied")
			}
			return os.RemoveAll(l.WorktreePath)
		},
	}
	rep2, err2 := rt.ReconcilePoolLeasesOnStartup(context.Background(), pool, active, failingDeps)
	if err2 == nil {
		t.Fatal("expected aggregated error for failed lease, got nil")
	}
	if len(rep2.Failed) != 1 || rep2.Failed[0].LeaseID != failLease.LeaseID || rep2.Failed[0].State != PoolLeaseStateReady {
		t.Fatalf("failed=%+v, want single failure on %s", rep2.Failed, failLease.LeaseID)
	}
	if !strings.Contains(rep2.Failed[0].Err, "worktree remove denied") {
		t.Fatalf("failure err=%q", rep2.Failed[0].Err)
	}
	if got, ok := pool.Get(failLease.LeaseID); !ok || got.State != PoolLeaseStateRecycling {
		t.Fatalf("failed lease state: ok=%v state=%q, want recycling", ok, got.State)
	}
	if !containsString(rep2.Recycled, "lease-ok-wt") {
		t.Fatalf("recycled=%v, want lease-ok-wt still processed despite other failure", rep2.Recycled)
	}
	_ = backend
}

// 缺陷 1：同仓活跃沙箱会话持锁时回收 worktree 布局池 Lease，宿主 git 写门禁拒绝
// worktree remove；lease 必须保持 recycling（不丢行），锁释放后重试成功且
// worktree/分支消失。
func TestCleanupLeaseArtifacts_WorktreeBlockedByActiveSessionKeepsRecyclingThenRetries(t *testing.T) {
	requireGit(t)
	oldHostRoot := hostGitDataRoot()
	rt, _, dataRoot := newPoolReconcilerTestRuntime(t)
	SetHostGitDataRoot(dataRoot)
	t.Cleanup(func() { SetHostGitDataRoot(oldHostRoot) })

	pool, err := NewPreparedLeasePool(newFakePoolRepo(), 10*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	const leaseID = "pool-lease-blocked"
	repo := initRepo(t, t.TempDir(), "main")
	wm := NewWorktreeManager(zap.NewNop(), filepath.Join(t.TempDir(), "wt"))
	project := &model.Project{ID: "p-pool-blocked", RepoPath: repo}
	ctx := context.Background()
	worktree, err := wm.Create(ctx, project, leaseID)
	if err != nil {
		t.Fatal(err)
	}
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, leaseID, 1)
	if err := os.MkdirAll(filepath.Join(privateRoot, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	lease := provisionAndReady(t, pool, leaseID, repo, worktree, privateRoot, string(sandbox.LayoutWorktree))

	// 同仓活跃沙箱会话（另一任务）持锁 → 宿主 git 写门禁拒绝 worktree remove。
	active := &model.Task{
		ID: "active-task", ProjectID: "p-pool-blocked", ProjectPath: repo, WorktreePath: repo,
		Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	if _, err := rt.acquireRepoSessionLock(ctx, active); err != nil {
		t.Fatalf("acquire active repo session lock: %v", err)
	}
	t.Cleanup(func() { rt.ReleaseTaskRepoSessionLock(active.ID) })

	deps := PoolReclaimDeps{
		TerminateProcess: func(context.Context, PoolLeaseArtifacts) error { return nil },
		RemoveWorktree: func(ctx context.Context, l PoolLeaseArtifacts) error {
			return wm.Cleanup(ctx, &model.Project{ID: "sandbox-pool", RepoPath: l.ProjectPath}, l.TaskID, l.WorktreePath)
		},
	}
	artifacts := PoolLeaseArtifactsFromLease(lease)
	err = rt.CleanupLeaseArtifacts(ctx, artifacts, pool, deps)
	if err == nil {
		t.Fatal("CleanupLeaseArtifacts returned nil while active session blocks worktree remove")
	}
	if sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeHostGitBlocked {
		t.Fatalf("CleanupLeaseArtifacts err=%v code=%q want %s", err, sandbox.RepoSessionErrorCode(err), sandbox.RepoSessionCodeHostGitBlocked)
	}
	got, ok := pool.Get(leaseID)
	if !ok || got.State != PoolLeaseStateRecycling {
		t.Fatalf("lease after blocked cleanup: ok=%v state=%q want recycling (row must not be lost)", ok, got.State)
	}
	if _, statErr := os.Stat(worktree); statErr != nil {
		t.Fatalf("worktree removed despite host git gate: %v", statErr)
	}
	if !localBranchRefExists(ctx, repo, TaskWorktreeBranch(leaseID)) {
		t.Fatal("task branch removed despite host git gate")
	}

	// 锁释放后重试：worktree 与分支消失，池行 → recycled；再次回收删除审计行。
	rt.ReleaseTaskRepoSessionLock(active.ID)
	if err := rt.CleanupLeaseArtifacts(ctx, artifacts, pool, deps); err != nil {
		t.Fatalf("retry CleanupLeaseArtifacts after lock release: %v", err)
	}
	if got, ok := pool.Get(leaseID); !ok || got.State != PoolLeaseStateRecycled {
		t.Fatalf("lease after retry: ok=%v state=%q want recycled", ok, got.State)
	}
	if _, statErr := os.Stat(worktree); !os.IsNotExist(statErr) {
		t.Fatalf("worktree still present after lock release retry: %v", statErr)
	}
	if localBranchRefExists(ctx, repo, TaskWorktreeBranch(leaseID)) {
		t.Fatal("task branch still present after lock release retry")
	}
	if err := rt.CleanupLeaseArtifacts(ctx, artifacts, pool, deps); err != nil {
		t.Fatalf("repeat cleanup delete recycled row: %v", err)
	}
	if _, ok := pool.Get(leaseID); ok {
		t.Fatal("recycled lease row should be deleted on repeat cleanup")
	}
}

func containsString(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// 池预置物化用短临界区：MaterializePoolLease 返回后不持有同仓会话锁（I6：ready 态不持锁，
// 不堵同仓其他任务）；普通 MaterializeTaskLease 保持「成功后持锁到终态」原语义。
func TestMaterializePoolLease_ReleasesRepoSessionLockAfterMaterialize(t *testing.T) {
	rt, backend, _ := newPoolReconcilerTestRuntime(t)
	work := t.TempDir()
	poolTask := &model.Task{
		ID: "pool-lock-1", ProjectID: "p-lock", ProjectPath: work, WorktreePath: work,
		Prompt: "111", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	if err := rt.attempts.Activate(sandbox.NewAttemptIdentity(poolTask.ID, poolTask.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if err := rt.MaterializePoolLease(context.Background(), poolTask); err != nil {
		t.Fatalf("MaterializePoolLease: %v", err)
	}
	rt.repoSessionMu.Lock()
	held := len(rt.repoSessionHeld)
	rt.repoSessionMu.Unlock()
	if held != 0 {
		t.Fatalf("MaterializePoolLease must release repo session lock before returning, still held=%d", held)
	}
	// 同仓另一个任务此刻可立即拿到同仓会话锁（待命 Lease 不占锁）。
	other := &model.Task{
		ID: "pool-lock-2", ProjectID: "p-lock", ProjectPath: work, WorktreePath: work,
		Prompt: "111", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	got, err := rt.acquireRepoSessionLock(context.Background(), other)
	if err != nil || !got {
		t.Fatalf("other task acquire same-repo lock after pool materialize: acquired=%v err=%v", got, err)
	}
	rt.releaseRepoSessionLock(other)

	// 物化失败同样释放锁（fail-closed 且不残留占用）。
	backend.SetFailure(func(op, principal, path string) error {
		if op == sandbox.ACLOpGrantWrite {
			return errors.New("injected acl failure")
		}
		return nil
	})
	failTask := &model.Task{
		ID: "pool-lock-3", ProjectID: "p-lock", ProjectPath: t.TempDir(), WorktreePath: "",
		Prompt: "111", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	failTask.WorktreePath = failTask.ProjectPath
	if err := rt.attempts.Activate(sandbox.NewAttemptIdentity(failTask.ID, failTask.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if err := rt.MaterializePoolLease(context.Background(), failTask); err == nil {
		t.Fatal("MaterializePoolLease succeeded with injected ACL failure, want error")
	}
	backend.SetFailure(nil)
	rt.repoSessionMu.Lock()
	heldAfterFail := len(rt.repoSessionHeld)
	rt.repoSessionMu.Unlock()
	if heldAfterFail != 0 {
		t.Fatalf("repo session lock leaked after failed MaterializePoolLease: held=%d", heldAfterFail)
	}

	// 对照：普通 MaterializeTaskLease 成功后仍持有同仓锁到终态。
	normal := &model.Task{
		ID: "normal-lock-1", ProjectID: "p-lock", ProjectPath: t.TempDir(),
		Prompt: "111", Agent: agent.AgentClaude, SandboxMode: model.SandboxModeSandbox, Attempt: 1,
	}
	normal.WorktreePath = normal.ProjectPath
	if err := rt.attempts.Activate(sandbox.NewAttemptIdentity(normal.ID, normal.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if err := rt.MaterializeTaskLease(context.Background(), normal); err != nil {
		t.Fatalf("MaterializeTaskLease: %v", err)
	}
	rt.repoSessionMu.Lock()
	heldNormal := len(rt.repoSessionHeld)
	rt.repoSessionMu.Unlock()
	if heldNormal == 0 {
		t.Fatal("MaterializeTaskLease must keep repo session lock held until terminal (existing semantics)")
	}
	rt.releaseAllRepoSessionLocks()
}

// P0-3「池 + recycling 行」交接回归：一条卡住的回收行必须在有限预算内返回（超时
// 隔离），保持 recycling 供对账重试，且启动对账整体不被它挂死。
//
// 改前：PreparePoolHandoff 用 context.Background() 同步跑这条链，卡住就永远不让出
// 端口，restart-ready 超时回滚也走不到；改后每层都有 deadline，超时是明确失败而非挂死。
func TestPoolReconcile_RecyclingRowHandoffBoundedThenRetries(t *testing.T) {
	rt, backend, dataRoot := newPoolReconcilerTestRuntime(t)
	pool, err := NewPreparedLeasePool(newFakePoolRepo(), 10*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	const leaseID = "pool-lease-recycling-handoff"
	project := t.TempDir()
	privateRoot := sandbox.TaskPrivateRoot(dataRoot, leaseID, 1)
	if err := os.MkdirAll(privateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	lease := provisionAndReady(t, pool, leaseID, project, project, privateRoot, string(sandbox.LayoutProjectRoot))
	// 12-26 卡死场景的触发条件：池行已处于 recycling。
	if _, err := pool.Recycle(leaseID, "pool_handoff_repro"); err != nil {
		t.Fatalf("mark recycling: %v", err)
	}
	artifacts := PoolLeaseArtifactsFromLease(lease)
	principal := sandbox.AttemptPrincipal(leaseID, 1)
	if err := backend.GrantWrite(principal, project); err != nil {
		t.Fatal(err)
	}

	blocked := PoolReclaimDeps{
		TerminateProcess: func(ctx context.Context, _ PoolLeaseArtifacts) error {
			<-ctx.Done() // 模拟不退出池化 ACP 进程 / srt-win 慢调用
			return ctx.Err()
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	cerr := rt.CleanupLeaseArtifacts(ctx, artifacts, pool, blocked)
	if cerr == nil {
		t.Fatal("卡住的回收行应超时报错（fail-closed），不能静默成功")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("回收未被 ctx 限时: elapsed=%v", elapsed)
	}
	if !strings.Contains(cerr.Error(), "timed out") {
		t.Fatalf("超时错误未标注明确退路: %v", cerr)
	}
	if got, ok := pool.Get(leaseID); !ok || got.State != PoolLeaseStateRecycling {
		t.Fatalf("超时后池行应留在 recycling 供重试: ok=%v state=%q", ok, got.State)
	}
	if !backend.HasEntry(principal, project, sandbox.ACLAccessWrite) {
		t.Fatal("超时后不得在进程未确认退出时撤掉 ACL")
	}

	// 启动对账整体也不被这条卡住的行挂死：ctx 到期即汇总失败返回。
	ctx2, cancel2 := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel2()
	start = time.Now()
	report, rerr := rt.ReconcilePoolLeasesOnStartup(ctx2, pool, nil, blocked)
	if rerr == nil {
		t.Fatal("启动对账应把超时回收记为失败")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("启动对账被卡住的 recycling 行挂死: elapsed=%v", elapsed)
	}
	if len(report.Failed) != 1 || report.Failed[0].LeaseID != leaseID {
		t.Fatalf("超时行未记入 Failed: %+v", report.Failed)
	}

	// 退路可达：慢调用恢复后重试，同一次回收链能走完。
	okDeps := PoolReclaimDeps{TerminateProcess: func(context.Context, PoolLeaseArtifacts) error { return nil }}
	if err := rt.CleanupLeaseArtifacts(context.Background(), artifacts, pool, okDeps); err != nil {
		t.Fatalf("retry CleanupLeaseArtifacts: %v", err)
	}
	if got, _ := pool.Get(leaseID); got.State != PoolLeaseStateRecycled {
		t.Fatalf("retry 后 state=%q, want recycled", got.State)
	}
}
