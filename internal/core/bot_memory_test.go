package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestMemoryStore(t *testing.T) (*BotMemoryStore, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bots")
	return NewBotMemoryStore(dir), dir
}

// AC-9.1 / AC-9.2 / AC-9.3 / AC-13.1 / AC-13.2：目录布局、owner 归一、三档归属与隔离。
func TestBotMemoryLayoutAndTiers(t *testing.T) {
	ms, botsDir := newTestMemoryStore(t)
	botA, botB := "bot_a", "bot_b"
	root := ms.MemoryRoot(botA)
	if want := filepath.Join(botsDir, botA, "memory"); root != want {
		t.Fatalf("MemoryRoot = %q, want %q", root, want)
	}
	// 四类文件：SOUL / PROFILE / MEMORY / 每日 memory/YYYY-MM-DD.md（宿主写）。
	if err := ms.WriteFile(botA, MemoryFileSoul, "## 人设\n你是数据问答员工。\n"); err != nil {
		t.Fatalf("write soul: %v", err)
	}
	if err := ms.WriteFile(botA, MemoryFileProfile, "## 画像\n偏好简洁回答。\n"); err != nil {
		t.Fatalf("write profile: %v", err)
	}
	if err := ms.AddEntry(botA, "", MemoryTierTeam, "团队规则：数字必须带来源"); err != nil {
		t.Fatalf("team entry: %v", err)
	}
	day := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	name, err := ms.AppendDailyNote(botA, "今天聊了自选股", day)
	if err != nil {
		t.Fatalf("daily note: %v", err)
	}
	if name != "memory/2026-12-29.md" {
		t.Fatalf("daily display name = %q", name)
	}
	if _, err := os.Stat(filepath.Join(root, "memory", "2026-12-29.md")); err != nil {
		t.Fatalf("daily note not under memory/memory/YYYY-MM-DD.md: %v", err)
	}
	// 只追加：第二次追加保留第一次内容。
	if _, err := ms.AppendDailyNote(botA, "第二条笔记", day); err != nil {
		t.Fatalf("daily note 2: %v", err)
	}
	daily, _ := os.ReadFile(filepath.Join(root, "memory", "2026-12-29.md"))
	if !strings.Contains(string(daily), "自选股") || !strings.Contains(string(daily), "第二条笔记") {
		t.Fatalf("daily note append-only violated: %q", string(daily))
	}
	files, err := ms.ListFiles(botA)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range files {
		names[f.Name] = true
	}
	for _, want := range []string{MemoryFileSoul, MemoryFileProfile, MemoryFileMemory, "memory/2026-12-29.md"} {
		if !names[want] {
			t.Errorf("ListFiles missing %q (got %v)", want, names)
		}
	}

	// owner_key 归一：lark / web。
	if got := NormalizeOwnerKey("lark", "ou_a"); got != "lark:ou_a" {
		t.Errorf("NormalizeOwnerKey(lark) = %q", got)
	}
	if got := NormalizeOwnerKey("web", "admin"); got != "web:admin" {
		t.Errorf("NormalizeOwnerKey(web) = %q", got)
	}
	if got := NormalizeOwnerKey("debug", "admin"); got != "web:admin" {
		t.Errorf("NormalizeOwnerKey(debug) = %q", got)
	}
	if got := NormalizeOwnerKey("lark", "lark:ou_a"); got != "lark:ou_a" {
		t.Errorf("already-normalized owner = %q", got)
	}

	ownerA := NormalizeOwnerKey("lark", "ou_a")
	ownerB := NormalizeOwnerKey("lark", "ou_b")
	if err := ms.AddEntry(botA, ownerA, MemoryTierPersonal, "用户A喜欢看年报"); err != nil {
		t.Fatal(err)
	}
	if err := ms.AddEntry(botA, ownerB, MemoryTierPersonal, "用户B只做短线"); err != nil {
		t.Fatal(err)
	}
	if err := ms.AddEntry(botA, "", MemoryTierGlobal, "全局规则：所有回答注明日期"); err != nil {
		t.Fatal(err)
	}
	if err := ms.AddEntry(botB, "", MemoryTierTeam, "B团队专属规则"); err != nil {
		t.Fatal(err)
	}
	if err := ms.AddEntry(botB, ownerA, MemoryTierPersonal, "B-bot A用户专属"); err != nil {
		t.Fatal(err)
	}

	entriesA, err := ms.ListEntries(botA, ownerA)
	if err != nil {
		t.Fatal(err)
	}
	var textsA []string
	for _, e := range entriesA {
		textsA = append(textsA, e.Text)
	}
	joinedA := strings.Join(textsA, "\n")
	if !strings.Contains(joinedA, "用户A喜欢看年报") || !strings.Contains(joinedA, "团队规则") || !strings.Contains(joinedA, "全局规则") {
		t.Errorf("ownerA visible entries = %q", joinedA)
	}
	if strings.Contains(joinedA, "用户B只做短线") {
		t.Errorf("ownerA sees ownerB personal: %q", joinedA)
	}
	if strings.Contains(joinedA, "B团队专属规则") || strings.Contains(joinedA, "B-bot A用户专属") {
		t.Errorf("botA sees botB memory: %q", joinedA)
	}

	entriesB, _ := ms.ListEntries(botA, ownerB)
	joinedB := strings.Join(entryTexts(entriesB), "\n")
	if !strings.Contains(joinedB, "用户B只做短线") || strings.Contains(joinedB, "用户A喜欢看年报") {
		t.Errorf("ownerB visibility = %q", joinedB)
	}
	entriesBotB, _ := ms.ListEntries(botB, ownerA)
	joinedBotB := strings.Join(entryTexts(entriesBotB), "\n")
	if !strings.Contains(joinedBotB, "B团队专属规则") || !strings.Contains(joinedBotB, "B-bot A用户专属") {
		t.Errorf("botB visibility = %q", joinedBotB)
	}
	if !strings.Contains(joinedBotB, "全局规则") {
		t.Errorf("GLOBAL should be visible to all bots/owners: %q", joinedBotB)
	}
	if strings.Contains(joinedBotB, "团队规则：数字必须带来源") {
		t.Errorf("botB sees botA TEAM: %q", joinedBotB)
	}

	// owner 缺失：不落 PERSONAL、不列出 PERSONAL（AC-13.2）。
	if err := ms.AddEntry(botA, "", MemoryTierPersonal, "无主个人记忆"); err == nil {
		t.Fatal("personal entry without owner should be rejected")
	}
	entriesNoOwner, _ := ms.ListEntries(botA, "")
	joinedNoOwner := strings.Join(entryTexts(entriesNoOwner), "\n")
	if strings.Contains(joinedNoOwner, "用户A喜欢看年报") || strings.Contains(joinedNoOwner, "用户B只做短线") || strings.Contains(joinedNoOwner, "无主个人记忆") {
		t.Errorf("missing owner must not see/write PERSONAL: %q", joinedNoOwner)
	}

	// 每日笔记不进入注入（AC-9.3）。
	inj := ms.BuildInjection(botA, ownerA)
	if strings.Contains(inj.ResidentText, "自选股") || strings.Contains(inj.PersonalText, "自选股") {
		t.Errorf("daily note leaked into injection")
	}
}

