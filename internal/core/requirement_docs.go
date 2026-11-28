package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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

// PlanDocsDirFor 该需求文档目录的绝对路径。
func (s *RequirementStore) PlanDocsDirFor(requirementID string) (string, error) {
	r, ok := s.Get(requirementID)
	if !ok {
		return "", fmt.Errorf("requirement not found: %s", requirementID)
	}
	if strings.TrimSpace(r.ProjectPath) == "" {
		return "", fmt.Errorf("requirement has no project path")
	}
	return filepath.Join(r.ProjectPath, filepath.FromSlash(PlanDocsDir(requirementID))), nil
}

// ReadPlanDocs 读四份文档的状态（不存在也是一种状态，不报错）。
func (s *RequirementStore) ReadPlanDocs(requirementID string) ([]PlanDoc, error) {
	dir, err := s.PlanDocsDirFor(requirementID)
	if err != nil {
		return nil, err
	}
	out := make([]PlanDoc, 0, len(PlanDocNames))
	for _, name := range PlanDocNames {
		d := PlanDoc{
			Name:    name,
			RelPath: filepath.ToSlash(filepath.Join(filepath.FromSlash(PlanDocsDir(requirementID)), name)),
			AbsPath: filepath.Join(dir, name),
		}
		st, statErr := os.Stat(d.AbsPath)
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
		if body, readErr := os.ReadFile(d.AbsPath); readErr == nil {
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
	dir, err := s.PlanDocsDirFor(requirementID)
	if err != nil {
		return "", err
	}
	body, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("doc not generated yet: %s", name)
		}
		return "", err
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
