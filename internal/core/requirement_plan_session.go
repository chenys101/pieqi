package core

import (
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"

	"github.com/google/uuid"
)

// 规划会话（主会话）：一条需求只该有一条，四章都在它里面推进。
//
// 与 [split] / [ac] 的区别：那两个是**一次性**编排会话（跑完就解析结论、产出提案/AC），
// 规划会话是**长会话**（多轮、跨章），用户在里面跟 agent 从「需求对齐」聊到「拆票」。
// 所以这里不解析完成结果，只在被调用时建/复用。
//
// 判据仍然是标题前缀：后端没有 TaskKind 字段，任务列表 / 需求页都靠这个前缀把它
// 从「票」里剔掉（web/src/utils/metaTask.ts 同一套判据）。
const (
	planSessionTitlePrefix = "[plan]"
	planSessionSkill       = "plan_session"
)

// IsPlanSessionTask 是否为需求规划会话（主会话）。
func IsPlanSessionTask(t *model.Task) bool {
	if t == nil {
		return false
	}
	if strings.HasPrefix(t.Title, planSessionTitlePrefix) {
		return true
	}
	for _, s := range t.Skills {
		if s == planSessionSkill {
			return true
		}
	}
	return false
}

// PlanDocNames 四份文档的落盘名与用途（顺序＝四章顺序）。
var PlanDocNames = []string{"intent.md", "requirement.md", "design.md", "engineering.md"}

// PlanDocsDir 规划文档的目录（相对项目根）。
//
// 放 `.pieqi/requirements/<id8>/` 与 preview 同一套约定：不污染仓库、不进 git，
// 但 agent 在会话里用绝对路径就能读写 —— 票执行期要引用这几份文档时也走绝对路径。
func PlanDocsDir(requirementID string) string {
	id := strings.TrimSpace(requirementID)
	if len(id) > 8 {
		id = id[:8]
	}
	return ".pieqi/requirements/" + id
}

// StartPlanSession 建或复用该需求的规划会话（不 Start，调用方负责）。
//
// 复用条件：同需求已有一条 `[plan]` 且未被取消 —— 包括已完成的那条。
// 已完成的会话可以直接续问（ResumeRich），比每次新建更符合「一条会话贯穿」。
func (s *RequirementStore) StartPlanSession(requirementID, agentName, modelName string) (*model.Task, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	s.mu.Lock()
	ts := s.tasks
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

	// 复用：进行中的优先，其次最近一条已结束的（让人能接着聊）。
	var latest *model.Task
	for _, t := range tasksInRequirement(ts, requirementID) {
		if !IsPlanSessionTask(t) || t.Status == model.TaskCancelled {
			continue
		}
		if t.Status == model.TaskPending || t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
			return t, nil
		}
		if latest == nil || t.CreatedAt.After(latest.CreatedAt) {
			latest = t
		}
	}
	if latest != nil {
		return latest, nil
	}

	prompt := buildPlanSessionPrompt(r)
	task := &model.Task{
		ID:            uuid.New().String(),
		Source:        model.SourceHTTP,
		Status:        model.TaskPending,
		RequirementID: requirementID,
		ProjectID:     r.ProjectID,
		ProjectPath:   r.ProjectPath,
		WorktreePath:  r.ProjectPath, // 规划不建 worktree：这一阶段只写文档，不碰代码
		Prompt:        prompt,
		Title:         planSessionTitlePrefix + " " + truncateRunes(r.Title, 40),
		Role:          model.RoleDesign,
		Skills:        []string{planSessionSkill},
		Agent:         strings.TrimSpace(agentName),
		Model:         strings.TrimSpace(modelName),
	}
	got, err := ts.Create(task)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	_, _ = s.Update(requirementID, func(req *model.Requirement) bool {
		appendReqEvent(req, model.ReqEventStatus, "plan session started "+got.ID, "", now)
		return true
	})
	return got, nil
}

