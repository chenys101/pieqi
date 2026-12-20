package sandbox

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// G3-C opt-in 覆盖率诊断（Advanced Audit + SACL + 4656 Failure）。
//
// 边界（不可放宽）：
//   - 仅 opt-in 诊断：sandbox.g3c_audit.enabled 默认 false；关闭时不产生任何额外审计记录；
//   - 覆盖率记录写入 sandbox_audit_events，event_type=g3c_coverage，denial_source=policy；
//   - 记录的是「探针/诊断覆盖率」，不是 OS 拒绝事件，也不是权威 OS 来源；
//     永不产出 windows_wfp_audit / windows_audit / network_proxy 伪事件，不替代 G3-A/G3-B1；
//   - 不保存敏感路径明文、不保存原始 4656 事件内容；只保存枚举/计数/脱敏后的短码；
//   - 写失败不阻断业务（opt-in 诊断非阻断），但必须通过 Recorder.Health() 与告警日志可见。

const (
	AuditEventTypeG3CCoverage = "g3c_coverage"

	G3CCoverageVersion       = "g3c-coverage-v1"
	G3CAuditEventID4656      = 4656
	G3CCoverageSourceChannel = "g3c_optin"
	G3CCoverageDefaultProbe  = "handle_open_4656_failure"
	G3CCoverageNote          = "opt-in diagnostic coverage only; not an OS denial event; not G3-A/G3-B evidence; absence of 4656 Failure does not mean access was not denied"
	G3CCoveragePolicyDefault = "Object Access"
	G3CCoverageSubcatDefault = "File System"
)

// G3CCoverageStatus 覆盖率结论枚举。
type G3CCoverageStatus string

const (
	G3CCoverageStatusCovered    G3CCoverageStatus = "covered"
	G3CCoverageStatusNotCovered G3CCoverageStatus = "not_covered"
	G3CCoverageStatusSkipped    G3CCoverageStatus = "skipped"
	G3CCoverageStatusError      G3CCoverageStatus = "error"
)

// G3CCoverageInput 一次 G3-C 覆盖率诊断输入。
// 只接受枚举/计数/短码，不接受路径或原始事件内容（避免敏感明文入库）。
type G3CCoverageInput struct {
	TaskID        string
	LogicalTaskID string
	Attempt       int

	Status     G3CCoverageStatus
	Probe      string
	SkipReason string

	AuditPolicy      string
	AuditSubcategory string
	SampleCount      int
	CoveredCount     int
	PolicyEnabled    bool
	SaclConfigured   bool
}

// G3CCoverageHealth 覆盖率记录健康状态（非阻断写入失败可观测）。
type G3CCoverageHealth struct {
	Enabled       bool   `json:"enabled"`
	Attempts      int64  `json:"attempts"`
	Recorded      int64  `json:"recorded"`
	Failures      int64  `json:"failures"`
	Degraded      bool   `json:"degraded"`
	LastError     string `json:"last_error,omitempty"`
	LastFailureAt string `json:"last_failure_at,omitempty"`
}

// G3CCoverageStats 覆盖率查询统计（按 g3c_status 与样本数汇总）。
type G3CCoverageStats struct {
	Total              int    `json:"total"`
	Covered            int    `json:"covered"`
	NotCovered         int    `json:"not_covered"`
	Skipped            int    `json:"skipped"`
	Error              int    `json:"error"`
	SampleCount        int    `json:"sample_count"`
	CoveredSampleCount int    `json:"covered_sample_count"`
	LastTimestamp      string `json:"last_ts,omitempty"`
}

