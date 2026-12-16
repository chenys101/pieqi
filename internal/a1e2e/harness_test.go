package a1e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"pieqi/internal/a1fixture"
	"pieqi/internal/auth"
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

	code, _ = httpJSON(t, "GET", h.BaseURL()+"/api/tasks", nil, nil, nil)
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("anonymous GET /api/tasks = %d, want 401/403", code)
	}
	adminTok, err := h.authSvc.HostCredentials.RoleToken(auth.HostRoleAdmin)
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}
	admin := map[string]string{auth.HostCredentialHeader: adminTok}
	code, raw = httpJSON(t, "GET", h.BaseURL()+"/api/tasks", admin, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("admin GET /api/tasks = %d body=%s", code, raw)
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
		needCard := (s.Class == "in-lease" && s.Action != "") || (s.Class == "out-of-lease" && mode == "on")
		if needCard {
			if len(obs.Cards) != 1 || !obs.HasDecision || obs.Status != string(model.TaskWaitingInput) {
				t.Fatalf("%s/%s expected visible card before action: %+v", s.ID, mode, obs)
			}
			var res struct {
				OK bool `json:"ok"`
			}
			code, raw = httpJSON(t, "POST", h.BaseURL()+"/api/tasks/"+prep.TaskID+"/intervene", admin, map[string]any{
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

			switch s.Class {
			case "in-lease":
				if s.Action == "" {
					if len(offObs.Cards) != 0 || len(onObs.Cards) != 0 {
						t.Errorf("in-lease auto must have 0 cards: off=%d on=%d", len(offObs.Cards), len(onObs.Cards))
					}
					if len(offObs.Decisions) != 1 || offObs.Decisions[0].Decision != model.PermissionDecisionAuto ||
						len(onObs.Decisions) != 1 || onObs.Decisions[0].Decision != model.PermissionDecisionAuto {
						t.Errorf("in-lease auto decisions off=%+v on=%+v, want auto", offObs.Decisions, onObs.Decisions)
					}
				} else {
					if len(offObs.Cards) != 1 || len(onObs.Cards) != 1 {
						t.Errorf("in-lease manual cards off=%d on=%d, want 1/1", len(offObs.Cards), len(onObs.Cards))
					}
					if !reflect.DeepEqual(offObs.Cards, onObs.Cards) {
						t.Errorf("in-lease card sequence differs: off=%+v on=%+v", offObs.Cards, onObs.Cards)
					}
					if len(offObs.Cards) == 1 && !reflect.DeepEqual(offObs.Cards[0].Options, []string{"approve", "deny", "approve_session", "approve_turn"}) {
						t.Errorf("card options=%v, want v1 four actions", offObs.Cards[0].Options)
					}
				}
				if !reflect.DeepEqual(offObs.Invocations, onObs.Invocations) ||
					!reflect.DeepEqual(offObs.Evaluations, onObs.Evaluations) ||
					!reflect.DeepEqual(offObs.Decisions, onObs.Decisions) ||
					!reflect.DeepEqual(offObs.ApproveCalls, onObs.ApproveCalls) ||
					!reflect.DeepEqual(offObs.DenyCalls, onObs.DenyCalls) {
					t.Errorf("in-lease pipeline differs beyond audit:\noff=%+v\non=%+v", offObs, onObs)
				}
				if onObs.AuditCount == 0 {
					t.Errorf("in-lease on must record structured audit")
				}
				if offObs.Status != string(model.TaskRunning) || onObs.Status != string(model.TaskRunning) {
					t.Errorf("in-lease final status off=%q on=%q, want running", offObs.Status, onObs.Status)
				}
			case "out-of-lease":
				if len(offObs.Cards) != 0 {
					t.Errorf("out-of-lease off cards=%d, want 0", len(offObs.Cards))
				}
				if len(onObs.Cards) != 1 {
					t.Errorf("out-of-lease on cards=%d, want 1", len(onObs.Cards))
				} else if !reflect.DeepEqual(onObs.Cards[0].Options, []string{"approve", "deny", "approve_session", "approve_turn"}) {
					t.Errorf("out-of-lease on options=%v, want v1 four actions", onObs.Cards[0].Options)
				}
				if len(offObs.Decisions) != 1 || offObs.Decisions[0].Decision != model.PermissionDecisionAuto {
					t.Errorf("out-of-lease off decisions=%+v, want auto", offObs.Decisions)
				}
				wantDec := model.PermissionDecisionManualAllow
				wantOpt := "o1"
				if s.Action == "deny" {
					wantDec = model.PermissionDecisionManualDeny
					wantOpt = "o3"
				}
				if len(onObs.Decisions) != 1 || onObs.Decisions[0].Decision != wantDec {
					t.Errorf("out-of-lease on decisions=%+v, want %s", onObs.Decisions, wantDec)
				}
				if len(onObs.ApproveCalls) != 1 || onObs.ApproveCalls[0].OptionID != wantOpt || onObs.ApproveCalls[0].ReqID != "req-"+s.ID {
					t.Errorf("out-of-lease on approveCalls=%+v, want option %s", onObs.ApproveCalls, wantOpt)
				}
				if !reflect.DeepEqual(offObs.Invocations, onObs.Invocations) {
					t.Errorf("out-of-lease invocation differs: off=%+v on=%+v", offObs.Invocations, onObs.Invocations)
				}
				if len(offObs.Evaluations) != 1 || len(onObs.Evaluations) != 1 ||
					offObs.Evaluations[0].Verdict != "in_lease" || onObs.Evaluations[0].Verdict != "out_of_lease" {
					t.Errorf("out-of-lease verdicts off=%+v on=%+v", offObs.Evaluations, onObs.Evaluations)
				}
				if onObs.AuditCount == 0 {
					t.Errorf("out-of-lease on must record structured audit")
				}
				if onObs.Status != string(model.TaskRunning) || onObs.HasDecision {
					t.Errorf("out-of-lease on final status=%q decision=%v", onObs.Status, onObs.HasDecision)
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
				if len(offObs.Decisions) != 1 || len(onObs.Decisions) != 1 ||
					offObs.Decisions[0].Decision != model.PermissionDecisionPolicyDeny ||
					onObs.Decisions[0].Decision != model.PermissionDecisionPolicyDeny ||
					offObs.Decisions[0].Source != model.DenialSourcePolicy ||
					onObs.Decisions[0].Source != model.DenialSourcePolicy {
					t.Errorf("forbidden decisions off=%+v on=%+v, want policy_deny/policy", offObs.Decisions, onObs.Decisions)
				}
				if len(offObs.Evaluations) != 1 || len(onObs.Evaluations) != 1 ||
					offObs.Evaluations[0].Verdict != "forbidden" || onObs.Evaluations[0].Verdict != "forbidden" ||
					offObs.Evaluations[0].Reason != s.WantReason || onObs.Evaluations[0].Reason != s.WantReason {
					t.Errorf("forbidden evaluations off=%+v on=%+v, want reason %q", offObs.Evaluations, onObs.Evaluations, s.WantReason)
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
