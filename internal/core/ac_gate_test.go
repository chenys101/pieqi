package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/exechide"
	"pieqi/internal/model"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// AC 验法块闸门的四条底线：
//   1. 全合格 → 放行；
//   2. 有 AC 缺 assert → fail-closed，且错误信息指出是哪条 AC（不是 exit status 1）；
//   3. 校验器缺失 / 超时 → fail-open + warn（校验器故障不挡拆票）；
//   4. skip_ac_gate → 放行，但留下 warn 与提案标记（可统计绕过次数）。

const gateDocOK = "### UC-1 导出\n\n" +
	"- **AC-1.1** 导出按钮可点。\n\n" +
	"  - 验法：`src/export.spec.ts`\n" +
	"  - reach：`/__e2e/requirement/x?v=export`\n" +
	"  - probe：`.export-btn`\n" +
	"  - assert：`btn.disabled === false`\n"

// gateDocMissingAssert 有验法块但不写 assert：闸门必须报「结构不完整：assert 为空」。
const gateDocMissingAssert = "### UC-1 导出\n\n" +
	"- **AC-1.1** 导出按钮可点。\n\n" +
	"  - 验法：`src/export.spec.ts`\n" +
	"  - reach：`/__e2e/requirement/x?v=export`\n" +
	"  - probe：`.export-btn`\n"

func requireNode(t *testing.T) {
	t.Helper()
	// 校验器是 node 脚本；没装 node 的机器上这三条测不了，但也不能假绿。
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
}

// installACGateScript 把真实校验器拷进临时项目（Go 侧只认项目下的 web/scripts）。
func installACGateScript(t *testing.T, projectDir string) {
	t.Helper()
	src := filepath.Join("..", "..", filepath.FromSlash(acGateScriptPath))
	body, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	writeFileIn(t, filepath.Join(projectDir, filepath.Dir(filepath.FromSlash(acGateScriptPath))), filepath.Base(acGateScriptPath), string(body))
}

