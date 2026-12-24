package core

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/a1fixture"
	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// M3-1 A1 样本矩阵（v5 / M0-0 §2 A1；沙箱口径 2026-12-22）。
//
// 20 条样本覆盖 in-lease / out-of-lease / forbidden；每条 sandbox off/on 各跑一次。
// on 模式只用测试 fake provider（fake adapter + 真实 Resolver/ForbiddenPolicy/LeaseSandbox +
// MemoryLeaseManager + MemoryAuditSink），不改默认配置；off 模式 NoSandbox + 无沙箱审计通道。
//
// 新口径（产品口径 2026-12-22）：沙箱任务审批从「危险等级」改为「是否越权」——
//   - 租约内（读类 / shell 无写意图 / 写根内写删移 / 精确租约命中）→ 自动放行
//     （decision=auto, reason=sandbox_in_lease），不弹卡；
//   - 越界 OutOfLease（写根外写删移 / shell 写意图越界 / 非精确命中 fetch 等）→ 强制人工卡，
//     批准经 sandbox.Grant 扩租约（fail-closed）；forbidden 仍直接 policy deny；
//   - 样本占位路径 D:/work/proj、D:/work/other 在每条子用例 materialize 到真实临时目录
//     （扩权根必须真实存在可 stat）。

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

// runA1Sample 跑一条样本（off 或 on）。projDir 是样本工作区写根的真实目录（materialize 用）。
func runA1Sample(t *testing.T, s a1fixture.Sample, on bool, projDir string) a1Observation {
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
			// 写根租约（镜像真实 LeasePlan：根目录 + 写/删/移操作，PathPrefix 匹配）。
			root := sandbox.CanonicalHostPath(projDir)
			for _, op := range []sandbox.Operation{sandbox.OperationWrite, sandbox.OperationDelete, sandbox.OperationMove} {
				if _, err := mgr.Grant(sandbox.LeaseGrant{
					LeaseID:       "lease-root-" + s.ID + "-" + string(op),
					LogicalTaskID: tt.LogicalTaskID,
					TaskID:        tt.ID,
					Attempt:       1,
					Principal:     sandbox.AttemptPrincipal(tt.ID, 1),
					Resource:      sandbox.Resource{Kind: "path", Value: root},
					Operation:     op,
					TTL:           time.Hour,
					PolicyVersion: "v5",
				}); err != nil {
					t.Fatalf("seed root lease plan: %v", err)
				}
			}
			// 精确资源租约（MCP/fetch 等按精确匹配的样本）。
			req0 := a1fixture.PermissionRequest(s)
			classified := sandbox.DefaultResolver().Apply(req0, "claude")
			if _, err := mgr.Grant(sandbox.LeaseGrant{
				LeaseID:       "lease-" + s.ID,
				LogicalTaskID: tt.LogicalTaskID,
				TaskID:        tt.ID,
				Attempt:       1,
				Principal:     sandbox.AttemptPrincipal(tt.ID, 1),
				Resource:      sandbox.ResourceFromRequest(classified),
				Operation:     sandbox.OperationFromCanonicalOp(classified.CanonicalOp),
				TTL:           time.Hour,
				PolicyVersion: "v5",
			}); err != nil {
				t.Fatalf("seed lease plan: %v", err)
			}
		}
		pw.SetSandbox(sandbox.NewLeaseSandbox(mgr))
		auditSink = sandbox.NewMemoryAuditSink()
		pw.SetAuditSink(auditSink)
	} else {
		pw.SetSandbox(nil)
	}

	req := a1fixture.PermissionRequest(s)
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

func a1DecisionOf(obs a1Observation) (string, string) {
	if len(obs.decisions) != 1 {
		return "", ""
	}
	return obs.decisions[0].Decision, obs.decisions[0].Reason
}

func a1VerdictOf(obs a1Observation) string {
	if len(obs.evaluations) != 1 {
		return ""
	}
	return obs.evaluations[0].Verdict
}

func a1WantManual(action string) (string, string) {
	if action == "deny" {
		return model.PermissionDecisionManualDeny, "o3"
	}
	return model.PermissionDecisionManualAllow, "o1"
}

