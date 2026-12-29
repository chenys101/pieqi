package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"
)

func fakeHasPathEntry(backend *FakeACLBackend, principal, path, access string) bool {
	want := srtWinPathKey(path)
	for _, e := range backend.Entries() {
		if e.Principal == principal && e.Access == access && srtWinPathKey(e.Path) == want {
			return true
		}
	}
	return false
}

// 回归：holder 级 revoke（模拟 doctor cleanupGrant 的 acl revoke --holder-pid）清掉全部
// 会话读授权后，RestampReadGrants 必须恢复已物化的读租约，且私有根仍无写授权。
func TestLeaseApplyService_RestampReadGrantsAfterHolderLevelRevoke(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	private := filepath.Join(base, "private")
	for _, d := range []string{work, private} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	task := planTestTask("t-restamp", 1, work)
	plan, _, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		ReadRoots:    func(*model.Task) ([]string, error) { return []string{private}, nil },
	})
	if err != nil {
		t.Fatalf("PlanLeaseForTask: %v", err)
	}
	reg := NewAttemptRegistry()
	if err := reg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	backend := NewFakeACLBackend()
	svc := NewLeaseApplyService(mgr, backend)
	svc.Attempts = reg
	if _, err := svc.MaterializePlanWithSecrets(plan, nil); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	principal := AttemptPrincipal(task.ID, 1)
	if !fakeHasPathEntry(backend, principal, private, ACLAccessRead) {
		t.Fatalf("materialize missing read ACE on private root: entries=%+v", backend.Entries())
	}
	if fakeHasPathEntry(backend, principal, private, ACLAccessWrite) {
		t.Fatalf("private root must not get write ACE: entries=%+v", backend.Entries())
	}

	// 模拟 doctor cleanupGrant：holder 级 revoke 清空全部 session read（保留 persistent write）。
	backend.RevokeHolderSessionReads()
	if fakeHasPathEntry(backend, principal, private, ACLAccessRead) {
		t.Fatal("test precondition: holder revoke did not clear read ACE")
	}
	if !fakeHasPathEntry(backend, principal, work, ACLAccessWrite) {
		t.Fatal("test precondition: holder revoke must not remove persistent write ACE")
	}
	if err := svc.RestampReadGrants(); err != nil {
		t.Fatalf("RestampReadGrants: %v", err)
	}
	if !fakeHasPathEntry(backend, principal, private, ACLAccessRead) {
		t.Fatalf("RestampReadGrants did not restore read ACE: entries=%+v", backend.Entries())
	}
	if !fakeHasPathEntry(backend, principal, work, ACLAccessWrite) {
		t.Fatalf("RestampReadGrants disturbed write ACE: entries=%+v", backend.Entries())
	}
	if fakeHasPathEntry(backend, principal, private, ACLAccessWrite) {
		t.Fatalf("private root became writable after restamp: entries=%+v", backend.Entries())
	}
	// 幂等：再次调用不产生错误、状态保持。
	if err := svc.RestampReadGrants(); err != nil {
		t.Fatalf("RestampReadGrants idempotent: %v", err)
	}
	if !fakeHasPathEntry(backend, principal, private, ACLAccessRead) {
		t.Fatal("read ACE missing after second restamp")
	}
}

// handoffBlockingBackend 模拟一个 srt-win acl 子进程卡死的后端：只有 ctx 到期才返回。
// 嵌入 FakeACLBackend 复用全部 ACLBackend 方法，额外实现 ContextACLBackend 的可限时版本。
type handoffBlockingBackend struct {
	*FakeACLBackend
	reached chan struct{}
}

func (b *handoffBlockingBackend) RevokeReadContext(ctx context.Context, principal, path string) error {
	return b.wait(ctx)
}
func (b *handoffBlockingBackend) RevokeWriteContext(ctx context.Context, principal, path string) error {
	return b.wait(ctx)
}
func (b *handoffBlockingBackend) RevokePrincipalContext(ctx context.Context, principal string) error {
	return nil
}
func (b *handoffBlockingBackend) wait(ctx context.Context) error {
	select {
	case <-b.reached:
	default:
		close(b.reached)
	}
	<-ctx.Done()
	return ctx.Err()
}

// P0-3 交接超时隔离：apply.RevokeTask 的每条 ACL 撤销必须绑到调用方 ctx，
// 不能让一个卡住的 srt-win 子进程在 s.mu 上无限期钉死整条重启交接链。
func TestLeaseApplyService_RevokeTaskWithContextBoundsSlowBackend(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	backend := &handoffBlockingBackend{FakeACLBackend: NewFakeACLBackend(), reached: make(chan struct{})}
	svc := NewLeaseApplyService(m, backend)
	grant := m24Grant("l1", "t1", 1, "C:/repo/a.go", OperationWrite)
	if _, err := svc.Grant(grant); err != nil {
		t.Fatalf("grant: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := svc.RevokeTaskWithContext(ctx, "t1", 1)
	if err == nil {
		t.Fatal("卡住的后端应让撤销超时失败（fail-closed），不能静默成功")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("RevokeTaskWithContext 未被 ctx 限时: elapsed=%v", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want context.DeadlineExceeded（明确退路）", err)
	}
	select {
	case <-backend.reached:
	default:
		t.Fatal("ctx 未传到 ACL 后端的撤销调用")
	}
	// 超时后服务按 apply 失败语义 fail-closed，而不是假装撤销成功。
	if err := svc.ValidateApplied(m.CurrentRevision()); err == nil {
		t.Fatal("撤销超时后仍 ValidateApplied 成功，会把半撤销状态当成可用")
	}
}
