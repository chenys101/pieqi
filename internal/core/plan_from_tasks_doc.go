package core

import (
	"fmt"
	"regexp"
	"strings"

	"pieqi/internal/model"
)

// tasks.md → PlanDraft.Nodes 的落地通道。
//
// SSDD 第 4 章的产物是文档（票表 + 节点表 + 依赖图），但执行侧只认
// `PlanDraft.Nodes`（泳道编辑器改它、发布把它冻成 revision、物化把它变 Task）。
// 两者不接上，第 4 章写完就还是「文档孤岛」：任务 tab 空着，节点依赖无处可依。
//
// 只解析**表格**，不解析那张 ASCII 依赖图：图是给人看的总览，表格才是数据。
// 两处万一不一致，以票表的 depends_on 为准（它更细，且逐票可核），并在结果里
// 报出「图上多出来的边」让人自己判断 —— 不猜、不自动修。

var (
	ticketRowRe = regexp.MustCompile(`^\|\s*\*\*(TK-\d+)\*\*\s*\|`)
	nodeRowRe   = regexp.MustCompile(`^\|\s*\*\*(N\d+)\*\*\s*\|`)
	acIDRe      = regexp.MustCompile(`AC-\d+\.\d+`)
	ticketIDRe  = regexp.MustCompile(`TK-\d+`)
)

// 判断类 / 落笔类动词，用来拦「把评审既有文档写成执行票」。
//
// 只对**纯文档类票**生效（涉及面全是文档），且只在判断动词出现在落笔动词之前
// （或压根没有落笔动词）时拦 —— 判断「本次实现产物」是该做的事（test / 收尾票），
// 那类票的涉及面写的是代码或产出物路径，不走这条规则。
var (
	// 名词化的「评审」不算判断动作：评审结论 / 评审意见 / 评审记录 / 评审会。
	judgeNounRe   = regexp.MustCompile(`评审(结论|意见|记录|会)|评估结论`)
	judgingVerbRe = regexp.MustCompile(`评审|评估|审核|核定|是否合理|合理性|能否开工|能不能开工`)
	writingVerbRe = regexp.MustCompile(`落笔|写出|写入|写进|更新|改为|改成|改到|合入|提交|归档`)
)

