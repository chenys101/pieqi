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

func TestSandboxLeaseWriteRoots_OptionBStateDirsManagedAndTransport(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	_, secretSpec := newAutoLeaseSecretDir(t)
	backend := sandbox.NewFakeACLBackend()
	opts := transportWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(secretSpec))
	opts.LeaseWriteRoots = func(task *model.Task) ([]string, error) {
		state, err := sandbox.TaskStateWriteRoots(dataRoot, task.ID, task.EffectiveAttempt())
		if err != nil {
			return nil, err
		}
		roots := []string{task.WorktreePath}
		roots = append(roots, state...)
		return roots, nil
	}
	var captured pipe.SandboxConfig
	opts.NewSandboxTransportFactory = func(cfg pipe.SandboxConfig) transport.Factory {
		captured = cfg
		return func(context.Context, transport.Spec) (transport.Transport, error) {
			return nil, errors.New("stop")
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
	state, err := sandbox.TaskStateWriteRoots(dataRoot, task.ID, task.EffectiveAttempt())
	if err != nil || len(state) != 2 {
		t.Fatalf("state roots=%v err=%v", state, err)
	}
	wantRoots := []string{filepath.Clean(work), state[0], state[1]}
	for _, r := range wantRoots {
		st, serr := os.Stat(r)
		if serr != nil || !st.IsDir() {
			t.Fatalf("write root not host-precreated dir: %s (%v)", r, serr)
		}
	}
	plan, err := rt.PlanForTask(task)
	if err != nil {
		t.Fatalf("PlanForTask: %v", err)
	}
	if len(plan.Grants) != 3*len(wantRoots)+1 {
		t.Fatalf("plan grants=%d want %d (roots=%v + private read)", len(plan.Grants), 3*len(wantRoots)+1, wantRoots)
	}
	readGrants := 0
	for _, g := range plan.Grants {
		if g.Operation == sandbox.OperationRead {
			readGrants++
			if !sameTestPath(g.Resource.Value, sandbox.TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())) {
				t.Fatalf("read grant path=%q want private root", g.Resource.Value)
			}
		}
	}
	if readGrants != 1 {
		t.Fatalf("read grants=%d want 1: %+v", readGrants, plan.Grants)
	}
	for _, want := range wantRoots {
		found := false
		for _, g := range plan.Grants {
			if g.Operation == sandbox.OperationWrite && strings.EqualFold(filepath.Clean(g.Resource.Value), filepath.Clean(want)) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("plan missing write grant for %s: %+v", want, plan.Grants)
		}
	}
	if _, err := rt.SandboxTransportFactory(task); err != nil {
		t.Fatalf("SandboxTransportFactory: %v", err)
	}
	if len(captured.WriteRoots) != len(wantRoots) {
		t.Fatalf("transport WriteRoots=%v want %v", captured.WriteRoots, wantRoots)
	}
	for _, want := range wantRoots {
		if !containsPathFold(captured.WriteRoots, want) {
			t.Fatalf("transport WriteRoots=%v missing %s", captured.WriteRoots, want)
		}
	}
	// 只读配置副本绝不进入写根（最小写面）。
	privateRoot := filepath.Dir(filepath.Dir(filepath.Dir(state[0]))) // <privateRoot> from .../home/.codebuddy/projects
	for _, r := range captured.WriteRoots {
		clean := filepath.Clean(r)
		if strings.EqualFold(clean, filepath.Clean(privateRoot)) || strings.EqualFold(clean, filepath.Join(privateRoot, "home", ".codebuddy")) {
			t.Fatalf("transport write root too broad: %s", r)
		}
		for _, forbidden := range []string{"models.json", "settings.json", "auth"} {
			if strings.Contains(strings.ToLower(clean), strings.ToLower(forbidden)) {
				t.Fatalf("transport write root includes readonly path %q: %s", forbidden, r)
			}
		}
	}
	// 销毁时多写根租约/ACL 一并回收（不能只回收 worktree）。
	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("CleanupTask: %v", err)
	}
	if rt.HasTaskResources(task) {
		t.Fatal("task resources still present after cleanup")
	}
	revoked := map[string]bool{}
	for _, c := range backend.Calls() {
		if c.Op == sandbox.ACLOpRevokeWrite {
			revoked[strings.ToLower(filepath.Clean(c.Path))] = true
		}
	}
	for _, want := range wantRoots {
		if !revoked[strings.ToLower(filepath.Clean(want))] {
			t.Fatalf("cleanup did not revoke state/work write root %s; revoked=%v", want, revoked)
		}
	}
}
