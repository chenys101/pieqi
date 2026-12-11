package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/workflow"
)

// newPlanStageTestStore 建一个需求 + 初始 intent 草稿（落在临时 git 仓库里）。
func newPlanStageTestStore(t *testing.T) (*RequirementStore, *model.Requirement) {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "plan stage", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatalf("create requirement: %v", err)
	}
	if _, err := rs.SavePlanDraft(req.ID, &model.PlanDraft{Stage: model.PlanStageIntent}); err != nil {
		t.Fatalf("save plan draft: %v", err)
	}
	return rs, req
}

// swapDocValidator 临时替换章节推进的校验入口，测试结束恢复。
func swapDocValidator(t *testing.T, fn docValidatorFn) {
	t.Helper()
	old := planStageRunValidator
	planStageRunValidator = fn
	t.Cleanup(func() { planStageRunValidator = old })
}

// TestPlanStageSequence 序列严格取自 workflow 的 plan 组；没有 plan 组回落四章（AC-3.3）。
func TestPlanStageSequence(t *testing.T) {
	pack := &workflow.Pack{UISteps: []workflow.UIStep{
		{ID: "intent", Group: "plan"},
		{ID: "requirement", Group: "plan"},
		{ID: "design", Group: "plan"},
		{ID: "split", Group: "plan"},
		{ID: "implement", Group: "exec"},
		{ID: "verify", Group: "exec"},
	}}
	if got := strings.Join(planStagesFromPack(pack), ">"); got != "intent>requirement>design>split" {
		t.Fatalf("plan 组序列 = %q，want intent>requirement>design>split", got)
	}

	// 只有执行段的包（如 s0-single）不产生 plan 序列，调用方回落四章。
	execOnly := &workflow.Pack{UISteps: []workflow.UIStep{{ID: "implement", Group: "exec"}}}
	if got := planStagesFromPack(execOnly); len(got) != 0 {
		t.Fatalf("无 plan 组应返回空，got %v", got)
	}

	// RequirementStore 在 registry 未接线时应回落默认四章。
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	seq := rs.planStageSequence(&model.Requirement{})
	if got := strings.Join(seq, ">"); got != "intent>requirement>design>split" {
		t.Fatalf("默认序列 = %q", got)
	}
}

// TestPlanStageNoSkip 越级推进被拒绝，stage 不动（AC-3.3）。
func TestPlanStageNoSkip(t *testing.T) {
	rs, req := newPlanStageTestStore(t)
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")

	if _, err := rs.advancePlanStageTo(req.ID, model.PlanStageDesign); err == nil {
		t.Fatal("从 intent 直接跳 design 应被拒绝")
	} else if !strings.Contains(err.Error(), "越级") {
		t.Fatalf("错误信息应点名越级，got %v", err)
	}

	got, _ := rs.Get(req.ID)
	if got.PlanDraft == nil || got.PlanDraft.Stage != model.PlanStageIntent {
		t.Fatalf("越级被拒后 stage 应保持 intent，got %+v", got.PlanDraft)
	}
}

// TestPlanStageFailClosed 校验器故障 / 文档未生成 → stage 保持原值且 err 非空（AC-3.2）。
func TestPlanStageFailClosed(t *testing.T) {
	cases := []struct {
		name      string
		writeDoc  bool
		validator docValidatorFn
	}{
		{
			name:     "node missing",
			writeDoc: true,
			validator: func(context.Context, string, string) (*docGateReport, error) {
				return nil, errors.New("doc validator: node not found in PATH")
			},
		},
		{
			name:     "timeout",
			writeDoc: true,
			validator: func(context.Context, string, string) (*docGateReport, error) {
				return nil, context.DeadlineExceeded
			},
		},
		{
			name:     "output not json",
			writeDoc: true,
			validator: func(context.Context, string, string) (*docGateReport, error) {
				return nil, errors.New("doc validator output is not JSON")
			},
		},
		{
			name:     "doc not generated",
			writeDoc: false,
			validator: func(context.Context, string, string) (*docGateReport, error) {
				return &docGateReport{OK: true}, nil
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs, req := newPlanStageTestStore(t)
			if tc.writeDoc {
				writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")
			}
			swapDocValidator(t, tc.validator)

			res, err := rs.advancePlanStage(req.ID)
			if err == nil {
				t.Fatalf("故障子例 %q 应返回错误，got res=%+v", tc.name, res)
			}
			if strings.TrimSpace(err.Error()) == "" {
				t.Fatalf("故障子例 %q 的错误信息不能为空", tc.name)
			}
			got, _ := rs.Get(req.ID)
			if got.PlanDraft == nil || got.PlanDraft.Stage != model.PlanStageIntent {
				t.Fatalf("故障子例 %q 后 stage 应保持 intent，got %+v", tc.name, got.PlanDraft)
			}
			if got.PlanDraft != nil && got.PlanDraft.StageDocSHA != "" {
				t.Fatalf("故障子例 %q 不应写入 SHA，got %q", tc.name, got.PlanDraft.StageDocSHA)
			}
		})
	}
}

