//go:build windows

package core

import (
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

// TestFeedbackStore_RewindSandboxRealFilesystemService 真实临时目录 + 真实同句柄
// Filesystem Service：Rewind 写入/删除均经 ValidateWrite/父句柄 Create/Delete 完成。
func TestFeedbackStore_RewindSandboxRealFilesystemService(t *testing.T) {
	fs, task, work := setupSandboxRewindTask(t)
	fs.SetSandboxFilesystemProvider(func(tk *model.Task) *sandbox.TaskFilesystem {
		return sandbox.NewTaskFilesystem(sandbox.TaskFilesystemOptions{
			Service: sandbox.NewFilesystemService(),
			Plan:    coreFSPlan(tk.ID, 1, work), TaskID: tk.ID, Attempt: 1,
		})
	})
	res, err := fs.RewindToTurn(task, 1)
	if err != nil {
		t.Fatalf("real sandbox rewind: %v", err)
	}
	if len(res.Restored) != 2 {
		t.Fatalf("restored=%v, want 2", res.Restored)
	}
	if got, err := os.ReadFile(filepath.Join(work, "a.txt")); err != nil || string(got) != "orig\n" {
		t.Fatalf("a.txt=%q err=%v, want orig", got, err)
	}
	if _, err := os.Stat(filepath.Join(work, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt should be deleted via service: %v", err)
	}
	// 宿主私有快照目录仍是 host private，未被误纳入服务。
	if _, err := os.Stat(filepath.Join(fs.root, task.ID, "pre")); err != nil {
		t.Fatalf("host private baseline snapshot missing: %v", err)
	}
}
