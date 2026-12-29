package core

import (
	"strings"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

func extractTask(botID, channel, identity string, msgs ...string) *model.Task {
	evs := make([]model.TaskEvent, 0, len(msgs))
	for i, m := range msgs {
		evs = append(evs, model.TaskEvent{Type: model.EventUser, Text: m, Seq: i + 1, At: time.Now()})
	}
	return &model.Task{
		ID:             "task-" + botID,
		OriginBotID:    botID,
		OriginChannel:  channel,
		OriginIdentity: identity,
		Events:         evs,
	}
}

// AC-11.1 / AC-9.3：门槛（≥4 条且末条 ≥10 字）、显式「记住这个」、冷却、SOUL 不改写。
func TestBotMemoryExtractThresholdAndCooldown(t *testing.T) {
	ms, _ := newTestMemoryStore(t)
	bot := "bot_ext"
	owner := NormalizeOwnerKey("lark", "ou_ext")
	// 预置 SOUL.md，验证提取器不改写。
	_ = ms.WriteFile(bot, MemoryFileSoul, "## 人设\n原始人设\n")
	soulBefore, _ := ms.ReadFile(bot, MemoryFileSoul)

	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	now := base
	ext := NewBotMemoryExtractor(ms)
	ext.SetNow(func() time.Time { return now })

	// 门槛 1：3 条消息不提取。
	if wrote, err := ext.Extract(extractTask(bot, "lark", "ou_ext", "一", "二", "三")); err != nil || wrote {
		t.Fatalf("3 messages: wrote=%v err=%v, want false", wrote, err)
	}
	// 门槛 2：4 条但末条 <10 字符不提取。
	if wrote, err := ext.Extract(extractTask(bot, "lark", "ou_ext", "第一条消息内容", "第二条消息内容", "第三条消息内容", "太短")); err != nil || wrote {
		t.Fatalf("short last: wrote=%v err=%v, want false", wrote, err)
	}
	// 满足门槛：4 条且末条 ≥10 字 → 提取到 PERSONAL + 每日笔记。
	task := extractTask(bot, "lark", "ou_ext",
		"第一条消息内容", "第二条消息内容", "第三条消息内容", "以后回答请都用表格展示")
	wrote, err := ext.Extract(task)
	if err != nil || !wrote {
		t.Fatalf("threshold satisfied: wrote=%v err=%v", wrote, err)
	}
	entries, _ := ms.ListEntries(bot, owner)
	joined := strings.Join(entryTexts(entries), "\n")
	if !strings.Contains(joined, "以后回答请都用表格展示") {
		t.Errorf("extracted fact missing: %q", joined)
	}
	// 每日笔记已追加且不进入注入。
	files, _ := ms.ListFiles(bot)
	hasDaily := false
	for _, f := range files {
		if f.Daily {
			hasDaily = true
		}
	}
	if !hasDaily {
		t.Errorf("daily note not appended after extract")
	}
	inj := ms.BuildInjection(bot, owner)
	if strings.Contains(inj.PersonalText, "以后回答请都用表格展示") {
		// 个人 MEMORY 条目应当被注入（这里是提取结果），但每日笔记原文不应出现「提取：」。
	}
	if strings.Contains(inj.ResidentText, "提取：") || strings.Contains(inj.PersonalText, "提取：") {
		t.Errorf("daily note leaked into injection")
	}

	// 同桶 5 分钟冷却：同一时刻再次提取被跳过。
	if wrote, err := ext.Extract(task); err != nil || wrote {
		t.Fatalf("cooldown: wrote=%v err=%v, want false", wrote, err)
	}
	// 不同 owner 桶不受影响。
	now = base.Add(time.Second)
	if wrote, err := ext.Extract(extractTask(bot, "lark", "ou_other",
		"第一条消息内容", "第二条消息内容", "第三条消息内容", "另一位用户的偏好是简洁")); err != nil || !wrote {
		t.Fatalf("other bucket: wrote=%v err=%v", wrote, err)
	}
	// 冷却结束后可再次提取。
	now = base.Add(MemoryExtractCooldown + time.Second)
	if wrote, err := ext.Extract(task); err != nil || !wrote {
		t.Fatalf("after cooldown: wrote=%v err=%v", wrote, err)
	}

	// 显式「记住这个」绕过门槛（仅 1 条短消息也提取）。
	now = base.Add(20 * time.Minute)
	expTask := extractTask(bot, "lark", "ou_explicit", "记住这个：我偏好表格展示")
	if wrote, err := ext.Extract(expTask); err != nil || !wrote {
		t.Fatalf("explicit remember: wrote=%v err=%v", wrote, err)
	}
	expEntries, _ := ms.ListEntries(bot, NormalizeOwnerKey("lark", "ou_explicit"))
	if !strings.Contains(strings.Join(entryTexts(expEntries), "\n"), "我偏好表格展示") {
		t.Errorf("explicit remember not written: %v", entryTexts(expEntries))
	}
	// AC-11.4：写入条目带 owner、来源、时间戳元数据。
	for _, en := range expEntries {
		if strings.Contains(en.Text, "我偏好表格展示") {
			if en.OwnerKey != "lark:ou_explicit" || en.Source == "" || en.At.IsZero() {
				t.Errorf("entry metadata incomplete: %+v", en)
			}
		}
	}

	// 提取器不改写 SOUL.md（AC-9.3）。
	soulAfter, _ := ms.ReadFile(bot, MemoryFileSoul)
	if soulAfter != soulBefore {
		t.Errorf("extractor modified SOUL.md: %q -> %q", soulBefore, soulAfter)
	}
}

// AC-11.1：异步不阻塞、并发锁、失败容忍。
func TestBotMemoryExtractAsyncLockAndFailure(t *testing.T) {
	ms, _ := newTestMemoryStore(t)
	bot := "bot_async"
	base := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	ext := NewBotMemoryExtractor(ms)
	ext.SetNow(func() time.Time { return base })

	// 异步：OnTaskTerminal 立即返回，提取在 goroutine 中执行。
	gate := make(chan struct{})
	started := make(chan struct{})
	ext.runHook = func() {
		close(started)
		<-gate
	}
	done := make(chan struct{})
	go func() {
		ext.OnTaskTerminal(extractTask(bot, "lark", "ou_async",
			"一", "二", "三", "异步提取的最后一条消息内容"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("OnTaskTerminal blocked caller")
	}
	<-started
	close(gate)
	ext.Wait()
	ext.runHook = nil
	entries, _ := ms.ListEntries(bot, NormalizeOwnerKey("lark", "ou_async"))
	if !strings.Contains(strings.Join(entryTexts(entries), "\n"), "异步提取的最后一条消息内容") {
		t.Errorf("async extraction did not write: %v", entryTexts(entries))
	}

	// 并发锁：同桶提取进行中时第二次调用被跳过。
	ext2 := NewBotMemoryExtractor(ms)
	ext2.SetNow(func() time.Time { return base.Add(10 * time.Minute) })
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	ext2.afterLockHook = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	firstDone := make(chan bool, 1)
	go func() {
		wrote, _ := ext2.Extract(extractTask(bot, "lark", "ou_lock",
			"一", "二", "三", "并发锁测试的第四条消息内容"))
		firstDone <- wrote
	}()
	<-entered
	wrote2, err2 := ext2.Extract(extractTask(bot, "lark", "ou_lock",
		"一", "二", "三", "并发锁测试的第四条消息内容"))
	if err2 != nil || wrote2 {
		t.Fatalf("second concurrent extract should skip: wrote=%v err=%v", wrote2, err2)
	}
	close(release)
	if !<-firstDone {
		t.Fatal("first extract should succeed")
	}

	// 失败容忍：非法 botID 导致写入失败 → Extract 返回 error 不 panic；
	// OnTaskTerminal 记录日志且不向调用方抛错。
	bad := extractTask("../bad", "lark", "ou_x", "一", "二", "三", "失败容忍测试的第四条消息内容")
	if _, err := ext2.Extract(bad); err == nil {
		t.Fatal("invalid bot id should fail extraction")
	}
	ext2.runHook = nil
	ext2.afterLockHook = nil
	ext2.OnTaskTerminal(bad)
	ext2.Wait()
}

// AC-11.1 / AC-9.4：TaskRunner 终态回调路径异步触发提取，任务终态与回复不受影响。
func TestBotMemoryExtractOnTaskTerminalCallback(t *testing.T) {
	ms, _ := newTestMemoryStore(t)
	ext := NewBotMemoryExtractor(ms)
	ext.SetNow(func() time.Time { return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC) })

	ts, _ := newBotTaskStore(t)
	bus := NewEventBus()
	tr := NewTaskRunner(zap.NewNop(), ts, nil, bus, nil, "全局规则", "bypassPermissions", false, "", 0, nil, 0, 2)
	tr.SetBotMemoryExtractor(ext)

	task := extractTask("bot_cb", "lark", "ou_cb",
		"第一条消息内容", "第二条消息内容", "第三条消息内容", "终态回调应提取这条记忆")
	created, err := ts.Create(task)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	tr.completeTask(created.ID, "")
	ext.Wait()
	got, ok := ts.Get(created.ID)
	if !ok || got.Status != model.TaskCompleted {
		t.Fatalf("task status = %v, want completed (extraction failure must not affect task)", got.Status)
	}
	entries, _ := ms.ListEntries("bot_cb", NormalizeOwnerKey("lark", "ou_cb"))
	if !strings.Contains(strings.Join(entryTexts(entries), "\n"), "终态回调应提取这条记忆") {
		t.Errorf("terminal callback did not extract memory: %v", entryTexts(entries))
	}
}
