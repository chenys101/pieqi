// trace_gate_test.go · TK-08 / N6：TraceGate 三档（AC-4.2 / 4.3 / 4.4）。
package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// fakeVerifier 记录调用次数与输入，按预设结果返回。
type fakeVerifier struct {
	calls    int
	projects []string
	blocks   []string
	passed   bool
	err      error
}

func (f *fakeVerifier) verify(_ context.Context, projectPath, block string) (bool, error) {
	f.calls++
	f.projects = append(f.projects, projectPath)
	f.blocks = append(f.blocks, block)
	return f.passed, f.err
}

const traceAnswer = "本周新增 12 单。\n\n```trace\n12=count(orders where date=this_week)\n```"

// AC-4.2：require 档首次非 0 重试一次；两次都非 0 → 不发送结论，只发失败说明。
func TestTraceGateRequireRetryThenBlock(t *testing.T) {
	v := &fakeVerifier{passed: false}
	gate := &TraceGate{Mode: TraceGateRequire, Verify: v.verify}

	out := gate.Apply(context.Background(), "/proj", traceAnswer)

	if out.VerifyCalls != 2 {
		t.Fatalf("VerifyCalls = %d, want 2 (retry once)", out.VerifyCalls)
	}
	if v.calls != 2 {
		t.Fatalf("verifier calls = %d, want 2", v.calls)
	}
	if !out.Blocked {
		t.Fatal("require gate must block after two failures")
	}
	// 结论本身不得发送：输出里只能有失败说明，不能残留原答案。
	if strings.Contains(out.Text, "本周新增 12 单") {
		t.Fatalf("blocked conclusion must not be sent: %q", out.Text)
	}
	if !strings.Contains(out.Text, "未通过 trace 校验") {
		t.Fatalf("blocked text should explain the failure: %q", out.Text)
	}
	if out.Marked {
		t.Fatal("blocked conclusion must not be marked as sent")
	}
	// 校验在项目目录下执行，且拿到的是围栏内的 trace 块。
	if v.projects[0] != "/proj" {
		t.Errorf("verify project = %q, want /proj", v.projects[0])
	}
	if !strings.Contains(v.blocks[0], "count(orders") {
		t.Errorf("verify block = %q, want trace block", v.blocks[0])
	}
}

// AC-4.3：mark 档只校验一次，未通过照常发送但追加「未校验」标注。
func TestTraceGateMarkAnnotates(t *testing.T) {
	v := &fakeVerifier{passed: false}
	gate := &TraceGate{Mode: TraceGateMark, Verify: v.verify}

	out := gate.Apply(context.Background(), "/proj", traceAnswer)

	if out.VerifyCalls != 1 || v.calls != 1 {
		t.Fatalf("VerifyCalls = %d / verifier calls = %d, want 1 (mark never retries)", out.VerifyCalls, v.calls)
	}
	if out.Blocked {
		t.Fatal("mark gate must not block")
	}
	if !out.Marked {
		t.Fatal("mark gate must flag the annotation")
	}
	if !strings.Contains(out.Text, "本周新增 12 单") {
		t.Fatalf("mark must keep the conclusion: %q", out.Text)
	}
	if !strings.Contains(out.Text, "未校验") || !strings.Contains(out.Text, "未通过") {
		t.Fatalf("mark text should carry the 未校验/未通过 annotation: %q", out.Text)
	}
}

// AC-4.4：off 档不调用 verify-trace，文本原样返回。
func TestTraceGateOffSkipsVerify(t *testing.T) {
	v := &fakeVerifier{passed: false}
	gate := &TraceGate{Mode: TraceGateOff, Verify: v.verify}

	out := gate.Apply(context.Background(), "/proj", traceAnswer)

	if out.VerifyCalls != 0 || v.calls != 0 {
		t.Fatalf("off gate must not call verify, got %d", v.calls)
	}
	if out.Blocked || out.Marked {
		t.Fatalf("off gate must pass through untouched: %+v", out)
	}
	if out.Text != traceAnswer {
		t.Fatalf("off gate must keep the text byte-for-byte:\n got %q\nwant %q", out.Text, traceAnswer)
	}
}

// nil gate 与 off 等价（生产默认未配置时调用方 nil 安全）。
func TestTraceGateNilIsOff(t *testing.T) {
	var gate *TraceGate
	out := gate.Apply(context.Background(), "/proj", traceAnswer)
	if out.Text != traceAnswer || out.VerifyCalls != 0 {
		t.Fatalf("nil gate must pass through: %+v", out)
	}
}

// 通过时原样发送、不标不改。
func TestTraceGateRequirePasses(t *testing.T) {
	v := &fakeVerifier{passed: true}
	gate := &TraceGate{Mode: TraceGateRequire, Verify: v.verify}

	out := gate.Apply(context.Background(), "/proj", traceAnswer)

	if out.VerifyCalls != 1 {
		t.Fatalf("passing verify should be called once, got %d", out.VerifyCalls)
	}
	if out.Blocked || out.Marked || out.Text != traceAnswer {
		t.Fatalf("passing gate should send the original text: %+v", out)
	}
}

