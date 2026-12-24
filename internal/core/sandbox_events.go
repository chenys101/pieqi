package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

// M1-4 事件模型辅助：ToolInvocation / PermissionEvaluation / PermissionDecision。
//
// 约定：
//   - 三条新事件都走 TaskStore.AppendEvent（统一分配单调 Seq），旧前端忽略未知 Type；
//   - 每次工具调用必产 ToolInvocation（按 ToolUseID/ReqID 去重，避免 toolcall wire 与
//     permission wire 重复发射）；
//   - Evaluation 与 Decision 分离；免审也产 evaluation + decision（decision=auto）；
//   - 只读调用在 payload 标 read_only=true（前端据此不渲染成审批卡）。
//
// ⚠️ 保留风险（M1-4 记录，审计独立存储留 M2-12）：
// Task.Events 受 settings.event_retention 裁剪（AppendEvent 丢弃最旧事件），因此
// 这些事件只是「任务事件流」不是不可变审计；权威审计须落独立 append-only 表
// sandbox_audit_events（M2-12b，不受 eventRetention 裁剪）。M2-12 之前不得把
// 任务事件流当作合规审计证据。

func eventPayload(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func isReadOnlyToolKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read", "search", "fetch", "think":
		return true
	default:
		return false
	}
}

// inferToolKindAndReadOnly 由工具名/入参推断 kind 与只读标记（print 路径与 ACP 缺 Kind 时兜底）。
func inferToolKindAndReadOnly(agentName, toolName string, raw json.RawMessage) (kind string, readOnly bool) {
	if strings.TrimSpace(agentName) == "" {
		agentName = agent.AgentClaude
	}
	kind = agent.ToolKindFor(agentName, toolName)
	if kind == "" {
		kind = "other"
	}
	req := agent.PermissionRequest{ToolTitle: toolName, ToolKind: kind, RawInput: raw}
	req = agent.DowngradeReadonlyPermission(req)
	return req.ToolKind, isReadOnlyToolKind(req.ToolKind)
}

func toolInvocationFromToolCall(agentName string, info agent.ToolCallUpdateInfo, name string, raw json.RawMessage) model.ToolInvocationPayload {
	if strings.TrimSpace(name) == "" {
		name = info.Title
	}
	kind := strings.TrimSpace(info.Kind)
	if kind == "" {
		kind, _ = inferToolKindAndReadOnly(agentName, name, raw)
	} else {
		req := agent.PermissionRequest{ToolTitle: name, ToolKind: kind, RawInput: raw}
		req = agent.DowngradeReadonlyPermission(req)
		kind = req.ToolKind
	}
	return model.ToolInvocationPayload{
		ToolUseID:    info.ToolCallID,
		ToolName:     name,
		ToolKind:     kind,
		ReadOnly:     isReadOnlyToolKind(kind),
		DenialSource: model.DenialSourcePolicy,
	}
}

func toolInvocationFromPermissionRequest(req agent.PermissionRequest) model.ToolInvocationPayload {
	id := req.ToolCallID
	if id == "" {
		id = req.ReqID
	}
	return model.ToolInvocationPayload{
		ToolUseID:     id,
		ReqID:         req.ReqID,
		ToolName:      req.ToolTitle,
		ToolKind:      req.ToolKind,
		CanonicalOp:   req.CanonicalOp,
		Resources:     append([]string(nil), req.Resources...),
		ParserVersion: req.ParserVersion,
		Unclassified:  req.Unclassified,
		ReadOnly:      isReadOnlyToolKind(req.ToolKind),
		DenialSource:  model.DenialSourcePolicy,
	}
}

