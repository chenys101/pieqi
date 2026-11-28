package core

import (
	"strings"
	"testing"

	"pieqi/internal/model"
)

// TestParseRequirementACs_RealShape 按章程第 2 章的真实排版解析。
//
// 这里贴的是线上跑出来的形状（`### UC-n 名称` / `### **角色** | ...` 表格 /
// `- **AC-n.m** 正文`），不是理想化的样例 —— 上一版的坑就是拿简化样例测，
// 真实文档里表格行紧贴 AC，续行规则一放宽就把表格吞进正文。
func TestParseRequirementACs_RealShape(t *testing.T) {
	md := `# Requirement · 规划需求

## 2. UserCase 与验收标准

### UC-1 冻结 data-hub v0.3 并合入目标分支

| 项 | 内容 |
|----|------|
| **角色** | 评审与合入方 |

**验收标准**

- **AC-1.1** 打开目标分支上的 ` + "`docs/plans/data-hub.md`" + `，文首为已冻结。
- **AC-1.2** 可核对到评审痕迹，且 **不宣称** 已验收。

---

### UC-2 0A 主路径：契约取数入库

- **AC-2.1** 能按契约拉取 Universe。
- **AC-2.2** 拉取后进入可质检状态。
`
	got := ParseRequirementACs(md)
	if len(got) != 4 {
		t.Fatalf("解析出 %d 条，期望 4：%+v", len(got), got)
	}
	if got[0].ID != "AC-1.1" || got[0].UseCase != "UC-1 冻结 data-hub v0.3 并合入目标分支" {
		t.Fatalf("第 1 条 %+v", got[0])
	}
	if strings.Contains(got[0].Text, "角色") || strings.Contains(got[0].Text, "|") {
		t.Fatalf("表格被吞进 AC 正文：%q", got[0].Text)
	}
	if !strings.Contains(got[0].Text, "文首为已冻结") {
		t.Fatalf("正文没取全：%q", got[0].Text)
	}
	if got[2].UseCase != "UC-2 0A 主路径：契约取数入库" {
		t.Fatalf("第 3 条归属错：%+v", got[2])
	}
}

// TestParseRequirementACs_ContinuationLine AC 换行续写要接回去（模型输出里很常见）。
func TestParseRequirementACs_ContinuationLine(t *testing.T) {
	md := "### UC-1 导出\n\n- **AC-1.1** 点击导出后\n  生成文件可供下载。\n\n- **AC-1.2** 下一条。\n"
	got := ParseRequirementACs(md)
	if len(got) != 2 {
		t.Fatalf("解析出 %d 条：%+v", len(got), got)
	}
	if got[0].Text != "点击导出后 生成文件可供下载。" && !strings.HasSuffix(got[0].Text, "可供下载。") {
		t.Fatalf("续行没接上：%q", got[0].Text)
	}
}

// TestParseRequirementACs_StripsInlineMarkdown AC 在界面是纯文本列表，
// 反引号与星号会原样显示成噪音（真机截图里一条 AC 里挂三对反引号）。
func TestParseRequirementACs_StripsInlineMarkdown(t *testing.T) {
	md := "### UC-1 冻结\n\n- **AC-1.1** 打开 `docs/plans/data-hub.md`，且 **不宣称** 已验收，见 [方案](http://x/y)。\n"
	got := ParseRequirementACs(md)
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	want := "打开 docs/plans/data-hub.md，且 不宣称 已验收，见 方案。"
	if got[0].Text != want {
		t.Fatalf("剥离结果\n got: %q\nwant: %q", got[0].Text, want)
	}
}

// TestParseRequirementACs_NoUC 没有 UC 标题时也要返回（UseCase 空由调用方暴露）。
func TestParseRequirementACs_NoUC(t *testing.T) {
	got := ParseRequirementACs("- **AC-1.1** 游离的一条。\n")
	if len(got) != 1 || got[0].UseCase != "" {
		t.Fatalf("%+v", got)
	}
}

// TestImportAcceptanceFromDoc_MergeKeepsHumanFacts 导入不能抹掉验收期的事实。
//
// Deferred / HumanResult / EvidenceRef 是「这条 AC 现在算不算过」的记录，
// 文档重写一遍（agent 每章都会重写）不该把它们清零 —— 清了就等于验收归零。
func TestImportAcceptanceFromDoc_MergeKeepsHumanFacts(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rs.Update(req.ID, func(r *model.Requirement) bool {
		r.Acceptance = []model.AcceptanceItem{
			{ID: "AC-1.1", Text: "旧文本", UseCase: "", Deferred: true,
				HumanResult: "pass", EvidenceRef: "cmd: go test ./...", Source: model.ACSourceHuman},
			{ID: "AC-9.9", Text: "文档里已经没有的旧条目"},
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	writePlanDoc(t, req, "requirement.md",
		"### UC-1 导出\n\n- **AC-1.1** 点击导出后生成文件可供下载。\n- **AC-1.2** 二次导出不重复。\n")

	res, err := rs.ImportAcceptanceFromDoc(req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Updated != 1 || res.Unchanged != 0 {
		t.Fatalf("结果 %+v", res)
	}
	if len(res.Orphans) != 1 || res.Orphans[0] != "AC-9.9" {
		t.Fatalf("孤儿 %v", res.Orphans)
	}

	got, _ := rs.Get(req.ID)
	byID := map[string]model.AcceptanceItem{}
	for _, ac := range got.Acceptance {
		byID[ac.ID] = ac
	}
	a := byID["AC-1.1"]
	if a.Text != "点击导出后生成文件可供下载。" || a.UseCase != "UC-1 导出" {
		t.Fatalf("文本/归属没更新：%+v", a)
	}
	if !a.Deferred || a.HumanResult != "pass" || a.EvidenceRef == "" {
		t.Fatalf("验收事实被抹掉：%+v", a)
	}
	if _, ok := byID["AC-9.9"]; !ok {
		t.Fatal("prune=false 不该删孤儿")
	}
}

// TestImportAcceptanceFromDoc_Prune 显式 prune 才删。
func TestImportAcceptanceFromDoc_Prune(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = rs.Update(req.ID, func(r *model.Requirement) bool {
		r.Acceptance = []model.AcceptanceItem{{ID: "AC-9.9", Text: "旧的"}}
		return true
	})
	writePlanDoc(t, req, "requirement.md", "### UC-1 导出\n\n- **AC-1.1** 新的。\n")

	res, err := rs.ImportAcceptanceFromDoc(req.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 || res.Added != 1 {
		t.Fatalf("结果 %+v", res)
	}
	got, _ := rs.Get(req.ID)
	if len(got.Acceptance) != 1 || got.Acceptance[0].ID != "AC-1.1" {
		t.Fatalf("%+v", got.Acceptance)
	}
}

// TestImportAcceptanceFromDoc_NoACFails 一条都没解析出来要报错，不能静默清空。
func TestImportAcceptanceFromDoc_NoACFails(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	req, err := rs.Create(&model.Requirement{Title: "pe", ProjectPath: gitProjectPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	writePlanDoc(t, req, "requirement.md", "# 随便写写\n\n没有 AC。\n")
	if _, err := rs.ImportAcceptanceFromDoc(req.ID, true); err == nil {
		t.Fatal("解析不到 AC 时应当报错（否则 prune 会把整表清空）")
	}
	got, _ := rs.Get(req.ID)
	if len(got.Acceptance) != 0 {
		t.Fatalf("不该写库：%+v", got.Acceptance)
	}
}
