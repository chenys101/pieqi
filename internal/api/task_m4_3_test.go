package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/auth"
	"pieqi/internal/core"
	"pieqi/internal/model"
)

func enablePrintTransportForM43(t *testing.T, env *g5g6APITestEnv) {
	t.Helper()
	if _, err := env.settings.Patch(core.SettingsPatch{
		Agents: &core.AgentSelection{ClaudeTransport: agent.TransportPrint},
	}); err != nil {
		t.Fatalf("patch transport: %v", err)
	}
}

// TestAPI_M43_TaskCreationSandboxModeSnapshotAndConfigIndependence 非沙箱/沙箱任务创建时固化
// sandbox_mode_at_start，后续配置变化不改已有任务；Attempt+1 继承旧 Attempt 快照。
func TestAPI_M43_TaskCreationSandboxModeSnapshotAndConfigIndependence(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	enablePrintTransportForM43(t, env)
	admin := env.hostHeader(t, auth.HostRoleAdmin)
	work := apiTestTempDir(t)

	// 非沙箱任务创建：默认 off，不写 sandbox_mode_at_start / failure_class。
	plainBody := "{\"project_path\":" + quoteJSON(work) + ",\"prompt\":\"plain\",\"agent\":\"claude\"}"
	code, body := env.do(t, "POST", "/api/tasks", plainBody, admin)
	if code != http.StatusCreated {
		t.Fatalf("create plain status=%d body=%s", code, body)
	}
	var plain model.Task
	if err := json.Unmarshal([]byte(body), &plain); err != nil {
		t.Fatal(err)
	}
	if plain.IsSandbox() || plain.EffectiveSandboxMode() != model.SandboxModeOff || plain.FailureClass != "" {
		t.Fatalf("plain task sandbox fields wrong: mode=%q class=%q", plain.SandboxMode, plain.FailureClass)
	}

	// 沙箱任务创建：显式 sandbox_mode=sandbox，固化到 sandbox_mode_at_start。
	sbBody := "{\"project_path\":" + quoteJSON(work) + ",\"prompt\":\"sandbox\",\"agent\":\"claude\",\"sandbox_mode\":\"sandbox\"}"
	code, body = env.do(t, "POST", "/api/tasks", sbBody, admin)
	if code != http.StatusCreated {
		t.Fatalf("create sandbox status=%d body=%s", code, body)
	}
	var sb model.Task
	if err := json.Unmarshal([]byte(body), &sb); err != nil {
		t.Fatal(err)
	}
	if !sb.IsSandbox() || sb.SandboxMode != model.SandboxModeSandbox {
		t.Fatalf("sandbox task snapshot wrong: mode=%q", sb.SandboxMode)
	}

	// 后续配置变化（sandbox.enabled 翻转）不影响已创建任务的模式快照。
	env.srv.cfg.Sandbox.Enabled = false
	code, body = env.do(t, "GET", "/api/tasks/"+sb.ID, "", admin)
	if code != http.StatusOK {
		t.Fatalf("get sandbox task status=%d body=%s", code, body)
	}
	var gotSb model.Task
	if err := json.Unmarshal([]byte(body), &gotSb); err != nil {
		t.Fatal(err)
	}
	if !gotSb.IsSandbox() || gotSb.SandboxMode != model.SandboxModeSandbox {
		t.Fatalf("existing sandbox snapshot changed after config change: %q", gotSb.SandboxMode)
	}
	env.srv.cfg.Sandbox.Enabled = true
	code, body = env.do(t, "GET", "/api/tasks/"+plain.ID, "", admin)
	if code != http.StatusOK {
		t.Fatalf("get plain task status=%d body=%s", code, body)
	}
	var gotPlain model.Task
	if err := json.Unmarshal([]byte(body), &gotPlain); err != nil {
		t.Fatal(err)
	}
	if gotPlain.IsSandbox() {
		t.Fatalf("existing non-sandbox task changed after config change: %q", gotPlain.SandboxMode)
	}

	// Attempt+1 继承旧 Attempt 的 sandbox_mode_at_start，不读当前配置。
	if _, err := env.store.Update(sb.ID, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		x.Error = "sandbox init failed"
		x.FailureClass = model.FailureClassSandboxInitFailed
		return true
	}); err != nil {
		t.Fatal(err)
	}
	code, body = env.do(t, "POST", "/api/tasks/"+sb.ID+"/attempts", "{\"start\":false}", admin)
	if code != http.StatusCreated {
		t.Fatalf("inherit sandbox attempt status=%d body=%s", code, body)
	}
	var resp attemptRespDTO
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task == nil || !resp.Task.IsSandbox() || resp.Task.SandboxMode != model.SandboxModeSandbox {
		t.Fatalf("new attempt did not inherit sandbox_mode_at_start: %+v", resp.Task)
	}
	if resp.Task.FailureClass != "" {
		t.Fatalf("new attempt must not inherit failure_class: %q", resp.Task.FailureClass)
	}
}

