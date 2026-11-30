package core

import (
	"fmt"
	"strings"

	"pieqi/internal/model"
)

// 交付约定正文：拆分建议与 confirm 落地时注入（docs/notes/requirement-delivery.md）。

const deliveryDoDImplement = `

## 交付纪律（实现票 · 必须遵守）

1. 在本任务 worktree 施工；完成后 **merge 进本需求的集成分支**（需求分支），不要只停在 worktree。
2. **自测只允许单元/组件测试**（定向 go test / vitest）。禁止起被测服务、禁止完整链路/全包回归当完成本票条件。
3. 沙箱或测试环境失败 ⇒ 不得把任务标为 completed；留下失败证据。
4. 票面 completed 应对齐「已合入需求分支」，不是「会话跑完」。
`

const deliveryDoDTest = `

## 交付纪律（test 票 · 必须遵守）

1. **等 depends_on 全部完成且改动已合入需求分支** 后再做功能测试；禁止与未完成的实现票并行开跑。
2. 功能测试：检出需求分支 → 编译 → **另起该项目自己的隔离运行环境**验收（端口/配置/数据目录由目标项目决定；勿占用该项目现网实例）。
3. 本票不做「只跑单测就报完成」；发现缺陷应让任务 failed。报告须含「总评：FAIL」（系统据此标 failed 并开 Issue），禁止只写 FAIL 却标 completed。
4. 不要用缩短审批超时、自动 approve 冒充修测试失败。
5. **逐条交机器可读结论 —— 必须在你的 worktree 根写 .pieqi/acceptance.json**（权威契约，机器只读这份）。
   格式：{"acceptance":[{"ac":"AC-2.1","pass":true,"evidence":"go test ./x -run TestT01 -> ok 0.809s; filled=5000 fail_rate=0"}]}
   只写本票 covers_ac 内的条目；pass=true 必须带证据（命令 + 退出码 + 关键数字），空证据会被丢弃；
   不过的写 pass=false 并附原因，系统据此开 blocker Issue 并进自愈链。
   报告里仍可写给人看的「逐条验收」三列表（AC-n.m | PASS/FAIL | 证据），当人读与兜底，
   但两处结论必须一致 —— 机器以 JSON 为准。不要只写报告标题式结论（如「### AC-2.1 … PASS」），
   那种写法机器读不到，等于没交证据。
`

// deliveryDoDReview 文档落笔/评审票的交付纪律。
//
// 这类票（SSDD 第 2 章的评审落笔、第 1 章的基线冻结）产出就是文档本身，验法全是
// 「grep 文首有没有某个字样」「§3 有没有两张表」这类可机器判定的检查 —— 但它产出的
// AC（AC-1.x）如果只留给人验，每条需求都会留下几条永远拿不到证据的标准。
// 所以它和 test 票共用同一份逐条结论文档：产物即证据，不存在「自己验自己」。
const deliveryDoDReview = `

## 交付纪律（文档/评审票 · 必须遵守）

1. 改动直接落在本需求的集成分支（需求分支），不要只停在 worktree。
2. **逐条交机器可读结论 —— 必须在你的 worktree 根写 .pieqi/acceptance.json**（权威契约，机器只读这份）。
   格式：{"acceptance":[{"ac":"AC-1.1","pass":true,"evidence":"Select-String docs/plans/data-hub.md -Pattern 待评审 -> 0 处；文首含 v0.3 已冻结"}]}
   第三列证据是你**实际做的检查**（命令/搜索 + 结果），不是「已按方案修改」这种自述。
   只写本票 covers_ac 内的条目；不过的写 pass=false 并附原因。
   报告里可另附人读的三列表，但两处结论必须一致 —— 机器以 JSON 为准；
   只写标题式结论（如「### AC-1.1 … PASS」）机器读不到，等于没交证据。
`

// AppendDeliveryDoD 按角色在 prompt 末尾追加交付纪律（已含标记则不重复）。
func AppendDeliveryDoD(role model.TaskRole, prompt string) string {
	return AppendDeliveryDoDFrom(role, prompt, deliveryDoDImplement, deliveryDoDTest)
}

// hasDeliveryDoDMarker 幂等：新段名 + 旧「pieqi …」标记均视为已注入。
func hasDeliveryDoDMarker(prompt string) bool {
	return strings.Contains(prompt, "交付纪律") ||
		strings.Contains(prompt, "pieqi delivery") ||
		strings.Contains(prompt, "## delivery (")
}

// AppendDeliveryDoDFrom 使用自定义实现/test 文案（来自 Workflow Pack）；空则回落内置。
func AppendDeliveryDoDFrom(role model.TaskRole, prompt, dodImplement, dodTest string) string {
	if hasDeliveryDoDMarker(prompt) {
		return prompt
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return prompt
	}
	impl := dodImplement
	if strings.TrimSpace(impl) == "" {
		impl = deliveryDoDImplement
	}
	test := dodTest
	if strings.TrimSpace(test) == "" {
		test = deliveryDoDTest
	}
	switch role {
	case model.RoleTest:
		return prompt + test
	case model.RoleReview:
		return prompt + deliveryDoDReview
	case model.RoleDesign:
		return prompt
	default:
		return prompt + impl
	}
}

// HasProgressedWork 同需求下是否存在已离开 planned 的工作票（覆盖拆分风险）。
func (s *RequirementStore) HasProgressedWork(requirementID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	ts := s.tasks
	s.mu.Unlock()
	if ts == nil {
		return false
	}
	for _, id := range s.WorkTaskIDs(requirementID) {
		t, ok := ts.Get(id)
		if !ok || t == nil {
			continue
		}
		switch t.Status {
		case model.TaskPlanned, model.TaskCancelled:
			continue
		default:
			return true
		}
	}
	return false
}

// errReplaceNeedsForce ConfirmReplace 在有已推进工作时的默认拒绝。
var errReplaceNeedsForce = fmt.Errorf("requirement has progressed work tasks; pass force=true to abandon and replace")

// checkTestDependsOn 若提案含实现类节点，则每个 test 节点必须 depends_on 至少一个其它节点。
func checkTestDependsOn(nodes []model.ProposedTaskNode) error {
	hasImplement := false
	for _, n := range nodes {
		if isImplementRole(n.Role) {
			hasImplement = true
			break
		}
	}
	if !hasImplement {
		return nil
	}
	for _, n := range nodes {
		if n.Role != model.RoleTest {
			continue
		}
		if len(nonzeroDeps(n.DependsOn)) == 0 {
			return fmt.Errorf("test node %q must depends_on at least one implement node", n.TempID)
		}
	}
	return nil
}

func isImplementRole(r model.TaskRole) bool {
	switch r {
	case model.RoleFrontend, model.RoleBackend, model.RoleFix, model.RoleOther, "":
		return true
	case model.RoleDesign, model.RoleReview, model.RoleTest:
		return false
	default:
		return true
	}
}

func nonzeroDeps(deps []string) []string {
	var out []string
	for _, d := range deps {
		if strings.TrimSpace(d) != "" {
			out = append(out, d)
		}
	}
	return out
}
