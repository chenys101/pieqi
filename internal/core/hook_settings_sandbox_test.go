package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

func TestWriteHookSettingsViaFS_UsesFilesystemService(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	fake := &coreFakeFS{}
	tf := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: fake, Plan: coreFSPlan("t-hook", 1, work), TaskID: "t-hook", Attempt: 1,
	})
	hookCmd := `"/path/to/pieqi" pre-tool-use --task t-hook --port 3000`
	tools := []string{"Bash", "Write", "Edit", "PowerShell"}
	if err := WriteHookSettingsViaFS(ctx, tf, work, hookCmd, tools, 1800); err != nil {
		t.Fatalf("WriteHookSettingsViaFS: %v", err)
	}
	if len(fake.ensure) != 1 || len(fake.puts) != 1 {
		t.Fatalf("ensure=%d puts=%d, want 1/1", len(fake.ensure), len(fake.puts))
	}
	claudeDir := filepath.Join(work, ".claude")
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if !sameTestPath(fake.ensure[0].RequestedPath, claudeDir) {
		t.Fatalf("EnsureDir path=%q want %q", fake.ensure[0].RequestedPath, claudeDir)
	}
	if !sameTestPath(fake.puts[0].RequestedPath, settingsPath) {
		t.Fatalf("PutFile path=%q want %q", fake.puts[0].RequestedPath, settingsPath)
	}
	if fake.puts[0].TaskID != "t-hook" || fake.puts[0].Attempt != 1 ||
		fake.puts[0].Principal != sandbox.AttemptPrincipal("t-hook", 1) || fake.puts[0].LeaseID == "" {
		t.Fatalf("request identity/lease wrong: %+v", fake.puts[0])
	}
	// MkdirAll 语义必须先于文件写入。
	if len(fake.ops) < 2 || fake.ops[0] != "mkdir:"+claudeDir || fake.ops[1] != "put:"+settingsPath {
		t.Fatalf("ops order=%v", fake.ops)
	}
	var s settingsFile
	if err := json.Unmarshal(fake.putBytes[0], &s); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, fake.putBytes[0])
	}
	if len(s.Hooks.PreToolUse) != len(tools) {
		t.Fatalf("matchers=%d want %d", len(s.Hooks.PreToolUse), len(tools))
	}
	if s.Hooks.PreToolUse[0].Hooks[0].Command != hookCmd || s.Hooks.PreToolUse[0].Hooks[0].Timeout != 1800 {
		t.Fatalf("hook entry=%+v", s.Hooks.PreToolUse[0])
	}
	// 假服务不落盘：确保未走裸 os 写。
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Fatalf("bare os write occurred: %v", err)
	}
}

func TestWriteHookSettingsViaFS_FailClosed(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	fake := &coreFakeFS{reject: &sandbox.FsRejection{Code: sandbox.ReasonForbiddenPath}}
	tf := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: fake, Plan: coreFSPlan("t-hook", 1, work), TaskID: "t-hook", Attempt: 1,
	})
	err := WriteHookSettingsViaFS(ctx, tf, work, "cmd", []string{"Bash"}, 60)
	if !sandbox.IsFsRejectionCode(err, sandbox.ReasonForbiddenPath) {
		t.Fatalf("rejection err=%v, want %s", err, sandbox.ReasonForbiddenPath)
	}
	if len(fake.puts) != 0 {
		t.Fatalf("PutFile called despite EnsureDir rejection: %d", len(fake.puts))
	}
	// nil fs：fail-closed。
	if err := WriteHookSettingsViaFS(ctx, nil, work, "cmd", []string{"Bash"}, 60); err == nil {
		t.Fatal("nil filesystem must fail closed")
	}
	// 租约外 worktree：fail-closed，不调服务。
	other := t.TempDir()
	outFake := &coreFakeFS{}
	outTF := sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
		Service: outFake, Plan: coreFSPlan("t-hook", 1, work), TaskID: "t-hook", Attempt: 1,
	})
	if err := WriteHookSettingsViaFS(ctx, outTF, other, "cmd", []string{"Bash"}, 60); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside err=%v, want %s", err, sandbox.FsCodeOutOfLease)
	}
	if len(outFake.puts) != 0 || len(outFake.ensure) != 0 {
		t.Fatalf("service called for outside worktree: puts=%d ensure=%d", len(outFake.puts), len(outFake.ensure))
	}
}

func TestTaskRunner_InjectHookSettings_SandboxUsesProviderAndFailsClosed(t *testing.T) {
	work := t.TempDir()
	store := newTestTaskStore(t)
	wm := NewWorktreeManager(zap.NewNop(), t.TempDir())
	bus := NewEventBus()
	hooks := NewHookService(5 * time.Second)
	tr := NewTaskRunner(zap.NewNop(), store, wm, bus, hooks,
		"", "bypassPermissions", false,
		"/path/to/pieqi", 39998, []string{"Bash", "Edit"}, 60, 0)
	task, err := store.Create(&model.Task{
		ProjectID: "p", WorktreePath: work, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 缺 provider：沙箱任务 fail-closed，不写文件。
	if err := tr.injectHookSettings(task); err == nil {
		t.Fatal("sandbox hook settings without provider must fail")
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("sandbox without provider wrote settings.json: %v", err)
	}
	// 注入 provider：经 fake FilesystemService（不落盘）。
	fake := &coreFakeFS{}
	tr.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	if err := tr.injectHookSettings(task); err != nil {
		t.Fatalf("sandbox hook settings via provider: %v", err)
	}
	if len(fake.ensure) != 1 || len(fake.puts) != 1 {
		t.Fatalf("fake calls ensure=%d puts=%d", len(fake.ensure), len(fake.puts))
	}
	if _, err := os.Stat(filepath.Join(work, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("sandbox path fell back to bare write: %v", err)
	}
}
