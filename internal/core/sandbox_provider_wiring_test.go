package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

type wiringACLCall struct {
	args  []string
	stdin string
}

func (c wiringACLCall) joined() string { return strings.Join(c.args, " ") }

type wiringFakeACLRunner struct {
	mu    sync.Mutex
	calls []wiringACLCall
}

func (r *wiringFakeACLRunner) Run(_ context.Context, _ string, args []string, stdin string, _ []string) (string, string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, wiringACLCall{args: append([]string(nil), args...), stdin: stdin})
	r.mu.Unlock()
	if len(args) >= 2 && args[0] == "acl" {
		switch args[1] {
		case "revoke":
			return "[]", "", nil
		case "forget":
			path := ""
			for i, a := range args {
				if a == "--json" && i+1 < len(args) {
					path = args[i+1]
				}
			}
			if path == "" && len(args) > 0 {
				path = args[len(args)-1]
			}
			b, _ := json.Marshal([]map[string]string{{"path": path, "status": "removed"}})
			return string(b), "", nil
		}
	}
	return "", "", nil
}

func (r *wiringFakeACLRunner) Calls() []wiringACLCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]wiringACLCall(nil), r.calls...)
}

func TestSandboxWiring_FactoriesConstructRealProviderAndACL(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	tmp := t.TempDir()
	helperExe := filepath.Join(tmp, "pieqi-helper.exe")
	if err := os.WriteFile(helperExe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	aclRunner := &wiringFakeACLRunner{}
	aclCalls := 0
	opts := baseWiringOpts(store, dataRoot, nil, wiringFakeProbes(nil))
	opts.ACLBackendFactory = func() (sandbox.ACLBackend, error) {
		aclCalls++
		return sandbox.NewSrtWinACLBackend(`C:\fakepath\srt-win.exe`, "4242", "S-1-5-21-1-2-3-1001", aclRunner), nil
	}
	opts.Provider = nil
	opts.HelperExe = helperExe
	opts.HelperArgs = []string{"fs-helper"}
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	if aclCalls != 1 {
		t.Fatalf("ACLBackendFactory calls=%d want 1", aclCalls)
	}
	if _, ok := rt.apply.Backend.(*sandbox.SrtWinACLBackend); !ok {
		t.Fatalf("apply backend=%T want *sandbox.SrtWinACLBackend", rt.apply.Backend)
	}
	if _, ok := rt.secrets.Backend.(*sandbox.SrtWinACLBackend); !ok {
		t.Fatalf("secrets backend=%T want *sandbox.SrtWinACLBackend", rt.secrets.Backend)
	}
	if _, ok := rt.reaper.Backend.(*sandbox.SrtWinACLBackend); !ok {
		t.Fatalf("reaper backend=%T want *sandbox.SrtWinACLBackend", rt.reaper.Backend)
	}
	if rt.provider == nil {
		t.Fatal("real default fs-helper provider not constructed")
	}
	if rt.provider.cfg.HelperExe != helperExe || len(rt.provider.cfg.HelperArgs) != 1 || rt.provider.cfg.HelperArgs[0] != "fs-helper" {
		t.Fatalf("provider helper config wrong: exe=%q args=%v", rt.provider.cfg.HelperExe, rt.provider.cfg.HelperArgs)
	}
	if rt.provider.cfg.PlanFor == nil || rt.provider.cfg.Attempts != rt.attempts {
		t.Fatalf("provider wiring missing PlanFor/Attempts: plan=%v attempts=%v", rt.provider.cfg.PlanFor != nil, rt.provider.cfg.Attempts == rt.attempts)
	}
	if checker, ok := rt.provider.cfg.SecretDenies.(*sandbox.SecretDenyManager); !ok || checker != rt.secrets {
		t.Fatalf("provider SecretDenies not wired to runtime secret manager: type=%T", rt.provider.cfg.SecretDenies)
	}
	if rt.leases == nil || rt.reaper == nil || rt.attempts == nil {
		t.Fatalf("persistent manager/reaper/attempts not wired: leases=%v reaper=%v attempts=%v", rt.leases != nil, rt.reaper != nil, rt.attempts != nil)
	}
	tr := newWiringRunner(store)
	rt.AttachTaskRunner(tr)
	if tr.sandboxFS == nil || tr.sandboxFSCloser == nil || tr.sandboxPreStartGate == nil ||
		tr.sandboxLeaseMaterialize == nil || tr.sandboxCleanup == nil {
		t.Fatal("runtime hooks/provider not attached to TaskRunner")
	}

	// ProviderFactory 优先于 ProviderBuilder。
	store2, dataRoot2 := newWiringTestStore(t)
	factoryCalls, builderCalls := 0, 0
	opts2 := baseWiringOpts(store2, dataRoot2, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
	opts2.Provider = nil
	opts2.ProviderFactory = func(_ context.Context, rt *SandboxRuntime) (*SandboxFSProvider, error) {
		factoryCalls++
		return NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
			HelperExe: helperExe,
			PlanFor:   rt.PlanForTask,
		}), nil
	}
	opts2.ProviderBuilder = func(context.Context, *SandboxRuntime) (*SandboxFSProvider, error) {
		builderCalls++
		return nil, errors.New("must not be called")
	}
	rt2, err := AssembleSandboxRuntime(context.Background(), opts2)
	if err != nil || rt2 == nil {
		t.Fatalf("provider factory assemble rt=%v err=%v", rt2, err)
	}
	_ = rt2.Close()
	if factoryCalls != 1 || builderCalls != 0 {
		t.Fatalf("factory/builder calls=%d/%d want 1/0", factoryCalls, builderCalls)
	}
}

