package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
		{TempID: "n3", Prompt: "verify", Role: model.RoleTest, DependsOn: []string{"n2"}, CoversAC: []string{"ac1"}},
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
	if err == nil || !strings.HasPrefix(err.Error(), "uncovered acceptance:") {
		t.Fatalf("err=%v, want uncovered acceptance: prefix", err)
	}
	if !strings.Contains(err.Error(), "ac1") {
		t.Fatalf("err=%v, want ac1 named", err)
	}

	// 同一条 AC 被实现票引用、但没有 test 票负责时，拒绝原因换成一个可被类型断言命中的新错误：
	// 既不与「完全无人引用」混为一谈，也证明 ErrAcceptanceOwnership 走的是独立出口。
	implOnly := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "i", Prompt: "impl", Role: model.RoleFrontend, CoversAC: []string{"ac1"}},
	}}
	errOwn := ValidateSplitProposal(req, implOnly)
	var ownErr *ErrAcceptanceOwnership
	if !errors.As(errOwn, &ownErr) {
		t.Fatalf("err=%v, want ErrAcceptanceOwnership", errOwn)
	}
	if strings.HasPrefix(errOwn.Error(), "uncovered acceptance:") {
		t.Fatalf("两类错误前缀必须可区分：%q", errOwn.Error())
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
		{TempID: "a", Prompt: "x", Role: model.RoleTest, CoversAC: []string{"ac1"}},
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

// ── N1 / TK-02：AC「负责」判据单测 ───────────────────────────────────────────────
//
// 判据：每条非 deferred AC 除了「被引用」，还必须被至少一张 role=test 的票负责。
// 下列用例只走纯函数 / 内存 store，不起服务、不碰磁盘。

// missingIds 从 ErrAcceptanceOwnership 取出无人负责的 AC（errors.As 命中新类型）；
// nil 或其它错误返回 nil。
func missingIds(err error) []string {
	if err == nil {
		return nil
	}
	var own *ErrAcceptanceOwnership
	if errors.As(err, &own) {
		return own.Missing
	}
	return nil
}

func acItems(ids ...string) []model.AcceptanceItem {
	out := make([]model.AcceptanceItem, 0, len(ids))
	for _, id := range ids {
		out = append(out, model.AcceptanceItem{ID: id, Text: "验收项", Verifiable: true})
	}
	return out
}

func idsAreSorted(ids []string) bool {
	for i := 1; i < len(ids); i++ {
		if ids[i-1] > ids[i] {
			return false
		}
	}
	return true
}

func hasMissingID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// AC-1.5 缺失列表全量、升序、稳定；15 条全缺不得被截断。
func TestSplitValidate_MissingListCompleteAndStable(t *testing.T) {
	ids := make([]string, 0, 15)
	for i := 1; i <= 15; i++ {
		ids = append(ids, fmt.Sprintf("AC-%02d", i))
	}
	req := &model.Requirement{Acceptance: acItems(ids...)}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "impl", Prompt: "impl", Role: model.RoleBackend, CoversAC: ids},
	}}
	err1 := ValidateSplitProposal(req, p)
	err2 := ValidateSplitProposal(req, p)
	var own *ErrAcceptanceOwnership
	if !errors.As(err1, &own) {
		t.Fatalf("err=%v, want ErrAcceptanceOwnership", err1)
	}
	if len(own.Missing) != 15 {
		t.Fatalf("缺失列表必须全量（不截断为前 5 条），got %d: %v", len(own.Missing), own.Missing)
	}
	if !idsAreSorted(own.Missing) {
		t.Fatalf("缺失列表应升序，got %v", own.Missing)
	}
	if strings.Join(missingIds(err1), ",") != strings.Join(missingIds(err2), ",") {
		t.Fatalf("同一输入两次结果必须一致：%v vs %v", missingIds(err1), missingIds(err2))
	}
	if !strings.Contains(err1.Error(), "AC-15") {
		t.Fatalf("全量列表要含最后一条，got %q", err1.Error())
	}
}

