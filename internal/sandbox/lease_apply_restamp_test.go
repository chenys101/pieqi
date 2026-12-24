package sandbox

import (
	"os"
	"path/filepath"
	"testing"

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
