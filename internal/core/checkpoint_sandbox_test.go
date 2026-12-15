package core

import (
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// setupSandboxRewindTask 构造一个沙箱任务 + 宿主私有快照（pre/、turn1/）用于 Rewind 测试。
func setupSandboxRewindTask(t *testing.T) (*FeedbackStore, *model.Task, string) {
	t.Helper()
	work := t.TempDir()
	cpRoot := filepath.Join(t.TempDir(), "checkpoints")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("orig\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	events := []model.TaskEvent{
		{Type: model.EventUser, Text: "turn1", Seq: 1},
		toolUseEvent("Write", "t1", "a.txt"),
		{Type: model.EventToolResult, ToolUseID: "t1", ToolName: "Write"},
		toolUseEvent("Write", "t2", "new.txt"),
		{Type: model.EventToolResult, ToolUseID: "t2", ToolName: "Write"},
	}
	task := &model.Task{
		ID: "t-rewind", Attempt: 1, ProjectPath: work, WorktreePath: work,
		SandboxMode: model.SandboxModeSandbox, Events: events,
	}
	fs := NewFeedbackStore(nil, cpRoot)
	if b := fs.CaptureBaseline(task); b == nil {
		t.Fatal("baseline not captured")
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fs.CaptureTurnEnd(task, 1)
	if cur, err := os.ReadFile(filepath.Join(work, "a.txt")); err != nil || string(cur) != "agent\n" {
		t.Fatalf("worktree prep failed: %q err=%v", cur, err)
	}
	return fs, task, work
}

func TestFeedbackStore_RewindSandboxUsesFilesystemService(t *testing.T) {
	fs, task, work := setupSandboxRewindTask(t)
	fake := &coreFakeFS{}
	fs.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	res, err := fs.RewindToTurn(task, 1)
	if err != nil {
		t.Fatalf("sandbox rewind: %v", err)
	}
	if len(res.Restored) != 2 {
		t.Fatalf("restored=%v, want 2 paths", res.Restored)
	}
	if len(fake.puts) != 1 || !sameTestPath(fake.puts[0].RequestedPath, filepath.Join(work, "a.txt")) {
		t.Fatalf("puts=%+v, want a.txt", fake.puts)
	}
	if string(fake.putBytes[0]) != "orig\n" {
		t.Fatalf("restored content=%q want orig", fake.putBytes[0])
	}
	if len(fake.deletes) != 1 || !sameTestPath(fake.deletes[0].RequestedPath, filepath.Join(work, "new.txt")) {
		t.Fatalf("deletes=%+v, want new.txt", fake.deletes)
	}
	// 假服务不落盘：磁盘内容必须保持原状（未发生裸写）。
	if got, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(got) != "agent\n" {
		t.Fatalf("bare write occurred, a.txt=%q", got)
	}
	if _, err := os.Stat(filepath.Join(work, "new.txt")); err != nil {
		t.Fatalf("bare remove occurred: %v", err)
	}
}

func TestFeedbackStore_RewindSandboxFileScopeUsesFilesystemService(t *testing.T) {
	fs, task, work := setupSandboxRewindTask(t)
	fake := &coreFakeFS{}
	fs.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	res, err := fs.RewindFileToTurn(task, 1, "a.txt")
	if err != nil {
		t.Fatalf("sandbox file rewind: %v", err)
	}
	if len(res.Restored) != 1 || res.Restored[0] != "a.txt" {
		t.Fatalf("restored=%v", res.Restored)
	}
	if len(fake.puts) != 1 || string(fake.putBytes[0]) != "orig\n" || len(fake.deletes) != 0 {
		t.Fatalf("puts=%+v bytes=%q deletes=%+v", fake.puts, fake.putBytes, fake.deletes)
	}
}

func TestFeedbackStore_RewindSandboxFailsClosedWithoutProvider(t *testing.T) {
	fs, task, work := setupSandboxRewindTask(t)
	if _, err := fs.RewindToTurn(task, 1); err == nil {
		t.Fatal("sandbox rewind without provider must fail closed")
	}
	if _, err := fs.RewindFileToTurn(task, 1, "a.txt"); err == nil {
		t.Fatal("sandbox file rewind without provider must fail closed")
	}
	// 原工作区未被裸改。
	if got, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(got) != "agent\n" {
		t.Fatalf("worktree modified on fail-closed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(work, "new.txt")); err != nil {
		t.Fatalf("new.txt removed on fail-closed: %v", err)
	}
}

func TestFeedbackStore_RewindSandboxOutOfLeaseRejected(t *testing.T) {
	fs, task, work := setupSandboxRewindTask(t)
	other := t.TempDir()
	fake := &coreFakeFS{}
	fs.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: fake, Plan: coreFSPlan(tk.ID, 1, other), TaskID: tk.ID, Attempt: 1,
		})
	})
	if _, err := fs.RewindToTurn(task, 1); !sandbox.IsFsRejectionCode(err, sandbox.FsCodeOutOfLease) {
		t.Fatalf("out-of-lease err=%v, want %s", err, sandbox.FsCodeOutOfLease)
	}
	if len(fake.puts) != 0 || len(fake.deletes) != 0 {
		t.Fatalf("service called for out-of-lease rewind: puts=%d deletes=%d", len(fake.puts), len(fake.deletes))
	}
	if got, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(got) != "agent\n" {
		t.Fatalf("worktree modified on rejection: %q", got)
	}
}
