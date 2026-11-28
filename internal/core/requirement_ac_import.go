package core

import (
	"fmt"
	"regexp"
	"strings"

	"pieqi/internal/model"
)

// requirement.md → 系统 AC 的落地通道。
//
// 为什么必须有这条通道：SSDD 第 2 章的产物是文档，但**下游全在系统里**——
// 拆票的 `covers_ac` 按 AC id 引用、验收分母取 `Acceptance`、交付 tab 按 usecase 分组。
// 文档写了 31 条 AC 而库里 0 条时，界面显示「零 AC」，拆票直接 fail-closed 拒绝，
// 用户看到的就是「第 2 章写完了却拆不了票」。
//
// 所以编号是契约：`AC-n.m`（n＝所属 UserCase 序号），见 docs/notes/ssdd-chapters.md。
// 解析只认章程规定的两种行，格式跑偏就**少导入几条**而不是猜 —— 猜出来的 id
// 一旦与文档不同，追溯链就断了，后面每张票的 covers_ac 都是错的。

// ucHeadingRe 匹配 `### UC-1 冻结 data-hub v0.3` 这类小标题。
var ucHeadingRe = regexp.MustCompile(`^###\s+(UC-\d+)\s*(.*)$`)

// acLineRe 匹配 `- **AC-1.1** 文本`。
var acLineRe = regexp.MustCompile(`^[-*]\s+\*\*(AC-\d+\.\d+)\*\*\s*(.*)$`)

// 行内 markdown 标记：AC 在界面上是**纯文本列表**，反引号和星号原样显示会变成
// `docs/plans/x.md`、**不宣称** 这种噪音（截图里一片反引号）。语义靠文字本身表达，
// 不靠这几个符号 —— 所以导入时剥掉，而不是让前端去渲染 markdown。
var (
	inlineBoldRe = regexp.MustCompile(`\*\*(.+?)\*\*`)
	inlineUndRe  = regexp.MustCompile(`__(.+?)__`)
	inlineCodeRe = regexp.MustCompile("`([^`]*)`")
	inlineLinkRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
)

func stripInlineMarkdown(s string) string {
	s = inlineBoldRe.ReplaceAllString(s, "$1")
	s = inlineUndRe.ReplaceAllString(s, "$1")
	s = inlineCodeRe.ReplaceAllString(s, "$1")
	s = inlineLinkRe.ReplaceAllString(s, "$1")
	// 包裹式（`**x**`）处理完还剩落单的标记，直接去掉，不留在正文里。
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSpace(s)
}

// ParsedAC 从 requirement.md 解析出的一条 AC。
type ParsedAC struct {
	ID      string
	Text    string
	UseCase string // 「UC-1 冻结 data-hub v0.3」，编号 + 名称
}

// ParseRequirementACs 解析 requirement.md 里的 UC 与 AC。
//
// 规则（与章程第 2 章的结构一一对应）：
//   - `### UC-n 名称` 开一个用例，其后所有 AC 都挂它；
//   - `- **AC-n.m** 正文` 是一条 AC，紧跟的缩进/普通行视为正文续行；
//   - 其余行（表格、说明、分隔线）忽略。
//
// 没有 UC 归属的 AC 仍然返回（UseCase 为空）：让调用方把「游离 AC」暴露出来，
// 而不是悄悄丢掉 —— 丢了就等于这条 AC 不存在，验收时没人会想起来。
func ParseRequirementACs(md string) []ParsedAC {
	var out []ParsedAC
	var curUC string
	var cur *ParsedAC
	flush := func() {
		if cur == nil {
			return
		}
		cur.Text = stripInlineMarkdown(strings.TrimSpace(cur.Text))
		out = append(out, *cur)
		cur = nil
	}
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if m := ucHeadingRe.FindStringSubmatch(trimmed); m != nil {
			flush()
			name := strings.TrimSpace(m[2])
			name = strings.TrimSpace(strings.Trim(name, "*:："))
			curUC = m[1]
			if name != "" {
				curUC += " " + name
			}
			continue
		}
		if m := acLineRe.FindStringSubmatch(trimmed); m != nil {
			flush()
			cur = &ParsedAC{ID: m[1], Text: strings.TrimSpace(m[2]), UseCase: curUC}
			continue
		}
		// 续行只认「上一条 AC 之后、不是新结构」的普通文本。标题、表格、空行都结束它，
		// 否则下一节的说明会被并进上一条 AC 的正文里。
		if cur != nil && trimmed != "" && !strings.HasPrefix(trimmed, "#") &&
			!strings.HasPrefix(trimmed, "|") && !strings.HasPrefix(trimmed, "---") {
			cur.Text += " " + trimmed
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "|") {
			flush()
		}
	}
	flush()
	return out
}

