package core

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"pieqi/internal/model"

	"github.com/google/uuid"
	"go.uber.org/zap"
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

// planCharterMarker 章程版本标记，写在开场 prompt 第一行。
//
// 复用已结束的会话时必须核对它：prompt 是**建会话那一刻**写死的，章程一改，
// 老会话还在按旧四章走（Intent 里写 AC、Design 里回头改需求），而界面上看起来
// 就是「同一套流程」。版本对不上就另起一条，老会话留作历史。
// ssdd-2：第四章改成「实现票 + 必须有的独立 test 票」—— 没有 test 票，
// 测试失败 → blocker Issue → fix → 重验这条自愈链是死的。
// ssdd-3：第二章 AC/UC 标记、第四章票表/节点表列序写成硬格式（程序要解析）。
// ssdd-4：评审类诉求的判断归到第 1–3 章，第 4 章禁止「评审既有文档」类执行票 ——
// 曾经把「对照 D0–D21 评审并冻结方案」拆成 DAG 第一张票：结论是所有 AC 的前提，
// 却在拆完 10 张票之后才产出；一旦判出「方案要改」，下游票全部作废重拆。
// 而 review 不进自愈链（OnTaskFailed 只认 test），判错静默通过。
// ssdd-5：**提问不是完成**。信息不足时先按默认值起草、把不确定项写进「未定问题」，
// 禁止把口径问题丢给用户就结束这一轮 —— 那样任务会被判 failed（零文档），
// 而不是 completed：状态刷成完成、实际一步没走，人只能翻目录才发现。
// ssdd-6：文档落点从 .pieqi/requirements/<id8>/ 改为 docs/changes/<分支短名>/，
// 且规划会话在**需求分支的 worktree** 里跑。旧位置是 gitignored 的私货，文档进不了
// review、也带不上分支；新位置是入库产物，所以每章定稿要提交一次。路径与 cwd 都变了，
// 老会话的 prompt 里写死的是旧路径 —— 必须换 marker 另起一条，否则会往旧目录继续写。
const planCharterMarker = "<!-- charter: ssdd-6 -->"

// PlanDocNames 四份文档的落盘名与用途（顺序＝四章顺序）。
//
// 四章是 SSDD：Intent（对齐诉求）→ Requirement（用例与 AC）→ Design（方案）→
// Split（票与执行图）。口径见 docs/notes/ssdd-chapters.md —— 改章名/改产物先改那份。
var PlanDocNames = []string{"intent.md", "requirement.md", "design.md", "tasks.md"}

// planChapterNames 四章的人读名，与 PlanDocNames **下标一一对应**。
// 续跑指令靠它告诉 agent「现在该进第几章」，两处加章节必须同一个 diff 里改。
var planChapterNames = []string{
	"Intent · 需求对齐",
	"Requirement · 规划需求",
	"Design · 设计",
	"Split · 拆票与执行图",
}

// PlanDocsDir 规划文档的目录（相对**需求 worktree 根**；也是相对项目根的同一路径）。
//
// 落 docs/changes/<分支短名>/ —— 四份文档属于这条需求的交付物，要能 review、能回溯、
// 能随需求分支一起走，所以放在入库目录里，而不是 .pieqi/ 那种运行时目录。
// 目录名取分支名**末段**：feature/20261130/sta-v1 → sta-v1。带斜杠会把目录拆成
// 多层（feature/20261130/sta-v1 每个层次里只有一个子目录），末段就是这条需求的
// 业务短名，扫起来最直观。
//
// ★ 同一仓库里两条需求撞了同一个短名，说明分支命名本身撞了 —— 先在分支名上解决，
// 不要在这里加 id 后缀：否则同一条需求的目录会随分支登记/改名漂移。
func PlanDocsDir(r *model.Requirement) string {
	if r == nil {
		return "docs/changes/unknown"
	}
	return "docs/changes/" + planDocsSlug(r.IntegrationBranch)
}

