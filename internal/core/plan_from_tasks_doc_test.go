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

// TestSyncDraftFromTasksDoc 文档 → draft 的三条不变量：
// 第一次生成（保留人填的假设）、文档没变不写、人改过的角色不被文档覆盖。
func TestSyncDraftFromTasksDoc(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageDesign,
		Assertions: []model.PlanAssertion{
			{ID: "a1", Kind: model.AssertAssumption, Text: "假设源可用", AcceptedRisk: true},
		},
		Nodes: []model.NodeRevision{{NodeID: "OLD", Title: "旧的"}},
	}); err != nil {
		t.Fatal(err)
	}
	writePlanDoc(t, req, "tasks.md", tasksDocFixture)

	res, err := rs.SyncDraftFromTasksDoc(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != PlanSyncUpdated || res.Nodes != 2 || res.Tickets != 3 {
		t.Fatalf("首次同步结果不对：%+v", res)
	}
	r, _ := rs.Get(req.ID)
	if r.PlanDraft.Stage != model.PlanStageSplit {
		t.Fatalf("stage=%q", r.PlanDraft.Stage)
	}
	if len(r.PlanDraft.Assertions) != 1 {
		t.Fatalf("断言被冲掉了：%+v", r.PlanDraft.Assertions)
	}
	for _, n := range r.PlanDraft.Nodes {
		if n.NodeID == "OLD" {
			t.Fatal("文档里没有的旧节点应当被删掉")
		}
	}

	// 文档没变：不写、不发事件。幂等是「可以放心轮询」的前提。
	eventsBefore := len(r.Events)
	res2, err := rs.SyncDraftFromTasksDoc(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Applied != PlanSyncNone {
		t.Fatalf("文档没变应 applied=none：%+v", res2)
	}
	if r2, _ := rs.Get(req.ID); len(r2.Events) != eventsBefore {
		t.Fatal("没有变化不该追加事件")
	}

	// 人把 N1 的角色改成 frontend（RoleSource=manual）
	edited := append([]model.NodeRevision(nil), r.PlanDraft.Nodes...)
	for i := range edited {
		if edited[i].NodeID == "N1" {
			edited[i].Role = model.RoleFrontend
			edited[i].RoleSource = model.NodeRoleSourceManual
		}
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{
		Stage: model.PlanStageSplit, Nodes: edited, Assertions: r.PlanDraft.Assertions,
	}); err != nil {
		t.Fatal(err)
	}

	// 文档改标题（结构真的变了）→ 结构跟着文档走，人工角色留着
	changed := strings.Replace(tasksDocFixture, "`docs: freeze`", "`docs: freeze v2`", 1)
	writePlanDoc(t, req, "tasks.md", changed)
	res3, err := rs.SyncDraftFromTasksDoc(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res3.Applied != PlanSyncUpdated {
		t.Fatalf("文档变了应 applied=updated：%+v", res3)
	}
	if len(res3.KeptRoles) != 1 || res3.KeptRoles[0] != "N1" {
		t.Fatalf("应报出保留的人工角色 N1：%+v", res3.KeptRoles)
	}
	r3, _ := rs.Get(req.ID)
	for _, n := range r3.PlanDraft.Nodes {
		if n.NodeID != "N1" {
			continue
		}
		if n.Role != model.RoleFrontend || n.RoleSource != model.NodeRoleSourceManual {
			t.Fatalf("人工角色被文档覆盖了：role=%q source=%q", n.Role, n.RoleSource)
		}
		if !strings.Contains(n.Title, "v2") {
			t.Fatalf("文档里的标题没同步进来：%q", n.Title)
		}
	}
}

// TestSyncDraftFromTasksDoc_ParseErrorIsState 解析失败不是接口错误：
// 自动同步要把它当状态回报（界面红横幅常驻），而不是抛给调用方吞掉。
func TestSyncDraftFromTasksDoc_ParseErrorIsState(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	writePlanDoc(t, req, "tasks.md", "# 只有标题，没有票表\n")
	res, err := rs.SyncDraftFromTasksDoc(req.ID)
	if err != nil {
		t.Fatalf("解析失败不该返回 error：%v", err)
	}
	if res.ParseError == "" {
		t.Fatal("解析失败要在结果里带出原因")
	}
	if res.Applied != PlanSyncNone {
		t.Fatalf("解析失败不该写 draft：%+v", res)
	}
	if r, _ := rs.Get(req.ID); r.PlanDraft != nil && len(r.PlanDraft.Nodes) > 0 {
		t.Fatal("解析失败不该留下节点")
	}
}

// TestParseTasksDoc_NodeRole 节点表的角色列：写了就用，空就走推断，写错要报错。
//
// 为什么要这一列：角色是发布门禁的硬条件（`node N1: role required`），
// 而 tasks.md 以前不带角色 ⇒ 导演的时候 9 个节点全红，只能人逐个猜着派，
// 重导入一次就丢一次（2026-11-28 实际踩过：文档类被派成 design，
// 看起来像第 3 章的设计重做了一遍）。
func TestParseTasksDoc_NodeRole(t *testing.T) {
	const md = `## 1. 票

| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 冻结方案文档 | ` + "`docs/plans/x.md`" + ` | — | AC-1.1 | 文首标已冻结 |
| **TK-02** | 改 ingest 实现 | ` + "`internal/datahub/ingest`" + ` | TK-01 | AC-1.2 | go test 绿 |
| **TK-03** | 前端选择器 | ` + "`web/src/pages/X.vue`" + ` | TK-02 | AC-1.3 | 点一下能选 |

## 2. 执行节点

| 节点 | 含哪些票 | 为什么合成 | 建议 PR 主题 | 角色 |
|------|---------|-----------|-------------|------|
| **N1** | TK-01 | 文档基线 | ` + "`docs: freeze plan`" + ` | review |
| **N2** | TK-02 | 同一套夹具 | ` + "`test(datahub): boundary`" + ` | backend |
| **N3** | TK-03 | 一个页面 | ` + "`feat(ui): picker`" + ` | |
`
	nodes, err := ParseTasksDoc(md)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.TaskRole{}
	for _, n := range nodes {
		got[n.NodeID] = n.Role
	}
	// N1 显式 review；N2 显式 backend（PR 主题写 test: 也不算测试票）；
	// N3 空 → 按 web/ 路径推断 frontend。
	want := map[string]model.TaskRole{"N1": model.RoleReview, "N2": model.RoleBackend, "N3": model.RoleFrontend}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("%s 角色=%q 期望 %q（全量 %+v）", id, got[id], w, got)
		}
	}
}

