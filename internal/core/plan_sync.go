package core

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"pieqi/internal/model"
)

// 文档 → draft 的自动同步（A+B 里的 B）。
//
// 为什么要有这一步：SSDD 四章写完只代表**文档落盘**，执行侧不认文档、只认
// `PlanDraft.Nodes`。中间那一跳（tasks.md → 节点）原来完全靠人在页面上点一次
// 「按 tasks.md 生成节点」，于是「四章齐了但页面一动不动」成了最常见的困惑：
// 任务 tab 空着、没有票在跑、也没有任何地方说「轮到你点了」。
//
// 现在这一跳交给程序（纯解析、幂等、不派活），人只保留最后那次「确认并开始」——
// 那一步会真的起带 agent 的会话，不能自动。
//
// 三条不变量：
//  1. 文档没变就什么都不写（不刷 revision、不发事件、不打扰）。
//  2. 人改过的角色（RoleSource=manual）永远不被文档覆盖；Agent/Model/Verify 同理，
//     文档里没有这几列，删了就得重设。
//  3. 解析失败不静默：结果里带 ParseError，界面常驻红横幅，等文档改好再点重试。

// 同步结果。前端横幅的七个状态里，有三个直接由它决定（就绪 / 解析失败 / 冲突）。
const (
	// PlanSyncNone 没有 tasks.md，或文档与 draft 完全一致（含人工角色后无差异）。
	PlanSyncNone = "none"
	// PlanSyncCreated 第一次把文档落成节点。
	PlanSyncCreated = "created"
	// PlanSyncUpdated 文档变了，节点结构已按文档更新。
	PlanSyncUpdated = "updated"
)

// PlanSyncResult 一次同步的事实，接口与横幅共用（不另造第二份口径）。
type PlanSyncResult struct {
	Applied    string   `json:"applied"`
	Nodes      int      `json:"nodes"`
	Tickets    int      `json:"tickets"`
	KeptRoles  []string `json:"kept_roles,omitempty"`
	Dropped    []string `json:"dropped,omitempty"`
	NodeIDs    []string `json:"node_ids,omitempty"`
	Stage      string   `json:"stage,omitempty"`
	DocsReady  bool     `json:"docs_ready"`
	ParseError string   `json:"parse_error,omitempty"`
}

// SyncDraftFromTasksDoc 把 tasks.md 同步进 PlanDraft（幂等）。
//
// 只在「有 tasks.md」时动作；四章是否全齐通过 DocsReady 单独回报，不参与判据 ——
// tasks.md 存在就说明第 4 章写过，前面几章缺失是内容问题，不该让节点生成卡住。
func (s *RequirementStore) SyncDraftFromTasksDoc(requirementID string) (*PlanSyncResult, error) {
	res := &PlanSyncResult{Applied: PlanSyncNone}
	docs, err := s.ReadPlanDocs(requirementID)
	if err != nil {
		return nil, err
	}
	res.DocsReady = len(docs) == len(PlanDocNames)
	hasTasks := false
	for _, d := range docs {
		if !d.Exists {
			res.DocsReady = false
			continue
		}
		if d.Name == "tasks.md" {
			hasTasks = true
		}
	}
	if !hasTasks {
		return res, nil
	}

	md, err := s.ReadPlanDoc(requirementID, "tasks.md")
	if err != nil {
		return nil, err
	}
	parsed, perr := ParseTasksDoc(md)
	if perr != nil {
		// 解析失败不是接口错误：这是「文档还没写好」的一种状态，界面要能显示原因。
		res.ParseError = perr.Error()
		return res, nil
	}

	res.Nodes = len(parsed)
	for _, n := range parsed {
		res.Tickets += len(n.Tickets)
		res.NodeIDs = append(res.NodeIDs, n.NodeID)
	}

	var oldDraft *model.PlanDraft
	var oldNodes []model.NodeRevision
	var assertions []model.PlanAssertion
	if r, ok := s.Get(requirementID); ok && r.PlanDraft != nil {
		oldDraft = r.PlanDraft
		oldNodes = r.PlanDraft.Nodes
		assertions = r.PlanDraft.Assertions
	}

	merged, kept, dropped := mergeSyncedNodes(oldNodes, parsed)
	res.KeptRoles = kept
	res.Dropped = dropped

	if oldDraft == nil || len(oldDraft.Nodes) == 0 {
		res.Applied = PlanSyncCreated
	} else if sameNodeSet(oldDraft.Nodes, merged) {
		// 文档没变（或变的只是被人工角色抵掉的部分）：一个字都不写。
		return res, nil
	} else {
		res.Applied = PlanSyncUpdated
	}

	draft, err := s.SavePlanDraft(requirementID, &model.PlanDraft{
		Stage:      model.PlanStageSplit,
		Nodes:      merged,
		Assertions: assertions,
	})
	if err != nil {
		return nil, err
	}
	res.Stage = draft.Stage
	s.notePlanDocSync(requirementID, res)
	return res, nil
}