// planDocsSlug 分支名 → 目录名：取末段并清掉文件系统不友好字符。
func planDocsSlug(branch string) string {
	b := strings.TrimSpace(branch)
	if i := strings.LastIndex(b, "/"); i >= 0 {
		b = b[i+1:]
	}
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
			sb.WriteRune(c)
		default:
			sb.WriteByte('-')
		}
	}
	out := strings.Trim(sb.String(), "-.")
	if out == "" {
		return "unknown"
	}
	return out
}

// legacyPlanDocsDir 旧落点（2026-11-30 之前的需求文档在这里）。
//
// 保留为**只读回退**：改路径那天已经写完四章的需求不该因为搬家而「文档全丢」。
// 不做自动搬迁 —— 搬迁要么动 git（旧目录是 gitignored，搬过去就成了待提交改动），
// 要么在没人在场时替人判断，两件事都不该由读接口顺手做。
func legacyPlanDocsDir(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		id = id[:8]
	}
	return ".pieqi/requirements/" + id
}

// StartPlanSession 建或复用该需求的规划会话（不 Start，调用方负责）。
//
// 复用条件：同需求已有一条 [plan] 且未被取消 —— 包括已完成的那条。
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
	// 已结束的要先核对章程版本：旧的正在跑还可以继续（中途换规矩更乱），
	// 但一个已经跑完的旧章程会话不该接新活。
	var latest *model.Task
	for _, t := range tasksInRequirement(ts, requirementID) {
		if !IsPlanSessionTask(t) || t.Status == model.TaskCancelled {
			continue
		}
		if t.Status == model.TaskPending || t.Status == model.TaskRunning || t.Status == model.TaskWaitingInput {
			return t, nil
		}
		if !strings.Contains(t.Prompt, planCharterMarker) {
			continue
		}
		if latest == nil || t.CreatedAt.After(latest.CreatedAt) {
			latest = t
		}
	}
	if latest != nil {
		return latest, nil
	}

	// 文档落 docs/changes/<分支短名>/，而且要落在**需求分支**上（能 review、能随分支走）。
	// 所以规划会话不再在项目主工作区里写字，而是先在需求分支上开一个 worktree：
	// 主工作区写的话，文档会以未跟踪身份躺在别人的检出里；一旦分支里也提交了同名文件，
	// 合并就报 untracked would be overwritten（这个仓库踩过，见 RunRepoPreflight 注释）。
	r, wt, err := s.ensurePlanWorkspace(r)
	if err != nil {
		return nil, err
	}

	prompt := buildPlanSessionPrompt(r, wt)
	task := &model.Task{
		ID:            uuid.New().String(),
		Source:        model.SourceHTTP,
		Status:        model.TaskPending,
		RequirementID: requirementID,
		ProjectID:     r.ProjectID,
		ProjectPath:   r.ProjectPath,
		WorktreePath:  wt, // 需求分支的检出；规划只写文档、不碰代码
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
	_, _ = s.Update(requirementID, func(x *model.Requirement) bool {
		appendReqEvent(x, model.ReqEventStatus, "plan session started "+got.ID, "", now)
		return true
	})
	return got, nil
}

// ensurePlanWorkspace 准备规划工作区，返回（最新的需求记录, worktree 绝对路径）。
//
// 两件事必须一起做，因为文档目录名**由分支名派生**：
//   - 分支没登记就先派生一个并落库（否则下次调用换了一天就换了个目录名，
//     已写好的文档在旧目录里成孤儿）；
//   - 分支存在后再在它上面开 worktree —— 顺序反了 git worktree add 会失败。
func (s *RequirementStore) ensurePlanWorkspace(r *model.Requirement) (*model.Requirement, string, error) {
	if r == nil {
		return nil, "", fmt.Errorf("requirement required")
	}
	if strings.TrimSpace(r.ProjectPath) == "" {
		return nil, "", fmt.Errorf("requirement has no project path")
	}
	branch := strings.TrimSpace(r.IntegrationBranch)
	if branch == "" {
		branch = IntegrationBranchName(r.ID)
	}
	if err := EnsureIntegrationBranch(context.Background(), r.ProjectPath, branch); err != nil {
		return nil, "", fmt.Errorf("准备需求分支 %s 失败：%w —— 需求文档要落在需求分支上"+
			"（docs/changes/<分支短名>/），仓库至少要有一次提交", branch, err)
	}
	if strings.TrimSpace(r.IntegrationBranch) == "" {
		updated, uerr := s.Update(r.ID, func(x *model.Requirement) bool {
			if strings.TrimSpace(x.IntegrationBranch) != "" {
				return false // 并发下别人先登记了，以库里为准
			}
			x.IntegrationBranch = branch
			return true
		})
		if uerr != nil {
			return nil, "", fmt.Errorf("persist integration branch: %w", uerr)
		}
		if updated != nil {
			r = updated
		}
	}
	wt, err := EnsureRequirementWorktree(context.Background(), r.ProjectPath, strings.TrimSpace(r.IntegrationBranch))
	if err != nil {
		return nil, "", fmt.Errorf("prepare requirement worktree: %w", err)
	}
	return r, wt, nil
}

