package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"pieqi/internal/model"
)

// 拆票门禁（Q3-2）：发布计划前检查「空间账/设计基线标出的未收敛项」是否都已排票或已解决。
//
// 数据源：需求文档目录 docs/changes/<slug>/unresolved-items.json（结构化清单）；
// 缺文件不拦（历史需求没有清单），有文件时逐项检查：
//   - resolution/status 匹配 `resolved:<7-40 hex>` → 已解决；
//   - ticket/tickets 能在 PlanDraft 的节点/票编号或标题里找到 → 已排票；
//   - 否则阻断发布并列出缺项。
var resolvedCommitRe = regexp.MustCompile(`(?i)^resolved:[0-9a-f]{7,40}$`)

type unresolvedManifest struct {
	Items []struct {
		ID         string   `json:"id"`
		Label      string   `json:"label"`
		View       string   `json:"view"`
		Ticket     string   `json:"ticket"`
		Tickets    []string `json:"tickets"`
		Resolution string   `json:"resolution"`
		Status     string   `json:"status"`
	} `json:"items"`
}

func checkPlanUnresolvedGate(r *model.Requirement, draft *model.PlanDraft) error {
	if r == nil || draft == nil || strings.TrimSpace(r.IntegrationBranch) == "" {
		return nil
	}
	rel := filepath.Join("docs", "changes", planDocsSlug(r.IntegrationBranch), "unresolved-items.json")
	candidates := []string{
		filepath.Join(RequirementWorktreePath(r.ProjectPath, r.IntegrationBranch), rel),
		filepath.Join(strings.TrimSpace(r.ProjectPath), rel),
	}
	var raw []byte
	found := ""
	for _, p := range candidates {
		if strings.TrimSpace(p) == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if err == nil {
			raw, found = b, p
			break
		}
	}
	if found == "" {
		return nil
	}
	var m unresolvedManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("unresolved plan gate: 清单不是合法 JSON（%s）：%v", found, err)
	}
	refs := map[string]bool{}
	for _, n := range draft.Nodes {
		for _, v := range []string{n.NodeID, n.Title, n.Prompt} {
			if strings.TrimSpace(v) != "" {
				refs[strings.TrimSpace(v)] = true
			}
		}
		for _, t := range n.Tickets {
			if strings.TrimSpace(t.ID) != "" {
				refs[strings.TrimSpace(t.ID)] = true
			}
			if strings.TrimSpace(t.Title) != "" {
				refs[strings.TrimSpace(t.Title)] = true
			}
		}
	}
	var missing []string
	for _, it := range m.Items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strings.TrimSpace(it.View)
		}
		if id == "" {
			id = "(unnamed)"
		}
		res := strings.TrimSpace(it.Resolution)
		if res == "" {
			res = strings.TrimSpace(it.Status)
		}
		if resolvedCommitRe.MatchString(res) {
			continue
		}
		tickets := append([]string(nil), it.Tickets...)
		if strings.TrimSpace(it.Ticket) != "" {
			tickets = append(tickets, strings.TrimSpace(it.Ticket))
		}
		ok := false
		for _, t := range tickets {
			if refs[t] {
				ok = true
				break
			}
		}
		if !ok {
			label := strings.TrimSpace(it.Label)
			if label == "" {
				label = id
			}
			missing = append(missing, fmt.Sprintf("%s：%s（缺票号且未标 resolved:<commit>）", id, label))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("unresolved plan gate: 未收敛项缺票，阻断发布计划：\n- %s", strings.Join(missing, "\n- "))
}
