package sandbox

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLease_LogicalTaskIDBindingAndDefault(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	g := baseGrant("l-logical")
	g.LogicalTaskID = "lt-1"
	if _, err := m.Grant(g); err != nil {
		t.Fatal(err)
	}
	q := LeaseCheckRequest{
		TaskID: "t1", LogicalTaskID: "lt-1", Attempt: 1, Principal: "attempt:t1:1",
		Resource: g.Resource, Operation: g.Operation,
	}
	if res := m.CheckLease(q); !res.Allowed {
		t.Fatalf("matching logical task denied: %+v", res)
	}
	q.LogicalTaskID = "lt-other"
	if res := m.CheckLease(q); res.Allowed || res.Verdict != OutOfLease {
		t.Fatalf("mismatched LogicalTaskID must be denied: %+v", res)
	}
	// 缺省 LogicalTaskID 回退 TaskID（旧数据兼容）。
	g2 := baseGrant("l-default")
	g2.LogicalTaskID = ""
	if _, err := m.Grant(g2); err != nil {
		t.Fatal(err)
	}
	plan := m.Plan()
	found := false
	for _, pg := range plan.Grants {
		if pg.LeaseID == "l-default" {
			found = true
			if pg.LogicalTaskID != "t1" {
				t.Fatalf("default LogicalTaskID=%q want task id t1", pg.LogicalTaskID)
			}
		}
	}
	if !found {
		t.Fatal("l-default not in plan")
	}
	// TTL 用短值确保使用 time 包（避免未使用导入）。
	if _, err := m.Grant(LeaseGrant{
		LeaseID: "l-ttl2", LogicalTaskID: "lt-1", TaskID: "t1", Attempt: 1,
		Principal: "attempt:t1:1", Resource: Resource{Kind: "path", Value: filepath.Join(t.TempDir(), "x")},
		Operation: OperationWrite, TTL: time.Minute, PolicyVersion: "v5",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestValidateWriteLease_RejectsLogicalTaskMismatch(t *testing.T) {
	work := t.TempDir()
	plan := LeasePlan{Revision: 1, Grants: []LeaseGrant{{
		LeaseID: "w", LogicalTaskID: "lt-a", TaskID: "t1", Attempt: 2,
		Principal: AttemptPrincipal("t1", 2),
		Resource:  Resource{Kind: "path", Value: work}, Operation: OperationWrite, PolicyVersion: "v5",
	}}}
	base := ValidateWriteRequest{
		Plan: plan, LeaseID: "w", Operation: OperationWrite,
		RequestedPath: filepath.Join(work, "a.txt"),
		LogicalTaskID: "lt-a", TaskID: "t1", Attempt: 2,
		Principal: AttemptPrincipal("t1", 2),
	}
	if _, rej := validateWriteLease(base); rej != nil {
		t.Fatalf("matching identity rejected: %+v", rej)
	}
	base.LogicalTaskID = "lt-b"
	if _, rej := validateWriteLease(base); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("logical mismatch rej=%+v want out_of_lease", rej)
	}
}
