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

func TestBuildSandboxTaskEnv_CopiesCodeBuddyConfigOnlyForCodeBuddyAgent(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	hostLocal := t.TempDir()
	t.Setenv("LOCALAPPDATA", hostLocal)
	authDir := filepath.Join(hostLocal, "CodeBuddyExtension", "Data", "Public", "auth")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(authDir, "Tencent-Cloud.coding-copilot.info"), []byte("auth"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	tr, _, _, _ := newTestTaskRunner(t)
	qoder := &model.Task{ID: "task-qoder", ProjectID: "p", WorktreePath: work, Agent: "qoder", SandboxMode: model.SandboxModeSandbox}
	if _, err := tr.buildSandboxTaskEnv(qoder); err != nil {
		t.Fatalf("buildSandboxTaskEnv(qoder): %v", err)
	}
	qoderAuth := filepath.Join(sandbox.TaskPrivateRoot(dataRoot, qoder.ID, 1), "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	if _, err := os.Stat(qoderAuth); !os.IsNotExist(err) {
		t.Fatalf("non-codebuddy task received CodeBuddy auth copy: %v", err)
	}
	cb := &model.Task{ID: "task-codebuddy", ProjectID: "p", WorktreePath: work, Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox}
	if _, err := tr.buildSandboxTaskEnv(cb); err != nil {
		t.Fatalf("buildSandboxTaskEnv(codebuddy): %v", err)
	}
	cbAuth := filepath.Join(sandbox.TaskPrivateRoot(dataRoot, cb.ID, 1), "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	if _, err := os.Stat(cbAuth); err != nil {
		t.Fatalf("codebuddy task missing auth copy: %v", err)
	}
}
