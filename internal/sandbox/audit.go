package sandbox

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"pieqi/internal/model"
)

// 宿主独立审计记录接口（M2-6b / M2-12 预留）。
//
// 不依赖 Git reflog；持久化到 sandbox_audit_events 留 M2-12b，本批提供接口与内存表。
// 拒绝/检测来源固定为 tool_best_effort（best_effort 检测，永不升级为权威 OS 事件）。

// AuditRecord 一条追加写审计记录（字段对齐 M0-0 §9.2 的子集）。
type AuditRecord struct {
	Seq           uint64             `json:"seq,omitempty"`
	EventID       string             `json:"event_id,omitempty"`
	Timestamp     string             `json:"ts"`
	EventType     string             `json:"event_type"`
	Source        model.DenialSource `json:"denial_source"`
	LogicalTaskID string             `json:"logical_task_id,omitempty"`
	TaskID        string             `json:"task_id,omitempty"`
	Attempt       int                `json:"attempt,omitempty"`
	Principal     string             `json:"principal,omitempty"`
	Verdict       string             `json:"verdict,omitempty"`
	ReasonCode    string             `json:"reason_code,omitempty"`
	PolicyVersion string             `json:"policy_version,omitempty"`
	Enforcement   string             `json:"enforcement,omitempty"`
	Detection     string             `json:"detection,omitempty"`
	Guarantee     string             `json:"guarantee,omitempty"`
	Payload       map[string]any     `json:"payload,omitempty"`
}

// AuditSink 宿主独立审计通道（append-only；实现方不得依赖 Git reflog）。
type AuditSink interface {
	Record(rec AuditRecord) error
}

// MemoryAuditSink 内存审计表（单测/本批占位；独立持久化留 M2-12）。
type MemoryAuditSink struct {
	mu     sync.Mutex
	seq    uint64
	events []AuditRecord
}

// NewMemoryAuditSink 构造内存审计表。
func NewMemoryAuditSink() *MemoryAuditSink {
	return &MemoryAuditSink{}
}

// Record 追加一条记录（补齐 Seq/Timestamp/EventID/Source 规范化）。
func (m *MemoryAuditSink) Record(rec AuditRecord) error {
	if m == nil {
		return fmt.Errorf("sandbox: nil audit sink")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	rec.Seq = m.seq
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().Format(time.RFC3339Nano)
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
