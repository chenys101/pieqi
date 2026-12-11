// requirement_acceptance_result.go 非实现票报告里的逐条结论表 → 回填 AC 证据（SQLite）。
//
// 背景（2026-11-29 复盘）：`AcceptanceItem.EvidenceRef` 是验收闸的唯一自动证据位，
// 但全仓此前**没有任何写入点** —— 只有人验会写 `HumanResult`。于是一条需求把 7 张票
// 全跑绿、T01–T20 全 PASS 写进报告，系统仍显示「验收 0 / 30、还缺 30 条证据」，
// 每条都得人手点一次「人验通过」。票绿是主张，证据要能追溯到「哪张票、跑了什么、结果多少」。
//
// 通道只有一条：**票报告（docs/ / reports/）里的三列结论表**。OnTaskCompleted 当场解析，
// 写入 Requirement.Acceptance[].EvidenceRef（落 SQLite）。不读 `.pieqi/acceptance.json`，
// 也不解析会话正文围栏 JSON —— 散文与双写契约都会漂，表才是人读与机器共用的一份产物。
// worktree 可能被回收，所以必须在完成时读完；长期真相在库里，不在工作区文件。
package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"pieqi/internal/model"
)

// AcceptanceResultItem 一条 AC 结论（报告表解析中间态；持久化字段是 EvidenceRef）。
//
// Evidence 不是可选装饰：`pass=true` 但没有 evidence 的条目**会被丢弃**。
// 理由与后果闸一致 —— 没有可复述的「命令 + 退出码 + 关键数字」就等于票绿自称，
// 不构成证据；宁可留在 pending 让人验，也不要让一个空 pass 把闸放开。
type AcceptanceResultItem struct {
	AC       string
	Pass     bool
	Evidence string
}

// evidenceMaxRunes EvidenceRef 的长度上限。它是给人看的一行摘要，不是日志正文。
const evidenceMaxRunes = 400

func normalizeAcceptanceResults(in []AcceptanceResultItem) []AcceptanceResultItem {
	seen := map[string]int{}
	var out []AcceptanceResultItem
	for _, it := range in {
		ac := strings.TrimSpace(it.AC)
		if ac == "" {
			continue
		}
		ev := strings.TrimSpace(it.Evidence)
		if it.Pass && ev == "" {
			// 空证据的 pass 不算结论：丢掉，让这条 AC 留在 pending。
			continue
		}
		it.AC = ac
		it.Evidence = truncateRunes(ev, evidenceMaxRunes)
		if i, ok := seen[ac]; ok {
			// 同一条 AC 重复出现：后写的覆盖前面的（agent 常先写 fail 再补跑写 pass）。
			out[i] = it
			continue
		}
		seen[ac] = len(out)
		out = append(out, it)
	}
	return out
}

// collectAcceptanceResults 只认报告结论表（docs/ / reports/）。
//
// ctx 带当前需求的 id 与文档短名：worktree 里可能躺着别的需求的报告（演练里
// pieqi-ui 的 29 行审计表盖过本需求的 4 行 test-report），必须按归属过滤。
func collectAcceptanceResults(t *model.Task, ctx AcceptanceReportContext) []AcceptanceResultItem {
	if t == nil {
		return nil
	}
	root := strings.TrimSpace(t.WorktreePath)
	if root == "" {
		root = strings.TrimSpace(t.ProjectPath)
	}
	if root == "" {
		return nil
	}
	return ParseAcceptanceReport(root, ctx)
}

// acceptanceRowRe 报告里的一条结论行：首列是 AC 编号。
var acceptanceRowRe = regexp.MustCompile(`^AC-\d+\.\d+$`)

// reportScanMaxFiles / reportScanMaxBytes 扫描上限：报告目录不该无限大，
// 一张票的验收报告通常就是几百行；超了直接放弃解析（宁可退回人验）。
//
// 1MB 只是兜底：预算按遍历顺序消耗，docs/adr/ 与 docs/archive/ 排在最前就能把它吃光，
// docs/changes/<slug>/ 里的报告永远轮不到（实测 acceptance/ingest 恒为 applied=0）。
// 调大预算只是推迟问题；主路径已改为按 slug 收窄（见 reportScanBases），
// 预算只对「无 slug 的全树兼容路径」生效。
const (
	reportScanMaxFiles = 200
	reportScanMaxBytes = 1 << 20
)

// AcceptanceReportContext 报告归属判据：当前需求的 id 与文档短名（分支末两段）。
//
// 零值（两个字段都空）不启用归属过滤，沿用「取条数最多」的旧逻辑 —— 既有测试与
// 历史报告（docs/acceptance/ 那种非 slug 目录、没有归属头）不能被新规则打破。
type AcceptanceReportContext struct {
	RequirementID string
	Slug          string
}