// TestAPI_M43_SandboxDowngradeRequiresExplicitConfirmation 沙箱任务降级为 off 必须显式确认：
// 未确认 400 且不落库/不改旧 Attempt；确认后创建 off Attempt+1；继承/开启沙箱与非沙箱来源无需确认。
func TestAPI_M43_SandboxDowngradeRequiresExplicitConfirmation(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	enablePrintTransportForM43(t, env)
	admin := env.hostHeader(t, auth.HostRoleAdmin)
	work := filepath.Join(env.home, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	seedSandboxFailed := func(t *testing.T, logicalID string, sandbox bool) *model.Task {
		t.Helper()
		mode := model.SandboxModeOff
		if sandbox {
			mode = model.SandboxModeSandbox
		}
		tk, err := env.store.Create(&model.Task{
			LogicalTaskID: logicalID, Attempt: 1, Source: model.SourceHTTP, Agent: "claude",
			ProjectID: "p", ProjectPath: work, WorktreePath: work,
			Prompt: "failed", Status: model.TaskFailed, Error: "boom",
			SandboxMode: mode, FailureClass: model.FailureClassSandboxDenied,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	countAttempts := func(logicalID string) int {
		n := 0
		for _, tk := range env.store.List() {
			if tk.EffectiveLogicalTaskID() == logicalID {
				n++
			}
		}
		return n
	}

	src := seedSandboxFailed(t, "lt-downgrade-1", true)
	// 未确认：400 + 稳定 code，不新建 Attempt、不改旧 Attempt。
	for _, body := range []string{
		"{\"start\":false,\"sandbox_mode\":\"off\"}",
		"{\"start\":false,\"sandbox_enabled\":false}",
		"{\"start\":false,\"sandbox\":false}",
	} {
		code, respBody := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts", body, admin)
		if code != http.StatusBadRequest || !strings.Contains(respBody, core.AttemptCodeSandboxDowngradeUnconfirmed) {
			t.Fatalf("unconfirmed downgrade body=%s status=%d resp=%s, want 400/%s", body, code, respBody, core.AttemptCodeSandboxDowngradeUnconfirmed)
		}
	}
	if n := countAttempts("lt-downgrade-1"); n != 1 {
		t.Fatalf("unconfirmed downgrade created attempts: %d", n)
	}
	old, _ := env.store.Get(src.ID)
	if old.SupersededByTaskID != "" || old.Status != model.TaskFailed {
		t.Fatalf("source mutated on rejected downgrade: %+v", old)
	}

	// 显式确认：201 创建 off Attempt+1，不继承 failure_class。
	code, body := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts",
		"{\"start\":false,\"sandbox_mode\":\"off\",\"confirm_sandbox_downgrade\":true}", admin)
	if code != http.StatusCreated {
		t.Fatalf("confirmed downgrade status=%d body=%s", code, body)
	}
	var resp attemptRespDTO
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task == nil || resp.Task.ID == src.ID || resp.Attempt != 2 || resp.LogicalTaskID != "lt-downgrade-1" {
		t.Fatalf("downgraded attempt identity wrong: %+v", resp)
	}
	if resp.Task.SandboxMode != model.SandboxModeOff || resp.Task.IsSandbox() {
		t.Fatalf("downgraded sandbox_mode_at_start=%q want off", resp.Task.SandboxMode)
	}
	if resp.Task.FailureClass != "" {
		t.Fatalf("downgraded attempt inherited failure_class: %q", resp.Task.FailureClass)
	}
	oldAfter, _ := env.store.Get(src.ID)
	if oldAfter.Status != model.TaskFailed || oldAfter.SupersededByTaskID != resp.Task.ID {
		t.Fatalf("source after confirmed downgrade: %+v", oldAfter)
	}

	// 继承沙箱 / 显式开启沙箱不需要确认。
	inheritSrc := seedSandboxFailed(t, "lt-inherit-1", true)
	if code, body := env.do(t, "POST", "/api/tasks/"+inheritSrc.ID+"/attempts", "{\"start\":false}", admin); code != http.StatusCreated {
		t.Fatalf("inherit sandbox attempt status=%d body=%s", code, body)
	} else {
		var r attemptRespDTO
		_ = json.Unmarshal([]byte(body), &r)
		if r.Task == nil || !r.Task.IsSandbox() {
			t.Fatalf("inherit attempt lost sandbox: %+v", r.Task)
		}
	}
	sbSrc := seedSandboxFailed(t, "lt-keep-sb-1", true)
	if code, body := env.do(t, "POST", "/api/tasks/"+sbSrc.ID+"/attempts", "{\"start\":false,\"sandbox_mode\":\"sandbox\"}", admin); code != http.StatusCreated {
		t.Fatalf("explicit sandbox attempt status=%d body=%s", code, body)
	}

	// 非沙箱/旧任务（无 sandbox_mode_at_start）显式 off 无需确认。
	legacy, err := env.store.Create(&model.Task{
		Source: model.SourceHTTP, Agent: "claude",
		ProjectID: "p", ProjectPath: work, WorktreePath: work,
		Prompt: "legacy", Status: model.TaskFailed, Attempt: 1, Error: "boom",
	})
	if err != nil {
		t.Fatal(err)
	}
	code, body = env.do(t, "POST", "/api/tasks/"+legacy.ID+"/attempts", "{\"start\":false,\"sandbox_mode\":\"off\"}", admin)
	if code != http.StatusCreated {
		t.Fatalf("legacy off override status=%d body=%s", code, body)
	}
	var legacyResp attemptRespDTO
	_ = json.Unmarshal([]byte(body), &legacyResp)
	if legacyResp.Task == nil || legacyResp.Task.IsSandbox() || legacyResp.Task.FailureClass != "" {
		t.Fatalf("legacy downgrade attempt wrong: %+v", legacyResp.Task)
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
