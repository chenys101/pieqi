package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestAppendDeliveryDoD_ImplementAndTest(t *testing.T) {
	be := AppendDeliveryDoD(model.RoleBackend, "做后端")
	if !strings.Contains(be, "仅单元") && !strings.Contains(be, "单元/组件") {
		t.Fatalf("backend DoD missing unit-test rule: %s", be)
	}
	if !strings.Contains(be, "禁止起被测服务") {
		t.Fatalf("implement DoD should ban SUT service generically: %s", be)
	}
	te := AppendDeliveryDoD(model.RoleTest, "做功能测")
	if !strings.Contains(te, "隔离") || !strings.Contains(te, "需求分支") {
		t.Fatalf("test DoD missing isolation/branch: %s", te)
	}
	if !strings.Contains(te, "该项目自己的隔离运行环境") {
		t.Fatalf("test DoD should require project-owned isolation: %s", te)
	}
	// D1：test/review 票必须交报告结论表（→ SQLite EvidenceRef），只写标题不算证据。
	if !strings.Contains(te, "| AC-2.1 | PASS |") || !strings.Contains(te, "SQLite") {
		t.Fatalf("test DoD must require report-table → SQLite evidence contract: %s", te)
	}
	if strings.Contains(te, "acceptance.json") {
		t.Fatalf("test DoD must not mention acceptance.json: %s", te)
	}
	if !strings.Contains(te, "标题式结论") {
		t.Fatalf("test DoD must warn heading-style verdicts are unparseable: %s", te)
	}
	rev := AppendDeliveryDoD(model.RoleReview, "做评审")
	if !strings.Contains(rev, "| AC-1.1 | PASS |") || !strings.Contains(rev, "SQLite") {
		t.Fatalf("review DoD must require report-table → SQLite too: %s", rev)
	}
	if strings.Contains(rev, "acceptance.json") {
		t.Fatalf("review DoD must not mention acceptance.json: %s", rev)
	}
	// DoD 不得写死编排层项目术语（PIEQI_HOME / :3000 / ~/.pieqi）。
	for _, banned := range []string{"PIEQI_HOME", "PIEQI_SERVER_PORT", ":3000", "~/.pieqi", "若本仓库即 pieqi"} {
		if strings.Contains(te, banned) || strings.Contains(be, banned) {
			t.Fatalf("DoD must not contain project-specific %q: implement=%q test=%q", banned, be, te)
		}
	}
	// 幂等（新标记）
	again := AppendDeliveryDoD(model.RoleBackend, be)
	if again != be {
		t.Fatal("AppendDeliveryDoD should be idempotent")
	}
	// 幂等（旧标记）
	legacy := "旧票\n\n## pieqi 交付纪律（test 票 · 必须遵守）\n旧文案"
	if got := AppendDeliveryDoD(model.RoleTest, legacy); got != legacy {
		t.Fatalf("legacy marker should skip re-inject: %q", got)
	}
	legacyEN := "old\n\n## pieqi delivery (test)\nold copy"
	if got := AppendDeliveryDoD(model.RoleTest, legacyEN); got != legacyEN {
		t.Fatalf("legacy EN marker should skip re-inject: %q", got)
	}
	design := AppendDeliveryDoD(model.RoleDesign, "只设计")
	if design != "只设计" {
		t.Fatalf("design should not append DoD: %q", design)
	}
}

