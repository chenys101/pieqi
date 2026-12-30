package core

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// 异步提取门槛与冷却（AC-11.1）。
const (
	// MemoryExtractMinMessages 触发提取的最少消息条数（≥4）。
	MemoryExtractMinMessages = 4
	// MemoryExtractMinLastChars 末条消息最短字符数（≥10）。
	MemoryExtractMinLastChars = 10
	// MemoryExtractCooldown 同桶冷却时间（5 分钟）。
	MemoryExtractCooldown = 5 * time.Minute
)

// BotMemoryExtractor 在任务终态后异步提取记忆（规则 + 摘要，不烧模型）。
//
// 约束（AC-11.1 / AC-9.3 / AC-9.4）：
//   - 异步执行：不阻塞任务回执 / 推送路径；
//   - 失败容忍：提取失败不影响任务状态与回复（仅记日志）；
//   - 门槛：≥4 条消息且末条 ≥10 字符；显式「记住这个」绕过门槛；
//   - 同桶（bot + owner）5 分钟冷却 + 并发锁；
//   - 每日笔记只追加；SOUL.md 只由人工/模板写，提取器不改写。
type BotMemoryExtractor struct {
	store    *BotMemoryStore
	logger   *zap.Logger
	now      func() time.Time
	cooldown time.Duration

	mu      sync.Mutex
	running map[string]bool
	lastRun map[string]time.Time
	wg      sync.WaitGroup

	// runHook 仅供测试观测异步调度（nil = 无）。
	runHook func()
	// afterLockHook 仅供测试在持锁期间阻塞以验证并发锁（nil = 无）。
	afterLockHook func()
}

// NewBotMemoryExtractor 绑定记忆存储。
func NewBotMemoryExtractor(store *BotMemoryStore) *BotMemoryExtractor {
	return &BotMemoryExtractor{
		store:    store,
		logger:   zap.NewNop(),
		now:      time.Now,
		cooldown: MemoryExtractCooldown,
		running:  make(map[string]bool),
		lastRun:  make(map[string]time.Time),
	}
}

// SetLogger 注入日志器。
func (e *BotMemoryExtractor) SetLogger(l *zap.Logger) {
	if e != nil && l != nil {
		e.logger = l
	}
}

// SetNow 仅供测试注入时钟。
func (e *BotMemoryExtractor) SetNow(fn func() time.Time) {
	if e != nil && fn != nil {
		e.now = fn
	}
}

// SetCooldown 仅供测试调整冷却窗口。
func (e *BotMemoryExtractor) SetCooldown(d time.Duration) {
	if e != nil {
		e.cooldown = d
	}
}

// Wait 等待所有在途异步提取结束（测试 / 优雅退出用）。
func (e *BotMemoryExtractor) Wait() {
	if e != nil {
		e.wg.Wait()
	}
}

// OnTaskTerminal 任务终态入口：立即返回，提取在独立 goroutine 中完成。
// 仅处理带 OriginBotID 的 bot 任务。
func (e *BotMemoryExtractor) OnTaskTerminal(task *model.Task) {
	if e == nil || e.store == nil || task == nil || task.OriginBotID == "" {
		return
	}
	// 快照任务，避免终态之后任务对象继续变化造成数据竞争。
	cp := *task
	if len(task.Events) > 0 {
		cp.Events = append([]model.TaskEvent(nil), task.Events...)
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				e.logger.Warn("memory extract panic recovered",
					zap.String("task", cp.ID), zap.Any("panic", r))
			}
		}()
		if e.runHook != nil {
			e.runHook()
		}
		if _, err := e.Extract(&cp); err != nil {
			e.logger.Warn("memory extract failed",
				zap.String("task", cp.ID), zap.String("bot", cp.OriginBotID), zap.Error(err))
		}
	}()
}

