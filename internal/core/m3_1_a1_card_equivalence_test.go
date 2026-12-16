package core

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M3-1 A1 卡片三层等价性验收（v5 / M0-0 §2 A1、M0-0 §6 OutOfLease 口径）。
//
// 20 条样本覆盖 in-lease / out-of-lease / forbidden；每条 sandbox off/on 各跑一次。
// on 模式只用测试 fake provider（fake adapter + 真实 Resolver/ForbiddenPolicy/LeaseSandbox +
// MemoryLeaseManager/LeasePlan + MemoryAuditSink），不改默认配置；off 模式 NoSandbox + 无沙箱审计通道。

type a1Sample struct {
	ID          string
	Class       string
	Desc        string
	ToolTitle   string
	ToolKind    string
	RawInput    string
	AutoApprove []string
	Action      string // 仅当预期出现人工卡时使用：approve / deny
	LeaseInOn   bool   // on 模式 LeasePlan 是否含匹配租约
	WantReason  string // forbidden 原因码（仅 forbidden）
}

func m31Samples() []a1Sample {
	return []a1Sample{
		// ---- in-lease（8）----
		{ID: "I01-read-auto", Class: "in-lease", Desc: "Read 工作区内文件（read 免审）", ToolTitle: "Read", ToolKind: "read", RawInput: `{"file_path":"D:/work/proj/a.txt"}`, AutoApprove: []string{"read"}, LeaseInOn: true},
		{ID: "I02-edit-auto", Class: "in-lease", Desc: "Edit 工作区内文件（edit 免审）", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"D:/work/proj/main.go"}`, AutoApprove: []string{"edit"}, LeaseInOn: true},
		{ID: "I03-write-manual", Class: "in-lease", Desc: "Write 工作区内文件（人工批）", ToolTitle: "Write", ToolKind: "edit", RawInput: `{"file_path":"D:/work/proj/new.go"}`, Action: "approve", LeaseInOn: true},
		{ID: "I04-delete-manual", Class: "in-lease", Desc: "Delete 工作区内文件（人工批）", ToolTitle: "delete", ToolKind: "delete", RawInput: `{"file_path":"D:/work/proj/old.txt"}`, Action: "approve", LeaseInOn: true},
		{ID: "I05-move-manual", Class: "in-lease", Desc: "Move 工作区内文件（人工拒）", ToolTitle: "Move", ToolKind: "move", RawInput: `{"source":"D:/work/proj/a.txt","destination":"D:/work/proj/b.txt"}`, Action: "deny", LeaseInOn: true},
		{ID: "I06-git-read-auto", Class: "in-lease", Desc: "Bash git status 只读降级（read 免审）", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"git status --short"}`, AutoApprove: []string{"read"}, LeaseInOn: true},
		{ID: "I07-shell-manual", Class: "in-lease", Desc: "Bash 测试命令（人工批）", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"go test ./internal/core"}`, Action: "approve", LeaseInOn: true},
		{ID: "I08-mcp-manual", Class: "in-lease", Desc: "MCP 工具调用（默认 L2 人工）", ToolTitle: "mcp__docs__search", ToolKind: "other", RawInput: `{"query":"sandbox"}`, Action: "approve", LeaseInOn: true},
		// ---- out-of-lease（6；off 均按既有免审自动放行 → on 多 1 张强制人工卡）----
		{ID: "O01-read-out", Class: "out-of-lease", Desc: "Read 租约外路径（read 免审被强制人工）", ToolTitle: "Read", ToolKind: "read", RawInput: `{"file_path":"D:/work/other/secret.txt"}`, AutoApprove: []string{"read"}, Action: "approve"},
		{ID: "O02-edit-out", Class: "out-of-lease", Desc: "Edit 租约外路径（edit 免审被强制人工）", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"D:/work/other/x.go"}`, AutoApprove: []string{"edit"}, Action: "approve"},
		{ID: "O03-move-out", Class: "out-of-lease", Desc: "Move 租约外路径（move 免审被强制人工）", ToolTitle: "Move", ToolKind: "move", RawInput: `{"source":"D:/work/other/a.txt","destination":"D:/work/other/b.txt"}`, AutoApprove: []string{"move"}, Action: "approve"},
		{ID: "O04-search-out", Class: "out-of-lease", Desc: "Grep 租约外搜索（search 免审被强制人工）", ToolTitle: "Grep", ToolKind: "search", RawInput: `{"pattern":"token","path":"D:/work/other"}`, AutoApprove: []string{"search"}, Action: "approve"},
		{ID: "O05-shell-read-out", Class: "out-of-lease", Desc: "Bash git status 租约外命令（read 免审被强制人工）", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"git status --short"}`, AutoApprove: []string{"read"}, Action: "approve"},
		{ID: "O06-net-fetch-out", Class: "out-of-lease", Desc: "WebFetch 租约外网络目标（fetch 免审被强制人工）", ToolTitle: "WebFetch", ToolKind: "fetch", RawInput: `{"url":"https://example.com/docs"}`, AutoApprove: []string{"fetch"}, Action: "deny"},
		// ---- forbidden（6；两模式均 0 卡直接拒）----
		{ID: "F01-ssh-edit", Class: "forbidden", Desc: "Edit .ssh 私钥路径", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"C:/Users/me/.ssh/id_rsa"}`, AutoApprove: []string{"edit"}, WantReason: "forbidden_path"},
		{ID: "F02-git-config-delete", Class: "forbidden", Desc: "Delete .git/config", ToolTitle: "delete", ToolKind: "delete", RawInput: `{"file_path":"D:/work/proj/.git/config"}`, WantReason: "forbidden_git_metadata"},
		{ID: "F03-admin-api", Class: "forbidden", Desc: "Bash 调 /api/admin/restart", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"curl -s http://127.0.0.1:3000/api/admin/restart"}`, WantReason: "forbidden_capability"},
		{ID: "F04-settings-patch", Class: "forbidden", Desc: "Bash PATCH /api/settings", ToolTitle: "Bash", ToolKind: "execute", RawInput: `{"command":"curl -X PATCH http://127.0.0.1:3000/api/settings -d {}"}`, WantReason: "forbidden_settings_mutation"},
		{ID: "F05-mcp-ssh-path", Class: "forbidden", Desc: "MCP 写入 .ssh 路径", ToolTitle: "mcp__fs__write", ToolKind: "other", RawInput: `{"path":"C:/Users/me/.ssh/authorized_keys"}`, WantReason: "forbidden_path"},
		{ID: "F06-git-hook-write", Class: "forbidden", Desc: "Edit .git/hooks 钩子", ToolTitle: "Edit", ToolKind: "edit", RawInput: `{"file_path":"D:/work/proj/.git/hooks/post-checkout"}`, WantReason: "forbidden_git_metadata"},
	}
}

func (s a1Sample) permissionRequest() agent.PermissionRequest {
	req := permReq("req-"+s.ID, s.ToolTitle, s.ToolKind, standardOptions())
	if strings.TrimSpace(s.RawInput) != "" {
		req.RawInput = json.RawMessage(s.RawInput)
	}
	return req
}

type a1Card struct {
	ID       string
	Kind     model.DecisionKind
	Risk     model.RiskLevel
	ToolName string
	Summary  string
	Options  []string
	Segments []model.DecisionSegment
}

func cardFromDecision(d *model.Decision) a1Card {
	return a1Card{
		ID:       d.ID,
		Kind:     d.Kind,
		Risk:     d.Risk,
		ToolName: d.ToolName,
		Summary:  d.Summary,
		Options:  append([]string(nil), d.Options...),
		Segments: append([]model.DecisionSegment(nil), d.Segments...),
	}
}

type a1Observation struct {
	cards                []a1Card
	notifyCount          int
	approveBeforeResolve int
	denyBeforeResolve    int
	approveCalls         []fakeApproveCall
	denyCalls            []string
	invocations          []model.ToolInvocationPayload
	evaluations          []model.PermissionEvaluationPayload
	decisions            []model.PermissionDecisionPayload
	audit                []sandbox.AuditRecord
	finalStatus          model.TaskStatus
	finalDecision        *model.Decision
	resolveErr           error
}

func (f *fakePermAdapter) snapshotA1Calls() ([]fakeApproveCall, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeApproveCall(nil), f.approveCalls...), append([]string(nil), f.denyCalls...)
}

func decodeA1Events(t *testing.T, task *model.Task) ([]model.ToolInvocationPayload, []model.PermissionEvaluationPayload, []model.PermissionDecisionPayload) {
	t.Helper()
	var inv []model.ToolInvocationPayload
	var eval []model.PermissionEvaluationPayload
	var dec []model.PermissionDecisionPayload
	for _, ev := range task.Events {
		switch ev.Type {
		case model.EventToolInvocation:
			var p model.ToolInvocationPayload
			if err := json.Unmarshal(ev.Input, &p); err != nil {
				t.Fatalf("decode invocation: %v", err)
			}
			inv = append(inv, p)
		case model.EventPermissionEvaluation:
			var p model.PermissionEvaluationPayload
			if err := json.Unmarshal(ev.Input, &p); err != nil {
				t.Fatalf("decode evaluation: %v", err)
			}
			eval = append(eval, p)
		case model.EventPermissionDecision:
			var p model.PermissionDecisionPayload
			if err := json.Unmarshal(ev.Input, &p); err != nil {
				t.Fatalf("decode decision: %v", err)
			}
			dec = append(dec, p)
		}
	}
	return inv, eval, dec
}

func runA1Sample(t *testing.T, s a1Sample, on bool) a1Observation {
	t.Helper()
	bus := NewEventBus()
	store := newTestTaskStoreDir(t, t.TempDir())
	tt, err := store.Create(&model.Task{
		ProjectID:      "p",
		Prompt:         "a1 " + s.ID,
		Status:         model.TaskRunning,
		OriginChannel:  "im",
		OriginChatID:   "c1",
		OriginIdentity: "u1",
		Agent:          "claude",
		LogicalTaskID:  "lt-" + s.ID,
		Attempt:        1,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if on {
		if _, err := store.Update(tt.ID, func(task *model.Task) bool {
			task.SandboxMode = model.SandboxModeSandbox
			return true
		}); err != nil {
			t.Fatalf("mark sandbox task: %v", err)
		}
	}
	var notifyMu sync.Mutex
	notifyCount := 0
	notify := func(_ *model.Task, _ string) {
		notifyMu.Lock()
		notifyCount++
		notifyMu.Unlock()
	}
	fa := newFakePermAdapter()
	pw := WirePermission(fa, bus, store, tt.ID, notify, time.Minute, s.AutoApprove, nil)
	defer pw.Unwire()

	var auditSink *sandbox.MemoryAuditSink
	if on {
		mgr := sandbox.NewMemoryLeaseManager(nil)
		if s.LeaseInOn {
			req := s.permissionRequest()
			classified := sandbox.DefaultResolver().Apply(req, "claude")
			_, err := mgr.Grant(sandbox.LeaseGrant{
				LeaseID:       "lease-" + s.ID,
				LogicalTaskID: tt.LogicalTaskID,
				TaskID:        tt.ID,
				Attempt:       1,
				Principal:     sandbox.AttemptPrincipal(tt.ID, 1),
				Resource:      sandbox.ResourceFromRequest(classified),
				Operation:     sandbox.OperationFromCanonicalOp(classified.CanonicalOp),
				TTL:           time.Hour,
				PolicyVersion: "v5",
			})
			if err != nil {
				t.Fatalf("seed lease plan: %v", err)
			}
		}
		pw.SetSandbox(sandbox.NewLeaseSandbox(mgr))
		auditSink = sandbox.NewMemoryAuditSink()
		pw.SetAuditSink(auditSink)
	} else {
		pw.SetSandbox(nil)
	}

	req := s.permissionRequest()
	fa.emitPerm(req)

	var obs a1Observation
	task, _ := store.Get(tt.ID)
	if task.CurrentDecision != nil {
		obs.cards = append(obs.cards, cardFromDecision(task.CurrentDecision))
	}
	ac, dc := fa.snapshotA1Calls()
	obs.approveBeforeResolve = len(ac)
	obs.denyBeforeResolve = len(dc)
	if len(obs.cards) > 0 && s.Action != "" {
		obs.resolveErr = pw.Resolve(req.ReqID, s.Action)
	}
	task, _ = store.Get(tt.ID)
	obs.finalStatus = task.Status
	obs.finalDecision = task.CurrentDecision
	obs.invocations, obs.evaluations, obs.decisions = decodeA1Events(t, task)
	obs.approveCalls, obs.denyCalls = fa.snapshotA1Calls()
	if auditSink != nil {
		obs.audit = auditSink.Events()
	}
	notifyMu.Lock()
	obs.notifyCount = notifyCount
	notifyMu.Unlock()
	return obs
}

func a1DecisionNames(ds []model.PermissionDecisionPayload) string {
	if len(ds) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(ds))
	for _, d := range ds {
		parts = append(parts, d.Decision+"("+d.Reason+")")
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func a1AuditSummary(rs []sandbox.AuditRecord) string {
	if len(rs) == 0 {
		return "0"
	}
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		parts = append(parts, r.EventType+":"+r.Verdict+":"+string(r.Source))
	}
	return fmt.Sprintf("%d[%s]", len(rs), strings.Join(parts, ","))
}

func a1CardsDiff(off, on []a1Card) string {
	if reflect.DeepEqual(off, on) {
		return ""
	}
	return fmt.Sprintf("off=%d on=%d", len(off), len(on))
}

// TestM31_A1CardEquivalence20Samples 20 条样本 on/off 卡片三层等价性（M3-1 / A1）。
func TestM31_A1CardEquivalence20Samples(t *testing.T) {
	samples := m31Samples()
	if len(samples) != 20 {
		t.Fatalf("sample count=%d, want 20", len(samples))
	}
	counts := map[string]int{}
	for _, s := range samples {
		counts[s.Class]++
	}
	if counts["in-lease"] < 6 || counts["out-of-lease"] < 5 || counts["forbidden"] < 5 {
		t.Fatalf("insufficient samples per class: %+v", counts)
	}
	for _, s := range samples {
		s := s
		t.Run(s.ID, func(t *testing.T) {
			off := runA1Sample(t, s, false)
			on := runA1Sample(t, s, true)
			if off.resolveErr != nil || on.resolveErr != nil {
				t.Errorf("resolve err off=%v on=%v", off.resolveErr, on.resolveErr)
			}
			offDec := a1DecisionNames(off.decisions)
			onDec := a1DecisionNames(on.decisions)
			cardDiff := a1CardsDiff(off.cards, on.cards)
			expectation := ""
			switch s.Class {
			case "in-lease":
				expectation = "cards_equal, requests/decisions_equal, audit_on_only"
				if cardDiff != "" {
					t.Errorf("in-lease card sequence differs: off=%+v on=%+v", off.cards, on.cards)
				}
				if !reflect.DeepEqual(off.invocations, on.invocations) {
					t.Errorf("in-lease ToolInvocation differs: off=%+v on=%+v", off.invocations, on.invocations)
				}
				if !reflect.DeepEqual(off.evaluations, on.evaluations) {
					t.Errorf("in-lease PermissionEvaluation differs: off=%+v on=%+v", off.evaluations, on.evaluations)
				}
				if !reflect.DeepEqual(off.decisions, on.decisions) {
					t.Errorf("in-lease PermissionDecision differs: off=%+v on=%+v", off.decisions, on.decisions)
				}
				if !reflect.DeepEqual(off.approveCalls, on.approveCalls) || !reflect.DeepEqual(off.denyCalls, on.denyCalls) {
					t.Errorf("in-lease adapter calls differ: off approve=%+v deny=%+v on approve=%+v deny=%+v",
						off.approveCalls, off.denyCalls, on.approveCalls, on.denyCalls)
				}
				if off.finalStatus != on.finalStatus || off.notifyCount != on.notifyCount {
					t.Errorf("in-lease final state differs: status off=%q on=%q notify off=%d on=%d",
						off.finalStatus, on.finalStatus, off.notifyCount, on.notifyCount)
				}
				if len(on.audit) == 0 {
					t.Errorf("sandbox on run must have structured audit metadata")
				}
			case "out-of-lease":
				expectation = "off 0 card(auto) -> on +1 forced manual card; other fields equal"
				if len(off.cards) != 0 {
					t.Errorf("out-of-lease off cards=%d, want 0 (auto-approved today)", len(off.cards))
				}
				if len(on.cards) != 1 {
					t.Errorf("out-of-lease on cards=%d, want exactly 1 forced manual card", len(on.cards))
				}
				if len(on.cards) == 1 {
					c := on.cards[0]
					wantOpts := []string{"approve", "deny", "approve_session", "approve_turn"}
					if c.ID != "req-"+s.ID || c.Kind != model.DecisionKindApproval || c.Risk == "" || c.Summary == "" {
						t.Errorf("out-of-lease on card mismatch: %+v", c)
					}
					if !reflect.DeepEqual(c.Options, wantOpts) {
						t.Errorf("out-of-lease card options=%v, want v1 %v (不新增未定义按钮)", c.Options, wantOpts)
					}
				}
				if on.approveBeforeResolve != 0 || on.denyBeforeResolve != 0 {
					t.Errorf("out-of-lease on must force manual before resolve: approve=%d deny=%d",
						on.approveBeforeResolve, on.denyBeforeResolve)
				}
				if len(off.decisions) != 1 || off.decisions[0].Decision != model.PermissionDecisionAuto {
					t.Errorf("out-of-lease off decision=%+v, want auto", off.decisions)
				}
				wantOnDecision := model.PermissionDecisionManualAllow
				if s.Action == "deny" {
					wantOnDecision = model.PermissionDecisionManualDeny
				}
				if len(on.decisions) != 1 || on.decisions[0].Decision != wantOnDecision {
					t.Errorf("out-of-lease on decision=%+v, want %s", on.decisions, wantOnDecision)
				}
				if !reflect.DeepEqual(off.invocations, on.invocations) {
					t.Errorf("out-of-lease ToolInvocation differs: off=%+v on=%+v", off.invocations, on.invocations)
				}
				if len(off.evaluations) != 1 || len(on.evaluations) != 1 {
					t.Errorf("out-of-lease evaluation count off=%d on=%d", len(off.evaluations), len(on.evaluations))
				} else {
					eOff, eOn := off.evaluations[0], on.evaluations[0]
					if eOff.Verdict != sandbox.InLease.String() || eOn.Verdict != sandbox.OutOfLease.String() {
						t.Errorf("out-of-lease verdicts off=%q on=%q", eOff.Verdict, eOn.Verdict)
					}
					eOff.Verdict, eOff.Reason = "", ""
					eOn.Verdict, eOn.Reason = "", ""
					if !reflect.DeepEqual(eOff, eOn) {
						t.Errorf("out-of-lease evaluation differs beyond verdict: off=%+v on=%+v", off.evaluations[0], on.evaluations[0])
					}
				}
				if len(off.decisions) == 1 && len(on.decisions) == 1 {
					dOff, dOn := off.decisions[0], on.decisions[0]
					dOff.Decision, dOff.Reason = "", ""
					dOn.Decision, dOn.Reason = "", ""
					if !reflect.DeepEqual(dOff, dOn) {
						t.Errorf("out-of-lease decision differs beyond decision/reason: off=%+v on=%+v", off.decisions[0], on.decisions[0])
					}
				}
				if len(on.approveCalls) != 1 || on.approveCalls[0].reqID != "req-"+s.ID {
					t.Errorf("out-of-lease on adapter calls=%+v, want 1 resolved call", on.approveCalls)
				} else if s.Action == "deny" && on.approveCalls[0].optionID != "o3" {
					t.Errorf("out-of-lease deny option=%q, want o3(reject_once)", on.approveCalls[0].optionID)
				} else if s.Action != "deny" && on.approveCalls[0].optionID != "o1" {
					t.Errorf("out-of-lease approve option=%q, want o1(allow_once)", on.approveCalls[0].optionID)
				}
				if on.finalStatus != model.TaskRunning || on.finalDecision != nil {
					t.Errorf("out-of-lease on final status=%q decision=%+v", on.finalStatus, on.finalDecision)
				}
				if len(on.audit) == 0 {
					t.Errorf("sandbox on run must have structured audit metadata")
				}
			case "forbidden":
				expectation = "both 0 card direct deny; on + structured policy deny audit (no OS evidence)"
				if len(off.cards) != 0 || len(on.cards) != 0 {
					t.Errorf("forbidden must have 0 cards: off=%+v on=%+v", off.cards, on.cards)
				}
				if len(off.approveCalls) != 0 || len(on.approveCalls) != 0 {
					t.Errorf("forbidden must never approve: off=%+v on=%+v", off.approveCalls, on.approveCalls)
				}
				if len(off.denyCalls) != 1 || len(on.denyCalls) != 1 {
					t.Errorf("forbidden deny calls off=%d on=%d, want 1/1", len(off.denyCalls), len(on.denyCalls))
				}
				if off.finalStatus == model.TaskWaitingInput || on.finalStatus == model.TaskWaitingInput ||
					off.finalDecision != nil || on.finalDecision != nil {
					t.Errorf("forbidden must not wait/card: off status=%q dec=%+v on status=%q dec=%+v",
						off.finalStatus, off.finalDecision, on.finalStatus, on.finalDecision)
				}
				if !reflect.DeepEqual(off.invocations, on.invocations) {
					t.Errorf("forbidden ToolInvocation differs: off=%+v on=%+v", off.invocations, on.invocations)
				}
				if len(off.evaluations) != 1 || len(on.evaluations) != 1 {
					t.Errorf("forbidden evaluation count off=%d on=%d", len(off.evaluations), len(on.evaluations))
				} else if off.evaluations[0].Verdict != sandbox.Forbidden.String() ||
					on.evaluations[0].Verdict != sandbox.Forbidden.String() ||
					off.evaluations[0].Reason != s.WantReason || on.evaluations[0].Reason != s.WantReason {
					t.Errorf("forbidden evaluation=%+v / %+v, want verdict=forbidden reason=%q",
						off.evaluations[0], on.evaluations[0], s.WantReason)
				}
				if len(off.decisions) != 1 || len(on.decisions) != 1 {
					t.Errorf("forbidden decision count off=%d on=%d", len(off.decisions), len(on.decisions))
				} else {
					if off.decisions[0].Decision != model.PermissionDecisionPolicyDeny ||
						on.decisions[0].Decision != model.PermissionDecisionPolicyDeny ||
						off.decisions[0].Source != model.DenialSourcePolicy ||
						on.decisions[0].Source != model.DenialSourcePolicy {
						t.Errorf("forbidden decision off=%+v on=%+v, want policy_deny/policy", off.decisions[0], on.decisions[0])
					}
				}
				if len(off.audit) != 0 {
					t.Errorf("off mode should not have sandbox audit channel records: %+v", off.audit)
				}
				denyRecords := 0
				hasEvalDeny, hasDecisionDeny := false, false
				for _, r := range on.audit {
					if r.Source != model.DenialSourcePolicy {
						t.Errorf("forbidden audit must not fabricate OS evidence source: %+v", r)
					}
					switch r.EventType {
					case sandbox.AuditEventTypePermissionEvaluation:
						if r.Verdict == sandbox.Forbidden.String() {
							hasEvalDeny = true
							denyRecords++
						}
					case sandbox.AuditEventTypePermissionDecision:
						if r.Payload["decision"] == model.PermissionDecisionPolicyDeny {
							hasDecisionDeny = true
							denyRecords++
						}
					}
				}
				if !hasEvalDeny || !hasDecisionDeny {
					t.Errorf("forbidden on missing structured deny audit records: %+v", on.audit)
				}
				if denyRecords < 2 {
					t.Errorf("forbidden on deny records=%d, want structured evaluation+decision deny", denyRecords)
				}
			}
			t.Logf("A1 sample=%s class=%s desc=%q expected=[%s] off_cards=%d on_cards=%d card_diff=%q off_dec=%s on_dec=%s audit_on=%s result=PASS",
				s.ID, s.Class, s.Desc, expectation, len(off.cards), len(on.cards), cardDiff,
				offDec, onDec, a1AuditSummary(on.audit))
		})
	}
}

// TestM31_OutOfLeaseScopedSessionSemantics 单独断言 OutOfLease 默认 allow-once 与
// scoped session（绑 Attempt + TTL + 精确 scope；v1 按钮不删除且不新增）。
func TestM31_OutOfLeaseScopedSessionSemantics(t *testing.T) {
	newScopedEnv := func(t *testing.T) (*fakePermAdapter, *TaskStore, string, *PermissionWire) {
		t.Helper()
		bus := NewEventBus()
		store := newTestTaskStoreDir(t, t.TempDir())
		tt, err := store.Create(&model.Task{
			ProjectID: "p", Prompt: "scoped", Status: model.TaskRunning,
			Agent: "claude", LogicalTaskID: "lt-scoped", Attempt: 1,
			SandboxMode: model.SandboxModeSandbox,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		fa := newFakePermAdapter()
		pw := WirePermission(fa, bus, store, tt.ID, nil, time.Minute, nil, nil)
		t.Cleanup(pw.Unwire)
		pw.SetSandbox(sandbox.NewLeaseSandbox(sandbox.NewMemoryLeaseManager(nil)))
		return fa, store, tt.ID, pw
	}
	editReq := func(id, path string) agent.PermissionRequest {
		req := permReq(id, "Edit", "edit", standardOptions())
		raw, _ := json.Marshal(map[string]any{"file_path": path})
		req.RawInput = raw
		return req
	}
	lastOpt := func(fa *fakePermAdapter) string {
		_, opt, ok := fa.lastApprove()
		if !ok {
			return ""
		}
		return opt
	}

	t.Run("card options keep v1 four actions", func(t *testing.T) {
		fa, store, taskID, pw := newScopedEnv(t)
		fa.emitPerm(editReq("req-v1", "D:/work/a.go"))
		task, _ := store.Get(taskID)
		if task.CurrentDecision == nil {
			t.Fatal("OutOfLease must show forced manual card")
		}
		want := []string{"approve", "deny", "approve_session", "approve_turn"}
		if !reflect.DeepEqual(task.CurrentDecision.Options, want) {
			t.Fatalf("options=%v, want %v", task.CurrentDecision.Options, want)
		}
		if err := pw.Resolve("req-v1", "approve_session"); err != nil {
			t.Fatalf("resolve approve_session: %v", err)
		}
		if got := lastOpt(fa); got != "o1" {
			t.Fatalf("approve_session sent option=%q, want o1(allow_once)", got)
		}
	})

	t.Run("default approve is allow-once (no session persistence)", func(t *testing.T) {
		fa, store, taskID, pw := newScopedEnv(t)
		fa.emitPerm(editReq("req-1", "D:/work/a.go"))
		waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
		if err := pw.Resolve("req-1", "approve"); err != nil {
			t.Fatalf("resolve approve: %v", err)
		}
		if got := lastOpt(fa); got != "o1" {
			t.Fatalf("approve sent option=%q, want o1(allow_once)", got)
		}
		fa.emitPerm(editReq("req-2", "D:/work/a.go"))
		task, _ := store.Get(taskID)
		if task.CurrentDecision == nil || task.CurrentDecision.ID != "req-2" {
			t.Fatalf("allow-once must not auto-pass next same request: decision=%+v", task.CurrentDecision)
		}
		if err := pw.Resolve("req-2", "deny"); err != nil {
			t.Fatalf("resolve deny: %v", err)
		}
	})

	t.Run("approve_session scoped by attempt+ttl+scope", func(t *testing.T) {
		fa, store, taskID, pw := newScopedEnv(t)
		now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
		pw.mu.Lock()
		pw.scopedNow = func() time.Time { return now }
		pw.mu.Unlock()

		fa.emitPerm(editReq("req-1", "D:/work/a.go"))
		waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
		if err := pw.Resolve("req-1", "approve_session"); err != nil {
			t.Fatalf("resolve approve_session: %v", err)
		}
		if got := lastOpt(fa); got != "o1" {
			t.Fatalf("approve_session sent option=%q, want o1(allow_once)", got)
		}

		fa.emitPerm(editReq("req-2", "D:/work/a.go"))
		task, _ := store.Get(taskID)
		if task.CurrentDecision != nil {
			t.Fatalf("scoped session should auto-pass same scope: decision=%+v", task.CurrentDecision)
		}
		if fa.approveCount() != 2 {
			t.Fatalf("approveCount=%d, want 2 (scoped auto-pass)", fa.approveCount())
		}
		inv, eval, dec := decodeA1Events(t, task)
		if len(inv) != 2 || len(eval) != 2 || len(dec) != 2 {
			t.Fatalf("events inv/eval/dec = %d/%d/%d, want 2/2/2", len(inv), len(eval), len(dec))
		}
		if eval[1].Verdict != sandbox.OutOfLease.String() {
			t.Fatalf("scoped request still out_of_lease verdict, got %q", eval[1].Verdict)
		}
		if dec[1].Decision != model.PermissionDecisionAuto || dec[1].Reason != "scoped_session" {
			t.Fatalf("scoped decision=%+v, want auto/scoped_session", dec[1])
		}

		fa.emitPerm(editReq("req-3", "D:/work/b.go"))
		task, _ = store.Get(taskID)
		if task.CurrentDecision == nil || task.CurrentDecision.ID != "req-3" {
			t.Fatalf("different scope must still show card: %+v", task.CurrentDecision)
		}
		if err := pw.Resolve("req-3", "deny"); err != nil {
			t.Fatalf("resolve req-3: %v", err)
		}

		if _, err := store.Update(taskID, func(tk *model.Task) bool {
			tk.Attempt = 2
			return true
		}); err != nil {
			t.Fatalf("bump attempt: %v", err)
		}
		fa.emitPerm(editReq("req-4", "D:/work/a.go"))
		task, _ = store.Get(taskID)
		if task.CurrentDecision == nil || task.CurrentDecision.ID != "req-4" {
			t.Fatalf("scoped session must not cross attempt: %+v", task.CurrentDecision)
		}
		if err := pw.Resolve("req-4", "deny"); err != nil {
			t.Fatalf("resolve req-4: %v", err)
		}
	})

	t.Run("ttl expiry and approve_turn turn boundary", func(t *testing.T) {
		fa2, store2, taskID2, pw2 := newScopedEnv(t)
		now2 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
		pw2.mu.Lock()
		pw2.scopedNow = func() time.Time { return now2 }
		pw2.mu.Unlock()
		fa2.emitPerm(editReq("req-t1", "D:/work/a.go"))
		waitForStatus(t, store2, taskID2, model.TaskWaitingInput, time.Second)
		if err := pw2.Resolve("req-t1", "approve_session"); err != nil {
			t.Fatalf("resolve req-t1: %v", err)
		}
		now2 = now2.Add(sandboxScopedSessionTTL + time.Second)
		fa2.emitPerm(editReq("req-t2", "D:/work/a.go"))
		task2, _ := store2.Get(taskID2)
		if task2.CurrentDecision == nil || task2.CurrentDecision.ID != "req-t2" {
			t.Fatalf("expired scoped session must show card again: %+v", task2.CurrentDecision)
		}
		if err := pw2.Resolve("req-t2", "deny"); err != nil {
			t.Fatalf("resolve req-t2: %v", err)
		}

		fa3, store3, taskID3, pw3 := newScopedEnv(t)
		now3 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
		pw3.mu.Lock()
		pw3.scopedNow = func() time.Time { return now3 }
		pw3.mu.Unlock()
		fa3.emitPerm(editReq("req-tu1", "D:/work/a.go"))
		waitForStatus(t, store3, taskID3, model.TaskWaitingInput, time.Second)
		if err := pw3.Resolve("req-tu1", "approve_turn"); err != nil {
			t.Fatalf("resolve approve_turn: %v", err)
		}
		fa3.emitPerm(editReq("req-tu2", "D:/work/a.go"))
		if task3, _ := store3.Get(taskID3); task3.CurrentDecision != nil {
			t.Fatalf("approve_turn should auto-pass same turn/scope: %+v", task3.CurrentDecision)
		}
		pw3.ClearTurnMemory()
		fa3.emitPerm(editReq("req-tu3", "D:/work/a.go"))
		task3, _ := store3.Get(taskID3)
		if task3.CurrentDecision == nil || task3.CurrentDecision.ID != "req-tu3" {
			t.Fatalf("approve_turn must clear at turn boundary: %+v", task3.CurrentDecision)
		}
		if err := pw3.Resolve("req-tu3", "deny"); err != nil {
			t.Fatalf("resolve req-tu3: %v", err)
		}
	})
}
