package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"pieqi/internal/agent"
)

func TestSecretPolicy_ResolveDualPathsHardLinkAndInheritance(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	makeDirJunctionOrSkip(t, link, secretDir)

	policy := NewSecretPolicy(DenySpec{Path: link, DenyRead: true, DenyWrite: true, Reason: "credential-store"})
	targets, err := policy.ResolveTargets()
	if err != nil {
		t.Fatalf("ResolveTargets: %v", err)
	}
	if len(targets) < 2 {
		t.Fatalf("junction must register given link path + canonical target, got %+v", targets)
	}
	foundGiven, foundCanonical := false, false
	for _, tg := range targets {
		if !tg.DenyRead || !tg.DenyWrite {
			t.Fatalf("denyRead/denyWrite must be preserved per target: %+v", tg)
		}
		if !tg.Subtree || tg.Inheritance != DenyInheritance {
			t.Fatalf("subtree inheritance must be explicit (OI)(CI): %+v", tg)
		}
		if sameCleanPath(tg.Path, link) {
			foundGiven = true
		}
		if sameCleanPath(tg.Path, secretDir) {
			foundCanonical = true
		}
		if !sameCleanPath(tg.CanonicalPath, secretDir) {
			t.Fatalf("canonical target=%q, want %q", tg.CanonicalPath, secretDir)
		}
	}
	if !foundGiven || !foundCanonical {
		t.Fatalf("expected both given(%q) and canonical(%q) targets, got %+v", link, secretDir, targets)
	}

	// 硬链接同身份：同一 FileIdentity 指向同一 deny（策略登记两条路径时身份相同）。
	hard := filepath.Join(base, "hard.txt")
	if err := os.Link(secretFile, hard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	r1, err := resolveDenyPathFollow(secretFile, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := resolveDenyPathFollow(hard, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if !r1.FileIdentity.Valid || !r2.FileIdentity.Valid || !r1.FileIdentity.Same(r2.FileIdentity) {
			t.Fatalf("hardlinks must share FileIdentity: %+v vs %+v", r1.FileIdentity, r2.FileIdentity)
		}
		n, err := fileLinkCountForPath(secretFile)
		if err != nil || n < 2 {
			t.Fatalf("fileLinkCountForPath=%d err=%v, want >=2", n, err)
		}
	}
}

func TestSecretDeny_RefCountPartialReleaseFailClosed(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	spec := DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}

	fake := NewFakeACLBackend()
	mgr := NewSecretDenyManager(fake)
	rev, err := mgr.AddHolder("task:t1:1", spec)
	if err != nil {
		t.Fatalf("AddHolder t1: %v", err)
	}
	if rev != 1 || mgr.Revision() != 1 {
		t.Fatalf("rev=%d mgr=%d, want 1", rev, mgr.Revision())
	}
	if !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) ||
		!fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyWrite) {
		t.Fatalf("deny ACEs not materialized: %+v", fake.Entries())
	}
	snap := mgr.Snapshot()
	if len(snap) != 1 || !snap[0].DenyRead || !snap[0].DenyWrite || len(snap[0].Holders) != 1 || snap[0].Holders[0] != "task:t1:1" || snap[0].Revision != 1 {
		t.Fatalf("unexpected snapshot after first holder: %+v", snap)
	}
	callsAfterFirst := len(fake.Calls())

	rev, err = mgr.AddHolder("task:t2:1", spec)
	if err != nil || rev != 2 {
		t.Fatalf("AddHolder t2 rev=%d err=%v, want 2", rev, err)
	}
	if len(fake.Calls()) != callsAfterFirst {
		t.Fatalf("second holder must not re-apply SID-level deny ACE: calls=%+v", fake.Calls()[callsAfterFirst:])
	}
	snap = mgr.Snapshot()
	if len(snap) != 1 || len(snap[0].Holders) != 2 || snap[0].Holders[0] != "task:t1:1" || snap[0].Holders[1] != "task:t2:1" || snap[0].Revision != 2 {
		t.Fatalf("unexpected snapshot after second holder: %+v", snap)
	}

	// 部分释放：仍有 holder，不撤销 deny。
	rev, err = mgr.RemoveHolder("task:t1:1")
	if err != nil || rev != 3 {
		t.Fatalf("RemoveHolder t1 rev=%d err=%v, want 3", rev, err)
	}
	if !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) || !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyWrite) {
		t.Fatalf("deny revoked while another holder remains: %+v", fake.Entries())
	}
	snap = mgr.Snapshot()
	if len(snap) != 1 || len(snap[0].Holders) != 1 || snap[0].Holders[0] != "task:t2:1" || !snap[0].DenyRead || !snap[0].DenyWrite {
		t.Fatalf("partial release snapshot wrong: %+v", snap)
	}
	// 重复释放幂等。
	rev, err = mgr.RemoveHolder("task:t1:1")
	if err != nil || rev != 3 || mgr.Revision() != 3 {
		t.Fatalf("duplicate RemoveHolder rev=%d mgr=%d err=%v, want unchanged 3", rev, mgr.Revision(), err)
	}
	if !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatal("duplicate release revoked active deny")
	}

	// 最后一个 holder 释放才撤销。
	rev, err = mgr.RemoveHolder("task:t2:1")
	if err != nil || rev != 4 {
		t.Fatalf("RemoveHolder t2 rev=%d err=%v, want 4", rev, err)
	}
	if fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) || fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyWrite) {
		t.Fatalf("deny entries left after last holder: %+v", fake.Entries())
	}
	if len(mgr.Snapshot()) != 0 {
		t.Fatalf("snapshot not empty after last holder: %+v", mgr.Snapshot())
	}
	rev, err = mgr.RemoveHolder("task:t2:1")
	if err != nil || rev != 4 {
		t.Fatalf("duplicate last release rev=%d err=%v, want 4", rev, err)
	}

	// denyRead / denyWrite 独立引用计数。
	mgr2 := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := mgr2.AddHolder("task:a:1", DenySpec{Path: secretDir, DenyRead: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr2.AddHolder("task:b:1", DenySpec{Path: secretDir, DenyWrite: true}); err != nil {
		t.Fatal(err)
	}
	snap2 := mgr2.Snapshot()
	if len(snap2) != 1 || !snap2[0].DenyRead || !snap2[0].DenyWrite {
		t.Fatalf("separate modes not merged: %+v", snap2)
	}
	if _, err := mgr2.RemoveHolder("task:a:1"); err != nil {
		t.Fatal(err)
	}
	snap2 = mgr2.Snapshot()
	if len(snap2) != 1 || snap2[0].DenyRead || !snap2[0].DenyWrite {
		t.Fatalf("denyRead should be revoked independently while denyWrite stays: %+v", snap2)
	}
	if _, err := mgr2.RemoveHolder("task:b:1"); err != nil {
		t.Fatal(err)
	}
	if len(mgr2.Snapshot()) != 0 {
		t.Fatalf("expected empty snapshot: %+v", mgr2.Snapshot())
	}

	// apply 失败 fail-closed + 回滚本次已成功部分。
	failFake := NewFakeACLBackend()
	failFake.SetFailure(func(op, principal, path string) error {
		if op == ACLOpGrantDenyWrite {
			return errors.New("deny-write apply boom")
		}
		return nil
	})
	failMgr := NewSecretDenyManager(failFake)
	if _, err := failMgr.AddHolder("task:x:1", spec); err == nil || ReasonCode(err) != ACLCodeApplyFailed {
		t.Fatalf("apply failure err=%v code=%q, want %q", err, ReasonCode(err), ACLCodeApplyFailed)
	}
	if failMgr.Revision() != 0 || len(failMgr.Snapshot()) != 0 {
		t.Fatalf("failed apply advanced state: rev=%d snap=%+v", failMgr.Revision(), failMgr.Snapshot())
	}
	if len(failFake.Entries()) != 0 {
		t.Fatalf("failed apply left partial ACL entries: %+v", failFake.Entries())
	}

	// revoke 失败 fail-closed 且状态不变（可重试）。
	revokeFake := NewFakeACLBackend()
	revokeMgr := NewSecretDenyManager(revokeFake)
	if _, err := revokeMgr.AddHolder("task:r:1", spec); err != nil {
		t.Fatal(err)
	}
	revBefore := revokeMgr.Revision()
	revokeFake.SetFailure(func(op, principal, path string) error {
		if op == ACLOpRevokeDenyWrite {
			return errors.New("deny-write revoke boom")
		}
		return nil
	})
	if _, err := revokeMgr.RemoveHolder("task:r:1"); err == nil || ReasonCode(err) != ACLCodeApplyFailed {
		t.Fatalf("revoke failure err=%v code=%q", err, ReasonCode(err))
	}
	if revokeMgr.Revision() != revBefore || len(revokeMgr.Snapshot()) != 1 || len(revokeMgr.Snapshot()[0].Holders) != 1 {
		t.Fatalf("failed revoke changed state: rev=%d snap=%+v", revokeMgr.Revision(), revokeMgr.Snapshot())
	}
	if !revokeFake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) || !revokeFake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyWrite) {
		t.Fatalf("failed revoke left partial backend state: %+v", revokeFake.Entries())
	}
}

