package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

func testHelperProcessArgs() []string {
	return []string{"-test.run=^TestSandboxHelperChildServer$", "--", "child-server"}
}

// noRestrictedTokenForTest：显式关闭令牌挂载，便于协议/生命周期用例专注 helper 边界；
// 受权限限令牌默认创建与真实子进程启动（含 reduced privileges 断言）由
// TestSandboxFSProvider_DefaultRestrictedTokenLaunch 覆盖。生产配置默认仍创建/挂载。
func noRestrictedTokenForTest(string, int) (*sandbox.RestrictedAttemptToken, error) {
	return nil, nil
}

func TestSandboxFSProvider_RealHelperWritesAndLifecycle(t *testing.T) {
	work := t.TempDir()
	task := &model.Task{
		ID: "t-prov", Attempt: 1, SandboxMode: model.SandboxModeSandbox,
		WorktreePath: work, ProjectPath: work,
	}
	tokenCalls := 0
	p := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:   os.Args[0],
		HelperArgs:  testHelperProcessArgs(),
		HostEnv:     append([]string(nil), os.Environ()...),
		CallTimeout: 15 * time.Second,
		TokenFactory: func(taskID string, attempt int) (*sandbox.RestrictedAttemptToken, error) {
			tokenCalls++
			if taskID != task.ID || attempt != 1 {
				t.Errorf("TokenFactory identity = %q/%d, want %q/1", taskID, attempt, task.ID)
			}
			return nil, nil
		},
		PlanFor: func(tk *model.Task) (sandbox.LeasePlan, error) {
			return coreFSPlan(tk.ID, tk.EffectiveAttempt(), tk.WorktreePath), nil
		},
	})
	t.Cleanup(p.Close)

	tf, err := p.TaskFilesystemFor(task)
	if err != nil || tf == nil {
		t.Fatalf("TaskFilesystemFor: fs=%v err=%v", tf, err)
	}
	if !tf.IsFsHelperBacked() {
		t.Fatal("provider output must be fs-helper-backed")
	}
	if tf.HelperPID() <= 0 {
		t.Fatalf("helper pid=%d, want >0", tf.HelperPID())
	}
	if tokenCalls != 1 {
		t.Fatalf("token calls=%d, want 1", tokenCalls)
	}
	// 同一 Attempt 的写共享同一个 helper 进程。
	tf2, err := p.TaskFilesystemFor(task)
	if err != nil || tf2 != tf {
		t.Fatalf("same attempt should reuse helper: tf2=%p tf=%p err=%v", tf2, tf, err)
	}
	// hook_settings + agent 私有配置适配器都经同一 helper 落盘（真实临时目录）。
	hookCmd := `"/path/to/pieqi" pre-tool-use --task t-prov --port 3000`
	if err := WriteHookSettingsViaFS(context.Background(), tf, work, hookCmd, []string{"Bash", "Write"}, 60); err != nil {
		t.Fatalf("WriteHookSettingsViaFS via helper: %v", err)
	}
	settings := filepath.Join(work, ".claude", "settings.json")
	if b, err := os.ReadFile(settings); err != nil || len(b) == 0 {
		t.Fatalf("settings.json not written via helper: len=%d err=%v", len(b), err)
	}
	adapter := sandboxFileSystemAdapter{fs: tf}
	privateTarget := filepath.Join(work, "private", "sessions", "state.json")
	canonical, err := adapter.WriteTextFile(context.Background(), privateTarget, []byte(`{"ok":true}`))
	if err != nil || !sameTestPath(canonical, privateTarget) {
		t.Fatalf("adapter write private config: canonical=%q err=%v", canonical, err)
	}
	if b, err := os.ReadFile(privateTarget); err != nil || string(b) != `{"ok":true}` {
		t.Fatalf("private state not written: %q err=%v", string(b), err)
	}
	// 禁止路径 .git 在租约内仍被 helper 拒绝且不落盘。
	gitTarget := filepath.Join(work, ".git", "config")
	if _, err := tf.WriteFile(context.Background(), gitTarget, []byte("evil")); !sandbox.IsFsRejectionCode(err, sandbox.ReasonForbiddenGitPointer) {
		t.Fatalf(".git write err=%v, want %s", err, sandbox.ReasonForbiddenGitPointer)
	}
	if _, err := os.Stat(gitTarget); !os.IsNotExist(err) {
		t.Fatalf(".git/config created despite rejection: %v", err)
	}
	// 租约外被拒绝且不落盘。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if _, err := tf.WriteFile(context.Background(), outside, []byte("x")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("out-of-lease err=%v, want %s", err, sandbox.FsCodeOutOfLease)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("outside file created: %v", err)
	}

	// 终态/取消调用 CloseTask：回收条目；后续新 Attempt 写会重新启动 helper。
	oldPID := tf.HelperPID()
	p.CloseTask(task.ID)
	p.mu.Lock()
	n := len(p.entries)
	p.mu.Unlock()
	if n != 0 {
		t.Fatalf("entries after CloseTask=%d, want 0", n)
	}
	tf3, err := p.TaskFilesystemFor(task)
	if err != nil || tf3 == nil {
		t.Fatalf("reopen after CloseTask: fs=%v err=%v", tf3, err)
	}
	if tf3.HelperPID() <= 0 || tf3.HelperPID() == oldPID {
		t.Fatalf("reopened helper pid=%d old=%d, want new process", tf3.HelperPID(), oldPID)
	}
}