func (c AcceptanceReportContext) enabled() bool {
	return strings.TrimSpace(c.RequirementID) != "" || strings.TrimSpace(c.Slug) != ""
}

var (
	// 「需求 id `9f408f43`」——报告头部的归属声明。
	//
	// 冒号只在「需求 id」分支上可选：真实模板写的是「需求 id `<id>`」（空格 + 反引号，无冒号，
	// 全仓 432 份），带冒号的是历史少数（5 份）。裸「需求：」分支仍强制冒号 —— 少了它，
	// 散文里的「本需求 `<id>` 的…」会被当成归属声明。
	// 只认后面跟着 id 形状 token 的行；散文里的「需求：…」不会误判。
	reportReqIDRe = regexp.MustCompile("(?i)需求(?:\\s*id\\s*[:：]?|\\s*[:：])[`\\s]*([0-9a-f][0-9a-f-]{5,})")
	// 「对象：docs/changes/<slug>/requirement.md」——被评审对象路径。
	reportObjectPathRe = regexp.MustCompile("docs/changes/([^\\s`|，。、）)】]+)")
)

// ParseAcceptanceReport 在 worktree 的 docs 下找「逐条结论表」并解析。
//
// 只认一种写法（写进交付纪律，agent 照抄即可）：
//
//	| AC-2.1 | PASS | go test ./x -run T01 -> ok; elapsed=809ms |
//
// 带归属上下文（ctx 非零值）时**只采信归属匹配的报告**：报告头部必须声明
// 「需求 id」或「对象：docs/changes/<slug>」，且与当前需求一致。无归属声明的文件
// 一律不参与 —— worktree 里常躺着别的需求的报告，靠行数取胜会把别人的 AC 写进本需求
// （演练里 R1 的 AC-1.2 被写成旧需求 ed5e2024 的证据）。多个匹配文件里仍取条数最多
// 的那份（终验报告通常比草稿全）。
//
// 不带 ctx（零值）时不启用归属过滤，保留「取条数最多」的旧行为，供历史报告与只按
// 目录取表的调用方使用。
//
// 扫描范围：ctx 带 Slug 时只扫 <root>/docs/changes/<slug>/ 一个目录，不再全树遍历。
// 理由见 reportScanBases。
func ParseAcceptanceReport(root string, ctx ...AcceptanceReportContext) []AcceptanceResultItem {
	var rc AcceptanceReportContext
	if len(ctx) > 0 {
		rc = ctx[0]
	}
	enforceOwnership := rc.enabled()
	best, bestN := []AcceptanceResultItem(nil), 0
	files, n := 0, 0
	for _, base := range reportScanBases(root, rc.Slug) {
		_ = filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil || files >= reportScanMaxFiles || n > reportScanMaxBytes {
				return nil
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") && path != base {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			if st, serr := d.Info(); serr != nil || st.Size() > reportScanMaxBytes {
				return nil
			}
			files++
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil
			}
			n += len(raw)
			if enforceOwnership {
				declared, match := reportOwnership(string(raw), rc)
				if !declared || !match {
					return nil // 无归属声明或属于别的需求：一律不参与
				}
			}
			items := ParseAcceptanceTable(string(raw))
			if len(items) > bestN {
				best, bestN = items, len(items)
			}
			return nil
		})
	}
	return best
}

// reportScanBases 返回要遍历的根目录。
//
// 有 slug 时只扫 docs/changes/<slug>/ 一个目录：全树扫描的 1MB 预算按遍历顺序消耗，
// docs/adr/ 与 docs/archive/ 排在前面就能把它吃光，真正的报告目录永远走不到
// （实测 acceptance/ingest 恒为 applied=0）。调大预算只是推迟问题；按 slug 收窄既
// 绕开预算，又从源头上不会读到别的需求的报告 —— 比事后用归属正则过滤更根本。
//
// slug 为空、含 ".." 或清理后越出 root 时回退全树（历史需求兼容）。
func reportScanBases(root, slug string) []string {
	if dir, ok := slugDocsDir(root, slug); ok {
		return []string{dir}
	}
	return []string{filepath.Join(root, "docs"), filepath.Join(root, "reports")}
}

