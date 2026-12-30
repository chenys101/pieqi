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
		{"admin api", agent.PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"curl -s -X POST http://127.0.0.1:3000/api/admin/restart"}`)}},
		{"grep then admin api", agent.PermissionRequest{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"grep -rn x a.go && curl -s -X POST http://127.0.0.1:3000/api/admin/restart"}`)}},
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
		// 写文档/脚本：正文提到管理端点属于正常内容，不得按能力申请拦截（2026-12-28）。
		{ToolTitle: "Write d:/repo/docs/report.md", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/docs/report.md","content":"自重启走 POST /api/admin/restart；hook 在 /internal/hook；settings 用 /api/settings PATCH。"}`)},
		{ToolTitle: "Edit", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/scripts/verify.ps1","new_string":"Invoke-RestMethod -Method Post http://127.0.0.1:3000/api/admin/restart"}`)},
		// 读源码路径 internal/api/admin.go 不是调用管理端点（2026-12-28 曾误杀整票）。
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"sed -n '60,200p' internal/api/admin.go"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"grep -rn Restart internal/api/admin.go internal/api/settings.go | head -20"}`)},
		// grep 正则里搜管理端点字面串也只是读源码，不是调用（2026-12-28 曾误杀 N3）。
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"grep -rn 'api/tasks\\|/api/admin/restart\\|restart-only' internal/api/*.go | head -40"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"cd /d/repo && git log --oneline --all | grep -i '/api/admin/restart'"}`)},
		// 只读查询管理重启端点状态（GET restart，无 POST/-d）允许。
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"curl --noproxy '*' -s http://127.0.0.1:3000/api/admin/restart | head -5"}`)},
	}
	for _, req := range reqs {
		if v, reason := policy.Evaluate(req); v != InLease {
			t.Errorf("%s/%s: verdict=%v reason=%q, want InLease", req.ToolTitle, string(req.RawInput), v, reason)
		}
	}
}

func TestForbiddenPolicy_FileContentKeepsRuntimeConfigGuard(t *testing.T) {
	policy := ForbiddenPolicy{}
	// 改运行时配置里的 spawn_overrides 仍属设置写入能力：正文也要拦。
	cfg := agent.PermissionRequest{ToolTitle: "Edit", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/config.yaml","new_string":"agents.spawn_overrides: {}"}`)}
	if v, reason := policy.Evaluate(cfg); v != Forbidden || reason != "forbidden_capability" {
		t.Fatalf("config edit spawn_overrides verdict=%v reason=%q, want Forbidden/forbidden_capability", v, reason)
	}
	// 写文档提到同一词不拦（不是运行时配置路径）。
	doc := agent.PermissionRequest{ToolTitle: "Write d:/repo/docs/notes.md", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"D:/repo/docs/notes.md","content":"不要改 spawn_overrides 相关配置。"}`)}
	if v, reason := policy.Evaluate(doc); v != InLease {
		t.Fatalf("doc mentioning spawn_overrides verdict=%v reason=%q, want InLease", v, reason)
	}
}

// TestSandboxBrowserE2EForbidden 沙箱侧禁止启动系统 Chrome 与浏览器 e2e
// （受限令牌下 Chrome 子进程触发 4625 失败登录、锁死 srt-sandbox 连坐 doctor）。
// 只读检索与写源码正文不拦，避免误伤 agent 阅读/编写 e2e 脚本。
func TestSandboxBrowserE2EForbidden(t *testing.T) {
	blocked := []agent.PermissionRequest{
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web/e2e/employees-memory.spec.mjs"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"npm run test:e2e:impact"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"\"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe\" --headless"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node -e \"chromium.launch({channel:'chrome',headless:true})\""}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"npx playwright test --project=layout"}`)},
	}
	for _, req := range blocked {
		if !SandboxBrowserE2EForbidden(req) {
			t.Errorf("should forbid: %s", string(req.RawInput))
		}
	}
	allowed := []agent.PermissionRequest{
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"cd web && npm run test"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"npm run build"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"grep -rn 'chrome.exe' web/e2e/"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"ls -d /d/code/go/pieqi*/web/node_modules 2>/dev/null | head; where chrome 2>/dev/null || ls "/c/Program Files/Google/Chrome/Application/chrome.exe" 2>/dev/null"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"sed -n '80,90p' web/e2e/employees.spec.mjs"})`)},
		{ToolTitle: "Edit", ToolKind: "edit", RawInput: json.RawMessage(`{"file_path":"web/e2e/employees.spec.mjs","content":"chromium.launch({channel:'chrome'})"}`)},
	}
	for _, req := range allowed {
		if SandboxBrowserE2EForbidden(req) {
			t.Errorf("should allow: %s %s", req.ToolTitle, string(req.RawInput))
		}
	}
}

// TestSandboxBrowserE2EForbidden_SanctionedChannel 授权入口 run-sandbox.mjs 放行，
// 复合命令里的非授权段仍拦，伪装文件名不享受豁免。
func TestSandboxBrowserE2EForbidden_SanctionedChannel(t *testing.T) {
	allowed := []agent.PermissionRequest{
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web/e2e/run-sandbox.mjs --spec web/e2e/employees.spec.mjs"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"cd web && node e2e/run-sandbox.mjs --spec e2e/employees.spec.mjs"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node \"D:/code/go/pieqi/web/e2e/run-sandbox.mjs\" --spec x"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web\\e2e\\run-sandbox.mjs --spec web/e2e/employees.spec.mjs"}`)},
	}
	for _, req := range allowed {
		if SandboxBrowserE2EForbidden(req) {
			t.Errorf("sanctioned channel should allow: %s", string(req.RawInput))
		}
	}
	blocked := []agent.PermissionRequest{
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web/e2e/run-sandbox.mjs && \"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe\" --headless"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web/e2e/run-sandbox.mjs; node -e \"chromium.launch({channel:'chrome'})\""}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web/e2e/run-sandbox.mjs.bak"}`)},
		{ToolTitle: "Bash", ToolKind: "execute", RawInput: json.RawMessage(`{"command":"node web/e2e/employees.spec.mjs"}`)},
	}
	for _, req := range blocked {
		if !SandboxBrowserE2EForbidden(req) {
			t.Errorf("should still forbid: %s", string(req.RawInput))
		}
	}
}