// ParseTasksDoc 把 tasks.md 解析成执行节点列表。
//
// 期望的表格形状（列序固定，与 docs/notes/ssdd-chapters.md 第 4 章一致）：
//
//	| ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
//	| Node | 包含票 | 为什么合 | 建议 PR 主题 | 角色 |
//
// 角色列可省：省了就按 PR 主题前缀与涉及面路径推断（guessNodeRole），
// 推不出来才落到 backend。**不要按 `test:` 前缀判 test** —— 见 guessNodeRole。
func ParseTasksDoc(md string) ([]model.NodeRevision, error) {
	type ticket struct {
		id, title, scope, verify string
		covers                   []string
		deps                     []string
	}
	tickets := map[string]*ticket{}
	var ticketOrder []string

	type nodeRow struct {
		id, tickets, why, pr, role string
	}
	var nodes []nodeRow

	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if m := ticketRowRe.FindStringSubmatch(line); m != nil {
			cols := splitTableRow(line)
			// cols: ID | 做什么 | 涉及面 | depends_on | covers_ac | 验法
			if len(cols) < 6 {
				return nil, fmt.Errorf("票表行 %s 只有 %d 列，期望 6 列", m[1], len(cols))
			}
			t := &ticket{
				id:     m[1],
				title:  cols[1],
				scope:  cols[2],
				covers: acIDRe.FindAllString(cols[4], -1),
				verify: cols[5],
			}
			if !isDash(cols[3]) {
				t.deps = ticketIDRe.FindAllString(cols[3], -1)
			}
			if _, dup := tickets[t.id]; dup {
				return nil, fmt.Errorf("票 %s 重复出现", t.id)
			}
			tickets[t.id] = t
			ticketOrder = append(ticketOrder, t.id)
			continue
		}
		if m := nodeRowRe.FindStringSubmatch(line); m != nil {
			cols := splitTableRow(line)
			// cols: Node | 包含票 | 为什么合 | 建议 PR 主题 | 角色（可省）
			if len(cols) < 4 {
				return nil, fmt.Errorf("节点表行 %s 只有 %d 列，期望 4 列以上", m[1], len(cols))
			}
			row := nodeRow{id: m[1], tickets: cols[1], why: cols[2], pr: cols[3]}
			if len(cols) >= 5 {
				row.role = cols[4]
			}
			nodes = append(nodes, row)
		}
	}

	if len(tickets) == 0 {
		return nil, fmt.Errorf("tasks.md 里没找到票表：期望 `| **TK-01** | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |`")
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("tasks.md 里没找到节点表：期望 `| **N1** | TK-01 | 为什么合 | PR 主题 |`")
	}

	// 判断类工作不能拆成执行票：判断对象在规划期就已存在（既有方案 / 文档 / 设计稿）时，
	// 结论是后续所有 AC 与票的前提 —— 排进 DAG 首位等于契约未定先拆票；一旦判出
	// 「方案要改」，下游票全部作废重拆。而 review 不进自愈链，判错也没人知道。
	for _, id := range ticketOrder {
		t := tickets[id]
		if !looksLikeDocScope(t.scope) {
			continue
		}
		if why := judgingWorkReason(t.title); why != "" {
			return nil, fmt.Errorf(
				"票 %s 是「判断既有文档」的活（%s），不能拆成执行票。\n"+
					"判断一件规划期已存在的文档 / 方案是否合理，必须在第 1–3 章做完"+
					"（结论写进 requirement.md 的评审结论），执行票对文档只做「落笔 + 合入」。\n"+
					"若这张票判断的是本次执行产物（实现结果 / 验收报告），把涉及面写成产出物路径，不要写被评审的文档",
				id, why)
		}
	}

	// 票 → 节点（一张票只能属于一个节点，否则同一改动会被派两遍）
	owner := map[string]string{}
	out := make([]model.NodeRevision, 0, len(nodes))
	for _, n := range nodes {
		ids := ticketIDRe.FindAllString(n.tickets, -1)
		if len(ids) == 0 {
			return nil, fmt.Errorf("节点 %s 没写包含哪些票", n.id)
		}
		role, rerr := parseNodeRole(n.role)
		if rerr != nil {
			return nil, fmt.Errorf("节点 %s：%w", n.id, rerr)
		}
		rev := model.NodeRevision{
			NodeID: n.id,
			// 标题会出现在泳道和任务名里，反引号是文档排版用的，剥掉。
			Title:   stripInlineMarkdown(strings.TrimSpace(n.pr)),
			Role:    role,
			Tickets: make([]model.PlanTicket, 0, len(ids)),
		}
		if rev.Title == "" {
			rev.Title = n.id
		}
		var cob []string
		var promptB strings.Builder
		promptB.WriteString(fmt.Sprintf("## 执行节点 %s（%d 张票）\n", n.id, len(ids)))
		if !isDash(n.why) {
			promptB.WriteString("为什么合成一个节点：" + n.why + "\n")
		}
		promptB.WriteString("\n## 票\n")
		for _, tid := range ids {
			t, ok := tickets[tid]
			if !ok {
				return nil, fmt.Errorf("节点 %s 引用了不存在的票 %s", n.id, tid)
			}
			if prev, dup := owner[tid]; dup {
				return nil, fmt.Errorf("票 %s 同时属于节点 %s 和 %s", tid, prev, n.id)
			}
			owner[tid] = n.id
			rev.Tickets = append(rev.Tickets, model.PlanTicket{
				ID:        t.id,
				Title:     stripInlineMarkdown(t.title),
				Scope:     stripInlineMarkdown(dashToEmpty(t.scope)),
				CoversAC:  t.covers,
				Verify:    t.verify,
				DependsOn: t.deps,
			})
			cob = appendUnique(cob, t.covers...)
			promptB.WriteString("\n### " + t.id + " · " + t.title + "\n")
			if !isDash(t.scope) {
				promptB.WriteString("- 涉及面：" + t.scope + "\n")
			}
			if len(t.covers) > 0 {
				promptB.WriteString("- 覆盖 AC：" + strings.Join(t.covers, ", ") + "\n")
			}
			if !isDash(t.verify) {
				promptB.WriteString("- 验法：" + t.verify + "\n")
			}
			if len(t.deps) > 0 {
				promptB.WriteString("- 依赖：" + strings.Join(t.deps, ", ") + "\n")
			}
		}
		if rev.Role == "" {
			rev.Role = guessNodeRole(n.pr, rev.Tickets)
		}
		rev.CoversAC = cob
		rev.Prompt = promptB.String()
		out = append(out, rev)
	}

	// 每张票都得有归属，没归属的票执行时不会有人做 —— 静默丢掉最危险。
	var orphans []string
	for _, id := range ticketOrder {
		if _, ok := owner[id]; !ok {
			orphans = append(orphans, id)
		}
	}
	if len(orphans) > 0 {
		return nil, fmt.Errorf("这些票没有归入任何节点：%s", strings.Join(orphans, ", "))
	}

	// 节点依赖由**票依赖**推出：票 A 依赖票 B，则 A 所在节点依赖 B 所在节点。
	// 这样节点图与票级依赖永远一致，不会出现「票说等 B、节点没说」的错位。
	for i := range out {
		var deps []string
		for _, t := range out[i].Tickets {
			for _, d := range t.DependsOn {
				if _, ok := tickets[d]; !ok {
					return nil, fmt.Errorf("票 %s 依赖不存在的票 %s", t.ID, d)
				}
				dn := owner[d]
				if dn != "" && dn != out[i].NodeID {
					deps = appendUnique(deps, dn)
				}
			}
		}
		out[i].DependsOnNodes = deps
	}

	// 环检测：节点图有环时物化会造出互相等待的任务，永远跑不起来。
	if cyc := findNodeCycle(out); len(cyc) > 0 {
		return nil, fmt.Errorf("节点依赖成环：%s", strings.Join(cyc, " → "))
	}
	return out, nil
}

