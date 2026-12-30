package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

const AuditRedactedValue = "[REDACTED]"

var (
	auditKeyValueRe = regexp.MustCompile(`(?i)([A-Za-z0-9_-]*(?:authorization|cookie|x-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|token|secret|password|passwd|pwd|credential|credentials|session[_-]?id|private[_-]?key))(\s*[:=]\s*)("[^"]*"|\x27[^\x27]*\x27|[^\s,;&]+)`)
	auditJSONKVRe   = regexp.MustCompile(`(?i)"(authorization|proxy-authorization|cookie|set-cookie|x-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|token|secret|password|passwd|pwd|credential|credentials|session[_-]?id|private[_-]?key)"(\s*:\s*)"[^"]*"`)
	auditAuthRe     = regexp.MustCompile(`(?i)\b(Bearer|Basic|Negotiate)\s+[A-Za-z0-9._~+/=-]{4,}`)
	auditTokenRe    = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{16,}\b|\bsk-[A-Za-z0-9_-]{12,}\b|\bxox[baprs]-[A-Za-z0-9-]{10,}\b|\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	auditURLRe      = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s"\x27<>]+`)
)

// RedactAuditString 对任意文本做敏感值脱敏（命令/stderr/错误/URL/键值）。
func RedactAuditString(s string) string {
	if s == "" {
		return ""
	}
	out := auditURLRe.ReplaceAllStringFunc(s, sanitizeAuditURL)
	out = auditJSONKVRe.ReplaceAllString(out, `"$1"$2"[REDACTED]"`)
	out = auditKeyValueRe.ReplaceAllString(out, `$1$2[REDACTED]`)
	out = auditAuthRe.ReplaceAllString(out, `$1 [REDACTED]`)
	out = auditTokenRe.ReplaceAllString(out, AuditRedactedValue)
	return out
}

func sanitizeAuditURL(raw string) string {
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			return raw[:i] + "[REDACTED]"
		}
		return raw
	}
	u.User = nil
	hadQuery := u.RawQuery != ""
	hadFragment := u.Fragment != ""
	u.RawQuery = ""
	u.Fragment = ""
	base := u.String()
	base = auditTokenRe.ReplaceAllString(base, AuditRedactedValue)
	if hadQuery {
		base += "?[REDACTED]"
	}
	if hadFragment {
		base += "#[REDACTED]"
	}
	return base
}

// AuditDigest 返回 "sha256:<hex>" 摘要（仅摘要存储，不保留原文）。
func AuditDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// SummarizeAuditResource 生成资源路径/URL 摘要：去 home 前缀、脱敏、限长并附 hash 前缀。
func SummarizeAuditResource(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) >= 9 && raw[len(raw)-9] == 35 && isHex8(raw[len(raw)-8:]) {
		return raw
	}
	safe := RedactAuditString(raw)
	if home, err := os.UserHomeDir(); err == nil && home != "" && len(home) > 1 {
		norm := strings.ReplaceAll(safe, "\\", "/")
		homeNorm := strings.ReplaceAll(home, "\\", "/")
		norm = strings.ReplaceAll(norm, homeNorm, "~")
		safe = norm
	}
	if utf8.RuneCountInString(safe) > 160 {
		r := []rune(safe)
		safe = string(r[:160]) + "…"
	}
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%s#%s", safe, hex.EncodeToString(sum[:4]))
}