func sandboxProviderTask(id, work string) *model.Task {
	return &model.Task{
		ID: id, Attempt: 1, SandboxMode: model.SandboxModeSandbox,
		WorktreePath: work, ProjectPath: work,
	}
}

func TestSandboxFSProvider_FailClosedConfigAndNonHelperRejected(t *testing.T) {
	work := t.TempDir()
	task := sandboxProviderTask("t-fail", work)
	planFn := func(tk *model.Task) (sandbox.LeasePlan, error) {
		return coreFSPlan(tk.ID, tk.EffectiveAttempt(), tk.WorktreePath), nil
	}
	// 缺 helper 可执行文件。
	p1 := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{PlanFor: planFn})
	if fs, err := p1.TaskFilesystemFor(task); err == nil || fs != nil {
		t.Fatalf("missing helper exe must fail closed: fs=%v err=%v", fs, err)
	}
	// 缺 LeasePlan 解析器。
	p2 := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{HelperExe: os.Args[0], HelperArgs: testHelperProcessArgs()})
	if fs, err := p2.TaskFilesystemFor(task); err == nil || fs != nil {
		t.Fatalf("missing PlanFor must fail closed: fs=%v err=%v", fs, err)
	}
	// LeasePlan 解析失败。
	p3 := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe: os.Args[0], HelperArgs: testHelperProcessArgs(),
		PlanFor: func(*model.Task) (sandbox.LeasePlan, error) { return sandbox.LeasePlan{}, errors.New("no lease") },
	})
	if fs, err := p3.TaskFilesystemFor(task); err == nil || fs != nil {
		t.Fatalf("PlanFor error must fail closed: fs=%v err=%v", fs, err)
	}
	// 受限令牌工厂失败。
	p4 := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe: os.Args[0], HelperArgs: testHelperProcessArgs(), PlanFor: planFn,
		TokenFactory: func(string, int) (*sandbox.RestrictedAttemptToken, error) { return nil, errors.New("token denied") },
	})
	if fs, err := p4.TaskFilesystemFor(task); err == nil || fs != nil {
		t.Fatalf("token failure must fail closed: fs=%v err=%v", fs, err)
	}
	// 缺失 helper 路径（存在但启动失败）。
	p5 := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe: filepath.Join(t.TempDir(), "no-such-helper.exe"), PlanFor: planFn,
		TokenFactory: noRestrictedTokenForTest,
	})
	if fs, err := p5.TaskFilesystemFor(task); err == nil || fs != nil {
		t.Fatalf("missing helper binary must fail closed: fs=%v err=%v", fs, err)
	}
	// 非沙箱任务不创建 helper。
	nonSandbox := &model.Task{ID: "t-off", WorktreePath: work}
	if fs, err := p1.TaskFilesystemFor(nonSandbox); err == nil || fs != nil {
		t.Fatalf("non-sandbox task must not get helper: fs=%v err=%v", fs, err)
	}
	// closed provider 拒绝。
	p1.Close()
	if fs, err := p1.TaskFilesystemFor(task); err == nil || fs != nil {
		t.Fatalf("closed provider must fail closed: fs=%v err=%v", fs, err)
	}

	// 核心层拒绝非 fs-helper-backed 的 TaskFilesystem（同进程 fake/裸 FilesystemService 不能冒充沙箱）。
	tr := &TaskRunner{}
	fake := &coreFakeFS{}
	tr.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	if fs := tr.sandboxFilesystem(task); fs != nil {
		t.Fatal("non-helper-backed TaskFilesystem must be rejected in sandbox mode")
	}
	// 同进程 real FilesystemService 同样不允许作为沙箱 provider 返回值。
	tr.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: sandbox.NewFilesystemService(), Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	if fs := tr.sandboxFilesystem(task); fs != nil {
		t.Fatal("same-process FilesystemService must be rejected in sandbox mode")
	}
	// hook settings 在 provider 返回非 helper 实例时 fail-closed 且不落盘。
	store := newTestTaskStore(t)
	wm := NewWorktreeManager(zap.NewNop(), t.TempDir())
	bus := NewEventBus()
	hooks := NewHookService(5 * time.Second)
	runner := NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false,
		"/path/to/pieqi", 39998, []string{"Bash"}, 60, 0)
	runner.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	created, err := store.Create(&model.Task{
		ProjectID: "p-m34", WorktreePath: work, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.injectHookSettings(created); err == nil {
		t.Fatal("non-helper provider must fail closed for hook settings")
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("settings written despite non-helper provider: %v", err)
	}
}

func TestSandboxFSProvider_HelperCrashFailsClosed(t *testing.T) {
	work := t.TempDir()
	task := sandboxProviderTask("t-crash", work)
	p := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:    os.Args[0],
		HelperArgs:   testHelperProcessArgs(),
		HostEnv:      append([]string(nil), os.Environ()...),
		CallTimeout:  15 * time.Second,
		TokenFactory: noRestrictedTokenForTest,
		PlanFor: func(tk *model.Task) (sandbox.LeasePlan, error) {
			return coreFSPlan(tk.ID, tk.EffectiveAttempt(), tk.WorktreePath), nil
		},
	})
	t.Cleanup(p.Close)
	tf, err := p.TaskFilesystemFor(task)
	if err != nil || tf == nil {
		t.Fatalf("TaskFilesystemFor: %v %v", tf, err)
	}
	pid := tf.HelperPID()
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatalf("find helper pid %d: %v", pid, err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	ctx := context.Background()
	err = WriteHookSettingsViaFS(ctx, tf, work, "cmd", []string{"Bash"}, 60)
	if err == nil {
		t.Fatal("hook settings write after helper crash must fail closed")
	}
	if _, statErr := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(statErr) {
		t.Fatalf("settings written after crash (fallback?): %v", statErr)
	}
	// 后续写入继续 fail-closed，不自动重启/降级到同进程写。
	if err2 := WriteHookSettingsViaFS(ctx, tf, work, "cmd", []string{"Bash"}, 60); err2 == nil {
		t.Fatal("subsequent write after helper crash must stay fail-closed")
	}
}

