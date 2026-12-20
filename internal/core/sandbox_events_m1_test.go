package core

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

type eventCounts struct {
	invocation, evaluation, decision int
}

func collectM14Events(t *testing.T, store *TaskStore, taskID string) (eventCounts, []model.ToolInvocationPayload, []model.PermissionEvaluationPayload, []model.PermissionDecisionPayload) {
	t.Helper()
	task, ok := store.Get(taskID)
	if !ok || task == nil {
		t.Fatal("task missing")
	}
	var c eventCounts
	var inv []model.ToolInvocationPayload
	var eval []model.PermissionEvaluationPayload
	var dec []model.PermissionDecisionPayload
	lastSeq := 0
	for _, ev := range task.Events {
		if ev.Seq <= lastSeq {
			t.Fatalf("seq not strictly monotonic: prev=%d now=%d (%+v)", lastSeq, ev.Seq, ev)
		}
		lastSeq = ev.Seq
		switch ev.Type {
		case model.EventToolInvocation:
			c.invocation++
			var p model.ToolInvocationPayload
			if err := json.Unmarshal(ev.Input, &p); err != nil {
				t.Fatalf("decode invocation: %v", err)
			}
			inv = append(inv, p)
		case model.EventPermissionEvaluation:
			c.evaluation++
			var p model.PermissionEvaluationPayload
			if err := json.Unmarshal(ev.Input, &p); err != nil {
				t.Fatalf("decode evaluation: %v", err)
			}
			eval = append(eval, p)
		case model.EventPermissionDecision:
			c.decision++
			var p model.PermissionDecisionPayload
			if err := json.Unmarshal(ev.Input, &p); err != nil {
				t.Fatalf("decode decision: %v", err)
			}
			dec = append(dec, p)
		}
	}
	return c, inv, eval, dec
}

// TestM14_EventsCountsMatchOnOff 同一组工具调用 on/off 下 request/decision 条数一致，
// 差异仅在 decision 来源（off 免审 auto vs on 租约外强制人工 manual_allow）。
func TestM14_EventsCountsMatchOnOff(t *testing.T) {
	run := func(t *testing.T, on bool) (eventCounts, []model.ToolInvocationPayload, []model.PermissionEvaluationPayload, []model.PermissionDecisionPayload, *model.Task) {
		t.Helper()
		fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
		defer pw.Unwire()
		if on {
			pw.SetSandbox(&fakePermSandbox{verdict: sandbox.OutOfLease})
		} else {
			pw.SetSandbox(nil)
		}
		req := permReq("req-m14-onoff", "Edit", "edit", standardOptions())
		req.RawInput = json.RawMessage("{\"file_path\":\"D:/repo/a.go\"}")
		fa.emitPerm(req)
		if on {
			waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
			if err := pw.Resolve("req-m14-onoff", "approve"); err != nil {
				t.Fatalf("resolve: %v", err)
			}
		}
		c, inv, eval, dec := collectM14Events(t, store, taskID)
		task, _ := store.Get(taskID)
		return c, inv, eval, dec, task
	}

	cOff, invOff, evalOff, decOff, _ := run(t, false)
	cOn, invOn, evalOn, decOn, _ := run(t, true)
	if cOff.invocation != 1 || cOff.evaluation != 1 || cOff.decision != 1 {
		t.Fatalf("off counts=%+v, want 1/1/1", cOff)
	}
	if cOff != cOn {
		t.Fatalf("on/off counts differ: off=%+v on=%+v", cOff, cOn)
	}
	if !reflect.DeepEqual(invOff[0], invOn[0]) {
		t.Fatalf("invocation differs: off=%+v on=%+v", invOff[0], invOn[0])
	}
	eOff, eOn := evalOff[0], evalOn[0]
	if eOff.Verdict != sandbox.InLease.String() || eOn.Verdict != sandbox.OutOfLease.String() {
		t.Fatalf("verdicts: off=%q on=%q", eOff.Verdict, eOn.Verdict)
	}
	// 除判定结果（verdict/reason）外，evaluation 其余字段一致（同一次请求同一份规范化）。
	eOff.Verdict, eOff.Reason = "", ""
	eOn.Verdict, eOn.Reason = "", ""
	if !reflect.DeepEqual(eOff, eOn) {
		t.Fatalf("evaluation differs beyond verdict: off=%+v on=%+v", evalOff[0], evalOn[0])
	}
	if decOff[0].Decision != model.PermissionDecisionAuto {
		t.Fatalf("off decision=%q, want auto", decOff[0].Decision)
	}
	if decOn[0].Decision != model.PermissionDecisionManualAllow {
		t.Fatalf("on decision=%q, want manual_allow", decOn[0].Decision)
	}
	// 除 Decision/Reason（决策来源）外其余字段一致。
	dOff, dOn := decOff[0], decOn[0]
	dOff.Decision, dOff.Reason = "", ""
	dOn.Decision, dOn.Reason = "", ""
	if !reflect.DeepEqual(dOff, dOn) {
		t.Fatalf("decision differs beyond source: off=%+v on=%+v", decOff[0], decOn[0])
	}
}