// AC-2.1 design / review / fix 引用 AC 不计入验收负责。
func TestSplitValidate_NonTestRolesDoNotOwn(t *testing.T) {
	req := &model.Requirement{Acceptance: acItems("AC-2.1")}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "d", Prompt: "design", Role: model.RoleDesign, CoversAC: []string{"AC-2.1"}},
		{TempID: "r", Prompt: "review", Role: model.RoleReview, CoversAC: []string{"AC-2.1"}},
		{TempID: "f", Prompt: "fix", Role: model.RoleFix, CoversAC: []string{"AC-2.1"}},
	}}
	err := ValidateSplitProposal(req, p)
	if err == nil {
		t.Fatal("design/review/fix 引用 AC 不算验收负责，应被拒")
	}
	if !hasMissingID(missingIds(err), "AC-2.1") {
		t.Fatalf("应点名 AC-2.1，got %v (%v)", missingIds(err), err)
	}
}

// AC-2.2 空角色引用 AC 不计入验收负责。
func TestSplitValidate_EmptyRoleDoesNotOwn(t *testing.T) {
	req := &model.Requirement{Acceptance: acItems("AC-2.2")}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "n", Prompt: "impl", CoversAC: []string{"AC-2.2"}},
	}}
	err := ValidateSplitProposal(req, p)
	if err == nil {
		t.Fatal("空角色引用 AC 不算验收负责，应被拒")
	}
	if !hasMissingID(missingIds(err), "AC-2.2") {
		t.Fatalf("应点名 AC-2.2，got %v (%v)", missingIds(err), err)
	}
}

// AC-2.3 deferred AC 不要求 test 票负责，无人引用也不拦。
func TestSplitValidate_DeferredACNeedsNoOwner(t *testing.T) {
	req := &model.Requirement{Acceptance: []model.AcceptanceItem{
		{ID: "AC-2.3", Text: "要验收", Verifiable: true},
		{ID: "AC-2.3-deferred", Text: "缓做", Deferred: true},
	}}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "be", Prompt: "impl", Role: model.RoleBackend, CoversAC: []string{"AC-2.3"}},
		{TempID: "te", Prompt: "verify", Role: model.RoleTest, CoversAC: []string{"AC-2.3"}, DependsOn: []string{"be"}},
	}}
	if err := ValidateSplitProposal(req, p); err != nil {
		t.Fatalf("deferred AC 无人引用也不该拦：%v", err)
	}
}

// AC-2.4 同一条 AC 被两张 test 票共管，不做唯一性约束。
func TestSplitValidate_MultipleTestOwnersAllowed(t *testing.T) {
	req := &model.Requirement{Acceptance: acItems("AC-2.4")}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "t1", Prompt: "verify a", Role: model.RoleTest, CoversAC: []string{"AC-2.4"}},
		{TempID: "t2", Prompt: "verify b", Role: model.RoleTest, CoversAC: []string{"AC-2.4"}},
	}}
	if err := ValidateSplitProposal(req, p); err != nil {
		t.Fatalf("多张 test 票共管同一 AC 应放行：%v", err)
	}
}

// AC-3.1 expand 时已有 role=test 任务计入负责，提案只含实现节点也放行。
func TestExpandValidate_ExistingTestTaskCounts(t *testing.T) {
	req := &model.Requirement{Acceptance: acItems("AC-3.1")}
	existing := []*model.Task{
		{ID: "task-test", Role: model.RoleTest, CoversAC: []string{"AC-3.1"}},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "fe", Prompt: "frontend", Role: model.RoleFrontend, CoversAC: []string{"AC-3.1"}},
	}}
	if err := ValidateExpandProposal(req, p, existing); err != nil {
		t.Fatalf("已有 role=test 任务负责该 AC，expand 提案只含实现节点也应放行：%v", err)
	}
}

// AC-3.2 expand 时只有已有实现任务引用、无 test 负责 → 拒绝并点名该 AC。
func TestExpandValidate_ExistingImplementOnlyRejected(t *testing.T) {
	req := &model.Requirement{Acceptance: acItems("AC-3.2")}
	existing := []*model.Task{
		{ID: "task-impl", Role: model.RoleBackend, CoversAC: []string{"AC-3.2"}},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "fe", Prompt: "frontend", Role: model.RoleFrontend, CoversAC: []string{"AC-3.2"}},
	}}
	err := ValidateExpandProposal(req, p, existing)
	if err == nil {
		t.Fatal("只有实现票引用、无 test 票负责，expand 应被拒")
	}
	if !hasMissingID(missingIds(err), "AC-3.2") {
		t.Fatalf("应点名 AC-3.2，got %v (%v)", missingIds(err), err)
	}
}

