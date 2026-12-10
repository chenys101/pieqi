package core

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// 关单闸的测试夹具（与 requirement_evidence_gate_test.go 同包共用）。
//
// 所有文档读都经 readPlanDocForGate 缝注入，不碰真实磁盘：AC-1.4 的「文档不存在」、
// AC-1.5 的「存在但读失败」用真实 IO 在 Windows / CI 上无法稳定复现（design §2.3），
// 缝让这两条分支从「纸面」变成可回归用例。每个用例结束由 t.Cleanup 还原生产实现。

// stubGateDoc 把 readPlanDocForGate 换成固定返回值，单个测试内有效。
func stubGateDoc(t *testing.T, doc string, err error) {
	t.Helper()
	orig := readPlanDocForGate
	readPlanDocForGate = func(_ *RequirementStore, _, _ string) (string, error) {
		return doc, err
	}
	t.Cleanup(func() { readPlanDocForGate = orig })
}

// gateTestStore 建一个接好 TaskStore 的 RequirementStore（MarkDone 派生要用 tasks）。
func gateTestStore(t *testing.T) *RequirementStore {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	return rs
}

// docWithACs 造一份能被 ParseRequirementACs 解析出 n 条 AC 的 requirement.md 正文。
func docWithACs(n int) string {
	var b strings.Builder
	b.WriteString("### UC-1 关单闸用例\n\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "- **AC-1.%d** 验收项 %d\n", i, i)
	}
	return b.String()
}

// gateACs 造 n 条非 deferred、无证据的库内 AC。
func gateACs(n int) []model.AcceptanceItem {
	out := make([]model.AcceptanceItem, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, model.AcceptanceItem{
			ID: fmt.Sprintf("AC-1.%d", i), Text: "验收项", Verifiable: true,
		})
	}
	return out
}

// gateACsWithEvidence 造 n 条都有证据的库内 AC（real 证据 / 人验 pass 交替，两条路径都覆盖）。
func gateACsWithEvidence(n int) []model.AcceptanceItem {
	out := gateACs(n)
	for i := range out {
		if i%2 == 0 {
			out[i].EvidenceKind = model.EvidenceKindReal
		} else {
			out[i].HumanResult = "pass"
		}
	}
	return out
}

// AC-1.1 文档有 22 条 AC、库内 0 条 → 关单被对称校验拦下，错误含 acceptance_not_imported。
// HTTP 409 由 api/issues.go:165-171 既有映射保证，core 单测只断言错误文案（design §4 B-3）。
func TestMarkDoneRejectsZeroImportedAC(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{Title: "R1 gate", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, docWithACs(22), nil)

	got, err := rs.MarkDone(req.ID)
	if err == nil {
		t.Fatal("文档 22 条 / 库内 0 条时不应放行关单")
	}
	if got != nil {
		t.Fatalf("拒绝时应返回 nil 需求，got=%+v", got)
	}
	if !strings.Contains(err.Error(), "acceptance_not_imported") {
		t.Fatalf("错误文案应含 acceptance_not_imported，got %q", err.Error())
	}
}

// AC-1.2 同一需求导入 22 条 AC 且证据齐备、无开放 Issue 后关单成功，
// 错误文案不再出现 acceptance_not_imported。
func TestMarkDoneAfterImportPasses(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{
		Title: "R1 gate", ProjectPath: t.TempDir(), Acceptance: gateACsWithEvidence(22),
	})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, docWithACs(22), nil)

	got, err := rs.MarkDone(req.ID)
	if err != nil {
		t.Fatalf("导入且证据齐备后应放行关单：%v", err)
	}
	if got.Status != model.RequirementDone {
		t.Fatalf("status=%s want done", got.Status)
	}
}

// AC-1.3 文档确实 0 条 AC 的容器需求，无开放 Issue → 关单成功，返回 done。
func TestMarkDoneContainerNoDocAC(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{Title: "R1 gate", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// 文档存在但一条 AC 都没有 → docACCount=0 → 闸① 不触发。
	stubGateDoc(t, "# 容器需求\n\n没有 AC。\n", nil)

	got, err := rs.MarkDone(req.ID)
	if err != nil {
		t.Fatalf("0 条 AC 容器需求应可关单：%v", err)
	}
	if got.Status != model.RequirementDone {
		t.Fatalf("status=%s want done", got.Status)
	}
}

// AC-1.4 requirement.md 不存在（ErrPlanDocNotGenerated 哨兵）→ 按 docACCount=0 放行，
// 容器需求语义下返回 done，不报 acceptance_not_imported。
func TestMarkDoneMissingDocAllowed(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{Title: "R1 gate", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// 用包装过的哨兵，确保 docACCountForGate 走的是 errors.Is 而非文案匹配。
	stubGateDoc(t, "", fmt.Errorf("%w: requirement.md", ErrPlanDocNotGenerated))

	got, err := rs.MarkDone(req.ID)
	if err != nil {
		t.Fatalf("文档不存在不应拦关单：%v", err)
	}
	if got.Status != model.RequirementDone {
		t.Fatalf("status=%s want done", got.Status)
	}
}

// AC-1.5 requirement.md 存在但读取失败 → fail-closed：关单被拒，
// 错误文案同时含该文档路径与底层失败原因。
func TestMarkDoneDocReadErrorFailClosed(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{Title: "R1 gate", ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	readErr := &fs.PathError{
		Op:   "read",
		Path: "/repo/docs/changes/20261210/87d4082e/requirement.md",
		Err:  fs.ErrPermission,
	}
	stubGateDoc(t, "", readErr)

	got, err := rs.MarkDone(req.ID)
	if err == nil {
		t.Fatal("文档读失败时应拒绝关单（fail-closed）")
	}
	if got != nil {
		t.Fatalf("拒绝时应返回 nil 需求，got=%+v", got)
	}
	if !strings.Contains(err.Error(), "requirement.md") || !strings.Contains(err.Error(), "read") {
		t.Fatalf("错误应含文档路径与底层原因，got %q", err.Error())
	}
}

// AC-1.6 文档 22 条、库内已导入 3 条（非零）→ 本闸不返回 acceptance_not_imported，
// 拒绝与否只由既有证据与 Issue 判据决定（此处由证据比例闸拦下）。
func TestMarkDonePartialImportNotThisGate(t *testing.T) {
	rs := gateTestStore(t)
	req, err := rs.Create(&model.Requirement{
		Title: "R1 gate", ProjectPath: t.TempDir(), Acceptance: gateACs(3),
	})
	if err != nil {
		t.Fatal(err)
	}
	stubGateDoc(t, docWithACs(22), nil)

	_, err = rs.MarkDone(req.ID)
	lastError := ""
	if err != nil {
		lastError = err.Error()
	}
	if strings.Contains(lastError, "acceptance_not_imported") {
		t.Fatalf("部分导入不应被对称校验拦下，got %q", lastError)
	}
	if !strings.Contains(lastError, "证据比例不足") {
		t.Fatalf("应由既有证据判据决定拒绝，got %q", lastError)
	}
}
