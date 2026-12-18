package agent

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"pieqi/internal/agent/transport"
	"pieqi/internal/config"
)

var errSeamFactoryBoom = errors.New("seam factory boom")

func funcPointer(f transport.Factory) uintptr {
	return reflect.ValueOf(f).Pointer()
}

func TestNewACPAgent_DefaultTransportFactoryIsLocal(t *testing.T) {
	a := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil)
	if a.transportFactory == nil {
		t.Fatal("default transportFactory is nil")
	}
	if funcPointer(a.transportFactory) != funcPointer(transport.LocalFactory) {
		t.Fatal("default transportFactory is not transport.LocalFactory")
	}
	// 显式传 nil 仍回退 local。
	b := NewACPAgent(config.ACPConfig{AgentType: "claude-code"}, nil, nil)
	if funcPointer(b.transportFactory) != funcPointer(transport.LocalFactory) {
		t.Fatal("nil factory argument must fall back to transport.LocalFactory")
	}
}

func TestNewACPAgent_FactoryCalledWithTaskIdentity(t *testing.T) {
	var got transport.Spec
	called := 0
	factory := func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		called++
		got = spec
		return nil, errSeamFactoryBoom
	}
	a := NewACPAgent(config.ACPConfig{
		AgentType:    "fake-acp",
		SpawnCommand: []string{"fake-acp", "--acp"},
		InitTimeout:  2 * time.Second,
	}, nil, factory)

	cwd := t.TempDir()
	_, err := a.NewSession(context.Background(), SessionConfig{
		Cwd: cwd, TaskID: "task-42", Attempt: 3,
	})
	if !errors.Is(err, errSeamFactoryBoom) {
		t.Fatalf("NewSession err=%v, want factory boom", err)
	}
	if called != 1 {
		t.Fatalf("factory called %d times, want 1", called)
	}
	if got.Command != a.BinPath() {
		t.Fatalf("spec.Command=%q want %q", got.Command, a.BinPath())
	}
	if len(got.Args) != 1 || got.Args[0] != "--acp" {
		t.Fatalf("spec.Args=%v want [--acp]", got.Args)
	}
	if got.Dir != cwd {
		t.Fatalf("spec.Dir=%q want %q", got.Dir, cwd)
	}
	if len(got.Env) == 0 {
		t.Fatal("spec.Env is empty; non-sandbox should carry host env")
	}
	if got.TaskID != "task-42" {
		t.Fatalf("spec.TaskID=%q want task-42", got.TaskID)
	}
	if got.Attempt != 3 {
		t.Fatalf("spec.Attempt=%d want 3", got.Attempt)
	}
	if got.Stderr == nil {
		t.Fatal("spec.Stderr is nil; stderr line collector must be wired")
	}

	// Attempt 0/缺省按 1 处理。
	var gotDefault transport.Spec
	factoryDefault := func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		gotDefault = spec
		return nil, errSeamFactoryBoom
	}
	b := NewACPAgent(config.ACPConfig{AgentType: "fake-acp", SpawnCommand: []string{"fake-acp"}}, nil, factoryDefault)
	_, _ = b.NewSession(context.Background(), SessionConfig{Cwd: cwd})
	if gotDefault.Attempt != 1 {
		t.Fatalf("default Attempt=%d want 1", gotDefault.Attempt)
	}
}

func TestManagerConfig_TransportFactoryUsed(t *testing.T) {
	called := 0
	factory := func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		called++
		return nil, errSeamFactoryBoom
	}
	m := NewAgentManager(ManagerConfig{
		UseACP:           true,
		ACPConfig:        config.ACPConfig{AgentType: "fake-acp", SpawnCommand: []string{"fake-acp"}, InitTimeout: 2 * time.Second},
		TransportFactory: factory,
	}, nil)

	adapter, fellBack, err := m.Open(context.Background(), "task-1", "proj-1", SessionConfig{Cwd: t.TempDir()})
	if called != 1 {
		t.Fatalf("factory called %d times, want 1 (ManagerConfig.TransportFactory must reach ACPAgent)", called)
	}
	// 非沙箱主路径失败允许既有 print 回退；工厂被调用本身即证明 seam 生效。
	if err == nil {
		if !fellBack {
			t.Fatalf("non-sandbox primary failure did not set fellBack; adapter=%T", adapter)
		}
		_ = adapter.Close(context.Background())
		_ = m.Close("task-1")
	} else if !errors.Is(err, errSeamFactoryBoom) {
		t.Fatalf("Open err=%v, want factory boom or print fallback", err)
	}
}

