package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

const (
	// AuditEventTypeDoctorCheck is the M2-12-compatible event type for doctor results.
	AuditEventTypeDoctorCheck = "doctor_check"
	// AuditOperationDoctor is the audit operation label.
	AuditOperationDoctor = "doctor"
	// AuditSourceChannelDoctor is the source channel for dedup/export tooling.
	AuditSourceChannelDoctor = "sandboxd_doctor"
)

// AuditSummary mirrors report summary counts (no raw text).
type AuditSummary struct {
	Total          int `json:"total"`
	Passed         int `json:"passed"`
	Failed         int `json:"failed"`
	Skipped        int `json:"skipped"`
	RequiredTotal  int `json:"required_total"`
	RequiredFailed int `json:"required_failed"`
}

// AuditCheck is the sanitized per-check audit entry (no evidence/raw text).
type AuditCheck struct {
	Name         string                `json:"name"`
	Category     string                `json:"category,omitempty"`
	Kind         string                `json:"kind"`
	Required     bool                  `json:"required"`
	BestEffort   bool                  `json:"best_effort,omitempty"`
	Status       string                `json:"status"`
	ReasonCode   string                `json:"reason_code,omitempty"`
	DenialSource contract.DenialSource `json:"denial_source,omitempty"`
	DurationMS   int64                 `json:"duration_ms"`
	Samples      []SampleSummary       `json:"samples,omitempty"`
}

// AuditWarning is a bounded listener warning summary for audit.
type AuditWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Listener string `json:"listener,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Port     int    `json:"port,omitempty"`
}

// AuditPayload holds the structured doctor fields (checked_at, versions,
// sample summary). It never carries raw file contents, env values, or tokens.
type AuditPayload struct {
	DoctorVersion   string         `json:"doctor_version"`
	ContractVersion int            `json:"contract_version"`
	BackendVersion  string         `json:"backend_version,omitempty"`
	CheckedAt       string         `json:"checked_at"`
	Health          string         `json:"health"`
	Cached          bool           `json:"cached"`
	Force           bool           `json:"force,omitempty"`
	Canceled        bool           `json:"canceled,omitempty"`
	DurationMS      int64          `json:"duration_ms"`
	Summary         AuditSummary   `json:"summary"`
	Checks          []AuditCheck   `json:"checks,omitempty"`
	Warnings        []AuditWarning `json:"warnings,omitempty"`
}

// AuditRecord aligns with the M2-12 sandbox_audit_events row fields and
// DenialSource enum. It is append-only by convention, not tamper-proof.
type AuditRecord struct {
	Seq             uint64                `json:"seq,omitempty"`
	EventID         string                `json:"event_id"`
	TS              string                `json:"ts"`
	CheckedAt       string                `json:"checked_at"`
	EventType       string                `json:"event_type"`
	DenialSource    contract.DenialSource `json:"denial_source"`
	Verdict         string                `json:"verdict"`
	ReasonCode      string                `json:"reason_code,omitempty"`
	Operation       string                `json:"operation"`
	Backend         string                `json:"backend,omitempty"`
	ContractVersion string                `json:"contract_version"`
	PolicyVersion   string                `json:"policy_version,omitempty"`
	SourceChannel   string                `json:"source_channel,omitempty"`
	Payload         AuditPayload          `json:"payload"`
}

// ValidateAuditRecord checks timestamp/version/source invariants.
func ValidateAuditRecord(rec AuditRecord) error {
	if rec.EventID == "" {
		return errors.New("doctor audit: event_id is required")
	}
	if _, err := time.Parse(time.RFC3339Nano, rec.TS); err != nil {
		return fmt.Errorf("doctor audit: ts must be RFC3339Nano: %w", err)
	}
	if _, err := time.Parse(time.RFC3339Nano, rec.CheckedAt); err != nil {
		return fmt.Errorf("doctor audit: checked_at must be RFC3339Nano: %w", err)
	}
	if rec.EventType != AuditEventTypeDoctorCheck {
		return fmt.Errorf("doctor audit: unexpected event_type %q", rec.EventType)
	}
	if werr := contract.ValidateDenialSource(rec.DenialSource); werr != nil {
		return fmt.Errorf("doctor audit: %s", werr.Message)
	}
	if rec.Payload.DoctorVersion == "" || rec.Payload.ContractVersion <= 0 || rec.Payload.CheckedAt == "" {
		return errors.New("doctor audit: payload versions/checked_at required")
	}
	for _, c := range rec.Payload.Checks {
		if c.DenialSource != "" {
			if werr := contract.ValidateDenialSource(c.DenialSource); werr != nil {
				return fmt.Errorf("doctor audit: check %q: %s", c.Name, werr.Message)
			}
			if c.Kind == KindACLDeny && c.DenialSource.IsAuthoritativeOS() {
				return fmt.Errorf("doctor audit: check %q acl_denial must not be authoritative OS", c.Name)
			}
		}
	}
	return nil
}

// AuditSink receives doctor audit records. Main/repo integration can adapt
// internal/sandbox.AuditStore to this interface later.
type AuditSink interface {
	WriteAudit(ctx context.Context, rec AuditRecord) error
}

// MemoryAuditSink is an in-memory AuditSink (tests and diagnostics).
type MemoryAuditSink struct {
	mu      sync.Mutex
	records []AuditRecord
	err     error
}

// NewMemoryAuditSink returns an empty memory audit sink.
func NewMemoryAuditSink() *MemoryAuditSink { return &MemoryAuditSink{} }

// SetErr injects a write error (nil clears).
func (m *MemoryAuditSink) SetErr(err error) { m.mu.Lock(); m.err = err; m.mu.Unlock() }

// WriteAudit assigns a monotonic seq and stores a deep copy.
func (m *MemoryAuditSink) WriteAudit(ctx context.Context, rec AuditRecord) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if err := ValidateAuditRecord(rec); err != nil {
		return err
	}
	cp, err := cloneAuditRecord(rec)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	cp.Seq = uint64(len(m.records) + 1)
	m.records = append(m.records, cp)
	return nil
}

// Records returns copies of stored records.
func (m *MemoryAuditSink) Records() []AuditRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditRecord, 0, len(m.records))
	for _, r := range m.records {
		cp, err := cloneAuditRecord(r)
		if err != nil {
			cp = r
		}
		out = append(out, cp)
	}
	return out
}

func cloneAuditRecord(rec AuditRecord) (AuditRecord, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return AuditRecord{}, err
	}
	var out AuditRecord
	if err := json.Unmarshal(b, &out); err != nil {
		return AuditRecord{}, err
	}
	return out, nil
}

// FileAuditSink appends JSONL audit records to a private file (structural
// record only; not tamper-proof, no lock across processes).
type FileAuditSink struct {
	Path string
	mu   sync.Mutex
	seq  uint64
}

// NewFileAuditSink returns a JSONL file audit sink.
func NewFileAuditSink(path string) *FileAuditSink { return &FileAuditSink{Path: path} }

// WriteAudit validates and appends one JSON line.
func (f *FileAuditSink) WriteAudit(ctx context.Context, rec AuditRecord) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if err := ValidateAuditRecord(rec); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if rec.Seq == 0 {
		f.seq++
		rec.Seq = f.seq
	} else if rec.Seq > f.seq {
		f.seq = rec.Seq
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	fh, err := os.OpenFile(f.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	if _, err := fh.Write(append(line, '\n')); err != nil {
		return err
	}
	return fh.Sync()
}