func TestSecretDeny_AllowCannotOverrideDenyAndHolderIdentity(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "token.txt")
	if err := os.WriteFile(secretFile, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}

	fake := NewFakeACLBackend()
	m := NewMemoryLeaseManager(nil)
	svc := NewLeaseApplyService(m, fake)
	svc.Secrets = NewSecretDenyManager(fake)

	gA := m24Grant("la", "tA", 1, workDir, OperationWrite)
	if _, err := svc.GrantWithSecrets(gA, spec); err != nil {
		t.Fatalf("GrantWithSecrets tA: %v", err)
	}
	// 顺序：秘密 deny 必须先于 allow 授权物化。
	calls := fake.Calls()
	firstDeny, firstAllow := -1, -1
	for i, c := range calls {
		if (c.Op == ACLOpGrantDenyRead || c.Op == ACLOpGrantDenyWrite) && firstDeny < 0 {
			firstDeny = i
		}
		if c.Op == ACLOpGrantWrite && firstAllow < 0 {
			firstAllow = i
		}
	}
	if firstDeny < 0 || firstAllow < 0 || firstDeny > firstAllow {
		t.Fatalf("secret deny must be applied before allow grant: calls=%+v", calls)
	}
	snap := svc.Secrets.Snapshot()
	if len(snap) != 1 || len(snap[0].Holders) != 1 || snap[0].Holders[0] != "task:tA:1" {
		t.Fatalf("secret holder identity must be task:<id>:<attempt>: %+v", snap)
	}

	// Task B allowRead 与 Task A denyRead 相交 -> 拒绝，且不物化 B 的 allow。
	gB := m24Grant("lb", "tB", 1, secretDir, OperationRead)
	if _, err := svc.Grant(gB); err == nil || ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("Task B allowRead must be rejected with %q, got err=%v code=%q", ReasonSecretDenied, err, ReasonCode(err))
	}
	if fake.HasEntry("attempt:tB:1", secretDir, ACLAccessRead) {
		t.Fatal("conflicting allowRead must not be materialized")
	}
	if leaseActiveInPlan(m.Plan(), gB) {
		t.Fatal("conflicting allowRead lease must not be active")
	}
	// Task B 正常 workdir 授权允许。
	gB2 := m24Grant("lb2", "tB", 1, workDir, OperationRead)
	if _, err := svc.Grant(gB2); err != nil {
		t.Fatalf("Task B normal grant should succeed: %v", err)
	}
	if !fake.HasEntry("attempt:tB:1", workDir, ACLAccessRead) {
		t.Fatal("normal Task B grant not materialized")
	}

	// 多 Attempt 精确回收：释放 tA:1 后 tA:2 仍持有 deny；全部释放才撤销。
	workDir2 := filepath.Join(base, "work2")
	if err := os.MkdirAll(workDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	gA2 := m24Grant("la2", "tA", 2, workDir2, OperationWrite)
	if _, err := svc.GrantWithSecrets(gA2, spec); err != nil {
		t.Fatalf("GrantWithSecrets tA:2: %v", err)
	}
	if _, err := svc.RevokeTask("tA", 1); err != nil {
		t.Fatalf("RevokeTask tA:1: %v", err)
	}
	if !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatal("deny removed while tA:2 still holds it")
	}
	snap = svc.Secrets.Snapshot()
	if len(snap) != 1 || len(snap[0].Holders) != 1 || snap[0].Holders[0] != "task:tA:2" {
		t.Fatalf("tA:1 release must keep task:tA:2 deny: %+v", snap)
	}
	if _, err := svc.RevokeTask("tA", 2); err != nil {
		t.Fatalf("RevokeTask tA:2: %v", err)
	}
	if len(svc.Secrets.Snapshot()) != 0 || fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatalf("deny not revoked after last holder: snap=%+v entries=%+v", svc.Secrets.Snapshot(), fake.Entries())
	}
}