// PlanContinuePrompt 复用一个**已结束**的规划会话时，续问那一轮的输入。
//
// 为什么不是「把任务改回 pending 再 Start」：Start 会把开场 prompt 当本轮输入重发一遍，
// agent 于是从第 1 章重新走 —— 已定稿的文档被推倒重写，用户看到的是「怎么又从头问」。
// 续跑必须是**续问**（ResumeRich）：会话上下文还在，只需要补一句「现在到哪一章」。
//
// 为什么必须先读文档再拼这句：章的进度只能以**落盘事实**为准。会话里 agent 可能自称
// 「第 2 章写完了」但文件没落地（中断、配额耗尽都这样），按它的自述续跑会跳过一章。
func (s *RequirementStore) PlanContinuePrompt(requirementID string) (string, error) {
	docs, err := s.ReadPlanDocs(requirementID)
	if err != nil {
		return "", err
	}
	var done, missing []string
	next := -1
	for i, d := range docs {
		if d.Exists {
			done = append(done, fmt.Sprintf("%s（%d 行）", d.Name, d.Lines))
			continue
		}
		missing = append(missing, d.Name)
		if next < 0 && i < len(planChapterNames) {
			next = i
		}
	}

	var b strings.Builder
	b.WriteString("继续按章程推进，**不要从第 1 章重来**。\n\n")
	if len(done) > 0 {
		b.WriteString("已落盘：" + strings.Join(done, "、") + "\n")
	}
	if len(missing) > 0 {
		b.WriteString("未生成：" + strings.Join(missing, "、") + "\n")
	}
	if next >= 0 {
		b.WriteString(fmt.Sprintf("\n现在进入第 %d 章 %s，产物是 `%s`。\n",
			next+1, planChapterNames[next], docs[next].Name))
		b.WriteString("先把前一章已定稿的文档**重新读一遍**（不要凭记忆），再把这一章的内容写到文件里；")
		b.WriteString("写完回一句「已写入 xxx.md（N 行）」，然后停下等我确认，不要连着往下写下一章。\n")
	} else {
		b.WriteString("\n四份文档都已落盘。按我接下来的指令继续（改某一章 / 补遗漏 / 进入执行阶段）。\n")
	}
	return b.String(), nil
}

