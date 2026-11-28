package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

const tasksDocFixture = `
## 1. 票表（Task）

| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 冻结方案 | ` + "`docs/plans/x.md`" + ` | — | AC-1.1, AC-1.2 | 文首无「待评审」 |
| **TK-02** | 落地 store | ` + "`internal/store`" + ` | TK-01 | （支撑后续；无独占 AC） | ` + "`go test ./store`" + ` |
| **TK-03** | 落地 adapter | ` + "`internal/adapter`" + ` | TK-02 | AC-2.1, AC-2.2 | T06 全绿 |

## 2. 节点表（DAG Node）

| Node | 包含票 | 为什么合 | 建议 PR 主题 |
|------|--------|----------|--------------|
| **N1** | TK-01 | 纯文档冻结，是基线 | ` + "`docs: freeze`" + ` |
| **N2** | TK-02, TK-03 | 同为地基，无业务编排 | ` + "`feat: store and adapters`" + ` |
`

// TestParseTasksDoc_RealShape 票聚合成节点、节点依赖由票依赖推出。
func TestParseTasksDoc_RealShape(t *testing.T) {
	nodes, err := ParseTasksDoc(tasksDocFixture)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 {
		t.Fatalf("节点 %d 个：%+v", len(nodes), nodes)
	}
	n1, n2 := nodes[0], nodes[1]
	if n1.NodeID != "N1" || len(n1.Tickets) != 1 || n1.Tickets[0].ID != "TK-01" {
		t.Fatalf("N1=%+v", n1)
	}
	// 标题进泳道与任务名，文档排版用的反引号要剥掉
	if n1.Title != "docs: freeze" {
		t.Fatalf("节点标题没剥 markdown：%q", n1.Title)
	}
	if len(n1.DependsOnNodes) != 0 {
		t.Fatalf("N1 不该有依赖：%v", n1.DependsOnNodes)
	}
	if len(n2.Tickets) != 2 {
		t.Fatalf("N2 应含 2 张票：%+v", n2.Tickets)
	}
	if len(n2.DependsOnNodes) != 1 || n2.DependsOnNodes[0] != "N1" {
		t.Fatalf("N2 依赖应由票依赖推出 N1：%v", n2.DependsOnNodes)
	}
	if strings.Join(n2.CoversAC, ",") != "AC-2.1,AC-2.2" {
		t.Fatalf("N2 covers_ac 应只含两张票的 AC：%v", n2.CoversAC)
	}
	if n2.Tickets[0].Verify == "" || n2.Tickets[1].Verify == "" {
		t.Fatal("票的验法丢了")
	}
	if n2.Tickets[0].CoversAC != nil {
		t.Fatalf("「无独占 AC」应解析成空：%v", n2.Tickets[0].CoversAC)
	}
	if !strings.Contains(n2.Prompt, "TK-03") || !strings.Contains(n2.Prompt, "验法：") {
		t.Fatalf("节点 prompt 没带上票：\n%s", n2.Prompt)
	}
}

// TestParseTasksDoc_OrphanTicket 票没归入任何节点要报错 —— 静默丢掉等于这活没人做。
func TestParseTasksDoc_OrphanTicket(t *testing.T) {
	md := strings.Replace(tasksDocFixture, "| **N2** | TK-02, TK-03 |", "| **N2** | TK-02 |", 1)
	if _, err := ParseTasksDoc(md); err == nil || !strings.Contains(err.Error(), "TK-03") {
		t.Fatalf("应报孤儿票 TK-03，实际 err=%v", err)
	}
}

// TestParseTasksDoc_Cycle 节点成环要报错（物化后会互相等待，永远跑不起来）。
func TestParseTasksDoc_Cycle(t *testing.T) {
	md := strings.Replace(tasksDocFixture, "| **TK-01** | 冻结方案 | `docs/plans/x.md` | — |", "| **TK-01** | 冻结方案 | `docs/plans/x.md` | TK-03 |", 1)
	_, err := ParseTasksDoc(md)
	if err == nil || !strings.Contains(err.Error(), "成环") {
		t.Fatalf("应报环，实际 err=%v", err)
	}
}

// TestParseTasksDoc_UnknownDep 依赖不存在的票要报错。
func TestParseTasksDoc_UnknownDep(t *testing.T) {
	md := strings.Replace(tasksDocFixture, "| TK-02 | AC-2.1, AC-2.2 |", "| TK-99 | AC-2.1, AC-2.2 |", 1)
	if _, err := ParseTasksDoc(md); err == nil {
		t.Fatal("依赖不存在的票应当报错")
	}
}

// TestParseTasksDoc_NoTicketTable 没有票表要报错，不能返回空节点让人以为成功了。
func TestParseTasksDoc_NoTicketTable(t *testing.T) {
	if _, err := ParseTasksDoc("# 只有标题\n"); err == nil {
		t.Fatal("没有票表应当报错")
	}
}

// TestImportPlanDraftFromTasksDoc_KeepsAssertions 导入替换节点，但人填的假设/待确认项要留着。
func TestImportPlanDraftFromTasksDoc_KeepsAssertions(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageDesign,
		Assertions: []model.PlanAssertion{
			{ID: "a1", Kind: model.AssertAssumption, Text: "假设源可用", AcceptedRisk: true},
		},
		Nodes: []model.NodeRevision{{NodeID: "OLD", Title: "旧的"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writePlanDoc(t, req, "tasks.md", tasksDocFixture)

	draft, nodes, err := rs.ImportPlanDraftFromTasksDoc(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Stage != model.PlanStageSplit {
		t.Fatalf("stage=%q", draft.Stage)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes=%d", len(nodes))
	}
	if len(draft.Assertions) != 1 {
		t.Fatalf("断言被冲掉了：%+v", draft.Assertions)
	}
	for _, n := range draft.Nodes {
		if n.NodeID == "OLD" {
			t.Fatal("旧节点没被替换")
		}
	}
}
