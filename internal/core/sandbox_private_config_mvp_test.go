package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/codebuddy"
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

func envSliceToMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			out[kv[:i]] = kv[i+1:]
		}
	}
	return out
}

func TestBuildSandboxTaskEnv_UsesHostCodeBuddyConfigOnlyForCodeBuddyAgent(t *testing.T) {
	dataRoot := t.TempDir()
	t.Setenv("PIEQI_HOME", dataRoot)
	hostProfile := t.TempDir()
	hostLocal := t.TempDir()
	t.Setenv("USERPROFILE", hostProfile)
	t.Setenv("HOME", hostProfile)
	t.Setenv("LOCALAPPDATA", hostLocal)
	hostCB := filepath.Join(hostProfile, ".codebuddy")
	if err := os.MkdirAll(hostCB, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"models.json", "settings.json"} {
		if err := os.WriteFile(filepath.Join(hostCB, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	authDir := filepath.Join(hostLocal, "CodeBuddyExtension", "Data", "Public", "auth")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hostAuth := filepath.Join(authDir, "Tencent-Cloud.coding-copilot.info")
	if err := os.WriteFile(hostAuth, []byte("auth"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	tr, _, _, _ := newTestTaskRunner(t)
	qoder := &model.Task{ID: "task-qoder", ProjectID: "p", WorktreePath: work, Agent: "qoder", SandboxMode: model.SandboxModeSandbox}
	qoderEnv, err := tr.buildSandboxTaskEnv(qoder)
	if err != nil {
		t.Fatalf("buildSandboxTaskEnv(qoder): %v", err)
	}
	qmap := envSliceToMap(qoderEnv)
	qoderPrivateRoot := sandbox.TaskPrivateRoot(dataRoot, qoder.ID, 1)
	if !strings.HasPrefix(filepath.Clean(qmap["CODEBUDDY_CONFIG_DIR"]), filepath.Clean(qoderPrivateRoot)) {
		t.Fatalf("qoder CODEBUDDY_CONFIG_DIR=%q want private root %q", qmap["CODEBUDDY_CONFIG_DIR"], qoderPrivateRoot)
	}
	qoderAuth := filepath.Join(qoderPrivateRoot, "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	if _, err := os.Stat(qoderAuth); !os.IsNotExist(err) {
		t.Fatalf("non-codebuddy task received CodeBuddy auth view: %v", err)
	}
	cb := &model.Task{ID: "task-codebuddy", ProjectID: "p", WorktreePath: work, Agent: "codebuddy", SandboxMode: model.SandboxModeSandbox}
	cbEnv, err := tr.buildSandboxTaskEnv(cb)
	if err != nil {
		t.Fatalf("buildSandboxTaskEnv(codebuddy): %v", err)
	}
	cmap := envSliceToMap(cbEnv)
	if !strings.EqualFold(filepath.Clean(cmap["CODEBUDDY_CONFIG_DIR"]), filepath.Clean(hostCB)) {
		t.Fatalf("codebuddy CODEBUDDY_CONFIG_DIR=%q want host %q", cmap["CODEBUDDY_CONFIG_DIR"], hostCB)
	}
	projectDir := cmap[codebuddy.EnvHostProjectDir]
	if projectDir == "" {
		t.Fatalf("codebuddy host project dir env missing: %v", cmap)
	}
	if st, serr := os.Stat(projectDir); serr != nil || !st.IsDir() {
		t.Fatalf("codebuddy host project dir not created: %q (%v)", projectDir, serr)
	}
	// 私有根内不再拷贝 models/settings，auth 路径是直达宿主文件的视图。
	cbPrivateRoot := sandbox.TaskPrivateRoot(dataRoot, cb.ID, 1)
	if _, serr := os.Stat(filepath.Join(cbPrivateRoot, "home", ".codebuddy", "models.json")); !os.IsNotExist(serr) {
		t.Fatalf("codebuddy private models copy exists: %v", serr)
	}
	cbAuthView := filepath.Join(cbPrivateRoot, "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	got, rerr := os.ReadFile(cbAuthView)
	if rerr != nil || string(got) != "auth" {
		t.Fatalf("codebuddy auth view read=%q err=%v", string(got), rerr)
	}
	if st1, _ := os.Stat(hostAuth); st1 == nil {
		t.Fatal("host auth missing")
	} else if st2, _ := os.Stat(cbAuthView); st2 == nil || !os.SameFile(st1, st2) {
		t.Fatal("codebuddy auth view is not the host auth file (copy)")
	}
}
