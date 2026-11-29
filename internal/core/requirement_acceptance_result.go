// requirement_acceptance_result.go test 票交逐条验收结论文档 → 回填 AC 证据。
//
// 背景（2026-11-29 复盘）：`AcceptanceItem.EvidenceRef` 是验收闸的唯一自动证据位，
// 但全仓此前**没有任何写入点** —— 只有人验会写 `HumanResult`。于是一条需求把 7 张票
// 全跑绿、T01–T20 全 PASS 写进报告，系统仍显示「验收 0 / 30、还缺 30 条证据」，
// 每条都得人手点一次「人验通过」。票绿是主张，证据要能追溯到「哪张票、跑了什么、结果多少」。
//
// 这里的通道只有一条：**test 票在 worktree 里交一份机器可读的结论**（约定路径见
// AcceptanceResultRel），任务完成时由 core 解析并写回。为什么不解析会话正文：
// 正文是散文（「T01 已过；接着跑全量」这种叙述），正则上去必错；而 JSON 是契约。
// 输出正文里的 fenced JSON 只是兜底（agent 有时不写文件），格式相同。
package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"pieqi/internal/model"
)

// AcceptanceResultRel 是 test 票交逐条结论的约定路径（任务 worktree 根下相对路径）。
//
// 放 worktree 内而不是 ~/.pieqi：agent 的沙箱允许写工作区、不保证能写用户目录；
// 而 worktree 在任务完成后可能被回收，所以**必须在 OnTaskCompleted 当场读**（本文件即如此）。
const AcceptanceResultRel = ".pieqi/acceptance.json"

// AcceptanceResultItem 一条 AC 结论。
//
// Evidence 不是可选装饰：`pass=true` 但没有 evidence 的条目**会被丢弃**。
// 理由与后果闸一致 —— 没有可复述的「命令 + 退出码 + 关键数字」就等于票绿自称，
// 不构成证据；宁可留在 pending 让人验，也不要让一个空 pass 把闸放开。
type AcceptanceResultItem struct {
	AC       string `json:"ac"`
	Pass     bool   `json:"pass"`
	Evidence string `json:"evidence,omitempty"`
}

type acceptanceResultDoc struct {
	Acceptance []AcceptanceResultItem `json:"acceptance"`
}

// acceptanceFenceRe 兜底通道：会话正文里 ```json / ```acceptance 围栏块。
var acceptanceFenceRe = regexp.MustCompile("(?s)```(?:json|acceptance)[^\n]*\n(.*?)```")

// evidenceMaxRunes EvidenceRef 的长度上限。它是给人看的一行摘要，不是日志正文。
const evidenceMaxRunes = 400

// ParseAcceptanceResults 解析结论 JSON（单文档）。无有效条目时返回 nil。
func ParseAcceptanceResults(raw []byte) []AcceptanceResultItem {
	var doc acceptanceResultDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return normalizeAcceptanceResults(doc.Acceptance)
}

// ParseAcceptanceResultsFromOutput 从会话正文的围栏块里找结论（兜底）。
func ParseAcceptanceResultsFromOutput(output string) []AcceptanceResultItem {
	if strings.TrimSpace(output) == "" {
		return nil
	}
	for _, m := range acceptanceFenceRe.FindAllStringSubmatch(output, -1) {
		if len(m) < 2 {
			continue
		}
		if items := ParseAcceptanceResults([]byte(m[1])); len(items) > 0 {
			return items
		}
	}
	return nil
}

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

// collectAcceptanceResults 三条通道，按可靠性排序：
//
//  1. .pieqi/acceptance.json（机器契约，老路子，仍兼容）；
//  2. **票自己的报告**里的逐条结论表（P0-3：一份产物）；
//  3. 会话正文的围栏 JSON（最终兜底，agent 有时不写文件）。
//
// 为什么把报告提上来：以前 test 票要写两遍同一件事 —— p0-report.md 给人看、
// acceptance.json 给机器看。两份必然漂移（这轮能对上是因为人盯着转录），
// 而报告里的那张结论表本来就是结构化的，直接解析它就够了。
func collectAcceptanceResults(t *model.Task) []AcceptanceResultItem {
	if t == nil {
		return nil
	}
	root := strings.TrimSpace(t.WorktreePath)
	if root == "" {
		root = strings.TrimSpace(t.ProjectPath)
	}
	if root != "" {
		if raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(AcceptanceResultRel))); err == nil {
			if items := ParseAcceptanceResults(raw); len(items) > 0 {
				return items
			}
		}
		if items := ParseAcceptanceReport(root); len(items) > 0 {
			return items
		}
	}
	return ParseAcceptanceResultsFromOutput(t.Output)
}

// acceptanceRowRe 报告里的一条结论行：首列是 AC 编号。
var acceptanceRowRe = regexp.MustCompile(`^AC-\d+\.\d+$`)

// reportScanMaxFiles / reportScanMaxBytes 扫描上限：报告目录不该无限大，
// 一张票的验收报告通常就是几百行；超了直接放弃解析（宁可退回人验）。
const (
	reportScanMaxFiles = 200
	reportScanMaxBytes = 1 << 20
)

// ParseAcceptanceReport 在 worktree 的 docs 下找「逐条结论表」并解析。
//
// 只认一种写法（写进交付纪律，agent 照抄即可）：
//
//	| AC-2.1 | PASS | go test ./x -run T01 -> ok; elapsed=809ms |
//
// 多份文件都有结论表时，取**行数最多的那份**（那才是终验报告，别的可能只是草稿）。
func ParseAcceptanceReport(root string) []AcceptanceResultItem {
	best, bestN := []AcceptanceResultItem(nil), 0
	files, n := 0, 0
	for _, dir := range []string{"docs", "reports"} {
		base := filepath.Join(root, dir)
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
			items := ParseAcceptanceTable(string(raw))
			if len(items) > bestN {
				best, bestN = items, len(items)
			}
			return nil
		})
	}
	return best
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
// 幂等：同一条 AC 重复交同样的证据只写一次；人验已 pass 的 AC 不被覆盖。
func (s *RequirementStore) IngestAcceptanceResults(t *model.Task) int {
	if s == nil || t == nil || strings.TrimSpace(t.RequirementID) == "" {
		return 0
	}
	if isImplementRole(t.Role) {
		return 0
	}
	items := collectAcceptanceResults(t)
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
				failed = append(failed, it)
				continue
			}
			if req.Acceptance[idx].HumanResult == "pass" {
				continue // 人验已经在场，不覆盖
			}
			ref := "[" + src + "] " + it.Evidence
			if req.Acceptance[idx].EvidenceRef == ref {
				continue
			}
			req.Acceptance[idx].EvidenceRef = ref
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
// 为什么需要：结论文件只在 OnTaskCompleted 当场可读（worktree 之后可能被回收）。
// 但机制上线前跑完的票、或当时 agent 没写文件的情况，要能事后重取 —— 否则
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
