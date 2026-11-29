package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// 回归 2026-11-29：一条需求 7 票全绿、test 票 T01–T20 全 PASS，系统仍显示「验收 0/30」。
// 根因是 AcceptanceItem.EvidenceRef 没有任何写入点。这组用例锁定新通道：
// test 票交 .pieqi/acceptance.json → 回填证据；实现票不认；空证据的 pass 不认。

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

func writeAcceptanceFile(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".pieqi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, AcceptanceResultRel), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIngestAcceptanceResults_WritesEvidenceFromFile(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceFile(t, wt, `{"acceptance":[
		{"ac":"AC-1.1","pass":true,"evidence":"go test -run TestT01 -> ok 0.809s; filled=5000"},
		{"ac":"AC-1.2","pass":true,"evidence":"   "}
	]}`)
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
	writeAcceptanceFile(t, wt, `{"acceptance":[{"ac":"AC-1.2","pass":true,"evidence":"self claim"}]}`)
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
	writeAcceptanceFile(t, wt, `{"acceptance":[{"ac":"AC-1.1","pass":true,"evidence":"x"}]}`)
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
	writeAcceptanceFile(t, wt, `{"acceptance":[{"ac":"AC-1.1","pass":true,"evidence":"grep -c 待评审 -> 0"}]}`)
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

func TestDeliveryDoD_ReviewTicketRequiresAcceptanceFile(t *testing.T) {
	p := AppendDeliveryDoD(model.RoleReview, "冻结基线")
	if !strings.Contains(p, AcceptanceResultRel) {
		t.Fatal("review 票也必须交逐条结论，否则第 1/2 章的 AC 永远 pending")
	}
	if !strings.Contains(p, "不要 git add") {
		t.Fatal("必须写明结论文件不入库（否则会出现在需求分支的 diff 里）")
	}
}

func TestIngestAcceptanceResults_FailOpensIssue(t *testing.T) {
	rs, req := newEvidenceTestStore(t)
	wt := t.TempDir()
	writeAcceptanceFile(t, wt, `{"acceptance":[{"ac":"AC-1.1","pass":false,"evidence":"exit 1: 缺证据链"}]}`)
	task := &model.Task{
		ID: "t3", RequirementID: req.ID, Role: model.RoleTest,
		WorktreePath: wt, CoversAC: []string{"AC-1.1"},
	}
	rs.IngestAcceptanceResults(task)
	r, _ := rs.Get(req.ID)
	if len(r.Issues) != 1 || r.Issues[0].CoversAC[0] != "AC-1.1" {
		t.Fatalf("pass=false 应开 blocker Issue，got %+v", r.Issues)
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
	writeAcceptanceFile(t, wt, `{"acceptance":[{"ac":"AC-1.1","pass":true,"evidence":"agent"}]}`)
	task := &model.Task{ID: "t4", RequirementID: req.ID, Role: model.RoleTest, WorktreePath: wt, CoversAC: []string{"AC-1.1"}}
	rs.IngestAcceptanceResults(task)
	r, _ := rs.Get(req.ID)
	if r.Acceptance[0].HumanResult != "pass" || r.Acceptance[0].EvidenceRef != "" {
		t.Fatalf("人验已在场时不该被机器结论覆盖：%+v", r.Acceptance[0])
	}
}

func TestParseAcceptanceResultsFromOutput(t *testing.T) {
	out := "跑完了，结论如下：\n\n```json\n{\"acceptance\":[{\"ac\":\"AC-2.1\",\"pass\":true,\"evidence\":\"ok 0.8s\"}]}\n```\n"
	items := ParseAcceptanceResultsFromOutput(out)
	if len(items) != 1 || items[0].AC != "AC-2.1" || !items[0].Pass {
		t.Fatalf("围栏兜底解析失败：%+v", items)
	}
	if ParseAcceptanceResultsFromOutput("没有 json") != nil {
		t.Fatal("无围栏时应返回 nil")
	}
}

func TestDeliveryDoD_TestTicketRequiresAcceptanceFile(t *testing.T) {
	p := AppendDeliveryDoD(model.RoleTest, "做测试")
	if !strings.Contains(p, AcceptanceResultRel) {
		t.Fatalf("test 票的交付纪律必须要求交 %s，否则证据通道永远空转", AcceptanceResultRel)
	}
	if strings.Contains(AppendDeliveryDoD(model.RoleBackend, "写代码"), AcceptanceResultRel) {
		t.Fatal("实现票不该被要求交验收结论（自己验自己不是证据）")
	}
}
