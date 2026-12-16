package sandbox

import (
	"strings"
	"time"

	"pieqi/internal/model"
)

const (
	AuditEventTypeToolInvocation       = "tool_invocation"
	AuditEventTypePermissionEvaluation = "permission_evaluation"
	AuditEventTypePermissionDecision   = "permission_decision"
	AuditEventTypeCheck                = "check"
	AuditEventTypeGrant                = "grant"
	AuditEventTypeRevoke               = "revoke"
	AuditEventTypeToolDenial           = "tool_denial"
	AuditEventTypeRetentionCleanup     = "retention_cleanup"
	AuditEventTypeExport               = "audit_export"

	WFP5157EventID             = 5157
	AuditEventTypeWFP5157OptIn = "wfp_5157_opt_in"
	WFP5157OptInReservedNote   = "reserved for opt-in WFP 5157 diagnostics only; never collected by default; absence of 5157 does not mean network was not denied"
)

type ToolDenialClassification struct {
	Matched    bool               `json:"matched"`
	Probe      string             `json:"probe,omitempty"`
	ReasonCode string             `json:"reason_code,omitempty"`
	Source     model.DenialSource `json:"denial_source"`
}

type toolDenialPattern struct {
	probe      string
	reasonCode string
	needles    []string
}

var toolBestEffortDenialPatterns = []toolDenialPattern{
	{
		probe:      "socket_access_denied_10013",
		reasonCode: "tool_best_effort_socket_access_denied",
		needles:    []string{"accessdenied:10013", "os error 10013", "wsaeacces", "wsa_eacces", "10013"},
	},
	{
		probe:      "network_connect_failed",
		reasonCode: "tool_best_effort_connect_failed",
		needles: []string{
			"curl: (7)", "curl error 7", "could not connect", "failed to connect",
			"connection refused", "connectex", "wsaeconnrefused",
			"no connection could be made", "unable to connect to the remote server",
			"winhttpexception", "network is unreachable", "host is unreachable",
		},
	},
	{
		probe:      "access_denied_text",
		reasonCode: "tool_best_effort_access_denied",
		needles: []string{
			"access is denied", "access denied", "accessdenied", "permission denied",
			"operation not permitted", "eacces", "eperm",
		},
	},
	{
		probe:      "srt_stderr",
		reasonCode: "tool_best_effort_srt_stderr",
		needles:    []string{"srt-win", "sandbox-runtime", "sandbox_runtime"},
	},
}

func ClassifyToolDenialText(text string, exitCode int) ToolDenialClassification {
	lower := strings.ToLower(text)
	for _, p := range toolBestEffortDenialPatterns {
		for _, needle := range p.needles {
			if strings.Contains(lower, needle) {
				return ToolDenialClassification{
					Matched:    true,
					Probe:      p.probe,
					ReasonCode: p.reasonCode,
					Source:     model.DenialSourceToolBestEffort,
				}
			}
		}
	}
	return ToolDenialClassification{Source: model.DenialSourceToolBestEffort}
}

type ToolDenialInput struct {
	TaskID        string
	LogicalTaskID string
	Attempt       int
	ToolName      string
	ToolKind      string
	CanonicalOp   string
	Operation     string
	Stderr        string
	ErrorText     string
	Command       string
	URL           string
	ErrorCode     string
	ExitCode      int
}

func NewToolBestEffortAuditRecord(in ToolDenialInput) (AuditRecord, bool) {
	text := in.Stderr + "\n" + in.ErrorText + "\n" + in.ErrorCode
	cls := ClassifyToolDenialText(text, in.ExitCode)
	if !cls.Matched {
		return AuditRecord{}, false
	}
	attempt := in.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	op := strings.TrimSpace(in.Operation)
	if op == "" {
		op = "connect"
	}
	logical := strings.TrimSpace(in.LogicalTaskID)
	if logical == "" {
		logical = strings.TrimSpace(in.TaskID)
	}
	principal := ""
	if strings.TrimSpace(in.TaskID) != "" {
		principal = AttemptPrincipal(in.TaskID, attempt)
	}
	payload := map[string]any{
		"classification":   "tool_best_effort",
		"authoritative_os": false,
		"probe":            cls.Probe,
		"note":             "tool-layer best-effort classification; not OS audit evidence; absence of WFP 5157 does not mean network was not denied",
	}
	if strings.TrimSpace(in.ToolName) != "" {
		payload["tool_name"] = in.ToolName
	}
	if strings.TrimSpace(in.ToolKind) != "" {
		payload["tool_kind"] = in.ToolKind
	}
	if strings.TrimSpace(in.CanonicalOp) != "" {
		payload["canonical_op"] = in.CanonicalOp
	}
	payload["operation"] = op
	if in.ExitCode != 0 {
		payload["exit_code"] = in.ExitCode
	}
	if strings.TrimSpace(in.ErrorCode) != "" {
		payload["error_code"] = RedactAuditString(in.ErrorCode)
	}
	if strings.TrimSpace(in.Command) != "" {
		payload["command"] = in.Command
	}
	if strings.TrimSpace(in.Stderr) != "" {
		payload["stderr"] = in.Stderr
	}
	if strings.TrimSpace(in.ErrorText) != "" {
		payload["error_text"] = in.ErrorText
	}
	rec := AuditRecord{
		EventType:     AuditEventTypeToolDenial,
		Source:        model.DenialSourceToolBestEffort,
		Timestamp:     time.Now().UTC().Format(time.RFC3339Nano),
		LogicalTaskID: logical,
		TaskID:        strings.TrimSpace(in.TaskID),
		Attempt:       attempt,
		Principal:     principal,
		Resource:      in.URL,
		Operation:     op,
		Verdict:       "deny",
		ReasonCode:    cls.ReasonCode,
		PolicyVersion: PolicyVersion,
		Payload:       payload,
	}
	rec = RedactAuditRecord(rec)
	return rec, true
}

func RecordToolBestEffort(sink AuditSink, in ToolDenialInput) (AuditRecord, bool, error) {
	rec, matched := NewToolBestEffortAuditRecord(in)
	if !matched {
		return AuditRecord{}, false, nil
	}
	if sink == nil {
		return rec, true, nil
	}
	if err := sink.Record(rec); err != nil {
		return rec, true, &AuditError{Code: AuditCodeWriteFailed, EventType: AuditEventTypeToolDenial, Err: err}
	}
	return rec, true, nil
}

func RecordToolBestEffortAsync(sink AuditSink, in ToolDenialInput) (AuditRecord, bool, error) {
	rec, matched := NewToolBestEffortAuditRecord(in)
	if !matched {
		return AuditRecord{}, false, nil
	}
	if sink == nil {
		return rec, true, nil
	}
	if async, ok := sink.(AsyncAuditSink); ok {
		if err := async.Enqueue(rec); err != nil {
			return rec, true, err
		}
		return rec, true, nil
	}
	if err := sink.Record(rec); err != nil {
		return rec, true, &AuditError{Code: AuditCodeWriteFailed, EventType: AuditEventTypeToolDenial, Err: err}
	}
	return rec, true, nil
}

func SanitizeAuditTextForLog(text string, maxRunes int) string {
	s := RedactAuditString(text)
	if maxRunes <= 0 {
		maxRunes = 2000
	}
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}
