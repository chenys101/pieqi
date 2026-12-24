package sandbox

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func baseGrant(id string) LeaseGrant {
	return LeaseGrant{
		LeaseID: id, TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource:  Resource{Kind: "path", Value: "D:/repo/a.go"},
		Operation: OperationWrite, TTL: time.Minute, MaxUses: 0, PolicyVersion: "v5",
	}
}

func TestLease_RevisionIncrementsAndStaleAppliedRejected(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	if m.CurrentRevision() != 0 {
		t.Fatalf("initial revision=%d, want 0", m.CurrentRevision())
	}
	r1, err := m.Grant(baseGrant("l1"))
	if err != nil {
		t.Fatalf("grant l1: %v", err)
	}
	if r1 != 1 {
		t.Fatalf("r1=%d, want 1", r1)
	}
	if err := m.ValidateApplied(r1); err != nil {
		t.Fatalf("applied=current should pass: %v", err)
	}
	g2 := baseGrant("l2")
	g2.Resource.Value = "D:/repo/b.go"
	r2, err := m.Grant(g2)
	if err != nil {
		t.Fatalf("grant l2: %v", err)
	}
	if r2 != 2 {
		t.Fatalf("r2=%d, want 2", r2)
	}
	// stale applied 拒绝（fail-closed）。
	if err := m.ValidateApplied(r1); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale applied err=%v, want ErrStaleRevision", err)
	}
	if err := m.ValidateApplied(r2); err != nil {
		t.Fatalf("current applied should pass: %v", err)
	}
	r3, err := m.Revoke("l1")
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if r3 != 3 {
		t.Fatalf("revoke revision=%d, want 3", r3)
	}
	if err := m.ValidateApplied(r2); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("after revoke r2 stale err=%v, want ErrStaleRevision", err)
	}
	if got := m.Plan(); got.Revision != 3 || len(got.Grants) != 1 || got.Grants[0].LeaseID != "l2" {
		t.Fatalf("plan=%+v, want rev3 only l2", got)
	}
}

func TestLease_GrantRevokeIdempotent(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	r1, err := m.Grant(baseGrant("l1"))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := m.Grant(baseGrant("l1"))
	if err != nil {
		t.Fatalf("duplicate grant err=%v", err)
	}
	if r2 != r1 {
		t.Fatalf("duplicate grant revision=%d, want %d (idempotent)", r2, r1)
	}
	// 冲突绑定必须 fail-closed。
	bad := baseGrant("l1")
	bad.Resource.Value = "D:/repo/other.go"
	if _, err := m.Grant(bad); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("conflicting grant err=%v, want ErrLeaseConflict", err)
	}
	rv1, err := m.Revoke("l1")
	if err != nil {
		t.Fatal(err)
	}
	rv2, err := m.Revoke("l1")
	if err != nil {
		t.Fatalf("duplicate revoke err=%v", err)
	}
	if rv2 != rv1 {
		t.Fatalf("duplicate revoke revision=%d, want %d", rv2, rv1)
	}
	// 撤销不存在租约幂等返回当前 revision。
	rv3, err := m.Revoke("missing")
	if err != nil || rv3 != rv1 {
		t.Fatalf("revoke missing = %d/%v, want %d/nil", rv3, err, rv1)
	}
	// 已撤销租约不会被重复 Grant 复活。
	r4, err := m.Grant(baseGrant("l1"))
	if err != nil || r4 != rv1 {
		t.Fatalf("re-grant revoked = %d/%v, want %d/nil", r4, err, rv1)
	}
	if st, ok := m.LeaseStatusOf("l1"); !ok || st.State != LeaseRevoked {
		t.Fatalf("revoked lease resurrected: %+v ok=%v", st, ok)
	}
}

func TestLease_ApplyFailureFailClosed(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	bad := baseGrant("")
	bad.TaskID = ""
	rev, err := m.Grant(bad)
	if !errors.Is(err, ErrLeaseInvalid) {
		t.Fatalf("err=%v, want ErrLeaseInvalid", err)
	}
	if rev != 0 || m.CurrentRevision() != 0 {
		t.Fatalf("failed apply changed revision: rev=%d current=%d", rev, m.CurrentRevision())
	}
	res := m.CheckLease(LeaseCheckRequest{
		TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: bad.Resource, Operation: OperationWrite,
	})
	if res.Allowed || res.Verdict != OutOfLease {
		t.Fatalf("result=%+v, want denied fail-closed", res)
	}
}