// appendToolInvocationEvent 在已持 store 写锁的 mutator 内调用：
// 同 ToolUseID/ReqID 已存在则只补全缺失字段（不重复追加），否则追加一条 EventToolInvocation。
func appendToolInvocationEvent(t *model.Task, store *TaskStore, p model.ToolInvocationPayload) bool {
	if t == nil || store == nil {
		return false
	}
	if p.DenialSource == "" {
		p.DenialSource = model.DenialSourcePolicy
	}
	for i := len(t.Events) - 1; i >= 0; i-- {
		ev := &t.Events[i]
		if ev.Type != model.EventToolInvocation {
			continue
		}
		var cur model.ToolInvocationPayload
		if json.Unmarshal(ev.Input, &cur) != nil {
			continue
		}
		same := (p.ToolUseID != "" && cur.ToolUseID == p.ToolUseID) ||
			(p.ReqID != "" && cur.ReqID == p.ReqID)
		if !same {
			continue
		}
		changed := false
		if cur.ToolName == "" && p.ToolName != "" {
			cur.ToolName = p.ToolName
			changed = true
		}
		if cur.ToolKind == "" && p.ToolKind != "" {
			cur.ToolKind = p.ToolKind
			changed = true
		}
		if cur.CanonicalOp == "" && p.CanonicalOp != "" {
			cur.CanonicalOp = p.CanonicalOp
			changed = true
		}
		if len(cur.Resources) == 0 && len(p.Resources) > 0 {
			cur.Resources = append([]string(nil), p.Resources...)
			changed = true
		}
		if cur.ParserVersion == "" && p.ParserVersion != "" {
			cur.ParserVersion = p.ParserVersion
			changed = true
		}
		if !cur.Unclassified && p.Unclassified {
			cur.Unclassified = true
			changed = true
		}
		if !cur.ReadOnly && p.ReadOnly {
			cur.ReadOnly = true
			changed = true
		}
		if cur.ReqID == "" && p.ReqID != "" {
			cur.ReqID = p.ReqID
			changed = true
		}
		if cur.DenialSource == "" && p.DenialSource != "" {
			cur.DenialSource = p.DenialSource
			changed = true
		}
		if changed {
			ev.Input = eventPayload(cur)
			ev.At = time.Now()
		}
		return changed
	}
	store.AppendEvent(t, model.TaskEvent{
		Type:      model.EventToolInvocation,
		ToolName:  p.ToolName,
		ToolUseID: p.ToolUseID,
		Input:     eventPayload(p),
		At:        time.Now(),
	})
	return true
}

// appendPermissionEvaluationEvent 追加 PermissionEvaluation（调用方已持 store 写锁）。
func appendPermissionEvaluationEvent(store *TaskStore, t *model.Task, p model.PermissionEvaluationPayload) {
	if t == nil || store == nil {
		return
	}
	if p.DenialSource == "" {
		p.DenialSource = model.DenialSourcePolicy
	}
	store.AppendEvent(t, model.TaskEvent{
		Type:      model.EventPermissionEvaluation,
		ToolName:  p.ToolName,
		ToolUseID: p.ToolUseID,
		Input:     eventPayload(p),
		At:        time.Now(),
	})
}

// appendPermissionDecisionEvent 追加 PermissionDecision（调用方已持 store 写锁）。
func appendPermissionDecisionEvent(store *TaskStore, t *model.Task, p model.PermissionDecisionPayload) {
	if t == nil || store == nil {
		return
	}
	if p.Source == "" {
		p.Source = model.DenialSourcePolicy
	}
	store.AppendEvent(t, model.TaskEvent{
		Type:      model.EventPermissionDecision,
		ToolName:  p.ToolName,
		ToolUseID: p.ToolUseID,
		Input:     eventPayload(p),
		At:        time.Now(),
	})
}

// ---- PermissionWire 发射辅助（M1-4）----

func (pw *PermissionWire) emitTaskEvent(ev model.TaskEvent) {
	if pw == nil || pw.store == nil || pw.taskID == "" {
		return
	}
	_, _ = pw.store.Update(pw.taskID, func(t *model.Task) bool {
		if ev.At.IsZero() {
			ev.At = time.Now()
		}
		pw.store.AppendEvent(t, ev)
		return true
	})
}

func (pw *PermissionWire) emitInvocationForReq(req agent.PermissionRequest) error {
	if pw == nil || pw.store == nil || pw.taskID == "" {
		return nil
	}
	if err := pw.auditInvocationForReq(req); err != nil {
		return err
	}
	payload := toolInvocationFromPermissionRequest(req)
	_, _ = pw.store.Update(pw.taskID, func(t *model.Task) bool {
		return appendToolInvocationEvent(t, pw.store, payload)
	})
	return nil
}

