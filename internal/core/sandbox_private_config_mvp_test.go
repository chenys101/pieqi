package core

import (
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func TestTaskRunner_DestroySandboxTaskPrivateConfig(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	tr, store, _, _ := newTestTaskRunner(t)
	task, err := store.Create(&model.Task{
		ProjectID: "proj-sb", Prompt: "sandbox", SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	root := sandbox.TaskPrivateRoot(dataRoot, task.ID, task.EffectiveAttempt())
	auth := filepath.Join(root, "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	if err := os.MkdirAll(filepath.Dir(auth), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte("secret-auth-copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr.DestroySandboxTaskPrivateConfig(task.ID)
	if _, err := os.Stat(auth); !os.IsNotExist(err) {
		t.Fatalf("auth copy still exists after task destroy: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("private root still exists after task destroy: %v", err)
	}
	// 非沙箱任务 no-op。
	normal, err := store.Create(&model.Task{ProjectID: "proj", Prompt: "normal"})
	if err != nil {
		t.Fatal(err)
	}
	tr.DestroySandboxTaskPrivateConfig(normal.ID) // must not panic/error
}