func TestCheckTestDependsOn(t *testing.T) {
	err := checkTestDependsOn([]model.ProposedTaskNode{
		{TempID: "be", Role: model.RoleBackend, Prompt: "x"},
		{TempID: "te", Role: model.RoleTest, Prompt: "y"},
	})
	if err == nil {
		t.Fatal("expected error for test without depends_on")
	}
	err = checkTestDependsOn([]model.ProposedTaskNode{
		{TempID: "be", Role: model.RoleBackend, Prompt: "x"},
		{TempID: "te", Role: model.RoleTest, Prompt: "y", DependsOn: []string{"be"}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConfirmReplace_NeedsForceWhenProgressed(t *testing.T) {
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
	first, err := rs.Confirm(req.ID, []model.ProposedTaskNode{
		{TempID: "old", Prompt: "old", Role: model.RoleTest, CoversAC: []string{"ac1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.Tasks[0].Prompt, "交付纪律") {
		t.Fatalf("confirm should inject DoD: %s", first.Tasks[0].Prompt)
	}
	// 推进到 completed
	if _, err := ts.Update(first.Tasks[0].ID, func(tk *model.Task) bool {
		tk.Status = model.TaskCompleted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !rs.HasProgressedWork(req.ID) {
		t.Fatal("expected progressed work")
	}
	_, err = rs.ConfirmReplace(req.ID, []model.ProposedTaskNode{
		{TempID: "n", Prompt: "new", CoversAC: []string{"ac1"}},
	}, false)
	if err == nil {
		t.Fatal("expected replace without force to fail")
	}
	out, err := rs.ConfirmReplace(req.ID, []model.ProposedTaskNode{
		{TempID: "n", Prompt: "new", Role: model.RoleTest, CoversAC: []string{"ac1"}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Abandoned < 1 {
		t.Fatalf("abandoned=%d", out.Abandoned)
	}
}

// 回归：agent 会话根本没起来（未登录/网络超时）不是测试结论，不能开 blocker Issue。
// 否则 fix→reverify→再次起不来→又开 Issue 无限空转（2026-11-30 需求 5afc8691）。
func TestOnTaskFailed_InfraFailureSkipsIssue(t *testing.T) {
	for _, errMsg := range []string{
		"agent open: agent: primary new session: Cursor 未登录：请本机执行 agent login，或设置 CURSOR_API_KEY",
		"agent open: agent: primary new session: Cursor 连接失败（网络不可达/超时）",
		"create worktree: access denied",
		// 2026-12-11 实测：配额耗尽被当成测试结论，18 条 AC 全红 + 派了 fix 票 ee7c0763。
		"agent run: acp: prompt: code -32003: Quota exceeded: 429 您的使用量已超出频率限制，将在 2026-12-11 17:48:07 UTC+8 重置，您也可以切换其他模型继续使用。",
		// 无 agent run: 前缀、只有正文标记的鉴权失败也要拦住。
		"acp: prompt: unauthorized: invalid api key",
		"session start failed: not logged in",
		"prompt rejected: context length exceeded (max_tokens)",
	} {
		t.Run(errMsg[:20], func(t *testing.T) {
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
				Agent: "cursor", Error: errMsg, CoversAC: []string{"ac1"},
			})
			if err != nil {
				t.Fatal(err)
			}
			failed, _ := ts.Get(testID.ID)

			rs.OnTaskFailed(failed)
			r, _ := rs.Get(req.ID)
			if len(r.Issues) != 0 {
				t.Fatalf("infra failure must not open issue; got %d: %+v", len(r.Issues), r.Issues)
			}
			// fix 票是 OpenIssue 的副作用：Issue 没开，票数必须与失败前一致。
			if got := len(ts.List()); got != 1 {
				t.Fatalf("infra failure must not spawn fix ticket; tasks=%d want 1", got)
			}
		})
	}
}

// isInfraFailure 的判据表：前缀 / 关键词 / 状态码各自单测钉死。
// 反向用例同样重要——真失败被吞掉会让 test 票永远不派修复票。
func TestIsInfraFailure(t *testing.T) {
	infra := []string{
		// 2026-12-11 实测报文（原样）
		"agent run: acp: prompt: code -32003: Quota exceeded: 429 您的使用量已超出频率限制，将在 2026-12-11 17:48:07 UTC+8 重置，您也可以切换其他模型继续使用。",
		// 前缀回归
		"agent open: agent: primary new session: Cursor 未登录：请本机执行 agent login，或设置 CURSOR_API_KEY",
		"create worktree: access denied",
		"自重启后自动接续失败：permission denied",
		"claude exit: signal: killed",
		// 关键词兜底（无前缀）
		"acp: prompt: code -32003: quota exceeded",
		"upstream returned rate limit error",
		"http 429 too many requests",
		"HTTP 401 Unauthorized",
		"authentication failed: bad token",
		"agent says: not logged in",
		"会话失败：请先登录",
		"request failed: context length exceeded",
		"model rejected: token limit 200000",
		"bad request: max_tokens too large",
		// 状态码分隔形态
		"error (429)",
		"status=401,",
		// 沙箱装配/环境失败（2026-12-30 账户锁定连坐回归）
		"sandbox wiring failed [sandbox_doctor_unhealthy]: required probe backend.available reason=token_probe_failed",
		"sandbox wiring failed [sandbox_account_locked]: token_probe_account_locked",
		"sandbox env: private root unavailable",
		"sandbox hook settings: filesystem service provider is not configured",
		"sandbox w2: snapshot failed",
		"sandbox git hygiene: dirty worktree",
		"进程被重启打断",
		"failure_class=sandbox_init_failed restamp failed",
		// prompt cancelled 归 infra（2026-12-30：限额续跑用尽的兜底失败不派 fix 票）
		"prompt cancelled",
	}
	for _, msg := range infra {
		if !isInfraFailure(msg) {
			t.Errorf("want infra for %q", msg)
		}
	}

	notInfra := []string{
		// 真失败不得被吞
		"test report: FAIL",
		"approval unresolved: req-abc",
		"tool hung without result",
		"functional check red: expected 200, got 500",
		"",
		// 数字包含关系不得误伤
		"latency 1429 ms",
		"order id 4290 not found",
		"port 4010 refused",
	}
	for _, msg := range notInfra {
		if isInfraFailure(msg) {
			t.Errorf("must not be infra: %q", msg)
		}
	}
}

func TestOnTaskFailed_TestOpensBlockerIssue(t *testing.T) {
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
	out, err := rs.Confirm(req.ID, []model.ProposedTaskNode{
		{TempID: "be", Prompt: "impl", Role: model.RoleBackend, CoversAC: []string{"ac1"}},
		{TempID: "te", Prompt: "test", Role: model.RoleTest, CoversAC: []string{"ac1"}, DependsOn: []string{"be"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var testID string
	for _, tk := range out.Tasks {
		if tk.Role == model.RoleTest {
			testID = tk.ID
		}
	}
	if testID == "" {
		t.Fatal("no test task")
	}
	failed, err := ts.Update(testID, func(tk *model.Task) bool {
		tk.Status = model.TaskFailed
		tk.Error = "functional check red"
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	rs.OnTaskFailed(failed)
	r, _ := rs.Get(req.ID)
	if len(r.Issues) != 1 {
		t.Fatalf("issues=%d want 1", len(r.Issues))
	}
	if r.Issues[0].Severity != model.SeverityBlocker {
		t.Fatalf("severity=%s", r.Issues[0].Severity)
	}
	if r.Issues[0].FixTaskID == "" {
		t.Fatal("blocker should create fix task")
	}
	if r.Issues[0].SourceTaskID != testID {
		t.Fatalf("source=%s", r.Issues[0].SourceTaskID)
	}
	// 幂等
	rs.OnTaskFailed(failed)
	r, _ = rs.Get(req.ID)
	if len(r.Issues) != 1 {
		t.Fatalf("duplicate issues: %d", len(r.Issues))
	}
}