// require 档遇到不存在的 verify-trace：按 off 降级（UC-4 分支 / design §5.4），
// 不能因为项目没接 CLI 就把所有结论拦掉。
func TestTraceGateUnavailableDegradesToOff(t *testing.T) {
	v := &fakeVerifier{err: ErrTraceVerifyUnavailable}
	gate := &TraceGate{Mode: TraceGateRequire, Verify: v.verify}

	out := gate.Apply(context.Background(), "/proj", traceAnswer)

	if out.Blocked || out.Marked {
		t.Fatalf("unavailable verifier must degrade to off: %+v", out)
	}
	if out.Text != traceAnswer {
		t.Fatalf("text must stay unchanged, got %q", out.Text)
	}
	if out.VerifyCalls != 1 {
		t.Fatalf("VerifyCalls = %d, want 1 (unavailable is not retried)", out.VerifyCalls)
	}
}

// 回答未附 trace 块：mark 标注未校验；require 阻断（不发不可反查的结论）。
func TestTraceGateMissingTraceBlock(t *testing.T) {
	const plain = "本周新增 12 单。"
	v := &fakeVerifier{passed: true}

	markOut := (&TraceGate{Mode: TraceGateMark, Verify: v.verify}).Apply(context.Background(), "/p", plain)
	if !markOut.Marked || !strings.Contains(markOut.Text, "未校验") {
		t.Fatalf("mark without trace must annotate: %+v", markOut)
	}
	if v.calls != 0 {
		t.Fatalf("nothing to verify when no trace block, calls = %d", v.calls)
	}

	reqOut := (&TraceGate{Mode: TraceGateRequire, Verify: v.verify}).Apply(context.Background(), "/p", plain)
	if !reqOut.Blocked || strings.Contains(reqOut.Text, plain) {
		t.Fatalf("require without trace must block: %+v", reqOut)
	}
}

// 围栏语法：必须是 ```trace + 换行，未闭合不猜；```traceback 不能误匹配。
func TestExtractTraceBlock(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{"basic", "答案\n```trace\n1=count(a)\n```\n", "1=count(a)", true},
		{"crlf", "答案\r\n```trace\r\n1=count(a)\r\n```", "1=count(a)", true},
		{"no fence", "答案 12", "", false},
		{"unclosed", "答案\n```trace\n1=count(a)", "", false},
		{"wrong lang", "答案\n```traceback\n1=count(a)\n```", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := extractTraceBlock(c.in)
			if ok != c.ok || got != c.want {
				t.Errorf("extractTraceBlock(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
			}
		})
	}
}

// 校验器报普通错误（命令失败）与「返回非 0」同待遇：mark 标注、require 重试后阻断。
func TestTraceGateVerifierError(t *testing.T) {
	v := &fakeVerifier{err: errors.New("verify-trace exit 2: bad expression")}
	out := (&TraceGate{Mode: TraceGateMark, Verify: v.verify}).Apply(context.Background(), "/p", traceAnswer)
	if !out.Marked {
		t.Fatalf("verifier error should be treated as failed: %+v", out)
	}
	if !strings.Contains(out.Reason, "exit 2") {
		t.Fatalf("reason should carry the verifier error: %q", out.Reason)
	}
}

// 闸门接在 IM 结论出口：require 阻断时只发失败说明，原结论（task.Output）不外发。
func TestTraceGateBlocksNotifyOriginConclusion(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	env.bridge.botFlow.gate = &TraceGate{
		Mode:   TraceGateRequire,
		Verify: (&fakeVerifier{passed: false}).verify,
	}

	env.bridge.NotifyOrigin(&model.Task{
		ID: "task-1", Status: model.TaskCompleted, ProjectPath: t.TempDir(),
		Output:        traceAnswer,
		OriginChannel: "lark", OriginChatID: "oc_p2p", OriginBotID: "bot-a",
	}, "✅ 任务完成 #task-1\n\n"+traceAnswer[:8])

	if len(env.sender.sent) != 1 {
		t.Fatalf("want exactly one failure note, got %v", env.sender.sent)
	}
	sent := env.sender.sent[0]
	if strings.Contains(sent, "本周新增 12 单") {
		t.Fatalf("blocked conclusion must not reach IM: %q", sent)
	}
	if !strings.Contains(sent, "未通过 trace 校验") {
		t.Fatalf("failure note missing: %q", sent)
	}
}

// mark 档：结论照常发送，正文用完整 output（trace 块在末尾，不被终态通知的 500 字截断），
// 并追加未校验标注。
func TestTraceGateMarksNotifyOriginConclusion(t *testing.T) {
	env := newBotTestEnv(t, &fakeAdmin{openid: "ou_admin"})
	env.bridge.botFlow.gate = &TraceGate{
		Mode:   TraceGateMark,
		Verify: (&fakeVerifier{passed: false}).verify,
	}

	env.bridge.NotifyOrigin(&model.Task{
		ID: "task-2", Status: model.TaskCompleted, ProjectPath: t.TempDir(),
		Output:        traceAnswer,
		OriginChannel: "lark", OriginChatID: "oc_p2p", OriginBotID: "bot-a",
	}, "✅ 任务完成 #task-2\n\n"+traceAnswer[:8])

	if len(env.sender.sent) != 1 {
		t.Fatalf("marked conclusion should be sent once, got %v", env.sender.sent)
	}
	if !strings.Contains(env.sender.sent[0], "未校验") {
		t.Fatalf("marked conclusion should carry the annotation: %q", env.sender.sent[0])
	}
	if !strings.Contains(env.sender.sent[0], "count(orders") {
		t.Fatalf("full conclusion (incl. trace block) should be sent: %q", env.sender.sent[0])
	}
}
