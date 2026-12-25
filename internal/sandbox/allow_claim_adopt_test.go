package sandbox

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func adoptRunnerForgetCount(r *g10Runner, path string) int {
	n := 0
	for _, c := range r.calls {
		if len(c.args) >= 4 && c.args[0] == "acl" && c.args[1] == "forget" && c.args[3] == path {
			n++
		}
	}
	return n
}

// 跨重启重建 ACL 后端的内存 claim 追踪（I7）：不重建则 ListPrincipals 为空、孤儿清理假成功，
// 且 last-principal 判定失准可能误 forget 其它 Attempt 仍在使用的写根。
func TestSrtWinACLBackend_AdoptAllowClaimsKeepsCrossRestartRefcount(t *testing.T) {
	const shared = `C:\repo\.git\objects`
	grants := []LeaseGrant{
		{
			LeaseID: "l-a", LogicalTaskID: "tA", TaskID: "tA", Attempt: 1,
			Principal: AttemptPrincipal("tA", 1),
			Resource:  Resource{Kind: "path", Value: shared}, Operation: OperationWrite,
			TTL: time.Minute, PolicyVersion: "v1",
		},
		{
			LeaseID: "l-b", LogicalTaskID: "tB", TaskID: "tB", Attempt: 1,
			Principal: AttemptPrincipal("tB", 1),
			Resource:  Resource{Kind: "path", Value: shared}, Operation: OperationWrite,
			TTL: time.Minute, PolicyVersion: "v1",
		},
	}
	// 模拟重启：新 adapter 内存追踪为空（OS DACL 仍是上次运行物化的）。
	runner := &g10Runner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	if got, err := ad.ListPrincipals("attempt:"); err != nil || len(got) != 0 {
		t.Fatalf("pre-adopt principals=%v err=%v, want empty", got, err)
	}
	ad.AdoptAllowClaims(grants)
	got, err := ad.ListPrincipals("attempt:")
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if !slices.Contains(got, AttemptPrincipal("tA", 1)) || !slices.Contains(got, AttemptPrincipal("tB", 1)) {
		t.Fatalf("adopted principals=%v, want both tA/tB", got)
	}
	// 释放 tA：tB 仍持有同一共享写根 → 不得 forget。
	if err := ad.RevokePrincipal(AttemptPrincipal("tA", 1)); err != nil {
		t.Fatalf("RevokePrincipal tA: %v", err)
	}
	if n := adoptRunnerForgetCount(runner, shared); n != 0 {
		t.Fatalf("shared write root forgotten while another principal still claims it: forget=%d", n)
	}
	// 最后一个 principal 释放 → forget 恰好一次。
	if err := ad.RevokePrincipal(AttemptPrincipal("tB", 1)); err != nil {
		t.Fatalf("RevokePrincipal tB: %v", err)
	}
	if n := adoptRunnerForgetCount(runner, shared); n != 1 {
		t.Fatalf("last principal revoke forget count=%d, want 1", n)
	}
	// 幂等：重复撤销不触发额外 forget。
	if err := ad.RevokePrincipal(AttemptPrincipal("tB", 1)); err != nil {
		t.Fatalf("repeat RevokePrincipal tB: %v", err)
	}
	if n := adoptRunnerForgetCount(runner, shared); n != 1 {
		t.Fatalf("repeat revoke forget count=%d, want 1", n)
	}
}