func TestSecretDeny_ApplyFailureFailClosedNoAllow(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := NewFakeACLBackend()
	fake.SetFailure(func(op, principal, path string) error {
		if op == ACLOpGrantDenyRead {
			return errors.New("deny apply boom")
		}
		return nil
	})
	m := NewMemoryLeaseManager(nil)
	svc := NewLeaseApplyService(m, fake)
	svc.Secrets = NewSecretDenyManager(fake)
	g := m24Grant("lf", "tF", 1, workDir, OperationWrite)
	if _, err := svc.GrantWithSecrets(g, DenySpec{Path: secretDir, DenyRead: true}); err == nil || ReasonCode(err) != ACLCodeApplyFailed {
		t.Fatalf("deny apply failure err=%v code=%q", err, ReasonCode(err))
	}
	if len(m.Plan().Grants) != 0 || len(fake.Entries()) != 0 {
		t.Fatalf("fail-closed must leave no lease/ACL: plan=%+v entries=%+v", m.Plan(), fake.Entries())
	}
	if svc.ValidateApplied(0) == nil {
		t.Fatal("service must be fail-closed after deny apply failure")
	}
	if len(svc.Secrets.Snapshot()) != 0 || svc.AppliedSecretRevision() != 0 {
		t.Fatalf("secret state changed on failed apply: %+v rev=%d", svc.Secrets.Snapshot(), svc.AppliedSecretRevision())
	}
}

