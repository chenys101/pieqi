package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

// 结构化失败分类优先：沙箱 test 票即便 Error 文本形似真 FAIL，
// failure_class=sandbox_init_failed/sandbox_denied 也不开 Issue（环境问题不是测试结论）。
func TestOnTaskFailed_SandboxFailureClassSkipsIssue(t *testing.T) {
	for _, class := range []string{model.FailureClassSandboxInitFailed, model.FailureClassSandboxDenied} {
		t.Run(class, func(t *testing.T) {
			ts := newTestTaskStore(t)
			rs := NewRequirementStore(ts.Backend())
			rs.SetTaskStore(ts)
			req, err := rs.Create(&model.Requirement{
				Title: "feat", ProjectPath: gitProjectPath(t),
				Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "works", Verifiable: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			testID, err := ts.Create(&model.Task{
				Status: model.TaskFailed, RequirementID: req.ID, Role: model.RoleTest,
				Agent: "codebuddy", Error: "test report: FAIL", CoversAC: []string{"ac1"},
				SandboxMode: model.SandboxModeSandbox, FailureClass: class,
			})
			if err != nil {
				t.Fatal(err)
			}
			failed, _ := ts.Get(testID.ID)
			rs.OnTaskFailed(failed)
			r, _ := rs.Get(req.ID)
			if len(r.Issues) != 0 {
				t.Fatalf("sandbox infra class must not open issue; got %+v", r.Issues)
			}
			if got := len(ts.List()); got != 1 {
				t.Fatalf("must not spawn fix ticket; tasks=%d want 1", got)
			}
		})
	}
}

// 无结构化分类的旧落盘文本（沙箱装配错误码）同样不进自愈链。
func TestOnTaskFailed_SandboxWiringTextSkipsIssue(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title: "feat", ProjectPath: gitProjectPath(t),
		Acceptance: []model.AcceptanceItem{{ID: "ac1", Text: "works", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	testID, err := ts.Create(&model.Task{
		Status: model.TaskFailed, RequirementID: req.ID, Role: model.RoleTest,
		Agent: "codebuddy", CoversAC: []string{"ac1"},
		Error: "sandbox wiring failed [sandbox_doctor_unhealthy]: required probe backend.available status=fail reason=token_probe_failed",
	})
	if err != nil {
		t.Fatal(err)
	}
	failed, _ := ts.Get(testID.ID)
	rs.OnTaskFailed(failed)
	r, _ := rs.Get(req.ID)
	if len(r.Issues) != 0 {
		t.Fatalf("sandbox wiring failure must not open issue; got %+v", r.Issues)
	}
}

// 沙箱执行规则注入：首轮追加、续问/非沙箱不追加。
func TestWithSandboxGuidance(t *testing.T) {
	sb := &model.Task{SandboxMode: model.SandboxModeSandbox}
	plain := &model.Task{}
	got := withSandboxGuidance(sb, "做任务", false)
	if !strings.Contains(got, "run-sandbox.mjs") || !strings.HasPrefix(got, "做任务") {
		t.Fatalf("sandbox first turn must append guidance: %q", got)
	}
	// 跨票 worktree 禁令与 npm install 纪律（2026-12-30 0d926059 扩权事故）。
	if !strings.Contains(got, "其他票的 worktree") || !strings.Contains(got, "npm install") {
		t.Fatalf("guidance must forbid cross-ticket worktree access: %q", got)
	}
	if withSandboxGuidance(sb, "续问", true) != "续问" {
		t.Fatal("resume must not re-inject guidance")
	}
	if withSandboxGuidance(plain, "做任务", false) != "做任务" {
		t.Fatal("non-sandbox must not inject guidance")
	}
	if withSandboxGuidance(nil, "x", false) != "x" {
		t.Fatal("nil task must be safe")
	}
}