var auditPayloadAllowedKeys = map[string]struct{}{
	"tool_name": {}, "tool_kind": {}, "canonical_op": {}, "operation": {},
	"resources": {}, "resource": {}, "resource_kind": {},
	"parser_version": {}, "unclassified": {}, "read_only": {},
	"verdict": {}, "reason": {}, "reason_code": {}, "source": {},
	"decision": {}, "request_id": {}, "req_id": {}, "tool_use_id": {},
	"policy_version": {}, "lease_id": {}, "applied_revision": {},
	"backend": {}, "contract_version": {},
	"enforcement": {}, "detection": {}, "guarantee": {}, "git_layout": {},
	"residual_risk": {}, "phase": {}, "detail": {}, "refs": {}, "ref_count": {},
	"violations": {}, "ref": {}, "before": {}, "after": {}, "change": {},
	"classification": {}, "authoritative_os": {}, "note": {}, "probe": {},
	"error_code": {}, "exit_code": {}, "command_sha256": {}, "stderr_sha256": {},
	"stdout_sha256": {}, "env_sha256": {}, "headers_sha256": {}, "url_sha256": {},
	"input_sha256": {}, "raw_sha256": {}, "error_sha256": {}, "trigger": {},
	"audited_action": {}, "cleanup_deleted": {}, "cleanup_cutoff": {},
	"cleanup_retained_unacked": {}, "cleanup_retained_active": {},
	"cleanup_retained_recent": {}, "retention_days": {}, "export_count": {},
	"export_format": {}, "export_filter": {}, "query_kind": {}, "query_cursor": {},
	"query_limit": {}, "summary": {}, "omitted_field_count": {},
	"g3c_coverage_version": {}, "g3c_status": {}, "g3c_probe": {},
	"g3c_skip_reason": {}, "g3c_audit_policy": {}, "g3c_audit_subcategory": {},
	"g3c_event_id": {}, "g3c_result": {}, "g3c_sample_count": {},
	"g3c_covered_count": {}, "g3c_policy_enabled": {}, "g3c_sacl_configured": {},
	"g3c_authoritative_os": {}, "g3c_note": {},
	// M5-6：doctor_check 结构化记录（doctor 侧已脱敏，入库仍走本白名单/递归脱敏）。
	"doctor_version": {}, "checked_at": {}, "health": {}, "cached": {}, "force": {},
	// 员工 P1-B：任务级 MCP 只读白名单审计（工具清单与来源）。
	"mcp_readonly_tools": {}, "mcp_readonly_source": {}, "mcp_rejected_servers": {},
	"canceled": {}, "duration_ms": {}, "checks": {}, "warnings": {}, "backend_version": {},
}

var auditDigestOnlyKeys = map[string]string{
	"command": "command_sha256", "cmd": "command_sha256",
	"stderr": "stderr_sha256", "stderr_text": "stderr_sha256",
	"stdout": "stdout_sha256", "env": "env_sha256", "environment": "env_sha256",
	"headers": "headers_sha256", "url": "url_sha256", "input": "input_sha256",
	"raw_input": "raw_sha256", "error": "error_sha256", "error_text": "error_sha256",
	"message": "error_sha256",
}

// RedactAuditRecord 返回脱敏后的副本（不修改调用方入参的 map/slice）。
func RedactAuditRecord(rec AuditRecord) AuditRecord {
	out := rec
	out.ReasonCode = RedactAuditString(out.ReasonCode)
	out.Operation = RedactAuditString(out.Operation)
	out.Principal = RedactAuditString(out.Principal)
	if rec.Resource != "" {
		out.Resource = SummarizeAuditResource(rec.Resource)
	}
	out.Payload = sanitizeAuditPayload(rec.Payload)
	return out
}

func sanitizeAuditPayload(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	omitted := 0
	for k, v := range in {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			omitted++
			continue
		}
		if digestKey, ok := auditDigestOnlyKeys[lk]; ok {
			out[digestKey] = AuditDigest(auditValueForDigest(v))
			continue
		}
		if _, ok := auditPayloadAllowedKeys[lk]; !ok {
			omitted++
			continue
		}
		switch lk {
		case "resources":
			out["resources"] = summarizeAuditResources(v)
		case "resource":
			out["resource"] = summarizeResourceValue(v)
		case "refs":
			out["refs"] = sanitizeRefs(v)
		case "violations":
			out["violations"] = sanitizeViolations(v)
		case "detail":
			out["detail"] = sanitizeScalarString(v)
		case "checks", "warnings", "summary":
			out[lk] = sanitizeAuditNestedValue(v)
		default:
			out[lk] = sanitizeAuditPayloadValue(v)
		}
	}
	if omitted > 0 {
		out["omitted_field_count"] = omitted
	}
	return out
}