func TestSecretDeny_ApplyPlanWithSecretsOrdering(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	workDir := filepath.Join(base, "work")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewMemoryLeaseManager(nil)
	if _, err := m.Grant(m24Grant("l1", "tP", 1, workDir, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	plan := m.Plan()
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(m, fake)
	svc.Secrets = NewSecretDenyManager(fake)
	secrets := map[string][]DenySpec{
		SecretHolder("tP", 1): {{Path: secretDir, DenyRead: true, DenyWrite: true}},
	}
	rev, err := svc.ApplyPlanWithSecrets(plan, secrets)
	if err != nil || rev != plan.Revision {
		t.Fatalf("ApplyPlanWithSecrets rev=%d err=%v", rev, err)
	}
	calls := fake.Calls()
	firstDeny, firstAllow := -1, -1
	for i, c := range calls {
		if (c.Op == ACLOpGrantDenyRead || c.Op == ACLOpGrantDenyWrite) && firstDeny < 0 {
			firstDeny = i
		}
		if c.Op == ACLOpGrantWrite && firstAllow < 0 {
			firstAllow = i
		}
	}
	if firstDeny < 0 || firstAllow < 0 || firstDeny > firstAllow {
		t.Fatalf("plan secrets must be applied before allow ACL: calls=%+v", calls)
	}
}

func TestSecretDeny_HardLinkIdentityBlocksAlias(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("FileIdentity valid only on Windows")
	}
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(orig, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliasDir := filepath.Join(base, "alias")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(aliasDir, "alias.txt")
	mgr := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := mgr.AddHolder("task:hl:1", DenySpec{Path: orig, DenyRead: true}); err != nil {
		t.Fatalf("AddHolder single-link file: %v", err)
	}
	// 先 stamp 单链接文件后再新建硬链接：共享文件对象，仍按同 FileIdentity 拦截。
	if err := os.Link(orig, alias); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	if err := mgr.CheckPath(alias, OperationRead); err == nil || ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("hardlink alias must be denied by same FileIdentity, err=%v code=%q", err, ReasonCode(err))
	}
	if err := mgr.CheckPath(alias, OperationWrite); err != nil {
		t.Fatalf("denyRead must not block write mode: %v", err)
	}
	// 新登记（已存在多硬链接）必须 fail-closed，不再静默物化。
	mgr2 := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := mgr2.AddHolder("task:hl2:1", DenySpec{Path: orig, DenyRead: true}); err == nil || ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("multi-hardlink AddHolder err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkDetected)
	}
	if len(mgr2.Snapshot()) != 0 {
		t.Fatalf("failed multi-hardlink registration left state: %+v", mgr2.Snapshot())
	}
}

func TestSecretDeny_ReaperPreciseReleaseAndReconcile(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	spec := DenySpec{Path: secretDir, DenyRead: true}
	fake := NewFakeACLBackend()
	secrets := NewSecretDenyManager(fake)
	m := NewMemoryLeaseManager(nil)
	for _, tc := range []struct {
		id, task string
		attempt  int
	}{
		{"l1", "t1", 1}, {"l2", "t1", 2}, {"l3", "t10", 1},
	} {
		g := m24Grant(tc.id, tc.task, tc.attempt, filepath.Join(base, tc.id), OperationWrite)
		if _, err := m.Grant(g); err != nil {
			t.Fatal(err)
		}
		if err := fake.GrantWrite(AttemptPrincipal(tc.task, tc.attempt), g.Resource.Value); err != nil {
			t.Fatal(err)
		}
		if _, err := secrets.AddHolder(SecretHolder(tc.task, tc.attempt), spec); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReaper(fake, m)
	r.Secrets = secrets
	ctx := context.Background()

	res, err := r.ReapAttempt(ctx, "t1", 1)
	if err != nil {
		t.Fatalf("ReapAttempt t1:1: %v", err)
	}
	if res.Count != 1 || res.Principals[0] != "attempt:t1:1" {
		t.Fatalf("reap result=%+v", res)
	}
	if !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatal("shared secret deny revoked while t1:2/t10:1 still hold it")
	}
	for _, holder := range []string{"task:t1:2", "task:t10:1"} {
		if !secrets.HasHolder(holder) {
			t.Fatalf("holder %s wrongly released by t1:1 reap", holder)
		}
	}
	revAfterT1 := secrets.Revision()
	res, err = r.ReapAttempt(ctx, "t1", 1)
	if err != nil || res.Count != 0 {
		t.Fatalf("duplicate reap result=%+v err=%v", res, err)
	}
	if secrets.Revision() != revAfterT1 {
		t.Fatalf("duplicate reap changed secret revision: %d vs %d", secrets.Revision(), revAfterT1)
	}

	if _, err := r.ReapTask(ctx, "t1"); err != nil {
		t.Fatalf("ReapTask t1: %v", err)
	}
	if secrets.HasHolder("task:t1:2") {
		t.Fatal("t1:2 holder left after task reap")
	}
	if !secrets.HasHolder("task:t10:1") || !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatal("task t10:1 deny wrongly removed by t1 reap")
	}
	if _, err := r.ReapAttempt(ctx, "t10", 1); err != nil {
		t.Fatal(err)
	}
	if len(secrets.Snapshot()) != 0 || fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatalf("secret deny left after all reaped: snap=%+v entries=%+v", secrets.Snapshot(), fake.Entries())
	}

	// Reconcile 仅释放不活跃 task holder。
	if _, err := secrets.AddHolder(SecretHolder("t1", 1), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.AddHolder(SecretHolder("t9", 1), spec); err != nil {
		t.Fatal(err)
	}
	rr, err := r.Reconcile(ctx, []ActiveAttempt{{TaskID: "t1", Attempt: 1}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if len(rr.ReclaimedSecret) != 1 || rr.ReclaimedSecret[0] != "task:t9:1" {
		t.Fatalf("Reconcile secret result=%+v", rr)
	}
	if secrets.HasHolder("task:t9:1") {
		t.Fatal("inactive secret holder not released")
	}
	if !secrets.HasHolder("task:t1:1") {
		t.Fatal("active secret holder wrongly released")
	}
}

func TestSecretDeny_FilesystemServiceBlocksHostWrite(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("FilesystemService same-handle implementation requires Windows")
	}
	base := t.TempDir()
	work := filepath.Join(base, "work")
	secretDir := filepath.Join(work, "secret")
	normalDir := filepath.Join(work, "normal")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(normalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := LeasePlan{Revision: 1, Grants: []LeaseGrant{{
		LeaseID: "lw", TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: Resource{Kind: "path", Value: work}, Operation: OperationWrite, PolicyVersion: "v5",
	}}}
	fake := NewFakeACLBackend()
	secrets := NewSecretDenyManager(fake)
	if _, err := secrets.AddHolder("task:t1:1", DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}); err != nil {
		t.Fatal(err)
	}
	svc := NewFilesystemService()
	req := ValidateWriteRequest{
		Plan: plan, LeaseID: "lw", Operation: OperationWrite,
		RequestedPath: secretFile, SecretDenies: secrets,
	}
	if _, rej := svc.ValidateWrite(context.Background(), req); rej == nil || rej.Code != ReasonSecretDenied {
		t.Fatalf("host write via FilesystemService must be denied by secret deny: %+v", rej)
	}
	if err := svc.WriteFile(context.Background(), req, []byte("overwritten")); err == nil || ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("WriteFile must reject denied path: %v", err)
	}
	got, _ := os.ReadFile(secretFile)
	if string(got) != "orig" {
		t.Fatalf("denied secret file modified: %q", string(got))
	}
	normalFile := filepath.Join(normalDir, "ok.txt")
	if err := os.WriteFile(normalFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	req2 := req
	req2.RequestedPath = normalFile
	if _, rej := svc.ValidateWrite(context.Background(), req2); rej != nil {
		t.Fatalf("normal path should not be blocked by secret deny: %+v", rej)
	}
}

func TestSecretDeny_VerifySecretDenyDoctor(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := mgr.AddHolder("task:t1:1", DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}); err != nil {
		t.Fatal(err)
	}
	rep := mgr.VerifySecretDeny(context.Background(), SecretDenyVerifyRequest{Mode: DenyProbeSimulated, Paths: []string{secretDir}})
	if !rep.OK || len(rep.Results) != 2 {
		raw, _ := json.Marshal(rep)
		t.Fatalf("simulated verify = %+v json=%s", rep, raw)
	}
	for _, it := range rep.Results {
		if !it.Effective || !it.ProbeDenied || !it.OK {
			t.Fatalf("verify item not ok: %+v", it)
		}
	}
	unregistered := filepath.Join(base, "other")
	if err := os.MkdirAll(unregistered, 0o755); err != nil {
		t.Fatal(err)
	}
	rep = mgr.Doctor(context.Background(), SecretDenyVerifyRequest{Paths: []string{unregistered}})
	if rep.OK || len(rep.Results) == 0 || rep.Results[0].OK {
		t.Fatalf("unregistered path simulated verify must fail: %+v", rep)
	}
	called := 0
	rep = mgr.VerifySecretDeny(context.Background(), SecretDenyVerifyRequest{
		Mode: DenyProbeReal, Paths: []string{secretDir}, Probe: func(ctx context.Context, path string, op Operation) (bool, string, error) {
			called++
			return true, "access denied", nil
		},
	})
	if !rep.OK || called != 2 {
		t.Fatalf("real probe verify = %+v called=%d", rep, called)
	}
	rep = mgr.VerifySecretDeny(context.Background(), SecretDenyVerifyRequest{
		Mode: DenyProbeReal, Paths: []string{secretDir}, Probe: func(ctx context.Context, path string, op Operation) (bool, string, error) {
			return false, "still readable", nil
		},
	})
	if rep.OK {
		t.Fatalf("real probe readable must fail report: %+v", rep)
	}
	rep = mgr.VerifySecretDeny(context.Background(), SecretDenyVerifyRequest{Mode: DenyProbeReal, Paths: []string{secretDir}})
	if rep.OK || rep.Results[0].Error == "" {
		t.Fatalf("real probe without runner must fail: %+v", rep)
	}
}

