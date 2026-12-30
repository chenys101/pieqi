package core

import (
	"math"
	"sort"
	"strings"
	"time"

	"pieqi/internal/model"
)

// 员工 P1-C：最近活动 / 成功率与渠道健康（AC-21.1 / AC-21.2）。

const (
	// DefaultActivityLimit 最近活动默认统计的终态任务条数（原型示例「近 25 条」）。
	DefaultActivityLimit = 20
	// MaxActivityLimit 单次查询上限，防止一次拉全库。
	MaxActivityLimit = 100
	// DefaultReconnectWindow 最近重连窗口（15 分钟）。
	DefaultReconnectWindow = 15 * time.Minute
)

// BotActivityItem 最近活动里的一条任务终态摘要。
type BotActivityItem struct {
	ID         string           `json:"id"`
	Status     model.TaskStatus `json:"status"`
	Channel    string           `json:"channel"`
	Source     string           `json:"source"`
	SourceName string           `json:"source_name"`
	Title      string           `json:"title,omitempty"`
	Success    bool             `json:"success"`
	UpdatedAt  time.Time        `json:"updated_at"`
	FinishedAt *time.Time       `json:"finished_at,omitempty"`
}

// BotActivityStats 按员工统计最近 N 条任务终态（AC-21.1）。
//
// 口径：只按 OriginBotID 归属过滤；Web 对话（OriginChannel=web）与飞书
// （OriginChannel=lark）同口径计入，debug 任务也**不隔离**（NoDebugIsolation=true）。
type BotActivityStats struct {
	BotID            string            `json:"bot_id"`
	Window           int               `json:"window"` // 最近 N 条
	Total            int               `json:"total"`
	Success          int               `json:"success"`
	Completed        int               `json:"completed"`
	Failed           int               `json:"failed"`
	Cancelled        int               `json:"cancelled"`
	SuccessRate      float64           `json:"success_rate"`       // 百分比 0..100
	SuccessRateRatio float64           `json:"success_rate_ratio"` // 0..1
	Sources          map[string]int    `json:"sources"`            // web / lark / ...
	WebCount         int               `json:"web_count"`
	FeishuCount      int               `json:"feishu_count"`
	IMCount          int               `json:"im_count"`
	SourceBadges     []string          `json:"source_badges"`
	Tasks            []BotActivityItem `json:"tasks"`
	NoDebugIsolation bool              `json:"no_debug_isolation"`
	DebugIsolated    bool              `json:"debug_isolated"`
	DebugCount       int               `json:"debug_count"`
}

// BotActivity 是 BotActivityStats 的别名（对外 JSON / 测试命名）。
type BotActivity = BotActivityStats

// activitySourceKey 归一来源键：web / lark / 其它原样小写。
func activitySourceKey(channel string) string {
	c := strings.ToLower(strings.TrimSpace(channel))
	if c == "" {
		return "unknown"
	}
	return c
}

// activitySourceName 来源徽标文案（Web 对话 / 飞书）。
func activitySourceName(key string) string {
	switch key {
	case "web":
		return "Web 对话"
	case "lark":
		return "飞书"
	case "unknown":
		return "未知来源"
	default:
		return key
	}
}

func taskTerminalTime(t *model.Task) time.Time {
	if t == nil {
		return time.Time{}
	}
	if t.FinishedAt != nil && !t.FinishedAt.IsZero() {
		return *t.FinishedAt
	}
	if !t.UpdatedAt.IsZero() {
		return t.UpdatedAt
	}
	return t.CreatedAt
}

func normalizeActivityLimit(limit int) int {
	if limit <= 0 {
		return DefaultActivityLimit
	}
	if limit > MaxActivityLimit {
		return MaxActivityLimit
	}
	return limit
}

