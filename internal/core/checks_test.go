// checks_test.go P1 Checks 单测：事件流派生 + CheckRunner 重跑。
package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// checkEvents 构造带 Bash check 的事件流。
func checkEvents(t *testing.T, cmds ...[3]any) []model.TaskEvent {
	t.Helper()
	var events []model.TaskEvent
	seq := 0
	add := func(ev model.TaskEvent) model.TaskEvent {
		seq++
		ev.Seq = seq
		ev.At = time.Now()
		events = append(events, ev)
		return ev
	}
	add(model.TaskEvent{Type: model.EventUser, Text: "run tests"})
	for _, c := range cmds {
		// c: [command string, toolUseID string, resultIsError bool]
		cmd := c[0].(string)
		id := c[1].(string)
		isErr := c[2].(bool)
		input, _ := json.Marshal(map[string]string{"command": cmd})
		add(model.TaskEvent{Type: model.EventToolUse, ToolName: "Bash", ToolUseID: id, Input: input})
		add(model.TaskEvent{Type: model.EventToolResult, ToolUseID: id, Result: "done\nexit 0", IsError: isErr})
	}
	return events
}

func TestDeriveChecks_PatternAndResult(t *testing.T) {
	events := checkEvents(t,
		[3]any{"npm test", "tu1", false},
		[3]any{"npm run dev", "tu2", false},     // 非 check：排除
		[3]any{"go vet ./...", "tu3", true},     // go 工具链：纳入且 failed
		[3]any{"ls -la", "tu4", false},          // 非 check：排除
		[3]any{"cd web && npm run build", "tu5", false}, // cd 前缀：纳入
	)

	checks := DeriveChecks(events)
	if len(checks) != 3 {
		t.Fatalf("expect 3 checks, got %d: %+v", len(checks), checks)
	}
	byID := map[string]Check{}
	for _, ck := range checks {
		byID[ck.ID] = ck
	}
	if ck := byID["tu1"]; ck.Status != CheckSuccess || ck.Turn != 1 || ck.Origin != "agent" {
		t.Fatalf("tu1: %+v", ck)
	}
	if ck := byID["tu3"]; ck.Status != CheckFailed {
		t.Fatalf("tu3 should be failed: %+v", ck)
	}
	if ck := byID["tu5"]; ck.Status != CheckSuccess {
		t.Fatalf("tu5 (cd prefix): %+v", ck)
	}
	if _, ok := byID["tu2"]; ok {
		t.Fatal("npm run dev should not be a check")
	}
	if _, ok := byID["tu4"]; ok {
		t.Fatal("ls should not be a check")
	}
}

func TestDeriveChecks_PendingWithoutResult(t *testing.T) {
	input, _ := json.Marshal(map[string]string{"command": "npm test"})
	events := []model.TaskEvent{
		{Seq: 1, Type: model.EventUser, Text: "go"},
		{Seq: 2, Type: model.EventToolUse, ToolName: "Bash", ToolUseID: "tu9", Input: input},
	}
	checks := DeriveChecks(events)
	if len(checks) != 1 || checks[0].Status != CheckPending {
		t.Fatalf("pending check: %+v", checks)
	}
}

func TestCheckRunner_RerunLifecycle(t *testing.T) {
	// 目录落在 build/（可写、不依赖系统 Temp）：沙箱不可用 TMP 时 t.TempDir 会 t.Fatal。
	dir, err := os.MkdirTemp(testTempBase(t), "pieqi-checkrunner-*")
	if err != nil {
		t.Skipf("无法创建临时目录（环境限制）：%v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	task := &model.Task{ID: "t1", WorktreePath: dir, Status: model.TaskCompleted}
	cr := NewCheckRunner(zap.NewNop(), filepath.Join(dir, "checks"))

	// 成功路径：echo
	ck, err := cr.Rerun(task, "src1", "echo hi", "echo hi")
	if err != nil {
		t.Fatal(err)
	}
	if ck.Status != CheckRunning {
		t.Fatalf("should start running: %+v", ck)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cr.List(task.ID)[0].Status != CheckRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	list := cr.List(task.ID)
	if len(list) != 1 || list[0].Status != CheckSuccess {
		// 前提：本机能 fork 一个正常的 sh。受限令牌/沙箱下 msys sh 建不了
		// \BaseNamedObjects\msys-2.0S5-* 共享内存对象，exit=0xC0000022；
		// 那是宿主限制，不是 CheckRunner 的缺陷。只认硬签名才跳过，
		// 其它失败（含 echo 自身非零退出）照常报红。
		if len(list) == 1 && list[0].Status == CheckFailed {
			if why := shellUnavailableReason(list[0]); why != "" {
				t.Skipf("环境起不了 sh（%s），跳过：原始输出 %q", why, list[0].Output)
			}
		}
		t.Fatalf("rerun result: %+v", list)
	}
	if list[0].Output == "" {
		t.Fatal("output should be captured")
	}

	// 失败路径：exit 3 → exit code 记录
	ck2, err := cr.Rerun(task, "src2", "exit 3", "exit 3")
	if err != nil {
		t.Fatal(err)
	}
	_ = ck2
	deadline = time.Now().Add(5 * time.Second)
	var final *Check
	for time.Now().Before(deadline) {
		for _, c := range cr.List(task.ID) {
			if c.Origin == "rerun" && c.ExitCode == 3 {
				cc := c
				final = &cc
			}
		}
		if final != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if final == nil || final.Status != CheckFailed {
		t.Fatalf("failed rerun: %+v", final)
	}

	// 记录落盘（新进程可读）
	if _, err := os.Stat(filepath.Join(dir, "checks", "t1", "checks.json")); err != nil {
		t.Fatalf("persisted: %v", err)
	}
	// 防重：同源已在跑 → 报错（用一个长命令占住）
	go func() { _, _ = cr.Rerun(task, "src3", "sleep 1", "sleep 1") }()
	time.Sleep(50 * time.Millisecond)
	if _, err := cr.Rerun(task, "src3", "sleep 1", "sleep 1"); err == nil {
		t.Fatal("same-source rerun should be rejected while running")
	}
}

// shellUnavailableReason 识别「宿主根本起不了 sh」的失败签名，用来把环境限制
// 与真实重跑结果区分开（只认硬签名，避免把命令自身的失败洗成环境问题）：
//   - 0xC0000022：STATUS_ACCESS_DENIED，msys/cygwin 建共享内存对象被拒；
//   - NtCreateDirectoryObject：同上的错误原文调用点；
//   - fork 拒绝：进程/句柄配额受限时的经典形态。
func shellUnavailableReason(ck Check) string {
	const statusAccessDenied = 0xC0000022
	switch {
	case uint32(ck.ExitCode) == statusAccessDenied:
		return "exit 0xC0000022 STATUS_ACCESS_DENIED"
	case strings.Contains(ck.Output, "NtCreateDirectoryObject"):
		return "NtCreateDirectoryObject"
	case strings.Contains(ck.Output, "fork: retry:"), strings.Contains(ck.Output, "can't fork"):
		return "fork refused"
	}
	return ""
}
