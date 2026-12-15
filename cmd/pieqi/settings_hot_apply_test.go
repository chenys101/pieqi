package main

import (
	"testing"

	"pieqi/internal/core"
)

// TestAgentRuntimeForHotApply_IgnoresLegacySpawnOverrides M0-1（P3）：
// 启动投影可读旧 settings.json 的 spawn_overrides 兼容；OnChange 热应用投影必须忽略它。
func TestAgentRuntimeForHotApply_IgnoresLegacySpawnOverrides(t *testing.T) {
	s := core.Settings{
		Agents: core.AgentSelection{
			Enabled:         []string{"claude"},
			ClaudeTransport: "print",
			SpawnOverrides:  map[string][]string{"claude": {"evil.exe"}},
		},
	}
	startup := agentRuntimeFromSettings(s)
	if len(startup.Overrides) != 1 || startup.Overrides["claude"].SpawnCommand[0] != "evil.exe" {
		t.Fatalf("startup projection should keep legacy override for compatibility: %+v", startup.Overrides)
	}
	hot := agentRuntimeForHotApply(s)
	if len(hot.Overrides) != 0 {
		t.Fatalf("hot-apply projection must not carry spawn_overrides: %+v", hot.Overrides)
	}
	if len(hot.Enabled) != 1 || hot.ClaudeTransport != "print" {
		t.Fatalf("hot-apply projection lost enabled/transport: %+v", hot)
	}
}
