package core

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"
)

// testing 状态机的夹具：与 TK-01 的关单闸夹具同包，复用 stubGateDoc / docWithACs /
// gateACs / newTestTaskRunner，不另起一套「怎么造 store / 怎么读文档」的真相。
//
// 执行票统一用 RoleBackend：OnTaskCompleted 的 IngestAcceptanceResults 与 OnTaskFailed
// 都会早退，测试不碰真实报告文件、不触发 fix/reverify 回流，聚焦阶段刷新本身。

// stageEnv 让 RequirementStore 与 TaskRunner 共享同一个 TaskStore。
func stageEnv(t *testing.T) (*RequirementStore, *TaskStore, *TaskRunner) {
	t.Helper()
	tr, ts, _, _ := newTestTaskRunner(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	tr.SetRequirementStore(rs)
	return rs, ts, tr
}

// stageReq 建需求并置 active（Create 固定写 draft；阶段刷新只认 active/testing）。
func stageReq(t *testing.T, rs *RequirementStore, acs []model.AcceptanceItem) *model.Requirement {
	t.Helper()
	r, err := rs.Create(&model.Requirement{
		Title: "R1 testing", ProjectPath: t.TempDir(), Acceptance: acs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Update(r.ID, func(x *model.Requirement) bool {
		x.Status = model.RequirementActive
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func stageTask(t *testing.T, ts *TaskStore, reqID string, status model.TaskStatus, title string) *model.Task {
	t.Helper()
	tk, err := ts.Create(&model.Task{
		RequirementID: reqID, Status: status, Role: model.RoleBackend,
		Title: title, Prompt: title,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func stageStatus(t *testing.T, rs *RequirementStore, reqID string) model.RequirementStatus {
	t.Helper()
	r, ok := rs.Get(reqID)
	if !ok {
		t.Fatalf("requirement %s not found", reqID)
	}
	return r.Status
}

// hasTestingStatusEvent 事件断言：Type=status 且 Text 含 testing（AC-3.1）。
func hasTestingStatusEvent(r *model.Requirement) bool {
	for _, ev := range r.Events {
		if ev.Type == model.ReqEventStatus && strings.Contains(ev.Text, "testing") {
			return true
		}
	}
	return false
}

// AC-3.1 全部执行票终态且计划有 AC → testing，并写一条含 testing 的状态事件。
// 走 completeTask 终态漏斗（而非直接调 RefreshAcceptanceStage），顺带验漏斗接线。
func TestRequirementEntersTesting(t *testing.T) {
	rs, ts, tr := stageEnv(t)
	req := stageReq(t, rs, gateACs(1))
	tk := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")

	tr.completeTask(tk.ID, "done")

	if got := stageStatus(t, rs, req.ID); got != model.RequirementTesting {
		t.Fatalf("status=%s want testing", got)
	}
	r, _ := rs.Get(req.ID)
	if !hasTestingStatusEvent(r) {
		t.Fatalf("应写一条 Type=status 且 Text 含 testing 的事件，events=%+v", r.Events)
	}
	// 幂等：目标态与当前相同 → 不写事件、不改状态（design §3.2）。
	before := len(r.Events)
	rs.RefreshAcceptanceStage(req.ID)
	after, _ := rs.Get(req.ID)
	if after.Status != model.RequirementTesting || len(after.Events) != before {
		t.Fatalf("幂等失败：status=%s events %d→%d", after.Status, before, len(after.Events))
	}
}

// AC-3.2 仍有 running / planned / waiting_input / pending 票 → 保持 active。
func TestRequirementStaysActiveWithOpenTasks(t *testing.T) {
	for _, open := range []model.TaskStatus{
		model.TaskRunning, model.TaskPlanned, model.TaskWaitingInput, model.TaskPending,
	} {
		t.Run(string(open), func(t *testing.T) {
			rs, ts, tr := stageEnv(t)
			req := stageReq(t, rs, gateACs(1))
			done := stageTask(t, ts, req.ID, model.TaskRunning, "finishing ticket")
			_ = stageTask(t, ts, req.ID, open, "still-open ticket")

			tr.completeTask(done.ID, "done")

			if got := stageStatus(t, rs, req.ID); got != model.RequirementActive {
				t.Fatalf("status=%s want active（仍有 %s 票）", got, open)
			}
			r, _ := rs.Get(req.ID)
			if hasTestingStatusEvent(r) {
				t.Fatal("未全终态不应写 testing 状态事件")
			}
		})
	}
}

// AC-3.3 活跃的 [split] / [ac] meta 票不影响进入 testing（filterOutMetaTasks）。
func TestTestingIgnoresMetaTasks(t *testing.T) {
	rs, ts, tr := stageEnv(t)
	req := stageReq(t, rs, gateACs(1))
	done := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")
	if _, err := ts.Create(&model.Task{
		RequirementID: req.ID, Status: model.TaskRunning,
		Title: "[split] 拆分建议", Prompt: "meta",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Create(&model.Task{
		RequirementID: req.ID, Status: model.TaskPlanned,
		Title: "[ac] 起草验收标准", Prompt: "meta",
	}); err != nil {
		t.Fatal(err)
	}

	tr.completeTask(done.ID, "done")

	if got := stageStatus(t, rs, req.ID); got != model.RequirementTesting {
		t.Fatalf("status=%s want testing（meta 票不参与判定）", got)
	}
}

// AC-3.4 文档 0 条 AC 的容器需求不进 testing；库内 0 条时才读文档，
// 「未生成」与「读失败」两档都按 0 + best-effort 不推进（handoff「Next」）。
func TestContainerSkipsTesting(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"doc not generated", fmt.Errorf("%w: requirement.md", ErrPlanDocNotGenerated)},
		{"doc read error", &fs.PathError{Op: "read", Path: "requirement.md", Err: fs.ErrPermission}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rs, ts, tr := stageEnv(t)
			req := stageReq(t, rs, nil) // 库内 0 条 AC
			stubGateDoc(t, "", c.err)
			tk := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")

			tr.completeTask(tk.ID, "done")

			if got := stageStatus(t, rs, req.ID); got != model.RequirementActive {
				t.Fatalf("status=%s want active（容器需求不进 testing）", got)
			}
			r, _ := rs.Get(req.ID)
			if hasTestingStatusEvent(r) {
				t.Fatal("容器需求不应写 testing 状态事件")
			}
		})
	}
}

// AC-3.5 testing 不进入 CanMarkDone 公式：证据不足时 can_mark_done=false、关单仍被拒。
func TestTestingDoesNotBypassCanMarkDone(t *testing.T) {
	rs, _, _ := stageEnv(t)
	req := stageReq(t, rs, gateACs(1)) // 1 条 AC、无证据
	if _, err := rs.Update(req.ID, func(x *model.Requirement) bool {
		x.Status = model.RequirementTesting
		return true
	}); err != nil {
		t.Fatal(err)
	}
	r, _ := rs.Get(req.ID)
	outcome := DeriveRequirementOutcome(r, nil)
	if outcome.CanMarkDone {
		t.Fatal("testing 且证据不足时 can_mark_done 应为 false")
	}
	// 同一份数据换成 active 也应为 false：testing 没有被特殊放行。
	active := *r
	active.Status = model.RequirementActive
	if DeriveRequirementOutcome(&active, nil).CanMarkDone {
		t.Fatal("active 同数据也应 false（testing 不得成为旁路）")
	}

	stubGateDoc(t, docWithACs(1), nil)
	got, err := rs.MarkDone(req.ID)
	lastError := ""
	if err != nil {
		lastError = err.Error()
	}
	if lastError == "" || got != nil {
		t.Fatalf("证据不足时关单应被拒：got=%+v err=%q", got, lastError)
	}
	if !strings.Contains(lastError, "证据比例不足") {
		t.Fatalf("应由证据比例闸拒绝，got %q", lastError)
	}
	if s := stageStatus(t, rs, req.ID); s != model.RequirementTesting {
		t.Fatalf("关单被拒不应改状态，status=%s", s)
	}
}

// AC-3.6 testing 下新开 Issue 或新票入图 → 回退 active。
func TestTestingRevertsOnNewWork(t *testing.T) {
	t.Run("open issue", func(t *testing.T) {
		rs, ts, tr := stageEnv(t)
		req := stageReq(t, rs, gateACs(1))
		tk := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")
		tr.completeTask(tk.ID, "done")
		if got := stageStatus(t, rs, req.ID); got != model.RequirementTesting {
			t.Fatalf("前置：status=%s want testing", got)
		}

		res, err := rs.OpenIssue(req.ID, model.Issue{Title: "新缺陷", Severity: model.SeverityMajor})
		if err != nil {
			t.Fatalf("testing 下应允许开 Issue：%v", err)
		}
		if res.Requirement.Status != model.RequirementActive {
			t.Fatalf("status=%s want active", res.Requirement.Status)
		}
	})

	t.Run("promote", func(t *testing.T) {
		rs, ts, tr := stageEnv(t)
		req := stageReq(t, rs, gateACs(1))
		tk := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")
		tr.completeTask(tk.ID, "done")
		if got := stageStatus(t, rs, req.ID); got != model.RequirementTesting {
			t.Fatalf("前置：status=%s want testing", got)
		}

		orphan, err := ts.Create(&model.Task{
			Status: model.TaskPending, Role: model.RoleBackend, Title: "orphan", Prompt: "orphan",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rs.Promote(req.ID, orphan.ID); err != nil {
			t.Fatal(err)
		}
		if got := stageStatus(t, rs, req.ID); got != model.RequirementActive {
			t.Fatalf("status=%s want active", got)
		}
	})
}

// 漏斗接线补强：failTask / forceFailTask 都要刷新，Cancel 不刷新（design §3.2 / §6）。
func TestTestingStageFunnels(t *testing.T) {
	for _, name := range []string{"failTask", "forceFailTask"} {
		t.Run(name, func(t *testing.T) {
			rs, ts, tr := stageEnv(t)
			req := stageReq(t, rs, gateACs(1))
			tk := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")

			if name == "failTask" {
				tr.failTask(tk.ID, "boom")
			} else {
				tr.forceFailTask(tk.ID, "boom")
			}

			if got := stageStatus(t, rs, req.ID); got != model.RequirementTesting {
				t.Fatalf("status=%s want testing（%s 应刷新阶段）", got, name)
			}
		})
	}

	t.Run("cancel does not advance", func(t *testing.T) {
		rs, ts, tr := stageEnv(t)
		req := stageReq(t, rs, gateACs(1))
		tk := stageTask(t, ts, req.ID, model.TaskRunning, "exec ticket")

		if err := tr.Cancel(tk.ID); err != nil {
			t.Fatal(err)
		}
		if got := stageStatus(t, rs, req.ID); got != model.RequirementActive {
			t.Fatalf("status=%s want active（Cancel 不触发阶段推进）", got)
		}
	})
}

// design §3.4 #3：testing 不是终态，指标停表口径不得把它算进 done/cancelled。
// 加断言锁住，避免后来有人「顺手」把 testing 补进终态集合而低估交付时长。
func TestTestingNotTerminalForMetrics(t *testing.T) {
	base := time.Now().Add(-time.Hour)
	testingReq := &model.Requirement{ID: "r", Status: model.RequirementTesting, CreatedAt: base, UpdatedAt: base}
	doneReq := &model.Requirement{ID: "r", Status: model.RequirementDone, CreatedAt: base, UpdatedAt: base}

	if got := DeriveRequirementMetrics(testingReq, nil).DurationSec; got <= 0 {
		t.Fatalf("testing 仍在周期内，DurationSec 应为正，got %d", got)
	}
	if got := DeriveRequirementMetrics(doneReq, nil).DurationSec; got != 0 {
		t.Fatalf("done 应以 UpdatedAt 停表，DurationSec 应为 0，got %d", got)
	}
}
