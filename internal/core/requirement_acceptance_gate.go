package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pieqi/internal/model"
)

// checkAcceptanceGate 需求关单前置（M2）：复用 web/e2e/ac-audit 结果与 parity 结果。
//
// 落点：后端 MarkDone（RequirementStore.MarkDone）——带集成分支的交付需求在关单前
// 必须通过本闸；没有集成分支的容器/短路径需求保持原有行为（不强制）。
//
// 输入（结构化 JSON，均为 ac-audit / parity 现有产物格式）：
//   - build/ac-audit-results.json：web/e2e/ac-audit 写出的结果（summary.未证 / summary.拦截 / blocked / rows）
//   - build/employees-parity-result.json：parity 门禁结果（{pass:true,failed:0,failures:[]}）
//
// 缺文件同样拒绝（fail-closed），错误里返回缺项清单。
func (s *RequirementStore) checkAcceptanceGate(r *model.Requirement) error {
	if r == nil || strings.TrimSpace(r.IntegrationBranch) == "" {
		return nil
	}
	base := s.planDocBase(r)
	candidates := func(rel string) []string {
		return []string{
			filepath.Join(base, filepath.FromSlash(rel)),
			filepath.Join(strings.TrimSpace(r.ProjectPath), filepath.FromSlash(rel)),
		}
	}
	findFile := func(rels ...string) string {
		for _, rel := range rels {
			for _, p := range candidates(rel) {
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					return p
				}
			}
		}
		return ""
	}

	var missing []string

	auditPath := findFile("build/ac-audit-results.json", "docs/changes/"+planDocsSlug(r.IntegrationBranch)+"/ac-audit-results.json")
	if auditPath == "" {
		missing = append(missing, "缺 ac-audit 结果：build/ac-audit-results.json")
	} else {
		raw, err := os.ReadFile(auditPath)
		if err != nil {
			missing = append(missing, "读不到 ac-audit 结果："+auditPath+"（"+err.Error()+"）")
		} else {
			var res struct {
				Summary struct {
					Unverified int      `json:"未证"`
					Blocked    int      `json:"拦截"`
					BlockedIDs []string `json:"blocked"`
				} `json:"summary"`
				Rows []struct {
					ID      string `json:"id"`
					Verdict string `json:"verdict"`
				} `json:"rows"`
			}
			if err := json.Unmarshal(raw, &res); err != nil {
				missing = append(missing, "ac-audit 结果不是合法 JSON："+err.Error())
			} else {
				if res.Summary.Unverified > 0 {
					ids := verdictIDs(res.Rows, "未证")
					missing = append(missing, fmt.Sprintf("ac-audit 未证 %d 条：%s", res.Summary.Unverified, strings.Join(ids, ", ")))
				}
				if res.Summary.Blocked > 0 {
					ids := res.Summary.BlockedIDs
					if len(ids) == 0 {
						ids = verdictIDs(res.Rows, "拦截")
					}
					missing = append(missing, fmt.Sprintf("ac-audit 拦截 %d 条（未处置 blocker）：%s", res.Summary.Blocked, strings.Join(ids, ", ")))
				}
			}
		}
	}

	parityPath := findFile("build/employees-parity-result.json", "docs/changes/"+planDocsSlug(r.IntegrationBranch)+"/parity-result.json")
	if parityPath == "" {
		missing = append(missing, "缺 parity 结果：build/employees-parity-result.json")
	} else {
		raw, err := os.ReadFile(parityPath)
		if err != nil {
			missing = append(missing, "读不到 parity 结果："+parityPath+"（"+err.Error()+"）")
		} else {
			var pr struct {
				Pass     bool     `json:"pass"`
				Failed   int      `json:"failed"`
				Failures []string `json:"failures"`
			}
			if err := json.Unmarshal(raw, &pr); err != nil {
				missing = append(missing, "parity 结果不是合法 JSON："+err.Error())
			} else if !pr.Pass || pr.Failed > 0 {
				missing = append(missing, fmt.Sprintf("parity 未 PASS（failed=%d：%s）", pr.Failed, strings.Join(pr.Failures, ", ")))
			}
		}
	}

	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("acceptance_gate: 关单前置未通过：\n- %s", strings.Join(missing, "\n- "))
}

func verdictIDs(rows []struct {
	ID      string `json:"id"`
	Verdict string `json:"verdict"`
}, verdict string) []string {
	var out []string
	for _, r := range rows {
		if r.Verdict == verdict {
			out = append(out, r.ID)
		}
	}
	return out
}
