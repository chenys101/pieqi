package core

import (
	"fmt"
	"sort"
	"strings"

	"pieqi/internal/model"
)

// ErrAcceptanceRequired 需求没有一条可核对的 AC 时拒绝拆分。
//
// 票的 covers_ac 是 AC id。需求一条 AC 都没有时，这些 id 没有任何落点 ——
// 但这里原来放行（`len(need)==0 → nil`），于是 agent 只要从别处的文档搬一套 AC 编号，
// 票就能「合法」落地：界面显示拆分成功，验收时才发现每条 covers_ac 都指向不存在的 AC，
// 而 Business 章（AC 清单）实际是空的、被整章跳过。零 AC 是拆票的前置缺失，不是可选信息。
type ErrAcceptanceRequired struct {
	// Cited 提案引用到的 AC id（去重排序）；用于在提示里让人看清 agent 是照哪套 AC 拆的。
	Cited []string
	// Total 引用总数（去重前不去重都行，这里给去重后的数量）。
	Total int
	// AllDeferred 需求里有 AC，但全标了 deferred。
	AllDeferred bool
}

func (e *ErrAcceptanceRequired) Error() string {
	if e.AllDeferred {
		return "requirement has no active acceptance: every item is deferred, so no AC can be verified"
	}
	if e.Total > 0 {
		return fmt.Sprintf(
			"requirement has no acceptance: proposal cites %d AC ids (%s) that do not exist on this requirement",
			e.Total, strings.Join(previewIDs(e.Cited, 5), ", "))
	}
	return "requirement has no acceptance: add at least one verifiable AC before splitting"
}

func previewIDs(ids []string, n int) []string {
	if len(ids) <= n {
		return ids
	}
	out := append([]string(nil), ids[:n]...)
	return append(out, "…")
}

// acCitingTicket 引用了验收 AC、但角色不是 test 的票：只用于 ErrAcceptanceOwnership 的逐条诊断，
// 让存量数据里「role 缺失 / 错标」的票能被定位到，而不是只给一句「无人负责」。
type acCitingTicket struct {
	ID     string   // existing: Task.ID；提案: Node.TempID
	Source string   // "task" | "proposal"
	Role   string   // 原值，空串保留（不猜角色、不补默认值）
	Covers []string // 与 need 的交集，升序、去重
}

// ErrAcceptanceOwnership 每条 AC 都被引用了，却没有一张 role=test 的票负责验收。
//
// 与 ErrAcceptanceRequired（零 AC）、「uncovered acceptance:」（完全无人引用）三分：
// 这里点名没人负责的 AC，并附上「引用了这些 AC 但角色不是 test」的票，
// 让作者一眼看出该补 test 票、以及哪些历史票的 role 需要补正。
type ErrAcceptanceOwnership struct {
	Missing []string         // 无人负责的 AC，升序、去重
	Citing  []acCitingTicket // 引用了 Missing 中任一 AC 且 role != test 的票
}

func (e *ErrAcceptanceOwnership) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "acceptance not owned by any test ticket: %s\n", strings.Join(e.Missing, ", "))
	for _, tk := range e.Citing {
		fmt.Fprintf(&b, "- %s %s (role=%q) covers %s but is not a test ticket\n",
			tk.Source, tk.ID, tk.Role, strings.Join(tk.Covers, ", "))
	}
	b.WriteString("add at least one role=test ticket whose covers_ac includes the ACs above; implementation tickets citing an AC express scope and do not count as acceptance")
	return b.String()
}

// hasActiveAcceptance 需求是否至少有一条可核对的 AC（有 id 且未 deferred）。
func hasActiveAcceptance(acs []model.AcceptanceItem) bool {
	for _, ac := range acs {
		if !ac.Deferred && strings.TrimSpace(ac.ID) != "" {
			return true
		}
	}
	return false
}

// acceptanceRequiredErr 构造零 AC 错误，附带提案引用的 AC id（帮人看清差异）。
func acceptanceRequiredErr(acs []model.AcceptanceItem, nodes []model.ProposedTaskNode) *ErrAcceptanceRequired {
	allDeferred := len(acs) > 0 && !hasActiveAcceptance(acs)
	seen := make(map[string]struct{})
	var cited []string
	for _, n := range nodes {
		for _, ac := range n.CoversAC {
			ac = strings.TrimSpace(ac)
			if ac == "" {
				continue
			}
			if _, ok := seen[ac]; ok {
				continue
			}
			seen[ac] = struct{}{}
			cited = append(cited, ac)
		}
	}
	sort.Strings(cited)
	return &ErrAcceptanceRequired{Cited: cited, Total: len(cited), AllDeferred: allDeferred}
}

