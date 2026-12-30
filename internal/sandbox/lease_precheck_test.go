package sandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// PrecheckGrant 弹卡前干跑扩租约结构性校验（2026-12-30 0d926059 事故回归）：
// 目标根属于其他 Attempt → cross_attempt_root（人工批准也授不了，不得弹卡）；
// 本票自己的目录 → nil。只读校验，不登记根、不落 ACL。
func TestPrecheckGrant_CrossAttemptRoot(t *testing.T) {
	base := t.TempDir()
	other := filepath.Join(base, "task-other-worktree")
	own := filepath.Join(base, "task-self-worktree")
	for _, d := range []string{other, own} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reg := NewAttemptRegistry()
	idOther := NewAttemptIdentity("lt-other", "task-other", 1)
	if err := reg.Activate(idOther); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(idOther, other, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	m := NewMemoryLeaseManagerWithAttempts(time.Now, reg)
	s := &LeaseSandbox{Manager: m, Enabled: true}
	task := &model.Task{ID: "task-self", LogicalTaskID: "lt-self", Attempt: 1,
		SandboxMode: model.SandboxModeSandbox, WorktreePath: own}

	// fs.write 指向其他 Attempt 的 worktree → 结构性拒绝。
	req := agent.PermissionRequest{
		ReqID:       "req-x",
		CanonicalOp: OpFSWrite,
		Resources:   []string{filepath.Join(other, "node_modules")},
	}
	err := s.PrecheckGrant(task, req)
	if err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("cross-attempt target must be precheck-rejected: err=%v code=%q", err, ReasonCode(err))
	}

	// 事故同构：shell cp 邻票 node_modules → 同样拒绝。
	shellReq := agent.PermissionRequest{
		ReqID:       "req-cp",
		CanonicalOp: OpShellExec,
		RawInput:    json.RawMessage(`{"command":"cp -r ` + filepath.ToSlash(other) + `/node_modules web/node_modules"}`),
	}
	if err := s.PrecheckGrant(task, shellReq); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("shell cp from other worktree must be precheck-rejected: err=%v", err)
	}

	// 本票自己的目录 → 可授权。
	okReq := agent.PermissionRequest{
		ReqID:       "req-ok",
		CanonicalOp: OpFSWrite,
		Resources:   []string{filepath.Join(own, "web", "out.md")},
	}
	if err := s.PrecheckGrant(task, okReq); err != nil {
		t.Fatalf("own worktree target must pass precheck: %v", err)
	}

	// 预检不得登记根（只读）：other 的归属仍是 task-other。
	owner, ok, err := reg.RootOwner(other, ResolveOptions{})
	if err != nil || !ok || owner.TaskID != "task-other" {
		t.Fatalf("precheck must not mutate registry: owner=%+v ok=%v err=%v", owner, ok, err)
	}

	// 非沙箱任务 / 未启用 → 恒 nil（不影响非沙箱审批链）。
	plain := &model.Task{ID: "task-self", WorktreePath: own}
	if err := s.PrecheckGrant(plain, req); err != nil {
		t.Fatalf("non-sandbox task must skip precheck: %v", err)
	}
}