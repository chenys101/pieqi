package workflow

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestEmbeddedRegistry(t *testing.T) {
	r, err := NewRegistry("", IDPlanSerial)
	if err != nil {
		t.Fatal(err)
	}
	if r.DefaultID() != IDPlanSerial {
		t.Fatalf("default=%s", r.DefaultID())
	}
	list := r.List()
	if len(list) < 3 {
		t.Fatalf("want >=3 packs, got %d", len(list))
	}
	p, err := r.Get(IDPlanSerial)
	if err != nil {
		t.Fatal(err)
	}
	if p.Gates.MaxParallelImplement != 1 {
		t.Fatalf("parallel=%d", p.Gates.MaxParallelImplement)
	}
	d, err := r.Detail(IDSingle)
	if err != nil || d.SplitInstructions == "" {
		t.Fatalf("detail=%+v err=%v", d, err)
	}
}

// TestEmbeddedDoD_NoPIEQIHomeAsUniversal：外项目不得把 PIEQI_HOME 当隔离通项。
func TestEmbeddedDoD_NoPIEQIHomeAsUniversal(t *testing.T) {
	r, err := NewRegistry("", IDPlanSerial)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{IDSingle, IDPlanSerial, IDDAG} {
		p, err := r.Get(id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if strings.Contains(p.DoDTest, "pieqi delivery") {
			t.Fatalf("%s: dod_test section still named pieqi delivery", id)
		}
		if !strings.Contains(p.DoDTest, "## delivery (test)") {
			t.Fatalf("%s: dod_test missing neutral ## delivery (test)", id)
		}
		// D1：pack 的 dod_test 会覆盖内置文案，必须自带机器可读证据契约，
		// 否则 test 票 prompt 里完全没有交证据的要求（b42c84c7 的根因）。
		if !strings.Contains(p.DoDTest, "| AC-2.1 | PASS |") || !strings.Contains(p.DoDTest, "SQLite") {
			t.Fatalf("%s: dod_test missing report-table → SQLite evidence contract", id)
		}
		if strings.Contains(p.DoDTest, "acceptance.json") {
			t.Fatalf("%s: dod_test must not require acceptance.json anymore", id)
		}
		if !strings.Contains(p.DoDTest, "covers_ac") {
			t.Fatalf("%s: dod_test must scope evidence to covers_ac", id)
		}
		if !strings.Contains(p.DoDTest, "isolated") {
			t.Fatalf("%s: dod_test must keep isolation discipline", id)
		}
		if !strings.Contains(p.DoDTest, "target project") {
			t.Fatalf("%s: dod_test must defer port/data dirs to target project", id)
		}
		for _, banned := range []string{
			"PIEQI_HOME", "PIEQI_SERVER_PORT", ":3000", "~/.pieqi",
			"If this repo is pieqi", "pieqi service",
		} {
			if strings.Contains(p.DoDTest, banned) || strings.Contains(p.DoDImplement, banned) {
				t.Fatalf("%s: DoD must not contain project-specific %q", id, banned)
			}
		}
	}
}

func TestValidateProposalGates_Parallel(t *testing.T) {
	p := &Pack{
		ID: "t",
		Gates: Gates{
			MaxNodes:             5,
			MaxParallelImplement: 1,
			ForbidFeBeHardSplit:  true,
		},
	}
	nodes := []model.ProposedTaskNode{
		{TempID: "a", Prompt: "a", Role: model.RoleOther},
		{TempID: "b", Prompt: "b", Role: model.RoleOther},
	}
	if err := ValidateProposalGates(p, nodes); err == nil {
		t.Fatal("want parallel error")
	}
	nodes[1].DependsOn = []string{"a"}
	if err := ValidateProposalGates(p, nodes); err != nil {
		t.Fatal(err)
	}
}

func TestValidateProposalGates_FeBe(t *testing.T) {
	p := &Pack{ID: "t", Gates: Gates{ForbidFeBeHardSplit: true, MaxNodes: 10, MaxParallelImplement: 2}}
	nodes := []model.ProposedTaskNode{
		{TempID: "f", Prompt: "f", Role: model.RoleFrontend},
		{TempID: "b", Prompt: "b", Role: model.RoleBackend, DependsOn: []string{"f"}},
	}
	if err := ValidateProposalGates(p, nodes); err == nil {
		t.Fatal("want FE/BE error")
	}
}

func TestValidateProposalGates_ForceSkipMaxNodes(t *testing.T) {
	p := &Pack{ID: "t", Gates: Gates{MaxNodes: 1, MaxParallelImplement: 1}}
	nodes := []model.ProposedTaskNode{
		{TempID: "a", Prompt: "a", Role: model.RoleOther},
		{TempID: "b", Prompt: "b", Role: model.RoleTest, DependsOn: []string{"a"}},
	}
	if err := ValidateProposalGates(p, nodes); err == nil {
		t.Fatal("want max_nodes error")
	}
	if err := ValidateProposalGatesOpts(p, nodes, true); err != nil {
		t.Fatal(err)
	}
}

// TestPlanStageSequence 内置包的规划段必须严格是四章顺序（AC-3.3）。
//
// 章节推进从 ui_steps 的 plan 组读序列；包改乱了这里先红，
// 而不是等运行期推进到一半才发现顺序不对。
func TestPlanStageSequence(t *testing.T) {
	r, err := NewRegistry("", IDPlanSerial)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{IDPlanSerial, IDDAG} {
		p, err := r.Get(id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		var seq []string
		for _, st := range p.UISteps {
			if st.Group == "plan" {
				seq = append(seq, st.ID)
			}
		}
		if got := strings.Join(seq, ">"); got != "intent>requirement>design>split" {
			t.Fatalf("%s 规划段 = %q, want intent>requirement>design>split", id, got)
		}
	}
}