func (pw *PermissionWire) emitEvaluationForReq(req agent.PermissionRequest, verdict sandbox.Verdict, reason string, ool sandbox.OutOfLeaseDetail) error {
	if err := pw.auditEvaluationForReq(req, verdict, reason); err != nil {
		return err
	}
	pw.emitTaskEvent(model.TaskEvent{
		Type:      model.EventPermissionEvaluation,
		ToolName:  req.ToolTitle,
		ToolUseID: req.ToolCallID,
		Input: eventPayload(model.PermissionEvaluationPayload{
			ReqID:           req.ReqID,
			ToolUseID:       req.ToolCallID,
			ToolName:        req.ToolTitle,
			ToolKind:        req.ToolKind,
			CanonicalOp:     req.CanonicalOp,
			Resources:       append([]string(nil), req.Resources...),
			ParserVersion:   req.ParserVersion,
			Unclassified:    req.Unclassified,
			Verdict:         verdict.String(),
			Reason:          reason,
			ReadOnly:        isReadOnlyToolKind(req.ToolKind),
			DenialSource:    model.DenialSourcePolicy,
			OutOfLeasePaths: append([]string(nil), ool.Paths...),
			GrantRoots:      append([]string(nil), ool.GrantRoots...),
		}),
	})
	return nil
}

func (pw *PermissionWire) emitDecisionForReq(req agent.PermissionRequest, decision string, source model.DenialSource, reason string) {
	pw.emitTaskEvent(model.TaskEvent{
		Type:      model.EventPermissionDecision,
		ToolName:  req.ToolTitle,
		ToolUseID: req.ToolCallID,
		Input: eventPayload(model.PermissionDecisionPayload{
			ReqID:       req.ReqID,
			ToolUseID:   req.ToolCallID,
			ToolName:    req.ToolTitle,
			ToolKind:    req.ToolKind,
			CanonicalOp: req.CanonicalOp,
			Decision:    decision,
			Source:      model.NormalizeDenialSource(source),
			Reason:      reason,
			ReadOnly:    isReadOnlyToolKind(req.ToolKind),
		}),
	})
}

// ---- M2-12a G3-A 审计事件（独立 SQLite append-only 通道）----

func (pw *PermissionWire) auditSinkSnapshot() sandbox.AuditSink {
	if pw == nil {
		return nil
	}
	pw.mu.Lock()
	defer pw.mu.Unlock()
	return pw.auditSink
}

// SetAuditSink 注入独立审计 sink（默认 nil = 保持现状，不强制新审计库）。
// G3-A 策略事件（tool_invocation / permission_evaluation / permission_decision）
// 在放行/拒绝前同步落库；写失败 fail-closed（拒绝且不继续执行）。
func (pw *PermissionWire) SetAuditSink(sink sandbox.AuditSink) {
	if pw == nil {
		return
	}
	pw.mu.Lock()
	pw.auditSink = sink
	pw.mu.Unlock()
}

func (pw *PermissionWire) auditTaskSnapshot() *model.Task {
	if pw == nil || pw.store == nil || pw.taskID == "" {
		return nil
	}
	t, _ := pw.store.Get(pw.taskID)
	return t
}

func buildPermissionAuditRecord(taskID string, task *model.Task, req agent.PermissionRequest, eventType string, verdict, reason string, payload map[string]any) sandbox.AuditRecord {
	logical := strings.TrimSpace(taskID)
	attempt := 1
	if task != nil {
		if strings.TrimSpace(task.LogicalTaskID) != "" {
			logical = task.LogicalTaskID
		}
		attempt = model.NormalizeAttempt(task.Attempt)
	}
	principal := ""
	if strings.TrimSpace(taskID) != "" {
		principal = sandbox.AttemptPrincipal(taskID, attempt)
	}
	resource := ""
	if len(req.Resources) > 0 {
		resource = req.Resources[0]
	}
	rc := strings.TrimSpace(reason)
	return sandbox.RedactAuditRecord(sandbox.AuditRecord{
		EventType:     eventType,
		Source:        model.DenialSourcePolicy,
		Timestamp:     time.Now().UTC().Format(time.RFC3339Nano),
		LogicalTaskID: logical,
		TaskID:        strings.TrimSpace(taskID),
		Attempt:       attempt,
		Principal:     principal,
		Resource:      resource,
		Operation:     req.CanonicalOp,
		Verdict:       verdict,
		ReasonCode:    rc,
		PolicyVersion: model.SandboxPolicyVersion,
		Payload:       payload,
	})
}

