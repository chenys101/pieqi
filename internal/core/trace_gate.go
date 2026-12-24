package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"pieqi/internal/exechide"
)

// TraceGate 结论闸门（UC-4 / AC-4.2～4.4）。
//
// 回答里的数字必须可反查：agent 在回答末尾附一个 ```trace 围栏（每行 `数字=校验表达式`），
// 闸门拿它调用**被问项目自己的** verify-trace CLI，按档决定「发不发」：
//
//   - off     ：不调用 CLI，原样发送（默认档，兼容没有 verify-trace 的项目）；
//   - mark    ：校验一次，未通过 / 未附 trace 时照常发送但追加「未校验」标注；
//   - require ：校验一次，非 0 再重试一次；两次都不过则**不发结论**，只回一条失败说明。
//
// 闸门只拦「结论文本」，不改任务过程事件，也不改前端解析规则 —— mark 档只是在文末
// 追加一行标注（design §2.3）。
//
// 本文件只定义**调用契约与降级**，不实现取数：真实项目按 U-16 的默认契约提供
// `datahub verify-trace --stdin`（退出码 0 = 通过）。项目侧形态不同时只改
// ExecVerifyTrace，不影响闸门逻辑。
type TraceGateMode string

const (
	TraceGateOff     TraceGateMode = "off"
	TraceGateMark    TraceGateMode = "mark"
	TraceGateRequire TraceGateMode = "require"
)

// TraceVerifier 校验一段 trace 块。passed=false 或 err!=nil 都算「未通过」；
// 返回 ErrTraceVerifyUnavailable 表示项目侧没有该校验器（按 off 档降级）。
type TraceVerifier func(ctx context.Context, projectPath, traceBlock string) (passed bool, err error)

// ErrTraceVerifyUnavailable 项目没有可用的 verify-trace CLI。
//
// 需求 UC-4 分支明确：项目没有 verify-trace 时按 off 档处理。所以这个错误不能
// 当成「校验失败」去阻断 —— 那会让所有没接 CLI 的项目在 require 档下永远发不出结论。
var ErrTraceVerifyUnavailable = errors.New("trace verifier unavailable")

// TraceGate 三档闸门。Verify 为 nil 时用 ExecVerifyTrace（生产默认）。
type TraceGate struct {
	Mode   TraceGateMode
	Verify TraceVerifier
}

// NewTraceGate 按档构造闸门；off / 未知档返回 nil（调用方 nil 安全，等价现状）。
func NewTraceGate(mode TraceGateMode) *TraceGate {
	switch mode {
	case TraceGateMark, TraceGateRequire:
		return &TraceGate{Mode: mode}
	default:
		return nil
	}
}

// TraceGateOutcome 一次闸门判定的结果。
type TraceGateOutcome struct {
	// Text 实际要发送的文本：通过时是原文；mark 未通过时是原文 + 标注；
	// require 阻断时是失败说明（不含原结论）。
	Text string
	// Marked mark 档未通过 / 未附 trace（原文已追加标注）。
	Marked bool
	// Blocked require 档两次校验都未通过（原结论不发送）。
	Blocked bool
	// VerifyCalls 实际调用校验器的次数（AC-4.2 要求 2，AC-4.3 要求 1，AC-4.4 要求 0）。
	VerifyCalls int
	// Reason 未通过 / 降级的原因（供日志反查「为什么没回答」）。
	Reason string
}

const (
	traceGateMarkFailed  = "\n\n— ⚠️ 未校验：trace 校验未通过（verify-trace 返回非 0）。"
	traceGateMarkNoTrace = "\n\n— ⚠️ 未校验：回答未附 trace 块，数字无法反查。"

	traceGateBlockedText = "⚠️ 结论未通过 trace 校验（已重试一次），本次不发送结论。\n请补充可反查的 trace 后重试。"
)

// Apply 对一段结论文本执行闸门。
//
// 无 trace 块时的口径：
//   - off     ：原样放行（不解析、不调用）；
//   - mark    ：不调用 CLI（没有可校验的输入），追加「未校验」标注；
//   - require ：不放行（数字不可反查的结论不该发出），回失败说明，不调用 CLI。
//
// require 的「重试一次」是**重新执行校验**：本票不重跑 agent（重生成回答属于
// 会话层，AC-4.2 的判据也只数 verify 调用次数），重试覆盖校验器偶发失败。
func (g *TraceGate) Apply(ctx context.Context, projectPath, answer string) TraceGateOutcome {
	out := TraceGateOutcome{Text: answer}
	if g == nil || g.Mode == "" || g.Mode == TraceGateOff {
		return out
	}

	block, hasTrace := extractTraceBlock(answer)
	if !hasTrace {
		if g.Mode == TraceGateRequire {
			out.Blocked = true
			out.Text = traceGateBlockedText
			out.Reason = "answer has no trace block"
			return out
		}
		out.Marked = true
		out.Text = answer + traceGateMarkNoTrace
		out.Reason = "answer has no trace block"
		return out
	}

	verify := g.Verify
	if verify == nil {
		verify = ExecVerifyTrace
	}
	attempts := 1
	if g.Mode == TraceGateRequire {
		attempts = 2
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		out.VerifyCalls++
		passed, err := verify(ctx, projectPath, block)
		if errors.Is(err, ErrTraceVerifyUnavailable) {
			// 项目没有 verify-trace：按 off 档（design §5.4 / UC-4 分支）。
			// VerifyCalls 保留（调用过但不重试），文本降级为原样发送。
			out.Text = answer
			out.Blocked = false
			out.Marked = false
			out.Reason = "verify-trace unavailable"
			return out
		}
		if err == nil && passed {
			return out // 通过：原文发送
		}
		lastErr = err
	}

	if lastErr != nil {
		out.Reason = lastErr.Error()
	} else {
		out.Reason = "verify-trace returned non-zero"
	}
	if g.Mode == TraceGateRequire {
		out.Blocked = true
		out.Text = traceGateBlockedText
		return out
	}
	out.Marked = true
	out.Text = answer + traceGateMarkFailed
	return out
}

// extractTraceBlock 取出 ```trace 围栏内的文本（U-17 的默认语法）。
// 没有围栏 / 围栏未闭合 → has=false（不猜、不截断）。
func extractTraceBlock(answer string) (string, bool) {
	const open = "```trace"
	idx := strings.Index(answer, open)
	if idx < 0 {
		return "", false
	}
	rest := answer[idx+len(open):]
	// 语言标记后必须是换行，避免把 ```traceback 之类误当围栏。
	if rest != "" && rest[0] != '\n' && rest[0] != '\r' {
		return "", false
	}
	rest = strings.TrimLeft(rest, "\r\n")
	end := strings.Index(rest, "```")
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:end]), true
}

// ExecVerifyTrace 生产校验器：在 projectPath 下执行 `datahub verify-trace --stdin`，
// trace 块走 stdin，退出码 0 = 通过（U-16 默认契约）。
func ExecVerifyTrace(ctx context.Context, projectPath, traceBlock string) (bool, error) {
	if _, err := exec.LookPath("datahub"); err != nil {
		return false, fmt.Errorf("%w: %v", ErrTraceVerifyUnavailable, err)
	}
	cmd := exec.CommandContext(ctx, "datahub", "verify-trace", "--stdin")
	exechide.Command(cmd)
	if projectPath != "" {
		cmd.Dir = projectPath
	}
	cmd.Stdin = strings.NewReader(traceBlock)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return false, fmt.Errorf("verify-trace exit %d: %s",
				exitErr.ExitCode(), strings.TrimSpace(stderr.String()))
		}
		return false, err
	}
	return true, nil
}