// buildPlanSessionPrompt 规划会话的开场 prompt。
//
// 这一份 prompt 就是「主会话流程」本身：四章顺序、每章的产物、什么时候可以往下走。
// 用户抱怨「流程不清晰」，根因是会话里没有这套章程 —— agent 每次都在猜该做什么。
func buildPlanSessionPrompt(r *model.Requirement) string {
	var b strings.Builder
	dir := PlanDocsDir(r.ID)
	b.WriteString("你是这条需求的**规划负责人**。四章、四份文档，都在这一条会话里推进，不要另开会话。\n\n")

	b.WriteString("## 需求\n")
	b.WriteString("标题：" + r.Title + "\n")
	if strings.TrimSpace(r.Body) != "" {
		b.WriteString("说明：\n" + r.Body + "\n")
	}
	b.WriteString("项目路径（cwd）：" + r.ProjectPath + "\n")
	b.WriteString(fmt.Sprintf("文档目录（相对项目根）：`%s`，四份文档都写在这里。\n\n", dir))

	b.WriteString(`## 四章（顺序固定，一章一份文档）

1. **Intent · 需求对齐** → ` + "`intent.md`" + `
   把业务的说法翻成产品能执行的理解：要解决什么问题、谁受影响、怎样算成功、
   明确不做什么、还有哪些没定的问题。业务术语在这一章翻译成产品语言。

2. **Business · 产品用例** → ` + "`requirement.md`" + `
   落成验收标准：AC-1…AC-n，每条一句话、可验证（能看到或能跑出来）。
   给分组，并写清每条 AC 对应前面哪条业务诉求。

3. **Design · 设计** → ` + "`design.md`" + `
   方案与取舍：走哪条路、放弃了什么、影响哪些模块；
   并把每条 AC 落成验法（命令、观察点、或人验步骤）。

4. **Engineering · 拆票** → ` + "`engineering.md`" + `
   票与依赖：每张票做什么、` + "`depends_on`" + ` 谁、覆盖哪些 AC、怎么验。
   这一章的票要能直接执行，不写「待细化」。

## 推进规则（重要）

- **一次只推进一章**。当前章没定稿，不要跳到下一章，也不要提前给票。
- 这一章定稿时，**必须把文档写到 ` + "`" + dir + "/<章名>.md`" + `**，然后回一句
  「已写入 xxx.md（N 行）」。没写文件就等于没交付。
- 用户说「下一章 / 继续 / 可以了」才进入下一章；用户回头改前面某一章时，
  要同步改后面受影响的文档，并说明改了哪里。
- 信息不足就**问**，一次问最关键的 1–3 个；不要替用户编造业务规则。
- 不要在这一阶段改代码、不要建 worktree、不要跑构建。
- 用户可以直接让你改某一章的一句话：改完把新的那份文档重新写一遍。
`)

	// 现状：让 agent 知道从哪一章开始，而不是每次都从 Intent 讲一遍。
	var acCount, deferred int
	for _, ac := range r.Acceptance {
		if ac.Deferred {
			deferred++
			continue
		}
		acCount++
	}
	b.WriteString("\n## 现在的情况\n")
	b.WriteString(fmt.Sprintf("- 验收标准：%d 条（deferred %d 条）\n", acCount, deferred))
	if r.PlanDraft != nil {
		if st := strings.TrimSpace(r.PlanDraft.Stage); st != "" {
			b.WriteString("- 上次停在：" + st + "\n")
		}
		if n := len(r.PlanDraft.Nodes); n > 0 {
			b.WriteString(fmt.Sprintf("- 计划里的票：%d 张\n", n))
		}
	}
	b.WriteString("\n先看一眼 `" + dir + "` 下已有哪些文档（有就沿用、不要推倒重写），" +
		"然后告诉用户：现在在第几章、这一章还差什么、下一步做什么。**不要一上来就输出整份文档。**\n")
	return b.String()
}
