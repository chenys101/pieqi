package core

import (
	"context"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// TestPlanStageAdvance 规划会话收尾后：stage 前进、留痕、自动续跑恰好一次；
// 同一份文档二次收尾不再推进、不再续跑（AC-3.1）。
func TestPlanStageAdvance(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	rs := NewRequirementStore(store.Backend())
	tr.requirements = rs

	req, err := rs.Create(&model.Requirement{Title: "plan stage hook", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatalf("create requirement: %v", err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{Stage: model.PlanStageIntent}); err != nil {
		t.Fatalf("save plan draft: %v", err)
	}
	writePlanDoc(t, req, "intent.md", "# Intent\n\n"+"正文\n")

	swapDocValidator(t, func(context.Context, string, string) (*docGateReport, error) {
		return &docGateReport{OK: true}, nil
	})
	var resumed []string
	oldResume := planStageResume
	planStageResume = func(_ *TaskRunner, _ string, prompt string) error {
		resumed = append(resumed, prompt)
		return nil
	}
	t.Cleanup(func() { planStageResume = oldResume })

	task, err := store.Create(&model.Task{
		ID:            "t-plan-stage-hook",
		RequirementID: req.ID,
		Title:         "[plan] 章节推进",
		Prompt:        "p",
		Status:        model.TaskCompleted,
		WorktreePath:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	tr.maybeAdvancePlanStage(task)

	got, _ := rs.Get(req.ID)
	if got.PlanDraft == nil || got.PlanDraft.Stage != model.PlanStageRequirement {
		t.Fatalf("stage=%+v, want requirement", got.PlanDraft)
	}
	if got.PlanDraft.StageDocSHA == "" {
		t.Fatal("推进后应记录 StageDocSHA")
	}
	var advancedEvent bool
	for _, ev := range got.Events {
		if strings.Contains(ev.Text, "plan stage advanced") && strings.Contains(ev.Text, "requirement") {
			advancedEvent = true
			break
		}
	}
	if !advancedEvent {
		t.Fatalf("缺少推进事件：%+v", got.Events)
	}
	if len(resumed) != 1 {
		t.Fatalf("自动续跑 %d 次，want 1；prompts=%v", len(resumed), resumed)
	}
	if !strings.Contains(resumed[0], "Requirement") {
		t.Fatalf("续跑 prompt 应指向下一章 Requirement，got %q", resumed[0])
	}

	// 二次收尾：requirement.md 还没生成 → 不再推进、不再续跑，只记事件。
	tr.maybeAdvancePlanStage(task)
	again, _ := rs.Get(req.ID)
	if again.PlanDraft.Stage != model.PlanStageRequirement {
		t.Fatalf("二次收尾不应再前进，stage=%q", again.PlanDraft.Stage)
	}
	if len(resumed) != 1 {
		t.Fatalf("二次收尾不应续跑，resume=%d", len(resumed))
	}
	var failedEvent bool
	for _, ev := range again.Events {
		if strings.Contains(ev.Text, "plan stage not advanced") {
			failedEvent = true
			break
		}
	}
	if !failedEvent {
		t.Fatalf("未推进时应留事件：%+v", again.Events)
	}

	// 同 SHA 二次收尾：人把 stage 回退到 intent 重写但文档还没改 → 不得再推进/续跑。
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.PlanDraft.Stage = model.PlanStageIntent
		return true // StageDocSHA 保留
	}); err != nil {
		t.Fatal(err)
	}
	tr.maybeAdvancePlanStage(task)
	rolled, _ := rs.Get(req.ID)
	if rolled.PlanDraft.Stage != model.PlanStageIntent {
		t.Fatalf("同 SHA 不应推进，stage=%q", rolled.PlanDraft.Stage)
	}
	if len(resumed) != 1 {
		t.Fatalf("同 SHA 不应续跑，resume=%d", len(resumed))
	}
}

// TestPlanStageHookResumeFailureKeepsTask 续跑失败只记事件，不改任务终态。
func TestPlanStageHookResumeFailureKeepsTask(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	rs := NewRequirementStore(store.Backend())
	tr.requirements = rs

	req, err := rs.Create(&model.Requirement{Title: "plan stage resume fail", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatalf("create requirement: %v", err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{Stage: model.PlanStageIntent}); err != nil {
		t.Fatalf("save plan draft: %v", err)
	}
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")
	swapDocValidator(t, func(context.Context, string, string) (*docGateReport, error) {
		return &docGateReport{OK: true}, nil
	})
	oldResume := planStageResume
	planStageResume = func(*TaskRunner, string, string) error {
		return context.DeadlineExceeded
	}
	t.Cleanup(func() { planStageResume = oldResume })

	task, err := store.Create(&model.Task{
		ID:            "t-plan-stage-resume-fail",
		RequirementID: req.ID,
		Title:         "[plan] 续跑失败",
		Prompt:        "p",
		Status:        model.TaskCompleted,
		WorktreePath:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	tr.maybeAdvancePlanStage(task)

	fresh, _ := store.Get(task.ID)
	if fresh.Status != model.TaskCompleted {
		t.Fatalf("续跑失败不得改任务终态：%s", fresh.Status)
	}
	got, _ := rs.Get(req.ID)
	if got.PlanDraft.Stage != model.PlanStageRequirement {
		t.Fatalf("stage 已推进但续跑失败时应保留新 stage，got %q", got.PlanDraft.Stage)
	}
	var noted bool
	for _, ev := range got.Events {
		if strings.Contains(ev.Text, "auto-resume failed") {
			noted = true
			break
		}
	}
	if !noted {
		t.Fatalf("续跑失败应留事件：%+v", got.Events)
	}
}
