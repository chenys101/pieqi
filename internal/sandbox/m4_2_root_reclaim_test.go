package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FIX-E：已退休 Attempt 的根归属只有在清理确认后才可被「不同 LogicalTaskID」的新任务接管。
// Attempt+1 继任（同 LogicalTaskID）与未回收/仍活跃 Attempt 仍必须 cross_attempt_root。

func TestM42_RootsReclaimedAllowNewLogicalTaskSameRepo(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "repo")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	a := NewAttemptIdentity("lt-A", "task-A", 1)
	if err := reg.Activate(a); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(a, work, ResolveOptions{}); err != nil {
		t.Fatalf("claim A root: %v", err)
	}
	// 未标记回收：仍拒绝。
	reg.Retire(a)
	cEarly := NewAttemptIdentity("lt-C-early", "task-C-early", 1)
	if err := reg.Activate(cEarly); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(cEarly, work, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("before reclaim must reject: err=%v code=%q", err, ReasonCode(err))
	}
	// 清理确认后标记回收：新 LogicalTaskID 可接管同一 repo 根。
	if !reg.MarkRootsReclaimed(a) {
		t.Fatal("MarkRootsReclaimed did not claim A roots")
	}
	c := NewAttemptIdentity("lt-C", "task-C", 1)
	if err := reg.Activate(c); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(c, work, ResolveOptions{}); err != nil {
		t.Fatalf("new logical task must claim reclaimed root: %v", err)
	}
	if err := reg.CheckRoot(c, filepath.Join(work, "holdC.txt"), ResolveOptions{}); err != nil {
		t.Fatalf("new logical task write inside reclaimed root: %v", err)
	}
	// 再次标记幂等；但 C 自身的活跃根仍须保护，其他 Attempt 不可接管。
	if !reg.MarkRootsReclaimed(a) {
		t.Fatal("MarkRootsReclaimed must be idempotent")
	}
	d := NewAttemptIdentity("lt-D", "task-D", 1)
	if err := reg.Activate(d); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(d, work, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("active C root must remain rejected for D: err=%v code=%q", err, ReasonCode(err))
	}
}

func TestM42_RootsReclaimFailClosedActiveAndAttemptSuccessor(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "repo")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	a := NewAttemptIdentity("lt-A", "task-A", 1)
	if err := reg.Activate(a); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(a, work, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	// 仍活跃：拒绝标记，根归属保留。
	if reg.MarkRootsReclaimed(a) {
		t.Fatal("active attempt must not be reclaimable")
	}
	other := NewAttemptIdentity("lt-X", "task-X", 1)
	if err := reg.Activate(other); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(other, work, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("active attempt root must remain rejected: err=%v code=%q", err, ReasonCode(err))
	}

	// 退休并确认回收后：Attempt+1 继任（同 LogicalTaskID）仍拒绝。
	reg.Retire(a)
	if !reg.MarkRootsReclaimed(a) {
		t.Fatal("reclaim after retire must succeed")
	}
	successor := NewAttemptIdentity("lt-A", "task-A2", 2)
	if err := reg.Activate(successor); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(successor, work, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("Attempt+1 successor must not take over old root: err=%v code=%q", err, ReasonCode(err))
	}
	if err := reg.CheckRoot(successor, filepath.Join(work, "f.txt"), ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("Attempt+1 successor write inside old root must reject: err=%v code=%q", err, ReasonCode(err))
	}
	if roots := reg.RootsOf(a); len(roots) == 0 {
		t.Fatal("reclaimed roots must still be retained for diagnostics")
	}
}

func TestM42_RootsReclaimedAfterLeaseRevokeAllowsNewLogicalTask(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "repo")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	a := NewAttemptIdentity("lt-A", "task-A", 1)
	if err := reg.Activate(a); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(mgr, fake)
	grant := LeaseGrant{
		LeaseID: "l-A", LogicalTaskID: a.LogicalTaskID, TaskID: a.TaskID, Attempt: 1,
		Principal: a.Principal(), Resource: Resource{Kind: "path", Value: work},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(grant); err != nil {
		t.Fatalf("grant A: %v", err)
	}
	if _, err := svc.RevokeTask(a.TaskID, a.Attempt); err != nil {
		t.Fatalf("revoke A: %v", err)
	}
	// 模拟 CleanupTask 在全部资源确认回收后调用；在此之前仍拒绝。
	c := NewAttemptIdentity("lt-C", "task-C", 1)
	if err := reg.Activate(c); err != nil {
		t.Fatal(err)
	}
	grantC := LeaseGrant{
		LeaseID: "l-C", LogicalTaskID: c.LogicalTaskID, TaskID: c.TaskID, Attempt: 1,
		Principal: c.Principal(), Resource: Resource{Kind: "path", Value: work},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(grantC); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("before reclaim grant must reject: err=%v code=%q", err, ReasonCode(err))
	}
	if !reg.MarkRootsReclaimed(a) {
		t.Fatal("reclaim after revoke must succeed")
	}
	if _, err := svc.GrantWithSecrets(grantC); err != nil {
		t.Fatalf("new logical task grant on reclaimed root: %v", err)
	}
	if !fake.HasEntry(c.Principal(), work, ACLAccessWrite) {
		t.Fatal("reclaimed root ACL not materialized for new logical task")
	}
	if res := mgr.CheckLease(LeaseCheckRequest{
		TaskID: c.TaskID, LogicalTaskID: c.LogicalTaskID, Attempt: c.Attempt,
		Principal: c.Principal(), Resource: grantC.Resource, Operation: OperationWrite,
	}); !res.Allowed || res.Verdict != InLease {
		t.Fatalf("new logical task lease check=%+v want InLease", res)
	}
}

func TestM42_RootsReclaimedFailClosedOnRevokeError(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "repo")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	a := NewAttemptIdentity("lt-A", "task-A", 1)
	if err := reg.Activate(a); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(mgr, fake)
	grant := LeaseGrant{
		LeaseID: "l-A", LogicalTaskID: a.LogicalTaskID, TaskID: a.TaskID, Attempt: 1,
		Principal: a.Principal(), Resource: Resource{Kind: "path", Value: work},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(grant); err != nil {
		t.Fatal(err)
	}
	// revoke 失败 ⇒ 不标记回收，根归属保留。
	fake.SetFailure(func(op, principal, path string) error {
		if op == ACLOpRevokeAll {
			return errors.New("revoke failed")
		}
		return nil
	})
	if _, err := svc.RevokeTask(a.TaskID, a.Attempt); err == nil {
		t.Fatal("revoke must fail")
	}
	c := NewAttemptIdentity("lt-C", "task-C", 1)
	if err := reg.Activate(c); err != nil {
		t.Fatal(err)
	}
	grantC := LeaseGrant{
		LeaseID: "l-C", LogicalTaskID: c.LogicalTaskID, TaskID: c.TaskID, Attempt: 1,
		Principal: c.Principal(), Resource: Resource{Kind: "path", Value: work},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(grantC); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("failed revoke must keep root rejected: err=%v code=%q", err, ReasonCode(err))
	}
}
