package core

import (
	"errors"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestValidateSplitProposal_OK(t *testing.T) {
	req := &model.Requirement{
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "a", Verifiable: true},
			{ID: "ac2", Text: "b", Verifiable: true, Deferred: true},
		},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "n1", Prompt: "design", Role: model.RoleDesign, CoversAC: []string{"ac1"}},
		{TempID: "n2", Prompt: "impl", Role: model.RoleFrontend, DependsOn: []string{"n1"}, CoversAC: []string{"ac1"}},
	}}
	if err := ValidateSplitProposal(req, p); err != nil {
		t.Fatal(err)
	}
}

func TestValidateSplitProposal_UncoveredAC(t *testing.T) {
	req := &model.Requirement{
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "a", Verifiable: true}},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "n1", Prompt: "x"},
	}}
	err := ValidateSplitProposal(req, p)
	if err == nil || !strings.Contains(err.Error(), "uncovered") {
		t.Fatalf("err=%v, want uncovered", err)
	}
}

func TestValidateSplitProposal_Cycle(t *testing.T) {
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "a", Prompt: "a", DependsOn: []string{"b"}},
		{TempID: "b", Prompt: "b", DependsOn: []string{"a"}},
	}}
	err := ValidateSplitProposal(nil, p)
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err=%v, want cycle", err)
	}
}

func TestValidateSplitProposal_UnknownDep(t *testing.T) {
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "a", Prompt: "a", DependsOn: []string{"missing"}},
	}}
	err := ValidateSplitProposal(nil, p)
	if err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("err=%v, want unknown", err)
	}
}

// 零 AC 不许拆：票的 covers_ac 没有落点，放行等于把「怎样算完成」交给 agent 现编。
// 曾经这里刻意放行（注释写着「允许挂靠」），结果 agent 从别处文档搬一套 AC 编号就能
// 把整章 Business 跳过 —— 界面显示拆分成功，验收时每条 covers_ac 都指向不存在的 AC。
func TestValidateSplitProposal_ZeroACRejected(t *testing.T) {
	req := &model.Requirement{}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "a", Prompt: "only one"},
	}}
	err := ValidateSplitProposal(req, p)
	if err == nil {
		t.Fatal("零 AC 必须拒绝，否则票会带着悬空 covers_ac 落地")
	}
	var need *ErrAcceptanceRequired
	if !errors.As(err, &need) {
		t.Fatalf("err=%v, want ErrAcceptanceRequired", err)
	}
	if need.AllDeferred {
		t.Fatal("一条 AC 都没有不是「全 deferred」")
	}
}

// 零 AC 且 agent 引用了别处的 AC 编号：错误里要把这些 id 带出来，
// 否则人只看到「没有 AC」，不知道 agent 是照哪套标准拆的。
func TestValidateSplitProposal_ZeroACCarriesCitedIDs(t *testing.T) {
	req := &model.Requirement{}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "a", Prompt: "x", CoversAC: []string{"AC-0A-02", "AC-0A-01", "AC-F1"}},
		{TempID: "b", Prompt: "y", CoversAC: []string{"AC-0A-01"}, DependsOn: []string{"a"}},
	}}
	err := ValidateSplitProposal(req, p)
	var need *ErrAcceptanceRequired
	if !errors.As(err, &need) {
		t.Fatalf("err=%v, want ErrAcceptanceRequired", err)
	}
	if need.Total != 3 {
		t.Fatalf("去重后应为 3 条，got %d (%v)", need.Total, need.Cited)
	}
	want := []string{"AC-0A-01", "AC-0A-02", "AC-F1"}
	for i, id := range want {
		if need.Cited[i] != id {
			t.Fatalf("Cited 应排序去重，got %v", need.Cited)
		}
	}
	if !strings.Contains(err.Error(), "AC-0A-01") {
		t.Fatalf("错误信息要带具体 id，got %q", err.Error())
	}
}

// 全 deferred 等于零可核对 AC：deferred 就是「先不做」，拿它当覆盖依据同样会让验收落空。
func TestValidateSplitProposal_AllDeferredRejected(t *testing.T) {
	req := &model.Requirement{
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "a", Deferred: true},
			{ID: "ac2", Text: "b", Deferred: true},
		},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "a", Prompt: "x", CoversAC: []string{"ac1", "ac2"}},
	}}
	err := ValidateSplitProposal(req, p)
	var need *ErrAcceptanceRequired
	if !errors.As(err, &need) || !need.AllDeferred {
		t.Fatalf("err=%v, want ErrAcceptanceRequired{AllDeferred:true}", err)
	}
}

// 一条 active 就够（其余可以 deferred）—— 别把「部分 deferred」也拦掉。
func TestValidateSplitProposal_OneActiveAmongDeferred(t *testing.T) {
	req := &model.Requirement{
		Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "a"},
			{ID: "ac2", Text: "b", Deferred: true},
		},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "a", Prompt: "x", CoversAC: []string{"ac1"}},
	}}
	if err := ValidateSplitProposal(req, p); err != nil {
		t.Fatal(err)
	}
}

// 给人看的那条路：零 AC 时生成的 block 要说清「agent 引用了多少条、哪些 id」，
// 否则用户只看到「先补 AC」，不知道该补哪一套。
func TestZeroAcceptanceBlock(t *testing.T) {
	t.Run("有 active AC 时不出块", func(t *testing.T) {
		r := &model.Requirement{Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "a"}}}
		if blk := zeroAcceptanceBlock(r, nil); blk != nil {
			t.Fatalf("不该校验通过的需求：%+v", blk)
		}
	})

	t.Run("零 AC：数量与 id 都要带出来", func(t *testing.T) {
		r := &model.Requirement{}
		nodes := []model.ProposedTaskNode{
			{TempID: "a", Prompt: "x", CoversAC: []string{"AC-0A-01", "AC-0A-02"}},
			{TempID: "b", Prompt: "y", CoversAC: []string{"AC-F1"}, DependsOn: []string{"a"}},
		}
		blk := zeroAcceptanceBlock(r, nodes)
		if blk == nil {
			t.Fatal("零 AC 必须给 blocked")
		}
		if !strings.Contains(blk.Summary, "验收标准") {
			t.Fatalf("summary 要说清缺的是什么，got %q", blk.Summary)
		}
		joined := strings.Join(blk.Reasons, " | ")
		if !strings.Contains(joined, "3 条 AC") || !strings.Contains(joined, "AC-0A-01") {
			t.Fatalf("reasons 要写清引用了多少条、哪些 id，got %q", joined)
		}
		if len(blk.Missing) != 1 || blk.Missing[0] != "acceptance" {
			t.Fatalf("missing 应是 acceptance，got %v", blk.Missing)
		}
		qs := strings.Join(blk.Questions, " | ")
		if !strings.Contains(qs, "AC-ID") {
			t.Fatalf("要提醒保留原 AC-ID，否则票的 covers_ac 还是对不上，got %q", qs)
		}
	})

	t.Run("全 deferred 要说明不是没有，而是都缓了", func(t *testing.T) {
		r := &model.Requirement{Acceptance: []model.AcceptanceItem{
			{ID: "ac1", Text: "a", Deferred: true},
		}}
		blk := zeroAcceptanceBlock(r, []model.ProposedTaskNode{{TempID: "a", Prompt: "x"}})
		if blk == nil || !strings.Contains(strings.Join(blk.Reasons, " "), "deferred") {
			t.Fatalf("got %+v", blk)
		}
	})
}
