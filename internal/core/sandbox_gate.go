package core

import (
	"strings"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

// sandboxGateError 沙箱模式传输准入门禁（M1-7）：
//   - 非沙箱任务直接放行（不改变现有行为）；
//   - 沙箱任务按 agent×transport 能力矩阵校验；sdk-bridge 返回结构化
//     sandbox_unsupported_transport（不静默回退/不自动换传输/不改配置）。
func sandboxGateError(task *model.Task, claudeTransport string) error {
	if task == nil || !task.IsSandbox() {
		return nil
	}
	agentName := strings.TrimSpace(task.Agent)
	if agentName == "" {
		agentName = agent.AgentClaude
	}
	transport := agent.CanonicalTransportFor(agentName, claudeTransport)
	return agent.CheckSandboxTransport(agentName, transport)
}

// SetClaudeTransport 注入当前 claude 传输（sdk-bridge/print）；空 = 默认 sdk-bridge。
// 由 main 启动与设置热应用时调用；测试可直接设置。
func (tr *TaskRunner) SetClaudeTransport(transport string) {
	if tr == nil {
		return
	}
	tr.transportMu.Lock()
	tr.claudeTransport = strings.TrimSpace(transport)
	tr.transportMu.Unlock()
}

func (tr *TaskRunner) effectiveClaudeTransport() string {
	if tr == nil {
		return agent.TransportSDKBridge
	}
	tr.transportMu.RLock()
	t := strings.TrimSpace(tr.claudeTransport)
	tr.transportMu.RUnlock()
	if t == "" {
		return agent.TransportSDKBridge
	}
	return t
}

// sandboxGate 以 runner 当前 transport 校验任务沙箱准入。
func (tr *TaskRunner) sandboxGate(task *model.Task) error {
	return sandboxGateError(task, tr.effectiveClaudeTransport())
}
