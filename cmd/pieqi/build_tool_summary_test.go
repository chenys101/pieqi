package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBuildToolSummary_PS M0-6（P5）：PowerShell 工具输入同样带 command 字段，
// 摘要应与 Bash 一致提取命令而非落到通用 map 打印。
func TestBuildToolSummary_PS(t *testing.T) {
	raw, _ := json.Marshal(map[string]string{"command": "Get-ChildItem -Force"})
	got := buildToolSummary("PowerShell", raw)
	want := "PowerShell: Get-ChildItem -Force"
	if got != want {
		t.Fatalf("buildToolSummary = %q, want %q", got, want)
	}
	long := strings.Repeat("a", 250)
	rawLong, _ := json.Marshal(map[string]string{"command": long})
	gotLong := buildToolSummary("PowerShell", rawLong)
	if !strings.HasSuffix(gotLong, "...") || len(gotLong) > 230 {
		t.Fatalf("long command should be truncated: len=%d", len(gotLong))
	}
}
