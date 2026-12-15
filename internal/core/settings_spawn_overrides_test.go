package core

import (
	"os"
	"path/filepath"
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
