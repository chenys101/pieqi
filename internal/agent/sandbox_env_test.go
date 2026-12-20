package agent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"pieqi/internal/config"
)

func envMapForTest(t *testing.T, env []string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			t.Fatalf("malformed env %q", kv)
		}
		m[kv[:i]] = kv[i+1:]
	}
	return m
}

func TestACPAgentBuildStartEnv_SandboxOffKeepsHostEnv(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_TEST_HOST_ONLY", "host-value")
	t.Setenv("CURSOR_API_KEY", "cursor-key")
	a := NewACPAgent(config.ACPConfig{AgentType: "cursor"}, nil)
	a.taskID = "task-1"
	env, err := a.buildStartEnv()
	if err != nil {
		t.Fatalf("off buildStartEnv: %v", err)
	}
	m := envMapForTest(t, env)
	if m["PIEQI_SANDBOX_TEST_HOST_ONLY"] != "host-value" {
		t.Fatal("non-sandbox env must keep existing os.Environ() inheritance")
	}
	if m["PIEQI_TASK_ID"] != "task-1" {
		t.Fatalf("PIEQI_TASK_ID=%q want task-1", m["PIEQI_TASK_ID"])
	}
	if m["CURSOR_API_KEY"] != "cursor-key" {
		t.Fatal("non-sandbox cursor env regression: CURSOR_API_KEY missing")
	}
}

func TestACPAgentBuildStartEnv_SandboxZeroInheritanceAndFailClosed(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_TEST_HOST_ONLY", "host-value")
	a := NewACPAgent(config.ACPConfig{AgentType: "qodercli"}, nil)
	a.taskID = "task-1"
	a.sandbox = true
	a.sandboxEnv = []string{"HOME=/private/task-1", "PATH=/bin"}
	env, err := a.buildStartEnv()
	if err != nil {
		t.Fatalf("sandbox buildStartEnv: %v", err)
	}
	if len(env) != 2 || env[0] != "HOME=/private/task-1" || env[1] != "PATH=/bin" {
		t.Fatalf("sandbox env must be exact provided env (zero inheritance), got %v", env)
	}
	m := envMapForTest(t, env)
	if _, ok := m["PIEQI_SANDBOX_TEST_HOST_ONLY"]; ok {
		t.Fatal("sandbox env leaked host env")
	}
	if _, ok := m["PIEQI_TASK_ID"]; ok {
		t.Fatal("sandbox env must not add host-derived PIEQI_TASK_ID")
	}
	a.sandboxEnv = nil
	if _, err := a.buildStartEnv(); err == nil || !strings.Contains(err.Error(), "sandbox env") {
		t.Fatalf("missing sandbox env must fail-closed, err=%v", err)
	}
}

func TestPrintAgent_SandboxSpawnUsesProvidedEnv(t *testing.T) {
	a := NewPrintAgent(PrintConfig{}, nil)
	a.spawn = func(context.Context, string, []string, string) (claudeProcess, io.WriteCloser, error) {
		return nil, nil, errors.New("legacy spawn must not be called in sandbox mode")
	}
	fp := newFakeProcess(nil)
	var captured []string
	a.spawnEnv = func(ctx context.Context, name string, args []string, dir string, env []string) (claudeProcess, io.WriteCloser, error) {
		captured = append([]string(nil), env...)
		return fp, nopWriteCloser{}, nil
	}
	sid, err := a.NewSession(context.Background(), SessionConfig{
		Cwd: t.TempDir(), Sandbox: true, SandboxEnv: []string{"HOME=/private/t2", "PATH=/bin"},
	})
	if err != nil {
		t.Fatalf("NewSession sandbox: %v", err)
	}
	go func() {
		fp.writeLines(`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"sid"}`)
		fp.finish()
	}()
	if err := a.SendPrompt(context.Background(), sid, "hi"); err != nil {
		t.Fatalf("SendPrompt sandbox: %v", err)
	}
	if len(captured) != 2 || captured[0] != "HOME=/private/t2" || captured[1] != "PATH=/bin" {
		t.Fatalf("sandbox spawn env=%v want exact provided env", captured)
	}
	if _, err := a.NewSession(context.Background(), SessionConfig{Cwd: t.TempDir(), Sandbox: true}); err == nil {
		t.Fatal("sandbox NewSession without SandboxEnv must fail-closed")
	}
}

func TestPrintAgent_NonSandboxKeepsLegacySpawn(t *testing.T) {
	a := NewPrintAgent(PrintConfig{}, nil)
	fp := newFakeProcess(nil)
	legacyCalled := false
	a.spawn = func(context.Context, string, []string, string) (claudeProcess, io.WriteCloser, error) {
		legacyCalled = true
		return fp, nopWriteCloser{}, nil
	}
	a.spawnEnv = func(context.Context, string, []string, string, []string) (claudeProcess, io.WriteCloser, error) {
		return nil, nil, errors.New("sandbox spawn must not be called when sandbox off")
	}
	sid, err := a.NewSession(context.Background(), SessionConfig{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		fp.writeLines(`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"sid"}`)
		fp.finish()
	}()
	if err := a.SendPrompt(context.Background(), sid, "hi"); err != nil {
		t.Fatal(err)
	}
	if !legacyCalled {
		t.Fatal("non-sandbox must use legacy spawn")
	}
}
