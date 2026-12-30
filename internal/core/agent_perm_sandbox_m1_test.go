package core

import (
	"encoding/json"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

type fakePermSandbox struct {
	verdict sandbox.Verdict
	calls   int
	lastReq agent.PermissionRequest
}

func (f *fakePermSandbox) Check(_ *model.Task, req agent.PermissionRequest) sandbox.Verdict {
	f.calls++
	f.lastReq = req
	return f.verdict
}
func (f *fakePermSandbox) Grant(*model.Task, agent.PermissionRequest, sandbox.Scope) error {
	return nil
}

// TestWirePermission_ForbiddenRejectedBothModes Forbidden 两模式都直接拒、不产生卡。
func TestWirePermission_ForbiddenRejectedBothModes(t *testing.T) {
	modes := []struct {
		name string
		set  func(*PermissionWire)
	}{
		{"non-sandbox", func(pw *PermissionWire) { pw.SetSandbox(nil) }},
		{"sandbox", func(pw *PermissionWire) { pw.SetSandbox(&fakePermSandbox{verdict: sandbox.InLease}) }},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			fa, _, sub, store, taskID, pw, notifyTexts := setupPermWire(t, time.Minute)
			defer pw.Unwire()
			mode.set(pw)

			req := permReq("req-forbid", "Bash", "execute", standardOptions())
			req.RawInput = json.RawMessage(`{"command":"curl -X PATCH http://127.0.0.1:3000/api/settings -d {}"}`)
			fa.emitPerm(req)

			if fa.denyCount() != 1 {
				t.Fatalf("denyCount=%d, want 1（Forbidden 直接拒）", fa.denyCount())
			}
			if fa.approveCount() != 0 {
				t.Fatalf("approveCount=%d, want 0", fa.approveCount())
			}
			tt, _ := store.Get(taskID)
			if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
				t.Fatalf("Forbidden must not show card: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
			}
			if len(*notifyTexts) != 0 {
				t.Fatalf("Forbidden must not notify IM: %v", *notifyTexts)
			}
			for _, ev := range drainEvents(sub, 80*time.Millisecond) {
				if ev.Type == "task_updated" && ev.Task != nil && ev.Task.Status == model.TaskWaitingInput {
					t.Errorf("unexpected waiting_input event: %+v", ev)
				}
			}
		})
	}
}

// TestWirePermission_ForbiddenAlwaysRunsInLegacyChain 旧链路回退开关不得关闭 Forbidden。
func TestWirePermission_ForbiddenAlwaysRunsInLegacyChain(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWire(t, time.Minute)
	defer pw.Unwire()
	pw.SetLegacyPermissionChain(true)

	req := permReq("req-legacy-forbid", "Bash", "execute", standardOptions())
	req.RawInput = json.RawMessage(`{"command":"curl -s http://127.0.0.1:3000/api/admin/restart"}`)
	fa.emitPerm(req)

	if fa.denyCount() != 1 || fa.approveCount() != 0 {
		t.Fatalf("deny=%d approve=%d, want deny=1 approve=0", fa.denyCount(), fa.approveCount())
	}
	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
		t.Fatalf("legacy chain must still reject Forbidden without card: %+v", tt)
	}
}

// TestWirePermission_LeaseCheckBeforeAutoApprove Check 必须在 autoApprove 之前。
func TestWirePermission_LeaseCheckBeforeAutoApprove(t *testing.T) {
	t.Run("sandbox forbidden blocks autoApprove", func(t *testing.T) {
		fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
		defer pw.Unwire()
		sb := &fakePermSandbox{verdict: sandbox.Forbidden}
		pw.SetSandbox(sb)

		req := permReq("req-lease-f", "Edit", "edit", standardOptions())
		req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
		fa.emitPerm(req)

		if sb.calls != 1 {
			t.Fatalf("Check calls=%d, want 1", sb.calls)
		}
		if fa.approveCount() != 0 || fa.denyCount() != 1 {
			t.Fatalf("approve=%d deny=%d, want approve=0 deny=1", fa.approveCount(), fa.denyCount())
		}
		tt, _ := store.Get(taskID)
		if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
			t.Fatalf("sandbox forbidden must not show card: %+v", tt)
		}
	})
	t.Run("out of lease forces manual card", func(t *testing.T) {
		fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
		defer pw.Unwire()
		pw.SetSandbox(&fakePermSandbox{verdict: sandbox.OutOfLease})

		req := permReq("req-lease-o", "Edit", "edit", standardOptions())
		req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
		fa.emitPerm(req)
		waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

		if fa.approveCount() != 0 {
			t.Fatalf("approveCount=%d, want 0（OutOfLease 强制人工卡）", fa.approveCount())
		}
		tt, _ := store.Get(taskID)
		if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-lease-o" {
			t.Fatalf("decision=%+v, want req-lease-o", tt.CurrentDecision)
		}
	})
}

// TestWirePermission_SandboxBrowserE2EForbidden 沙箱里的浏览器 e2e 命令直接 policy_deny、
// 不弹卡、不置 waiting_input；同一命令在非沙箱任务不受影响（宿主侧隔离实例通道可用）。
func TestWirePermission_SandboxBrowserE2EForbidden(t *testing.T) {
	req := permReq("req-e2e", "Bash", "execute", standardOptions())
	req.RawInput = json.RawMessage(`{"command":"node web/e2e/employees-memory.spec.mjs"}`)

	for _, sandboxMode := range []bool{true, false} {
		name := "non-sandbox"
		if sandboxMode {
			name = "sandbox"
		}
		t.Run(name, func(t *testing.T) {
			fa, _, sub, store, taskID, pw, notifyTexts := setupPermWire(t, time.Minute)
			defer pw.Unwire()
			pw.SetSandbox(&fakePermSandbox{verdict: sandbox.InLease})
			if sandboxMode {
				if _, err := store.Update(taskID, func(x *model.Task) bool {
					x.SandboxMode = model.SandboxModeSandbox
					return true
				}); err != nil {
					t.Fatal(err)
				}
			}
			fa.emitPerm(req)
			tt, _ := store.Get(taskID)
			if sandboxMode {
				if fa.denyCount() != 0 || fa.approveCount() != 1 {
					t.Fatalf("sandbox deny=%d approve=%d, want deny=0 approve=1 (reject option)", fa.denyCount(), fa.approveCount())
				}
				if calls := fa.approveCalls; len(calls) != 1 || calls[0].optionID != "o3" {
					t.Fatalf("approveCalls=%+v, want reject_once(o3)", calls)
				}
				if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
					t.Fatalf("browser e2e in sandbox must not show card: %+v", tt)
				}
				if len(*notifyTexts) != 0 {
					t.Fatalf("must not notify IM: %v", *notifyTexts)
				}
				for _, ev := range drainEvents(sub, 80*time.Millisecond) {
					if ev.Type == "task_updated" && ev.Task != nil && ev.Task.Status == model.TaskWaitingInput {
						t.Errorf("unexpected waiting_input event: %+v", ev)
					}
				}
			} else {
				// 非沙箱任务走原有 L0/L1 名单，不因本规则被 policy_deny。
				if fa.denyCount() != 0 {
					t.Fatalf("non-sandbox denyCount=%d, want 0", fa.denyCount())
				}
			}
		})
	}
}