// BuildBotActivity 按员工统计最近 N 条任务终态（纯函数，便于单测）。
func BuildBotActivity(botID string, tasks []*model.Task, limit int) BotActivityStats {
	window := normalizeActivityLimit(limit)
	out := BotActivityStats{
		BotID:            botID,
		Window:           window,
		Sources:          map[string]int{},
		Tasks:            []BotActivityItem{},
		NoDebugIsolation: true,
		DebugIsolated:    false,
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return out
	}

	var picked []*model.Task
	for _, t := range tasks {
		if t == nil || t.OriginBotID != botID || !isTerminalTaskStatus(t.Status) {
			continue
		}
		picked = append(picked, t)
	}
	sort.SliceStable(picked, func(i, j int) bool {
		ti, tj := taskTerminalTime(picked[i]), taskTerminalTime(picked[j])
		if ti.Equal(tj) {
			return picked[i].ID > picked[j].ID
		}
		return ti.After(tj)
	})
	if len(picked) > window {
		picked = picked[:window]
	}

	out.Total = len(picked)
	for _, t := range picked {
		key := activitySourceKey(t.OriginChannel)
		out.Sources[key]++
		switch key {
		case "web":
			out.WebCount++
		case "lark":
			out.FeishuCount++
			out.IMCount++
		case "debug":
			out.DebugCount++
		}
		success := t.Status == model.TaskCompleted
		switch t.Status {
		case model.TaskCompleted:
			out.Completed++
			out.Success++
		case model.TaskFailed:
			out.Failed++
		case model.TaskCancelled:
			out.Cancelled++
		}
		out.Tasks = append(out.Tasks, BotActivityItem{
			ID:         t.ID,
			Status:     t.Status,
			Channel:    t.OriginChannel,
			Source:     key,
			SourceName: activitySourceName(key),
			Title:      t.Title,
			Success:    success,
			UpdatedAt:  t.UpdatedAt,
			FinishedAt: t.FinishedAt,
		})
	}
	if out.Total > 0 {
		ratio := float64(out.Success) / float64(out.Total)
		out.SuccessRateRatio = math.Round(ratio*10000) / 10000
		out.SuccessRate = math.Round(ratio*10000) / 100
	}
	// 来源徽标固定先 Web 对话、再飞书，其余来源按字典序追加。
	if out.WebCount > 0 {
		out.SourceBadges = append(out.SourceBadges, activitySourceName("web"))
	}
	if out.FeishuCount > 0 {
		out.SourceBadges = append(out.SourceBadges, activitySourceName("lark"))
	}
	var others []string
	for k, n := range out.Sources {
		if n <= 0 || k == "web" || k == "lark" {
			continue
		}
		others = append(others, k)
	}
	sort.Strings(others)
	for _, k := range others {
		out.SourceBadges = append(out.SourceBadges, activitySourceName(k))
	}
	if out.SourceBadges == nil {
		out.SourceBadges = []string{}
	}
	return out
}

// ComputeBotActivity 是 BuildBotActivity 的别名。
func ComputeBotActivity(botID string, tasks []*model.Task, limit int) BotActivityStats {
	return BuildBotActivity(botID, tasks, limit)
}

// BotActivityFromStore 从任务库读取并统计（store 为 nil 时返回空统计）。
func BotActivityFromStore(store *TaskStore, botID string, limit int) BotActivityStats {
	var tasks []*model.Task
	if store != nil {
		tasks = store.List()
	}
	return BuildBotActivity(botID, tasks, limit)
}

// --- 渠道健康 ---

const (
	ChannelStatusConnected    = "connected"
	ChannelStatusConnecting   = "connecting"
	ChannelStatusDisconnected = "disconnected"
	ChannelStatusUnbound      = "unbound"
	ChannelStatusUnknown      = "unknown"
)

// ChannelRuntimeStatus 是渠道运行态（由渠道控制器 / 适配器上报）。
type ChannelRuntimeStatus struct {
	Channel         string
	Mode            string // longconn / webhook / ""
	Status          string // connected / connecting / disconnected / unbound / ""
	Connected       bool
	ReconnectCount  int
	Reconnects      []time.Time
	LastReconnectAt *time.Time
	LastError       string
	LastErrorAt     *time.Time
	Window          time.Duration // 最近重连窗口；<=0 用 DefaultReconnectWindow
}

// ChannelHealthProvider 按 bot id 提供渠道运行态（生产由飞书渠道控制器实现）。
type ChannelHealthProvider interface {
	ChannelRuntimeStatus(botID string) (ChannelRuntimeStatus, bool)
}

// BotChannelHealth 渠道健康快照（AC-21.1）。
type BotChannelHealth struct {
	BotID                  string     `json:"bot_id"`
	Channel                string     `json:"channel"`
	Bound                  bool       `json:"bound"`
	Mode                   string     `json:"mode,omitempty"`
	Status                 string     `json:"status"`
	Connected              bool       `json:"connected"`
	ReconnectCount         int        `json:"reconnect_count"`
	RecentReconnects       int        `json:"recent_reconnects"`
	ReconnectWindowSeconds int        `json:"reconnect_window_seconds"`
	ReconnectWindowLabel   string     `json:"reconnect_window_label"`
	LastReconnectAt        *time.Time `json:"last_reconnect_at,omitempty"`
	LastError              string     `json:"last_error,omitempty"`
	LastErrorAt            *time.Time `json:"last_error_at,omitempty"`
	Message                string     `json:"message"`
	CheckedAt              time.Time  `json:"checked_at"`
}

// ChannelHealth 是 BotChannelHealth 的别名。
type ChannelHealth = BotChannelHealth

func channelModeLabel(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "longconn":
		return "长连接"
	case "webhook":
		return "webhook"
	default:
		return mode
	}
}