func auditValueForDigest(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}

// sanitizeAuditNestedValue 递归脱敏/限长嵌套结构（doctor_check 的 checks/warnings/summary）。
func sanitizeAuditNestedValue(v any) any {
	switch x := v.(type) {
	case string:
		return sanitizeScalarString(x)
	case bool, float64, float32, int, int64, uint64, json.Number, nil:
		return x
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, sanitizeAuditNestedValue(e))
		}
		return out
	case []string:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, sanitizeScalarString(e))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[RedactAuditString(k)] = sanitizeAuditNestedValue(val)
		}
		return out
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return sanitizeScalarString(fmt.Sprint(x))
		}
		var decoded any
		if json.Unmarshal(b, &decoded) == nil {
			return sanitizeAuditNestedValue(decoded)
		}
		return sanitizeScalarString(string(b))
	}
}

func sanitizeScalarString(v any) any {
	s, ok := v.(string)
	if !ok {
		return sanitizeAuditPayloadValue(v)
	}
	s = RedactAuditString(s)
	if utf8.RuneCountInString(s) > 512 {
		r := []rune(s)
		s = string(r[:512]) + "…"
	}
	return s
}

func sanitizeAuditPayloadValue(v any) any {
	switch x := v.(type) {
	case string:
		return sanitizeScalarString(x)
	case bool, float64, float32, int, int64, uint64, json.Number, nil:
		return x
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, sanitizeAuditPayloadValue(e))
		}
		return out
	case []string:
		out := make([]any, 0, len(x))
		for _, e := range x {
			out = append(out, sanitizeScalarString(e))
		}
		return out
	default:
		return AuditDigest(auditValueForDigest(x))
	}
}

func summarizeAuditResources(v any) []string {
	var out []string
	switch x := v.(type) {
	case []string:
		for _, s := range x {
			out = append(out, SummarizeAuditResource(s))
		}
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, SummarizeAuditResource(s))
			} else {
				out = append(out, AuditDigest(auditValueForDigest(e)))
			}
		}
	case string:
		out = append(out, SummarizeAuditResource(x))
	default:
		if v != nil {
			out = append(out, AuditDigest(auditValueForDigest(v)))
		}
	}
	return out
}

func summarizeResourceValue(v any) string {
	if s, ok := v.(string); ok {
		return SummarizeAuditResource(s)
	}
	if v == nil {
		return ""
	}
	return AuditDigest(auditValueForDigest(v))
}

func sanitizeRefs(v any) map[string]string {
	out := map[string]string{}
	switch x := v.(type) {
	case map[string]string:
		for k, val := range x {
			out[RedactAuditString(k)] = RedactAuditString(val)
		}
	case map[string]any:
		for k, val := range x {
			out[RedactAuditString(k)] = RedactAuditString(fmt.Sprint(val))
		}
	}
	return out
}

func sanitizeViolations(v any) []any {
	var out []any
	switch x := v.(type) {
	case []W2Violation:
		for _, e := range x {
			out = append(out, map[string]any{
				"ref":    RedactAuditString(e.Ref),
				"before": RedactAuditString(e.Before),
				"after":  RedactAuditString(e.After),
				"change": RedactAuditString(e.Change),
			})
		}
	case []map[string]any:
		for _, e := range x {
			out = append(out, sanitizeViolationMap(e))
		}
	case []any:
		for _, e := range x {
			if m, ok := e.(map[string]any); ok {
				out = append(out, sanitizeViolationMap(m))
			} else {
				out = append(out, sanitizeScalarString(e))
			}
		}
	}
	return out
}

func sanitizeViolationMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"ref", "before", "after", "change"} {
		if val, ok := m[k]; ok {
			out[k] = RedactAuditString(fmt.Sprint(val))
		}
	}
	return out
}

func isHex8(s string) bool {
	if len(s) != 8 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 48 && c <= 57) || (c >= 97 && c <= 102)) {
			return false
		}
	}
	return true
}