type denyRunnerCall struct {
	name  string
	args  []string
	stdin string
}

type denyRecordingRunner struct {
	calls  []denyRunnerCall
	failOn string // substring matched against args+stdin
}

func (r *denyRecordingRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	r.calls = append(r.calls, denyRunnerCall{name: name, args: append([]string(nil), args...), stdin: stdin})
	if r.failOn != "" {
		joined := strings.Join(args, " ") + " " + stdin
		if strings.Contains(joined, r.failOn) {
			return "", "runner boom", errors.New("runner boom")
		}
	}
	return "", "", nil
}

func TestSrtWinACLBackend_DenyCLIMapping(t *testing.T) {
	runner := &denyRecordingRunner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", runner)
	ad.DenyHolderPID = "222"
	if err := ad.GrantDenyRead("attempt:t1:1", `C:\secret`); err != nil {
		t.Fatalf("GrantDenyRead: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls=%+v", runner.calls)
	}
	c := runner.calls[0]
	if c.args[0] != "acl" || c.args[1] != "stamp" ||
		!strings.Contains(strings.Join(c.args, " "), "--holder-pid 222") ||
		!strings.Contains(strings.Join(c.args, " "), "--sandbox-user-sid S-1-test") {
		t.Fatalf("stamp args wrong: %+v", c.args)
	}
	if !strings.Contains(c.stdin, `"denyRead"`) || !strings.Contains(c.stdin, `C:\\secret`) {
		t.Fatalf("deny-read stdin JSON wrong: %s", c.stdin)
	}
	if err := ad.GrantDenyWrite("attempt:t1:1", `C:\secret\w`); err != nil {
		t.Fatalf("GrantDenyWrite: %v", err)
	}
	if len(runner.calls) != 2 || !strings.Contains(runner.calls[1].stdin, `"denyWrite"`) {
		t.Fatalf("deny-write stdin wrong: %+v", runner.calls)
	}
	// 撤销单个路径：srt-win 只能 holder 级 restore，随后重 stamp 剩余路径。
	if err := ad.RevokeDenyRead("attempt:t1:1", `C:\secret`); err != nil {
		t.Fatalf("RevokeDenyRead: %v", err)
	}
	if len(runner.calls) != 4 {
		t.Fatalf("expected restore + restamp calls, got %+v", runner.calls)
	}
	restoreCall := runner.calls[2]
	if restoreCall.args[0] != "acl" || restoreCall.args[1] != "restore" ||
		!strings.Contains(strings.Join(restoreCall.args, " "), "--holder-pid 222") ||
		!strings.Contains(strings.Join(restoreCall.args, " "), "--json") {
		t.Fatalf("restore args wrong: %+v", restoreCall.args)
	}
	restamp := runner.calls[3]
	if restamp.args[0] != "acl" || restamp.args[1] != "stamp" || !strings.Contains(restamp.stdin, `"denyWrite"`) || strings.Contains(restamp.stdin, `"denyRead"`) {
		t.Fatalf("restamp remaining deny-write wrong: %+v", restamp)
	}
	// 撤销最后一项 deny-write：仅 restore。
	if err := ad.RevokeDenyWrite("attempt:t1:1", `C:\secret\w`); err != nil {
		t.Fatalf("RevokeDenyWrite: %v", err)
	}
	if len(runner.calls) != 5 || runner.calls[4].args[1] != "restore" {
		t.Fatalf("final revoke calls wrong: %+v", runner.calls)
	}
	if err := ad.RestoreDenies("any"); err != nil {
		t.Fatalf("RestoreDenies: %v", err)
	}
	if len(runner.calls) != 6 || runner.calls[5].args[1] != "restore" {
		t.Fatalf("RestoreDenies calls wrong: %+v", runner.calls)
	}

	// stamp 失败必须返回 error（fail-closed）。
	failRunner := &denyRecordingRunner{failOn: `"denyRead"`}
	failAd := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", failRunner)
	if err := failAd.GrantDenyRead("attempt:t1:1", `C:\secret`); err == nil {
		t.Fatal("stamp failure must return error")
	}
	// restore 失败时 revoke 返回 error 且不丢失追踪（可重试）。
	retryRunner := &denyRecordingRunner{}
	retryAd := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", retryRunner)
	if err := retryAd.GrantDenyRead("attempt:t1:1", `C:\secret`); err != nil {
		t.Fatal(err)
	}
	retryRunner.failOn = "restore"
	if err := retryAd.RevokeDenyRead("attempt:t1:1", `C:\secret`); err == nil {
		t.Fatal("restore failure must return error")
	}
	retryRunner.failOn = ""
	if err := retryAd.RevokeDenyRead("attempt:t1:1", `C:\secret`); err != nil {
		t.Fatalf("retry revoke after restore failure: %v", err)
	}
}