// ACImportResult 一次导入的结果。前端据此说清「改了哪几条、有没有孤儿」。
type ACImportResult struct {
	Added     int      `json:"added"`
	Updated   int      `json:"updated"`
	Unchanged int      `json:"unchanged"`
	Removed   int      `json:"removed"`
	Total     int      `json:"total"`
	Orphans   []string `json:"orphans,omitempty"` // 库里有、文档里没有的 id
	NoUC      []string `json:"no_uc,omitempty"`   // 文档里没挂 UserCase 的 AC
}

// ImportAcceptanceFromDoc 把 requirement.md 的 AC 合并进需求记录。
//
// 合并而不是覆盖，因为库里那几条带着**验不了、只能靠人**的信息：
// Deferred（不进本次验收分母）、HumanResult（人验结论）、EvidenceRef（证据）。
// 这些是验收过程产生的，文档重写一遍不该把它们抹掉。
//
// prune=false（默认）时库里有、文档里没有的 AC **保留**并作为 orphans 返回：
// 它们可能已经被某张票 covers_ac 引用，删掉就是断链；由人决定要不要清。
func (s *RequirementStore) ImportAcceptanceFromDoc(requirementID string, prune bool) (*ACImportResult, error) {
	md, err := s.ReadPlanDoc(requirementID, "requirement.md")
	if err != nil {
		return nil, err
	}
	parsed := ParseRequirementACs(md)
	res := &ACImportResult{Total: len(parsed)}
	if len(parsed) == 0 {
		return res, fmt.Errorf("requirement.md 里没找到 AC：期望 `- **AC-n.m** 正文` 与 `### UC-n 名称`")
	}
	for _, p := range parsed {
		if p.UseCase == "" {
			res.NoUC = append(res.NoUC, p.ID)
		}
	}

	// ⚠️ Update 的 mutator 在写锁内运行，里面不能再调会取 s.mu 的方法（ReadPlanDoc 已在上方取完）。
	_, err = s.Update(requirementID, func(req *model.Requirement) bool {
		byID := make(map[string]int, len(req.Acceptance))
		for i, ac := range req.Acceptance {
			byID[ac.ID] = i
		}
		keep := make(map[string]bool, len(parsed))
		for _, p := range parsed {
			keep[p.ID] = true
			i, ok := byID[p.ID]
			if !ok {
				req.Acceptance = append(req.Acceptance, model.AcceptanceItem{
					ID:         p.ID,
					Text:       p.Text,
					Verifiable: true,
					UseCase:    p.UseCase,
					Source:     model.ACSourceAgent,
				})
				res.Added++
				continue
			}
			old := req.Acceptance[i]
			if old.Text == p.Text && old.UseCase == p.UseCase {
				res.Unchanged++
				continue
			}
			// 只改文档该管的两个字段：文本与归属。其余（Deferred / HumanResult /
			// EvidenceRef）是验收期的事实，文档重写不该覆盖它们。
			req.Acceptance[i].Text = p.Text
			req.Acceptance[i].UseCase = p.UseCase
			req.Acceptance[i].Verifiable = true
			req.Acceptance[i].Source = model.ACSourceAgent
			res.Updated++
		}
		if prune {
			kept := make([]model.AcceptanceItem, 0, len(req.Acceptance))
			for _, ac := range req.Acceptance {
				if keep[ac.ID] {
					kept = append(kept, ac)
					continue
				}
				res.Removed++
			}
			req.Acceptance = kept
		} else {
			for _, ac := range req.Acceptance {
				if !keep[ac.ID] {
					res.Orphans = append(res.Orphans, ac.ID)
				}
			}
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