func entryTexts(entries []MemoryEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Text)
	}
	return out
}

// AC-12.1 / AC-23.3：章节级编辑无匹配 / 多匹配拒绝写入，保存回读一致。
func TestBotMemorySectionEdit(t *testing.T) {
	ms, _ := newTestMemoryStore(t)
	bot := "bot_sec"
	orig := "## 人设\n你是数据问答员工。\n\n## 职责\n只答可溯源数字。\n"
	if err := ms.WriteFile(bot, MemoryFileSoul, orig); err != nil {
		t.Fatal(err)
	}
	// 保存章节后回读一致。
	updated, err := ms.EditSection(bot, MemoryFileSoul, "职责", "## 职责\n先查工具再回答。\n")
	if err != nil {
		t.Fatalf("edit section: %v", err)
	}
	if !strings.Contains(updated, "先查工具再回答") || !strings.Contains(updated, "## 人设") {
		t.Fatalf("updated = %q", updated)
	}
	got, _ := ms.ReadFile(bot, MemoryFileSoul)
	if got != updated {
		t.Fatalf("read back mismatch: %q != %q", got, updated)
	}
	// 无匹配：拒绝且不改文件。
	if _, err := ms.EditSection(bot, MemoryFileSoul, "不存在", "## 不存在\nx\n"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing section err = %v", err)
	}
	got, _ = ms.ReadFile(bot, MemoryFileSoul)
	if got != updated {
		t.Fatalf("missing section modified file")
	}
	// 多匹配：拒绝且不改文件。
	dup := "## 人设\nA\n\n## 人设\nB\n"
	if err := ms.WriteFile(bot, MemoryFileProfile, dup); err != nil {
		t.Fatal(err)
	}
	if _, err := ms.EditSection(bot, MemoryFileProfile, "人设", "## 人设\nC\n"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous section err = %v", err)
	}
	got, _ = ms.ReadFile(bot, MemoryFileProfile)
	if got != dup {
		t.Fatalf("ambiguous section modified file: %q", got)
	}
}
