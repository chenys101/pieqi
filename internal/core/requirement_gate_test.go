package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

// ── N1 / TK-02：关单侧不回溯、零 AC 容器不回归（AC-4.3、AC-4.5） ───────────────
//
// 本判据只在拆票 / expand 的结构校验阶段生效；checkMarkDoneGates 不引用它。
// 两例复用 requirement_markdone_gate_test.go 的 gateTestStore / stubGateDoc / gateACs，
// 不另起一套「怎么造 store、怎么读文档」的真相。

// AC-4.3 已确认需求（有已完成实现票、无 test 票、证据不全）走关单校验时，
// 结论与改动前一致：仍是证据比例不足一类错误，不出现拆票负责判据的新错误。
func TestMarkDoneGate_NoRetroOwnershipCheck(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{
		Title: "存量需求", ProjectPath: t.TempDir(),
		Acceptance: gateACs(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 存量已完成实现票；没有任何 test 票。
	if _, err := rs.tasks.Create(&model.Task{
		Source: model.SourceHTTP, Status: model.TaskCompleted,
		RequirementID: req.ID, ProjectPath: req.ProjectPath,
		Role: model.RoleBackend, CoversAC: []string{"AC-1.1", "AC-1.2"},
	}); err != nil {
		t.Fatal(err)
	}
	// 文档不存在 → docACCount=0 → 对称校验不触发，只由证据比例闸决定结论。
	stubGateDoc(t, "", ErrPlanDocNotGenerated)

	_, err = rs.MarkDone(req.ID)
	if err == nil {
		t.Fatal("证据不全的存量需求应被关单闸拒绝")
	}
	if !strings.Contains(err.Error(), "证据比例不足") {
		t.Fatalf("关单结论应仍是证据比例闸，got %q", err.Error())
	}
	if strings.Contains(err.Error(), "test ticket") {
		t.Fatalf("关单侧不该出现拆票负责判据的新错误，got %q", err.Error())
	}
}

// AC-4.5 零 AC 需求的关单结论与改动前一致：文档也没有 AC 时对称校验不拦、
// 证据比例分母为 0 视为通过，关单闸门返回 nil。
func TestMarkDoneGate_ZeroACContainerUnchanged(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{Title: "容器需求", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, "# 容器需求\n\n没有 AC。\n", nil)

	got, err := rs.MarkDone(req.ID)
	if err != nil {
		t.Fatalf("零 AC 容器需求关单结论应与改动前一致（放行）：%v", err)
	}
	if got.Status != model.RequirementDone {
		t.Fatalf("status=%s want done", got.Status)
	}
}
