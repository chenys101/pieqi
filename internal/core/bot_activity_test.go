package core

import (
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

// TestBotActivity 覆盖 AC-21.1：最近活动与成功率按员工统计最近 N 条终态，
// Web 对话与飞书同口径计入，无 debug 隔离。
func TestBotActivity(t *testing.T) {
	now := time.Now()
	mk := func(id, botID, channel string, status model.TaskStatus, ago time.Duration) *model.Task {
		fin := now.Add(-ago)
		return &model.Task{
			ID: id, OriginBotID: botID, OriginChannel: channel, Status: status,
			UpdatedAt: fin, FinishedAt: &fin,
		}
	}
	tasks := []*model.Task{
		mk("t1", "bot-1", "web", model.TaskCompleted, 5*time.Minute),
		mk("t2", "bot-1", "lark", model.TaskFailed, 4*time.Minute),
		mk("t3", "bot-1", "debug", model.TaskCompleted, 3*time.Minute),
		mk("t4", "bot-1", "web", model.TaskRunning, 1*time.Minute),    // 非终态不计
		mk("t5", "bot-2", "lark", model.TaskCompleted, 2*time.Minute), // 别的员工不计
	}
	got := BuildBotActivity("bot-1", tasks, 10)
	if got.Total != 3 {
		t.Fatalf("total = %d, want 3", got.Total)
	}
	if got.Success != 2 || got.Completed != 2 || got.Failed != 1 {
		t.Errorf("counts = success %d completed %d failed %d", got.Success, got.Completed, got.Failed)
	}
	if got.WebCount != 1 || got.FeishuCount != 1 || got.DebugCount != 1 {
		t.Errorf("source counts web=%d feishu=%d debug=%d", got.WebCount, got.FeishuCount, got.DebugCount)
	}
	if got.Sources["web"] != 1 || got.Sources["lark"] != 1 {
		t.Errorf("sources = %v", got.Sources)
	}
	if got.SuccessRate <= 0 || got.SuccessRateRatio <= 0 {
		t.Errorf("success rate = %v / %v", got.SuccessRate, got.SuccessRateRatio)
	}
	if !got.NoDebugIsolation || got.DebugIsolated {
		t.Errorf("debug isolation flags = %v / %v", got.NoDebugIsolation, got.DebugIsolated)
	}
	badges := strings.Join(got.SourceBadges, ",")
	if !strings.Contains(badges, "Web 对话") || !strings.Contains(badges, "飞书") {
		t.Errorf("source badges = %v", got.SourceBadges)
	}
	// 最近 N 条：limit=1 只取最新一条终态（t3 debug 3 分钟前）。
	lim := BuildBotActivity("bot-1", tasks, 1)
	if lim.Total != 1 || len(lim.Tasks) != 1 || lim.Tasks[0].ID != "t3" {
		t.Errorf("limit=1 = %+v", lim.Tasks)
	}
	// 空数据不报错。
	empty := BuildBotActivity("bot-1", nil, 0)
	if empty.Total != 0 || empty.SuccessRate != 0 || empty.Window != DefaultActivityLimit {
		t.Errorf("empty = %+v", empty)
	}
}

// TestBotChannelHealth 覆盖 AC-21.1：长连接 / webhook 状态与最近重连窗口；
// 断线明确状态；无渠道显示未绑定。
func TestBotChannelHealth(t *testing.T) {
	now := time.Now()
	bot := model.Bot{ID: "b1", Channel: model.ChannelLark}

	// 无渠道 → 未绑定。
	unbound := ComputeChannelHealth(model.Bot{ID: "b0"}, nil, now)
	if unbound.Bound || unbound.Status != ChannelStatusUnbound || !strings.Contains(unbound.Message, "未绑定") {
		t.Errorf("unbound health = %+v", unbound)
	}

	// 长连接在线 + 最近重连窗口：5 分钟前 1 次计入，40 分钟前 1 次不计入。
	recent := now.Add(-5 * time.Minute)
	old := now.Add(-40 * time.Minute)
	ok := ComputeChannelHealth(bot, &ChannelRuntimeStatus{
		Channel: "lark", Mode: "longconn", Connected: true, Status: "connected",
		Reconnects: []time.Time{old, recent}, Window: 15 * time.Minute,
	}, now)
	if !ok.Bound || !ok.Connected || ok.Status != ChannelStatusConnected {
		t.Fatalf("connected health = %+v", ok)
	}
	if ok.RecentReconnects != 1 || ok.ReconnectCount != 2 {
		t.Errorf("reconnects recent=%d total=%d, want 1/2", ok.RecentReconnects, ok.ReconnectCount)
	}
	if ok.ReconnectWindowSeconds != 900 || !strings.Contains(ok.Message, "长连接正常") {
		t.Errorf("message = %q window=%d", ok.Message, ok.ReconnectWindowSeconds)
	}

	// 断线 → 明确 disconnected 状态与「断线」文案。
	down := ComputeChannelHealth(bot, &ChannelRuntimeStatus{
		Channel: "lark", Mode: "longconn", Connected: false, Status: "disconnected",
		LastError: "ws closed", LastErrorAt: &now,
	}, now)
	if down.Connected || down.Status != ChannelStatusDisconnected {
		t.Errorf("disconnected health = %+v", down)
	}
	if !strings.Contains(down.Message, "断线") || !strings.Contains(down.LastError, "ws closed") {
		t.Errorf("disconnected message/error = %q / %q", down.Message, down.LastError)
	}

	// webhook 在线。
	wh := ComputeChannelHealth(model.Bot{ID: "b2", Channel: model.ChannelLark}, &ChannelRuntimeStatus{
		Channel: "lark", Mode: "webhook", Connected: true, Status: "connected",
	}, now)
	if !wh.Connected || wh.Status != ChannelStatusConnected || !strings.Contains(wh.Message, "webhook") {
		t.Errorf("webhook health = %+v", wh)
	}

	// 运行态缺失 → 已绑定但未接入运行态（不伪装成在线）。
	unknown := ComputeChannelHealth(bot, nil, now)
	if !unknown.Bound || unknown.Status != ChannelStatusUnknown || unknown.Connected {
		t.Errorf("unknown health = %+v", unknown)
	}
}
