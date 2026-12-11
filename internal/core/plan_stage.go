package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/workflow"

	"go.uber.org/zap"
)

// 章节推进（SSDD 四章）：会话收尾 → 校验当前章 → 通过则前进一格 + 自动续跑一轮。
//
// 判据边界（design.md §6.2）：
//   - 文档结构不合格（exit 1）→ 停；
//   - 校验器不可用（node 缺失 / 超时 / 非 JSON / 文档未生成）→ **也停**（fail-closed）。
// 与拆票闸门的 fail-open 相反。这里停住只损失一次自动 turn，放过去则会让错误级联。

// defaultPlanStageSequence 流程包没有 plan 组时的回落序列。
//
// 自定义包可能只配了执行段（如 s0-single），章节推进仍按四章走；
// 序列本身仍优先从 workflow 的 ui_steps 读（AC-3.3）。
var defaultPlanStageSequence = []string{
	model.PlanStageIntent,
	model.PlanStageRequirement,
	model.PlanStageDesign,
	model.PlanStageSplit,
}

// planStageDocNames stage → 四章文档名。只认内置 stage id；
// 自定义包的 stage id 没有对应文档时拒绝推进（不猜文件名）。
var planStageDocNames = map[string]string{
	model.PlanStageIntent:      "intent.md",
	model.PlanStageRequirement: "requirement.md",
	model.PlanStageDesign:      "design.md",
	model.PlanStageSplit:       "tasks.md",
}

// 章节推进的结构校验入口。
//
// 调用 + 解析 + 三态都在适配层（doc_validate.go 的 docValidator.check），这里只保留
// 章节推进自己的口径：拿不到报告就报错、停在原章（fail-closed）。故障策略属于调用方，
// 不随适配层合并而合并 —— 节点完成侧对同一个 fault 是 fail-open。
//
// 退出码语义（design.md §6.1）：
//   0 结构全过（warn 可有）→ 推进
//   1 结构不合格（violations）→ 不推进
//   2 无法校验（用法错 / 文件不存在 / node 异常 / 超时）→ 不推进

// docGateTimeout 单次结构校验上限。变量而非常量：超时路径要有单测。
var docGateTimeout = 5 * time.Second

// docValidatorFn 跑一次结构校验；测试注入故障（node 缺失 / 超时 / 非 JSON）。
//
// 生产实现是 runDocValidator；这里做成变量是为了让 fail-closed 的四个子例
// （AC-3.2）不依赖真实 node 与墙钟超时。
type docValidatorFn func(ctx context.Context, projectPath, docPath string) (*docGateReport, error)

// planStageRunValidator 章节推进实际调用的校验入口；测试可替换后恢复。
var planStageRunValidator docValidatorFn = runDocValidator

// runDocValidator 走唯一适配层，按章节推进的口径把结果转成 (report, error)。
//
// 返回：
//   - (report, nil)：脚本跑通（exit 0 或 1）。report.OK 区分结构通过与否。
//   - (nil, err)：**校验器不可用**（命令缺失 / 起不来 / 超时 / 非 JSON / exit 2）。
//     调用方必须 fail-closed（停在原章），不得当成「通过」。
func runDocValidator(ctx context.Context, projectPath, docPath string) (*docGateReport, error) {
	projectPath = strings.TrimSpace(projectPath)
	docPath = strings.TrimSpace(docPath)
	if projectPath == "" {
		return nil, fmt.Errorf("doc validator: project path empty")
	}
	if docPath == "" {
		return nil, fmt.Errorf("doc validator: doc path empty")
	}

	res := docValidator{workDir: projectPath, timeout: docGateTimeout}.check(ctx, []string{docPath})
	// 有报告就交给调用方判 OK：退出码 0 但 ok=false 的畸形报告也按「未通过」处理，
	// 与合并前的文案保持一致。
	if res.Report != nil {
		return res.Report, nil
	}
	if res.Err != nil {
		return nil, res.Err
	}
	return nil, fmt.Errorf("doc validator: exit 1 but output is not JSON")
}

// planStageAdvance 一次推进的事实（Advanced=false 时 Next 为空）。
type planStageAdvance struct {
	From     string
	Next     string
	Advanced bool
	DocSHA   string
}

// StageDocSHA 文档内容 → SHA-256 十六进制（幂等判据）。
func StageDocSHA(doc string) string {
	sum := sha256.Sum256([]byte(doc))
	return hex.EncodeToString(sum[:])
}

