package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 设置项 e2e_browser_path：绝对路径校验、显式清空可持久（与 DefaultProjectPath 同纪律）。
func TestSettings_E2EBrowserPath_PatchAndClearSticks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := NewSettingsStore(path)
	if err != nil {
		t.Fatal(err)
	}

	// 相对路径拒绝。
	rel := "relative/dir"
	if _, err := s.Patch(SettingsPatch{E2EBrowserPath: &rel}); err == nil {
		t.Fatal("relative e2e_browser_path must be rejected")
	}

	// 绝对路径接受（不要求目录已存在：预装可能后置）。
	abs := filepath.Join(t.TempDir(), "e2e-browser")
	next, err := s.Patch(SettingsPatch{E2EBrowserPath: &abs})
	if err != nil {
		t.Fatalf("absolute path must be accepted: %v", err)
	}
	if next.E2EBrowserPath != filepath.Clean(abs) {
		t.Fatalf("E2EBrowserPath=%q want %q", next.E2EBrowserPath, abs)
	}

	// 显式清空落盘后重启不回弹（JSON 里键必须在）。
	empty := ""
	if _, err := s.Patch(SettingsPatch{E2EBrowserPath: &empty}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		t.Fatal(err)
	}
	if _, ok := probe["e2e_browser_path"]; !ok {
		t.Fatal("e2e_browser_path key must persist on explicit clear (no omitempty)")
	}
	s2, err := NewSettingsStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Get().E2EBrowserPath != "" {
		t.Fatalf("cleared path must stick across reload, got %q", s2.Get().E2EBrowserPath)
	}

	// nil = 不修改。
	if _, err := s2.Patch(SettingsPatch{E2EBrowserPath: &abs}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Patch(SettingsPatch{}); err != nil {
		t.Fatal(err)
	}
	if s2.Get().E2EBrowserPath != filepath.Clean(abs) {
		t.Fatal("nil patch must not modify e2e_browser_path")
	}
}