package installer

import (
	"sync"
	"time"
)

// AuditEvent is one sanitized installer audit record.
type AuditEvent struct {
	Time    time.Time `json:"time"`
	Action  string    `json:"action"`
	Outcome string    `json:"outcome"`
	Code    string    `json:"code,omitempty"`
	Version string    `json:"version,omitempty"`
	Detail  string    `json:"detail,omitempty"`
}

// AuditSink receives installer audit events. Implementations must never be
// given unsanitized credentials; Engine sanitizes Detail before calling.
type AuditSink interface {
	Record(event AuditEvent) error
}

// MemoryAuditSink is an in-memory audit sink for tests.
type MemoryAuditSink struct {
	mu     sync.Mutex
	events []AuditEvent
}

func (s *MemoryAuditSink) Record(event AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	event.Detail = SanitizeText(event.Detail)
	s.events = append(s.events, event)
	return nil
}

// Events returns a copy of recorded events.
func (s *MemoryAuditSink) Events() []AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AuditEvent(nil), s.events...)
}

func (e *Engine) audit(action, outcome, code, version, detail string) {
	if e == nil || e.auditSink == nil {
		return
	}
	_ = e.auditSink.Record(AuditEvent{
		Time:    e.now(),
		Action:  action,
		Outcome: outcome,
		Code:    code,
		Version: version,
		Detail:  SanitizeText(detail),
	})
}
