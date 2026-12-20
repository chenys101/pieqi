package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func m24Grant(id, taskID string, attempt int, path string, op Operation) LeaseGrant {
	return LeaseGrant{
		LeaseID: id, TaskID: taskID, Attempt: attempt, Principal: AttemptPrincipal(taskID, attempt),
		Resource: Resource{Kind: "path", Value: path}, Operation: op,
		TTL: time.Minute, PolicyVersion: "v5",
	}
}

func TestLeaseApply_GrantRevokeRevisionSync(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(m, fake)

	g1 := m24Grant("l1", "t1", 1, "C:/repo/a.go", OperationWrite)
	g1.Principal = "" // 默认 principal 落到 attempt:t1:1
	rev1, err := svc.Grant(g1)
	if err != nil {
		t.Fatalf("grant l1: %v", err)
	}
	if rev1 != 1 || rev1 != m.CurrentRevision() || svc.AppliedRevision() != rev1 {
		t.Fatalf("rev1=%d manager=%d service=%d", rev1, m.CurrentRevision(), svc.AppliedRevision())
	}
	if err := svc.ValidateApplied(rev1); err != nil {
		t.Fatalf("ValidateApplied(%d): %v", rev1, err)
	}
	if !fake.HasEntry("attempt:t1:1", "C:/repo/a.go", ACLAccessWrite) {
		t.Fatalf("write ACL not materialized: %+v", fake.Entries())
	}

	g2 := m24Grant("l2", "t1", 1, "C:/repo/b.go", OperationRead)
	rev2, err := svc.Grant(g2)
	if err != nil || rev2 != 2 {
		t.Fatalf("grant l2 rev=%d err=%v, want 2", rev2, err)
	}
	if !fake.HasEntry("attempt:t1:1", "C:/repo/b.go", ACLAccessRead) {
		t.Fatalf("read ACL not materialized: %+v", fake.Entries())
	}
	if !errors.Is(svc.ValidateApplied(rev1), ErrStaleRevision) {
		t.Fatalf("stale applied revision %d must be rejected", rev1)
	}
	if err := svc.ValidateApplied(rev2); err != nil {
		t.Fatalf("current applied revision %d rejected: %v", rev2, err)
	}

	rev3, err := svc.Revoke("l1")
	if err != nil || rev3 != 3 || rev3 != m.CurrentRevision() {
		t.Fatalf("revoke l1 rev=%d err=%v, want 3", rev3, err)
	}
	if fake.HasEntry("attempt:t1:1", "C:/repo/a.go", ACLAccessWrite) {
		t.Fatal("revoked write ACL still materialized")
	}
	if !errors.Is(svc.ValidateApplied(rev2), ErrStaleRevision) {
		t.Fatal("pre-revoke applied revision must be stale")
	}
	if err := svc.ValidateApplied(rev3); err != nil {
		t.Fatalf("ValidateApplied(%d): %v", rev3, err)
	}
	// 重复撤销幂等返回当前 revision。
	rev3b, err := svc.Revoke("l1")
	if err != nil || rev3b != rev3 {
		t.Fatalf("duplicate revoke rev=%d err=%v, want %d", rev3b, err, rev3)
	}
	if err := svc.ValidateApplied(rev3); err != nil {
		t.Fatalf("after idempotent revoke: %v", err)
	}

	// 按任务撤销：l2 被回收并返回新 revision。
	rev4, err := svc.RevokeTask("t1", 1)
	if err != nil || rev4 != 4 {
		t.Fatalf("revoke task rev=%d err=%v, want 4", rev4, err)
	}
	if fake.HasEntry("attempt:t1:1", "C:/repo/b.go", ACLAccessRead) {
		t.Fatalf("task lease ACL not revoked: %+v", fake.Entries())
	}
	if err := svc.ValidateApplied(rev4); err != nil {
		t.Fatalf("ValidateApplied(%d): %v", rev4, err)
	}
}