// AC-3.3 无已有任务时，首次拆票与 expand 两条入口给出同一结论、同一缺失列表。
func TestSplitAndExpand_AgreeOnOwnership(t *testing.T) {
	cases := []struct {
		name  string
		nodes []model.ProposedTaskNode
	}{
		{"无 test 票负责 → 都拒", []model.ProposedTaskNode{
			{TempID: "be", Prompt: "impl", Role: model.RoleBackend, CoversAC: []string{"AC-3.3"}},
		}},
		{"有 test 票负责 → 都通过", []model.ProposedTaskNode{
			{TempID: "be", Prompt: "impl", Role: model.RoleBackend, CoversAC: []string{"AC-3.3"}},
			{TempID: "te", Prompt: "verify", Role: model.RoleTest, CoversAC: []string{"AC-3.3"}, DependsOn: []string{"be"}},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := &model.Requirement{Acceptance: acItems("AC-3.3")}
			p := &model.SplitProposal{Nodes: c.nodes}
			errSplit := ValidateSplitProposal(req, p)
			errExpand := ValidateExpandProposal(req, p, nil)
			if (errSplit == nil) != (errExpand == nil) {
				t.Fatalf("两入口结论不一致：split=%v expand=%v", errSplit, errExpand)
			}
			if strings.Join(missingIds(errSplit), ",") != strings.Join(missingIds(errExpand), ",") {
				t.Fatalf("两入口缺失列表不一致：%v vs %v", missingIds(errSplit), missingIds(errExpand))
			}
		})
	}
}

// AC-3.4 存量票 role 缺失导致的拒绝，错误须逐条点名票 id、role 原值与命中 AC。
func TestExpandValidate_LegacyNonTestCitingTicketsNamedInError(t *testing.T) {
	req := &model.Requirement{Acceptance: acItems("AC-1.1")}
	existing := []*model.Task{
		{ID: "task-legacy", Role: "", CoversAC: []string{"AC-1.1"}},
	}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "fe", Prompt: "frontend", Role: model.RoleFrontend, CoversAC: []string{"AC-1.1"}},
	}}
	err := ValidateExpandProposal(req, p, existing)
	if err == nil {
		t.Fatal("存量票 role 非 test，expand 应被拒")
	}
	msg := err.Error()
	for _, want := range []string{"task-legacy", `role=""`, "not a test", "AC-1.1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("错误信息应含 %q，实际：%s", want, msg)
		}
	}
}

// AC-4.1 零 AC 结论与改动前一致，不出现新判据措辞。
func TestSplitValidate_ZeroACPathUnchanged(t *testing.T) {
	req := &model.Requirement{}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "n", Prompt: "impl"},
	}}
	err := ValidateSplitProposal(req, p)
	if err == nil {
		t.Fatal("零 AC 必须拒绝")
	}
	var need *ErrAcceptanceRequired
	if !errors.As(err, &need) {
		t.Fatalf("err=%v, want ErrAcceptanceRequired", err)
	}
	if !strings.Contains(err.Error(), "no acceptance") {
		t.Fatalf("文案应保持零 AC 结论，got %q", err.Error())
	}
	if strings.Contains(err.Error(), "test ticket") {
		t.Fatalf("零 AC 不该出现新判据措辞，got %q", err.Error())
	}
}

// AC-4.2 全 deferred 结论与改动前一致，不出现新判据措辞。
func TestSplitValidate_AllDeferredPathUnchanged(t *testing.T) {
	req := &model.Requirement{Acceptance: []model.AcceptanceItem{
		{ID: "AC-4.2", Text: "缓做", Deferred: true},
	}}
	p := &model.SplitProposal{Nodes: []model.ProposedTaskNode{
		{TempID: "n", Prompt: "impl", CoversAC: []string{"AC-4.2"}},
	}}
	err := ValidateSplitProposal(req, p)
	if err == nil {
		t.Fatal("全 deferred 必须拒绝")
	}
	var need *ErrAcceptanceRequired
	if !errors.As(err, &need) || !need.AllDeferred {
		t.Fatalf("err=%v, want ErrAcceptanceRequired{AllDeferred:true}", err)
	}
	if !strings.Contains(err.Error(), "every item is deferred") {
		t.Fatalf("文案应保持全 deferred 结论，got %q", err.Error())
	}
	if strings.Contains(err.Error(), "test ticket") {
		t.Fatalf("全 deferred 不该出现新判据措辞，got %q", err.Error())
	}
}