// ValidateSplitProposal fail-closed 校验首次拆分提案（ADR-0021 §3.4）。
//
// DependsOn 只能指向本提案内 TempID；有未 deferred 的 AC 时须被本提案覆盖。
func ValidateSplitProposal(req *model.Requirement, p *model.SplitProposal) error {
	return validateProposal(req, p, nil)
}

// ValidateExpandProposal 校验渐进 expand：DependsOn 可指向提案 TempID 或同需求已有 Task ID；
// AC 由「已有 Task.covers_ac ∪ 提案」联合覆盖。
func ValidateExpandProposal(req *model.Requirement, p *model.SplitProposal, existing []*model.Task) error {
	return validateProposal(req, p, existing)
}

func validateProposal(req *model.Requirement, p *model.SplitProposal, existing []*model.Task) error {
	if p == nil {
		return fmt.Errorf("nil proposal")
	}
	if len(p.Nodes) == 0 {
		return fmt.Errorf("proposal has no nodes")
	}
	ids := make(map[string]struct{}, len(p.Nodes))
	for i, n := range p.Nodes {
		tid := strings.TrimSpace(n.TempID)
		if tid == "" {
			return fmt.Errorf("node[%d]: temp_id required", i)
		}
		if _, dup := ids[tid]; dup {
			return fmt.Errorf("duplicate temp_id %q", tid)
		}
		ids[tid] = struct{}{}
		if strings.TrimSpace(n.Prompt) == "" {
			return fmt.Errorf("node %q: prompt required", tid)
		}
	}
	existingIDs := make(map[string]struct{})
	for _, t := range existing {
		if t != nil && t.ID != "" {
			existingIDs[t.ID] = struct{}{}
		}
	}
	for _, n := range p.Nodes {
		for _, dep := range n.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				continue
			}
			if dep == n.TempID {
				return fmt.Errorf("node %q: self-dependency", n.TempID)
			}
			_, inProposal := ids[dep]
			_, inExisting := existingIDs[dep]
			if !inProposal && !inExisting {
				return fmt.Errorf("node %q: depends_on unknown id %q", n.TempID, dep)
			}
		}
	}
	if err := detectCycle(p.Nodes); err != nil {
		return err
	}
	if err := checkTestDependsOn(p.Nodes); err != nil {
		return err
	}
	if req != nil {
		// 顺序固定：先判「有没有人引用」，全过后再判「有没有 test 票负责」。
		// 两类错误互不吞并（R-U5），且都走结构校验阶段，早于文档闸门 / skip_ac_gate。
		if err := checkACCoverage(req.Acceptance, p.Nodes, existing); err != nil {
			return err
		}
		if err := checkACOwnership(req.Acceptance, p.Nodes, existing); err != nil {
			return err
		}
	}
	return nil
}

// ValidateSplitProposalWithPack 在 ValidateSplitProposal 之上叠加 Pack 闸门。
// force=true 时跳过 max_nodes 硬拦（仍拦 FE/BE 与并行上限）。
func ValidateSplitProposalWithPack(req *model.Requirement, p *model.SplitProposal, packGates func([]model.ProposedTaskNode) error) error {
	if err := ValidateSplitProposal(req, p); err != nil {
		return err
	}
	if packGates != nil && p != nil {
		if err := packGates(p.Nodes); err != nil {
			return err
		}
	}
	return nil
}

// acCoverageSnapshot 一次扫描算齐两组判据共用的口径：
// need（非 deferred、id 非空，升序）、cited（任意角色引用的 AC）、
// owned（仅 role=test 引用的 AC）、citing（引用了 need 但角色不是 test 的票）。
//
// checkACCoverage 与 checkACOwnership 都从这里取数，避免「引用」与「负责」各算一份 need
// 而在扩 deferred / trim / 角色规则时各自漂移。收集器是内部函数，对调用方不可见。
type acCoverageSnapshot struct {
	need   []string
	cited  map[string]struct{}
	owned  map[string]struct{}
	citing []acCitingTicket
}

