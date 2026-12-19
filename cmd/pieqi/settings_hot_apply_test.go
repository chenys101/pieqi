package main

import (
	"testing"

	"pieqi/internal/core"
)

// TestAgentRuntimeForHotApply_IgnoresLegacySpawnOverrides M0-1（P3）：
// 启动投影与 OnChange 热应用投影都不得携带旧 settings.json 的 spawn_overrides。
func TestAgentRuntimeForHotApply_IgnoresLegacySpawnOverrides(t *testing.T) {
	s := core.Settings{
		Agents: core.AgentSelection{
			Enabled:         []string{"claude"},
			ClaudeTransport: "print",
			SpawnOverrides:  map[string][]string{"claude": {"evil.exe"}},
		},
	}
	startup := agentRuntimeFromSettings(s)
	if len(startup.Overrides) != 0 {
		t.Fatalf("startup projection must not carry legacy spawn_overrides: %+v", startup.Overrides)
	}
	if len(startup.Enabled) != 1 || startup.ClaudeTransport != "print" {
		t.Fatalf("startup projection lost enabled/transport: %+v", startup)
	}
	hot := agentRuntimeForHotApply(s)
	if len(hot.Overrides) != 0 {
		t.Fatalf("hot-apply projection must not carry spawn_overrides: %+v", hot.Overrides)
	}
	if len(hot.Enabled) != 1 || hot.ClaudeTransport != "print" {
		t.Fatalf("hot-apply projection lost enabled/transport: %+v", hot)
	}
}