func TestSandboxWiring_FactoryAndProviderFailClosedNoSideEffects(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	opts := baseWiringOpts(store, dataRoot, nil, wiringFakeProbes(nil))
	opts.ACLBackendFactory = func() (sandbox.ACLBackend, error) {
		return nil, errors.New("acl factory unavailable")
	}
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeACLBackendUnavailable {
		t.Fatalf("acl factory error rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
	if _, statErr := os.Stat(filepath.Join(dataRoot, "sandbox")); !os.IsNotExist(statErr) {
		t.Fatalf("acl factory error created sandbox dir: %v", statErr)
	}

	store2, dataRoot2 := newWiringTestStore(t)
	opts2 := baseWiringOpts(store2, dataRoot2, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
	opts2.Provider = nil
	opts2.HelperExe = filepath.Join(t.TempDir(), "missing-fs-helper.exe")
	rt, err = AssembleSandboxRuntime(context.Background(), opts2)
	if rt != nil || SandboxWiringErrorCode(err) != SandboxWiringCodeProviderUnavailable {
		t.Fatalf("missing helper rt=%v err=%v code=%q", rt, err, SandboxWiringErrorCode(err))
	}
	if _, statErr := os.Stat(filepath.Join(dataRoot2, "sandbox")); !os.IsNotExist(statErr) {
		t.Fatalf("missing helper created sandbox dir: %v", statErr)
	}
}

func TestSandboxWiring_RealACLAdapterAndHelperSequence(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	aclRunner := &wiringFakeACLRunner{}
	backend := sandbox.NewSrtWinACLBackend(`C:\fakepath\srt-win.exe`, "4242", "S-1-5-21-1-2-3-1001", aclRunner)
	backend.DenyHolderPID = "777"
	rt, err := AssembleSandboxRuntime(context.Background(), autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec)))
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	tr := newWiringRunner(store)
	rt.AttachTaskRunner(tr)
	task := makeAutoLeaseTask(t, store, work)
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	calls := aclRunner.Calls()
	firstStamp, lastStamp, firstGrant := -1, -1, -1
	for i, c := range calls {
		joined := c.joined()
		if strings.Contains(joined, "--path") {
			t.Fatalf("unsupported --path in srt-win CLI: %+v", c.args)
		}
		if len(c.args) < 2 || c.args[0] != "acl" {
			continue
		}
		switch c.args[1] {
		case "stamp":
			if !strings.Contains(joined, "--holder-pid 777") {
				t.Fatalf("deny stamp must use DenyHolderPID: %+v", c.args)
			}
			if firstStamp < 0 {
				firstStamp = i
			}
			lastStamp = i
		case "grant":
			if !strings.Contains(joined, "grant --persistent --holder-pid 4242") {
				t.Fatalf("grant args wrong: %+v", c.args)
			}
			if firstGrant < 0 {
				firstGrant = i
			}
		}
	}
	if firstStamp < 0 || lastStamp < 0 || firstGrant < 0 || lastStamp >= firstGrant {
		t.Fatalf("deny must precede allow: stamp=%d/%d grant=%d calls=%+v", firstStamp, lastStamp, firstGrant, calls)
	}
	rows, rev, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil || rev == 0 || len(rows) != 3 {
		t.Fatalf("persisted lease rows=%d rev=%d err=%v", len(rows), rev, err)
	}
	if !rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) {
		t.Fatal("secret deny holder not materialized")
	}
	// provider 必须为 fs-helper-backed；同进程 TaskFilesystem 被拒绝；租约内写成功/租约外拒绝。
	tf, err := rt.provider.TaskFilesystemFor(task)
	if err != nil || tf == nil || !tf.IsFsHelperBacked() {
		t.Fatalf("provider TaskFilesystemFor fs=%v err=%v", tf, err)
	}
	inside := filepath.Join(work, "inside.txt")
	if _, err := tf.WriteFile(context.Background(), inside, []byte("ok")); err != nil {
		t.Fatalf("write inside lease: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if _, err := tf.WriteFile(context.Background(), outside, []byte("no")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside write err=%v want %s", err, sandbox.FsCodeOutOfLease)
	}
	if _, statErr := os.Stat(outside); !os.IsNotExist(statErr) {
		t.Fatalf("outside file created: %v", statErr)
	}
	tr2 := &TaskRunner{}
	tr2.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: sandbox.NewFilesystemService(), Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	if fs := tr2.sandboxFilesystem(task); fs != nil {
		t.Fatal("same-process FilesystemService must be rejected in sandbox mode")
	}
	beforeCleanup := len(aclRunner.Calls())
	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("CleanupTask: %v", err)
	}
	cleanupCalls := aclRunner.Calls()[beforeCleanup:]
	forgetIdx, restoreIdx := -1, -1
	for i, c := range cleanupCalls {
		joined := c.joined()
		if strings.Contains(joined, "--path") {
			t.Fatalf("unsupported --path in cleanup CLI: %+v", c.args)
		}
		if len(c.args) == 4 && c.args[0] == "acl" && c.args[1] == "forget" && c.args[2] == "--json" &&
			strings.EqualFold(filepath.Clean(c.args[3]), filepath.Clean(work)) && forgetIdx < 0 {
			forgetIdx = i
		}
		if len(c.args) >= 2 && c.args[0] == "acl" && c.args[1] == "restore" && restoreIdx < 0 {
			restoreIdx = i
		}
	}
	if forgetIdx < 0 || restoreIdx < 0 || forgetIdx >= restoreIdx {
		t.Fatalf("cleanup must forget persistent write root before restore deny: forget=%d restore=%d calls=%+v",
			forgetIdx, restoreIdx, cleanupCalls)
	}
	if len(rt.leases.Plan().Grants) != 0 || rt.secrets.HasHolder(sandbox.SecretHolder(task.ID, 1)) ||
		len(rt.secrets.Snapshot()) != 0 {
		t.Fatalf("cleanup incomplete: plan=%+v secrets=%+v", rt.leases.Plan(), rt.secrets.Snapshot())
	}
	if ps, err := backend.ListPrincipals("attempt:"); err != nil || len(ps) != 0 {
		t.Fatalf("attempt principals not reclaimed: principals=%v err=%v", ps, err)
	}
	rowsAfter, _, err := store.SandboxLeaseRepo().ListSandboxLeases()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rowsAfter {
		if r.TaskID == task.ID && r.State != string(sandbox.LeaseRevoked) {
			t.Fatalf("lease row not revoked after cleanup: %+v", r)
		}
	}
}

