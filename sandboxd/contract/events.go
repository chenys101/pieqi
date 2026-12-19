package contract

import (
	"fmt"
	"strings"
	"time"
)

// DenialSource 拒绝/判定来源（字符串与 internal/model.DenialSource 完全一致，对齐 M2-12 schema）。
//
// tool_best_effort 永不升级为权威 OS 事件；sandboxd 的 OS ACL 拒绝没有结构化 OS 事件时
// 只能标 tool_best_effort（或策略层自研判定标 policy），绝不伪造 windows_audit /
// network_proxy / 历史误名 windows_wfp_audit。
type DenialSource string

const (
	DenialSourcePolicy         DenialSource = "policy"
	DenialSourceNetworkProxy   DenialSource = "network_proxy"
	DenialSourceWindowsAudit   DenialSource = "windows_audit"
	DenialSourceToolBestEffort DenialSource = "tool_best_effort"
)

// DenialSourceWindowsWFPAuditForbidden 仅用于显式拒绝的历史误名（不在冻结枚举中）。
const DenialSourceWindowsWFPAuditForbidden DenialSource = "windows_wfp_audit"

// IsAuthoritativeOS 报告来源是否权威 OS 事件；tool_best_effort 永不升级。
func (d DenialSource) IsAuthoritativeOS() bool {
	return d == DenialSourceWindowsAudit || d == DenialSourceNetworkProxy
}

// NormalizeDenialSource 对齐 internal/model：空值按 policy；未知值按 tool_best_effort。
func NormalizeDenialSource(d DenialSource) DenialSource {
	switch d {
	case DenialSourcePolicy, DenialSourceNetworkProxy, DenialSourceWindowsAudit, DenialSourceToolBestEffort:
		return d
	case "":
		return DenialSourcePolicy
	default:
		return DenialSourceToolBestEffort
	}
}

// ValidateDenialSource 线格式只接受冻结枚举四个值（不自动把 windows_wfp_audit 等改名洗白）。
func ValidateDenialSource(d DenialSource) *WireError {
	switch d {
	case DenialSourcePolicy, DenialSourceNetworkProxy, DenialSourceWindowsAudit, DenialSourceToolBestEffort:
		return nil
	case DenialSourceWindowsWFPAuditForbidden:
		return NewError(CodeInvalidDenialSource, "windows_wfp_audit is not a frozen DenialSource; use tool_best_effort for best-effort ACL/network inference")
	default:
		return NewError(CodeInvalidDenialSource, fmt.Sprintf("unknown denial_source %q", d))
	}
}

// Event 事件 wire 结构（字段对齐 M2-12 AuditRecord / M0-0 §3 schema；M5-1 入库时映射为 sandbox_audit_events 行）。
type Event struct {
	Seq             uint64        `json:"seq"`
	EventID         string        `json:"event_id"`
	TS              string        `json:"ts"`
	EventType       string        `json:"event_type"`
	DenialSource    DenialSource  `json:"denial_source"`
	LogicalTaskID   string        `json:"logical_task_id,omitempty"`
	TaskID          string        `json:"task_id,omitempty"`
	Attempt         int           `json:"attempt,omitempty"`
	Principal       string        `json:"principal,omitempty"`
	Resource        EventResource `json:"resource,omitempty"`
	Operation       string        `json:"operation,omitempty"`
	Verdict         string        `json:"verdict,omitempty"`
	ReasonCode      string        `json:"reason_code,omitempty"`
	LeaseID         string        `json:"lease_id,omitempty"`
	AppliedRevision uint64        `json:"applied_revision,omitempty"`
	PolicyVersion   string        `json:"policy_version,omitempty"`
	ParserVersion   string        `json:"parser_version,omitempty"`
	Backend         string        `json:"backend,omitempty"`
	ContractVersion string        `json:"contract_version,omitempty"`
	Enforcement     string        `json:"enforcement,omitempty"`
	Detection       string        `json:"detection,omitempty"`
	Guarantee       string        `json:"guarantee,omitempty"`
}

