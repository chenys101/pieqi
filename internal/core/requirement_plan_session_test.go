package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// writePlanDoc 在需求的规划文档目录里落一份文档（测试用）。
//
// 落在**项目主工作区**的 docs/changes/<短名>/ —— 读侧的第二优先级候选。
// 规划会话自己会把文档写在需求 worktree 里（第一优先级），这两处都算「已落盘」。
func writePlanDoc(t *testing.T, req *model.Requirement, name, body string) {
	t.Helper()
	dir := filepath.Join(req.ProjectPath, filepath.FromSlash(PlanDocsDir(req)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestPlanContinuePrompt_PointsAtFirstMissingChapter 续跑指令必须按**落盘事实**指向下一章。
//
// 这条测试守的是一个具体事故：第 1 章因 agent 配额耗尽跑成 failed，intent.md 已落盘
// 但 requirement.md 没有。此时点「继续」若只复用会话不续问，接口 200 而会话不动；
// 若把开场 prompt 重发一遍，又会让 agent 从第 1 章重写。正确行为＝续问一句「进第 2 章」。
func TestPlanContinuePrompt_PointsAtFirstMissingChapter(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	writePlanDoc(t, req, "intent.md", "# Intent\n\n正文\n")

	prompt, err := rs.PlanContinuePrompt(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"已落盘：intent.md（4 行）",
		"未生成：requirement.md、design.md、tasks.md",
		"现在进入第 2 章 Requirement · 规划需求",
		"`requirement.md`",
		"不要从第 1 章重来",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt 缺少 %q\n---\n%s", want, prompt)
		}
	}
	// 只该指向一章：把第 3、4 章也说成「现在进入」就等于让它连写三份。
	if strings.Contains(prompt, "现在进入第 3 章") || strings.Contains(prompt, "现在进入第 4 章") {
		t.Fatalf("prompt 指了多章\n---\n%s", prompt)
	}
}

// TestPlanContinuePrompt_AllDone 四章都落盘时不该再「进入某章」。
func TestPlanContinuePrompt_AllDone(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range PlanDocNames {
		writePlanDoc(t, req, name, "# "+name+"\n")
	}

	prompt, err := rs.PlanContinuePrompt(req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "现在进入第") {
		t.Fatalf("四章齐了还在指章\n---\n%s", prompt)
	}
	if !strings.Contains(prompt, "四份文档都已落盘") {
		t.Fatalf("prompt 未说明四章齐\n---\n%s", prompt)
	}
}

// TestPlanChapterNames_AlignedWithDocs 章名与文档名必须等长，否则续跑指令会越界或错章。
func TestPlanChapterNames_AlignedWithDocs(t *testing.T) {
	if len(planChapterNames) != len(PlanDocNames) {
		t.Fatalf("章名 %d 个，文档 %d 份", len(planChapterNames), len(PlanDocNames))
	}
}

// TestPlanCharter_RequiresTestTicket 第四章必须要求独立的 test 票。
//
// 守的是这次退化：章程曾写成「一张票＝含它自己的测试」，于是拆出来的节点全是
// backend / review，`RoleTest` 上的自愈链（失败 → blocker Issue → fix → 重验）
// 整条空转，实现票跑完单测就能自认完成。
func TestPlanCharter_RequiresTestTicket(t *testing.T) {
	p := buildPlanSessionPrompt(&model.Requirement{ID: "r1", Title: "t"}, "/wt")
	for _, want := range []string{
		"测试票（有实现票就必须有",
		"自愈链路",
		"自动建 fix 票",
		planCharterMarker,
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("章程少了 %q\n---\n%s", want, p)
		}
	}
	// 反向守一条：出现这句就是又退回到「票自带测试、不需要 test 票」的写法。
	if strings.Contains(p, "含它自己的测试") {
		t.Fatal("章程又退回到「一张票含它自己的测试」——那会把 test 票结构性删掉")
	}
}

// TestPlanCharter_ForbidsJudgingTicket 章程要把「评审既有文档」挡在执行层之外。
//
// 守的是这次的口径错误：需求本身就是「评审 data-hub v0.3」，第 2 章只写了
// 「每项有对照结论」这条 AC 就往下拆票，结论被当成 DAG 第一张执行票。
func TestPlanCharter_ForbidsJudgingTicket(t *testing.T) {
	p := buildPlanSessionPrompt(&model.Requirement{ID: "r1", Title: "t"}, "/wt")
	for _, want := range []string{
		"禁止把「判断」写成票",
		"结论是**规划产物**",
		"执行票对文档只能做**落笔 + 合入**",
		"诉求对象", // 第 1 章就要判「这份文档能否当基线」
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("章程少了 %q\n---\n%s", want, p)
		}
	}
}

// TestPlanCharter_ForbidsEndingWithQuestion ssdd-5：提问不是完成（ssdd-7 仍保留这条）。
//
// 守的事故：agent 读完上游文档，把两个口径问题丢给用户就结束 turn —— 零文档、
// 46 秒，而任务状态是 completed。章程必须在两处都堵上：推进规则里禁止停下来等，
// 开场段里禁止「说明完位置就以提问收尾」。
func TestPlanCharter_ForbidsEndingWithQuestion(t *testing.T) {
	p := buildPlanSessionPrompt(&model.Requirement{Title: "pe", ProjectPath: `D:/p`}, "/wt")
	for _, want := range []string{
		"不要停下来等答复",
		"问完这一轮仍要落盘一版",
		"这一轮不要以提问收尾",
		"charter: ssdd-7",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("章程缺少 %q", want)
		}
	}
	if strings.Contains(p, "信息不足就**问**") {
		t.Fatal("旧的「信息不足就问」口径要把人挡在开头，必须删掉")
	}
}