// slugDocsDir 把 slug（形如 20261210/336a0df1）映射到 <root>/docs/changes/<slug>。
// 返回 ok=false 表示 slug 不可用（空 / 含 .. / 越出 root），调用方回退全树。
func slugDocsDir(root, slug string) (string, bool) {
	s := strings.Trim(strings.TrimSpace(slug), "/\\")
	if s == "" {
		return "", false
	}
	for _, seg := range strings.Split(strings.ReplaceAll(s, "\\", "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	base := filepath.Join(root, "docs", "changes", filepath.FromSlash(s))
	// 双保险：清理后仍必须落在 root 之下，防止分支名里的路径分隔符把扫描带出去。
	rel, err := filepath.Rel(root, base)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return base, true
}

// reportOwnership 解析报告头部的归属声明，返回（是否声明, 是否匹配当前需求）。
//
// 需求 id 优先于「对象路径」：同一条报告的头部可能两者都有，id 是更强的身份锚。
// 只看前 60 行 —— 正文里引用的 docs/changes 路径不算归属。
func reportOwnership(raw string, rc AcceptanceReportContext) (declared, match bool) {
	lines := strings.Split(raw, "\n")
	if len(lines) > 60 {
		lines = lines[:60]
	}
	var idSeen, idMatch, objSeen, objMatch bool
	for _, ln := range lines {
		l := strings.TrimSpace(ln)
		if l == "" {
			continue
		}
		if m := reportReqIDRe.FindStringSubmatch(l); m != nil {
			idSeen = true
			if requirementIDMatches(rc.RequirementID, m[1]) {
				idMatch = true
			}
			continue
		}
		if strings.Contains(l, "对象") {
			if m := reportObjectPathRe.FindStringSubmatch(l); m != nil {
				objSeen = true
				if slugPathMatches(m[1], rc.Slug) {
					objMatch = true
				}
			}
		}
	}
	switch {
	case idSeen:
		return true, idMatch
	case objSeen:
		return true, objMatch
	}
	return false, false
}

func requirementIDMatches(current, seen string) bool {
	current = strings.ToLower(strings.TrimSpace(current))
	seen = strings.ToLower(strings.TrimSpace(seen))
	if current == "" || seen == "" {
		return false
	}
	// 报告里常写 id8 短号，与完整 UUID 互为前缀。
	return strings.HasPrefix(current, seen) || strings.HasPrefix(seen, current)
}

func slugPathMatches(path, slug string) bool {
	path = strings.Trim(strings.TrimSpace(path), "/")
	slug = strings.Trim(strings.TrimSpace(slug), "/")
	if path == "" || slug == "" {
		return false
	}
	return path == slug || strings.HasPrefix(path, slug+"/")
}

// ParseAcceptanceTable 解析 markdown 表格里的逐条结论（PASS/FAIL + 证据）。
//
// 不解析散文：「T07 已过」这种叙述没有编号锚点，正则上去必错；
// 原文编号 AC-n.m 才是下游 covers_ac 的引用键。
func ParseAcceptanceTable(md string) []AcceptanceResultItem {
	var out []AcceptanceResultItem
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 2 {
			continue
		}
		ac := cleanTableCell(cells[0])
		if !acceptanceRowRe.MatchString(ac) {
			continue
		}
		verdict := strings.ToUpper(cleanTableCell(cells[1]))
		var pass bool
		switch {
		case strings.HasPrefix(verdict, "PASS"), verdict == "通过", verdict == "✅", strings.HasPrefix(verdict, "OK"):
			pass = true
		case strings.HasPrefix(verdict, "FAIL"), verdict == "未通过", verdict == "❌", strings.HasPrefix(verdict, "NG"):
			pass = false
		default:
			continue // 结论列不是判定词的行（表头、说明）跳过
		}
		var ev string
		if len(cells) > 2 {
			parts := make([]string, 0, len(cells)-2)
			for _, c := range cells[2:] {
				parts = append(parts, cleanTableCell(c))
			}
			ev = strings.TrimSpace(strings.Join(parts, " | "))
		}
		out = append(out, AcceptanceResultItem{AC: ac, Pass: pass, Evidence: ev})
	}
	return normalizeAcceptanceResults(out)
}

// cleanTableCell 去掉单元格里的 markdown 装饰（加粗、行内代码、反引号）。
func cleanTableCell(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSpace(s)
}

// IngestAcceptanceResults 把一张非实现票的逐条结论回填到需求验收项，返回写入条数。
//
// 只认非实现角色（test / review / design）：实现票「自己验自己」是主张不是证据
// （ADR-0021 §3.5 的同一判据）。文档落笔票与评审票不同 —— 它们的产物就是文档，
// 验法是 grep/对照，产物即证据，所以和 test 票共用一条通道。
//
// 幂等以**最新报告**为准：同样的报告重复交只写一次；报告被修正后必须能刷新 ——
// PASS 覆盖为新证据；FAIL 清掉旧的机器证据（否则人手动 resolve 后，旧证据会把
// 这条 AC 复活成绿）。人验已 pass 的 AC 不被机器结论覆盖。
func (s *RequirementStore) IngestAcceptanceResults(t *model.Task) int {
	if s == nil || t == nil || strings.TrimSpace(t.RequirementID) == "" {
		return 0
	}
	if isImplementRole(t.Role) {
		return 0
	}
	// 反查所属需求，供报告归属过滤（避免采信同 worktree 里别的需求的报告）。
	req0, ok := s.Get(t.RequirementID)
	if !ok || req0 == nil {
		return 0
	}
	ctx := AcceptanceReportContext{RequirementID: req0.ID}
	if b := strings.TrimSpace(req0.IntegrationBranch); b != "" {
		ctx.Slug = planDocsSlug(b)
	}
	items := collectAcceptanceResults(t, ctx)
	if len(items) == 0 {
		return 0
	}
	covered := map[string]bool{}
	for _, ac := range t.CoversAC {
		if ac = strings.TrimSpace(ac); ac != "" {
			covered[ac] = true
		}
	}
	src := shortTaskID(t.ID)
	now := time.Now()
	applied := 0
	var failed []AcceptanceResultItem

	_, _ = s.Update(t.RequirementID, func(req *model.Requirement) bool {
		if len(req.Acceptance) == 0 {
			return false
		}
		// 同一张票的同一 AC 已经开过未解决的 Issue 时不再重复开：
		// 报告重跑一次就多一张 fix 票（实测同一 AC 叠出 3 张）只会把自愈链搅乱。
		alreadyOpen := map[string]bool{}
		for _, iss := range req.Issues {
			if iss.SourceTaskID != t.ID || iss.Status == model.IssueResolved {
				continue
			}
			for _, ac := range iss.CoversAC {
				alreadyOpen[ac] = true
			}
		}
		changed := false
		for _, it := range items {
			// 越权保护：一张票只能给自己的 covers_ac 交结论。
			if len(covered) > 0 && !covered[it.AC] {
				continue
			}
			idx := -1
			for i := range req.Acceptance {
				if req.Acceptance[i].ID == it.AC {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			if !it.Pass {
				// 报告已修正为 FAIL：旧的机器证据不再成立，必须清掉。
				// 人验 pass 的证据（HumanResult/合并进 EvidenceRef 的人验依据）保留 ——
				// 那是人的判断，不归这份机器报告推翻；且已开 Issue 仍会把 AC 判红。
				if req.Acceptance[idx].HumanResult != "pass" &&
					(req.Acceptance[idx].EvidenceRef != "" || req.Acceptance[idx].EvidenceKind != "") {
					req.Acceptance[idx].EvidenceRef = ""
					req.Acceptance[idx].EvidenceKind = ""
					applied++
					changed = true
				}
				if !alreadyOpen[it.AC] {
					failed = append(failed, it)
					alreadyOpen[it.AC] = true
				}
				continue
			}
			if req.Acceptance[idx].HumanResult == "pass" {
				continue // 人验已经在场，不覆盖
			}
			kind := classifyEvidence(it.Evidence)
			if kind == model.EvidenceKindNone {
				// 「未证 / 无原始输出」不是证据：不写字段，让这条 AC 留在 pending。
				continue
			}
			ref := "[" + src + "] " + it.Evidence
			if req.Acceptance[idx].EvidenceRef == ref && req.Acceptance[idx].EvidenceKind == kind {
				continue
			}
			req.Acceptance[idx].EvidenceRef = ref
			req.Acceptance[idx].EvidenceKind = kind
			applied++
			changed = true
		}
		if changed {
			appendReqEvent(req, model.ReqEventStatus,
				fmt.Sprintf("acceptance results from %s: %d 条", src, applied), "", now)
		}
		return changed
	})

	// failed 条目开 Issue：自愈链起点与 test 票整体失败一致（blocker + covers_ac）。
	for _, it := range failed {
		_, _ = s.OpenIssue(t.RequirementID, model.Issue{
			Title:        "test 报告未通过：" + it.AC,
			Detail:       it.Evidence,
			Severity:     model.SeverityBlocker,
			CoversAC:     []string{it.AC},
			SourceTaskID: t.ID,
		})
	}
	return applied
}

// IngestAcceptanceResultsForRequirement 重扫该需求下已完成的 test 票（补跑/回溯用）。
//
// 为什么需要：报告只在 OnTaskCompleted 当场可读（worktree 之后可能被回收）。
// 但机制上线前跑完的票、或当时 agent 没写结论表的情况，要能事后重取 —— 否则
// 「补一条结论」只能靠重跑整张票。返回写入条数与扫描的票数。
func (s *RequirementStore) IngestAcceptanceResultsForRequirement(requirementID string) (applied, scanned int) {
	if s == nil || strings.TrimSpace(requirementID) == "" {
		return 0, 0
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return 0, 0
	}
	for _, id := range s.WorkTaskIDs(requirementID) {
		t, ok := ts.Get(id)
		if !ok || t == nil || isImplementRole(t.Role) || t.Status != model.TaskCompleted {
			continue
		}
		scanned++
		applied += s.IngestAcceptanceResults(t)
	}
	return applied, scanned
}

func shortTaskID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