func (pw *PermissionWire) persistAudit(rec sandbox.AuditRecord) error {
	sink := pw.auditSinkSnapshot()
	if sink == nil {
		return nil
	}
	rec = sandbox.RedactAuditRecord(rec)
	if err := sink.Record(rec); err != nil {
		var ae *sandbox.AuditError
		if errors.As(err, &ae) {
			return ae
		}
		return &sandbox.AuditError{Code: sandbox.AuditCodeWriteFailed, EventType: rec.EventType, Err: err}
	}
	return nil
}

func (pw *PermissionWire) auditInvocationForReq(req agent.PermissionRequest) error {
	if pw == nil || pw.auditSinkSnapshot() == nil {
		return nil
	}
	inv := toolInvocationFromPermissionRequest(req)
	rec := buildPermissionAuditRecord(pw.taskID, pw.auditTaskSnapshot(), req, sandbox.AuditEventTypeToolInvocation, "", "", map[string]any{
		"tool_name":      inv.ToolName,
		"tool_kind":      inv.ToolKind,
		"canonical_op":   inv.CanonicalOp,
		"resources":      inv.Resources,
		"parser_version": inv.ParserVersion,
		"unclassified":   inv.Unclassified,
		"read_only":      inv.ReadOnly,
		"tool_use_id":    inv.ToolUseID,
		"req_id":         inv.ReqID,
	})
	return pw.persistAudit(rec)
}

func (pw *PermissionWire) auditEvaluationForReq(req agent.PermissionRequest, verdict sandbox.Verdict, reason string) error {
	if pw == nil || pw.auditSinkSnapshot() == nil {
		return nil
	}
	rec := buildPermissionAuditRecord(pw.taskID, pw.auditTaskSnapshot(), req, sandbox.AuditEventTypePermissionEvaluation, verdict.String(), reason, map[string]any{
		"tool_name":      req.ToolTitle,
		"tool_kind":      req.ToolKind,
		"canonical_op":   req.CanonicalOp,
		"verdict":        verdict.String(),
		"reason":         reason,
		"parser_version": req.ParserVersion,
		"unclassified":   req.Unclassified,
		"read_only":      isReadOnlyToolKind(req.ToolKind),
		"req_id":         req.ReqID,
		"tool_use_id":    req.ToolCallID,
	})
	return pw.persistAudit(rec)
}

func (pw *PermissionWire) auditDecisionForReq(req agent.PermissionRequest, decision string, source model.DenialSource, reason string) error {
	if pw == nil || pw.auditSinkSnapshot() == nil {
		return nil
	}
	source = model.NormalizeDenialSource(source)
	rec := buildPermissionAuditRecord(pw.taskID, pw.auditTaskSnapshot(), req, sandbox.AuditEventTypePermissionDecision, decision, reason, map[string]any{
		"tool_name":    req.ToolTitle,
		"tool_kind":    req.ToolKind,
		"canonical_op": req.CanonicalOp,
		"decision":     decision,
		"source":       string(source),
		"reason":       reason,
		"read_only":    isReadOnlyToolKind(req.ToolKind),
		"req_id":       req.ReqID,
		"tool_use_id":  req.ToolCallID,
	})
	return pw.persistAudit(rec)
}

func (pw *PermissionWire) logAuditFailure(req agent.PermissionRequest, err error) {
	if pw == nil || err == nil {
		return
	}
	pw.logger.Error("sandbox audit write failed",
		zap.String("task", pw.taskID),
		zap.String("req", req.ReqID),
		zap.String("error", sandbox.SanitizeAuditTextForLog(err.Error(), 300)),
	)
}

func (pw *PermissionWire) failClosedAudit(req agent.PermissionRequest, err error) {
	if pw == nil {
		return
	}
	pw.logAuditFailure(req, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = pw.adapter.Deny(ctx, req.ReqID)
	cancel()
	pw.rememberSettled(req.ReqID, req.ToolTitle, req.ToolKind, recipesFromPermission(req), PermResolveDenied, false)
	pw.emitDecisionForReq(req, model.PermissionDecisionPolicyDeny, model.DenialSourcePolicy, "audit_write_failed")
}