// EventResource 事件资源模型（M0-0 path/network 两种形状）。
type EventResource struct {
	Kind     string `json:"kind,omitempty"`
	Value    string `json:"value,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
}

// 事件类型常量（至少覆盖 M0-0 冻结集合；sandboxd 自研策略事件为 check/grant/revoke）。
const (
	EventTypeToolInvocation       = "tool_invocation"
	EventTypePermissionEvaluation = "permission_evaluation"
	EventTypePermissionDecision   = "permission_decision"
	EventTypeCheck                = "check"
	EventTypeGrant                = "grant"
	EventTypeRevoke               = "revoke"
	EventTypeNetworkDeny          = "network_deny"
	EventTypeACLDenial            = "acl_denial"
	EventTypeExecDenied           = "exec_denied"
)

// ValidateEvent 校验事件：seq/ts/id/source 必填；ACL 拒绝不得伪装权威 OS 来源。
func ValidateEvent(ev Event) *WireError {
	if ev.Seq == 0 {
		return NewError(CodeInvalidRequest, "event.seq must be > 0")
	}
	if strings.TrimSpace(ev.EventID) == "" {
		return NewError(CodeInvalidRequest, "event.event_id is required")
	}
	if strings.TrimSpace(ev.EventType) == "" {
		return NewError(CodeInvalidRequest, "event.event_type is required")
	}
	if _, err := time.Parse(time.RFC3339Nano, ev.TS); err != nil {
		return NewError(CodeInvalidRequest, "event.ts must be RFC3339Nano: "+err.Error())
	}
	if werr := ValidateDenialSource(ev.DenialSource); werr != nil {
		return werr
	}
	if ev.EventType == EventTypeACLDenial && ev.DenialSource.IsAuthoritativeOS() {
		return NewError(CodeInvalidDenialSource,
			"OS ACL denial has no structured OS event; it must be reported as tool_best_effort, never windows_audit/network_proxy")
	}
	return nil
}

// EventsRequest 拉取事件（cursor 为已确认/已消费的 seq；limit 必填 >0 且 <=1000）。
type EventsRequest struct {
	RequestID string `json:"request_id"`
	Cursor    uint64 `json:"cursor"`
	Limit     int    `json:"limit"`
	WaitMS    int    `json:"wait_ms,omitempty"`
}

// ValidateEventsRequest 校验事件拉取请求。
func ValidateEventsRequest(req EventsRequest) *WireError {
	if strings.TrimSpace(req.RequestID) == "" {
		return NewError(CodeInvalidRequest, "events request_id is required")
	}
	if req.Limit <= 0 || req.Limit > 1000 {
		return NewError(CodeInvalidRequest, "events limit must be in 1..1000")
	}
	if req.WaitMS < 0 {
		return NewError(CodeInvalidRequest, "events wait_ms must be >= 0")
	}
	return nil
}

// EventsResult 一页事件：单调 seq、NextCursor、HeadSeq 与 Dropped（异步审计丢弃计数）。
type EventsResult struct {
	RequestID  string     `json:"request_id"`
	OK         bool       `json:"ok"`
	Events     []Event    `json:"events,omitempty"`
	NextCursor uint64     `json:"next_cursor"`
	HeadSeq    uint64     `json:"head_seq"`
	Dropped    uint64     `json:"dropped,omitempty"`
	Error      *WireError `json:"error,omitempty"`
}

// EventsAckRequest 确认消费游标（cursor 只能前进，不能超过 HeadSeq）。
type EventsAckRequest struct {
	RequestID string `json:"request_id"`
	Consumer  string `json:"consumer"`
	Cursor    uint64 `json:"cursor"`
}

// EventsAckResult ack 响应（返回已持久化 ack cursor）。
type EventsAckResult struct {
	RequestID string     `json:"request_id"`
	OK        bool       `json:"ok"`
	AckCursor uint64     `json:"ack_cursor"`
	Error     *WireError `json:"error,omitempty"`
}

// ValidateEventsAck 校验 ack 请求（consumer 必填，cursor <= head）。
func ValidateEventsAck(req EventsAckRequest, headSeq uint64) *WireError {
	if strings.TrimSpace(req.RequestID) == "" {
		return NewError(CodeInvalidRequest, "ack request_id is required")
	}
	if strings.TrimSpace(req.Consumer) == "" {
		return NewError(CodeInvalidRequest, "ack consumer is required")
	}
	if req.Cursor > headSeq {
		return NewError(CodeInvalidRequest, fmt.Sprintf("ack cursor %d > head_seq %d", req.Cursor, headSeq))
	}
	return nil
}

// ValidateEventBatch 校验一批事件：逐条校验 + 相对 prevCursor 的单调/连续性检测。
//
// dropped>0 表示服务端已报告丢失计数，允许 seq 跳跃（但仍须严格递增）；dropped==0 时
// 出现 seq 缺口返回 event_gap_detected（消费者可据此告警/重建 cursor）。
func ValidateEventBatch(prevCursor uint64, events []Event, dropped uint64) *WireError {
	if len(events) == 0 {
		return nil
	}
	prev := prevCursor
	for i, ev := range events {
		if werr := ValidateEvent(ev); werr != nil {
			return werr
		}
		if ev.Seq <= prev {
			return &WireError{
				Code:    CodeEventSequence,
				Message: fmt.Sprintf("event[%d].seq %d is not > previous %d", i, ev.Seq, prev),
			}
		}
		if dropped == 0 && ev.Seq != prev+1 {
			return &WireError{
				Code:    CodeEventGapDetected,
				Message: fmt.Sprintf("event[%d].seq %d: gap after cursor %d (dropped=0)", i, ev.Seq, prev),
			}
		}
		prev = ev.Seq
	}
	return nil
}

// ValidateEventsResult 校验整页响应与 cursor 一致性。
func ValidateEventsResult(prevCursor uint64, res EventsResult) *WireError {
	if res.Error != nil && !res.OK {
		return nil
	}
	if !res.OK {
		return NewError(CodeInvalidRequest, "events result ok=false without error")
	}
	if werr := ValidateEventBatch(prevCursor, res.Events, res.Dropped); werr != nil {
		return werr
	}
	wantNext := prevCursor
	if len(res.Events) > 0 {
		wantNext = res.Events[len(res.Events)-1].Seq
	}
	if res.NextCursor != wantNext {
		return &WireError{
			Code:    CodeEventSequence,
			Message: fmt.Sprintf("next_cursor %d != expected %d", res.NextCursor, wantNext),
		}
	}
	if res.HeadSeq < res.NextCursor {
		return &WireError{
			Code:    CodeEventSequence,
			Message: fmt.Sprintf("head_seq %d < next_cursor %d", res.HeadSeq, res.NextCursor),
		}
	}
	return nil
}
