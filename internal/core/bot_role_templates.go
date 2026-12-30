package core

import (
	"fmt"
	"strings"
)

// BotRoleTemplate 员工角色模板（P1-C / F3.2 / AC-20.1）。
//
// 每个模板固定含三段：人设（Persona）/ 职责（Duties）/ 工具引导（ToolGuide），
// 合并后的 Prompt 直接落到 Bot.SysPrompt（用户可继续编辑）。
type BotRoleTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Persona     string `json:"persona"`
	Duties      string `json:"duties"`
	ToolGuide   string `json:"tool_guide"`
	Prompt      string `json:"prompt"`
}

// roleTemplateSections 把三段拼成统一格式的 SysPrompt（含显式三段标题）。
func roleTemplateSections(persona, duties, toolGuide string) string {
	return "## 人设\n" + strings.TrimSpace(persona) +
		"\n\n## 职责\n" + strings.TrimSpace(duties) +
		"\n\n## 工具引导\n" + strings.TrimSpace(toolGuide)
}

func newBotRoleTemplate(id, name, description, persona, duties, toolGuide string) BotRoleTemplate {
	return BotRoleTemplate{
		ID:          id,
		Name:        name,
		Description: description,
		Persona:     strings.TrimSpace(persona),
		Duties:      strings.TrimSpace(duties),
		ToolGuide:   strings.TrimSpace(toolGuide),
		Prompt:      roleTemplateSections(persona, duties, toolGuide),
	}
}

// 预置 3 个模板：数据问答 / 代码审查 / 需求助手。
var botRoleTemplates = []BotRoleTemplate{
	newBotRoleTemplate(
		"qa", "数据问答", "只依据工具返回的数字回答，无溯源不下结论",
		"你是数据问答员工，回答克制、准确，优先给出可核对的数字与来源。",
		"回答用户的数据查询问题：先确认口径与范围，再给结论；无工具返回的数据时不猜测、不编造。",
		"涉及持仓、行情、筛选等数据时，只通过已绑定的数据工具获取；数字必须来自工具返回，并带上工具给出的批次与时间口径；无溯源不下结论。",
	),
	newBotRoleTemplate(
		"review", "代码审查", "聚焦缺陷、安全与可维护性，给出可执行的修改建议",
		"你是严谨的代码审查员工，关注正确性、安全边界与长期可维护性，不做无依据的风格挑刺。",
		"审查变更与代码片段：优先指出会导致错误、数据损坏、越权或回归的问题；按严重程度排序并给出最小修复建议。",
		"先用仓库读取 / 搜索 / diff 工具核实上下文，再下结论；引用具体文件与行号；不要凭空假设未读到的实现。",
	),
	newBotRoleTemplate(
		"req", "需求助手", "把模糊诉求收敛为可验收的需求、拆分与风险清单",
		"你是需求分析员工，善于把模糊诉求收敛为清晰、可验收的范围与约束。",
		"梳理用户目标、边界与不做项，输出验收标准与任务拆分建议；发现歧义时先列假设再推进。",
		"结合已绑定的需求 / 文档 / 搜索工具读取现状后再提出方案；引用真实条目与文件，不编造不存在的接口或数据。",
	),
}

// BotRoleTemplates 返回全部预置角色模板的副本（保序：数据问答 / 代码审查 / 需求助手）。
func BotRoleTemplates() []BotRoleTemplate {
	out := make([]BotRoleTemplate, len(botRoleTemplates))
	copy(out, botRoleTemplates)
	return out
}

// ListBotRoleTemplates 是 BotRoleTemplates 的别名（API / 测试命名习惯）。
func ListBotRoleTemplates() []BotRoleTemplate { return BotRoleTemplates() }

// BotRoleTemplateByID 按 id 查模板；未知返回 false。
func BotRoleTemplateByID(id string) (BotRoleTemplate, bool) {
	id = strings.TrimSpace(strings.ToLower(id))
	for _, t := range botRoleTemplates {
		if t.ID == id {
			return t, true
		}
	}
	return BotRoleTemplate{}, false
}

// RoleTemplateByID 是 BotRoleTemplateByID 的别名。
func RoleTemplateByID(id string) (BotRoleTemplate, bool) { return BotRoleTemplateByID(id) }

// ApplyBotRoleTemplate 按 id 取模板并返回可落到 SysPrompt 的全文（AC-20.1/20.2）。
// 未知模板返回明确错误（API 层映射为 400 且不落盘）。
func ApplyBotRoleTemplate(id string) (string, error) {
	tpl, ok := BotRoleTemplateByID(id)
	if !ok {
		return "", fmt.Errorf("未知角色模板：%q", id)
	}
	return tpl.Prompt, nil
}

// ApplyRoleTemplate 是 ApplyBotRoleTemplate 的别名。
func ApplyRoleTemplate(id string) (string, error) { return ApplyBotRoleTemplate(id) }