func TestLeaseApply_ApplyFailureFailClosed(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	fake := NewFakeACLBackend()
	fake.SetFailure(func(op, principal, path string) error {
		if op == ACLOpGrantWrite {
			return errors.New("backend boom")
		}
		return nil
	})
	svc := NewLeaseApplyService(m, fake)
	g := m24Grant("l-fail", "t1", 1, "C:/repo/a.go", OperationWrite)
	rev, err := svc.Grant(g)
	if err == nil || rev != 0 {
		t.Fatalf("grant should fail-closed: rev=%d err=%v", rev, err)
	}
	if ReasonCode(err) != ACLCodeApplyFailed {
		t.Fatalf("reason code=%q, want %q (err=%v)", ReasonCode(err), ACLCodeApplyFailed, err)
	}
	if svc.AppliedRevision() != 0 {
		t.Fatalf("applied revision advanced on failure: %d", svc.AppliedRevision())
	}
	if err := svc.ValidateApplied(0); err == nil {
		t.Fatal("fail-closed service must reject any applied revision")
	}
	if len(m.Plan().Grants) != 0 {
		t.Fatalf("failed grant left active manager lease: %+v", m.Plan().Grants)
	}
	if len(fake.Entries()) != 0 {
		t.Fatalf("failed grant left ACL entries: %+v", fake.Entries())
	}
	// 仍 fail-closed：即便清掉失败注入也不得把未物化的状态当成功。
	fake.SetFailure(nil)
	if _, err := svc.Grant(g); err == nil {
		t.Fatal("retry of failed/revoked lease must stay rejected")
	}
	// 新的完整成功物化才恢复 service。
	g2 := m24Grant("l-ok", "t1", 1, "C:/repo/b.go", OperationWrite)
	revOK, err := svc.Grant(g2)
	if err != nil || revOK != m.CurrentRevision() || svc.AppliedRevision() != revOK {
		t.Fatalf("recovery grant rev=%d manager=%d err=%v", revOK, m.CurrentRevision(), err)
	}
	if err := svc.ValidateApplied(revOK); err != nil {
		t.Fatalf("recovered service ValidateApplied: %v", err)
	}
}

func TestLeaseApply_ApplyPlanRevisionAndForgedGrantRejected(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(m, fake)
	g := m24Grant("l1", "t1", 1, "C:/repo/a.go", OperationWrite)
	if _, err := m.Grant(g); err != nil {
		t.Fatal(err)
	}
	plan := m.Plan()
	badRev := plan
	badRev.Revision = plan.Revision + 1
	if _, err := svc.ApplyPlan(badRev); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale plan revision err=%v, want ErrStaleRevision", err)
	}
	forged := plan
	forged.Grants = append(append([]LeaseGrant(nil), plan.Grants...), m24Grant("forged", "t1", 1, "C:/repo/evil.go", OperationWrite))
	if _, err := svc.ApplyPlan(forged); err == nil || ReasonCode(err) != ACLCodeInvalidRequest {
		t.Fatalf("forged plan grant err=%v, want invalid request", err)
	}
	if fake.HasEntry("attempt:t1:1", "C:/repo/evil.go", ACLAccessWrite) {
		t.Fatal("forged grant must not be materialized")
	}
	rev, err := svc.ApplyPlan(plan)
	if err != nil || rev != plan.Revision {
		t.Fatalf("apply valid plan rev=%d err=%v", rev, err)
	}
	if !fake.HasEntry("attempt:t1:1", "C:/repo/a.go", ACLAccessWrite) {
		t.Fatal("valid plan grant not materialized")
	}
	if err := svc.ValidateApplied(rev); err != nil {
		t.Fatalf("ValidateApplied after ApplyPlan: %v", err)
	}
}

