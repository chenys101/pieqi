package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TestEnsureACPSession_SandboxPassesFilesystemService M2-9d：TaskRunner 在沙箱任务
// 建会话时注入 Filesystem Service 适配器；写入任务私有配置目录也经该服务（不裸写）。
func TestEnsureACPSession_SandboxPassesFilesystemService(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	work := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "proj-sb", ProjectPath: work, WorktreePath: work,
		Prompt: "sandbox task", Agent: "qoder", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	fakeFS := &coreFakeFS{}
	tr.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		privateRoot := sandbox.TaskPrivateRoot(dataRoot, tk.ID, tk.EffectiveAttempt())
		homeDir := filepath.Join(privateRoot, "home")
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fakeFS, Plan: coreFSPlan(tk.ID, 1, work, homeDir), TaskID: tk.ID, Attempt: 1,
		})
	})
	if _, _ = tr.ensureACPSession(context.Background(), task, ""); fake.openCount() == 0 {
		t.Fatal("ensureACPSession did not call Open")
	}
	call := fake.firstOpenCall()
	if !call.sandbox || call.sandboxFS == nil {
		t.Fatalf("sandbox session missing SandboxFS: sandbox=%v fs=%v", call.sandbox, call.sandboxFS)
	}
	// 经注入适配器写任务私有 HOME 状态文件（agent 私有配置）→ fake service 记录调用。
	home := parseEnvKV(call.sandboxEnv)["HOME"]
	if home == "" || !filepath.IsAbs(home) {
		t.Fatalf("private HOME missing: %q", home)
	}
	target := filepath.Join(home, ".qoder", "sessions", "state.json")
	canonical, err := call.sandboxFS.WriteTextFile(context.Background(), target, []byte("{}"))
	if err != nil {
		t.Fatalf("adapter write private state: %v", err)
	}
	if !sameTestPath(canonical, target) {
		t.Fatalf("canonical=%q want %q", canonical, target)
	}
	if len(fakeFS.puts) != 1 || !sameTestPath(fakeFS.puts[0].RequestedPath, target) {
		t.Fatalf("service puts=%+v, want private state path", fakeFS.puts)
	}
	if len(fakeFS.ensure) != 1 {
		t.Fatalf("service ensure=%+v, want parent dir", fakeFS.ensure)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("private state written bare to disk: %v", err)
	}
	// 租约外（宿主数据根其余部位）写入被服务拒绝。
	outside := filepath.Join(dataRoot, "outside.txt")
	if _, err := call.sandboxFS.WriteTextFile(context.Background(), outside, []byte("x")); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("outside private root err=%v, want %s", err, sandbox.FsCodeOutOfLease)
	}
	if len(fakeFS.puts) != 1 {
		t.Fatalf("service called for outside path: %d", len(fakeFS.puts))
	}
}

// TestEnsureACPSession_SandboxWithoutProviderLeavesNilFS 沙箱任务缺 provider 时
// SessionConfig.SandboxFS 为 nil（由 ACP 写入入口 fail-closed）。
func TestEnsureACPSession_SandboxWithoutProviderLeavesNilFS(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	tr, store, _, fake := newACPTestRunner(t, fakeScript{}, false)
	work := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "proj-sb", ProjectPath: work, WorktreePath: work,
		Prompt: "sandbox task", Agent: "qoder", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tr.ensureACPSession(context.Background(), task, "")
	if fake.openCount() == 0 {
		t.Fatal("ensureACPSession did not call Open")
	}
	if call := fake.firstOpenCall(); call.sandboxFS != nil {
		t.Fatalf("sandbox FS injected without provider: %v", call.sandboxFS)
	}
}