// AC-4.4 skip_ac_gate 只跳过文档验法块闸门，不跳过结构判据中的 AC 负责判据。
func TestSplitValidate_OwnershipNotBypassedBySkipACGate(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{
		Title: "skip gate", ProjectPath: t.TempDir(),
		Acceptance: acItems("AC-4.4"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rs.PutProposal(req.ID, []model.ProposedTaskNode{
		{TempID: "be", Prompt: "impl", Role: model.RoleBackend, CoversAC: []string{"AC-4.4"}},
	}, SplitOptions{SkipACGate: true})
	if err == nil {
		t.Fatal("skip_ac_gate 只跳过文档验法块闸门，不应绕过 AC 负责判据")
	}
	var own *ErrAcceptanceOwnership
	if !errors.As(err, &own) || len(missingIds(err)) < 1 {
		t.Fatalf("err=%v, want ErrAcceptanceOwnership with >=1 missing", err)
	}
}

// ── N3 / TK-04：15 条 AC 夹具驱动的拆票校验 ────────────────────────────────────
//
// 夹具 testdata/ac15_split.json 只差最后一张 test 票：partial 覆盖 7 条，full 补上
// 剩余 8 条。两例共用同一份需求与前三张实现票，把「拒绝 / 放行」的差异收敛到
// 「有没有 test 票负责」这一个变量上。

// ac15Fixture 是夹具文件的顶层结构；partial / full 只取 nodes。
type ac15Fixture struct {
	Requirement model.Requirement `json:"requirement"`
	Partial     struct {
		Nodes []model.ProposedTaskNode `json:"nodes"`
	} `json:"partial"`
	Full struct {
		Nodes []model.ProposedTaskNode `json:"nodes"`
	} `json:"full"`
}

func loadAC15Fixture(t *testing.T) ac15Fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/ac15_split.json")
	if err != nil {
		t.Fatalf("读夹具失败：%v", err)
	}
	var f ac15Fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("解析夹具失败：%v", err)
	}
	if len(f.Requirement.Acceptance) != 15 {
		t.Fatalf("夹具需求应有 15 条 AC，got %d", len(f.Requirement.Acceptance))
	}
	if len(f.Partial.Nodes) == 0 || len(f.Full.Nodes) == 0 {
		t.Fatal("夹具缺 partial / full 节点")
	}
	return f
}

// AC-1.2 15 条 AC 中 8 条只被实现票引用：拒绝，Missing 恰为那 8 条（升序、无多无少）。
func TestSplitValidate_SevenOfFifteenOwnedRejected(t *testing.T) {
	f := loadAC15Fixture(t)
	err := ValidateSplitProposal(&f.Requirement, &model.SplitProposal{Nodes: f.Partial.Nodes})
	if err == nil {
		t.Fatal("8 条 AC 无 test 票负责，拆票应被拒")
	}
	var own *ErrAcceptanceOwnership
	if !errors.As(err, &own) {
		t.Fatalf("err=%v, want ErrAcceptanceOwnership", err)
	}
	const want = "AC-1.2,AC-1.3,AC-1.4,AC-1.5,AC-3.1,AC-3.3,AC-4.1,AC-4.5"
	got := strings.Join(own.Missing, ",")
	if got != want {
		t.Fatalf("Missing 应恰为 8 条指定 id\n got: %s\nwant: %s", got, want)
	}
	if len(own.Missing) != 8 {
		t.Fatalf("Missing 应为 8 条，got %d: %v", len(own.Missing), own.Missing)
	}
	// 拒绝信息必须点名每条缺失 id，且把「引用但不是 test」的票列出来。
	for _, id := range own.Missing {
		if !strings.Contains(err.Error(), id) {
			t.Fatalf("错误信息应点名 %s，实际：%s", id, err.Error())
		}
	}
	if len(own.Citing) == 0 {
		t.Fatal("应列出引用了缺失 AC 但不是 test 的票")
	}
}

// AC-1.3 同一提案补一张 role=test 票覆盖剩余 8 条后，校验通过。
func TestSplitValidate_SevenOfFifteenOwnedPassesAfterTestNode(t *testing.T) {
	f := loadAC15Fixture(t)
	// 先确认 partial 确实被拒，否则「补票后通过」证明不了是补票起的作用。
	if err := ValidateSplitProposal(&f.Requirement, &model.SplitProposal{Nodes: f.Partial.Nodes}); err == nil {
		t.Fatal("前置：partial 应被拒")
	}
	if err := ValidateSplitProposal(&f.Requirement, &model.SplitProposal{Nodes: f.Full.Nodes}); err != nil {
		t.Fatalf("补 test 票覆盖剩余 8 条后应通过，got %v", err)
	}
}