// planStagesFromPack 取流程包 ui_steps 里 group=plan 的步骤 id（保持顺序、去重）。
func planStagesFromPack(p *workflow.Pack) []string {
	if p == nil {
		return nil
	}
	var out []string
	seen := make(map[string]bool, len(p.UISteps))
	for _, st := range p.UISteps {
		if !strings.EqualFold(strings.TrimSpace(st.Group), "plan") {
			continue
		}
		id := strings.TrimSpace(st.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// planStageSequence 该需求的 stage 序列：workflow 包的 plan 组优先，缺省回落四章。
func (s *RequirementStore) planStageSequence(r *model.Requirement) []string {
	if s != nil {
		if p, err := s.PackFor(r); err == nil {
			if seq := planStagesFromPack(p); len(seq) > 0 {
				return seq
			}
		}
	}
	return append([]string(nil), defaultPlanStageSequence...)
}

// planStageDocName 当前章对应的文档名。
func planStageDocName(stage string) string {
	return planStageDocNames[strings.TrimSpace(stage)]
}

func stageIndex(seq []string, stage string) int {
	for i, s := range seq {
		if s == stage {
			return i
		}
	}
	return -1
}

func nextStageLabel(next string) string {
	if next == "" {
		return "无（已到最后一章）"
	}
	return next
}

// advancePlanStage 校验当前章并前进一格（不指定目标）。
func (s *RequirementStore) advancePlanStage(requirementID string) (*planStageAdvance, error) {
	return s.advancePlanStageTo(requirementID, "")
}

// advancePlanStageTo 校验当前章并推进。
//
// target 为空 = 推进到序列中的下一章；非空 = 必须恰好是下一章，否则拒绝越级（AC-3.3）。
// 只有结构校验 exit 0 才写库；任何失败都不改 stage（AC-3.2）。
// 文档 SHA 与 PlanDraft.StageDocSHA 相同 → 同一份文档已处理过，直接 no-op（幂等）。
func (s *RequirementStore) advancePlanStageTo(requirementID, target string) (*planStageAdvance, error) {
	if s == nil {
		return nil, fmt.Errorf("requirement store not wired")
	}
	r, ok := s.Get(requirementID)
	if !ok || r == nil {
		return nil, fmt.Errorf("requirement not found: %s", requirementID)
	}

	stage := model.PlanStageIntent
	prevSHA := ""
	if r.PlanDraft != nil {
		if st := strings.TrimSpace(r.PlanDraft.Stage); st != "" {
			stage = st
		}
		prevSHA = strings.TrimSpace(r.PlanDraft.StageDocSHA)
	}

	seq := s.planStageSequence(r)
	idx := stageIndex(seq, stage)
	if idx < 0 {
		return nil, fmt.Errorf("plan stage %q 不在 workflow 序列 %s 中（拒绝越级/未知阶段）",
			stage, strings.Join(seq, ">"))
	}
	docName := planStageDocName(stage)
	if docName == "" {
		return nil, fmt.Errorf("plan stage %q 没有对应的四章文档，拒绝推进", stage)
	}

	next := ""
	if idx+1 < len(seq) {
		next = seq[idx+1]
	}
	target = strings.TrimSpace(target)
	if target != "" && target != next {
		return nil, fmt.Errorf("拒绝越级推进：当前 %s，下一章只能是 %s，收到 %s",
			stage, nextStageLabel(next), target)
	}

	doc, err := s.ReadPlanDoc(requirementID, docName)
	if err != nil {
		return nil, fmt.Errorf("plan stage %s: 当前章文档不可读（%s）：%w", stage, docName, err)
	}
	sum := StageDocSHA(doc)
	if prevSHA != "" && prevSHA == sum {
		// 同一份文档再次收尾：不重复校验、不重复推进、不记事件。
		return &planStageAdvance{From: stage, DocSHA: sum}, nil
	}

	docPath, found := findPlanDoc(r, s.planDocBase(r), docName)
	if !found {
		return nil, fmt.Errorf("plan stage %s: 文档路径不可定位（%s）", stage, docName)
	}
	rep, verr := planStageRunValidator(context.Background(), r.ProjectPath, docPath)
	if verr != nil {
		return nil, fmt.Errorf("plan stage %s: 结构校验器不可用（fail-closed）：%w", stage, verr)
	}
	if rep == nil || !rep.OK {
		return nil, fmt.Errorf("plan stage %s: 结构校验未通过（fail-closed）：%s",
			stage, docGateViolationSummary(rep))
	}

	advanced := next != ""
	now := time.Now()
	var wrote bool
	if _, uerr := s.Update(requirementID, func(req *model.Requirement) bool {
		if req.PlanDraft == nil {
			req.PlanDraft = &model.PlanDraft{RequirementID: requirementID, Stage: stage}
		}
		cur := strings.TrimSpace(req.PlanDraft.Stage)
		if cur == "" {
			cur = model.PlanStageIntent
		}
		if cur != stage {
			// 并发下别人已推进/回退：本次作废，别把 SHA 盖到新 stage 上。
			return false
		}
		if advanced {
			req.PlanDraft.Stage = next
		}
		req.PlanDraft.StageDocSHA = sum
		req.PlanDraft.UpdatedAt = now
		if advanced {
			appendReqEvent(req, model.ReqEventPlan,
				fmt.Sprintf("plan stage advanced: %s → %s", stage, next), "", now)
		}
		wrote = true
		return true
	}); uerr != nil {
		return nil, uerr
	}
	if !wrote {
		return nil, fmt.Errorf("plan stage %s 已被并发改写，跳过本次推进", stage)
	}
	return &planStageAdvance{From: stage, Next: next, Advanced: advanced, DocSHA: sum}, nil
}

// planStageResume 自动续跑的执行入口（测试注入点）。nil = 走 ResumeRich
// （与「打开主会话」同一条路径）；测试替换它即可断言调用次数，不必起真实会话。
//
// 不在包级初始化表达式里赋默认值：默认实现引用 ResumeRich → completeAfterTurn →
// maybeAdvancePlanStage，会形成初始化环（Go 的 init cycle 按函数引用算）。
var planStageResume func(tr *TaskRunner, taskID, prompt string) error

func defaultPlanStageResume(tr *TaskRunner, taskID, prompt string) error {
	return tr.ResumeRich(taskID, prompt, "", nil)
}

// notePlanStageEvent 记一条需求事件（推进失败 / 续跑失败）。
//
// 只留痕，不改任务终态：章节推进失败是「这一章没过去」，不是「这轮会话没跑完」。
func (s *RequirementStore) notePlanStageEvent(requirementID, text string) {
	if s == nil || strings.TrimSpace(requirementID) == "" {
		return
	}
	_, _ = s.Update(requirementID, func(r *model.Requirement) bool {
		appendReqEvent(r, model.ReqEventPlan, text, "", time.Now())
		return true
	})
}

// maybeAdvancePlanStage 规划会话正常收尾后的章节推进钩子。
//
// 只在规划会话（[plan]）且正常 completed 后调用。顺序：
//  1. 校验当前章并推进 stage（成功时 advancePlanStage 自己记一条事件）；
//  2. 有下一章 → 用 PlanContinuePrompt + ResumeRich 自动续跑一轮；
//  3. 任何失败只记事件，不把任务改成 failed、不改终态。
//
// 「一条会话贯穿四章」：续跑必须是续问，不是重建任务（见 PlanContinuePrompt 注释）。
func (tr *TaskRunner) maybeAdvancePlanStage(t *model.Task) {
	if tr == nil || tr.requirements == nil || t == nil {
		return
	}
	if !IsPlanSessionTask(t) || strings.TrimSpace(t.RequirementID) == "" {
		return
	}
	res, err := tr.requirements.advancePlanStage(t.RequirementID)
	if err != nil {
		tr.requirements.notePlanStageEvent(t.RequirementID, "plan stage not advanced: "+err.Error())
		if tr.logger != nil {
			tr.logger.Warn("plan stage not advanced",
				zap.String("requirement", t.RequirementID), zap.String("task", t.ID), zap.Error(err))
		}
		return
	}
	if res == nil || !res.Advanced || strings.TrimSpace(res.Next) == "" {
		return
	}

	prompt, perr := tr.requirements.PlanContinuePrompt(t.RequirementID)
	if perr != nil {
		tr.requirements.notePlanStageEvent(t.RequirementID,
			fmt.Sprintf("plan stage advanced to %s but continue prompt failed: %v", res.Next, perr))
		return
	}
	resume := planStageResume
	if resume == nil {
		resume = defaultPlanStageResume
	}
	if rerr := resume(tr, t.ID, prompt); rerr != nil {
		tr.requirements.notePlanStageEvent(t.RequirementID,
			fmt.Sprintf("plan stage advanced to %s but auto-resume failed: %v", res.Next, rerr))
		if tr.logger != nil {
			tr.logger.Warn("plan stage auto-resume failed",
				zap.String("requirement", t.RequirementID), zap.String("task", t.ID), zap.Error(rerr))
		}
	}
}