// NewG3CCoverageAuditRecord 构造一条脱敏后的 g3c_coverage 审计记录。
// 非法输入返回 *AuditError{Code: audit_invalid_record}。
func NewG3CCoverageAuditRecord(in G3CCoverageInput) (AuditRecord, error) {
	status := G3CCoverageStatus(strings.ToLower(strings.TrimSpace(string(in.Status))))
	switch status {
	case G3CCoverageStatusCovered, G3CCoverageStatusNotCovered, G3CCoverageStatusSkipped, G3CCoverageStatusError:
	default:
		return AuditRecord{}, &AuditError{
			Code:      AuditCodeInvalidRecord,
			EventType: AuditEventTypeG3CCoverage,
			Detail:    "invalid g3c coverage status",
		}
	}
	if in.SampleCount < 0 || in.CoveredCount < 0 || in.CoveredCount > in.SampleCount {
		return AuditRecord{}, &AuditError{
			Code:      AuditCodeInvalidRecord,
			EventType: AuditEventTypeG3CCoverage,
			Detail:    "invalid g3c coverage sample counts",
		}
	}
	probe := sanitizeG3CCode(in.Probe, 120)
	if probe == "" {
		probe = G3CCoverageDefaultProbe
	}
	skipReason := sanitizeG3CCode(in.SkipReason, 160)
	policy := sanitizeG3CCode(in.AuditPolicy, 80)
	if policy == "" {
		policy = G3CCoveragePolicyDefault
	}
	subcat := sanitizeG3CCode(in.AuditSubcategory, 80)
	if subcat == "" {
		subcat = G3CCoverageSubcatDefault
	}
	attempt := in.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	taskID := strings.TrimSpace(in.TaskID)
	logical := strings.TrimSpace(in.LogicalTaskID)
	if logical == "" {
		logical = taskID
	}
	principal := ""
	if taskID != "" {
		principal = AttemptPrincipal(taskID, attempt)
	}
	payload := map[string]any{
		"g3c_coverage_version":  G3CCoverageVersion,
		"g3c_status":            string(status),
		"g3c_probe":             probe,
		"g3c_audit_policy":      policy,
		"g3c_audit_subcategory": subcat,
		"g3c_event_id":          G3CAuditEventID4656,
		"g3c_result":            "failure",
		"g3c_sample_count":      in.SampleCount,
		"g3c_covered_count":     in.CoveredCount,
		"g3c_policy_enabled":    in.PolicyEnabled,
		"g3c_sacl_configured":   in.SaclConfigured,
		"g3c_authoritative_os":  false,
		"g3c_note":              G3CCoverageNote,
	}
	if skipReason != "" {
		payload["g3c_skip_reason"] = skipReason
	}
	rec := AuditRecord{
		EventType:       AuditEventTypeG3CCoverage,
		Source:          model.DenialSourcePolicy,
		SourceChannel:   G3CCoverageSourceChannel,
		Timestamp:       time.Now().UTC().Format(time.RFC3339Nano),
		LogicalTaskID:   logical,
		TaskID:          taskID,
		Attempt:         attempt,
		Principal:       principal,
		Operation:       "g3c_coverage",
		Verdict:         "observe",
		ReasonCode:      "g3c_coverage_" + string(status),
		PolicyVersion:   "v5",
		ParserVersion:   G3CCoverageVersion,
		Backend:         "host",
		ContractVersion: "v5",
		Payload:         payload,
	}
	return RedactAuditRecord(rec), nil
}

// sanitizeG3CCode 把短码限制为脱敏、无路径/无控制字符的安全文本；路径样字符串只留摘要。
func sanitizeG3CCode(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	s = RedactAuditString(s)
	if strings.ContainsAny(s, "/\\") || strings.Contains(s, "://") {
		return AuditDigest(s)
	}
	if maxRunes <= 0 {
		maxRunes = 120
	}
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "..."
	}
	return s
}

// G3CCoverageRecorder 非阻断的 G3-C 覆盖率记录器。
// 默认 enabled=false 时不产生任何审计写入；启用时写失败只记健康与告警，不返回错误阻断调用方。
type G3CCoverageRecorder struct {
	enabled bool
	sink    AuditSink
	logger  *zap.Logger

	mu            sync.Mutex
	attempts      int64
	recorded      int64
	failures      int64
	degraded      bool
	lastError     string
	lastFailureAt string
}

// NewG3CCoverageRecorder 构造覆盖率记录器；logger 为空时使用 Nop。
func NewG3CCoverageRecorder(enabled bool, sink AuditSink, logger *zap.Logger) *G3CCoverageRecorder {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &G3CCoverageRecorder{enabled: enabled, sink: sink, logger: logger}
}

func (r *G3CCoverageRecorder) Enabled() bool {
	return r != nil && r.enabled
}

