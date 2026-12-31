package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func writeGateFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// M2-1：带集成分支的需求关单前必须通过 ac-audit（无未证/无拦截）与 parity PASS；
// 缺项拒绝并返回清单；补齐后放行。
func TestMarkDone_AcceptanceGate(t *testing.T) {
	rs := gateTestStore(t)
	dir := t.TempDir()
	req, err := rs.Create(&model.Requirement{
		Title: "gate", ProjectPath: dir, IntegrationBranch: "feature/20261229/abc12345",
		Acceptance: gateACsWithEvidence(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, docWithACs(1), nil)

	if _, err := rs.MarkDone(req.ID); err == nil {
		t.Fatal("缺 ac-audit/parity 结果时必须拒绝关单")
	} else if !strings.Contains(err.Error(), "acceptance_gate") || !strings.Contains(err.Error(), "ac-audit") {
		t.Fatalf("错误应返回缺项清单，got %q", err.Error())
	}

	writeGateFile(t, filepath.Join(dir, "build", "ac-audit-results.json"),
		`{"summary":{"未证":1,"拦截":1,"blocked":["AC-9.9"]},"rows":[{"id":"AC-1.1","verdict":"未证"},{"id":"AC-9.9","verdict":"拦截"}]}`)
	writeGateFile(t, filepath.Join(dir, "build", "employees-parity-result.json"),
		`{"pass":false,"failed":1,"failures":["AC-P1.1"]}`)
	_, err = rs.MarkDone(req.ID)
	if err == nil {
		t.Fatal("有未证/拦截/parity FAIL 时必须拒绝")
	}
	msg := err.Error()
	for _, want := range []string{"未证 1", "AC-1.1", "拦截 1", "AC-9.9", "parity 未 PASS", "AC-P1.1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("错误清单缺 %q：%s", want, msg)
		}
	}

	writeGateFile(t, filepath.Join(dir, "build", "ac-audit-results.json"),
		`{"summary":{"未证":0,"拦截":0,"blocked":[]},"rows":[{"id":"AC-1.1","verdict":"运行期已验"}]}`)
	writeGateFile(t, filepath.Join(dir, "build", "employees-parity-result.json"), `{"pass":true,"failed":0}`)
	got, err := rs.MarkDone(req.ID)
	if err != nil {
		t.Fatalf("前置齐备后应放行：%v", err)
	}
	if got.Status != model.RequirementDone {
		t.Fatalf("status=%s want done", got.Status)
	}
}

func TestRecordRework_AppendsEvent(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{Title: "r", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rs.RecordRework(req.ID, "手工修边界", []string{"abc1234"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Events) == 0 {
		t.Fatal("rework event not appended")
	}
	last := got.Events[len(got.Events)-1]
	if last.Type != model.ReqEventRework || !strings.Contains(last.Text, "手工修边界") || !strings.Contains(last.Payload, "abc1234") {
		t.Fatalf("last event=%+v", last)
	}
	if _, err := rs.RecordRework(req.ID, "  ", nil, ""); err == nil {
		t.Fatal("empty reason must be rejected")
	}
}

func TestHasPlatformFixTrailer(t *testing.T) {
	if !HasPlatformFixTrailer("fix(core): x\n\nPlatform-Fix: true\n") {
		t.Fatal("trailer should match")
	}
	if HasPlatformFixTrailer("fix(core): x\n\nPlatform-Fix: false\n") {
		t.Fatal("false must not match")
	}
}

func TestScanConflictMarkers(t *testing.T) {
	clean := "func main() {}\n"
	if hits := ScanConflictMarkers(clean); len(hits) != 0 {
		t.Fatalf("clean content hits=%v", hits)
	}
	dirty := "a\n<<<<<<< HEAD\nx\n=======\ny\n>>>>>>> branch\n"
	hits := ScanConflictMarkers(dirty)
	if len(hits) != 3 || hits[0].Marker != "<<<<<<<" || hits[1].Marker != "=======" || hits[2].Marker != ">>>>>>>" {
		t.Fatalf("hits=%+v", hits)
	}
	dir := t.TempDir()
	writeGateFile(t, filepath.Join(dir, "ok.txt"), clean)
	if err := CheckConflictMarkersInDir(dir); err != nil {
		t.Fatalf("clean dir should pass: %v", err)
	}
	writeGateFile(t, filepath.Join(dir, "bad.txt"), dirty)
	if err := CheckConflictMarkersInDir(dir); err == nil || !strings.Contains(err.Error(), "bad.txt") {
		t.Fatalf("dirty dir must fail with file, got %v", err)
	}
}

func TestCheckConflictMarkersInRef(t *testing.T) {
	repo := gitProjectPath(t)
	ctx := context.Background()
	// 初始提交
	writeGateFile(t, filepath.Join(repo, "a.txt"), "ok\n")
	if out, err := runGit(ctx, repo, "add", "a.txt"); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	if out, err := runGit(ctx, repo, "commit", "-m", "init"); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
	if err := CheckConflictMarkersInRef(ctx, repo, "HEAD"); err != nil {
		t.Fatalf("clean ref should pass: %v", err)
	}
	writeGateFile(t, filepath.Join(repo, "a.txt"), "<<<<<<< HEAD\nx\n=======\ny\n>>>>>>> b\n")
	_, _ = runGit(ctx, repo, "add", "a.txt")
	_, _ = runGit(ctx, repo, "commit", "-m", "dirty")
	if err := CheckConflictMarkersInRef(ctx, repo, "HEAD"); err == nil {
		t.Fatal("dirty ref must fail")
	}
}

func TestPublishPlan_UnresolvedGate(t *testing.T) {
	rs := gateTestStore(t)
	dir := t.TempDir()
	req, err := rs.Create(&model.Requirement{Title: "plan gate", ProjectPath: dir, IntegrationBranch: "feature/20261229/abc12345"})
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "docs", "changes", "20261229", "abc12345", "unresolved-items.json")
	writeGateFile(t, manifestPath, `{"items":[{"id":"list-1366","label":"列表页未收敛","status":"unresolved"}]}`)
	draft := &model.PlanDraft{
		RequirementID: req.ID, Stage: model.PlanStageSplit,
		Nodes: []model.NodeRevision{{NodeID: "N1", Title: "列表页改造", Role: model.RoleFrontend, Tickets: []model.PlanTicket{{ID: "TK-01"}}}},
	}
	if _, err := rs.SavePlanDraft(req.ID, draft); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.PublishPlan(req.ID, "t"); err == nil || !strings.Contains(err.Error(), "list-1366") {
		t.Fatalf("缺票未收敛项应阻断发布并列清单，got %v", err)
	}
	writeGateFile(t, manifestPath, `{"items":[{"id":"list-1366","label":"列表页未收敛","resolution":"resolved:aa1159e"}]}`)
	if _, err := rs.PublishPlan(req.ID, "t"); err != nil {
		t.Fatalf("登记 resolved:aa1159e 后应放行：%v", err)
	}
}