func TestLeaseApply_EmptyRootAuthorizedBeforeCheckout(t *testing.T) {
	root := t.TempDir() // 已存在空目录
	metaDir := filepath.Join(root, "git-meta")

	m := NewMemoryLeaseManager(nil)
	if _, err := m.Grant(m24Grant("root-write", "t1", 1, root, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Grant(m24Grant("meta-write", "t1", 1, metaDir, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	plan := m.Plan()
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(m, fake)

	checkoutRan := false
	rev, err := svc.ApplyPlanForCheckout(CheckoutMaterializeRequest{
		Plan:    plan,
		RootDir: root,
		Checkout: func(r string) error {
			checkoutRan = true
			// checkout 时：根目录写 ACE 必须已授，其余 grant 必须尚未授（顺序约束）。
			if !fake.HasEntry("attempt:t1:1", root, ACLAccessWrite) {
				return errors.New("root write must be granted before checkout")
			}
			if fake.HasEntry("attempt:t1:1", metaDir, ACLAccessWrite) {
				return errors.New("metadata grants must be applied after checkout")
			}
			entries, err := os.ReadDir(r)
			if err != nil {
				return err
			}
			if len(entries) != 0 {
				return errors.New("root must be empty when authorized/filled by checkout")
			}
			return os.WriteFile(filepath.Join(r, "file.txt"), []byte("x"), 0o600)
		},
	})
	if err != nil {
		t.Fatalf("ApplyPlanForCheckout: %v", err)
	}
	if !checkoutRan || rev != plan.Revision || svc.AppliedRevision() != rev {
		t.Fatalf("checkoutRan=%v rev=%d planRev=%d", checkoutRan, rev, plan.Revision)
	}
	if !fake.HasEntry("attempt:t1:1", metaDir, ACLAccessWrite) {
		t.Fatal("remaining grant not materialized after checkout")
	}
	calls := fake.Calls()
	if len(calls) < 2 || calls[0].Op != ACLOpGrantWrite || !sameCleanPath(calls[0].Path, root) {
		t.Fatalf("first backend call must be root write grant, got %+v", calls)
	}
	if err := svc.ValidateApplied(rev); err != nil {
		t.Fatalf("ValidateApplied after checkout materialize: %v", err)
	}
}

func TestLeaseApply_CheckoutOrderRejectsNonEmptyOrMissingRootGrant(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	root := t.TempDir()
	if _, err := m.Grant(m24Grant("root-write", "t1", 1, root, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	plan := m.Plan()
	if err := os.WriteFile(filepath.Join(root, "existing.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(m, fake)
	called := false
	_, err := svc.ApplyPlanForCheckout(CheckoutMaterializeRequest{
		Plan: plan, RootDir: root,
		Checkout: func(string) error { called = true; return nil },
	})
	if err == nil || ReasonCode(err) != ACLCodeRootNotEmpty {
		t.Fatalf("non-empty root err=%v code=%q, want %q", err, ReasonCode(err), ACLCodeRootNotEmpty)
	}
	if called || len(fake.Calls()) != 0 {
		t.Fatalf("non-empty root must fail before any grant/checkout: called=%v calls=%+v", called, fake.Calls())
	}

	// 缺根目录写 grant：拒绝且不 checkout。
	m2 := NewMemoryLeaseManager(nil)
	other := filepath.Join(t.TempDir(), "meta")
	if _, err := m2.Grant(m24Grant("meta-only", "t2", 1, other, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	fake2 := NewFakeACLBackend()
	svc2 := NewLeaseApplyService(m2, fake2)
	called2 := false
	_, err = svc2.ApplyPlanForCheckout(CheckoutMaterializeRequest{
		Plan: m2.Plan(), RootDir: t.TempDir(),
		Checkout: func(string) error { called2 = true; return nil },
	})
	if err == nil || ReasonCode(err) != ACLCodeRootGrantMissing {
		t.Fatalf("missing root grant err=%v code=%q", err, ReasonCode(err))
	}
	if called2 || len(fake2.Calls()) != 0 {
		t.Fatalf("missing root grant must not checkout/grant: called=%v calls=%+v", called2, fake2.Calls())
	}
}

func TestLeaseApply_CheckoutFailureFailClosed(t *testing.T) {
	root := t.TempDir()
	m := NewMemoryLeaseManager(nil)
	if _, err := m.Grant(m24Grant("root-write", "t1", 1, root, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(m, fake)
	_, err := svc.ApplyPlanForCheckout(CheckoutMaterializeRequest{
		Plan: m.Plan(), RootDir: root,
		Checkout: func(string) error { return errors.New("checkout boom") },
	})
	if err == nil || ReasonCode(err) != ACLCodeApplyFailed {
		t.Fatalf("checkout failure err=%v code=%q", err, ReasonCode(err))
	}
	if fake.HasEntry("attempt:t1:1", root, ACLAccessWrite) {
		t.Fatal("failed checkout must roll back root grant")
	}
	if svc.AppliedRevision() != 0 {
		t.Fatalf("checkout failure advanced applied revision: %d", svc.AppliedRevision())
	}
	if err := svc.ValidateApplied(0); err == nil {
		t.Fatal("checkout failure must leave service fail-closed")
	}
}

func TestReaper_ReapAttemptIdempotentAndPrefixIsolation(t *testing.T) {
	fake := NewFakeACLBackend()
	for _, p := range []string{"attempt:t1:1", "attempt:t1:10", "attempt:t1:2", "attempt:t10:1", "host:admin"} {
		if err := fake.GrantWrite(p, "C:/repo/a.go"); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMemoryLeaseManager(nil)
	for _, g := range []LeaseGrant{
		m24Grant("t1a1", "t1", 1, "C:/repo/a.go", OperationWrite),
		m24Grant("t1a2", "t1", 2, "C:/repo/a.go", OperationWrite),
		m24Grant("t1a10", "t1", 10, "C:/repo/a.go", OperationWrite),
		m24Grant("t10a1", "t10", 1, "C:/repo/a.go", OperationWrite),
	} {
		if _, err := m.Grant(g); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReaper(fake, m)
	ctx := context.Background()

	res, err := r.ReapAttempt(ctx, "t1", 1)
	if err != nil {
		t.Fatalf("reap t1 attempt1: %v", err)
	}
	if res.Count != 1 || len(res.Principals) != 1 || res.Principals[0] != "attempt:t1:1" {
		t.Fatalf("reap result=%+v, want only attempt:t1:1", res)
	}
	if fake.HasPrincipal("attempt:t1:1") {
		t.Fatal("attempt:t1:1 ACL/SID still present")
	}
	for _, keep := range []string{"attempt:t1:10", "attempt:t1:2", "attempt:t10:1", "host:admin"} {
		if !fake.HasPrincipal(keep) {
			t.Fatalf("prefix reap wrongly removed %s", keep)
		}
	}
	if leaseActiveInPlan(m.Plan(), m24Grant("t1a1", "t1", 1, "C:/repo/a.go", OperationWrite)) {
		t.Fatal("manager lease t1/1 still active after reap")
	}
	if !leaseActiveInPlan(m.Plan(), m24Grant("t1a2", "t1", 2, "C:/repo/a.go", OperationWrite)) ||
		!leaseActiveInPlan(m.Plan(), m24Grant("t10a1", "t10", 1, "C:/repo/a.go", OperationWrite)) {
		t.Fatal("reap removed other attempt/task manager leases")
	}

	// 重复回收幂等。
	res2, err := r.ReapAttempt(ctx, "t1", 1)
	if err != nil || res2.Count != 0 || len(res2.Principals) != 0 {
		t.Fatalf("repeated reap result=%+v err=%v, want count 0", res2, err)
	}

	// 按任务回收全部 Attempt：t1:2 与 t1:10 回收，t10:1/host:admin 保留。
	resTask, err := r.ReapTask(ctx, "t1")
	if err != nil {
		t.Fatalf("reap task: %v", err)
	}
	if resTask.Count != 2 {
		t.Fatalf("reap task count=%d want 2 (%+v)", resTask.Count, resTask.Principals)
	}
	if fake.HasPrincipal("attempt:t1:2") || fake.HasPrincipal("attempt:t1:10") {
		t.Fatal("t1 attempts not all reclaimed")
	}
	if !fake.HasPrincipal("attempt:t10:1") || !fake.HasPrincipal("host:admin") {
		t.Fatal("task reap leaked into t10 or non-attempt principal")
	}
	if _, err := r.ReapAttempt(ctx, "bad:id", 1); err == nil {
		t.Fatal("invalid task id must be rejected")
	}
}

func TestReaper_ReconcileKeepsActiveAndReclaimsOrphans(t *testing.T) {
	fake := NewFakeACLBackend()
	for _, p := range []string{"attempt:t1:1", "attempt:t1:2", "attempt:t9:1", "host:admin"} {
		if err := fake.GrantWrite(p, "C:/repo/a.go"); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReaper(fake)
	ctx := context.Background()
	res, err := r.Reconcile(ctx, []ActiveAttempt{{TaskID: "t1", Attempt: 1}, {TaskID: "t3", Attempt: 1}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.Count != 2 || len(res.Reclaimed) != 2 {
		t.Fatalf("reconcile result=%+v, want reclaim 2", res)
	}
	if !fake.HasPrincipal("attempt:t1:1") || !fake.HasPrincipal("host:admin") {
		t.Fatal("reconcile removed active or non-attempt principal")
	}
	if fake.HasPrincipal("attempt:t1:2") || fake.HasPrincipal("attempt:t9:1") {
		t.Fatal("reconcile left orphan principals")
	}
	res2, err := r.Reconcile(ctx, []ActiveAttempt{{TaskID: "t1", Attempt: 1}})
	if err != nil || res2.Count != 0 {
		t.Fatalf("repeat reconcile result=%+v err=%v, want 0", res2, err)
	}
}

func TestACLBackend_DenyReadAndAdapterNotExecuted(t *testing.T) {
	fake := NewFakeACLBackend()
	if err := fake.GrantDenyRead("attempt:t1:1", "C:/Users/secret"); err != nil {
		t.Fatal(err)
	}
	if !fake.HasEntry("attempt:t1:1", "C:/Users/secret", ACLAccessDenyRead) {
		t.Fatal("deny-read not recorded")
	}
	if err := fake.RevokeDenyRead("attempt:t1:1", "C:/Users/secret"); err != nil {
		t.Fatal(err)
	}
	if fake.HasEntry("attempt:t1:1", "C:/Users/secret", ACLAccessDenyRead) {
		t.Fatal("deny-read not revoked")
	}
	// adapter 构造不执行任何命令；真实 srt-win 在单测中绝不调用。
	adapter := NewSrtWinACLBackend("srt-win-must-not-run.exe", "1234", "S-1-5-21-test", nil)
	if adapter == nil || adapter.Binary == "" {
		t.Fatal("adapter constructor must be side-effect-free")
	}
	// 未注入 runner 时 NewSrtWinACLBackend 填默认 runner；测试只用 fake runner 断言命令构造。
	fr := &recordingACLRunner{}
	ad2 := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-5-21-test", fr)
	if err := ad2.GrantWrite("attempt:t1:1", `C:\repo\a.go`); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 1 || fr.name != "srt-win.exe" || fr.stdin == "" {
		t.Fatalf("adapter command construction unexpected: name=%q stdin=%q", fr.name, fr.stdin)
	}
}

type recordingACLRunner struct {
	calls []ACLBackendCall
	name  string
	stdin string
}

func (r *recordingACLRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	r.name = name
	r.stdin = stdin
	r.calls = append(r.calls, ACLBackendCall{Op: "exec", Principal: name, Path: stdin})
	return "", "", nil
}
