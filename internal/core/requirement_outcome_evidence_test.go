package core

import (
	"testing"

	"pieqi/internal/model"
)

func TestDeriveRequirementOutcome_TicketGreenNeedsEvidence(t *testing.T) {
	req := &model.Requirement{
		ID: "r1",
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "a"},
		},
	}
	tasks := []*model.Task{{
		ID: "t1", RequirementID: "r1", Status: model.TaskCompleted, CoversAC: []string{"ac1"},
	}}
	out := DeriveRequirementOutcome(req, tasks)
	if out.CanMarkDone {
		t.Fatal("ticket green alone must not can_mark_done")
	}
	if len(out.MissingEvidence) != 1 || out.MissingEvidence[0] != "ac1" {
		t.Fatalf("missing=%v", out.MissingEvidence)
	}
	if out.Acceptance[0].State != model.ACPending {
		t.Fatalf("state=%s", out.Acceptance[0].State)
	}
}

func TestDeriveRequirementOutcome_HumanPassIsEvidence(t *testing.T) {
	req := &model.Requirement{
		ID: "r1",
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "a", HumanResult: "pass"},
		},
	}
	out := DeriveRequirementOutcome(req, nil)
	if !out.CanMarkDone || !out.Acceptance[0].HasEvidence {
		t.Fatalf("%+v", out)
	}
	if out.Acceptance[0].EvidenceKind != model.EvidenceKindHuman {
		t.Fatalf("kind=%q want human", out.Acceptance[0].EvidenceKind)
	}
}

// TestDeriveRequirementOutcome_UnprovenTextIsNotEvidence 回归演练假绿：
// EvidenceRef 非空但内容是「未证」，不得算有证据。
func TestDeriveRequirementOutcome_UnprovenTextIsNotEvidence(t *testing.T) {
	req := &model.Requirement{
		ID: "r1",
		Acceptance: []model.AcceptanceItem{{
			ID: "ac1", Text: "a",
			EvidenceRef: "[0246c55] 未证 | 规则7 改前红未证（无原始输出）",
		}},
	}
	tasks := []*model.Task{{
		ID: "t1", RequirementID: "r1", Status: model.TaskCompleted, CoversAC: []string{"ac1"},
	}}
	out := DeriveRequirementOutcome(req, tasks)
	if out.Acceptance[0].HasEvidence {
		t.Fatalf("「未证」不得算有证据: %+v", out.Acceptance[0])
	}
	if out.Acceptance[0].State != model.ACPending || out.CanMarkDone {
		t.Fatalf("应 pending 且不可关单: %+v", out)
	}
	if out.Acceptance[0].EvidenceKind != model.EvidenceKindNone {
		t.Fatalf("kind=%q want none", out.Acceptance[0].EvidenceKind)
	}
}

func TestDeriveRequirementOutcome_EvidenceKindGrading(t *testing.T) {
	cases := []struct {
		name string
		ac   model.AcceptanceItem
		want bool
		kind string
	}{
		{"real", model.AcceptanceItem{ID: "ac1", EvidenceKind: model.EvidenceKindReal, EvidenceRef: "go test -> ok"}, true, model.EvidenceKindReal},
		{"adapted", model.AcceptanceItem{ID: "ac1", EvidenceKind: model.EvidenceKindAdapted, EvidenceRef: "人验通过"}, false, model.EvidenceKindAdapted},
		{"none", model.AcceptanceItem{ID: "ac1", EvidenceKind: model.EvidenceKindNone, EvidenceRef: "x"}, false, model.EvidenceKindNone},
		{"legacy-real", model.AcceptanceItem{ID: "ac1", EvidenceRef: "go test ./x -> ok"}, true, model.EvidenceKindReal},
		{"legacy-unproven", model.AcceptanceItem{ID: "ac1", EvidenceRef: "未证"}, false, model.EvidenceKindNone},
	}
	for _, c := range cases {
		req := &model.Requirement{ID: "r1", Acceptance: []model.AcceptanceItem{c.ac}}
		out := DeriveRequirementOutcome(req, nil)
		if out.Acceptance[0].HasEvidence != c.want || out.Acceptance[0].EvidenceKind != c.kind {
			t.Errorf("%s: has=%v kind=%q want has=%v kind=%q",
				c.name, out.Acceptance[0].HasEvidence, out.Acceptance[0].EvidenceKind, c.want, c.kind)
		}
	}
}

// TestClassifyEvidence 证据分级：先判命令证据，再判关键词。
//
// 前三条是线上真实 AC 证据：都含「人验」「无证据」，但它们是完整命令 + 退出码，
// 关键词只出现在描述测试场景的句子里，必须判 real。
func TestClassifyEvidence(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			"AC-1.2 人验补齐 + exit 0",
			`go test ./internal/core -run '^TestMarkDoneAfterImportPasses$' -> exit 0, ok 0.154s；隔离 HTTP 导入 22 条 + 人验补齐 -> POST /done 200`,
			model.EvidenceKindReal,
		},
		{
			"AC-2.3 人验 pass + exit 0",
			`go test ./internal/core -run '^TestEvidenceRatioSkipsDeferred$' -> exit 0；1 deferred + 1 人验 pass -> Denominator=1, Numerator=1`,
			model.EvidenceKindReal,
		},
		{
			"AC-3.5 无证据场景 + exit 0",
			`go test ./internal/core -run '^TestTestingDoesNotBypassCanMarkDone$' -> exit 0；隔离 HTTP testing 态且无证据 GET /outcome -> can_mark_done=false`,
			model.EvidenceKindReal,
		},
		{
			"历史未证写法",
			`未证 | 规则7 改前红未证（无原始输出）`,
			model.EvidenceKindNone,
		},
		{
			"人验 pass 无命令",
			`人验 pass：真机点了一遍`,
			model.EvidenceKindAdapted,
		},
		{
			"命令失败也是可复核证据",
			`go test ./internal/core -> exit 1`,
			model.EvidenceKindReal,
		},
		{
			"开头未证即使带命令也不升",
			`未证 | 规则7 改前红未证（无原始输出）; 重跑 -> exit 0`,
			model.EvidenceKindNone,
		},
		{
			"空串",
			``,
			model.EvidenceKindNone,
		},
	}
	for _, c := range cases {
		if got := classifyEvidence(c.text); got != c.want {
			t.Errorf("%s: classifyEvidence(%q) = %q, want %q", c.name, c.text, got, c.want)
		}
	}
}

func TestDeriveRequirementOutcome_ZeroACStillDone(t *testing.T) {
	req := &model.Requirement{ID: "r1"}
	out := DeriveRequirementOutcome(req, nil)
	if !out.CanMarkDone {
		t.Fatal("zero AC with no open issues should can_mark_done")
	}
}

func TestContentFingerprint_Stable(t *testing.T) {
	a := ContentFingerprint(`D:\x`, "t", "b")
	b := ContentFingerprint(`D:\x`, "t", "b")
	c := ContentFingerprint(`D:\x`, "t", "b2")
	if a != b || a == c {
		t.Fatalf("a=%s b=%s c=%s", a, b, c)
	}
}