func (s *RequirementStore) notePlanDocSync(requirementID string, res *PlanSyncResult) {
	if s == nil || res == nil || res.Applied == PlanSyncNone {
		return
	}
	now := time.Now()
	text := fmt.Sprintf("按 tasks.md 生成 %d 个节点 / %d 张票（还没派活，等你确认开工）", res.Nodes, res.Tickets)
	if res.Applied == PlanSyncUpdated {
		text = fmt.Sprintf("tasks.md 有更新：节点已同步为 %d 个节点 / %d 张票", res.Nodes, res.Tickets)
	}
	if res.Applied == PlanSyncCreated && res.DocsReady {
		text = "四章已齐：" + text
	}
	if len(res.KeptRoles) > 0 {
		text += "；保留你设的角色 " + strings.Join(res.KeptRoles, "、")
	}
	if len(res.Dropped) > 0 {
		text += "；文档里已删除的节点：" + strings.Join(res.Dropped, "、")
	}
	_, _ = s.Update(requirementID, func(r *model.Requirement) bool {
		appendReqEvent(r, model.ReqEventPlan, text, "", now)
		return true
	})
}

// mergeSyncedNodes 结构以文档为准，人定的执行期配置留着。
//
// kept 只记「文档说的角色被人工角色顶掉」的节点（真正发生了分歧的那些），
// dropped 记文档里已经没有、会被一起删掉的旧节点 —— 两者都要在事件里说出来，
// 否则「我明明设过」和「昨天的节点哪去了」都只能靠人自己发现。
func mergeSyncedNodes(old, next []model.NodeRevision) (out []model.NodeRevision, kept, dropped []string) {
	byID := make(map[string]model.NodeRevision, len(old))
	for _, n := range old {
		byID[n.NodeID] = n
	}
	matched := make(map[string]bool, len(next))
	out = make([]model.NodeRevision, 0, len(next))
	for _, n := range next {
		matched[n.NodeID] = true
		if o, ok := byID[n.NodeID]; ok {
			// 人设的角色：永远留着，且标记也要留着 —— 只留值不留标记，
			// 下次文档变动时它就会被当成「文档的角色」覆盖掉。
			if o.RoleSource == model.NodeRoleSourceManual && o.Role != "" {
				if o.Role != n.Role {
					kept = append(kept, n.NodeID)
				}
				n.Role = o.Role
				n.RoleSource = model.NodeRoleSourceManual
			}
			// 文档里没有这几列（agent/model/节点级验法），删了就得人在界面上重设。
			if n.Agent == "" {
				n.Agent = o.Agent
			}
			if n.Model == "" {
				n.Model = o.Model
			}
			if n.Verify == "" {
				n.Verify = o.Verify
			}
		}
		out = append(out, n)
	}
	for _, o := range old {
		if !matched[o.NodeID] {
			dropped = append(dropped, o.NodeID)
		}
	}
	return out, kept, dropped
}

// sameNodeSet 判「同步前后没变化」。RoleSource 空值（老数据）与 doc 等价，
// 否则升级后第一次同步会把每条需求都当成「文档有更新」刷一遍事件。
func sameNodeSet(a, b []model.NodeRevision) bool {
	if len(a) != len(b) {
		return false
	}
	return reflect.DeepEqual(canonNodes(a), canonNodes(b))
}

func canonNodes(ns []model.NodeRevision) []model.NodeRevision {
	out := make([]model.NodeRevision, len(ns))
	copy(out, ns)
	for i := range out {
		if out[i].RoleSource == "" {
			out[i].RoleSource = model.NodeRoleSourceDoc
		}
	}
	return out
}