// 适配层真实故障（命令起不来）→ 章节推进 fail-closed：不推进、返回错误。
// 与 TestPlanStageFailClosed 互补：那条注入 planStageRunValidator，这条走真实
// 适配层（exec 边界起不来），确认合并适配层后章节推进的故障口径没被改成 fail-open。
func TestPlanStageFailClosedViaAdapter(t *testing.T) {
	t.Setenv(docValidatorCmdEnv, "pieqi-doc-validator-definitely-not-installed")
	rs, req := newPlanStageTestStore(t)
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")

	_, err := rs.advancePlanStage(req.ID)
	if err == nil || !strings.Contains(err.Error(), "fail-closed") {
		t.Fatalf("适配层故障应 fail-closed，got %v", err)
	}
	got, _ := rs.Get(req.ID)
	if got.PlanDraft == nil || got.PlanDraft.Stage != model.PlanStageIntent {
		t.Fatalf("stage 应保持 intent，got %+v", got.PlanDraft)
	}
}

// TestPlanStageCoreAdvance 校验通过才推进；同一份文档（SHA 未变）不重复处理。
func TestPlanStageCoreAdvance(t *testing.T) {
	rs, req := newPlanStageTestStore(t)
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")
	var calls int
	swapDocValidator(t, func(context.Context, string, string) (*docGateReport, error) {
		calls++
		return &docGateReport{OK: true}, nil
	})

	res, err := rs.advancePlanStage(req.ID)
	if err != nil {
		t.Fatalf("advance: %v", err)
	}
	if !res.Advanced || res.Next != model.PlanStageRequirement {
		t.Fatalf("应推进到 requirement，got %+v", res)
	}
	got, _ := rs.Get(req.ID)
	if got.PlanDraft.Stage != model.PlanStageRequirement {
		t.Fatalf("stage=%q", got.PlanDraft.Stage)
	}
	if got.PlanDraft.StageDocSHA != StageDocSHA("# Intent\n\n正文\n") {
		t.Fatalf("StageDocSHA 未记录：%q", got.PlanDraft.StageDocSHA)
	}
	if calls != 1 {
		t.Fatalf("校验调用 %d 次，want 1", calls)
	}

	// 最后一章：校验通过但无下一章；第二次同一份文档不再调用校验器。
	writePlanDoc(t, req, "tasks.md", "# Tasks\n\n正文\n")
	if _, err := rs.Update(req.ID, func(r *model.Requirement) bool {
		r.PlanDraft.Stage = model.PlanStageSplit
		r.PlanDraft.StageDocSHA = ""
		return true
	}); err != nil {
		t.Fatal(err)
	}
	last, err := rs.advancePlanStage(req.ID)
	if err != nil {
		t.Fatalf("last stage advance: %v", err)
	}
	if last.Advanced || last.Next != "" {
		t.Fatalf("最后一章不应再前进：%+v", last)
	}
	calls = 0
	if _, err := rs.advancePlanStage(req.ID); err != nil {
		t.Fatalf("same sha advance: %v", err)
	}
	if calls != 0 {
		t.Fatalf("同 SHA 二次收尾不应再跑校验器，calls=%d", calls)
	}
}

// TestPlanStageStructureFail 结构不合格（exit 1）同样停在原章。
func TestPlanStageStructureFail(t *testing.T) {
	rs, req := newPlanStageTestStore(t)
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")
	swapDocValidator(t, func(context.Context, string, string) (*docGateReport, error) {
		return &docGateReport{
			OK: false,
			Violations: []docGateViolation{
				{Rule: "min_size", Line: 1, Message: "too short"},
			},
		}, nil
	})

	_, err := rs.advancePlanStage(req.ID)
	if err == nil || !strings.Contains(err.Error(), "min_size") {
		t.Fatalf("应报结构不合格并点名规则，got %v", err)
	}
	got, _ := rs.Get(req.ID)
	if got.PlanDraft.Stage != model.PlanStageIntent {
		t.Fatalf("stage=%q, want intent", got.PlanDraft.Stage)
	}
}

// TestRunDocValidator_Smoke 真实 node + 真实脚本：合格稿 exit 0，短稿 exit 1。
//
// 故障注入的四个子例走的是 planStageRunValidator 注入点；这条测试守住
// 「runDocValidator 的参数与 JSON 形状确实对得上结构校验脚本」。
// 环境缺 node / 脚本时 skip，不让本地没装 node 的机器误红。
func TestRunDocValidator_Smoke(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(acGateScriptPath))); err != nil || st.IsDir() {
		t.Skip(acGateScriptPath + " not found")
	}

	dir := t.TempDir()
	good := filepath.Join(dir, "doc.md")
	var b strings.Builder
	for i := 0; i < 25; i++ {
		b.WriteString("这是一行用于满足最小体积阈值的正文内容，确保整份文档超过一千字节。\n")
	}
	if err := os.WriteFile(good, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := runDocValidator(context.Background(), root, good)
	if err != nil {
		t.Fatalf("合格稿应能校验：%v", err)
	}
	if rep == nil || !rep.OK || len(rep.Violations) != 0 {
		t.Fatalf("合格稿应 ok：%+v", rep)
	}

	bad := filepath.Join(dir, "tiny.md")
	if err := os.WriteFile(bad, []byte("# tiny\n\n正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err = runDocValidator(context.Background(), root, bad)
	if err != nil {
		t.Fatalf("退出码 1 是结构结论，不应该变成校验器故障：%v", err)
	}
	if rep == nil || rep.OK {
		t.Fatalf("短稿应不合格：%+v", rep)
	}
	var minSize bool
	for _, v := range rep.Violations {
		if v.Rule == "min_size" {
			minSize = true
		}
	}
	if !minSize {
		t.Fatalf("短稿应命中 min_size：%+v", rep.Violations)
	}
}
