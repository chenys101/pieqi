package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func parseEnvKV(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}

func TestBuildSandboxTaskEnv_OffReturnsNil(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	store := newTestTaskStore(t)
	tr := NewTaskRunner(nil, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	work := t.TempDir()
	task := &model.Task{ID: "plain-task", WorktreePath: work}
	env, err := tr.buildSandboxTaskEnv(task)
	if err != nil || env != nil {
		t.Fatalf("non-sandbox task env=%v err=%v, want nil,nil", env, err)
	}
	if _, err := filepath.Glob(filepath.Join(dataRoot, "sandbox", "*")); err != nil {
		t.Fatal(err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dataRoot, "sandbox", "tasks", "*")); len(matches) != 0 {
		t.Fatalf("non-sandbox task must not create private dirs: %v", matches)
	}
}

func TestBuildSandboxTaskEnv_OnPrivateWhitelistAndPerTaskHome(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	t.Setenv("PIEQI_TUNNEL_CREDENTIAL", "host:tunnel:secret")
	t.Setenv("PIEQI_HOOK_TOKEN", "hook-secret")
	t.Setenv("CODEBUDDY_API_KEY", "agent-key")
	store := newTestTaskStore(t)
	tr := NewTaskRunner(nil, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)

	workA, workB := t.TempDir(), t.TempDir()
	taskA := &model.Task{ID: "sb-a", WorktreePath: workA, SandboxMode: model.SandboxModeSandbox}
	envA, err := tr.buildSandboxTaskEnv(taskA)
	if err != nil {
		t.Fatalf("build env: %v", err)
	}
	m := parseEnvKV(envA)
	homeA := m["HOME"]
	if homeA == "" || m["USERPROFILE"] != homeA || m["CLAUDE_CONFIG_DIR"] == "" || m["CODEBUDDY_CONFIG_DIR"] == "" {
		t.Fatalf("private home/config env missing: %v", m)
	}
	if !strings.HasPrefix(filepath.Clean(homeA), filepath.Clean(filepath.Join(dataRoot, "sandbox", "tasks"))) {
		t.Fatalf("HOME=%q not under dataRoot sandbox tasks", homeA)
	}
	if _, ok := m["PIEQI_TUNNEL_CREDENTIAL"]; ok {
		t.Fatal("PIEQI_TUNNEL_CREDENTIAL leaked into sandbox task env")
	}
	if _, ok := m["PIEQI_HOOK_TOKEN"]; ok {
		t.Fatal("PIEQI_HOOK_TOKEN leaked into sandbox task env")
	}
	if m["CODEBUDDY_API_KEY"] != "agent-key" {
		t.Fatal("agent credential whitelist missing in task env")
	}
	if m["GIT_CONFIG_COUNT"] != "1" || m["GIT_CONFIG_KEY_0"] != "safe.directory" ||
		!strings.EqualFold(filepath.Clean(m["GIT_CONFIG_VALUE_0"]), filepath.Clean(workA)) {
		t.Fatalf("safe.directory must be exact worktree: %q=%q", m["GIT_CONFIG_KEY_0"], m["GIT_CONFIG_VALUE_0"])
	}
	if !strings.Contains(m["GIT_CONFIG_GLOBAL"], "sandbox") || m["GIT_CONFIG_SYSTEM"] == "" {
		t.Fatalf("fixed git config env missing: %v", m)
	}

	taskB := &model.Task{ID: "sb-b", WorktreePath: workB, SandboxMode: model.SandboxModeSandbox}
	envB, err := tr.buildSandboxTaskEnv(taskB)
	if err != nil {
		t.Fatal(err)
	}
	homeB := parseEnvKV(envB)["HOME"]
	if homeB == homeA {
		t.Fatalf("tasks must have distinct private HOME: %q", homeA)
	}
}

<<<<<<< HEAD
func TestBuildSandboxTaskEnv_E2EBrowserInjected(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	store := newTestTaskStore(t)
	tr := NewTaskRunner(nil, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	work := t.TempDir()
	task := &model.Task{ID: "sb-e2e", WorktreePath: work, SandboxMode: model.SandboxModeSandbox}

	// 未接线：不注入。
	env, err := tr.buildSandboxTaskEnv(task)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parseEnvKV(env)["PIEQI_E2E_BROWSER"]; ok {
		t.Fatal("PIEQI_E2E_BROWSER must be absent without resolver")
	}

	// 接线后现取：热改下次调用即生效。
	cur := filepath.Join(dataRoot, "e2e-browser")
	tr.SetE2EBrowserPathResolver(func() string { return cur })
	env, err = tr.buildSandboxTaskEnv(task)
	if err != nil {
		t.Fatal(err)
	}
	if got := parseEnvKV(env)["PIEQI_E2E_BROWSER"]; got != cur {
		t.Fatalf("PIEQI_E2E_BROWSER=%q want %q", got, cur)
	}
	if got, want := parseEnvKV(env)["PIEQI_E2E_BIN"], filepath.Join(dataRoot, "bin", "pieqi.exe"); got != want {
		t.Fatalf("PIEQI_E2E_BIN=%q want %q", got, want)
	}
	cur = ""
	env, err = tr.buildSandboxTaskEnv(task)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parseEnvKV(env)["PIEQI_E2E_BROWSER"]; ok {
		t.Fatal("cleared setting must stop injecting PIEQI_E2E_BROWSER")
=======
// TestBuildSandboxTaskEnv_UsesInjectedHostEnvSnapshot 校验宿主 env 快照确实传给
// BuildTaskEnv：接线层注入的 USERPROFILE/LOCALAPPDATA 必须决定宿主 CodeBuddy
// projects 目录落点，而不是退回进程 os.Environ()（后者在受限身份下可能只读）。
func TestBuildSandboxTaskEnv_UsesInjectedHostEnvSnapshot(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	hostHome := filepath.Join(dataRoot, "fake-host-home")
	store := newTestTaskStore(t)
	tr := NewTaskRunner(nil, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	tr.sandboxHostEnv = []string{
		"USERPROFILE=" + hostHome,
		"LOCALAPPDATA=" + filepath.Join(hostHome, "AppData", "Local"),
	}
	task := &model.Task{ID: "sb-host-env", WorktreePath: t.TempDir(), Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox}
	if _, err := tr.buildSandboxTaskEnv(task); err != nil {
		t.Fatalf("build sandbox env with injected host env: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(hostHome, ".codebuddy", "projects", "*"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("host CodeBuddy projects dir must be created under injected host home: matches=%v err=%v", matches, err)
>>>>>>> feature/20261229/2bff5a27
	}
}

func TestEnsureACPSession_SandboxPassesFlagAndEnv(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	wt := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "proj-sb", ProjectPath: wt, WorktreePath: wt,
		Prompt: "sandbox task", Agent: "qoder", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tr.ensureACPSession(context.Background(), task, "")
	if fake.openCount() == 0 {
		t.Fatal("ensureACPSession did not call Open")
	}
	call := fake.firstOpenCall()
	if !call.sandbox {
		t.Fatal("sandbox task must pass SessionConfig.Sandbox=true")
	}
	if len(call.sandboxEnv) == 0 {
		t.Fatal("sandbox task must pass non-empty SessionConfig.SandboxEnv")
	}
	m := parseEnvKV(call.sandboxEnv)
	if m["HOME"] == "" || !strings.HasPrefix(filepath.Clean(m["HOME"]), filepath.Clean(dataRoot)) {
		t.Fatalf("SandboxEnv HOME not private under data root: %q", m["HOME"])
	}
}