func TestSandboxWiring_HelperStartFailureFailClosed(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	work := t.TempDir()
	_, spec := newAutoLeaseSecretDir(t)
	badHelper := filepath.Join(t.TempDir(), "bad-fs-helper.exe")
	if err := os.WriteFile(badHelper, []byte("not-a-real-executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, autoLeaseTestPolicy(spec))
	opts.ProviderBuilder = func(_ context.Context, rt *SandboxRuntime) (*SandboxFSProvider, error) {
		return NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
			HelperExe:    badHelper,
			HelperArgs:   []string{"fs-helper"},
			HostEnv:      append([]string(nil), os.Environ()...),
			CallTimeout:  time.Second,
			TokenFactory: noRestrictedTokenForTest,
			PlanFor:      rt.PlanForTask,
			Attempts:     rt.attempts,
		}), nil
	}
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("assemble rt=%v err=%v", rt, err)
	}
	defer func() { _ = rt.Close() }()
	runner := newWiringRunner(store)
	rt.AttachTaskRunner(runner)
	task := makeAutoLeaseTask(t, store, work)
	runner.run(context.Background(), task, "")
	got, _ := store.Get(task.ID)
	if got == nil || got.Status != model.TaskFailed {
		t.Fatalf("helper start failure status=%v want failed", got.Status)
	}
	if got.FailureClass != model.FailureClassSandboxInitFailed {
		t.Fatalf("FailureClass=%q want %s", got.FailureClass, model.FailureClassSandboxInitFailed)
	}
	if !strings.Contains(got.Error, SandboxInitCodeProviderUnavailable) {
		t.Fatalf("Error=%q want %s", got.Error, SandboxInitCodeProviderUnavailable)
	}
	if got.CurrentDecision != nil {
		t.Fatalf("must not show approval card: %+v", got.CurrentDecision)
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("hook settings written despite helper start failure: %v", err)
	}
	if len(rt.leases.Plan().Grants) != 0 || len(backend.Entries()) != 0 || len(rt.secrets.Snapshot()) != 0 {
		t.Fatalf("state leaked after helper start failure: plan=%+v entries=%+v secrets=%+v",
			rt.leases.Plan(), backend.Entries(), rt.secrets.Snapshot())
	}
}