// parseNodeRole 读节点表的角色列。空 / — 表示文档没写（交给 guessNodeRole），
// 写了但不在取值范围内就报错：静默当成 backend 会把「文档写错」藏成「派活错了」。
func parseNodeRole(raw string) (model.TaskRole, error) {
	s := strings.ToLower(stripInlineMarkdown(strings.TrimSpace(raw)))
	if isDash(s) {
		return "", nil
	}
	switch model.TaskRole(s) {
	case model.RoleBackend, model.RoleFrontend, model.RoleTest, model.RoleDesign, model.RoleReview, model.RoleFix:
		return model.TaskRole(s), nil
	}
	return "", fmt.Errorf("角色 %q 不在取值范围内（backend / frontend / test / design / review / fix）", strings.TrimSpace(raw))
}

// guessNodeRole 文档没写角色时的兜底：只用**文档里已有的事实**推，不猜业务。
//
// 顺序：
//  1. PR 主题 `docs:` → review（这一节点就是文档/审计动作）
//  2. 节点里每张票的涉及面都只碰文档 → review
//  3. 涉及面含前端路径 → frontend
//  4. 其余 → backend
//
// **不按 `test:` 前缀判 test**：PR 主题写 `test(...)` 不代表这节点是测试票，
// 它常常是「带测试的实现票」（本需求 N5 的 TK-07/08 就是改 ingest/adapter）。
// 判成 test 会让执行方以为不用改代码，也拿不到实现类 DoD 的 PR 证据要求。
func guessNodeRole(pr string, ts []model.PlanTicket) model.TaskRole {
	p := strings.ToLower(strings.TrimSpace(pr))
	if strings.HasPrefix(p, "docs:") || strings.HasPrefix(p, "docs(") {
		return model.RoleReview
	}
	if len(ts) > 0 {
		allDocs := true
		for _, t := range ts {
			if !looksLikeDocScope(t.Scope) {
				allDocs = false
				break
			}
		}
		if allDocs {
			return model.RoleReview
		}
		for _, t := range ts {
			s := strings.ToLower(t.Scope)
			if strings.Contains(s, "web/") || strings.Contains(s, ".vue") || strings.Contains(s, ".tsx") {
				return model.RoleFrontend
			}
		}
	}
	return model.RoleBackend
}

