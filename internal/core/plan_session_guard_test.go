package core

import (
	"testing"

	"pieqi/internal/model"
)

// TestPlanSessionStalled_OnlyWhenNoDocAndAsking 零产出判定的四个面。
//
// 判据刻意只用「四份文档一份都没有」+「收尾在等答复」两条，且必须**同时**成立：
//   - 只看零文档：用户随口问一句、agent 只是回答，也会被刷成失败；
//   - 只看提问措辞：写完一章停下等确认（章程本来就要求这样）会被误判。
func TestPlanSessionStalled_OnlyWhenNoDocAndAsking(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	plan := func(text string) *model.Task {
		return &model.Task{
			ID: "t1", RequirementID: req.ID, Title: planSessionTitlePrefix + " pe",
			Role: model.RoleDesign,
			Events: []model.TaskEvent{{Type: model.EventText, Text: text}},
		}
	}

	if got := rs.PlanSessionStalled(plan("进入起草前需确认（2 个）：范围是全量还是 0A")); got == "" {
		t.Fatal("零文档 + 在等答复 应判零产出")
	}
	if got := rs.PlanSessionStalled(plan("我先读了一遍方案，结构没问题，随时可以开始。")); got != "" {
		t.Fatalf("只有分析没有提问，不该判失败：%s", got)
	}

	// 写完一章再停下等确认 —— 这是章程要求的行为，不能判失败。
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")
	if got := rs.PlanSessionStalled(plan("已写入 intent.md（40 行），请确认后进入第 2 章")); got != "" {
		t.Fatalf("有文档落盘就不是零产出：%s", got)
	}

	// 票不是规划会话，本判定不适用。
	ticket := &model.Task{ID: "t2", RequirementID: req.ID, Title: "feat: x", Role: model.RoleBackend,
		Events: []model.TaskEvent{{Type: model.EventText, Text: "需要确认一下"}}}
	if got := rs.PlanSessionStalled(ticket); got != "" {
		t.Fatalf("非规划会话不该进这条判定：%s", got)
	}
}
