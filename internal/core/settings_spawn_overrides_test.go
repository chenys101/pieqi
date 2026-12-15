package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSettingsStore_LegacySpawnOverridesLoadCompatible M0-1（P3）：旧 settings.json
// 里的 agents.spawn_overrides 仍能加载（不因字段被禁而启动失败），但运行期 Patch
// 不得再写入/热改它。
func TestSettingsStore_LegacySpawnOverridesLoadCompatible(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	legacy := `{
  "agents": {
    "enabled": ["claude", "qoder"],
    "spawn_overrides": {"qoder": ["qodercli", "--acp", "-m", "legacy"]}
  }
}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	s, err := NewSettingsStore(path)
	if err != nil {
		t.Fatalf("legacy settings.json should still load: %v", err)
	}
	got := s.Get()
	if got.Agents.SpawnOverrides["qoder"] == nil || len(got.Agents.SpawnOverrides["qoder"]) != 4 {
		t.Fatalf("legacy spawn_overrides not loaded for compatibility: %+v", got.Agents.SpawnOverrides)
	}
	// 加载期必须产生告警说明该字段已忽略（main 启动时打 WARN）。
	foundWarn := false
	for _, d := range s.Deprecations() {
		if strings.Contains(d, "spawn_overrides") && strings.Contains(d, "已忽略") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("legacy spawn_overrides must produce a deprecation warning, got %v", s.Deprecations())
	}

	// Patch 带 spawn_overrides 必须拒绝，且不改内存态。
	bad := AgentSelection{
		Enabled:        []string{"claude"},
		SpawnOverrides: map[string][]string{"claude": {"evil.exe"}},
	}
	before := s.Get()
	if _, err := s.Patch(SettingsPatch{Agents: &bad}); err == nil {
		t.Fatal("Patch with spawn_overrides must be rejected")
	}
	if gotAfter := s.Get(); gotAfter.Agents.SpawnOverrides["qoder"] == nil {
		t.Fatalf("failed patch must not mutate state: %+v", gotAfter.Agents)
	}
	if before.Agents.SpawnOverrides["qoder"][0] != "qodercli" {
		t.Fatalf("unexpected legacy value: %+v", before.Agents.SpawnOverrides)
	}
}

// TestSettingsStore_PatchEmptySpawnOverridesPreservesLegacy M0-1：空 map / 省略该字段
// 都不得隐式清空已加载的旧兼容数据。
func TestSettingsStore_PatchEmptySpawnOverridesPreservesLegacy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	legacy := `{"agents":{"enabled":["claude","qoder"],"spawn_overrides":{"qoder":["qodercli"]}}}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	s, err := NewSettingsStore(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	empty := AgentSelection{Enabled: []string{"claude"}, SpawnOverrides: map[string][]string{}}
	if _, err := s.Patch(SettingsPatch{Agents: &empty}); err != nil {
		t.Fatalf("patch with empty spawn_overrides map should be accepted: %v", err)
	}
	if got := s.Get().Agents.SpawnOverrides["qoder"]; len(got) != 1 || got[0] != "qodercli" {
		t.Fatalf("empty map must not clear legacy spawn_overrides: %+v", s.Get().Agents.SpawnOverrides)
	}
	// 省略 SpawnOverrides 的普通 agents 补丁也不得清空旧兼容数据。
	plain := AgentSelection{Enabled: []string{"claude"}}
	if _, err := s.Patch(SettingsPatch{Agents: &plain}); err != nil {
		t.Fatalf("plain patch: %v", err)
	}
	if got := s.Get().Agents.SpawnOverrides["qoder"]; len(got) != 1 || got[0] != "qodercli" {
		t.Fatalf("plain agents patch must not clear legacy spawn_overrides: %+v", s.Get().Agents.SpawnOverrides)
	}
}