func TestLease_TTLExpiryRejects(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	m := NewMemoryLeaseManager(func() time.Time { return now })
	g := baseGrant("l-ttl")
	g.TTL = 10 * time.Second
	if _, err := m.Grant(g); err != nil {
		t.Fatal(err)
	}
	q := LeaseCheckRequest{
		TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: g.Resource, Operation: g.Operation,
	}
	if res := m.CheckLease(q); !res.Allowed {
		t.Fatalf("before expiry denied: %+v", res)
	}
	now = now.Add(11 * time.Second)
	res := m.CheckLease(q)
	if res.Allowed || res.Verdict != OutOfLease || res.Reason != "lease_expired" {
		t.Fatalf("after expiry res=%+v, want denied lease_expired", res)
	}
}

func TestLease_MaxUsesExhaustedRejects(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	g := baseGrant("l-uses")
	g.MaxUses = 2
	if _, err := m.Grant(g); err != nil {
		t.Fatal(err)
	}
	q := LeaseCheckRequest{
		TaskID: "t1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: g.Resource, Operation: g.Operation, Consume: true,
	}
	for i := 0; i < 2; i++ {
		if res := m.CheckLease(q); !res.Allowed {
			t.Fatalf("use %d denied: %+v", i+1, res)
		}
	}
	res := m.CheckLease(q)
	if res.Allowed || res.Verdict != OutOfLease || res.Reason != "max_uses_exhausted" {
		t.Fatalf("third use res=%+v, want denied max_uses_exhausted", res)
	}
}

func TestLease_NoSandboxAlwaysInLease(t *testing.T) {
	task := &model.Task{ID: "t1", Attempt: 1}
	req := agent.PermissionRequest{
		ToolTitle: "Edit", ToolKind: "edit",
		RawInput: json.RawMessage(`{"file_path":"D:/repo/a.go"}`),
	}
	var noSandbox NoSandbox
	if got := noSandbox.Check(task, req); got != InLease {
		t.Fatalf("NoSandbox.Check=%v, want InLease", got)
	}
	if got := LeaseCheck(nil, task, req); got != InLease {
		t.Fatalf("LeaseCheck(nil)=%v, want InLease", got)
	}
	disabled := &LeaseSandbox{Manager: NewMemoryLeaseManager(nil), Enabled: false}
	if got := disabled.Check(task, req); got != InLease {
		t.Fatalf("disabled LeaseSandbox=%v, want InLease", got)
	}
	noMgr := &LeaseSandbox{Enabled: true}
	if got := noMgr.Check(task, req); got != InLease {
		t.Fatalf("nil manager LeaseSandbox=%v, want InLease", got)
	}
}

func TestLeaseSandbox_ChecksRevisionAndResource(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	task := &model.Task{ID: "t1", LogicalTaskID: "lt1", Attempt: 1, SandboxMode: model.SandboxModeSandbox}
	req := agent.PermissionRequest{
		ToolTitle: "Edit", ToolKind: "edit",
		CanonicalOp: OpFSWrite,
		Resources:   []string{"D:/repo/a.go"},
	}
	// 无租约 → OutOfLease。
	if got := sb.Check(task, req); got != OutOfLease {
		t.Fatalf("without lease=%v, want OutOfLease", got)
	}
	// 给匹配租约 → InLease。
	if _, err := m.Grant(LeaseGrant{
		LeaseID: "l-match", TaskID: "t1", LogicalTaskID: "lt1", Attempt: 1,
		Principal: "attempt:t1:1",
		Resource:  Resource{Kind: "path", Value: "D:/repo/a.go"},
		Operation: OperationWrite, TTL: time.Minute, PolicyVersion: "v5",
	}); err != nil {
		t.Fatal(err)
	}
	if got := sb.Check(task, req); got != InLease {
		t.Fatalf("with matching lease=%v, want InLease", got)
	}
	// 不同资源 → OutOfLease。
	other := req
	other.Resources = []string{"D:/repo/other.go"}
	if got := sb.Check(task, other); got != OutOfLease {
		t.Fatalf("other resource=%v, want OutOfLease", got)
	}
	// 不同 Attempt → OutOfLease（租约绑定 Attempt，不跨 Attempt 继承）。
	task2 := *task
	task2.Attempt = 2
	if got := sb.Check(&task2, req); got != OutOfLease {
		t.Fatalf("other attempt=%v, want OutOfLease", got)
	}
	// 撤销后 → OutOfLease。
	if _, err := m.Revoke("l-match"); err != nil {
		t.Fatal(err)
	}
	if got := sb.Check(task, req); got != OutOfLease {
		t.Fatalf("after revoke=%v, want OutOfLease", got)
	}
}
