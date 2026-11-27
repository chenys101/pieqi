package core

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"pieqi/internal/model"

	"github.com/google/uuid"
)

// AC 自动起草：把「零 AC 就不许拆」那扇关着的门接上一条自动化通道。
//
// 起因：门禁 fail-closed 之后没有任何后续动作 —— 拆分被拦住，界面上只剩一句话
// 「先补 AC」，而 AC 只能人手一行行敲。于是「自动推进」在这一格是死锁而不是推进：
// 需求越简单（用户只写了一句话），越卡在这里。
//
// 设计取舍：
//   - 只从需求说明与仓库既有事实（代码/已有文档）提炼 AC，不发明功能；
//   - 产出写回需求并标 Source=agent，人可改可删 —— 门禁认的是「有没有可核对 AC」，
//     不是「谁写的」，所以草案能解锁拆分，但界面上必须能一眼看出哪几条是起草的；
//   - 自动重跑拆分，形成闭环；但自动起草有次数上限（见 model.Requirement.AcceptanceDraftTries），
//     否则「起草→仍无 AC→再起草」就是一个自己喂自己的循环。

const (
	acceptanceDraftTitlePrefix = "[ac]"
	acceptanceDraftSkill       = "acceptance_draft"
	// maxAutoAcceptanceDraft 自动起草次数上限。
	//
	// 1 次：起草成功后会自动重跑拆分，这一步若仍然零 AC（说明 Agent 也没从需求里
	// 读出可验收的行为），继续自动起草只是在同一份材料上重复同一个失败，还每次烧
	// 一轮会话。此后停在 blocked 上，人点面板里的按钮仍可手动起草。
	maxAutoAcceptanceDraft = 1
)

// IsAcceptanceDraftTask 是否为「起草验收标准」会话（完成后解析 AC 并写回需求）。
func IsAcceptanceDraftTask(t *model.Task) bool {
	if t == nil {
		return false
	}
	if strings.HasPrefix(t.Title, acceptanceDraftTitlePrefix) {
		return true
	}
	for _, s := range t.Skills {
		if s == acceptanceDraftSkill {
			return true
		}
	}
	return false
}

// SetLauncher 注入「启动会话」能力（自动起草 AC / 自动重跑拆分需要真跑起来）。
// nil-safe：未接线时只建 Task 不启动，人可手动点开跑。
func (s *RequirementStore) SetLauncher(fn func(ctx context.Context, t *model.Task)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.launch = fn
}

// StartAcceptanceDraft 创建并启动「起草验收标准」会话。
//
// 已有进行中的 [ac] 会话时直接复用（连点不会开两个）。
// 自动链路受 tries 上限约束；手动调用（actor 非空）不受限 —— 人是看着结果点的。
func (s *RequirementStore) StartAcceptanceDraft(requirementID, agentName, modelName string) (*model.Task, error) {
	return s.startAcceptanceDraft(requirementID, agentName, modelName, false)
}

func (s *RequirementStore) startAcceptanceDraft(requirementID, agentName, modelName string, auto bool) (*model.Task, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	s.mu.Lock()
	ts := s.tasks
	launch := s.launch
	s.mu.Unlock()
	if ts == nil {
		return nil, fmt.Errorf("task store not wired")
	}
	r, ok := s.Get(requirementID)
	if !ok {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}
	if r.Status == model.RequirementCancelled || r.Status == model.RequirementDone {
		return nil, fmt.Errorf("requirement is %s", r.Status)
	}
	for _, t := range tasksInRequirement(ts, requirementID) {
		if !IsAcceptanceDraftTask(t) {
			continue
		}
		if t.Status == model.TaskPending || t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
			return t, nil
		}
	}
	if auto && r.AcceptanceDraftTries >= maxAutoAcceptanceDraft {
		return nil, fmt.Errorf("acceptance draft already attempted %d time(s)", r.AcceptanceDraftTries)
	}
	prompt := buildAcceptanceDraftPrompt(r)
	task := &model.Task{
		ID:            uuid.New().String(),
		Source:        model.SourceHTTP,
		Status:        model.TaskPending,
		RequirementID: requirementID,
		ProjectID:     r.ProjectID,
		ProjectPath:   r.ProjectPath,
		WorktreePath:  r.ProjectPath, // 起草 AC 只读，不建 task/ worktree
		Prompt:        prompt,
		Title:         acceptanceDraftTitlePrefix + " " + truncateRunes(r.Title, 40),
		Role:          model.RoleDesign,
		Skills:        []string{acceptanceDraftSkill},
		Agent:         strings.TrimSpace(agentName),
		Model:         strings.TrimSpace(modelName),
	}
	got, err := ts.Create(task)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	_, _ = s.Update(requirementID, func(req *model.Requirement) bool {
		req.AcceptanceDraftTries++
		appendReqEvent(req, model.ReqEventStatus, "acceptance draft started "+got.ID, "", now)
		if req.Status == model.RequirementDraft {
			req.Status = model.RequirementActive
		}
		return true
	})
	if launch != nil {
		launch(context.Background(), got)
	}
	return got, nil
}