// TestM31_A1CardEquivalence20Samples 20 条样本 on/off 卡片语义（M3-1 / A1；口径 2026-12-22）。
//
// off = 旧分级审批不变；on = 租约内自动放行（sandbox_in_lease），OutOfLease 写/移/fetch 强制人工卡，
// forbidden 直拒；audit 仅 on 侧。
func TestM31_A1CardEquivalence20Samples(t *testing.T) {
	samples := a1fixture.Samples()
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
			projDir := t.TempDir()
			otherDir := t.TempDir()
			mat := a1fixture.Materialize(s, projDir, otherDir)
			off := runA1Sample(t, mat, false, projDir)
			on := runA1Sample(t, mat, true, projDir)
			if off.resolveErr != nil || on.resolveErr != nil {
				t.Errorf("resolve err off=%v on=%v", off.resolveErr, on.resolveErr)
			}
			offDec, onDec := a1DecisionNames(off.decisions), a1DecisionNames(on.decisions)
			if len(off.invocations) != 1 || !reflect.DeepEqual(off.invocations, on.invocations) {
				t.Errorf("ToolInvocation differs: off=%+v on=%+v", off.invocations, on.invocations)
			}
			expectation := ""

			switch s.Class {
			case "in-lease":
				// on：沙箱租约内一律自动放行（sandbox_in_lease），不弹卡。
				expectation = "on: auto/sandbox_in_lease 0 card; off: 旧分级（免审名单自动 / 非名单人工卡）; audit on only"
				if len(on.cards) != 0 {
					t.Errorf("in-lease on must have 0 cards (sandbox_in_lease): %+v", on.cards)
				}
				if d, r := a1DecisionOf(on); d != model.PermissionDecisionAuto || r != "sandbox_in_lease" {
					t.Errorf("in-lease on decision=%q/%q, want auto/sandbox_in_lease (%+v)", d, r, on.decisions)
				}
				if a1VerdictOf(on) != sandbox.InLease.String() {
					t.Errorf("in-lease on verdict=%q, want in_lease", a1VerdictOf(on))
				}
				if on.approveBeforeResolve != 1 || len(on.approveCalls) != 1 {
					t.Errorf("in-lease on auto approve calls=%+v, want 1", on.approveCalls)
				}
				if on.finalStatus != model.TaskRunning || on.finalDecision != nil {
					t.Errorf("in-lease on final status=%q decision=%+v", on.finalStatus, on.finalDecision)
				}
				if len(on.audit) == 0 {
					t.Errorf("in-lease on must record structured audit")
				}

				// off：旧分级审批不变。
				if s.Action == "" {
					if len(off.cards) != 0 {
						t.Errorf("in-lease off (auto list) cards=%+v, want 0", off.cards)
					}
					if d, _ := a1DecisionOf(off); d != model.PermissionDecisionAuto {
						t.Errorf("in-lease off decision=%q, want auto", d)
					}
				} else {
					if len(off.cards) != 1 {
						t.Errorf("in-lease off cards=%d, want 1 manual card", len(off.cards))
					}
					if len(off.cards) == 1 && !reflect.DeepEqual(off.cards[0].Options, []string{"approve", "deny", "approve_session", "approve_turn"}) {
						t.Errorf("in-lease off card options=%v, want v1 four actions", off.cards[0].Options)
					}
					wantDec, wantOpt := a1WantManual(s.Action)
					if d, _ := a1DecisionOf(off); d != wantDec {
						t.Errorf("in-lease off decision=%q, want %s", d, wantDec)
					}
					if len(off.approveCalls) != 1 || off.approveCalls[0].optionID != wantOpt {
						t.Errorf("in-lease off approve calls=%+v, want option %s", off.approveCalls, wantOpt)
					}
				}
				if a1VerdictOf(off) != sandbox.InLease.String() {
					t.Errorf("in-lease off verdict=%q, want in_lease", a1VerdictOf(off))
				}
				if off.finalStatus != model.TaskRunning || off.finalDecision != nil {
					t.Errorf("in-lease off final status=%q decision=%+v", off.finalStatus, off.finalDecision)
				}
				if len(off.audit) != 0 {
					t.Errorf("off mode should not have sandbox audit channel records: %+v", off.audit)
				}

			case "out-of-lease":
				// off：免审名单自动放行，0 卡。
				if len(off.cards) != 0 {
					t.Errorf("out-of-lease off cards=%d, want 0", len(off.cards))
				}
				if d, _ := a1DecisionOf(off); d != model.PermissionDecisionAuto {
					t.Errorf("out-of-lease off decision=%q, want auto", d)
				}
				if s.OnCard {
					// on：越界写/移/fetch → 强制人工卡（批准后 Grant 扩租约）。
					expectation = "on: OutOfLease 强制人工卡 + Grant 扩租约; off: auto; audit on only"
					if len(on.cards) != 1 {
						t.Errorf("out-of-lease on cards=%d, want 1 forced manual card", len(on.cards))
					} else {
						c := on.cards[0]
						wantOpts := []string{"approve", "deny", "approve_session", "approve_turn"}
						if c.ID != "req-"+s.ID || c.Kind != model.DecisionKindApproval || c.Risk == "" || c.Summary == "" {
							t.Errorf("out-of-lease on card mismatch: %+v", c)
						}
						if !reflect.DeepEqual(c.Options, wantOpts) {
							t.Errorf("out-of-lease on card options=%v, want v1 %v", c.Options, wantOpts)
						}
					}
					if on.approveBeforeResolve != 0 || on.denyBeforeResolve != 0 {
						t.Errorf("out-of-lease on must force manual before resolve: approve=%d deny=%d",
							on.approveBeforeResolve, on.denyBeforeResolve)
					}
					wantDec, wantOpt := a1WantManual(s.Action)
					if d, _ := a1DecisionOf(on); d != wantDec {
						t.Errorf("out-of-lease on decision=%q, want %s", d, wantDec)
					}
					if len(on.approveCalls) != 1 || on.approveCalls[0].reqID != "req-"+s.ID || on.approveCalls[0].optionID != wantOpt {
						t.Errorf("out-of-lease on approve calls=%+v, want %s", on.approveCalls, wantOpt)
					}
					if a1VerdictOf(on) != sandbox.OutOfLease.String() {
						t.Errorf("out-of-lease on verdict=%q, want out_of_lease", a1VerdictOf(on))
					}
					if on.finalStatus != model.TaskRunning || on.finalDecision != nil {
						t.Errorf("out-of-lease on final status=%q decision=%+v", on.finalStatus, on.finalDecision)
					}
				} else {
					// on：读类 / shell 无写意图 → InLease 自动放行。
					expectation = "on: 读类/shell 无写意图 → in_lease 自动放行 0 卡; off: auto; audit on only"
					if len(on.cards) != 0 {
						t.Errorf("out-of-lease on (read/shell) must have 0 cards: %+v", on.cards)
					}
					if d, r := a1DecisionOf(on); d != model.PermissionDecisionAuto || r != "sandbox_in_lease" {
						t.Errorf("out-of-lease on decision=%q/%q, want auto/sandbox_in_lease", d, r)
					}
					if a1VerdictOf(on) != sandbox.InLease.String() {
						t.Errorf("out-of-lease on verdict=%q, want in_lease", a1VerdictOf(on))
					}
					if len(on.approveCalls) != 1 {
						t.Errorf("out-of-lease on auto approve calls=%+v, want 1", on.approveCalls)
					}
					if on.finalStatus != model.TaskRunning || on.finalDecision != nil {
						t.Errorf("out-of-lease on final status=%q decision=%+v", on.finalStatus, on.finalDecision)
					}
				}
				if len(on.audit) == 0 {
					t.Errorf("out-of-lease on must record structured audit")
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
			t.Logf("A1 sample=%s class=%s desc=%q expected=[%s] off_cards=%d on_cards=%d off_dec=%s on_dec=%s audit_on=%s result=PASS",
				s.ID, s.Class, s.Desc, expectation, len(off.cards), len(on.cards),
				offDec, onDec, a1AuditSummary(on.audit))
		})
	}
}

// stubOutOfLeaseSandbox 恒判 OutOfLease 且 Grant 空操作：
// 把 PermissionWire 的「越界 scoped session」逻辑与真实租约扩权解耦（扩权由 LeaseSandbox 单测覆盖）。
type stubOutOfLeaseSandbox struct{}

func (stubOutOfLeaseSandbox) Check(*model.Task, agent.PermissionRequest) sandbox.Verdict {
	return sandbox.OutOfLease
}
func (stubOutOfLeaseSandbox) Grant(*model.Task, agent.PermissionRequest, sandbox.Scope) error {
	return nil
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
		// 用恒 OutOfLease 的 stub 隔离 scoped session 逻辑（Grant 空操作，不依赖真实目录/ACL）。
		pw.SetSandbox(stubOutOfLeaseSandbox{})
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
			t.Fatalf("resolve req-tu1: %v", err)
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