func extractTaskMessages(task *model.Task) []string {
	if task == nil {
		return nil
	}
	var msgs []string
	hasAssistantText := false
	for _, ev := range task.Events {
		switch ev.Type {
		case model.EventUser:
			if s := strings.TrimSpace(ev.Text); s != "" {
				msgs = append(msgs, s)
			}
		case model.EventText:
			if s := strings.TrimSpace(ev.Text); s != "" {
				msgs = append(msgs, s)
				hasAssistantText = true
			}
		}
	}
	if out := strings.TrimSpace(task.Output); out != "" && !hasAssistantText {
		msgs = append(msgs, out)
	}
	if len(msgs) == 0 {
		if content := extractPromptUserContent(task.Prompt); content != "" {
			msgs = append(msgs, content)
		}
	}
	return msgs
}

func extractPromptUserContent(prompt string) string {
	const marker = "--- 用户消息 ---\n"
	if i := strings.Index(prompt, marker); i >= 0 {
		return strings.TrimSpace(prompt[i+len(marker):])
	}
	return strings.TrimSpace(prompt)
}

func detectExplicitRemember(messages []string) (string, bool) {
	for _, m := range messages {
		if i := strings.Index(m, "记住这个"); i >= 0 {
			rest := strings.TrimSpace(m[i+len("记住这个"):])
			rest = strings.TrimLeft(rest, "：:，,。. \t\r\n")
			if rest == "" {
				rest = strings.TrimSpace(m)
			}
			return rest, true
		}
	}
	return "", false
}

func lastUserMessage(messages []string) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if strings.TrimSpace(messages[i]) != "" {
			return messages[i]
		}
	}
	return ""
}

func memoryTruncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max <= 0 || len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

// Extract 同步执行一次提取；返回是否实际写入记忆。
// OnTaskTerminal 在 goroutine 中调用它；单测可直接调用以获得确定性。
func (e *BotMemoryExtractor) Extract(task *model.Task) (bool, error) {
	if e == nil || e.store == nil || task == nil || task.OriginBotID == "" {
		return false, nil
	}
	messages := extractTaskMessages(task)
	explicitText, explicit := detectExplicitRemember(messages)
	if !explicit {
		if len(messages) < MemoryExtractMinMessages {
			return false, nil
		}
		last := strings.TrimSpace(messages[len(messages)-1])
		if len([]rune(last)) < MemoryExtractMinLastChars {
			return false, nil
		}
	}
	ownerKey := NormalizeOwnerKey(task.OriginChannel, task.OriginIdentity)
	bucket := task.OriginBotID + "|" + ownerKey
	now := e.now()

	e.mu.Lock()
	if e.running[bucket] {
		e.mu.Unlock()
		return false, nil // 同桶并发锁：跳过
	}
	if !explicit {
		if last, ok := e.lastRun[bucket]; ok && now.Sub(last) < e.cooldown {
			e.mu.Unlock()
			return false, nil // 同桶 5 分钟冷却
		}
	}
	e.running[bucket] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.running, bucket)
		e.mu.Unlock()
	}()
	if e.afterLockHook != nil {
		e.afterLockHook()
	}

	fact := explicitText
	if fact == "" {
		if u := lastUserMessage(messages); u != "" {
			fact = u
		} else if len(messages) > 0 {
			fact = messages[len(messages)-1]
		}
	}
	fact = memoryTruncateRunes(fact, 200)
	if fact == "" {
		return false, nil
	}

	// 每日笔记：只追加，不进入注入。
	if _, err := e.store.AppendDailyNote(task.OriginBotID, "提取："+fact, now); err != nil {
		return false, fmt.Errorf("append daily note: %w", err)
	}
	// 默认进 PERSONAL；owner 缺失时不落 PERSONAL（AC-13.2）。
	if ownerKey != "" {
		source := "extract"
		if explicit {
			source = "remember"
		}
		if err := e.store.AddEntryWithSource(task.OriginBotID, ownerKey, MemoryTierPersonal, fact, source); err != nil {
			return false, fmt.Errorf("write personal memory: %w", err)
		}
	}
	// SOUL.md 永远不由提取器改写（AC-9.3）。
	e.mu.Lock()
	e.lastRun[bucket] = now
	e.mu.Unlock()
	return true, nil
}