// judgingWorkReason 判断这张纯文档票是不是在「评一份已存在的文档」。
// 返回空串表示放行；非空是给用户看的理由片段。
//
// 判据：剥掉名词化的「评审结论」后，判断动词出现在落笔动词**之前**（或压根没有落笔动词）。
// 反例（放行）：「按评审结论更新 docs/x.md 并合入」—— 落笔动词在前，判断只是引用。
func judgingWorkReason(title string) string {
	s := judgeNounRe.ReplaceAllString(title, "")
	j := judgingVerbRe.FindStringIndex(s)
	if j == nil {
		return ""
	}
	if w := writingVerbRe.FindStringIndex(s); w != nil && w[0] < j[0] {
		return ""
	}
	return "票面：「" + strings.TrimSpace(s) + "」"
}

// looksLikeDocScope 涉及面是不是纯文档（出现代码/配置路径就不算）。
func looksLikeDocScope(scope string) bool {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "" {
		return false
	}
	for _, code := range []string{"internal/", "cmd/", "pkg/", "web/", "configs/", "go.mod", "go.sum"} {
		if strings.Contains(s, code) {
			return false
		}
	}
	return strings.Contains(s, "docs/") || strings.Contains(s, ".md") || strings.Contains(s, "文档")
}

// findNodeCycle 返回一个环（为空表示无环）。
func findNodeCycle(nodes []model.NodeRevision) []string {
	deps := make(map[string][]string, len(nodes))
	known := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		known[n.NodeID] = true
		deps[n.NodeID] = n.DependsOnNodes
	}
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var path []string
	var found []string
	var dfs func(u string) bool
	dfs = func(u string) bool {
		color[u] = gray
		path = append(path, u)
		for _, v := range deps[u] {
			if !known[v] {
				return false // 悬空依赖由调用方另行校验
			}
			switch color[v] {
			case gray:
				found = append(append([]string{}, path...), v)
				return true
			case white:
				if dfs(v) {
					return true
				}
			}
		}
		path = path[:len(path)-1]
		color[u] = black
		return false
	}
	for _, n := range nodes {
		if color[n.NodeID] == white {
			path = path[:0]
			if dfs(n.NodeID) {
				return found
			}
		}
	}
	return nil
}

// splitTableRow 按 `|` 切一行表格，去掉首尾竖线与每格空白。
func splitTableRow(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// isDash 文档里表示「无」的几种写法：— / - / 空。
func isDash(s string) bool {
	t := strings.TrimSpace(s)
	return t == "" || t == "—" || t == "-" || t == "（无）"
}

func dashToEmpty(s string) string {
	if isDash(s) {
		return ""
	}
	return strings.TrimSpace(s)
}

func appendUnique(dst []string, items ...string) []string {
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it == "" {
			continue
		}
		dup := false
		for _, d := range dst {
			if d == it {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, it)
		}
	}
	return dst
}

// ImportPlanDraftFromTasksDoc 读 tasks.md → 存成 PlanDraft（stage=split）。
//
// 替换而不是合并：tasks.md 是第 4 章的唯一产物，重写它就是要重排票与节点。
// 已有 draft 若被人工改过，调用方应当先确认 —— 这个函数只负责「文档说什么就是什么」。
func (s *RequirementStore) ImportPlanDraftFromTasksDoc(requirementID string) (*model.PlanDraft, []model.NodeRevision, error) {
	md, err := s.ReadPlanDoc(requirementID, "tasks.md")
	if err != nil {
		return nil, nil, err
	}
	nodes, err := ParseTasksDoc(md)
	if err != nil {
		return nil, nil, err
	}
	// 保留既有 assertions（假设 / 待确认项是人填的，跟文档无关）
	var assertions []model.PlanAssertion
	if r, ok := s.Get(requirementID); ok && r.PlanDraft != nil {
		assertions = r.PlanDraft.Assertions
	}
	draft, err := s.SavePlanDraft(requirementID, &model.PlanDraft{
		Stage:      model.PlanStageSplit,
		Nodes:      nodes,
		Assertions: assertions,
	})
	if err != nil {
		return nil, nil, err
	}
	return draft, nodes, nil
}
