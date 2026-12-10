package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pieqi/internal/model"
)

// ErrPlanDocNotGenerated 「文档未生成（候选路径都不存在）」的哨兵错误。
//
// 文案保留 "doc not generated yet" 子串以兼容既有字符串匹配，同时给调用方一个可用
// errors.Is 判定的稳定类型：关单闸要把「不存在」（合法历史，按 0 条 AC 放行）与
// 「存在但读失败」（fail-closed）分开，不能靠文案 Contains 区分（design §2.2）。
var ErrPlanDocNotGenerated = errors.New("doc not generated yet")

// 四份规划文档的**读**侧：只认 PlanDocNames 里的固定文件名，不拼用户输入。
//
// 为什么不放进 Requirement payload：文档是给人看、给 agent 读的产物，动辄几百行；
// 塞进需求记录会让列表接口背着四份 markdown 走。落盘 + 按需读更省，也方便
// 用户在编辑器里直接改（改完下次读就是新内容）。

// PlanDoc 一份规划文档的落盘状态。
type PlanDoc struct {
	Name      string    `json:"name"`
	RelPath   string    `json:"rel_path"`
	AbsPath   string    `json:"abs_path"`
	Exists    bool      `json:"exists"`
	Bytes     int64     `json:"bytes,omitempty"`
	Lines     int       `json:"lines,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	// Excerpt 前几行，给产物卡显示摘要（不返回全文，列表接口要轻）
	Excerpt string `json:"excerpt,omitempty"`
	Error   string `json:"error,omitempty"`
}

// PlanDocsDirFor 该需求文档目录的绝对路径（展示用：优先需求 worktree，其次主工作区）。
func (s *RequirementStore) PlanDocsDirFor(requirementID string) (string, error) {
	r, ok := s.Get(requirementID)
	if !ok {
		return "", fmt.Errorf("requirement not found: %s", requirementID)
	}
	if strings.TrimSpace(r.ProjectPath) == "" {
		return "", fmt.Errorf("requirement has no project path")
	}
	return filepath.Join(s.planDocBase(r), filepath.FromSlash(PlanDocsDir(r))), nil
}

// planDocBase 文档所在的工作区根：需求 worktree 存在就用它（规划会话的 cwd），
// 否则退回项目主工作区（还没开规划会话 / 旧会话把文档写在那里）。
func (s *RequirementStore) planDocBase(r *model.Requirement) string {
	if wt := RequirementWorktreePath(r.ProjectPath, r.IntegrationBranch); wt != "" {
		if st, err := os.Stat(wt); err == nil && st.IsDir() {
			return wt
		}
	}
	return r.ProjectPath
}

// planDocCandidatePaths 一份文档可能存在的绝对路径，按优先级排列：
//
//	① 需求分支 worktree 里的 docs/changes/<短名>/ —— 正常情况
//	② 项目主工作区里的同一路径 —— 还没开规划会话时人手动放的
//
// 不读 `.pieqi/requirements/`（ssdd-7：旧稿不兼容）。
func planDocCandidatePaths(r *model.Requirement, worktree, name string) []string {
	if r == nil {
		return nil
	}
	rel := filepath.FromSlash(PlanDocsDir(r))
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, p)
	}
	if strings.TrimSpace(worktree) != "" {
		add(filepath.Join(worktree, rel, name))
	}
	if p := strings.TrimSpace(r.ProjectPath); p != "" {
		add(filepath.Join(p, rel, name))
	}
	return out
}

// findPlanDoc 按候选链找第一个真实存在的文档；找不到返回 ("", false)。
func findPlanDoc(r *model.Requirement, worktree, name string) (string, bool) {
	for _, p := range planDocCandidatePaths(r, worktree, name) {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// ReadPlanDocs 读四份文档的状态（不存在也是一种状态，不报错）。
func (s *RequirementStore) ReadPlanDocs(requirementID string) ([]PlanDoc, error) {
	r, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	if strings.TrimSpace(r.ProjectPath) == "" {
		return nil, fmt.Errorf("requirement has no project path")
	}
	base := s.planDocBase(r)
	relDir := PlanDocsDir(r)
	out := make([]PlanDoc, 0, len(PlanDocNames))
	for _, name := range PlanDocNames {
		// base 同时作为 worktree 候选传入：planDocBase 在 worktree 不存在时返回项目根，
		// 候选链去重后不会重复探测同一路径。
		abs, found := findPlanDoc(r, base, name)
		if !found {
			abs = filepath.Join(base, filepath.FromSlash(relDir), name)
		}
		d := PlanDoc{
			Name:    name,
			RelPath: filepath.ToSlash(filepath.Join(filepath.FromSlash(relDir), name)),
			AbsPath: abs,
		}
		st, statErr := os.Stat(abs)
		if statErr != nil {
			if !os.IsNotExist(statErr) {
				d.Error = statErr.Error()
			}
			out = append(out, d)
			continue
		}
		if st.IsDir() {
			d.Error = "同名目录占位，不是文档"
			out = append(out, d)
			continue
		}
		d.Exists = true
		d.Bytes = st.Size()
		d.UpdatedAt = st.ModTime()
		if body, readErr := os.ReadFile(abs); readErr == nil {
			text := string(body)
			d.Lines = strings.Count(text, "\n") + 1
			d.Excerpt = firstMeaningfulLines(text, 3)
		} else {
			d.Error = readErr.Error()
		}
		out = append(out, d)
	}
	return out, nil
}

// ReadPlanDoc 读一份文档的全文；name 必须是四份之一。
func (s *RequirementStore) ReadPlanDoc(requirementID, name string) (string, error) {
	if !IsPlanDocName(name) {
		return "", fmt.Errorf("unknown plan doc: %s", name)
	}
	r, ok := s.Get(requirementID)
	if !ok {
		return "", fmt.Errorf("requirement not found: %s", requirementID)
	}
	path, found := findPlanDoc(r, s.planDocBase(r), name)
	if !found {
		return "", fmt.Errorf("%w: %s", ErrPlanDocNotGenerated, name)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		// 包一层路径：读失败的错误必须带文档路径，关单闸才能把「存在但读失败」
		// 的 fail-closed 结论连同底层原因一起报给用户（design §3.5 / intent U-6）。
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return string(body), nil
}

// IsPlanDocName 白名单校验（防路径穿越：只认四份固定文件名）。
func IsPlanDocName(name string) bool {
	for _, n := range PlanDocNames {
		if n == name {
			return true
		}
	}
	return false
}

// firstMeaningfulLines 取前 n 行非空、非标题的正文，给卡片做摘要。
func firstMeaningfulLines(text string, n int) string {
	var picked []string
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "---") {
			continue
		}
		picked = append(picked, t)
		if len(picked) >= n {
			break
		}
	}
	joined := strings.Join(picked, " ")
	if len([]rune(joined)) > 160 {
		joined = string([]rune(joined)[:160]) + "…"
	}
	return joined
}
