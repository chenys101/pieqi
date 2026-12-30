package api

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/core"
	"pieqi/internal/model"
)

// POST /api/tasks/:id/e2e-bin：宿主把沙箱票的 build/pieqi.new.exe 提升到
// <e2e浏览器目录父级>/e2e-bin/<taskID>/pieqi.exe（ambient 可执行目录）。
// 源固定、目标配置派生；非沙箱/未构建/未配置给明确 4xx。
func TestPostTaskE2EBin(t *testing.T) {
	env := newG5G6APITestEnv(t, time.Minute)

	browserDir := filepath.Join(t.TempDir(), "e2e-browser")
	if _, err := env.settings.Patch(core.SettingsPatch{E2EBrowserPath: &browserDir}); err != nil {
		t.Fatalf("set e2e_browser_path: %v", err)
	}

	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("fake-pieqi-binary-for-test")
	if err := os.WriteFile(filepath.Join(work, "build", "pieqi.new.exe"), payload, 0o755); err != nil {
		t.Fatal(err)
	}
	task, err := env.store.Create(&model.Task{
		Status: model.TaskRunning, SandboxMode: model.SandboxModeSandbox, WorktreePath: work,
	})
	if err != nil {
		t.Fatal(err)
	}

	post := func(id string) (int, []byte) {
		resp, err := http.Post(env.ts.URL+"/api/tasks/"+id+"/e2e-bin", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// 成功：产物落到配置派生的 ambient 目录，内容一致。
	code, body := post(task.ID)
	if code != http.StatusOK {
		t.Fatalf("status=%d body=%s", code, body)
	}
	dest := filepath.Join(filepath.Dir(browserDir), "e2e-bin", task.ID, "pieqi.exe")
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("promoted binary mismatch: err=%v", err)
	}

	// 未构建 → 409。
	work2 := t.TempDir()
	task2, err := env.store.Create(&model.Task{
		Status: model.TaskRunning, SandboxMode: model.SandboxModeSandbox, WorktreePath: work2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := post(task2.ID); code != http.StatusConflict {
		t.Fatalf("missing build: status=%d want 409", code)
	}

	// 非沙箱 → 400。
	task3, err := env.store.Create(&model.Task{Status: model.TaskRunning, WorktreePath: work})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := post(task3.ID); code != http.StatusBadRequest {
		t.Fatalf("non-sandbox: status=%d want 400", code)
	}

	// 未知任务 → 404。
	if code, _ := post("no-such-task"); code != http.StatusNotFound {
		t.Fatalf("unknown task: status=%d want 404", code)
	}

	// 未配置浏览器目录 → 409。
	empty := ""
	if _, err := env.settings.Patch(core.SettingsPatch{E2EBrowserPath: &empty}); err != nil {
		t.Fatal(err)
	}
	if code, _ := post(task.ID); code != http.StatusConflict {
		t.Fatalf("unconfigured: status=%d want 409", code)
	}
}