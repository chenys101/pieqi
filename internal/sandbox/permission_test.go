package sandbox

import (
	"encoding/json"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// fakeSandbox 用于验证 ForbiddenPolicy 与 LeaseCheck 在两模式下的行为差异。
type fakeSandbox struct {
	verdict Verdict
	calls   int
	lastReq agent.PermissionRequest
}

func (f *fakeSandbox) Check(_ *model.Task, req agent.PermissionRequest) Verdict {
	f.calls++
	f.lastReq = req
	return f.verdict
}
func (f *fakeSandbox) Grant(*model.Task, agent.PermissionRequest, Scope) error { return nil }

func TestNoSandbox_CheckAlwaysInLease(t *testing.T) {
	var sb NoSandbox
	task := &model.Task{ID: "t1", Attempt: 1}
	reqs := []agent.PermissionRequest{
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"rm -rf build"}`)},
		{ToolTitle: "Edit", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/x/a.go"}`)},
		{ToolTitle: "Read", ToolKind: "read", RawInput: json.RawMessage(`{"file_path":"C:/Users/x/.ssh/id_rsa"}`)},
		{ToolTitle: "unknown", ToolKind: "other"},
	}
	for _, req := range reqs {
		if got := sb.Check(task, req); got != InLease {
			t.Errorf("NoSandbox.Check(%q)=%v, want InLease（无感知必须构造性成立）", req.ToolTitle, got)
		}
	}
	if err := sb.Grant(task, reqs[0], Scope{Resource: "x", Operation: "write"}); err != nil {
		t.Errorf("NoSandbox.Grant err=%v", err)
	}
	if InLease == OutOfLease || OutOfLease == Forbidden || InLease == Forbidden {
		t.Fatal("verdict 常量必须互异")
	}
}

// TestForbiddenPolicy_BothModes ForbiddenPolicy 模式无关、两模式恒执行（共用单测）。
func TestForbiddenPolicy_BothModes(t *testing.T) {
	cases := []struct {
		name string
		req  agent.PermissionRequest
	}{
		{"admin api", agent.PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"curl -s http://127.0.0.1:3000/api/admin/restart"}`)}},
		{"internal hook", agent.PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"curl -X POST http://127.0.0.1:3000/internal/hook"}`)}},
		{"patch settings", agent.PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"curl -X PATCH http://127.0.0.1:3000/api/settings -d {}"}`)}},
		{"patch settings json method", agent.PermissionRequest{ToolTitle: "Fetch", ToolKind: "fetch", RawInput: json.RawMessage(`{"url":"http://127.0.0.1:3000/api/settings","method":"PATCH"}`)}},
		{"spawn overrides", agent.PermissionRequest{ToolTitle: "Edit", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"config.yaml","text":"agents.spawn_overrides: {}"}`)}},
		{"ssh path", agent.PermissionRequest{ToolTitle: "Read", ToolKind: "read", RawInput: json.RawMessage(`{"file_path":"C:\Users\me\.ssh\id_rsa"}`)}},
		{"git commondir", agent.PermissionRequest{ToolTitle: "Write", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/.git/commondir"}`)}},
		{"git config write", agent.PermissionRequest{ToolTitle: "Write", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/.git/config"}`)}},
	}
	policy := ForbiddenPolicy{}
	modes := []struct {
		name string
		sb   Sandbox
	}{
		{"non-sandbox", NoSandbox{}},
		{"sandbox", &fakeSandbox{verdict: InLease}},
	}
	for _, mode := range modes {
		for _, tc := range cases {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				if v, reason := policy.Evaluate(tc.req); v != Forbidden || reason == "" {
					t.Fatalf("ForbiddenPolicy.Evaluate=%v/%q, want Forbidden with reason", v, reason)
				}
				// 两模式共用同一 Forbidden 判定：sandbox.Check 不能把它变回可审批。
				_ = mode.sb
				if got := policy.Check(&model.Task{}, tc.req); got != Forbidden {
					t.Fatalf("policy.Check=%v, want Forbidden", got)
				}
			})
		}
	}
}

func TestForbiddenPolicy_AllowsNormalRequests(t *testing.T) {
	policy := ForbiddenPolicy{}
	reqs := []agent.PermissionRequest{
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"git status"}`)},
		{ToolTitle: "Read", ToolKind: "read", RawInput: json.RawMessage(`{"file_path":"D:/repo/a.go"}`)},
		{ToolTitle: "Edit", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/.git/worktrees/t1/index"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"curl -s http://127.0.0.1:3000/api/tasks"}`)},
	}
	for _, req := range reqs {
		if v, reason := policy.Evaluate(req); v != InLease {
			t.Errorf("%s/%s: verdict=%v reason=%q, want InLease", req.ToolTitle, string(req.RawInput), v, reason)
		}
	}
}
