package core

import (
	"fmt"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TestWirePermission_NonSandboxCodeBuddyReadonlyShellAuto 非沙箱 + 只读命令：
// CodeBuddy 归一后的 Bash/execute + RawInput.command 经只读降级为 read → decision=auto，0 人工。
func TestWirePermission_NonSandboxCodeBuddyReadonlyShellAuto(t *testing.T) {
	cmds := []string{
		"cd /repo && git status",
		"grep -n foo a.go",
		"ls -la",
		"sed -n '1,20p' a.go",
	}
	for i, cmd := range cmds {
		fa, _, _, store, taskID, pw, notifyTexts := setupPermWireAuto(t, time.Minute, []string{"read"})
		fa.emitPerm(permReqCmd(fmt.Sprintf("req-ro-%d", i), "Bash", "execute", cmd, standardOptions()))
		if got := fa.approveCount(); got != 1 {
			t.Fatalf("cmd=%q approve calls=%d, want 1 (auto)", cmd, got)
		}
		tt, _ := store.Get(taskID)
		if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
			t.Fatalf("cmd=%q must not show card: status=%q decision=%+v", cmd, tt.Status, tt.CurrentDecision)
		}
		if len(*notifyTexts) != 0 {
			t.Fatalf("cmd=%q must not notify IM: %v", cmd, *notifyTexts)
		}
		_, _, _, dec := collectM14Events(t, store, taskID)
		if len(dec) == 0 || dec[len(dec)-1].Decision != model.PermissionDecisionAuto {
			t.Fatalf("cmd=%q decision=%+v, want auto", cmd, dec)
		}
		_, _, eval, _ := collectM14Events(t, store, taskID)
		if len(eval) == 0 || eval[len(eval)-1].Unclassified || eval[len(eval)-1].ParserVersion == "" ||
			eval[len(eval)-1].ParserVersion == "unregistered" {
			t.Fatalf("cmd=%q evaluation=%+v, want classified with parser version", cmd, eval)
		}
		pw.Unwire()
	}
}

// TestWirePermission_NonSandboxCodeBuddyWriteAndTruncatedStayManual 写命令/重定向/命令替换/
// 截断 title 必须仍走人工审批。
func TestWirePermission_NonSandboxCodeBuddyWriteAndTruncatedStayManual(t *testing.T) {
	cmds := []string{
		"sed -i 's/a/b/' a.go",
		"echo hi > a.txt",
		"echo $(pwd)",
		"rm -rf tmp",
	}
	for i, cmd := range cmds {
		t.Run(cmd, func(t *testing.T) {
			fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"read"})
			fa.emitPerm(permReqCmd(fmt.Sprintf("req-wr-%d", i), "Bash", "execute", cmd, standardOptions()))
			waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
			if got := fa.approveCount(); got != 0 {
				t.Fatalf("cmd=%q approve calls=%d, want 0 (manual)", cmd, got)
			}
			pw.Unwire()
		})
	}

	// 截断 title：无 RawInput、未降级 → Unclassified → 人工。
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"read"})
	req := permReq("req-trunc", "`ls -la…`", "", standardOptions())
	fa.emitPerm(req)
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)
	if got := fa.approveCount(); got != 0 {
		t.Fatalf("truncated title approve calls=%d, want 0 (manual)", got)
	}
	_, _, eval, _ := collectM14Events(t, store, taskID)
	if len(eval) == 0 || !eval[len(eval)-1].Unclassified {
		t.Fatalf("truncated title evaluation=%+v, want unclassified", eval)
	}
	pw.Unwire()
}

// TestWirePermission_SandboxInLeaseCodeBuddyZeroManual 沙箱任务 in_lease 仍 0 人工（decision=auto）。
func TestWirePermission_SandboxInLeaseCodeBuddyZeroManual(t *testing.T) {
	fa, _, _, store, taskID, pw, notifyTexts := setupPermWireAuto(t, time.Minute, nil)
	defer pw.Unwire()
	pw.SetSandbox(&fakePermSandbox{verdict: sandbox.InLease})
	if _, err := store.Update(taskID, func(t *model.Task) bool {
		t.SandboxMode = model.SandboxModeSandbox
		return true
	}); err != nil {
		t.Fatalf("failed to mark task sandbox: %v", err)
	}
	fa.emitPerm(permReqCmd("req-sb", "Bash", "execute", "cd /repo && git status", standardOptions()))
	if got := fa.approveCount(); got != 1 {
		t.Fatalf("sandbox in-lease approve calls=%d, want 1", got)
	}
	if len(*notifyTexts) != 0 {
		t.Fatalf("sandbox in-lease must not notify: %v", *notifyTexts)
	}
	tt, _ := store.Get(taskID)
	if tt.Status == model.TaskWaitingInput || tt.CurrentDecision != nil {
		t.Fatalf("sandbox in-lease must not show card: status=%q decision=%+v", tt.Status, tt.CurrentDecision)
	}
	_, _, _, dec := collectM14Events(t, store, taskID)
	if len(dec) == 0 || dec[len(dec)-1].Decision != model.PermissionDecisionAuto ||
		dec[len(dec)-1].Reason != "sandbox_in_lease" {
		t.Fatalf("sandbox in-lease decision=%+v, want auto/sandbox_in_lease", dec)
	}
}