func TestManager_SandboxFailureFailsClosedNoFallback(t *testing.T) {
	factory := func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		return nil, errSeamFactoryBoom
	}
	m := NewAgentManager(ManagerConfig{
		UseACP:           true,
		ACPConfig:        config.ACPConfig{AgentType: "fake-acp", SpawnCommand: []string{"fake-acp"}, InitTimeout: 2 * time.Second},
		TransportFactory: factory,
	}, nil)

	adapter, fellBack, err := m.Open(context.Background(), "task-sb", "proj-1", SessionConfig{
		Cwd:        t.TempDir(),
		Sandbox:    true,
		SandboxEnv: []string{"SystemRoot=C:/Windows"},
		Attempt:    2,
	})
	if err == nil {
		t.Fatal("sandbox Open succeeded after transport factory failure, want fail-closed error")
	}
	if !errors.Is(err, errSeamFactoryBoom) {
		t.Fatalf("sandbox Open err=%v, want factory boom (must not be replaced by fallback error)", err)
	}
	if adapter != nil || fellBack {
		t.Fatalf("sandbox Open fell back: adapter=%v fellBack=%v", adapter, fellBack)
	}
	if len(m.sessions) != 0 {
		t.Fatalf("sessions registered after failed sandbox Open: %d", len(m.sessions))
	}
}

func TestSessionBackedAdapter_PropagatesAttemptAndFactory(t *testing.T) {
	factory := func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		return nil, errSeamFactoryBoom
	}
	var got OpenParams
	adapter := newSessionBackedAdapter("qoder", func(ctx context.Context, p OpenParams) (AgentSession, error) {
		got = p
		return nil, errSeamFactoryBoom
	})
	adapter.transportFactory = factory

	_, err := adapter.NewSession(context.Background(), SessionConfig{
		Cwd: t.TempDir(), TaskID: "task-9", Attempt: 4,
	})
	if !errors.Is(err, errSeamFactoryBoom) {
		t.Fatalf("NewSession err=%v, want open boom", err)
	}
	if got.Attempt != 4 {
		t.Fatalf("OpenParams.Attempt=%d want 4", got.Attempt)
	}
	if got.TransportFactory == nil || funcPointer(got.TransportFactory) != funcPointer(factory) {
		t.Fatal("OpenParams.TransportFactory not propagated")
	}
	if got.TaskID != "task-9" {
		t.Fatalf("OpenParams.TaskID=%q want task-9", got.TaskID)
	}
}

func TestSessionManagers_WireTransportFactory(t *testing.T) {
	factory := func(ctx context.Context, spec transport.Spec) (transport.Transport, error) {
		return nil, errSeamFactoryBoom
	}
	m := NewAgentSessionManager("claude", ManagerConfig{TransportFactory: factory}, nil)
	att, _, err := m.primary()
	if err != nil {
		t.Fatalf("primary: %v", err)
	}
	sba, ok := att.(*sessionBackedAdapter)
	if !ok {
		t.Fatalf("primary adapter type=%T, want *sessionBackedAdapter", att)
	}
	if sba.transportFactory == nil || funcPointer(sba.transportFactory) != funcPointer(factory) {
		t.Fatal("NewAgentSessionManager did not propagate TransportFactory")
	}

	multi := NewMultiAgentSessionManager([]string{"claude", "qoder"}, "claude", ManagerConfig{TransportFactory: factory}, nil)
	multi.mu.Lock()
	f := multi.agentFactories["qoder"]
	multi.mu.Unlock()
	if f == nil {
		t.Fatal("multi-agent manager missing qoder factory")
	}
	att2, _, err := f()
	if err != nil {
		t.Fatalf("qoder factory: %v", err)
	}
	sba2, ok := att2.(*sessionBackedAdapter)
	if !ok {
		t.Fatalf("qoder adapter type=%T, want *sessionBackedAdapter", att2)
	}
	if sba2.transportFactory == nil || funcPointer(sba2.transportFactory) != funcPointer(factory) {
		t.Fatal("SetAvailableAgents did not propagate TransportFactory")
	}
}
