package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestParseAcceptanceDraft_JSON(t *testing.T) {
	raw := "思考完了：\n```json\n{\"kind\":\"acceptance\",\"items\":[" +
		"{\"id\":\"AC-1\",\"text\":\"登录成功后回到原页\",\"done\":\"未登录访问 /x 跳 /login\"}," +
		"{\"id\":\"AC-2\",\"text\":\"刷新后仍登录（Done=刷新页面断言不跳转）\"}" +
		"],\"note\":\"按需求首段\"}\n```"
	got, err := ParseAcceptanceDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "acceptance" || len(got.Items) != 2 {
		t.Fatalf("%+v", got)
	}
	// done 要拼进 text：票的 covers_ac 只认 id，验收时人读的是 text。
	if !strings.Contains(got.Items[0].Text, "Done=未登录访问 /x 跳 /login") {
		t.Fatalf("done not merged: %q", got.Items[0].Text)
	}
	// 已经写了 Done= 的不重复拼。
	if strings.Count(got.Items[1].Text, "Done=") != 1 {
		t.Fatalf("duplicated done: %q", got.Items[1].Text)
	}
	for _, it := range got.Items {
		if it.Source != model.ACSourceAgent {
			t.Fatalf("drafted AC must be marked agent: %+v", it)
		}
	}
}