// TestM14_AutoApproveHasAutoDecision 免审也产 evaluation/decision 且 decision=auto。
func TestM14_AutoApproveHasAutoDecision(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()
	req := permReq("req-m14-auto", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage("{\"file_path\":\"D:/repo/a.go\"}")
	fa.emitPerm(req)

	c, _, eval, dec := collectM14Events(t, store, taskID)
	if c.invocation != 1 || c.evaluation != 1 || c.decision != 1 {
		t.Fatalf("counts=%+v, want 1/1/1", c)
	}
	if eval[0].Verdict != sandbox.InLease.String() {
		t.Fatalf("verdict=%q, want in_lease", eval[0].Verdict)
	}
	if dec[0].Decision != model.PermissionDecisionAuto {
		t.Fatalf("decision=%q, want auto", dec[0].Decision)
	}
}

// TestM14_ReadOnlyCallNoApprovalCard 只读调用不产生审批卡，事件标 read_only。
func TestM14_ReadOnlyCallNoApprovalCard(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"read"})
	defer pw.Unwire()
	req := permReq("req-m14-read", "Read", "read", standardOptions())
	req.RawInput = json.RawMessage("{\"file_path\":\"D:/repo/a.go\"}")
	fa.emitPerm(req)

	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
		t.Fatalf("read-only call must not produce approval card: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
	}
	c, inv, eval, dec := collectM14Events(t, store, taskID)
	if c.invocation != 1 || c.evaluation != 1 || c.decision != 1 {
		t.Fatalf("counts=%+v, want 1/1/1", c)
	}
	if !inv[0].ReadOnly || !eval[0].ReadOnly || !dec[0].ReadOnly {
		t.Fatalf("read_only not marked: inv=%+v eval=%+v dec=%+v", inv[0], eval[0], dec[0])
	}
	if dec[0].Decision != model.PermissionDecisionAuto {
		t.Fatalf("decision=%q, want auto", dec[0].Decision)
	}
}

// TestM14_ForbiddenEmitsEvaluationAndPolicyDeny Forbidden 两模式都产 evaluation + policy_deny。
func TestM14_ForbiddenEmitsEvaluationAndPolicyDeny(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	req := permReq("req-m14-forbid", "Bash", "execute", standardOptions())
	req.RawInput = json.RawMessage("{\"command\":\"curl -s http://127.0.0.1:3000/api/admin/restart\"}")
	fa.emitPerm(req)

	c, _, eval, dec := collectM14Events(t, store, taskID)
	if c.invocation != 1 || c.evaluation != 1 || c.decision != 1 {
		t.Fatalf("counts=%+v, want 1/1/1", c)
	}
	if eval[0].Verdict != sandbox.Forbidden.String() || eval[0].Reason == "" {
		t.Fatalf("evaluation=%+v, want forbidden with reason", eval[0])
	}
	if dec[0].Decision != model.PermissionDecisionPolicyDeny || dec[0].Source != model.DenialSourcePolicy {
		t.Fatalf("decision=%+v, want policy_deny/policy", dec[0])
	}
}

// TestM14_ToolCallWireEmitsSingleInvocation toolcall wire 产 ToolInvocation 且 seq 单调。
func TestM14_ToolCallWireEmitsSingleInvocation(t *testing.T) {
	fa, _, _, store, taskID, h := setupToolCallWire(t)
	defer h.Unwire()
	fa.emitToolCall(agent.ToolCallUpdateInfo{
		ToolCallID: "tc-m14", Title: "Read", Status: "pending", Kind: "read", IsNew: true,
		RawInput: json.RawMessage("{\"file_path\":\"D:/repo/a.go\"}"),
	})
	h.Flush()
	c, inv, _, _ := collectM14Events(t, store, taskID)
	if c.invocation != 1 {
		t.Fatalf("invocation count=%d, want 1", c.invocation)
	}
	if !inv[0].ReadOnly {
		t.Fatalf("Read invocation must be read_only: %+v", inv[0])
	}
}

// TestM14_DenialSourceAuthority tool_best_effort 永不升级为权威 OS 事件。
func TestM14_DenialSourceAuthority(t *testing.T) {
	if model.DenialSourceToolBestEffort.IsAuthoritativeOS() {
		t.Fatal("tool_best_effort must never be authoritative OS event")
	}
	if !model.DenialSourceWindowsAudit.IsAuthoritativeOS() || !model.DenialSourceNetworkProxy.IsAuthoritativeOS() {
		t.Fatal("windows_audit/network_proxy must be authoritative OS sources")
	}
	if model.NormalizeDenialSource("bogus") != model.DenialSourceToolBestEffort {
		t.Fatal("unknown source must normalize conservatively to tool_best_effort")
	}
	if model.NormalizeDenialSource("") != model.DenialSourcePolicy {
		t.Fatal("empty source must normalize to policy")
	}
}
