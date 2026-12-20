package sandbox

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"pieqi/internal/model"
)

// 宿主独立审计记录接口（M2-6b / M2-12a / M2-12b）。
//
// 不依赖 Git reflog；持久化到独立 SQLite 库（sandbox_audit_events，WAL + synchronous=FULL）
// 见 audit_store.go。仅提供应用层 append-only 约定与单写者锁，**不宣称防篡改/合规不可抵赖**：
// 宿主账户可改写库文件；它不是完整事件平台，也不替代 OS 审计。

// AuditRecord 一条追加写审计记录（字段对齐 M0-0 §9.2 的子集，并补充 M2-12 需要的来源/时间去重字段）。
type AuditRecord struct {
	Seq             uint64             `json:"seq,omitempty"`
	EventID         string             `json:"event_id,omitempty"`
	Timestamp       string             `json:"ts"`
	IngestTime      string             `json:"ingest_time,omitempty"`
	EventType       string             `json:"event_type"`
	Source          model.DenialSource `json:"denial_source"`
	SourceChannel   string             `json:"source_channel,omitempty"`
	SourceRecordID  string             `json:"source_record_id,omitempty"`
	LogicalTaskID   string             `json:"logical_task_id,omitempty"`
	TaskID          string             `json:"task_id,omitempty"`
	Attempt         int                `json:"attempt,omitempty"`
	Principal       string             `json:"principal,omitempty"`
	Resource        string             `json:"resource,omitempty"`
	Operation       string             `json:"operation,omitempty"`
	Verdict         string             `json:"verdict,omitempty"`
	ReasonCode      string             `json:"reason_code,omitempty"`
	LeaseID         string             `json:"lease_id,omitempty"`
	AppliedRevision int                `json:"applied_revision,omitempty"`
	PolicyVersion   string             `json:"policy_version,omitempty"`
	ParserVersion   string             `json:"parser_version,omitempty"`
	Backend         string             `json:"backend,omitempty"`
	ContractVersion string             `json:"contract_version,omitempty"`
	Enforcement     string             `json:"enforcement,omitempty"`
	Detection       string             `json:"detection,omitempty"`
	Guarantee       string             `json:"guarantee,omitempty"`
	AckedAt         string             `json:"acked_at,omitempty"`
	Payload         map[string]any     `json:"payload,omitempty"`
}

// AuditSink 宿主独立审计通道（append-only；实现方不得依赖 Git reflog）。
// Record 同步持久化：失败必须返回错误由调用方 fail-closed（不得静默吞掉）。
type AuditSink interface {
	Record(rec AuditRecord) error
}

// AsyncAuditSink 可选异步队列接口（用于 OS/工具层非关键审计事件：
// 有界队列、队列满/写失败必须计入丢弃/健康告警，不静默）。
type AsyncAuditSink interface {
	Enqueue(rec AuditRecord) error
}

// MemoryAuditSink 内存审计表（单测/本批占位；独立持久化见 AuditStore）。
type MemoryAuditSink struct {
	mu     sync.Mutex
	seq    uint64
	events []AuditRecord
}

// NewMemoryAuditSink 构造内存审计表。
func NewMemoryAuditSink() *MemoryAuditSink {
	return &MemoryAuditSink{}
}

// Record 追加一条记录（补齐 Seq/Timestamp/EventID/Source 规范化并做脱敏）。
func (m *MemoryAuditSink) Record(rec AuditRecord) error {
	if m == nil {
		return fmt.Errorf("sandbox: nil audit sink")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	rec = RedactAuditRecord(rec)
	rec.Seq = m.seq
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if rec.IngestTime == "" {
		rec.IngestTime = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if rec.EventID == "" {
		rec.EventID = fmt.Sprintf("mem-audit-%d", rec.Seq)
	}
	rec.Source = model.NormalizeDenialSource(rec.Source)
	// 深拷贝 Payload，避免调用方后续修改污染审计记录。
	if rec.Payload != nil {
		if b, err := json.Marshal(rec.Payload); err == nil {
			var cp map[string]any
			if json.Unmarshal(b, &cp) == nil {
				rec.Payload = cp
			}
		}
	}
	m.events = append(m.events, rec)
	return nil
}

// Events 返回审计记录副本。
func (m *MemoryAuditSink) Events() []AuditRecord {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditRecord, len(m.events))
	copy(out, m.events)
	return out
}

// Count 返回记录数。
func (m *MemoryAuditSink) Count() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.events)
}

var _ AuditSink = (*MemoryAuditSink)(nil)