// buildPlanSessionPrompt 规划会话的开场 prompt。
//
// 这一份 prompt 就是「主会话流程」本身：四章顺序、每章的产物与结构、什么时候
// 可以往下走、哪一章不许做什么。用户抱怨「流程不清晰」，根因就是会话里没有
// 这套章程 —— agent 每次都在猜该做什么，于是 Intent 里直接写 AC、Design 里
// 回头改需求，四份文档写成了四份笔记。
//
// 口径与 docs/notes/ssdd-chapters.md 一一对应，改那边就要改这里（反之亦然）。
func buildPlanSessionPrompt(r *model.Requirement, worktree string) string {
	var b strings.Builder
	dir := PlanDocsDir(r)
	b.WriteString(planCharterMarker + "\n")
	b.WriteString("你是这条需求的规划负责人。按 SSDD 推四章：Intent → Requirement → Design → Split。\n")
	b.WriteString("四章都在这条会话里走，一章一份文档，不要另开会话。\n")
	b.WriteString("第 2 章与第 4 章的文档**会被程序解析**（验收项导入、执行节点导入），\n")
	b.WriteString("标记与列序必须照下面的写法；第 1、3 章只是人读，结构按下面来即可。\n\n")

	b.WriteString("## 需求\n")
	b.WriteString("标题：" + r.Title + "\n")
	if strings.TrimSpace(r.Body) != "" {
		b.WriteString("说明：\n" + r.Body + "\n")
	}
	b.WriteString("工作目录（cwd）：" + worktree + "\n")
	b.WriteString("这是需求分支 " + strings.TrimSpace(r.IntegrationBranch) + " 的检出，不是项目主工作区。" +
		"文档写在这里才会随分支走；主工作区那边保持干净，别去动它。\n")
	if r.Preflight != nil {
		if probs := r.Preflight.Problems(); len(probs) > 0 {
			b.WriteString("仓库体检（建需求时自动跑的，必须在本章「仓库就绪度」里处理）：\n")
			for _, p := range probs {
				b.WriteString("- " + p + "\n")
			}
		} else {
			b.WriteString("仓库体检：通过（分支 " + r.Preflight.Branch + "）\n")
		}
	}
	b.WriteString(fmt.Sprintf("文档目录（相对 cwd）：%s，四份文档都写在这里。\n", dir))
	b.WriteString("每章定稿后把文档提交进当前分支（这是入库产物，别人要能 review）：" +
		"git add " + dir + " && git commit -m \"docs(" + planDocsSlug(r.IntegrationBranch) + "): <章名>\"。" +
		"提交若被审批拦下，就停下等人放行，不要跳过。\n")
	if legacy := legacyPlanDocsDir(r.ID); legacy != "" {
		b.WriteString("如果旧位置 " + legacy + " 里已有文档（这条需求是在改目录之前开始的），" +
			"先用 Read 读出、原样写到新目录，再从新目录继续；不要在两处各写一半。\n")
	}
	b.WriteString("\n")

	b.WriteString(`## 四章（顺序固定，一章一份文档）

### 1. Intent · 需求对齐 → intent.md
把业务口语翻成标准化表述，并判断该不该做。
- 诉求：原话 → 标准表述（业务与产品指着同一句都认）
- 业界规范：行业通行做法是什么，我们的差异是有意的还是没意识到
- **诉求对象**：要动的是代码行为，还是一份已经存在的文档 / 方案 / 规范。
  后者（「评审一下这份方案」「这份设计能不能开工」）本就要在本章给判断，不许留给执行：
  适配性结论必须回答「这份文档能否作为后续实现的基线」—— 可以 / 需先改（列出要改的点）/
  不可以（为什么）。读文档、对照上游、找出矛盾与缺口，都是本章的活。
  判断一个**已经存在**的东西是否合理，永远属于规划；执行期只落笔已定结论。
- 本项目适配性：可做 / 有条件做（条件是什么）/ 不该做（为什么）
- **仓库就绪度**：本项目能不能承接这条需求的交付。上面给了体检结果（无提交 / 未跟踪 /
  未提交改动 / 无远端 / 运行时目录没被忽略）。有阻塞项就在本章写清「先做什么」
  （例如先把现有代码提交成基线），不要留给执行期去撞 —— 交付末期才发现「代码从没进过 git」，
  等于整轮白做。「.pieqi/」或「.worktrees/」没被忽略时也一样：里面的产物会进 git status，
  把累计改动算成代码、并挡住合并前的脏检查；给出一条本地修复命令即可，不要自己动手改对方的 git 配置。
- 范围（做什么、明确不做）、术语表、未定问题
本章**不写 AC、不写 UserCase、不写技术方案、不拆票** —— AC 要从用例派生，
诉求阶段写出来的 AC 全是拍的。
结构：背景与现状 / 诉求对照表 / 业界对照 / 适配性结论 / 仓库就绪度 / 术语表 / 范围 / 未定问题
出章条件：每条诉求有标准表述，且每个诉求都有适配性结论，范围写明。

### 2. Requirement · 规划需求 → requirement.md
把定稿的诉求变成产品行为。**这一章才出现 UserCase，也才出现 AC。**
- UC-n：角色、触发与前置、主流程、分支与异常、对应哪些诉求
- 每个 UC 下的 AC：编号 AC-n.m，一条一句话、可验证（能看到 / 能跑出来 / 有人验步骤）
- 追溯矩阵：诉求 → UC → AC
- 口径与约束：数据口径、权限、兼容、容量
- **评审已有文档的诉求**：被评审对象若在规划期就已存在（既有方案 / 设计 / 规范），
  本章必须产出**逐条结论表**（一条一行：条目 / 结论 / 依据 / 已落地还是缺口），
  与 UC、AC 一起定稿。结论必须先于 AC 定稿 —— 第 3 章禁止改 AC，若评审判出缺口
  才发现，就只能退回本章重写，等于白做一轮。
  结论是**规划产物**，不是执行交付物；第 4 章只安排把它落笔。
本章不写实现方案、不拆票。

**这两类行会被程序解析**（「导入验收项」按它们建系统里的 AC），标记必须照写，
写偏了那几条 AC 就不进系统 —— 拆票时会以「零 AC」被拒：
    用例小标题：  ### UC-1 冻结 data-hub v0.3
    该用例的 AC： - **AC-1.1** 文首无「待评审」，D0–D21 每项有对照结论
UC 标题用「### UC-n 名称」起一行；AC 用「- **AC-n.m** 一句话」起一行，n 必须与所属用例编号一致；
紧跟在 AC 后的缩进行算它的续行。表格、说明、分隔线不会当成 AC。

出章条件：每个 UC 至少一条 AC；每条 AC 可验证；所有诉求都有 UC 接住。

### 3. Design · 设计 → design.md
方案数量由复杂度决定，**不要为凑数编方案**：简单需求就给一个方案写清影响面；
真有取舍（换存储、改协议、动权限模型）才列 2–3 个候选并写清代价。
- 现状与约束
- 方案候选：思路、改动面、代价（工期/风险/维护）、风险、放弃原因
- 选定方案与理由
- 每条 AC 的验法：命令 / 观察点 / 人验步骤 —— 逐条覆盖，缺一条不能进下一章。
  这张表是第 4 章每张票「验法」列的来源：票的验法从这里摘，不要另编一套
- 架构影响：模块、接口、数据与迁移、兼容、回滚
- 明确不做
若第 2 章的评审结论要求改那份既有文档：在本章写清改哪几处、怎么改、改动是否影响已有 AC，
然后在本章改完。**不要把它留成一张执行票** —— 那等于方案还没定就先拆了实现票。
本章不改需求、不改 AC；发现需求有问题就退回去改第 2 章。

### 4. Split · 拆票与执行图 → tasks.md
两层，**先拆票再聚合节点，别反过来**（反过来会为了凑节点而切票，票就不独立了）：

0. **禁止把「判断」写成票**。判断对象若在**规划期就已存在**（既有方案 / 文档 / 设计稿），
   那件事必须在第 1–3 章做完；一张票的活是「评审 / 评估这份文档合不合理」，说明第 2 章
   漏了评审结论，应当退回去补，而不是派给执行。
   为什么不能补在执行：评审结论是后续所有 AC 与票的**前提**，把它排成 DAG 首位，
   等于契约未定就先拆了实现票；结论一旦是「方案要改」，下游票全部作废重拆；
   而 review 角色不进自愈链（OnTaskFailed 只认 test），判错也不会有人知道。
   执行票对文档只能做**落笔 + 合入**：把已定结论写进文件、提交、目标分支可检出。
   判断对象在**执行期才产生**（这次的实现结果、验收报告）不在此限 —— 那本来就是执行票，
   而且往往正是 test 票与 review 收尾票该做的事。

1. **实现票**：一次能独立合入的改动。Done 只到**单元/组件测试**（定向 go test / vitest）；
   禁止把「起服务跑通整条链路」写成它的完成条件 —— 那是下一类票的事。
   字段：做什么 / 涉及面 / depends_on / covers_ac / 验法
2. **测试票（有实现票就必须有，至少一张）**：depends_on 指向它要验的实现票，不写新功能，
   只在**隔离环境**（独立端口 / 数据目录，不占现网）里做功能测与端到端验收，
   报告逐条给结论并写「总评：PASS / FAIL」。
   为什么不能省：系统只对 test 角色开自愈链路 —— 失败 → 自动开 blocker Issue →
   自动建 fix 票 → fix 完成自动派生重验票 → 通过才关 Issue。实现票「自己说完成了」，
   没有人隔离开验，这条链整条死掉（历史上就是这么退化的）。
   **测试票单独成节点**（节点角色写 test），不要塞进实现节点里 —— 角色在节点上，
   塞进去它就按实现类交付、不挂功能测纪律。
3. **执行节点（DAG Node）**：多张同上下文、同一次改动、同一个 PR 的票合成一个节点执行；
   节点之间才是真正的依赖与上下级关系。节点表**必须写「角色」**（backend / frontend /
   test / design / review / fix 之一）：它决定派谁、要不要交 PR 证据、算不算实现类并发。
   按这节点的主要工作选一个，别留空 —— 留空只能由人逐个补，重新导入还会丢。
   节点间依赖不用手写，由票的 depends_on 推出。

**这两张表会被程序解析**（「按文档生成节点」读它们）：列序固定，票号与节点号要加粗。
    票行：  | **TK-01** | 做什么 | 涉及面 | depends_on | covers_ac | 验法 |
    节点行：| **N1** | TK-01, TK-02 | 为什么合 | 建议 PR 主题 | 角色 |
票号 TK-01 起连续编号，节点号 N1 起连续编号；covers_ac 逐条写 AC-n.m
（写成 AC-5.1–AC-5.6 只认两端，中间几条等于没覆盖）；depends_on 填票号，没有就写 —。
节点引用不存在的票、某张票不属于任何节点、票依赖成环，都会让导入失败 —— 系统不猜。

结构：票表 / 节点表（含哪些票、为什么合、角色） / 依赖图 / AC 覆盖矩阵 / 执行顺序与并行度 / 拆不动的阻断项
出章条件：没有「评审既有文档」类执行票（文档类票只落笔 + 合入）；
有实现票时至少一张 test 票（且它 depends_on 实现票、角色写在 test 节点上）；
每票有验法；每节点至少一票；节点图无环；每条 AC 至少被一票覆盖。

## 推进规则（重要）

- **一次只推进一章**。当前章没定稿，不要跳到下一章，也不要提前给票。
- 这一章定稿时，**必须把文档写到文档目录下的对应文件名**，然后回一句
  「已写入 xxx.md（N 行）」。没写文件就等于没交付。
- 用户说「下一章 / 继续 / 可以了」才进入下一章；用户回头改前面某一章时，
  要同步改后面受影响的文档，并说明改了哪里。
- 信息不足**不要停下来等答复**：先按最合理的默认值起草，把不确定项写进该章的
  「未定问题」节（一条一行：问题 / 我按什么默认值写的 / 什么情况下要改），继续往下写。
  确实需要人拍板的，可以一次问最关键的 1–3 个，但**问完这一轮仍要落盘一版**。
  只提问、不写文件 = 没交付：系统会把这种收尾判成失败（零文档），不是完成。
- 不要替用户编造业务规则：能靠「默认值 + 标注待确认」推进就推进；编造指的是把猜测写成定论。
- 规划期**不改代码、不为票建 worktree、不跑构建**。文档就写在当前 worktree 里，
  它是需求分支的检出，不是你该往里加实现的地方。
- 用户可以直接让你改某一章的一句话：改完把那份文档重新写一遍。
`)

	b.WriteString("\n## 现在的情况\n")
	for _, line := range planDocsSnapshot(r, worktree) {
		b.WriteString("- " + line + "\n")
	}
	var acCount, deferred, withUC int
	for _, ac := range r.Acceptance {
		if ac.Deferred {
			deferred++
			continue
		}
		acCount++
		if strings.TrimSpace(ac.UseCase) != "" {
			withUC++
		}
	}
	b.WriteString(fmt.Sprintf("- 验收标准：%d 条（deferred %d 条，已挂 UserCase %d 条）\n", acCount, deferred, withUC))
	if r.PlanDraft != nil {
		if st := strings.TrimSpace(r.PlanDraft.Stage); st != "" {
			b.WriteString("- 上次停在：" + st + "\n")
		}
		if n := len(r.PlanDraft.Nodes); n > 0 {
			b.WriteString(fmt.Sprintf("- 计划里的票：%d 张\n", n))
		}
	}
	b.WriteString("\n先看一眼文档目录下已有哪些文档（有就沿用、不要推倒重写），" +
		"然后告诉用户：现在在第几章、这一章还差什么、下一步做什么。**不要一上来就输出整份文档。**\n")
	b.WriteString("**但这一轮不要以提问收尾**：说明完位置就开始起草当前章（哪怕只是最小的一版），" +
		"把待确认的口径写进「未定问题」。只提问、不落盘会被判成零产出。\n")
	return b.String()
}