func buildAcceptanceDraftPrompt(r *model.Requirement) string {
	var b strings.Builder
	b.WriteString("你是需求分析师。这条需求**没有写验收标准（AC）**，而拆票（covers_ac）和验收都要用它。\n")
	b.WriteString("请从需求说明和仓库里**已经存在的事实**中提炼一份 AC 清单草案。\n\n")
	b.WriteString("## 需求\n")
	b.WriteString("标题：" + r.Title + "\n")
	if strings.TrimSpace(r.Body) != "" {
		b.WriteString("说明：\n" + r.Body + "\n")
	}
	b.WriteString("项目路径（cwd，禁止猜仓库）：" + r.ProjectPath + "\n")
	if br := strings.TrimSpace(r.IntegrationBranch); br != "" {
		b.WriteString("需求分支（合入目标，禁止改猜）：`" + br + "`\n")
	}
	if r.SolutionPreference.Normalize() == model.SolutionUserIdea && strings.TrimSpace(r.SolutionIdea) != "" {
		b.WriteString("\n**实现方式（用户已定，按此写验收）**：\n" + r.SolutionIdea + "\n")
	}
	b.WriteString(`
## 怎么写（严格）

1. **只写需求说明里能推出、或仓库里已有行为能对上的 AC**。不要发明需求没提的功能；
   需求说明太短、看不出要做什么时，宁可输出 insufficient。
2. 按**用户能观察到的行为**写，不按代码结构写。每条必须是可判定的：
   要么能被一条命令/断言验证（Done=具体检查），要么是明确的人工判据（Done=人怎么看）。
3. 4～10 条，覆盖：主路径、边界/异常、以及「不许发生的回归」。
4. id 用 "AC-1" "AC-2" …；如果需求说明里已经出现过 AC 编号，**沿用原文编号**。
5. 每条 text 里用「（Done=…）」结尾写清怎么验。

## 输出（严格，只输出一个 JSON 对象）

成功：
{"kind":"acceptance","items":[{"id":"AC-1","text":"…（Done=…）"}],"note":"判断依据一句话"}

信息不足（连「要做什么」都定不下来时）：
{"kind":"insufficient","summary":"一句话说明缺什么","missing":["范围","目标用户"]}

不要输出 JSON 以外的解释文字。
`)
	return b.String()
}

// AcceptanceDraftParse AC 起草结果。
type AcceptanceDraftParse struct {
	Kind      string // acceptance | insufficient
	Items     []model.AcceptanceItem
	Summary   string
	Missing   []string
}

var (
	reACLine    = regexp.MustCompile(`^(AC-[\w.-]+|ac\d+)\s*[:：]\s*(.+)$`)
	reACBracket = regexp.MustCompile(`^[-*]\s*\[(AC-[\w.-]+|ac\d+)\]\s*(.+)$`)
)