func TestSecretDeny_NonSandboxUnchanged(t *testing.T) {
	// 未启用沙箱：LeaseSandbox 默认恒 InLease；未配置 Secrets 的 LeaseApplyService 行为不变。
	sb := &LeaseSandbox{Enabled: false}
	if got := sb.Check(nil, agentPermissionRequestForTest()); got != InLease {
		t.Fatalf("disabled sandbox verdict=%v, want InLease", got)
	}
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := NewFakeACLBackend()
	m := NewMemoryLeaseManager(nil)
	svc := NewLeaseApplyService(m, fake)
	if svc.Secrets != nil {
		t.Fatal("Secrets must be nil by default")
	}
	if _, err := svc.Grant(m24Grant("l1", "t1", 1, work, OperationWrite)); err != nil {
		t.Fatalf("grant without secrets: %v", err)
	}
	for _, c := range fake.Calls() {
		if strings.HasPrefix(c.Op, "grant_deny") || strings.HasPrefix(c.Op, "revoke_deny") {
			t.Fatalf("unexpected secret deny call on non-secret service: %+v", c)
		}
	}
}

// agentPermissionRequestForTest 避免在测试文件引入多余依赖（Check 在 Enabled=false 时不读 req）。
func agentPermissionRequestForTest() agent.PermissionRequest {
	return agent.PermissionRequest{}
}