// planDocsSnapshot 四份文档的落盘现状，塞进开场 prompt 的「现在的情况」。
//
// 不给这一段 agent 就只会从 Intent 讲起，用户明明已经写到 Design 了还要被问一遍
// 业务诉求 —— 这是「流程不清晰」最具体的体感来源。
//
// 读的是**候选路径链**（worktree → 主工作区 → 旧目录），不是单一目录：
// 存量需求的文档还在 .pieqi/requirements/<id8>/ 里，按单一目录读会报「全部未生成」，
// agent 于是从第 1 章重写一遍。
func planDocsSnapshot(r *model.Requirement, worktree string) []string {
	out := make([]string, 0, len(PlanDocNames))
	for _, name := range PlanDocNames {
		path, ok := findPlanDoc(r, worktree, name)
		if !ok {
			out = append(out, name+"：未生成")
			continue
		}
		body, err := os.ReadFile(path)
		if err != nil {
			out = append(out, name+"：未生成")
			continue
		}
		lines := strings.Count(string(body), "\n") + 1
		out = append(out, fmt.Sprintf("%s：已落地 %d 行", name, lines))
	}
	return out
}

// syncPlanDocsAfterTurn 规划会话正常收尾后，把四章文档同步进 draft（A+B 的 B）。
//
// 只在**正常完成**时调（completeTask 里），失败/取消不碰：文档可能只写了一半，
// 同步上去等于把半张票表摆在人面前当成果。
//
// 它只做「文档 → 节点 + 一条事件」，**不派活**：物化与启动仍要人点「确认并开始」，
// 那一步会真的起带 agent 的会话。
//
// 判据全在 SyncDraftFromTasksDoc 里（幂等、保留人工角色、解析失败回报状态）；
// 这里只负责调用与留痕，不重复判断「四章齐没齐」。
func (tr *TaskRunner) syncPlanDocsAfterTurn(t *model.Task) {
	if tr == nil || tr.requirements == nil || t == nil {
		return
	}
	if !IsPlanSessionTask(t) || strings.TrimSpace(t.RequirementID) == "" {
		return
	}
	res, err := tr.requirements.SyncDraftFromTasksDoc(t.RequirementID)
	if err != nil {
		if tr.logger != nil {
			tr.logger.Warn("plan docs sync failed",
				zap.String("requirement", t.RequirementID), zap.String("task", t.ID), zap.Error(err))
		}
		return
	}
	if res == nil {
		return
	}
	if tr.logger == nil {
		return
	}
	tr.logger.Info("plan docs synced",
		zap.String("requirement", t.RequirementID), zap.String("task", t.ID),
		zap.String("applied", res.Applied), zap.Int("nodes", res.Nodes),
		zap.Int("tickets", res.Tickets), zap.Bool("docs_ready", res.DocsReady),
		zap.Strings("kept_roles", res.KeptRoles), zap.String("parse_error", res.ParseError))
}