func TestParseAcceptanceDraft_Insufficient(t *testing.T) {
	got, err := ParseAcceptanceDraft(`{"kind":"insufficient","summary":"不知道要做什么","missing":["范围"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "insufficient" || got.Summary != "不知道要做什么" {
		t.Fatalf("%+v", got)
	}
}

func TestParseAcceptanceDraft_PlainLines(t *testing.T) {
	// Agent 不守格式时的兜底：它老老实实按行写了 AC，就不该判失败。
	raw := "整理如下：\nAC-1: 未登录访问受限页跳登录（Done=断言 302 /login）\n- [AC-2] 刷新不丢登录态\n其它说明行"
	got, err := ParseAcceptanceDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 || got.Items[0].ID != "AC-1" || got.Items[1].ID != "AC-2" {
		t.Fatalf("%+v", got.Items)
	}
}

func TestParseAcceptanceDraft_Empty(t *testing.T) {
	if _, err := ParseAcceptanceDraft("   "); err == nil {
		t.Fatal("expected error")
	}
	if _, err := ParseAcceptanceDraft("我看不出要做什么"); err == nil {
		t.Fatal("expected error when no item found")
	}
}

func TestMergeDraftedAcceptance_KeepsHuman(t *testing.T) {
	existing := []model.AcceptanceItem{
		{ID: "AC-1", Text: "人工写的这条", Verifiable: true, Source: model.ACSourceHuman},
	}
	drafted := []model.AcceptanceItem{
		{ID: "AC-1", Text: "Agent 想改的这条", Source: model.ACSourceAgent},
		{ID: "AC-2", Text: "新增的一条", Source: model.ACSourceAgent},
	}
	out, added, skipped := mergeDraftedAcceptance(existing, drafted)
	if added != 1 {
		t.Fatalf("added=%d out=%+v", added, out)
	}
	if len(skipped) != 1 || skipped[0] != "AC-1" {
		t.Fatalf("skipped=%v", skipped)
	}
	if out[0].Text != "人工写的这条" || out[0].Source != model.ACSourceHuman {
		t.Fatalf("human entry overwritten: %+v", out[0])
	}
	if out[1].ID != "AC-2" || out[1].Source != model.ACSourceAgent {
		t.Fatalf("%+v", out[1])
	}
}

func TestMergeDraftedAcceptance_AssignsIDsWhenMissing(t *testing.T) {
	out, added, _ := mergeDraftedAcceptance(
		[]model.AcceptanceItem{{ID: "AC-1", Text: "a"}},
		[]model.AcceptanceItem{{Text: "b"}, {Text: "c"}},
	)
	if added != 2 || len(out) != 3 {
		t.Fatalf("added=%d out=%+v", added, out)
	}
	seen := map[string]bool{}
	for _, ac := range out {
		if ac.ID == "" || seen[ac.ID] {
			t.Fatalf("bad/duplicate id: %+v", out)
		}
		seen[ac.ID] = true
	}
}

// 自动起草只能跑有限次：否则「起草→仍零 AC→重拆→再起草」是自喂循环。
func TestAutoDraftAcceptance_Capped(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title:       "无 AC 需求",
		ProjectPath: t.TempDir(),
		Acceptance:  nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	splitTask := &model.Task{ID: "split-1", RequirementID: req.ID, Agent: "codebuddy"}

	fresh, _ := rs.Get(req.ID)
	first, err := rs.maybeAutoDraftAcceptance(fresh, splitTask)
	if err != nil || first == nil {
		t.Fatalf("first auto draft should start: %v %v", first, err)
	}
	// 起草中再触发：复用，不新开。
	again, err := rs.maybeAutoDraftAcceptance(fresh, splitTask)
	if err != nil || again == nil || again.ID != first.ID {
		t.Fatalf("should reuse running draft: %v %v", again, err)
	}
	// 起草状态结束（模拟失败退出）后，次数已用满 → 不再自动起草。
	_, _ = ts.Update(first.ID, func(x *model.Task) bool {
		x.Status = model.TaskFailed
		return true
	})
	reloaded, _ := rs.Get(req.ID)
	if reloaded.AcceptanceDraftTries != 1 {
		t.Fatalf("tries=%d", reloaded.AcceptanceDraftTries)
	}
	third, err := rs.maybeAutoDraftAcceptance(reloaded, splitTask)
	if err == nil || third != nil {
		t.Fatalf("auto draft must stop after cap: %v %v", third, err)
	}
	// 人手动点不受上限限制。
	manual, err := rs.StartAcceptanceDraft(req.ID, "codebuddy", "")
	if err != nil || manual == nil {
		t.Fatalf("manual draft should still work: %v %v", manual, err)
	}
}

// 需求已有 AC 时不该自动起草。
func TestAutoDraftAcceptance_SkipsWhenAcceptanceExists(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title:       "有 AC",
		ProjectPath: t.TempDir(),
		Acceptance:  []model.AcceptanceItem{{ID: "AC-1", Text: "ok", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rs.maybeAutoDraftAcceptance(req, &model.Task{ID: "s", RequirementID: req.ID})
	if got != nil || err != nil {
		t.Fatalf("%v %v", got, err)
	}
}

// 端到端：拆分被零 AC 拦下 → 自动起起草会话 → 草案写回 AC → 自动重跑拆分。
//
// 这条链路就是「卡住之后到底有没有人干活」的答案，断在任何一环都会退回死锁。
func TestSplitBlocked_TriggersAcceptanceDraftAndResplit(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title:             "无 AC 需求",
		ProjectPath:       t.TempDir(),
		Body:              "做一个登录后回到原页的功能",
		IntegrationBranch: "feature/20261127/no-ac",
	})
	if err != nil {
		t.Fatal(err)
	}

	split := &model.Task{
		ID:            "split-1",
		RequirementID: req.ID,
		Title:         "[split] 无 AC 需求",
		Agent:         "codebuddy",
		Status:        model.TaskCompleted,
	}
	if _, err := ts.Create(split); err != nil {
		t.Fatal(err)
	}
	split.Output = `{"kind":"proposal","nodes":[{"temp_id":"a","prompt":"p","covers_ac":["AC-1"]}]}`

	rs.OnTaskCompleted(split)

	// 1) 门确实关了（block 落库）
	if blk, _ := rs.GetBlock(req.ID); blk == nil {
		t.Fatal("zero-AC proposal must be converted to block")
	}
	// 2) 起草会话被自动拉起
	draft := findTaskByTitle(ts, req.ID, "[ac]")
	if draft == nil {
		t.Fatal("blocked split must auto-start an acceptance draft session")
	}
	if draft.Status != model.TaskPending {
		t.Fatalf("draft status=%s", draft.Status)
	}

	// 3) 起草完成 → AC 写回需求 + 自动重跑拆分
	draft.Output = `{"kind":"acceptance","items":[{"id":"AC-1","text":"登录后回到原页（Done=断言 redirect 参数）"}]}`
	_, _ = ts.Update(draft.ID, func(x *model.Task) bool {
		x.Status = model.TaskCompleted
		return true
	})
	rs.OnTaskCompleted(draft)

	reloaded, _ := rs.Get(req.ID)
	if len(reloaded.Acceptance) != 1 || reloaded.Acceptance[0].Source != model.ACSourceAgent {
		t.Fatalf("drafted AC not written back: %+v", reloaded.Acceptance)
	}
	if reloaded.Acceptance[0].ID != "AC-1" {
		t.Fatalf("AC id must be preserved (covers_ac 引用它): %+v", reloaded.Acceptance)
	}
	resplit := tasksByTitlePrefix(ts, req.ID, "[split]")
	started := 0
	for _, x := range resplit {
		if x.ID != split.ID {
			started++
		}
	}
	if started == 0 {
		t.Fatal("after drafting AC the split must be re-run automatically")
	}
}

func tasksByTitlePrefix(ts *TaskStore, reqID, prefix string) []*model.Task {
	var out []*model.Task
	for _, x := range ts.List() {
		if x == nil || x.RequirementID != reqID {
			continue
		}
		if strings.HasPrefix(x.Title, prefix) {
			out = append(out, x)
		}
	}
	return out
}

func findTaskByTitle(ts *TaskStore, reqID, prefix string) *model.Task {
	if got := tasksByTitlePrefix(ts, reqID, prefix); len(got) > 0 {
		return got[0]
	}
	return nil
}