func collectACCoverage(acs []model.AcceptanceItem, nodes []model.ProposedTaskNode, existing []*model.Task) acCoverageSnapshot {
	snap := acCoverageSnapshot{
		cited: make(map[string]struct{}),
		owned: make(map[string]struct{}),
	}
	needSet := make(map[string]struct{})
	for _, ac := range acs {
		if ac.Deferred || strings.TrimSpace(ac.ID) == "" {
			continue
		}
		needSet[ac.ID] = struct{}{}
	}
	for id := range needSet {
		snap.need = append(snap.need, id)
	}
	sort.Strings(snap.need)

	// coversInNeed 取一张票引用的、且确实属于需求集合的 AC（升序、去重），用于诊断行。
	coversInNeed := func(ids []string) []string {
		seen := make(map[string]struct{})
		var out []string
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if _, ok := needSet[id]; !ok {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
		sort.Strings(out)
		return out
	}

	collectTicket := func(covers []string, isTest bool, ticket acCitingTicket, includeCiting bool) {
		for _, ac := range covers {
			ac = strings.TrimSpace(ac)
			if ac == "" {
				continue
			}
			snap.cited[ac] = struct{}{}
			if isTest {
				snap.owned[ac] = struct{}{}
			}
		}
		if includeCiting {
			ticket.Covers = coversInNeed(covers)
			if len(ticket.Covers) > 0 {
				snap.citing = append(snap.citing, ticket)
			}
		}
	}

	for _, t := range existing {
		if t == nil {
			continue
		}
		isTest := t.Role == model.RoleTest
		collectTicket(t.CoversAC, isTest, acCitingTicket{
			ID: t.ID, Source: "task", Role: string(t.Role),
		}, !isTest)
	}
	for _, n := range nodes {
		isTest := n.Role == model.RoleTest
		collectTicket(n.CoversAC, isTest, acCitingTicket{
			ID: n.TempID, Source: "proposal", Role: string(n.Role),
		}, !isTest)
	}

	// 诊断行稳定顺序：历史票在前、提案票在后，各按 id 升序。
	sort.SliceStable(snap.citing, func(i, j int) bool {
		ri, rj := sourceRank(snap.citing[i].Source), sourceRank(snap.citing[j].Source)
		if ri != rj {
			return ri < rj
		}
		return snap.citing[i].ID < snap.citing[j].ID
	})
	return snap
}

func sourceRank(source string) int {
	if source == "task" {
		return 0
	}
	return 1
}

// missingAC 返回 need 中不在 have 里的 id；need 已升序，故结果也升序、稳定。
func missingAC(need []string, have map[string]struct{}) []string {
	var out []string
	for _, id := range need {
		if _, ok := have[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}

func checkACCoverage(acs []model.AcceptanceItem, nodes []model.ProposedTaskNode, existing []*model.Task) error {
	snap := collectACCoverage(acs, nodes, existing)
	if len(snap.need) == 0 {
		// 零 AC（或全 deferred）不给过：票的 covers_ac 会变成一串悬空引用。
		return acceptanceRequiredErr(acs, nodes)
	}
	missing := missingAC(snap.need, snap.cited)
	if len(missing) > 0 {
		return fmt.Errorf("uncovered acceptance: %s", strings.Join(missing, ", "))
	}
	return nil
}

// checkACOwnership 每条非 deferred AC 除了「被引用」，还必须被至少一张 role=test 的票负责。
// 与 checkACCoverage 分开：失败含义、错误类型、修复动作都不同（补任意票 vs 补 test 票）。
func checkACOwnership(acs []model.AcceptanceItem, nodes []model.ProposedTaskNode, existing []*model.Task) error {
	snap := collectACCoverage(acs, nodes, existing)
	if len(snap.need) == 0 {
		return nil // 防御性：零 AC 由 checkACCoverage 先拦，单独调用也不误伤
	}
	missing := missingAC(snap.need, snap.owned)
	if len(missing) == 0 {
		return nil
	}
	missingSet := make(map[string]struct{}, len(missing))
	for _, id := range missing {
		missingSet[id] = struct{}{}
	}
	var citing []acCitingTicket
	for _, tk := range snap.citing {
		var covers []string
		for _, id := range tk.Covers {
			if _, ok := missingSet[id]; ok {
				covers = append(covers, id)
			}
		}
		if len(covers) == 0 {
			continue
		}
		tk.Covers = covers
		citing = append(citing, tk)
	}
	return &ErrAcceptanceOwnership{Missing: missing, Citing: citing}
}

func detectCycle(nodes []model.ProposedTaskNode) error {
	adj := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		// 只在提案内边上看环；依赖已有 Task 的边不参与环检测（已存在节点不会在提案里成环）
		var deps []string
		ids := make(map[string]struct{}, len(nodes))
		for _, x := range nodes {
			ids[x.TempID] = struct{}{}
		}
		for _, d := range n.DependsOn {
			d = strings.TrimSpace(d)
			if _, ok := ids[d]; ok {
				deps = append(deps, d)
			}
		}
		adj[n.TempID] = deps
	}
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[string]int, len(nodes))
	var visit func(string) error
	visit = func(u string) error {
		color[u] = gray
		for _, v := range adj[u] {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			switch color[v] {
			case gray:
				return fmt.Errorf("dependency cycle involving %q", v)
			case white:
				if err := visit(v); err != nil {
					return err
				}
			}
		}
		color[u] = black
		return nil
	}
	for _, n := range nodes {
		if color[n.TempID] == white {
			if err := visit(n.TempID); err != nil {
				return err
			}
		}
	}
	return nil
}
