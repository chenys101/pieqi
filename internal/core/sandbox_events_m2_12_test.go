package core

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

type switchableAuditSink struct {
	mu      sync.Mutex
	fail    bool
	failErr error
	records []sandbox.AuditRecord
}

func (s *switchableAuditSink) Record(rec sandbox.AuditRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		if s.failErr != nil {
			return s.failErr
		}
		return errors.New("injected audit write failure")
	}
	s.records = append(s.records, rec)
	return nil
}

func (s *switchableAuditSink) setFail(fail bool, err error) {
	s.mu.Lock()
	s.fail = fail
	s.failErr = err
	s.mu.Unlock()
}

func (s *switchableAuditSink) snapshot() []sandbox.AuditRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sandbox.AuditRecord(nil), s.records...)
}

func openCoreTestAuditStore(t *testing.T) *sandbox.AuditStore {
	t.Helper()
	st, err := sandbox.OpenAuditStore(sandbox.AuditStoreOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenAuditStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestM212a_PermissionEventsPersistToIndependentAuditStore(t *testing.T) {
	audit := openCoreTestAuditStore(t)
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()
	pw.SetAuditSink(audit)

	req := permReq("req-m212", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
	fa.emitPerm(req)
	if fa.approveCount() != 1 {
		t.Fatalf("auto approve count=%d, want 1", fa.approveCount())
	}
	task, _ := store.Get(taskID)
	page, err := audit.Query(sandbox.AuditQuery{TaskID: taskID, Attempt: task.EffectiveAttempt()})
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	types := map[string]sandbox.AuditRecord{}
	for _, ev := range page.Events {
		types[ev.EventType] = ev
	}
	for _, want := range []string{sandbox.AuditEventTypeToolInvocation, sandbox.AuditEventTypePermissionEvaluation, sandbox.AuditEventTypePermissionDecision} {
		if _, ok := types[want]; !ok {
			t.Fatalf("missing audit event %q in %+v", want, page.Events)
		}
	}
	eval := types[sandbox.AuditEventTypePermissionEvaluation]
	if eval.Verdict != sandbox.InLease.String() || eval.Source != model.DenialSourcePolicy {
		t.Fatalf("evaluation=%+v", eval)
	}
	dec := types[sandbox.AuditEventTypePermissionDecision]
	if dec.Payload["decision"] != model.PermissionDecisionAuto || dec.Payload["source"] != string(model.DenialSourcePolicy) {
		t.Fatalf("decision payload=%+v", dec.Payload)
	}
	if dec.TaskID != taskID || dec.LogicalTaskID != task.LogicalTaskID || dec.Attempt != task.EffectiveAttempt() {
		t.Fatalf("identity mismatch dec=%+v task logical=%q attempt=%d", dec, task.LogicalTaskID, task.EffectiveAttempt())
	}
	if dec.Principal != sandbox.AttemptPrincipal(taskID, task.EffectiveAttempt()) {
		t.Fatalf("principal=%q", dec.Principal)
	}
}

func TestM212a_ForbiddenPersistsEvaluationAndPolicyDeny(t *testing.T) {
	audit := openCoreTestAuditStore(t)
	fa, _, _, _, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	pw.SetAuditSink(audit)

	req := permReq("req-m212-forbid", "Bash", "execute", standardOptions())
	req.RawInput = json.RawMessage(`{"command":"curl -s http://127.0.0.1:3000/api/admin/restart"}`)
	fa.emitPerm(req)
	if fa.denyCount() != 1 || fa.approveCount() != 0 {
		t.Fatalf("deny=%d approve=%d, want 1/0", fa.denyCount(), fa.approveCount())
	}
	page, err := audit.Query(sandbox.AuditQuery{TaskID: taskID})
	if err != nil {
		t.Fatal(err)
	}
	var eval, dec *sandbox.AuditRecord
	for i := range page.Events {
		switch page.Events[i].EventType {
		case sandbox.AuditEventTypePermissionEvaluation:
			eval = &page.Events[i]
		case sandbox.AuditEventTypePermissionDecision:
			dec = &page.Events[i]
		}
	}
	if eval == nil || eval.Verdict != sandbox.Forbidden.String() {
		t.Fatalf("evaluation audit=%+v", eval)
	}
	if dec == nil || dec.Payload["decision"] != model.PermissionDecisionPolicyDeny {
		t.Fatalf("decision audit=%+v", dec)
	}
}

func TestM212a_AuditWriteFailureFailClosedOnAutoApprove(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()
	sink := &switchableAuditSink{}
	sink.setFail(true, errors.New("disk full token=sk-FAILSECRET123456"))
	pw.SetAuditSink(sink)

	req := permReq("req-m212-fail-auto", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
	fa.emitPerm(req)
	if fa.approveCount() != 0 {
		t.Fatalf("approveCount=%d, want 0 (fail-closed)", fa.approveCount())
	}
	if fa.denyCount() != 1 {
		t.Fatalf("denyCount=%d, want 1", fa.denyCount())
	}
	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
		t.Fatalf("failed audit must not show approval card: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
	}
	found := false
	for _, ev := range tt.Events {
		if ev.Type != model.EventPermissionDecision {
			continue
		}
		var p model.PermissionDecisionPayload
		if json.Unmarshal(ev.Input, &p) == nil && p.Decision == model.PermissionDecisionPolicyDeny && strings.Contains(p.Reason, "audit_write_failed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing audit_write_failed policy_deny task event: %+v", tt.Events)
	}
}

func TestM212a_AuditWriteFailureFailClosedOnManualApproveResolve(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	sink := &switchableAuditSink{}
	pw.SetAuditSink(sink)

	req := permReq("req-m212-manual", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
	fa.emitPerm(req)
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	secret := "sk-FAILSESECRET123456"
	sink.setFail(true, errors.New("audit store down token="+secret))
	err := pw.Resolve("req-m212-manual", "approve")
	if err == nil {
		t.Fatal("Resolve approve must fail when audit write fails")
	}
	if sandbox.AuditErrorCode(err) != sandbox.AuditCodeWriteFailed {
		t.Fatalf("err=%v code=%q, want %s", err, sandbox.AuditErrorCode(err), sandbox.AuditCodeWriteFailed)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error response leaked secret: %v", err)
	}
	if fa.approveCount() != 0 {
		t.Fatalf("approveCount=%d, want 0 (fail-closed)", fa.approveCount())
	}
	if fa.denyCount() != 1 {
		t.Fatalf("denyCount=%d, want 1 (fail-closed deny)", fa.denyCount())
	}
}

func TestM212a_TaskRunnerToolBestEffortClassificationPersists(t *testing.T) {
	audit := openCoreTestAuditStore(t)
	tr := &TaskRunner{logger: zap.NewNop()}
	tr.SetAuditSink(audit)
	secret := "sk-TASKTOKSECRET1234567890"
	sbx := &model.Task{
		ID: "task-sbx-m212", LogicalTaskID: "lt-sbx-m212", Attempt: 1,
		SandboxMode: model.SandboxModeSandbox,
	}
	tr.recordSandboxToolDenial(sbx, "Bash", "connect",
		"curl: (7) Failed to connect AccessDenied:10013 Authorization: Bearer "+secret, 7)
	// 非沙箱任务不得产生沙箱审计事件。
	plain := &model.Task{ID: "task-plain-m212", Attempt: 1}
	tr.recordSandboxToolDenial(plain, "Bash", "connect", "AccessDenied:10013", 1)

	deadline := time.Now().Add(2 * time.Second)
	for {
		page, err := audit.Query(sandbox.AuditQuery{TaskID: sbx.ID, Attempt: 1, EventType: sandbox.AuditEventTypeToolDenial})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Events) == 1 {
			ev := page.Events[0]
			if ev.Source != model.DenialSourceToolBestEffort || ev.Source.IsAuthoritativeOS() {
				t.Fatalf("source=%q authoritative=%v", ev.Source, ev.Source.IsAuthoritativeOS())
			}
			if ev.Payload["classification"] != "tool_best_effort" || ev.Payload["authoritative_os"] != false {
				t.Fatalf("payload=%+v", ev.Payload)
			}
			raw, _ := json.Marshal(ev)
			if strings.Contains(string(raw), secret) {
				t.Fatalf("stored event leaked secret: %s", raw)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sandbox tool_best_effort event not persisted: %+v", page.Events)
		}
		time.Sleep(10 * time.Millisecond)
	}
	plainPage, err := audit.Query(sandbox.AuditQuery{TaskID: plain.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(plainPage.Events) != 0 {
		t.Fatalf("non-sandbox task must not have sandbox audit events: %+v", plainPage.Events)
	}
}

// 防止未使用的导入在后续清理时被误删：确保 fake adapter 接口仍随本文件编译。
var _ agent.AgentAdapter = (*fakePermAdapter)(nil)

type decisionFailSink struct {
	mu      sync.Mutex
	records []sandbox.AuditRecord
}

func (s *decisionFailSink) Record(rec sandbox.AuditRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.EventType == sandbox.AuditEventTypePermissionDecision && rec.Payload["decision"] == model.PermissionDecisionAuto {
		return errors.New("decision audit write failed")
	}
	s.records = append(s.records, rec)
	return nil
}

func TestM212a_DecisionAuditFailureBeforeAutoApproveDeniesOnce(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
	defer pw.Unwire()
	pw.SetAuditSink(&decisionFailSink{})

	req := permReq("req-m212-decide-fail", "Edit", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
	fa.emitPerm(req)
	if fa.approveCount() != 0 {
		t.Fatalf("approveCount=%d, want 0", fa.approveCount())
	}
	if fa.denyCount() != 1 {
		t.Fatalf("denyCount=%d, want 1 (no double deny)", fa.denyCount())
	}
	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
		t.Fatalf("must fail-closed without card: status=%q", tt.Status)
	}
}