func writeFileIn(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// newGateFixture 建一个带日志观察器的 store + 一条 draft 需求。
func newGateFixture(t *testing.T, doc string) (*RequirementStore, *model.Requirement, *observer.ObservedLogs, string) {
	t.Helper()
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rec, logs := observer.New(zapcore.DebugLevel)
	rs.SetLogger(zap.New(rec))

	dir := testTempDir(t)
	req, err := rs.Create(&model.Requirement{
		Title:       "导出",
		ProjectPath: dir,
		Acceptance:  []model.AcceptanceItem{{ID: "AC-1.1", Text: "导出可用", Verifiable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if doc != "" {
		writePlanDoc(t, req, "requirement.md", doc)
	}
	return rs, req, logs, dir
}

func gateNodes() []model.ProposedTaskNode {
	return []model.ProposedTaskNode{
		{
			TempID:   "d",
			Prompt:   "实现导出",
			Role:     model.RoleFrontend,
			CoversAC: []string{"AC-1.1"},
		},
		{
			TempID:    "t",
			Prompt:    "验收导出",
			Role:      model.RoleTest,
			DependsOn: []string{"d"},
			CoversAC:  []string{"AC-1.1"},
		},
	}
}

func TestACGate_AllBlocksValid_Passes(t *testing.T) {
	requireNode(t)
	rs, req, logs, dir := newGateFixture(t, gateDocOK)
	installACGateScript(t, dir)

	p, err := rs.PutProposal(req.ID, gateNodes())
	if err != nil {
		t.Fatalf("PutProposal: %v", err)
	}
	if p == nil || len(p.Nodes) != 2 {
		t.Fatalf("proposal=%+v", p)
	}
	if p.ACGateSkipped {
		t.Fatal("ac_gate_skipped 应为 false")
	}
	if n := logs.FilterMessage("ac gate skipped (validator unavailable, fail-open)").Len(); n != 0 {
		t.Fatalf("合格文档不该 fail-open，warn=%d", n)
	}
}

func TestACGate_MissingAssert_FailsClosedWithACID(t *testing.T) {
	requireNode(t)
	rs, req, _, dir := newGateFixture(t, gateDocMissingAssert)
	installACGateScript(t, dir)

	_, err := rs.PutProposal(req.ID, gateNodes())
	if err == nil {
		t.Fatal("缺 assert 应被拦")
	}
	msg := err.Error()
	t.Logf("闸门错误信息：%s", msg)
	if !strings.Contains(msg, "AC-1.1") {
		t.Fatalf("错误信息应点名 AC-1.1，实际：%s", msg)
	}
	if !strings.Contains(msg, "assert") {
		t.Fatalf("错误信息应指出缺 assert，实际：%s", msg)
	}
	// 不能是 exec 的原始错误（那对用户没有意义）。
	if strings.Contains(msg, "exit status") {
		t.Fatalf("不该把 exec 退出码甩给用户：%s", msg)
	}
	if !strings.Contains(msg, "ssdd-chapters") {
		t.Fatalf("错误信息应指向格式文档，实际：%s", msg)
	}
}

func TestACGate_ScriptMissing_FailsOpenWithWarn(t *testing.T) {
	requireNode(t)
	rs, req, logs, _ := newGateFixture(t, gateDocMissingAssert)
	// 故意不装校验器：项目里没有校验脚本。

	if _, err := rs.PutProposal(req.ID, gateNodes()); err != nil {
		t.Fatalf("校验器缺失应 fail-open，实际报错：%v", err)
	}
	if logs.FilterMessage("ac gate skipped (validator unavailable, fail-open)").Len() == 0 {
		t.Fatal("fail-open 必须留 warn 日志")
	}
}

func TestACGate_Timeout_FailsOpenWithWarn(t *testing.T) {
	requireNode(t)
	rs, req, logs, dir := newGateFixture(t, gateDocMissingAssert)

	// 永远不返回的校验器：模拟 node 卡死。
	writeFileIn(t, filepath.Join(dir, filepath.Dir(filepath.FromSlash(acGateScriptPath))), filepath.Base(acGateScriptPath), "setTimeout(() => {}, 60000)\n")

	prev := acGateTimeout
	acGateTimeout = 300 * time.Millisecond
	t.Cleanup(func() { acGateTimeout = prev })

	if _, err := rs.PutProposal(req.ID, gateNodes()); err != nil {
		t.Fatalf("超时应 fail-open，实际报错：%v", err)
	}
	if logs.FilterMessage("ac gate skipped (validator unavailable, fail-open)").Len() == 0 {
		t.Fatal("超时必须留 warn 日志")
	}
}

func TestACGate_SkipMarksProposalAndWarns(t *testing.T) {
	requireNode(t)
	rs, req, logs, dir := newGateFixture(t, gateDocMissingAssert)
	installACGateScript(t, dir)

	p, err := rs.PutProposal(req.ID, gateNodes(), SplitOptions{SkipACGate: true})
	if err != nil {
		t.Fatalf("skip_ac_gate=true 应放行，实际报错：%v", err)
	}
	if !p.ACGateSkipped {
		t.Fatal("提案上应留 ac_gate_skipped 标记")
	}
	if logs.FilterMessage("ac gate bypassed (skip_ac_gate=true)").Len() == 0 {
		t.Fatal("绕过必须留 warn 日志")
	}
	// 标记要能在「取回提案」时看到（confirm 用的就是这份）。
	got, ok := rs.GetProposal(req.ID)
	if !ok || !got.ACGateSkipped {
		t.Fatal("GetProposal 应带回 ac_gate_skipped")
	}
}

// ── UC 归属闸门（TK-02 / AC-2.1、AC-2.2） ───────────────────────────────────
//
// gateDocFreeAC 里 AC-9.9 位于所有 ### UC-n 之前（游离），AC-1.1 正常挂在 UC-1 下。
// 两条 AC 的四键都合规，所以四键闸门放行，只有 UC 归属闸门会拒。
const gateDocFreeAC = "## 1 目标\n\n" +
	"- **AC-9.9** 游离的验收标准。\n\n" +
	"  - 验法：`src/export.spec.ts`\n" +
	"  - reach：`/x`\n" +
	"  - probe：`.btn`\n" +
	"  - assert：`btn.disabled === false`\n\n" +
	"### UC-1 导出\n\n" +
	"- **AC-1.1** 导出按钮可点。\n\n" +
	"  - 验法：`src/export.spec.ts`\n" +
	"  - reach：`/x`\n" +
	"  - probe：`.btn`\n" +
	"  - assert：`btn.disabled === false`\n"

func TestACGateUC(t *testing.T) {
	// 纯函数判据，不依赖 node / store。
	err := enforceUCGate(gateDocFreeAC)
	if err == nil {
		t.Fatal("游离 AC 应被 UC 归属闸门拒绝")
	}
	msg := err.Error()
	t.Logf("UC 归属闸门错误信息：%s", msg)
	if !strings.Contains(msg, "AC-9.9") {
		t.Fatalf("错误信息应点名 AC-9.9，实际：%s", msg)
	}
	if !strings.Contains(msg, "UserCase") {
		t.Fatalf("错误信息应含 UserCase，实际：%s", msg)
	}
	if !strings.Contains(msg, "未归属") {
		t.Fatalf("错误信息应说明未归属，实际：%s", msg)
	}
	if strings.Contains(msg, "AC-1.1") {
		t.Fatalf("正常归属的 AC-1.1 不该被点名，实际：%s", msg)
	}
}

func TestACGateUCWiredIntoPutProposal(t *testing.T) {
	requireNode(t)
	rs, req, _, dir := newGateFixture(t, gateDocFreeAC)
	installACGateScript(t, dir)

	_, err := rs.PutProposal(req.ID, gateNodes())
	if err == nil {
		t.Fatal("游离 AC 应在拆票闸门被拒")
	}
	msg := err.Error()
	t.Logf("UC 归属闸门错误信息：%s", msg)
	if !strings.Contains(msg, "AC-9.9") || !strings.Contains(msg, "未归属 UserCase") {
		t.Fatalf("错误信息应点名 AC-9.9 与未归属 UserCase，实际：%s", msg)
	}
	// 不能是 exec 的原始错误（四键闸门已放行，拒的是本地判据）。
	if strings.Contains(msg, "exit status") {
		t.Fatalf("不该把 exec 退出码甩给用户：%s", msg)
	}
}

func TestACGateUCOneWay(t *testing.T) {
	// 一个空 UC（其下没有任何 AC）+ 一个正常 UC/AC：闸门必须放行，不反向检查。
	const doc = "### UC-2 空用例\n\n" +
		"（这个 UserCase 下没有任何 AC。）\n\n" +
		"### UC-1 导出\n\n" +
		"- **AC-1.1** 导出按钮可点。\n"
	if err := enforceUCGate(doc); err != nil {
		t.Fatalf("空 UC 不该被反向检查拒绝：%v", err)
	}
	// 全无 UC、全无 AC 也不该凭空报错。
	if err := enforceUCGate("# 空文档\n"); err != nil {
		t.Fatalf("空文档不该报错：%v", err)
	}
}

func TestACGateUCMultipleFree(t *testing.T) {
	const doc = "- **AC-9.8** 游离甲。\n\n- **AC-9.9** 游离乙。\n\n### UC-1 导出\n\n- **AC-1.1** 正常。\n"
	err := enforceUCGate(doc)
	if err == nil {
		t.Fatal("多条游离 AC 应全部被点名")
	}
	for _, id := range []string{"AC-9.8", "AC-9.9"} {
		if !strings.Contains(err.Error(), id) {
			t.Fatalf("错误信息应点名 %s，实际：%s", id, err.Error())
		}
	}
}

func TestACGateUCParity(t *testing.T) {
	// design.md §6.3：Go 的 UC 归属闸门与 node 结构校验器的 ac_without_uc
	// 对同一份夹具结论一致，防止一边改了口径另一边不知道。
	requireNode(t)
	dir := testTempDir(t)
	writeFileIn(t, dir, "sample.md", gateDocFreeAC)

	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", filepath.FromSlash(acGateScriptPath)))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, script, "--doc", filepath.Join(dir, "sample.md"), "--json")
	exechide.Command(cmd)
	// --doc 在结构不合格时 exit 1，但 stdout 仍是完整 JSON。
	out, _ := cmd.Output()
	var rep struct {
		Violations []struct {
			Rule string `json:"rule"`
			AC   string `json:"ac"`
		} `json:"violations"`
	}
	if err := json.Unmarshal(out, &rep); err != nil {
		t.Fatalf("--doc 输出不是 JSON：%v\n%s", err, out)
	}
	var free []string
	for _, v := range rep.Violations {
		if v.Rule == "ac_without_uc" {
			free = append(free, v.AC)
		}
	}
	if len(free) != 1 || free[0] != "AC-9.9" {
		t.Fatalf("node 侧 ac_without_uc 应只点名 AC-9.9，实际 %v", free)
	}
	if err := enforceUCGate(gateDocFreeAC); err == nil || !strings.Contains(err.Error(), "AC-9.9") {
		t.Fatalf("Go 侧也应点名 AC-9.9，实际 %v", err)
	}
}
