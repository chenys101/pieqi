package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

// AC-2.1 22 条非 deferred AC 全部无证据 → 关单被拒，错误文案含「证据比例不足」与 0/22。
func TestMarkDoneRejectsMissingEvidence(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{
		Title: "R1 gate", ProjectPath: t.TempDir(), Acceptance: gateACs(22),
	})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, docWithACs(22), nil)

	got, err := rs.MarkDone(req.ID)
	if err == nil {
		t.Fatal("22 条无证据 AC 应拒绝关单")
	}
	if got != nil {
		t.Fatalf("拒绝时应返回 nil 需求，got=%+v", got)
	}
	if !strings.Contains(err.Error(), "证据比例不足") || !strings.Contains(err.Error(), "0/22") {
		t.Fatalf("错误应含「证据比例不足」与 0/22，got %q", err.Error())
	}
}

// AC-2.2 补齐全部证据（real 证据或人验 pass 任一）且无开放 Issue 后关单成功。
func TestMarkDoneEvidenceComplete(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{
		Title: "R1 gate", ProjectPath: t.TempDir(), Acceptance: gateACsWithEvidence(22),
	})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, docWithACs(22), nil)

	got, err := rs.MarkDone(req.ID)
	if err != nil {
		t.Fatalf("证据齐备且无开放 Issue 应放行关单：%v", err)
	}
	if got.Status != model.RequirementDone {
		t.Fatalf("status=%s want done", got.Status)
	}
}

// AC-2.3 1 条 deferred 加 1 条有证据的 AC 时证据比例为 1/1。
// reach：requirement_outcome.go effectiveEvidenceKind（人验 pass 也算证据）。
func TestEvidenceRatioSkipsDeferred(t *testing.T) {
	r := &model.Requirement{
		ID: "r1",
		Acceptance: []model.AcceptanceItem{
			{ID: "AC-1.1", Deferred: true, HumanResult: "pass"}, // deferred：不进分母
			{ID: "AC-1.2", HumanResult: "pass"},                 // 人验 pass：算有证据
		},
	}
	ratio := evidenceRatioOf(r)
	if ratio.Denominator != 1 || ratio.Numerator != 1 {
		t.Fatalf("ratio = %d/%d, want 1/1（deferred 不进分母）", ratio.Numerator, ratio.Denominator)
	}
	if len(ratio.Missing) != 0 {
		t.Fatalf("不该有缺证据 AC，got %v", ratio.Missing)
	}
}

// 证据比例闸复用 acHasEvidence（real / 人验 pass），adapted / none 不算。
func TestEvidenceRatioKindsCounted(t *testing.T) {
	r := &model.Requirement{
		ID: "r1",
		Acceptance: []model.AcceptanceItem{
			{ID: "AC-1.1", EvidenceKind: model.EvidenceKindReal},    // real
			{ID: "AC-1.2", HumanResult: "pass"},                     // human
			{ID: "AC-1.3", EvidenceKind: model.EvidenceKindAdapted}, // adapted：不算
			{ID: "AC-1.4", EvidenceKind: model.EvidenceKindNone},    // none：不算
			{ID: "AC-1.5"}, // 空：不算
		},
	}
	ratio := evidenceRatioOf(r)
	if ratio.Denominator != 5 || ratio.Numerator != 2 {
		t.Fatalf("ratio = %d/%d, want 2/5", ratio.Numerator, ratio.Denominator)
	}
	if len(ratio.Missing) != 3 || ratio.Missing[0] != "AC-1.3" {
		t.Fatalf("缺证据 AC 应按文档顺序收集，got %v", ratio.Missing)
	}
}
