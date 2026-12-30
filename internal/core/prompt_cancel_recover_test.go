package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// prompt cancelled 自动续跑预算：每 Attempt 限额 2，Attempt+1 重置。
func TestNotePromptCancelRecovery(t *testing.T) {
	tr := &TaskRunner{}
	for i := 1; i <= maxPromptCancelRecover; i++ {
		allowed, n := tr.notePromptCancelRecovery("t1", 1)
		if !allowed || n != i {
			t.Fatalf("recover #%d: allowed=%v n=%d", i, allowed, n)
		}
	}
	if allowed, _ := tr.notePromptCancelRecovery("t1", 1); allowed {
		t.Fatal("budget must exhaust within same attempt")
	}
	// Attempt+1 重置。
	if allowed, n := tr.notePromptCancelRecovery("t1", 2); !allowed || n != 1 {
		t.Fatalf("new attempt must reset budget: allowed=%v n=%d", allowed, n)
	}
	// 其他任务独立计。
	if allowed, _ := tr.notePromptCancelRecovery("t2", 1); !allowed {
		t.Fatal("other task must have its own budget")
	}
}

// 恢复 prompt：说明取消不是失败、带次数；沙箱任务额外带租约/依赖/自测纪律。
func TestPromptCancelRecoveryPrompt(t *testing.T) {
	sb := &model.Task{SandboxMode: model.SandboxModeSandbox}
	got := promptCancelRecoveryPrompt(sb, 1)
	for _, want := range []string{"prompt cancelled", fmt.Sprintf("1/%d", maxPromptCancelRecover), "npm install", "run-sandbox.mjs", "其他票"} {
		if !strings.Contains(got, want) {
			t.Fatalf("sandbox recovery prompt missing %q: %s", want, got)
		}
	}
	plain := promptCancelRecoveryPrompt(&model.Task{}, 2)
	if strings.Contains(plain, "run-sandbox.mjs") {
		t.Fatal("non-sandbox recovery prompt must not carry sandbox discipline")
	}
	if !strings.Contains(plain, fmt.Sprintf("2/%d", maxPromptCancelRecover)) {
		t.Fatal("recovery prompt must carry counter")
	}
}

// fakePrecheckSandbox：OutOfLease + 可注入预检结果的沙箱 backend。
type fakePrecheckSandbox struct {
	fakePermSandbox
	precheckErr error
}

func (f *fakePrecheckSandbox) PrecheckGrant(*model.Task, agent.PermissionRequest) error {
	return f.precheckErr
}

// 扩租约预检：结构性不可授权（cross_attempt_root）→ 直接 policy_deny，
// 不弹「永远批不成」的卡；预检通过 → 照常弹人工卡。
func TestWirePermission_OutOfLeaseGrantPrecheck(t *testing.T) {
	t.Run("ungrantable denies without card", func(t *testing.T) {
		fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
		defer pw.Unwire()
		pw.SetSandbox(&fakePrecheckSandbox{
			fakePermSandbox: fakePermSandbox{verdict: sandbox.OutOfLease},
			precheckErr:     errors.New("sandbox: cross_attempt_root: path intersects other attempt"),
		})

		req := permReq("req-precheck-x", "Edit", "edit", standardOptions())
		req.RawInput = json.RawMessage(`{"file_path":"D:/other-worktree/a.go"}`)
		fa.emitPerm(req)

		if fa.denyCount() != 1 || fa.approveCount() != 0 {
			t.Fatalf("deny=%d approve=%d, want deny=1 approve=0", fa.denyCount(), fa.approveCount())
		}
		tt, _ := store.Get(taskID)
		if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
			t.Fatalf("ungrantable expansion must not show card: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
		}
	})
	t.Run("grantable still shows manual card", func(t *testing.T) {
		fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit"})
		defer pw.Unwire()
		pw.SetSandbox(&fakePrecheckSandbox{
			fakePermSandbox: fakePermSandbox{verdict: sandbox.OutOfLease},
			precheckErr:     nil,
		})

		req := permReq("req-precheck-ok", "Edit", "edit", standardOptions())
		req.RawInput = json.RawMessage(`{"file_path":"D:/repo/a.go"}`)
		fa.emitPerm(req)
		waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

		tt, _ := store.Get(taskID)
		if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-precheck-ok" {
			t.Fatalf("grantable expansion must keep manual card: %+v", tt.CurrentDecision)
		}
	})
}
