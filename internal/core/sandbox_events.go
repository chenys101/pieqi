package core

import (
	"encoding/json"
	"strings"
	"time"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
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

func (pw *PermissionWire) emitInvocationForReq(req agent.PermissionRequest) {
	if pw == nil || pw.store == nil || pw.taskID == "" {
		return
	}
	payload := toolInvocationFromPermissionRequest(req)
	_, _ = pw.store.Update(pw.taskID, func(t *model.Task) bool {
		return appendToolInvocationEvent(t, pw.store, payload)
	})
}

func (pw *PermissionWire) emitEvaluationForReq(req agent.PermissionRequest, verdict sandbox.Verdict, reason string) {
	pw.emitTaskEvent(model.TaskEvent{
		Type:      model.EventPermissionEvaluation,
		ToolName:  req.ToolTitle,
		ToolUseID: req.ToolCallID,
		Input: eventPayload(model.PermissionEvaluationPayload{
			ReqID:         req.ReqID,
			ToolUseID:     req.ToolCallID,
			ToolName:      req.ToolTitle,
			ToolKind:      req.ToolKind,
			CanonicalOp:   req.CanonicalOp,
			Resources:     append([]string(nil), req.Resources...),
			ParserVersion: req.ParserVersion,
			Unclassified:  req.Unclassified,
			Verdict:       verdict.String(),
			Reason:        reason,
			ReadOnly:      isReadOnlyToolKind(req.ToolKind),
			DenialSource:  model.DenialSourcePolicy,
		}),
	})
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