// ComputeChannelHealth 组合 Bot 绑定信息与运行态，给出明确健康状态（纯函数）。
//
//   - 无渠道（Channel 为空）→ bound=false / status=unbound / 「未绑定渠道」；
//   - 运行态缺失 → 已绑定但未接入运行态（status=unknown）；
//   - 断线 → status=disconnected，文案明确「断线」；
//   - 在线 → status=connected，附「最近重连 N 次」。
func ComputeChannelHealth(bot model.Bot, runtime *ChannelRuntimeStatus, now time.Time) BotChannelHealth {
	if now.IsZero() {
		now = time.Now()
	}
	ch := strings.TrimSpace(string(bot.Channel))
	h := BotChannelHealth{
		BotID:     bot.ID,
		Channel:   ch,
		CheckedAt: now,
		Bound:     ch != "",
		Status:    ChannelStatusUnbound,
		Message:   "未绑定渠道",
	}
	if ch == "" {
		return h
	}

	window := DefaultReconnectWindow
	if runtime != nil && runtime.Window > 0 {
		window = runtime.Window
	}
	h.ReconnectWindowSeconds = int(window / time.Second)
	h.ReconnectWindowLabel = "最近 " + formatReconnectWindow(window)

	if runtime == nil {
		h.Status = ChannelStatusUnknown
		h.Message = "渠道已配置但未接入运行态"
		return h
	}

	mode := strings.ToLower(strings.TrimSpace(runtime.Mode))
	h.Mode = mode
	if runtime.LastError != "" {
		h.LastError = runtime.LastError
	}
	if runtime.LastErrorAt != nil {
		t := *runtime.LastErrorAt
		h.LastErrorAt = &t
	}

	// 重连统计：优先时间点列表，其次 LastReconnectAt，再其次显式计数。
	reconnects := append([]time.Time(nil), runtime.Reconnects...)
	if len(reconnects) == 0 && runtime.LastReconnectAt != nil && !runtime.LastReconnectAt.IsZero() {
		reconnects = append(reconnects, *runtime.LastReconnectAt)
	}
	cutoff := now.Add(-window)
	recent := 0
	var last *time.Time
	for i := range reconnects {
		t := reconnects[i]
		if t.IsZero() {
			continue
		}
		if !t.Before(cutoff) && !t.After(now) {
			recent++
		}
		if last == nil || t.After(*last) {
			tt := t
			last = &tt
		}
	}
	if last == nil && runtime.LastReconnectAt != nil && !runtime.LastReconnectAt.IsZero() {
		tt := *runtime.LastReconnectAt
		last = &tt
	}
	h.LastReconnectAt = last
	h.RecentReconnects = recent
	h.ReconnectCount = len(reconnects)
	if runtime.ReconnectCount > h.ReconnectCount {
		h.ReconnectCount = runtime.ReconnectCount
	}
	if h.ReconnectCount == 0 && recent > 0 {
		h.ReconnectCount = recent
	}

	status := strings.ToLower(strings.TrimSpace(runtime.Status))
	if status == "" {
		if runtime.Connected {
			status = ChannelStatusConnected
		} else if mode != "" {
			status = ChannelStatusDisconnected
		} else {
			status = ChannelStatusUnknown
		}
	}
	if status == ChannelStatusUnbound {
		h.Status = ChannelStatusUnbound
		h.Connected = false
		h.Message = "未绑定渠道"
		return h
	}
	if status == ChannelStatusConnected || runtime.Connected {
		h.Status = ChannelStatusConnected
		h.Connected = true
		label := channelModeLabel(mode)
		if label == "" {
			label = "渠道"
		}
		h.Message = label + "正常 · " + h.ReconnectWindowLabel + "重连 " + itoa(recent) + " 次"
		return h
	}
	if status == ChannelStatusConnecting {
		h.Status = ChannelStatusConnecting
		h.Connected = false
		label := channelModeLabel(mode)
		if label == "" {
			label = "渠道"
		}
		h.Message = label + "连接中 · " + h.ReconnectWindowLabel + "重连 " + itoa(recent) + " 次"
		return h
	}
	// 断线（或其它非在线态）：明确文案，不留模糊状态。
	h.Status = ChannelStatusDisconnected
	h.Connected = false
	label := channelModeLabel(mode)
	if label == "" {
		label = "渠道"
	}
	h.Message = label + "断线 · " + h.ReconnectWindowLabel + "重连 " + itoa(recent) + " 次"
	if runtime.LastError != "" {
		h.Message += " · " + runtime.LastError
	}
	return h
}

// BuildChannelHealth 是 ComputeChannelHealth 的别名（now = 当前时间）。
func BuildChannelHealth(bot model.Bot, runtime *ChannelRuntimeStatus) BotChannelHealth {
	return ComputeChannelHealth(bot, runtime, time.Now())
}

// BotChannelHealthFor 通过 provider 取运行态并计算健康；provider 为 nil 时按未接入运行态处理。
func BotChannelHealthFor(bot model.Bot, provider ChannelHealthProvider, now time.Time) BotChannelHealth {
	var rt *ChannelRuntimeStatus
	if provider != nil {
		if got, ok := provider.ChannelRuntimeStatus(bot.ID); ok {
			rt = &got
		}
	}
	return ComputeChannelHealth(bot, rt, now)
}

func formatReconnectWindow(d time.Duration) string {
	if d <= 0 {
		d = DefaultReconnectWindow
	}
	if d%time.Minute == 0 {
		return itoa(int(d/time.Minute)) + " 分钟"
	}
	return d.String()
}

// itoa 小整数转十进制串（避免为几处拼接引入 strconv 依赖差异）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
