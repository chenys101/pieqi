package core

import (
	"encoding/json"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TestWirePermission_UnclassifiedDefaultsManual Unclassified 默认人工（不得自动批准）。
func TestWirePermission_UnclassifiedDefaultsManual(t *testing.T) {
	fa, _, _, store, taskID, pw, _ := setupPermWireAuto(t, time.Minute, []string{"edit", "read", "other"})
	defer pw.Unwire()

	req := permReq("req-unclassified", "brand_new_tool", "edit", standardOptions())
	req.RawInput = json.RawMessage(`{"x":1}`)
	fa.emitPerm(req)
	waitForStatus(t, store, taskID, model.TaskWaitingInput, time.Second)

	if fa.approveCount() != 0 {
		t.Fatalf("approveCount=%d, want 0（Unclassified 不得自动批准）", fa.approveCount())
	}
	tt, _ := store.Get(taskID)
	if tt.CurrentDecision == nil || tt.CurrentDecision.ID != "req-unclassified" {
		t.Fatalf("decision=%+v, want req-unclassified", tt.CurrentDecision)
	}
}

// TestWirePermission_ResolverPopulatesRequest Check 在 autoApprove 之前拿到已分类请求。
func TestWirePermission_ResolverPopulatesRequest(t *testing.T) {
	fa, _, _, _, _, pw, _ := setupPermWireAuto(t, time.Minute, []string{"read"})
	defer pw.Unwire()
	sb := &fakePermSandbox{verdict: sandbox.InLease}
	pw.SetSandbox(sb)

	req := permReq("req-classified", "Bash", "execute", standardOptions())
	req.RawInput = json.RawMessage(`{"command":"git status --short"}`)
	fa.emitPerm(req)

	if sb.calls != 1 {
		t.Fatalf("Check calls=%d, want 1", sb.calls)
	}
	got := sb.lastReq
	if got.CanonicalOp != sandbox.OpShellExec {
		t.Fatalf("CanonicalOp=%q, want %q", got.CanonicalOp, sandbox.OpShellExec)
	}
	if got.ParserVersion == "" {
		t.Fatal("ParserVersion empty")
	}
	if len(got.Resources) == 0 || got.Resources[0] != "git status --short" {
		t.Fatalf("Resources=%v", got.Resources)
	}
	if got.ToolKind != "read" {
		t.Fatalf("ToolKind=%q, want read（既有只读降级语义保持）", got.ToolKind)
	}
	if fa.approveCount() != 1 {
		t.Fatalf("approveCount=%d, want 1（分类后 L0 免审仍生效）", fa.approveCount())
	}
}