// 重启对账：持久化租约中不属于活跃 Attempt 的孤儿 principal 必须被真实撤销（且只撤销孤儿），
// 活跃 principal 的写根保留。修复前重启后后端内存追踪为空 → ListPrincipals 查不到任何
// attempt principal → Reaper.Reconcile 对孤儿 ACL 不做事、返回假成功。
func TestReconcileLeasesOnStartup_AdoptsPersistedClaimsAndRevokesOrphanACLs(t *testing.T) {
	repo := &memLeaseRepo{}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	m, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts := NewAttemptRegistry()
	m.SetAttemptRegistry(attempts)
	for _, tid := range []string{"task-a", "task-b"} {
		if err := attempts.Activate(NewAttemptIdentity(tid, tid, 1)); err != nil {
			t.Fatal(err)
		}
	}
	activeRoot := t.TempDir()
	orphanRoot := t.TempDir()
	if _, err := m.Grant(persistTestGrant("lease-a", "task-a", "task-a", 1, activeRoot)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Grant(persistTestGrant("lease-b", "task-b", "task-b", 1, orphanRoot)); err != nil {
		t.Fatal(err)
	}

	// 模拟重启：从同一仓库重新加载（内存注册表/ACL 追踪均为空）。
	m2, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts2 := NewAttemptRegistry()
	m2.SetAttemptRegistry(attempts2)
	runner := &g10Runner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	reaper := NewReaper(ad, m2)
	reaper.Attempts = attempts2

	report, err := ReconcileLeasesOnStartup(context.Background(), m2, attempts2, reaper, []ActiveAttempt{{TaskID: "task-a", Attempt: 1}})
	if err != nil {
		t.Fatalf("ReconcileLeasesOnStartup: %v", err)
	}
	if !slices.Contains(report.OrphanLeases, "lease-b") {
		t.Fatalf("orphan leases=%v, want lease-b", report.OrphanLeases)
	}
	if n := adoptRunnerForgetCount(runner, orphanRoot); n != 1 {
		t.Fatalf("orphan write root forget count=%d, want 1 (ACL not revoked after restart)", n)
	}
	if n := adoptRunnerForgetCount(runner, activeRoot); n != 0 {
		t.Fatalf("active write root was forgotten during startup reconcile: forget=%d", n)
	}
	got, err := ad.ListPrincipals("attempt:")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != AttemptPrincipal("task-a", 1) {
		t.Fatalf("principals after reconcile=%v, want only active task-a", got)
	}
}

// 启动对账回归：孤儿会话的读租约不得重建进 holder 会话追踪并重授。
// 真实故障（2026-12-25 发布）：持久化读租约指向被 CodeBuddy 替换的宿主 auth 文件
// （file_id 变化）与已删除的 attempt 目录，srt-win 以 "path was substituted (refusing)"
// 拒绝整批 acl grant --persistent，导致启动 fail-closed 回滚。活跃读租约仍须重授，
// 孤儿写根仍须 forget。
func TestReconcileLeasesOnStartup_SkipsOrphanReadGrantReplay(t *testing.T) {
	repo := &memLeaseRepo{}
	now := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)
	m, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts := NewAttemptRegistry()
	m.SetAttemptRegistry(attempts)
	for _, tid := range []string{"task-a", "task-b"} {
		if err := attempts.Activate(NewAttemptIdentity(tid, tid, 1)); err != nil {
			t.Fatal(err)
		}
	}
	activeRead := t.TempDir()
	orphanRead := filepath.Join(t.TempDir(), "substituted-auth.info") // 不存在/被替换（file_id 变化）
	orphanWrite := t.TempDir()
	activeGrant := persistTestGrant("lease-a-read", "task-a", "task-a", 1, activeRead)
	activeGrant.Operation = OperationRead
	orphanReadGrant := persistTestGrant("lease-b-read", "task-b", "task-b", 1, orphanRead)
	orphanReadGrant.Operation = OperationRead
	for _, g := range []LeaseGrant{activeGrant, orphanReadGrant, persistTestGrant("lease-b-write", "task-b", "task-b", 1, orphanWrite)} {
		if _, err := m.Grant(g); err != nil {
			t.Fatal(err)
		}
	}

	m2, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts2 := NewAttemptRegistry()
	m2.SetAttemptRegistry(attempts2)
	runner := &g10Runner{failOn: func(args []string, stdin string) error {
		if len(args) >= 2 && args[0] == "acl" && args[1] == "grant" && strings.Contains(stdin, orphanRead) {
			return fmt.Errorf("path was substituted (refusing)")
		}
		return nil
	}}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	reaper := NewReaper(ad, m2)
	reaper.Attempts = attempts2

	if _, err := ReconcileLeasesOnStartup(context.Background(), m2, attempts2, reaper, []ActiveAttempt{{TaskID: "task-a", Attempt: 1}}); err != nil {
		t.Fatalf("ReconcileLeasesOnStartup must not replay orphan read claims: %v", err)
	}
	if n := adoptRunnerForgetCount(runner, orphanWrite); n != 1 {
		t.Fatalf("orphan write root forget count=%d, want 1", n)
	}
	for _, c := range runner.calls {
		if len(c.args) >= 2 && c.args[0] == "acl" && c.args[1] == "grant" && strings.Contains(c.stdin, orphanRead) {
			t.Fatalf("orphan read claim was replayed to srt-win: stdin=%s", c.stdin)
		}
	}
	got, err := ad.ListPrincipals("attempt:")
	if err != nil || !slices.Contains(got, AttemptPrincipal("task-a", 1)) || slices.Contains(got, AttemptPrincipal("task-b", 1)) {
		t.Fatalf("principals after reconcile=%v err=%v, want only active task-a", got, err)
	}
}