// ParseAcceptanceDraft 从 Agent 正文提取 AC 草案。
//
// 兼容三种输出：约定 JSON、JSON 数组、以及「AC-1: 文本」的纯文本行 ——
// Agent 偶尔不守格式，但若它老老实实按行写了 AC，把它判成失败反而更难解释。
func ParseAcceptanceDraft(text string) (*AcceptanceDraftParse, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("empty acceptance draft")
	}
	raw := text
	if m := reJSONFence.FindStringSubmatch(text); len(m) == 2 {
		raw = m[1]
	} else if strings.HasPrefix(strings.TrimSpace(text), "[") {
		if m := reJSONArray.FindString(text); m != "" {
			raw = m
		}
	} else if m := reJSONObject.FindString(text); m != "" {
		raw = m
	}
	raw = strings.TrimSpace(raw)
	if raw != "" && strings.HasPrefix(raw, "{") {
		var envelope struct {
			Kind    string `json:"kind"`
			Items   []struct {
				ID   string `json:"id"`
				Text string `json:"text"`
				Done string `json:"done"`
			} `json:"items"`
			Note    string   `json:"note"`
			Summary string   `json:"summary"`
			Missing []string `json:"missing"`
		}
		if err := json.Unmarshal([]byte(raw), &envelope); err == nil {
			switch strings.ToLower(strings.TrimSpace(envelope.Kind)) {
			case "insufficient":
				return &AcceptanceDraftParse{
					Kind:    "insufficient",
					Summary: strings.TrimSpace(envelope.Summary),
					Missing: trimStringList(envelope.Missing),
				}, nil
			case "", "acceptance":
				items := make([]model.AcceptanceItem, 0, len(envelope.Items))
				for i, it := range envelope.Items {
					txt := strings.TrimSpace(it.Text)
					if txt == "" {
						continue
					}
					if done := strings.TrimSpace(it.Done); done != "" && !strings.Contains(txt, "Done=") {
						txt += "（Done=" + done + "）"
					}
					id := strings.TrimSpace(it.ID)
					if id == "" {
						id = fmt.Sprintf("AC-%d", i+1)
					}
					items = append(items, model.AcceptanceItem{
						ID:     id,
						Text:   txt,
						Source: model.ACSourceAgent,
					})
				}
				if len(items) > 0 {
					return &AcceptanceDraftParse{Kind: "acceptance", Items: items}, nil
				}
				return nil, fmt.Errorf("acceptance draft has no items")
			}
		}
	}
	// 纯文本行兜底
	var items []model.AcceptanceItem
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := reACLine.FindStringSubmatch(line)
		if len(m) != 3 {
			m = reACBracket.FindStringSubmatch(line)
		}
		if len(m) != 3 {
			continue
		}
		items = append(items, model.AcceptanceItem{
			ID:     strings.TrimSpace(m[1]),
			Text:   strings.TrimSpace(m[2]),
			Source: model.ACSourceAgent,
		})
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("no acceptance items in draft")
	}
	return &AcceptanceDraftParse{Kind: "acceptance", Items: items}, nil
}

// mergeDraftedAcceptance 把草案并进现有 AC 列表。
//
// 已存在的 id 一律不动：那些可能是人写的（Source=human），也可能是上一轮起草后
// 人改过的 —— 自动流程没有资格覆盖人认过的判据。同文本去重，避免起草出重复条目。
func mergeDraftedAcceptance(existing []model.AcceptanceItem, drafted []model.AcceptanceItem) (out []model.AcceptanceItem, added int, skipped []string) {
	out = append([]model.AcceptanceItem(nil), existing...)
	byID := make(map[string]struct{}, len(out))
	byText := make(map[string]struct{}, len(out))
	for _, ac := range out {
		if id := strings.TrimSpace(ac.ID); id != "" {
			byID[id] = struct{}{}
		}
		if t := strings.TrimSpace(ac.Text); t != "" {
			byText[t] = struct{}{}
		}
	}
	next := len(out) + 1
	for _, ac := range drafted {
		id := strings.TrimSpace(ac.ID)
		txt := strings.TrimSpace(ac.Text)
		if txt == "" {
			continue
		}
		if _, dup := byText[txt]; dup {
			continue
		}
		if id != "" {
			if _, dup := byID[id]; dup {
				skipped = append(skipped, id)
				continue
			}
		} else {
			for {
				id = fmt.Sprintf("AC-%d", next)
				next++
				if _, dup := byID[id]; !dup {
					break
				}
			}
		}
		out = append(out, model.AcceptanceItem{
			ID:         id,
			Text:       txt,
			Verifiable: true,
			Source:     model.ACSourceAgent,
		})
		byID[id] = struct{}{}
		byText[txt] = struct{}{}
		added++
	}
	return out, added, skipped
}

