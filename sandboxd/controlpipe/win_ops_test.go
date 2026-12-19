//go:build windows

package controlpipe

import (
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func TestWindowsDuplicateRequestAndStrictPayloadAfterHandshake(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	c := dialTest(t, srv.PipeName())
	if r := c.hello("h-dup"); !r.OK {
		t.Fatalf("hello failed: %+v", r)
	}
	c.sendMsg(contract.KindInfo, "dup-1", InfoRequest{RequestID: "dup-1"})
	first := c.readMessage()
	if first.Error != nil {
		t.Fatalf("first info error=%v", first.Error)
	}
	if info := decodePayload[InfoResult](t, first); !info.OK {
		t.Fatalf("first info = %+v", info)
	}
	c.sendMsg(contract.KindInfo, "dup-1", InfoRequest{RequestID: "dup-1"})
	dupResp := c.readMessage()
	if dupResp.Error == nil || dupResp.Error.Code != CodeDuplicateRequest {
		t.Fatalf("duplicate request error = %v kind=%q", dupResp.Error, dupResp.Kind)
	}
	// Session stays usable after duplicate rejection.
	c.sendMsg(contract.KindInfo, "after-dup", InfoRequest{})
	if after := c.readMessage(); after.Error != nil {
		t.Fatalf("info after duplicate error=%v", after.Error)
	} else if info := decodePayload[InfoResult](t, after); !info.OK {
		t.Fatalf("info after duplicate = %+v", info)
	}

	// Strict payload decoding rejects unknown fields but keeps session alive.
	c.sendMessage(contract.Message{
		ContractVersion: contract.ContractVersion,
		RequestID:       "bad-apply",
		Kind:            contract.KindLeasePlanApply,
		Payload:         []byte(`{"request_id":"bad-apply","plan":{"revision":1,"extra":true}}`),
	})
	badApply := c.readMessage()
	if badApply.Kind != contract.KindLeasePlanApplyRes {
		t.Fatalf("bad apply result kind = %q", badApply.Kind)
	}
	badResp := decodePayload[contract.ApplyLeasePlanResponse](t, badApply)
	if badResp.OK || badResp.Error == nil || badResp.Error.Code != contract.CodeProtocolError {
		t.Fatalf("bad apply response = %+v", badResp)
	}
	c.sendMsg(contract.KindInfo, "after-bad-apply", InfoRequest{})
	if after := c.readMessage(); after.Error != nil {
		t.Fatalf("info after bad apply error=%v", after.Error)
	}
}

func TestWindowsUnsupportedOperationsRejected(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	c := dialTest(t, srv.PipeName())
	if r := c.hello("h-ops"); !r.OK {
		t.Fatalf("hello failed: %+v", r)
	}
	// resolve -> unsupported_operation in ResolveResult payload.
	c.sendMsg(contract.KindResolve, "res-1", contract.ResolveRequest{RequestID: "res-1", RequestedPath: "D:/work/a"})
	resMsg := c.readMessage()
	if resMsg.Kind != contract.KindResolveResult {
		t.Fatalf("resolve result kind = %q", resMsg.Kind)
	}
	if res := decodePayload[contract.ResolveResult](t, resMsg); res.OK || res.Error == nil || res.Error.Code != contract.CodeUnsupportedOperation {
		t.Fatalf("resolve = %+v", res)
	}
	// selftest with no injected provider -> selftest_unavailable (fail-closed).
	c.sendMsg(contract.KindSelfTest, "st-1", contract.SelfTestRequest{RequestID: "st-1"})
	stMsg := c.readMessage()
	if stMsg.Kind != contract.KindSelfTestResult {
		t.Fatalf("selftest result kind = %q", stMsg.Kind)
	}
	if st := decodePayload[contract.SelfTestResponse](t, stMsg); st.OK || st.Error == nil || st.Error.Code != CodeSelfTestUnavailable {
		t.Fatalf("selftest = %+v", st)
	}
	// exec -> exec_not_allowed (no exec execution channel in M5-2b).
	c.sendMsg(contract.KindExec, "ex-1", contract.ExecRequest{
		ContractVersion: contract.ContractVersion, RequestID: "ex-1", PlanRevision: 1,
		TaskID: "task-1", Principal: "p", Command: []string{"cmd"}, TimeoutMS: 1000,
	})
	exMsg := c.readMessage()
	if exMsg.Kind != contract.KindExecFrame || exMsg.Error == nil || exMsg.Error.Code != contract.CodeExecNotAllowed {
		t.Fatalf("exec response kind=%q err=%v", exMsg.Kind, exMsg.Error)
	}
	// kill -> OperationResult unsupported_operation payload.
	c.sendMsg(contract.KindKill, "k-1", nil)
	kMsg := c.readMessage()
	if kMsg.Kind != contract.KindKillResult {
		t.Fatalf("kill result kind = %q", kMsg.Kind)
	}
	if kr := decodePayload[OperationResult](t, kMsg); kr.OK || kr.Error == nil || kr.Error.Code != contract.CodeUnsupportedOperation {
		t.Fatalf("kill = %+v", kr)
	}
	// Session remains usable.
	c.sendMsg(contract.KindInfo, "still-alive", InfoRequest{})
	if after := c.readMessage(); after.Error != nil {
		t.Fatalf("info after unsupported error=%v", after.Error)
	}
}

func TestWindowsSessionStateCleanupAndServerLeaseStatePersists(t *testing.T) {
	srv, _ := newTestServer(t, nil)
	c1 := dialTest(t, srv.PipeName())
	if r := c1.hello("h-1"); !r.OK {
		t.Fatalf("hello c1 failed: %+v", r)
	}
	plan1 := testPlan(1)
	c1.sendMsg(contract.KindLeasePlanApply, "p-1", contract.ApplyLeasePlanRequest{RequestID: "p-1", Plan: plan1})
	if r := decodePayload[contract.ApplyLeasePlanResponse](t, c1.readMessage()); !r.OK || r.AppliedRevision != 1 {
		t.Fatalf("apply c1 = %+v", r)
	}
	if err := c1.st.Close(); err != nil {
		t.Fatalf("close c1: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool { return srv.ActiveConnections() == 0 }, "c1 cleanup")

	// New session must handshake again (per-session state cleaned) but server
	// single-truth applied revision persists across connections.
	c2 := dialTest(t, srv.PipeName())
	if r := c2.hello("h-1"); !r.OK {
		t.Fatalf("hello c2 failed (session state should be fresh): %+v", r)
	}
	vw := contract.ValidateWriteRequest{
		RequestID: "vw-persist", Plan: plan1, LeaseID: "lease-1", Operation: contract.OperationWrite,
		RequestedPath: "D:/work/out.txt", TaskID: "task-1", Attempt: 1, Principal: "attempt:task-1:1",
	}
	c2.sendMsg(contract.KindValidateWrite, "vw-persist", vw)
	vwRes := decodePayload[contract.ValidateWriteResult](t, c2.readMessage())
	if !vwRes.OK || vwRes.AppliedRevision != 1 {
		t.Fatalf("applied lease state did not persist across reconnect: %+v", vwRes)
	}
	// Request IDs are per-session: reuse "p-1" on new session is accepted.
	c2.sendMsg(contract.KindLeasePlanApply, "p-1", contract.ApplyLeasePlanRequest{
		RequestID: "p-1", Plan: plan1, ExpectedAppliedRevision: 1,
	})
	if r := decodePayload[contract.ApplyLeasePlanResponse](t, c2.readMessage()); !r.OK {
		t.Fatalf("reused request id on new session = %+v", r)
	}
}