// TestParseTasksDoc_GuessRole 没有角色列时按文档事实推断（老文档兼容）。
func TestParseTasksDoc_GuessRole(t *testing.T) {
	const md = `| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 冻结方案 | ` + "`docs/plans/x.md`" + ` | — | AC-1.1 | 文首标已冻结 |
| **TK-02** | 改实现 | ` + "`internal/datahub/ingest`" + ` | TK-01 | AC-1.2 | go test 绿 |

| 节点 | 含哪些票 | 为什么合成 | 建议 PR 主题 |
|------|---------|-----------|-------------|
| **N1** | TK-01 | 文档基线 | ` + "`docs: freeze plan`" + ` |
| **N2** | TK-02 | 实现 | ` + "`feat(datahub): ingest`" + ` |
`
	nodes, err := ParseTasksDoc(md)
	if err != nil {
		t.Fatal(err)
	}
	if nodes[0].Role != model.RoleReview || nodes[1].Role != model.RoleBackend {
		t.Fatalf("推断结果 %q / %q", nodes[0].Role, nodes[1].Role)
	}
}

// TestParseTasksDoc_BadRole 角色写错要报错，不能静默当 backend。
func TestParseTasksDoc_BadRole(t *testing.T) {
	const md = `| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 做事 | x | — | AC-1.1 | 看 |

| 节点 | 含哪些票 | 为什么合成 | 建议 PR 主题 | 角色 |
|------|---------|-----------|-------------|------|
| **N1** | TK-01 | 合成 | ` + "`feat: x`" + ` | 打杂 |
`
	if _, err := ParseTasksDoc(md); err == nil {
		t.Fatal("非法角色应报错")
	}
}

// TestParseTasksDoc_RejectsJudgingTicket 判断既有文档的活不能拆成执行票。
//
// 守的是这次的真实退化：需求「评审 data-hub v0.3」，第 2 章只写了
// 「D0–D21 每项有对照结论」这条 AC，结论本身没产出，被整包拆成 DAG 的第一张票
// （对照 D0–D21 评审并冻结方案，角色 review）。于是：结论是所有 AC 的前提，
// 却在 10 张票拆完之后才产出；一旦判出「方案要改」，下游票全部作废重拆。
func TestParseTasksDoc_RejectsJudgingTicket(t *testing.T) {
	doc := `
| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 对照 D0–D21 评审并冻结 ` + "`docs/plans/data-hub.md`" + ` | ` + "`docs/plans/data-hub.md`" + ` | — | AC-1.1 | 文首无「待评审」 |

| Node | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
|------|--------|----------|--------------|------|
| **N1** | TK-01 | 纯文档 | ` + "`docs: freeze`" + ` | review |
`
	_, err := ParseTasksDoc(doc)
	if err == nil {
		t.Fatal("把「评审既有文档」拆成执行票，导入应当失败")
	}
	if !strings.Contains(err.Error(), "判断既有文档") {
		t.Fatalf("错误信息没说清原因：%v", err)
	}
}

// TestParseTasksDoc_AllowsWritingDocTicket 落笔票放行：判断只是被引用（名词），不是本票的活。
func TestParseTasksDoc_AllowsWritingDocTicket(t *testing.T) {
	doc := `
| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 按评审结论把 D14/D2 两条限制写进方案未决项并合入 | ` + "`docs/plans/data-hub.md`" + ` | — | AC-1.1 | 目标分支可检出且含 U9/U10 |

| Node | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
|------|--------|----------|--------------|------|
| **N1** | TK-01 | 纯文档 | ` + "`docs: freeze`" + ` | review |
`
	if _, err := ParseTasksDoc(doc); err != nil {
		t.Fatalf("落笔票不该被拦：%v", err)
	}
}

// TestParseTasksDoc_AllowsJudgeOfImpl 判断「本次执行产物」是正当的（涉及面是代码/产出物），不拦。
func TestParseTasksDoc_AllowsJudgeOfImpl(t *testing.T) {
	doc := `
| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
|----|--------|--------|------------|-----------|------|
| **TK-01** | 评估 ` + "`internal/ingest`" + ` 的幂等实现并补测试 | ` + "`internal/ingest`" + ` | — | AC-3.1 | 定向 go test |

| Node | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
|------|--------|----------|--------------|------|
| **N1** | TK-01 | 同一改动 | ` + "`fix: ingest`" + ` | backend |
`
	if _, err := ParseTasksDoc(doc); err != nil {
		t.Fatalf("判断实现产物不该被拦：%v", err)
	}
}
