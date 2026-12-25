package agent

import "errors"

// BootstrapModeSetter 可选适配器能力：预置期（Prepared Lease 未认领前）开启 Bootstrap 隔离模式。
//
// 语义（I8，docs/notes/sandbox-startup-1s-plan.md §2）：
//   - 预置期只允许握手级 ACP 交互（initialize / authenticate / session/new 已完成）；
//   - 开启后一切任务级交互 fail-closed：
//     · prompt：拒绝发送（认领提交前不得调用模型）；
//     · 权限请求：直接拒绝（绝不走「无回调自动放行」的 M1 默认行为）；
//     · 宿主 fs 代读/代写：拒绝；
//     · 会话事件推送（delta / tool / plan / usage / goal）：丢弃，不进入事件流。
//   - 认领提交（wires 绑定）后由调用方 SetBootstrapMode(false) 解除；未解除时 SendPrompt
//     仍被拒绝（fail-closed）。
//
// SetBootstrapMode 返回 false 表示该适配器不支持隔离：调用方不得把它放入池中复用。
// ACP 系（ACPAgent → sessionAdapter → sessionBackedAdapter）逐层转发该能力。
type BootstrapModeSetter interface {
	SetBootstrapMode(on bool) bool
}

// ErrBootstrapMode 预置期 Bootstrap 隔离拒绝任务级交互（prompt / fs 代读写 / 不支持隔离）。
var ErrBootstrapMode = errors.New("agent: session is in bootstrap mode (pooled session not yet claimed)")

var (
	_ BootstrapModeSetter = (*ACPAgent)(nil)
	_ BootstrapModeSetter = (*sessionAdapter)(nil)
	_ BootstrapModeSetter = (*sessionBackedAdapter)(nil)
)
