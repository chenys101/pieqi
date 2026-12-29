package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// sandboxConfinedWrite 模拟沙箱任务内的文件写入边界：只允许写 workdir 内，
// 宿主 ~/.pieqi/bots/<id>/memory/ 不在写根内 → 拒绝（out_of_lease 语义）。
func sandboxConfinedWrite(workdir, path, content string) error {
	rel, err := filepath.Rel(workdir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errors.New("out_of_lease: path outside sandbox write roots")
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

// AC-9.4 / AC-31.1：沙箱任务内写记忆目录失败（负向）；记忆落盘只在宿主完成回调路径发生，
// 不依赖沙箱对 ~/.pieqi 的读写权限。
func TestBotMemorySandboxWriteDeniedHostWritesOutsideSandbox(t *testing.T) {
	ms, botsDir := newTestMemoryStore(t)
	bot := "bot_sb"
	workdir := t.TempDir()
	memRoot := ms.MemoryRoot(bot)
	if !strings.HasPrefix(filepath.Clean(memRoot), filepath.Clean(botsDir)) {
		t.Fatalf("memory root %q not under bots dir %q", memRoot, botsDir)
	}

	// 负向：沙箱内写记忆目录失败。
	target := filepath.Join(memRoot, MemoryFileMemory)
	if err := sandboxConfinedWrite(workdir, target, "- 沙箱内写入\n"); err == nil {
		t.Fatal("sandbox write to host memory dir should be denied")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("denied sandbox write still created file: %v", err)
	}
	if err := sandboxConfinedWrite(workdir, filepath.Join(memRoot, "memory", "2026-12-29.md"), "- x\n"); err == nil {
		t.Fatal("sandbox write to daily note should be denied")
	}

	// 正向：宿主进程写同一记忆目录成功（不依赖沙箱权限）。
	if err := ms.AddEntry(bot, NormalizeOwnerKey("lark", "ou_sb"), MemoryTierPersonal, "宿主写入的个人记忆"); err != nil {
		t.Fatalf("host write memory failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ms.PersonalDir(bot, NormalizeOwnerKey("lark", "ou_sb")), MemoryFileMemory)); err != nil {
		t.Fatalf("host-written personal memory missing: %v", err)
	}

	// 宿主机在沙箱任务完成回调路径落盘：即使任务 SandboxMode=sandbox，
	// 提取由宿主 TaskRunner 完成，写盘成功（AC-9.4 hostWritesMemoryOutsideSandbox）。
	ext := NewBotMemoryExtractor(ms)
	ext.SetNow(func() time.Time { return time.Date(2026, 12, 29, 13, 0, 0, 0, time.UTC) })
	ts, _ := newBotTaskStore(t)
	tr := NewTaskRunner(zap.NewNop(), ts, nil, NewEventBus(), nil, "全局规则", "bypassPermissions", false, "", 0, nil, 0, 2)
	tr.SetBotMemoryExtractor(ext)
	task := &model.Task{
		ID:             "task-sb",
		Source:         model.SourceIM,
		SandboxMode:    model.SandboxModeSandbox,
		OriginBotID:    bot,
		OriginChannel:  "lark",
		OriginIdentity: "ou_sandbox",
		Events: []model.TaskEvent{
			{Type: model.EventUser, Text: "一", Seq: 1},
			{Type: model.EventUser, Text: "二", Seq: 2},
			{Type: model.EventUser, Text: "三", Seq: 3},
			{Type: model.EventUser, Text: "沙箱任务完成后的宿主落盘记忆", Seq: 4},
		},
	}
	created, err := ts.Create(task)
	if err != nil {
		t.Fatal(err)
	}
	tr.completeTask(created.ID, "")
	ext.Wait()
	entries, _ := ms.ListEntries(bot, NormalizeOwnerKey("lark", "ou_sandbox"))
	if !strings.Contains(strings.Join(entryTexts(entries), "\n"), "沙箱任务完成后的宿主落盘记忆") {
		t.Errorf("host terminal callback did not write memory for sandbox task: %v", entryTexts(entries))
	}
	// 记忆注入由宿主读取同一 store，不依赖沙箱读宿主记忆文件。
	inj := ms.BuildInjection(bot, NormalizeOwnerKey("lark", "ou_sandbox"))
	if !strings.Contains(inj.PersonalText, "沙箱任务完成后的宿主落盘记忆") {
		t.Errorf("host injection missing sandbox task memory: %q", inj.PersonalText)
	}
}
