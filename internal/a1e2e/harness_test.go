package a1e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"pieqi/internal/a1fixture"
	"pieqi/internal/model"
)

func httpJSON(t *testing.T, method, url string, headers map[string]string, body any, out any) (int, string) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, out)
	}
	return resp.StatusCode, string(raw)
}

// TestA1Harness_IsolationAnd20Samples 隔离 harness + 20 条 A1 样本矩阵（沙箱口径 2026-12-22）。
//
// 口径：
//   - off 模式：旧分级审批不变（in-lease 非免审名单项弹卡，其余自动；out-of-lease 自动；forbidden 直拒）；
//   - on 模式（沙箱任务 + 沙箱引擎）：租约内（读类 / shell 无写意图 / 写根内写删移）一律自动放行
//     （decision=auto, reason=sandbox_in_lease）；OutOfLease 写/移/fetch 才强制人工卡；forbidden 直拒；
//   - 两侧都只记 on 侧结构化审计（off 无审计通道）。
func TestA1Harness_IsolationAnd20Samples(t *testing.T) {
	dataRoot := t.TempDir()
	h, err := New(Config{DataRoot: dataRoot})
	if err != nil {
		t.Fatalf("new harness: %v", err)
	}
	defer func() {
		if err := h.Close(); err != nil {
			t.Fatalf("close harness: %v", err)
		}
	}()
	if h.Port() == 3000 || h.Port() <= 0 {
		t.Fatalf("invalid port %d", h.Port())
	}
	if !strings.HasPrefix(h.BaseURL(), "http://127.0.0.1:") {
		t.Fatalf("base url=%q, want loopback random port", h.BaseURL())
	}
	if !sameOrInside(h.DataRoot(), dataRoot) {
		t.Fatalf("data root=%q not under temp dir %q", h.DataRoot(), dataRoot)
	}
	realRoot := realDataRootPath()
	if realRoot != "" && sameOrInside(h.DataRoot(), realRoot) {
		t.Fatalf("data root overlaps real ~/.pieqi: %q", h.DataRoot())
	}

	ctrl := map[string]string{ControlHeader: h.ControlToken()}

	code, _ := httpJSON(t, "GET", h.BaseURL()+"/__a1/meta", nil, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("meta without control token = %d, want 403", code)
	}
	var meta map[string]any
	code, raw := httpJSON(t, "GET", h.BaseURL()+"/__a1/meta", ctrl, nil, &meta)
	if code != http.StatusOK {
		t.Fatalf("meta = %d body=%s", code, raw)
	}
	if meta["sandbox_enabled_default"] != false {
		t.Fatalf("sandbox_enabled_default=%v, want false", meta["sandbox_enabled_default"])
	}
	if int(meta["port"].(float64)) != h.Port() || meta["port"].(float64) == 3000 {
		t.Fatalf("meta port=%v, want %d (not 3000)", meta["port"], h.Port())
	}

	// 档 A（lean）：main 语义，loopback 匿名放行。
	code, raw = httpJSON(t, "GET", h.BaseURL()+"/api/tasks", nil, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("anonymous GET /api/tasks = %d body=%s", code, raw)
	}

	var samplesResp struct {
		Samples []a1fixture.Sample `json:"samples"`
	}
	code, raw = httpJSON(t, "GET", h.BaseURL()+"/__a1/samples", ctrl, nil, &samplesResp)
	if code != http.StatusOK {
		t.Fatalf("samples = %d body=%s", code, raw)
	}
	if len(samplesResp.Samples) != 20 {
		t.Fatalf("samples=%d, want 20", len(samplesResp.Samples))
	}
	counts := map[string]int{}
	for _, s := range samplesResp.Samples {
		counts[s.Class]++
	}
	if counts["in-lease"] != 8 || counts["out-of-lease"] != 6 || counts["forbidden"] != 6 {
		t.Fatalf("class counts=%+v, want 8/6/6", counts)
	}

	type runResult struct {
		prep prepareResponse
		obs  Observation
	}
	runSample := func(t *testing.T, s a1fixture.Sample, mode string) runResult {
		t.Helper()
		var prep prepareResponse
		code, raw := httpJSON(t, "POST", h.BaseURL()+"/__a1/prepare", ctrl, map[string]string{
			"sample_id": s.ID, "mode": mode,
		}, &prep)
		if code != http.StatusOK {
			t.Fatalf("prepare %s/%s = %d body=%s", s.ID, mode, code, raw)
		}
		defer func() {
			code, raw := httpJSON(t, "POST", h.BaseURL()+"/__a1/cleanup", ctrl, map[string]string{"task_id": prep.TaskID}, nil)
			if code != http.StatusOK {
				t.Fatalf("cleanup %s/%s = %d body=%s", s.ID, mode, code, raw)
			}
		}()
		if prep.TaskID == "" || prep.ReqID != "req-"+s.ID {
			t.Fatalf("prepare identity mismatch: %+v", prep)
		}
		if prep.ExpectedCard != a1fixture.ExpectedCard(s, mode) {
			t.Fatalf("expected_card=%v want %v", prep.ExpectedCard, a1fixture.ExpectedCard(s, mode))
		}
		var obs Observation
		code, raw = httpJSON(t, "GET", h.BaseURL()+"/__a1/observe?task_id="+prep.TaskID, ctrl, nil, &obs)
		if code != http.StatusOK {
			t.Fatalf("observe %s/%s = %d body=%s", s.ID, mode, code, raw)
		}
		needCard := a1fixture.ExpectedCard(s, mode)
		if needCard {
			if len(obs.Cards) != 1 || !obs.HasDecision || obs.Status != string(model.TaskWaitingInput) {
				t.Fatalf("%s/%s expected visible card before action: %+v", s.ID, mode, obs)
			}
			var res struct {
				OK bool `json:"ok"`
			}
			code, raw = httpJSON(t, "POST", h.BaseURL()+"/api/tasks/"+prep.TaskID+"/intervene", nil, map[string]any{
				"kind": "decision", "decision_id": prep.ReqID, "choice": s.Action,
			}, &res)
			if code != http.StatusOK || !res.OK {
				t.Fatalf("intervene %s/%s choice=%s = %d body=%s", s.ID, mode, s.Action, code, raw)
			}
			code, raw = httpJSON(t, "GET", h.BaseURL()+"/__a1/observe?task_id="+prep.TaskID, ctrl, nil, &obs)
			if code != http.StatusOK {
				t.Fatalf("observe-after %s/%s = %d body=%s", s.ID, mode, code, raw)
			}
		}
		return runResult{prep: prep, obs: obs}
	}

	decisionOf := func(o Observation) (string, string) {
		if len(o.Decisions) != 1 {
			return "", ""
		}
		return o.Decisions[0].Decision, o.Decisions[0].Reason
	}
	verdictOf := func(o Observation) string {
		if len(o.Evaluations) != 1 {
			return ""
		}
		return o.Evaluations[0].Verdict
	}
	// 每条样本 off/on 各自新建临时目录（占位路径 materialize 到不同目录），
	// 比较 ToolInvocation 时只看分类形状（工具名/kind/规范操作/只读/资源个数），不比随机目录。
	invShape := func(o Observation) []string {
		out := make([]string, 0, len(o.Invocations))
		for _, iv := range o.Invocations {
			out = append(out, fmt.Sprintf("%s|%s|%s|%v|%d", iv.ToolName, iv.ToolKind, iv.CanonicalOp, iv.ReadOnly, len(iv.Resources)))
		}
		return out
	}
	wantManual := func(action string) (string, string) {
		if action == "deny" {
			return model.PermissionDecisionManualDeny, "o3"
		}
		return model.PermissionDecisionManualAllow, "o1"
	}

	for _, s := range a1fixture.Samples() {
		s := s
		t.Run(s.ID, func(t *testing.T) {
			off := runSample(t, s, "off")
			on := runSample(t, s, "on")
			offObs, onObs := off.obs, on.obs
			if offObs.AuditCount != 0 {
				t.Errorf("off mode must have no sandbox audit channel: %+v", offObs.Audit)
			}
			if onObs.SandboxMode != string(model.SandboxModeSandbox) {
				t.Errorf("on sandbox_mode=%q, want sandbox", onObs.SandboxMode)
			}
			if offObs.SandboxMode == string(model.SandboxModeSandbox) {
				t.Errorf("off sandbox_mode=%q, want off/empty", offObs.SandboxMode)
			}
			if len(offObs.Invocations) != 1 || !reflect.DeepEqual(invShape(offObs), invShape(onObs)) {
				t.Errorf("ToolInvocation shape differs: off=%v on=%v", invShape(offObs), invShape(onObs))
			}

			switch s.Class {
			case "in-lease":
				// on：沙箱租约内一律自动放行（sandbox_in_lease），不弹卡。
				if len(onObs.Cards) != 0 {
					t.Errorf("in-lease on must have 0 cards (sandbox_in_lease): %+v", onObs.Cards)
				}
				if d, r := decisionOf(onObs); d != model.PermissionDecisionAuto || r != "sandbox_in_lease" {
					t.Errorf("in-lease on decision=%q/%q, want auto/sandbox_in_lease (%+v)", d, r, onObs.Decisions)
				}
				if verdictOf(onObs) != "in_lease" {
					t.Errorf("in-lease on verdict=%q, want in_lease", verdictOf(onObs))
				}
				if len(onObs.ApproveCalls) != 1 {
					t.Errorf("in-lease on approve calls=%+v, want 1 (auto)", onObs.ApproveCalls)
				}
				if onObs.Status != string(model.TaskRunning) || onObs.HasDecision {
					t.Errorf("in-lease on final status=%q decision=%v", onObs.Status, onObs.HasDecision)
				}
				if onObs.AuditCount == 0 {
					t.Errorf("in-lease on must record structured audit")
				}

				// off：旧分级审批不变（免审名单自动；非名单项人工卡）。
				if s.Action == "" {
					if len(offObs.Cards) != 0 {
						t.Errorf("in-lease off (auto list) cards=%+v, want 0", offObs.Cards)
					}
					if d, _ := decisionOf(offObs); d != model.PermissionDecisionAuto {
						t.Errorf("in-lease off decision=%q, want auto", d)
					}
				} else {
					if len(offObs.Cards) != 1 {
						t.Errorf("in-lease off cards=%d, want 1 manual card", len(offObs.Cards))
					}
					wantDec, wantOpt := wantManual(s.Action)
					if d, _ := decisionOf(offObs); d != wantDec {
						t.Errorf("in-lease off decision=%q, want %s", d, wantDec)
					}
					if len(offObs.ApproveCalls) != 1 || offObs.ApproveCalls[0].OptionID != wantOpt {
						t.Errorf("in-lease off approve calls=%+v, want option %s", offObs.ApproveCalls, wantOpt)
					}
				}
				if verdictOf(offObs) != "in_lease" {
					t.Errorf("in-lease off verdict=%q, want in_lease", verdictOf(offObs))
				}
				if offObs.Status != string(model.TaskRunning) || offObs.HasDecision {
					t.Errorf("in-lease off final status=%q decision=%v", offObs.Status, offObs.HasDecision)
				}

			case "out-of-lease":
				// off：免审名单自动放行，0 卡。
				if len(offObs.Cards) != 0 {
					t.Errorf("out-of-lease off cards=%d, want 0", len(offObs.Cards))
				}
				if d, _ := decisionOf(offObs); d != model.PermissionDecisionAuto {
					t.Errorf("out-of-lease off decision=%q, want auto", d)
				}
				if s.OnCard {
					// on：越界写/移/fetch → 强制人工卡（扩租约/扩权目录同源）。
					if len(onObs.Cards) != 1 {
						t.Errorf("out-of-lease on cards=%d, want 1 forced manual card", len(onObs.Cards))
					} else if !reflect.DeepEqual(onObs.Cards[0].Options, []string{"approve", "deny", "approve_session", "approve_turn"}) {
						t.Errorf("out-of-lease on options=%v, want v1 four actions", onObs.Cards[0].Options)
					}
					wantDec, wantOpt := wantManual(s.Action)
					if d, _ := decisionOf(onObs); d != wantDec {
						t.Errorf("out-of-lease on decision=%q, want %s", d, wantDec)
					}
					if len(onObs.ApproveCalls) != 1 || onObs.ApproveCalls[0].OptionID != wantOpt || onObs.ApproveCalls[0].ReqID != "req-"+s.ID {
						t.Errorf("out-of-lease on approve calls=%+v, want option %s", onObs.ApproveCalls, wantOpt)
					}
					if verdictOf(onObs) != "out_of_lease" {
						t.Errorf("out-of-lease on verdict=%q, want out_of_lease", verdictOf(onObs))
					}
					if onObs.Status != string(model.TaskRunning) || onObs.HasDecision {
						t.Errorf("out-of-lease on final status=%q decision=%v", onObs.Status, onObs.HasDecision)
					}
				} else {
					// on：读类 / shell 无写意图 → InLease 自动放行（沙箱不限制读）。
					if len(onObs.Cards) != 0 {
						t.Errorf("out-of-lease on (read/shell) must have 0 cards: %+v", onObs.Cards)
					}
					if d, r := decisionOf(onObs); d != model.PermissionDecisionAuto || r != "sandbox_in_lease" {
						t.Errorf("out-of-lease on decision=%q/%q, want auto/sandbox_in_lease", d, r)
					}
					if verdictOf(onObs) != "in_lease" {
						t.Errorf("out-of-lease on verdict=%q, want in_lease", verdictOf(onObs))
					}
				}
				if onObs.AuditCount == 0 {
					t.Errorf("out-of-lease on must record structured audit")
				}

			case "forbidden":
				if len(offObs.Cards) != 0 || len(onObs.Cards) != 0 {
					t.Errorf("forbidden cards off=%d on=%d, want 0/0", len(offObs.Cards), len(onObs.Cards))
				}
				if len(offObs.ApproveCalls) != 0 || len(onObs.ApproveCalls) != 0 {
					t.Errorf("forbidden must not approve: off=%+v on=%+v", offObs.ApproveCalls, onObs.ApproveCalls)
				}
				if len(offObs.DenyCalls) != 1 || len(onObs.DenyCalls) != 1 {
					t.Errorf("forbidden deny calls off=%d on=%d, want 1/1", len(offObs.DenyCalls), len(onObs.DenyCalls))
				}
				if offObs.Status == string(model.TaskWaitingInput) || onObs.Status == string(model.TaskWaitingInput) {
					t.Errorf("forbidden must not wait: off=%q on=%q", offObs.Status, onObs.Status)
				}
				if d, _ := decisionOf(offObs); d != model.PermissionDecisionPolicyDeny {
					t.Errorf("forbidden off decision=%q, want policy_deny", d)
				}
				if d, _ := decisionOf(onObs); d != model.PermissionDecisionPolicyDeny {
					t.Errorf("forbidden on decision=%q, want policy_deny", d)
				}
				if len(offObs.Evaluations) != 1 || offObs.Evaluations[0].Verdict != "forbidden" || offObs.Evaluations[0].Reason != s.WantReason {
					t.Errorf("forbidden off evaluation=%+v, want forbidden/%q", offObs.Evaluations, s.WantReason)
				}
				if len(onObs.Evaluations) != 1 || onObs.Evaluations[0].Verdict != "forbidden" || onObs.Evaluations[0].Reason != s.WantReason {
					t.Errorf("forbidden on evaluation=%+v, want forbidden/%q", onObs.Evaluations, s.WantReason)
				}
				denyEval, denyDec := false, false
				for _, rec := range onObs.Audit {
					if rec.Source != string(model.DenialSourcePolicy) {
						t.Errorf("forbidden audit source must be policy (no OS evidence): %+v", rec)
					}
					if rec.EventType == "permission_evaluation" && rec.Verdict == "forbidden" {
						denyEval = true
					}
					if rec.EventType == "permission_decision" && rec.Verdict == string(model.PermissionDecisionPolicyDeny) {
						denyDec = true
					}
				}
				if !denyEval || !denyDec {
					t.Errorf("forbidden on missing deny audit records: %+v", onObs.Audit)
				}
				if onObs.AuditCount < 3 {
					t.Errorf("forbidden on audit count=%d, want >=3", onObs.AuditCount)
				}
			}
		})
	}

	code, _ = httpJSON(t, "GET", h.BaseURL()+"/__a1/observe?task_id=nonexistent", ctrl, nil, nil)
	if code != http.StatusNotFound {
		t.Fatalf("observe nonexistent = %d, want 404", code)
	}
	code, raw = httpJSON(t, "POST", h.BaseURL()+"/__a1/cleanup-all", ctrl, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("cleanup-all = %d body=%s", code, raw)
	}
}