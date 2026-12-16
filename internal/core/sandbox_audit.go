package core

import (
	"strings"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// SetAuditSink 注入沙箱独立审计通道（M2-12a；默认 nil = 不改变现状）。
// 非 nil 时：PermissionWire 的 G3-A 事件同步落库（写失败 fail-closed）；
// W2 守卫审计与 G3-B2 工具层 tool_best_effort 归类也写入同一 sink。
func (tr *TaskRunner) SetAuditSink(sink sandbox.AuditSink) {
	if tr == nil {
		return
	}
	tr.auditSink = sink
}

func (tr *TaskRunner) auditSinkRef() sandbox.AuditSink {
	if tr == nil {
		return nil
	}
	return tr.auditSink
}

// recordSandboxToolDenial 将沙箱工具层 stderr/错误归类为 tool_best_effort（G3-B2）。
// 永不产出 windows_audit/network_proxy 伪事件；未命中不写。
func (tr *TaskRunner) recordSandboxToolDenial(task *model.Task, toolName, operation, errText string, exitCode int) {
	if tr == nil || task == nil || !task.IsSandbox() {
		return
	}
	sink := tr.auditSinkRef()
	if sink == nil || strings.TrimSpace(errText) == "" {
		return
	}
	rec, matched, err := sandbox.RecordToolBestEffortAsync(sink, sandbox.ToolDenialInput{
		TaskID:        task.ID,
		LogicalTaskID: task.EffectiveLogicalTaskID(),
		Attempt:       task.EffectiveAttempt(),
		ToolName:      toolName,
		ToolKind:      "execute",
		Operation:     operation,
		Stderr:        errText,
		ErrorText:     errText,
		ExitCode:      exitCode,
	})
	if !matched {
		return
	}
	if err != nil {
		tr.logger.Warn("sandbox tool_best_effort audit failed",
			zap.String("task", task.ID),
			zap.String("event_type", rec.EventType),
			zap.String("error", sandbox.SanitizeAuditTextForLog(err.Error(), 300)))
	}
}

// sandboxSafeErrText 沙箱任务的错误/日志文本脱敏（stderr/命令/URL token 不落明文）。
func (tr *TaskRunner) sandboxSafeErrText(task *model.Task, text string) string {
	if task == nil || !task.IsSandbox() {
		return text
	}
	return sandbox.SanitizeAuditTextForLog(text, 4000)
}
