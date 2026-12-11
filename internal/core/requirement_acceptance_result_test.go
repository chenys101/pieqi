package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// 回归 2026-11-29：一条需求 7 票全绿、test 票 T01–T20 全 PASS，系统仍显示「验收 0/30」。
// 根因是 AcceptanceItem.EvidenceRef 没有任何写入点。这组用例锁定通道：
// 非实现票在报告结论表交证据 → 回填 SQLite；实现票不认；空证据的 PASS 不认。

func newEvidenceTestStore(t *testing.T) (*RequirementStore, *model.Requirement) {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "pe", ProjectPath: gitProjectPath(t),
		Acceptance: []model.AcceptanceItem{
			{ID: "AC-1.1", Text: "one", Verifiable: true},
			{ID: "AC-1.2", Text: "two", Verifiable: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rs, req
}

// writeAcceptanceReport 写一份带归属头的结论表。归属头是采信的前提（见 ParseAcceptanceReport）：
// 无归属声明的报告一律不参与，所以测试夹具必须写清「需求 id」。
//
// 头部按**真实模板**写「需求 id `<id>`」：空格 + 反引号、无冒号（全仓 432 份是这个形状）。
// 早先夹具写的是带冒号的「需求 id：<id>」，与模板不一致 —— 正则要求冒号时测试全绿，
// 真实报告却全部被判无归属。夹具照抄模板才有回归保护。
func writeAcceptanceReport(t *testing.T, root, reqID string, rows ...string) {
	t.Helper()
	dir := filepath.Join(root, "docs", "acceptance")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("需求 id `" + reqID + "`\n\n")
	b.WriteString("| AC | 结论 | 证据 |\n|---|---|---|\n")
	for _, row := range rows {
		b.WriteString(row)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIngestAcceptanceResults_WritesEvidenceFromReport(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID,
		"| AC-1.1 | PASS | go test -run TestT01 -> ok 0.809s; filled=5000 |",
		"| AC-1.2 | PASS |  |",
	)
	task := &model.Task{
		ID: "674c18f3-2ffc-4fb2-9294-fd0e19d61c53", RequirementID: req.ID,
		Role: model.RoleTest, WorktreePath: wt,
		CoversAC: []string{"AC-1.1", "AC-1.2"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 1 {
		t.Fatalf("applied=%d want 1（空证据的 pass 必须被丢弃）", got)
	}
	r, _ := rs.Get(req.ID)
	if !strings.Contains(r.Acceptance[0].EvidenceRef, "674c18f3") ||
		!strings.Contains(r.Acceptance[0].EvidenceRef, "filled=5000") {
		t.Fatalf("evidence_ref 应带来源票短 id 与证据正文，got %q", r.Acceptance[0].EvidenceRef)
	}
	if r.Acceptance[1].EvidenceRef != "" {
		t.Fatalf("空证据的 pass 不得写证据，got %q", r.Acceptance[1].EvidenceRef)
	}
	out := DeriveRequirementOutcome(r, []*model.Task{task})
	if out.Acceptance[0].State != model.ACGreen {
		t.Fatalf("AC-1.1 应转绿，got %s", out.Acceptance[0].State)
	}
	if out.CanMarkDone {
		t.Fatal("AC-1.2 没证据，不该可关单")
	}
}

func TestIngestAcceptanceResults_RejectsUncoveredAC(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	// 票只覆盖 AC-1.1，却给 AC-1.2 交结论 —— 越权，必须忽略。
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.2 | PASS | self claim |")
	task := &model.Task{
		ID: "t1", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 0 {
		t.Fatalf("applied=%d want 0", got)
	}
	r, _ := rs.Get(req.ID)
	if r.Acceptance[1].EvidenceRef != "" {
		t.Fatal("越权 AC 不得被写")
	}
}

func TestIngestAcceptanceResults_NonTestRoleIgnored(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | x |")
	task := &model.Task{
		ID: "t2", RequirementID: req.ID, Role: model.RoleBackend,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 0 {
		t.Fatalf("实现票自称完成不是证据，applied=%d want 0", got)
	}
}

// 文档/评审票必须能交自己的 AC（AC-1.x 这类「文首有没有某字样」的验法）。
// 曾经的判定是「只认 RoleTest」⇒ 每条需求的第 1、2 章 AC 永远拿不到证据。
func TestIngestAcceptanceResults_ReviewRoleAccepted(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | grep -c 待评审 -> 0 |")
	task := &model.Task{
		ID: "t5", RequirementID: req.ID, Role: model.RoleReview,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 1 {
		t.Fatalf("review 票的产物即证据，applied=%d want 1", got)
	}
	r, _ := rs.Get(req.ID)
	if r.Acceptance[0].EvidenceRef == "" {
		t.Fatal("review 票的证据应写进 AC-1.1")
	}
}

// TestDeliveryDoD_ReviewTicketRequiresConclusionTable 非实现票的交付纪律要写清「交在哪、怎么写」。
//
// 结论表写进票自己的报告，系统解析那张表写入 SQLite。AC 编号必须出现在首行首列、
// 结论列必须是 PASS/FAIL —— 解析器只认这个形状。
func TestDeliveryDoD_ReviewTicketRequiresConclusionTable(t *testing.T) {
	p := AppendDeliveryDoD(model.RoleReview, "冻结基线")
	if !strings.Contains(p, "AC-1.1") || !strings.Contains(p, "PASS") {
		t.Fatal("review 票必须给出结论表的三列写法，否则第 1/2 章的 AC 永远 pending")
	}
	if !strings.Contains(p, "covers_ac") {
		t.Fatal("必须写明只写本票 covers_ac 内的条目")
	}
	if strings.Contains(p, "acceptance.json") {
		t.Fatal("review DoD 不得再要求 acceptance.json")
	}
	test := AppendDeliveryDoD(model.RoleTest, "跑验收")
	if !strings.Contains(test, "AC-2.1") || !strings.Contains(test, "PASS") {
		t.Fatal("test 票同样按报告表格交结论")
	}
	if strings.Contains(test, "acceptance.json") {
		t.Fatal("test DoD 不得再要求 acceptance.json")
	}
}

func TestIngestAcceptanceResults_FailOpensIssue(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | FAIL | exit 1: 缺证据链 |")
	task := &model.Task{
		ID: "t3", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	rs.IngestAcceptanceResults(task)
	r, _ := rs.Get(req.ID)
	if len(r.Issues) != 1 || r.Issues[0].CoversAC[0] != "AC-1.1" {
		t.Fatalf("FAIL 应开 blocker Issue，got %+v", r.Issues)
	}
	if r.Issues[0].SourceTaskID != "t3" {
		t.Fatal("Issue 必须挂来源票（自愈链靠它去重）")
	}
}

func TestIngestAcceptanceResults_KeepsHumanPass(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	if _, err := rs.HumanVerify(req.ID, "AC-1.1", true, "人看过"); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | agent |")
	task := &model.Task{ID: "t4", RequirementID: req.ID, Role: model.RoleTest, WorktreePath: wt, CoversAC: []string{"AC-1.1"}}
	rs.IngestAcceptanceResults(task)
	r, _ := rs.Get(req.ID)
	// 人验结论优先：机器结论不能覆盖它；人验的依据文本要留在证据里（P1 起 HumanVerify 会写）。
	if r.Acceptance[0].HumanResult != "pass" || strings.Contains(r.Acceptance[0].EvidenceRef, "agent") {
		t.Fatalf("人验已在场时不该被机器结论覆盖：%+v", r.Acceptance[0])
	}
	if !strings.Contains(r.Acceptance[0].EvidenceRef, "人看过") {
		t.Fatalf("人验依据应落进证据：%+v", r.Acceptance[0])
	}
}

func TestDeliveryDoD_TestTicketRequiresReportTable(t *testing.T) {
	p := AppendDeliveryDoD(model.RoleTest, "做测试")
	if !strings.Contains(p, "| AC-2.1 | PASS |") || !strings.Contains(p, "SQLite") {
		t.Fatalf("test 票的交付纪律必须要求报告表 → SQLite，否则证据通道永远空转: %s", p)
	}
	if strings.Contains(p, "acceptance.json") {
		t.Fatal("test DoD 不得再要求 acceptance.json")
	}
	if strings.Contains(AppendDeliveryDoD(model.RoleBackend, "写代码"), "| AC-2.1 | PASS |") {
		t.Fatal("实现票不该被要求交验收结论（自己验自己不是证据）")
	}
}

// TestParseAcceptanceTable_ReadsReportTable 报告里的结论表本身就是证据。
func TestParseAcceptanceTable_ReadsReportTable(t *testing.T) {
	md := `## 逐条验收

| AC | 结论 | 证据 |
|----|------|------|
| AC-2.1 | PASS | go test ./internal/datahub/acceptance -run TestT01 -> ok 0.809s; filled=5000 |
| **AC-2.2** | FAIL | TestT02 断点续传少 3 行 |
| AC-2.3 | 见备注 | 结论列不是判定词，应跳过 |
| 备注 | PASS | 首列不是 AC 编号，应跳过 |

补充说明：T03 也过了（散文不算）。
`
	items := ParseAcceptanceTable(md)
	if len(items) != 2 {
		t.Fatalf("items=%d want 2: %+v", len(items), items)
	}
	if items[0].AC != "AC-2.1" || !items[0].Pass || !strings.Contains(items[0].Evidence, "filled=5000") {
		t.Fatalf("第一行解析错：%+v", items[0])
	}
	if items[1].AC != "AC-2.2" || items[1].Pass {
		t.Fatalf("加粗的 FAIL 行要认得：%+v", items[1])
	}
}

// TestParseAcceptanceReport_PicksRichestFile 多份文件都有结论表时取条数最多的那份。
func TestParseAcceptanceReport_PicksRichestFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs", "acceptance")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	draft := "| AC-2.1 | PASS | 草稿 |\n"
	final := "| AC-2.1 | PASS | 终验 1 |\n| AC-2.2 | PASS | 终验 2 |\n"
	if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte(draft), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "p0-report.md"), []byte(final), 0o644); err != nil {
		t.Fatal(err)
	}
	items := ParseAcceptanceReport(root)
	if len(items) != 2 {
		t.Fatalf("items=%d want 2（应取终验报告）: %+v", len(items), items)
	}
	if !strings.Contains(items[0].Evidence, "终验 1") {
		t.Fatalf("取错了文件：%+v", items[0])
	}
}

// TestIngestAcceptanceResults_FromReportTable 端到端：报告表 → SQLite EvidenceRef。
func TestIngestAcceptanceResults_FromReportTable(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID,
		"| AC-1.1 | PASS | grep -c 待评审 -> 0 |",
		"| AC-1.2 | PASS | 文首含 v0.3 已冻结 |",
	)
	task := &model.Task{
		ID: "t9", RequirementID: req.ID, Role: model.RoleReview, Status: model.TaskCompleted,
		WorktreePath: wt, CoversAC: []string{"AC-1.1", "AC-1.2"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 2 {
		t.Fatalf("applied=%d want 2（报告表格应被解析）", got)
	}
	got, _ := rs.Get(req.ID)
	for _, ac := range got.Acceptance {
		if ac.EvidenceRef == "" {
			t.Fatalf("%s 没拿到证据", ac.ID)
		}
	}
}

// TestIngestAcceptanceResults_IgnoresAcceptanceJSONFile 不再读 .pieqi/acceptance.json。
func TestIngestAcceptanceResults_IgnoresAcceptanceJSONFile(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wt, ".pieqi"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"acceptance":[{"ac":"AC-1.1","pass":true,"evidence":"from-json"}]}`
	if err := os.WriteFile(filepath.Join(wt, ".pieqi", "acceptance.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	task := &model.Task{
		ID: "t-json", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 0 {
		t.Fatalf("JSON 文件通道已删除，applied=%d want 0", got)
	}
}

// TestParseAcceptanceReport_IgnoresOtherRequirementReport 回归演练 9f408f43：
// worktree 里别的需求的 29 行审计表，不能盖过本需求的 4 行 test-report。
func TestParseAcceptanceReport_IgnoresOtherRequirementReport(t *testing.T) {
	root := t.TempDir()
	writeAt := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// pieqi-ui 的 29 行审计表：头部声明「对象」路径，指向另一条需求。
	var other strings.Builder
	other.WriteString("对象：docs/changes/pieqi-ui/requirement.md\n\n| AC | 结论 | 证据 |\n|---|---|---|\n")
	for i := 1; i <= 29; i++ {
		fmt.Fprintf(&other, "| AC-9.%d | PASS | 未证 |\n", i)
	}
	writeAt("docs/changes/pieqi-ui/ac-audit-report.md", other.String())

	// 本需求的 test-report：头部带需求 id + 合入目标，放在本需求的 slug 目录下
	//（带 slug 时只扫 docs/changes/<slug>/，见 reportScanBases）。
	const ourID = "9f408f43-1111-2222-3333-444455556666"
	our := "需求 id：" + ourID + "\n合入目标：feature/20261208/req-list-retry\n\n" +
		"| AC | 结论 | 证据 |\n|---|---|---|\n" +
		"| AC-1.1 | PASS | go test -run T1 -> ok; 4 passed |\n" +
		"| AC-1.2 | PASS | go test -run T2 -> ok; 4 passed |\n" +
		"| AC-1.3 | PASS | go test -run T3 -> ok; 4 passed |\n" +
		"| AC-1.4 | PASS | go test -run T4 -> ok; 4 passed |\n"
	writeAt("docs/changes/20261208/req-list-retry/test-report.md", our)

	ctx := AcceptanceReportContext{RequirementID: ourID, Slug: "20261208/req-list-retry"}
	got := ParseAcceptanceReport(root, ctx)
	if len(got) != 4 {
		t.Fatalf("items=%d want 4（只采信本需求报告）: %+v", len(got), got)
	}
	for _, it := range got {
		if !strings.HasPrefix(it.AC, "AC-1.") {
			t.Fatalf("采信了别的需求的 AC：%+v", it)
		}
	}

	// 只有别的需求的报告时，不得回退到「取条数最多」：0 条才是正确结果。
	onlyOther := t.TempDir()
	if err := os.MkdirAll(filepath.Join(onlyOther, "docs", "changes", "pieqi-ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(onlyOther, "docs", "changes", "pieqi-ui", "report.md"),
		[]byte(other.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ParseAcceptanceReport(onlyOther, ctx); len(got) != 0 {
		t.Fatalf("别的需求的报告不应被采纳，got %d: %+v", len(got), got)
	}
}

// TestParseAcceptanceReport_SkipsUnownedReport 无归属声明的报告在带归属上下文时一律不参与。
//
// 这正是 R1 的 AC-1.2 被写成旧需求 ed5e2024 证据的入口：旧报告没有归属头，
// 却靠行数最多胜出。归属过滤开启后，没有声明的文件连候选都不算。
func TestParseAcceptanceReport_SkipsUnownedReport(t *testing.T) {
	root := t.TempDir()
	// 放在本需求的 slug 目录里：证明收窄后归属过滤仍然生效，不只是「别的目录没扫到」。
	dir := filepath.Join(root, "docs", "changes", "20261210", "87d4082e")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 无归属头，行数很多。
	var b strings.Builder
	b.WriteString("| AC | 结论 | 证据 |\n|---|---|---|\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "| AC-9.%d | PASS | 旧需求证据 |\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "old-report.md"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := AcceptanceReportContext{RequirementID: "9f408f43-1111-2222-3333-444455556666", Slug: "20261210/87d4082e"}
	if got := ParseAcceptanceReport(root, ctx); len(got) != 0 {
		t.Fatalf("无归属声明的报告不得参与，got %d: %+v", len(got), got)
	}
}

// TestParseAcceptanceReport_AcceptsHistoricalHeader 实际报告头写的是「需求：`<uuid>`」，
// 也要认成归属声明；否则收紧过滤后真实报告会被全部忽略。
func TestParseAcceptanceReport_AcceptsHistoricalHeader(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const reqID = "ed5e2024-a254-4f20-b9a8-998abd8c88c0"
	body := "> 需求：`" + reqID + "` · 某需求\n\n| AC-1.1 | PASS | go test -> ok |\n"
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: reqID})
	if len(got) != 1 || got[0].AC != "AC-1.1" {
		t.Fatalf("历史归属头应被采信，got %+v", got)
	}
}

// TestParseAcceptanceReport_RealTemplateHeader 真实报告模板是「需求 id `<id>`」——
// 空格 + 反引号、**没有冒号**（全仓 432 份 .md 是这个形状，带冒号的只有 5 份）。
//
// 正则曾经强制要求冒号，于是真实报告全部被判「无归属声明」而整份跳过，
// acceptance/ingest 恒为 applied=0。这条用例直接锁真实形状。
func TestParseAcceptanceReport_RealTemplateHeader(t *testing.T) {
	const reqID = "7b65f954-0c9e-4b6a-8f11-2d3e4f5a6b7c"
	// id 声明：声明成立且与当前需求匹配。
	raw := "需求 id `" + reqID + "`\n合入目标：feature/20261210/87d4082e\n\n" +
		"| AC-1.1 | PASS | go test ./x -run T01 -> ok; 3 passed |\n"
	declared, match := reportOwnership(raw, AcceptanceReportContext{RequirementID: reqID})
	if !declared || !match {
		t.Fatalf("真实模板「需求 id `<id>`」应 declared=true match=true，got declared=%v match=%v", declared, match)
	}

	root := t.TempDir()
	dir := filepath.Join(root, "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test-report.md"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: reqID})
	if len(got) != 1 || got[0].AC != "AC-1.1" {
		t.Fatalf("真实模板报告应被采信，got %+v", got)
	}
}

// TestParseAcceptanceReport_RealTemplateHeaderOtherRequirement 无冒号写法下，
// 他人的 id 仍必须 match=false —— 放开冒号不能把归属过滤一起放开。
func TestParseAcceptanceReport_RealTemplateHeaderOtherRequirement(t *testing.T) {
	const ourID = "7b65f954-0c9e-4b6a-8f11-2d3e4f5a6b7c"
	const otherID = "ed5e2024-a254-4f20-b9a8-998abd8c88c0"
	raw := "需求 id `" + otherID + "`\n\n| AC-1.1 | PASS | 别人的证据 |\n"
	declared, match := reportOwnership(raw, AcceptanceReportContext{RequirementID: ourID})
	if !declared {
		t.Fatal("他人 id 也是归属声明，declared 应为 true")
	}
	if match {
		t.Fatal("他人 id 不得 match=true")
	}

	root := t.TempDir()
	dir := filepath.Join(root, "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test-report.md"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: ourID}); len(got) != 0 {
		t.Fatalf("他人需求的报告不得采信，got %+v", got)
	}
}

// TestReportOwnership_ProseIsNotDeclaration 散文里的「本需求 `<id>` 的…」不是归属声明。
//
// 冒号一旦从裸「需求」分支上放开，这类句子就会被当成归属头 —— 报告正文随便提一句
// 需求 id 就能让整份文件被采信。这条夹具把形状钉死：没有 id 关键字就必须有冒号。
func TestReportOwnership_ProseIsNotDeclaration(t *testing.T) {
	const ourID = "7b65f954-0c9e-4b6a-8f11-2d3e4f5a6b7c"
	raw := "## 复盘\n\n本需求 `7b65f954` 的验收表见下，另附旧需求 `ed5e2024` 的对照。\n\n" +
		"| AC-1.1 | PASS | go test -> ok |\n"
	if declared, match := reportOwnership(raw, AcceptanceReportContext{RequirementID: ourID}); declared || match {
		t.Fatalf("散文不得被当成归属声明，got declared=%v match=%v", declared, match)
	}

	root := t.TempDir()
	dir := filepath.Join(root, "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prose.md"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: ourID}); len(got) != 0 {
		t.Fatalf("散文报告的结论表不得被采信，got %+v", got)
	}
}

// TestIngestAcceptanceResults_RefreshesEvidenceWhenReportCorrected 报告被修正后必须刷新证据。
//
// 幂等键不能只是「ref 相同」：agent 重跑后把证据改对，重跑 ingest 要覆盖成新证据，
// 而不是让错误证据永久滞留。
func TestIngestAcceptanceResults_RefreshesEvidenceWhenReportCorrected(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | go test -run T01 -> ok; 旧证据 |")
	task := &model.Task{
		ID: "t-refresh", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 1 {
		t.Fatalf("first applied=%d want 1", got)
	}
	r, _ := rs.Get(req.ID)
	if !strings.Contains(r.Acceptance[0].EvidenceRef, "旧证据") {
		t.Fatalf("first evidence=%q", r.Acceptance[0].EvidenceRef)
	}

	// 同一张票的报告被修正：证据换成新的。
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | go test -run T01 -> ok; 新证据 |")
	if got := rs.IngestAcceptanceResults(task); got != 1 {
		t.Fatalf("refresh applied=%d want 1", got)
	}
	r, _ = rs.Get(req.ID)
	if !strings.Contains(r.Acceptance[0].EvidenceRef, "新证据") || strings.Contains(r.Acceptance[0].EvidenceRef, "旧证据") {
		t.Fatalf("evidence 未刷新：%q", r.Acceptance[0].EvidenceRef)
	}

	// 同一份报告再跑一次：幂等，不再写。
	if got := rs.IngestAcceptanceResults(task); got != 0 {
		t.Fatalf("idempotent applied=%d want 0", got)
	}
}

// TestIngestAcceptanceResults_FailClearsOldEvidence 报告修正为 FAIL 时清掉旧的机器证据。
//
// 否则人手动 resolve 掉 FAIL 开的 Issue 后，旧的 real 证据会把这条 AC 复活成绿。
func TestIngestAcceptanceResults_FailClearsOldEvidence(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | go test -run T01 -> ok; 曾经的绿 |")
	task := &model.Task{
		ID: "t-flip", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 1 {
		t.Fatalf("pass applied=%d want 1", got)
	}
	r, _ := rs.Get(req.ID)
	if r.Acceptance[0].EvidenceKind != model.EvidenceKindReal {
		t.Fatalf("setup evidence kind=%q", r.Acceptance[0].EvidenceKind)
	}

	// 报告修正为 FAIL：旧证据必须清掉。
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | FAIL | exit 1: 回归失败 |")
	if got := rs.IngestAcceptanceResults(task); got != 1 {
		t.Fatalf("fail applied=%d want 1（清旧证据应计一次写入）", got)
	}
	r, _ = rs.Get(req.ID)
	if r.Acceptance[0].EvidenceRef != "" || r.Acceptance[0].EvidenceKind != "" {
		t.Fatalf("FAIL 后旧证据未清：%+v", r.Acceptance[0])
	}
	if len(r.Issues) != 1 {
		t.Fatalf("FAIL 应开 1 个 Issue，got %d", len(r.Issues))
	}

	// 同一份 FAIL 报告重跑：幂等，不重复开 Issue。
	if got := rs.IngestAcceptanceResults(task); got != 0 {
		t.Fatalf("fail re-ingest applied=%d want 0", got)
	}
	r, _ = rs.Get(req.ID)
	if len(r.Issues) != 1 {
		t.Fatalf("重跑 FAIL 不得重复开 Issue，got %d", len(r.Issues))
	}

	// 人手动 resolve 掉 FAIL 的 Issue 后，AC 不得因旧证据复活成绿。
	if _, err := rs.ResolveIssue(req.ID, r.Issues[0].ID); err != nil {
		t.Fatal(err)
	}
	r, _ = rs.Get(req.ID)
	out := DeriveRequirementOutcome(r, []*model.Task{task})
	if out.Acceptance[0].State == model.ACGreen {
		t.Fatalf("resolve 后旧证据不得复活 AC：%+v", out.Acceptance[0])
	}
}

// TestIngestAcceptanceResults_SkipsUnprovenEvidence EvidenceRef 内容写着「未证」时，
// 不得当成证据写入（演练假绿的直接来源）。
func TestIngestAcceptanceResults_SkipsUnprovenEvidence(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceReport(t, wt, req.ID, "| AC-1.1 | PASS | 未证 | 规则7 改前红未证（无原始输出） |")
	task := &model.Task{
		ID: "t-unproven", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	if got := rs.IngestAcceptanceResults(task); got != 0 {
		t.Fatalf("「未证」不是证据，applied=%d want 0", got)
	}
	r, _ := rs.Get(req.ID)
	if r.Acceptance[0].EvidenceRef != "" || r.Acceptance[0].EvidenceKind != "" {
		t.Fatalf("「未证」不得落成证据：%+v", r.Acceptance[0])
	}
	out := DeriveRequirementOutcome(r, []*model.Task{task})
	if out.Acceptance[0].State != model.ACPending {
		t.Fatalf("state=%s want pending", out.Acceptance[0].State)
	}
}

// mustWriteReportFile 写一份报告（自动建父目录）。
func mustWriteReportFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestParseAcceptanceReport_SlugScanSurvivesAdrAndArchiveBudget 回归 2026-12 实测：
// docs/adr/ 与 docs/archive/ 按字典序排在 docs/changes 之前，先把 1MB 预算吃光，
// 真正的报告目录永远走不到。有 slug 时只扫 docs/changes/<slug>/，预算不再是瓶颈。
func TestParseAcceptanceReport_SlugScanSurvivesAdrAndArchiveBudget(t *testing.T) {
	root := t.TempDir()
	// 每个文件 ~200KB，两个目录合计 2MB+，远超 reportScanMaxBytes。
	blob := strings.Repeat("x", 200*1024)
	for _, dir := range []string{"docs/adr", "docs/archive"} {
		for i := 0; i < 5; i++ {
			mustWriteReportFile(t, filepath.Join(root, filepath.FromSlash(dir), fmt.Sprintf("filler-%02d.md", i)), blob)
		}
	}

	const reqID = "336a0df1-aaaa-bbbb-cccc-ddddeeeeffff"
	const slug = "20261210/336a0df1"
	body := "需求 id `" + reqID + "`\n\n| AC | 结论 | 证据 |\n|---|---|---|\n" +
		"| AC-3.1 | PASS | go test ./internal/core -> ok 1.2s |\n"
	mustWriteReportFile(t, filepath.Join(root, "docs", "changes", "20261210", "336a0df1", "report.md"), body)

	got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: reqID, Slug: slug})
	if len(got) != 1 || got[0].AC != "AC-3.1" {
		t.Fatalf("预算被 adr/archive 吃光后仍应解析出本需求报告，got %+v", got)
	}
}

// TestParseAcceptanceReport_SlugScanSkipsOtherRequirementDir slug 收窄后，别的需求目录
// 根本不会被遍历 —— 即使那份报告没有归属声明也不会被读到。
func TestParseAcceptanceReport_SlugScanSkipsOtherRequirementDir(t *testing.T) {
	root := t.TempDir()
	const slug = "20261210/336a0df1"
	// 别的需求目录：报告没有归属声明，且条数更多。
	other := "| AC-9.1 | PASS | 别的需求 |\n| AC-9.2 | PASS | 别的需求 |\n"
	mustWriteReportFile(t, filepath.Join(root, "docs", "changes", "20261210", "ffffffff", "report.md"), other)
	if got := ParseAcceptanceReport(root, AcceptanceReportContext{Slug: slug}); len(got) != 0 {
		t.Fatalf("别的需求目录不应被读到，got %+v", got)
	}

	// 本需求目录的报告照常解析，证明收窄不是一刀切返回空。
	const reqID = "336a0df1-aaaa-bbbb-cccc-ddddeeeeffff"
	ours := "需求 id `" + reqID + "`\n\n| AC-3.1 | PASS | ok |\n"
	mustWriteReportFile(t, filepath.Join(root, "docs", "changes", "20261210", "336a0df1", "report.md"), ours)
	got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: reqID, Slug: slug})
	if len(got) != 1 || got[0].AC != "AC-3.1" {
		t.Fatalf("本需求目录应被解析，got %+v", got)
	}
}

// TestParseAcceptanceReport_SlugDotDotFallsBackWithoutEscape slug 含 ".." 时回退全树，
// 但不得越出 root：root 外的报告即使归属匹配也不能被读到。
func TestParseAcceptanceReport_SlugDotDotFallsBackWithoutEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "wt")
	const reqID = "336a0df1-aaaa-bbbb-cccc-ddddeeeeffff"
	mustWriteReportFile(t, filepath.Join(root, "reports", "report.md"),
		"需求 id `"+reqID+"`\n\n| AC-3.1 | PASS | 本树 |\n")

	// root 外的报告：同样声明本需求 id，且条数更多；若 slug 越界就会读到它。
	outside := "需求 id `" + reqID + "`\n\n| AC-9.1 | PASS | 越界 |\n| AC-9.2 | PASS | 越界 |\n| AC-9.3 | PASS | 越界 |\n"
	mustWriteReportFile(t, filepath.Join(parent, "evil", "report.md"), outside)

	got := ParseAcceptanceReport(root, AcceptanceReportContext{RequirementID: reqID, Slug: "../../evil"})
	if len(got) != 1 || got[0].AC != "AC-3.1" {
		t.Fatalf("slug 含 .. 应回退全树且不得越界，got %+v", got)
	}
}

// TestParseAcceptanceReport_NoSlugStillScansFullTree 无 slug 时保留历史全树行为。
func TestParseAcceptanceReport_NoSlugStillScansFullTree(t *testing.T) {
	root := t.TempDir()
	mustWriteReportFile(t, filepath.Join(root, "docs", "changes", "20261210", "x", "report.md"),
		"| AC-4.1 | PASS | legacy |\n")
	if got := ParseAcceptanceReport(root); len(got) != 1 || got[0].AC != "AC-4.1" {
		t.Fatalf("无 slug 应保留全树扫描，got %+v", got)
	}
}
