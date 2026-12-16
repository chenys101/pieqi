//go:build windows

package controlpipe

import (
	"testing"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func TestWindowsLeasePlanRevisionHandshakeAndValidateWrite(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	c := dialTest(t, srv.PipeName())
	if resp := c.hello("h-lease"); !resp.OK {
		t.Fatalf("hello failed: %+v", resp)
	}
	plan1 := testPlan(1)
	c.sendMsg(contract.KindLeasePlanApply, "p1", contract.ApplyLeasePlanRequest{RequestID: "p1", Plan: plan1})
	msg := c.readMessage()
	if msg.Kind != contract.KindLeasePlanApplyRes || msg.Error != nil {
		t.Fatalf("apply rev1 envelope kind=%q err=%v", msg.Kind, msg.Error)
	}
	resp1 := decodePayload[contract.ApplyLeasePlanResponse](t, msg)
	digest1, err := contract.PlanDigest(plan1)
	if err != nil {
		t.Fatalf("PlanDigest: %v", err)
	}
	if !resp1.OK || resp1.AppliedRevision != 1 || resp1.PlanDigest != digest1 {
		t.Fatalf("apply rev1 resp = %+v want digest %s", resp1, digest1)
	}
	if srv.AppliedRevision() != 1 {
		t.Fatalf("server AppliedRevision = %d", srv.AppliedRevision())
	}

	// Idempotent same revision + digest.
	c.sendMsg(contract.KindLeasePlanApply, "p1-retry", contract.ApplyLeasePlanRequest{
		RequestID: "p1-retry", Plan: plan1, ExpectedAppliedRevision: 1,
	})
	respRetry := decodePayload[contract.ApplyLeasePlanResponse](t, c.readMessage())
	if !respRetry.OK || respRetry.AppliedRevision != 1 || respRetry.PlanDigest != digest1 {
		t.Fatalf("idempotent apply = %+v", respRetry)
	}

	// Same revision with different content must be rejected (no silent overwrite).
	conflict := testPlan(1)
	conflict.Grants[0].TTLSeconds = 61
	c.sendMsg(contract.KindLeasePlanApply, "p1-conflict", contract.ApplyLeasePlanRequest{
		RequestID: "p1-conflict", Plan: conflict, ExpectedAppliedRevision: 1,
	})
	respConflict := decodePayload[contract.ApplyLeasePlanResponse](t, c.readMessage())
	if respConflict.OK || respConflict.Error == nil || respConflict.Error.Code != contract.CodeStaleRevision {
		t.Fatalf("same-rev conflict = %+v", respConflict)
	}
	if srv.AppliedRevision() != 1 {
		t.Fatalf("conflict changed revision: %d", srv.AppliedRevision())
	}

	// Expected revision mismatch -> stale_revision.
	c.sendMsg(contract.KindLeasePlanApply, "p2-exp-wrong", contract.ApplyLeasePlanRequest{
		RequestID: "p2-exp-wrong", Plan: testPlan(2), ExpectedAppliedRevision: 9,
	})
	respWrong := decodePayload[contract.ApplyLeasePlanResponse](t, c.readMessage())
	if respWrong.OK || respWrong.Error == nil || respWrong.Error.Code != contract.CodeStaleRevision {
		t.Fatalf("wrong expected revision = %+v", respWrong)
	}

	// Revision 2 succeeds with expected revision 1.
	plan2 := testPlan(2)
	c.sendMsg(contract.KindLeasePlanApply, "p2", contract.ApplyLeasePlanRequest{
		RequestID: "p2", Plan: plan2, ExpectedAppliedRevision: 1,
	})
	resp2 := decodePayload[contract.ApplyLeasePlanResponse](t, c.readMessage())
	if !resp2.OK || resp2.AppliedRevision != 2 || srv.AppliedRevision() != 2 {
		t.Fatalf("apply rev2 = %+v server=%d", resp2, srv.AppliedRevision())
	}

	// Lower revision must be stale.
	c.sendMsg(contract.KindLeasePlanApply, "p-old", contract.ApplyLeasePlanRequest{
		RequestID: "p-old", Plan: testPlan(1),
	})
	respOld := decodePayload[contract.ApplyLeasePlanResponse](t, c.readMessage())
	if respOld.OK || respOld.Error == nil || respOld.Error.Code != contract.CodeStaleRevision {
		t.Fatalf("lower revision = %+v", respOld)
	}

	// ValidateWrite (read-only decision; no actual file I/O).
	vw := contract.ValidateWriteRequest{
		RequestID: "vw-1", Plan: plan2, LeaseID: "lease-1", Operation: contract.OperationWrite,
		RequestedPath: "D:/work/out/a.txt", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
	}
	c.sendMsg(contract.KindValidateWrite, "vw-1", vw)
	vwMsg := c.readMessage()
	if vwMsg.Kind != contract.KindValidateWriteRes {
		t.Fatalf("validate_write result kind = %q", vwMsg.Kind)
	}
	vwRes := decodePayload[contract.ValidateWriteResult](t, vwMsg)
	if !vwRes.OK || vwRes.CanonicalPath != "D:/work/out/a.txt" || vwRes.AppliedRevision != 2 {
		t.Fatalf("validate_write in-lease = %+v", vwRes)
	}

	// Outside lease -> out_of_lease.
	vw.RequestID = "vw-out"
	vw.RequestedPath = "D:/work2/x.txt"
	c.sendMsg(contract.KindValidateWrite, "vw-out", vw)
	vwOut := decodePayload[contract.ValidateWriteResult](t, c.readMessage())
	if vwOut.OK || vwOut.Rejection == nil || vwOut.Rejection.Code != contract.CodeOutOfLease {
		t.Fatalf("validate_write out-of-lease = %+v", vwOut)
	}

	// .git pointer metadata is always forbidden.
	vw.RequestID = "vw-git"
	vw.RequestedPath = "D:/work/.git/config"
	c.sendMsg(contract.KindValidateWrite, "vw-git", vw)
	vwGit := decodePayload[contract.ValidateWriteResult](t, c.readMessage())
	if vwGit.OK || vwGit.Rejection == nil || vwGit.Rejection.Code != contract.CodeForbiddenGitPointer {
		t.Fatalf("validate_write .git = %+v", vwGit)
	}

	// Stale plan revision in request -> stale_revision.
	vw.RequestID = "vw-stale"
	vw.Plan = plan1
	vw.RequestedPath = "D:/work/out/a.txt"
	c.sendMsg(contract.KindValidateWrite, "vw-stale", vw)
	vwStale := decodePayload[contract.ValidateWriteResult](t, c.readMessage())
	if vwStale.OK || vwStale.Rejection == nil || vwStale.Rejection.Code != contract.CodeStaleRevision {
		t.Fatalf("validate_write stale plan = %+v", vwStale)
	}

	// Server-held ForbiddenPaths constraint applies (not from wire).
	plan3 := contract.LeasePlan{
		Revision: 3,
		Grants: []contract.LeaseGrant{{
			LeaseID: "lease-root", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
			Resource:  contract.Resource{Kind: "path", Value: "D:/"},
			Operation: contract.OperationWrite, TTLSeconds: 60, MaxUses: 10, PolicyVersion: "v5",
		}},
	}
	c.sendMsg(contract.KindLeasePlanApply, "p3", contract.ApplyLeasePlanRequest{
		RequestID: "p3", Plan: plan3, ExpectedAppliedRevision: 2,
	})
	if r := decodePayload[contract.ApplyLeasePlanResponse](t, c.readMessage()); !r.OK || r.AppliedRevision != 3 {
		t.Fatalf("apply rev3 = %+v", r)
	}
	vw = contract.ValidateWriteRequest{
		RequestID: "vw-forbid", Plan: plan3, LeaseID: "lease-root", Operation: contract.OperationWrite,
		RequestedPath: "D:/forbidden/secret.txt", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
	}
	c.sendMsg(contract.KindValidateWrite, "vw-forbid", vw)
	vwForbid := decodePayload[contract.ValidateWriteResult](t, c.readMessage())
	if vwForbid.OK || vwForbid.Rejection == nil || vwForbid.Rejection.Code != contract.CodeForbiddenPath {
		t.Fatalf("validate_write forbidden path = %+v", vwForbid)
	}
}
