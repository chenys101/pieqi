package core

import (
	"strings"
	"time"

	"pieqi/internal/model"
)

// 规划会话「零产出」判定（P0-1：提问 ≠ 完成）。
//
// 事故形态（2026-11-29 首次跑 9c2460a9）：agent 读完上游文档，把两个业务口径问题
// 丢给用户就结束 turn —— 46 秒、没写任何文件、一条文档都没有，而任务状态是
// **completed**。界面上看是「跑完了」，实际是「一步没走」，人只能靠翻文档目录才判得出来。
//
// 判据只用**落盘事实**（四份文档一份都没有）+ 收尾文本里有没有在等答复：
// 工具名不可靠（ACP 下 ToolName 是人读标题），文档存在与否才是交付与否。
const errPlanNoOutput = "plan session produced no document"

// planAskMarkers 收尾文本里「在等你答复」的信号。
//
// 刻意收窄：只认明确的确认类措辞，不用「是否 / 要不要」这种日常词 ——
// 误判会把一条正常的规划会话刷成失败，比漏判更让人不敢用。
var planAskMarkers = []string{
	"需要确认", "需确认", "请你确认", "请确认", "确认后",
	"需要你", "等你", "要我", "请你定", "你定一下",
	"请告知", "需要您", "怎么处理",
}

// PlanSessionStalled 判断一条刚结束的规划会话是不是「只提问、零文档」。
// 返回空串 = 正常结束；非空 = 应判失败的原因。
func (s *RequirementStore) PlanSessionStalled(t *model.Task) string {
	if s == nil || t == nil || !IsPlanSessionTask(t) {
		return ""
	}
	if strings.TrimSpace(t.RequirementID) == "" {
		return ""
	}
	docs, err := s.ReadPlanDocs(t.RequirementID)
	if err != nil {
		return ""
	}
	// 任何一份文档存在就说明这一轮/之前有真产出，不判空转。
	for _, d := range docs {
		if d.Exists {
			return ""
		}
	}
	if !planTextAsksForInput(planTailText(t)) {
		return ""
	}
	return errPlanNoOutput
}

// NotePlanSessionStalled 在需求上留一条事件，让人知道「为什么它是失败」。
func (s *RequirementStore) NotePlanSessionStalled(requirementID, taskID string) {
	if s == nil || strings.TrimSpace(requirementID) == "" {
		return
	}
	now := time.Now()
	text := "规划会话零产出：agent 在等口径确认，四份文档一份都没写（续问该会话继续起草，不要另起）"
	if id := strings.TrimSpace(taskID); id != "" {
		if len(id) > 8 {
			id = id[:8]
		}
		text += " task=" + id
	}
	_, _ = s.Update(requirementID, func(r *model.Requirement) bool {
		appendReqEvent(r, model.ReqEventStatus, text, "", now)
		return true
	})
}

// planTailText 本轮收尾的文本：优先最后一段 text 事件，退到 Output 尾部。
func planTailText(t *model.Task) string {
	if t == nil {
		return ""
	}
	var b strings.Builder
	// 最后两段 text 事件足够覆盖「先说一堆分析、最后才提问」的写法。
	n := 0
	for i := len(t.Events) - 1; i >= 0 && n < 2; i-- {
		if t.Events[i].Type != model.EventText {
			continue
		}
		b.WriteString(t.Events[i].Text)
		b.WriteString("\n")
		n++
	}
	// Output 是**当前这条**消息的累积正文；事件保留上限可能裁掉旧的，两者都看。
	if out := t.Output; out != "" {
		if len(out) > 800 {
			out = out[len(out)-800:]
		}
		b.WriteString(out)
	}
	return b.String()
}

func planTextAsksForInput(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, m := range planAskMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}
