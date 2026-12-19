package claude

import (
	"strings"
	"testing"
	"time"
)

func envMapLocal(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}

func TestProcChildEnv_SandboxEnvZeroInheritance(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_TEST_HOST_ONLY", "host-value")
	p := NewProc(ProcConfig{
		BaseURL: "http://127.0.0.1:18790",
		Token:   "tok",
		Env:     []string{"HOME=/private/bridge", "PATH=/bin"},
	})
	env, err := p.childEnv()
	if err != nil {
		t.Fatal(err)
	}
	m := envMapLocal(env)
	if m["HOME"] != "/private/bridge" || m["PATH"] != "/bin" {
		t.Fatalf("sandbox env not preserved: %v", m)
	}
	if _, ok := m["PIEQI_SANDBOX_TEST_HOST_ONLY"]; ok {
		t.Fatal("sandbox bridge env leaked host env")
	}
	if m["BRIDGE_HOST"] != "127.0.0.1" || m["BRIDGE_TOKEN"] != "tok" || m["BRIDGE_PORT"] != "18790" {
		t.Fatalf("bridge vars missing: %v", m)
	}
}

func TestProcChildEnv_OffKeepsHostAndMissingFailsClosed(t *testing.T) {
	t.Setenv("PIEQI_SANDBOX_TEST_HOST_ONLY", "host-value")
	p := NewProc(ProcConfig{BaseURL: "http://127.0.0.1:18790"})
	env, err := p.childEnv()
	if err != nil {
		t.Fatal(err)
	}
	m := envMapLocal(env)
	if m["PIEQI_SANDBOX_TEST_HOST_ONLY"] != "host-value" {
		t.Fatal("non-sandbox bridge env must keep os.Environ() behavior")
	}
	t.Setenv("BRIDGE_IDLE_TIMEOUT_MS", "")
	p2 := NewProc(ProcConfig{BaseURL: "http://127.0.0.1:18790", IdleTimeout: 2 * time.Second})
	env2, err := p2.childEnv()
	if err != nil {
		t.Fatal(err)
	}
	if envMapLocal(env2)["BRIDGE_IDLE_TIMEOUT_MS"] != "2000" {
		t.Fatalf("idle timeout env wrong: %v", envMapLocal(env2)["BRIDGE_IDLE_TIMEOUT_MS"])
	}
	p3 := NewProc(ProcConfig{BaseURL: "http://127.0.0.1:18790", NoInheritEnv: true})
	if _, err := p3.childEnv(); err == nil || !strings.Contains(err.Error(), "sandbox env") {
		t.Fatalf("NoInheritEnv without Env must fail-closed, err=%v", err)
	}
}