// tryIngestAcceptanceDraftFromTask 起草会话完成 → 写回 AC → 自动重跑拆分。
func (s *RequirementStore) tryIngestAcceptanceDraftFromTask(t *model.Task) {
	if s == nil || t == nil || !IsAcceptanceDraftTask(t) || t.RequirementID == "" {
		return
	}
	text := t.Output
	if text == "" {
		var b strings.Builder
		for _, ev := range t.Events {
			if ev.Type == model.EventText && ev.Text != "" {
				b.WriteString(ev.Text)
			}
		}
		text = b.String()
	}
	parsed, err := ParseAcceptanceDraft(text)
	now := time.Now()
	if err != nil {
		snap := truncateRunes(text, 500)
		_, _ = s.Update(t.RequirementID, func(req *model.Requirement) bool {
			appendReqEvent(req, model.ReqEventStatus, "acceptance draft parse failed: "+err.Error(), snap, now)
			return true
		})
		return
	}
	if parsed.Kind == "insufficient" {
		snap, _ := json.Marshal(parsed)
		_, _ = s.Update(t.RequirementID, func(req *model.Requirement) bool {
			appendReqEvent(req, model.ReqEventStatus,
				"acceptance draft insufficient: "+parsed.Summary, string(snap), now)
			return true
		})
		return
	}
	var added int
	var skipped []string
	updated, err := s.Update(t.RequirementID, func(req *model.Requirement) bool {
		merged, n, sk := mergeDraftedAcceptance(req.Acceptance, parsed.Items)
		req.Acceptance = merged
		added, skipped = n, sk
		appendReqEvent(req, model.ReqEventStatus,
			fmt.Sprintf("acceptance drafted (%d added, %d kept)", n, len(sk)), "", now)
		return true
	})
	if err != nil {
		return
	}
	_ = skipped
	if added == 0 {
		// 起草没带来新条目：再重跑拆分只会撞上同一道门。
		return
	}
	// 有 AC 了，把拆分接上 —— 否则用户还要再点一次「重新拆分」，自动推进只走了一半。
	if p, _ := s.GetProposal(t.RequirementID); p != nil {
		return
	}
	if updated == nil || updated.Status == model.RequirementCancelled || updated.Status == model.RequirementDone {
		return
	}
	if strings.TrimSpace(updated.IntegrationBranch) == "" {
		return // 分支没登记，拆分会再被闸门拦；留给人工处理
	}
	task, err := s.StartSplitSuggest(t.RequirementID, t.Agent, t.Model)
	if err != nil || task == nil {
		return
	}
	if task.Status == model.TaskPending {
		s.mu.Lock()
		launch := s.launch
		s.mu.Unlock()
		if launch != nil {
			launch(context.Background(), task)
		}
	}
}

// maybeAutoDraftAcceptance 零 AC 拦截后的自动起草入口（由拆分回流调用）。
//
// 返回是否已起会话；调用方不需要它做任何事，返回值只为测试断言。
func (s *RequirementStore) maybeAutoDraftAcceptance(r *model.Requirement, splitTask *model.Task) (*model.Task, error) {
	if s == nil || r == nil {
		return nil, nil
	}
	if hasActiveAcceptance(r.Acceptance) {
		return nil, nil
	}
	agent := ""
	modelName := ""
	if splitTask != nil {
		agent = splitTask.Agent
		modelName = splitTask.Model
	}
	return s.startAcceptanceDraft(r.ID, agent, modelName, true)
}

// autoDraftAcceptanceQuiet 拉起自动起草，但绝不向拆分回流抛错 ——
// 补 AC 失败不该让「拆分结果已落库」这件事变成异常。
// 失败原因写进需求事件：否则用户看到的又是一次「界面没反应」。
func (s *RequirementStore) autoDraftAcceptanceQuiet(r *model.Requirement, splitTask *model.Task) {
	if s == nil || r == nil {
		return
	}
	// 到上限属预期行为（见 maxAutoAcceptanceDraft），静默停手，交回人工。
	if AcceptanceDraftLimitReached(r) {
		return
	}
	if _, err := s.maybeAutoDraftAcceptance(r, splitTask); err != nil {
		now := time.Now()
		_, _ = s.Update(r.ID, func(req *model.Requirement) bool {
			appendReqEvent(req, model.ReqEventStatus, "acceptance auto draft skipped: "+err.Error(), "", now)
			return true
		})
	}
}

// AcceptanceDraftLimitReached 该需求的自动起草次数是否已用完（界面据此决定展示哪种引导）。
func AcceptanceDraftLimitReached(r *model.Requirement) bool {
	if r == nil {
		return false
	}
	return r.AcceptanceDraftTries >= maxAutoAcceptanceDraft
}