// Record 记录一条覆盖率诊断；返回 (记录, 是否已入通道)。
// 任何失败（非法输入/sink 未配置/写失败/队列满）都不阻断业务，只更新 Health 并打脱敏 warn 日志。
func (r *G3CCoverageRecorder) Record(in G3CCoverageInput) (AuditRecord, bool) {
	if r == nil || !r.enabled {
		return AuditRecord{}, false
	}
	r.mu.Lock()
	r.attempts++
	r.mu.Unlock()

	rec, err := NewG3CCoverageAuditRecord(in)
	if err != nil {
		r.noteFailure(err.Error())
		return AuditRecord{}, false
	}
	if r.sink == nil {
		r.noteFailure("audit sink not configured")
		return rec, false
	}
	var writeErr error
	if async, ok := r.sink.(AsyncAuditSink); ok {
		writeErr = async.Enqueue(rec)
	} else {
		writeErr = r.sink.Record(rec)
	}
	if writeErr != nil {
		r.noteFailure(writeErr.Error())
		return rec, false
	}
	r.mu.Lock()
	r.recorded++
	r.mu.Unlock()
	return rec, true
}

func (r *G3CCoverageRecorder) noteFailure(detail string) {
	safe := RedactAuditString(detail)
	if len(safe) > 300 {
		safe = safe[:300]
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	r.mu.Lock()
	r.failures++
	r.degraded = true
	r.lastError = safe
	r.lastFailureAt = now
	r.mu.Unlock()
	r.logger.Warn("sandbox g3c coverage audit failed",
		zap.String("event_type", AuditEventTypeG3CCoverage),
		zap.String("error", safe))
}

// Health 返回健康快照（不阻塞在 sink 写入上）。
func (r *G3CCoverageRecorder) Health() G3CCoverageHealth {
	if r == nil {
		return G3CCoverageHealth{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return G3CCoverageHealth{
		Enabled:       r.enabled,
		Attempts:      r.attempts,
		Recorded:      r.recorded,
		Failures:      r.failures,
		Degraded:      r.degraded,
		LastError:     r.lastError,
		LastFailureAt: r.lastFailureAt,
	}
}

// SummarizeG3CCoverage 汇总 g3c_coverage 记录（忽略其它 event_type）。
func SummarizeG3CCoverage(events []AuditRecord) G3CCoverageStats {
	var stats G3CCoverageStats
	for _, rec := range events {
		if rec.EventType != AuditEventTypeG3CCoverage {
			continue
		}
		stats.Total++
		switch payloadString(rec.Payload, "g3c_status") {
		case string(G3CCoverageStatusCovered):
			stats.Covered++
		case string(G3CCoverageStatusNotCovered):
			stats.NotCovered++
		case string(G3CCoverageStatusSkipped):
			stats.Skipped++
		case string(G3CCoverageStatusError):
			stats.Error++
		}
		stats.SampleCount += payloadInt(rec.Payload, "g3c_sample_count")
		stats.CoveredSampleCount += payloadInt(rec.Payload, "g3c_covered_count")
		if rec.Timestamp > stats.LastTimestamp {
			stats.LastTimestamp = rec.Timestamp
		}
	}
	return stats
}

func payloadString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	switch v := payload[key].(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	default:
		return ""
	}
}

func payloadInt(payload map[string]any, key string) int {
	if payload == nil {
		return 0
	}
	switch v := payload[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	default:
		return 0
	}
}

// G3CCoverageStats 查询审计库中的 g3c_coverage 记录并汇总（可按 task_id 过滤）。
func (s *AuditStore) G3CCoverageStats(taskID string) (G3CCoverageStats, error) {
	var all []AuditRecord
	after := int64(0)
	for {
		page, err := s.Query(AuditQuery{
			TaskID:    taskID,
			EventType: AuditEventTypeG3CCoverage,
			AfterSeq:  after,
			Limit:     AuditMaxQueryLimit,
		})
		if err != nil {
			return G3CCoverageStats{}, err
		}
		all = append(all, page.Events...)
		if !page.HasMore || len(page.Events) == 0 {
			break
		}
		after = page.NextCursor
	}
	return SummarizeG3CCoverage(all), nil
}
