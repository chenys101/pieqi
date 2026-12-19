package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/agent/transport"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
	"pieqi/internal/sandbox/pipe"
)

func transportWiringOpts(store *TaskStore, dataRoot string, backend sandbox.ACLBackend, policy func(*model.Task) ([]sandbox.DenySpec, error)) SandboxWiringOptions {
	opts := autoLeaseWiringOpts(store, dataRoot, backend, policy)
	opts.TransportSrtWinPath = os.Args[0]
	opts.TransportUserSID = "S-1-5-21-1-2-3-1001"
	opts.TransportSandboxSID = "S-1-5-21-1-2-3-1002"
	opts.TransportHolderPID = 4242
	return opts
}

func containsPathFold(paths []string, want string) bool {
	clean := filepath.Clean(want)
	for _, p := range paths {
		if strings.EqualFold(filepath.Clean(p), clean) {
			return true
		}
	}
	return false
}

func TestSandboxTransportFactory_ConfigFromPlanDenyAndSharedRoots(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	secretDir, secretSpec := newAutoLeaseSecretDir(t)
	opts := transportWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy(secretSpec))
	sentinel := errors.New("factory-invoked")
	var captured pipe.SandboxConfig
	builderCalls := 0
	opts.NewSandboxTransportFactory = func(cfg pipe.SandboxConfig) transport.Factory {
		captured = cfg
		builderCalls++
		return func(context.Context, transport.Spec) (transport.Transport, error) {
			return nil, sentinel
		}
	}
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer rt.Close()
	task := makeAutoLeaseTask(t, store, work)
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	factory, err := rt.SandboxTransportFactory(task)
	if err != nil {
		t.Fatalf("SandboxTransportFactory: %v", err)
	}
	if builderCalls != 1 {
		t.Fatalf("builder calls=%d want 1", builderCalls)
	}
	if captured.SrtWinPath != opts.TransportSrtWinPath ||
		captured.UserSID != opts.TransportUserSID ||
		captured.SandboxSID != opts.TransportSandboxSID ||
		captured.HolderPID != opts.TransportHolderPID {
		t.Fatalf("identity/transport config mismatch: %+v", captured)
	}
	shared, err := sandbox.SharedRootsForRepo(work)
	if err != nil {
		t.Fatalf("SharedRootsForRepo: %v", err)
	}
	wantRoots := append([]string{filepath.Clean(work)}, shared...)
	if len(captured.WriteRoots) != len(wantRoots) {
		t.Fatalf("WriteRoots=%v want %v", captured.WriteRoots, wantRoots)
	}
	for _, want := range wantRoots {
		if !containsPathFold(captured.WriteRoots, want) {
			t.Fatalf("WriteRoots=%v missing %q", captured.WriteRoots, want)
		}
	}
	if len(captured.DenyReads) != 1 || !strings.EqualFold(captured.DenyReads[0], filepath.Clean(secretDir)) {
		t.Fatalf("DenyReads=%v want [%s]", captured.DenyReads, secretDir)
	}
	overlay, err := sandbox.OverlayForTask(task, sandbox.LayoutProjectRoot)
	if err != nil {
		t.Fatalf("OverlayForTask: %v", err)
	}
	if len(captured.DenyWrites) != len(overlay.DenyPaths)+1 {
		t.Fatalf("DenyWrites=%v want secret+%d overlay paths", captured.DenyWrites, len(overlay.DenyPaths))
	}
	if !containsPathFold(captured.DenyWrites, secretDir) {
		t.Fatalf("DenyWrites=%v missing secret %s", captured.DenyWrites, secretDir)
	}
	for _, p := range overlay.DenyPaths {
		if !containsPathFold(captured.DenyWrites, p) {
			t.Fatalf("DenyWrites=%v missing overlay %s", captured.DenyWrites, p)
		}
	}
	tr, err := factory(context.Background(), transport.Spec{Command: "x"})
	if !errors.Is(err, sentinel) || tr != nil {
		t.Fatalf("factory invocation tr=%v err=%v want sentinel", tr, err)
	}
}

func TestSandboxTransportFactory_FailClosedMatrix(t *testing.T) {
	work := t.TempDir()
	t.Run("nil-runtime", func(t *testing.T) {
		store, _ := newWiringTestStore(t)
		task := makeAutoLeaseTask(t, store, work)
		var rt *SandboxRuntime
		if _, err := rt.SandboxTransportFactory(task); SandboxWiringErrorCode(err) != SandboxWiringCodeRuntimeClosed {
			t.Fatalf("err=%v code=%q", err, SandboxWiringErrorCode(err))
		}
	})
	t.Run("non-sandbox-task", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := transportWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer rt.Close()
		task, err := store.Create(&model.Task{ProjectID: "p", ProjectPath: work, WorktreePath: work, Prompt: "p", Agent: agent.AgentClaude})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rt.SandboxTransportFactory(task); SandboxWiringErrorCode(err) != SandboxWiringCodeTransportUnavailable {
			t.Fatalf("err=%v code=%q", err, SandboxWiringErrorCode(err))
		}
	})
	t.Run("missing-transport-config", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := autoLeaseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer rt.Close()
		task := makeAutoLeaseTask(t, store, work)
		if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
			t.Fatalf("EnsureTaskReady: %v", err)
		}
		if _, err := rt.SandboxTransportFactory(task); SandboxWiringErrorCode(err) != SandboxWiringCodeTransportUnavailable {
			t.Fatalf("err=%v code=%q", err, SandboxWiringErrorCode(err))
		}
	})
	t.Run("invalid-transport-sid", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := transportWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
		opts.TransportSandboxSID = "not-a-sid"
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer rt.Close()
		task := makeAutoLeaseTask(t, store, work)
		if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
			t.Fatalf("EnsureTaskReady: %v", err)
		}
		if _, err := rt.SandboxTransportFactory(task); SandboxWiringErrorCode(err) != SandboxWiringCodeTransportUnavailable {
			t.Fatalf("err=%v code=%q", err, SandboxWiringErrorCode(err))
		}
	})
	t.Run("missing-plan", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := transportWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer rt.Close()
		task := makeAutoLeaseTask(t, store, work)
		if _, err := rt.SandboxTransportFactory(task); SandboxWiringErrorCode(err) != SandboxWiringCodeLeaseMissing {
			t.Fatalf("err=%v code=%q", err, SandboxWiringErrorCode(err))
		}
	})
	t.Run("closed-runtime", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := transportWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), autoLeaseTestPolicy())
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		task := makeAutoLeaseTask(t, store, work)
		if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
			t.Fatalf("EnsureTaskReady: %v", err)
		}
		if err := rt.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := rt.SandboxTransportFactory(task); SandboxWiringErrorCode(err) != SandboxWiringCodeRuntimeClosed {
			t.Fatalf("err=%v code=%q", err, SandboxWiringErrorCode(err))
		}
	})
}