func providerEntryCount(p *SandboxFSProvider) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

func TestTaskRunner_ReleasesSandboxHelperOnDestroy(t *testing.T) {
	work := t.TempDir()
	store := newTestTaskStore(t)
	wm := NewWorktreeManager(zap.NewNop(), t.TempDir())
	bus := NewEventBus()
	hooks := NewHookService(5 * time.Second)
	tr := NewTaskRunner(zap.NewNop(), store, wm, bus, hooks, "", "bypassPermissions", false,
		"/path/to/pieqi", 39998, []string{"Bash"}, 60, 0)
	p := NewSandboxFSProvider(context.Background(), SandboxFSProviderConfig{
		HelperExe:    os.Args[0],
		HelperArgs:   testHelperProcessArgs(),
		HostEnv:      append([]string(nil), os.Environ()...),
		CallTimeout:  15 * time.Second,
		TokenFactory: noRestrictedTokenForTest,
		PlanFor: func(tk *model.Task) (sandbox.LeasePlan, error) {
			return coreFSPlan(tk.ID, tk.EffectiveAttempt(), tk.WorktreePath), nil
		},
	})
	t.Cleanup(p.Close)
	tr.SetSandboxFSProvider(p)

	// fail 路径：任务进入 failed 时回收 helper。
	t1, err := store.Create(&model.Task{
		ProjectID: "p-life", WorktreePath: work, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr.sandboxFilesystem(t1) == nil {
		t.Fatal("sandbox filesystem unavailable for task1")
	}
	if providerEntryCount(p) != 1 {
		t.Fatalf("entries after start=%d, want 1", providerEntryCount(p))
	}
	tr.failTask(t1.ID, "boom")
	if providerEntryCount(p) != 1 {
		t.Fatalf("entries after failTask=%d, want 1 (2.4 terminal retains helper)", providerEntryCount(p))
	}
	if err := tr.DestroySandboxTask(t1.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("Destroy task1: %v", err)
	}
	if providerEntryCount(p) != 0 {
		t.Fatalf("entries after destroy=%d, want 0 (helper not reaped)", providerEntryCount(p))
	}

	// cancel 路径：任务 cancelled 时回收 helper。
	t2, err := store.Create(&model.Task{
		ProjectID: "p-life", WorktreePath: work, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = store.Update(t2.ID, func(tk *model.Task) bool {
		tk.Status = model.TaskRunning
		return true
	})
	if tr.sandboxFilesystem(t2) == nil {
		t.Fatal("sandbox filesystem unavailable for task2")
	}
	if providerEntryCount(p) != 1 {
		t.Fatalf("entries after start2=%d, want 1", providerEntryCount(p))
	}
	if err := tr.Cancel(t2.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if providerEntryCount(p) != 1 {
		t.Fatalf("entries after Cancel=%d, want 1 (2.4 cancel retains helper)", providerEntryCount(p))
	}
	if err := tr.DestroySandboxTask(t2.ID, SandboxDestroyReasonDelete); err != nil {
		t.Fatalf("Destroy task2: %v", err)
	}
	if providerEntryCount(p) != 0 {
		t.Fatalf("entries after destroy=%d, want 0 (helper not reaped)", providerEntryCount(p))
	}
}
