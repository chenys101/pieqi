package sandbox

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"pieqi/internal/model"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type g3cFailSink struct {
	err error
}

func (s g3cFailSink) Record(rec AuditRecord) error { return s.err }

type g3cQueueFullSink struct {
	g3cFailSink
}

func (s g3cQueueFullSink) Enqueue(rec AuditRecord) error { return ErrAuditQueueFull }

func TestG3CCoverage_DisabledProducesNoAudit(t *testing.T) {
	sink := NewMemoryAuditSink()
	rec, err := NewG3CCoverageAuditRecord(G3CCoverageInput{Status: G3CCoverageStatusSkipped, SkipReason: "audit_disabled"})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	if rec.EventType != AuditEventTypeG3CCoverage {
		t.Fatalf("event_type=%q", rec.EventType)
	}
	recorder := NewG3CCoverageRecorder(false, sink, zap.NewNop())
	if recorder.Enabled() {
		t.Fatal("disabled recorder must report Enabled=false")
	}
	if got, recorded := recorder.Record(G3CCoverageInput{Status: G3CCoverageStatusCovered, SampleCount: 1, CoveredCount: 1}); recorded || got.EventType != "" {
		t.Fatalf("disabled recorder must not emit: rec=%+v recorded=%v", got, recorded)
	}
	if sink.Count() != 0 {
		t.Fatalf("default/disabled g3c must not write extra audit, count=%d", sink.Count())
	}
	h := recorder.Health()
	if h.Enabled || h.Attempts != 0 || h.Recorded != 0 || h.Failures != 0 || h.Degraded {
		t.Fatalf("disabled health=%+v", h)
	}
	var nilRec *G3CCoverageRecorder
	if _, recorded := nilRec.Record(G3CCoverageInput{Status: G3CCoverageStatusCovered}); recorded {
		t.Fatal("nil recorder must be no-op")
	}
	if nilRec.Health().Enabled {
		t.Fatal("nil recorder health should be zero")
	}
}

func TestG3CCoverage_RecordSemanticsAndRedaction(t *testing.T) {
	secretPath := "C:\\Users\\alice\\secret\\vault\\file.txt"
	rec, err := NewG3CCoverageAuditRecord(G3CCoverageInput{
		TaskID: "t1", LogicalTaskID: "lt1", Attempt: 2,
		Status: G3CCoverageStatusCovered, Probe: "handle_open_4656_failure",
		AuditPolicy: "Object Access", AuditSubcategory: "File System",
		SampleCount: 5, CoveredCount: 4, PolicyEnabled: true, SaclConfigured: true,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if rec.EventType != AuditEventTypeG3CCoverage || rec.Source != model.DenialSourcePolicy {
		t.Fatalf("type/source=%q/%q", rec.EventType, rec.Source)
	}
	if rec.Source.IsAuthoritativeOS() {
		t.Fatal("g3c coverage record must never be authoritative OS source")
	}
	if rec.Principal != "attempt:t1:2" || rec.LogicalTaskID != "lt1" || rec.Attempt != 2 {
		t.Fatalf("identity fields wrong: %+v", rec)
	}
	if rec.Operation != "g3c_coverage" || rec.Verdict != "observe" || rec.ReasonCode != "g3c_coverage_covered" {
		t.Fatalf("operation/verdict/reason=%q/%q/%q", rec.Operation, rec.Verdict, rec.ReasonCode)
	}
	if rec.ParserVersion != G3CCoverageVersion || rec.Timestamp == "" {
		t.Fatalf("version/ts missing: %+v", rec)
	}
	payload := rec.Payload
	want := map[string]any{
		"g3c_coverage_version":  G3CCoverageVersion,
		"g3c_status":            "covered",
		"g3c_event_id":          G3CAuditEventID4656,
		"g3c_result":            "failure",
		"g3c_sample_count":      5,
		"g3c_covered_count":     4,
		"g3c_policy_enabled":    true,
		"g3c_sacl_configured":   true,
		"g3c_authoritative_os":  false,
		"g3c_audit_policy":      "Object Access",
		"g3c_audit_subcategory": "File System",
	}
	for k, v := range want {
		if payload[k] != v {
			t.Fatalf("payload[%s]=%#v want %#v (payload=%+v)", k, payload[k], v, payload)
		}
	}
	if !strings.Contains(payloadString(payload, "g3c_note"), "not an OS denial event") {
		t.Fatalf("note missing boundary: %+v", payload)
	}
	if rec.Resource != "" {
		t.Fatalf("g3c coverage must not store resource path, got %q", rec.Resource)
	}
	redacted, err := NewG3CCoverageAuditRecord(G3CCoverageInput{
		Status:           G3CCoverageStatusNotCovered,
		Probe:            secretPath,
		SkipReason:       "raw_event=4656 SubjectUserName=alice ObjectName=" + secretPath + " token=sk-G3CSECRET1234567890",
		AuditSubcategory: secretPath,
	})
	if err != nil {
		t.Fatalf("build redacted: %v", err)
	}
	b, _ := json.Marshal(redacted)
	js := string(b)
	for _, leak := range []string{"alice", "vault", "file.txt", "sk-G3CSECRET1234567890", "windows_wfp_audit", `"denial_source":"windows_audit"`, `"denial_source":"network_proxy"`} {
		if strings.Contains(js, leak) {
			t.Fatalf("g3c record leaked forbidden/plaintext %q: %s", leak, js)
		}
	}
	if !strings.HasPrefix(payloadString(redacted.Payload, "g3c_probe"), "sha256:") {
		t.Fatalf("path-like probe should be digested: %+v", redacted.Payload)
	}
	if !strings.HasPrefix(payloadString(redacted.Payload, "g3c_audit_subcategory"), "sha256:") {
		t.Fatalf("path-like subcategory should be digested: %+v", redacted.Payload)
	}
	if !strings.HasPrefix(payloadString(redacted.Payload, "g3c_skip_reason"), "sha256:") {
		t.Fatalf("path-like skip reason should be digested: %+v", redacted.Payload)
	}
	for _, in := range []G3CCoverageInput{
		{Status: "bogus"},
		{Status: G3CCoverageStatusCovered, SampleCount: 2, CoveredCount: 3},
		{Status: G3CCoverageStatusCovered, SampleCount: -1},
	} {
		if _, err := NewG3CCoverageAuditRecord(in); err == nil || AuditErrorCode(err) != AuditCodeInvalidRecord {
			t.Fatalf("invalid input %+v err=%v code=%q", in, err, AuditErrorCode(err))
		}
	}
}

func TestG3CCoverage_PersistQueryAndStats(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})
	inputs := []G3CCoverageInput{
		{TaskID: "t1", Attempt: 1, Status: G3CCoverageStatusCovered, SampleCount: 3, CoveredCount: 2, PolicyEnabled: true, SaclConfigured: true},
		{TaskID: "t1", Attempt: 1, Status: G3CCoverageStatusNotCovered, SampleCount: 2, CoveredCount: 0, PolicyEnabled: true},
		{TaskID: "t1", Attempt: 1, Status: G3CCoverageStatusSkipped, SkipReason: "not_elevated"},
		{TaskID: "t2", Attempt: 1, Status: G3CCoverageStatusError, SkipReason: "audit_write_unavailable"},
	}
	for _, in := range inputs {
		rec, err := NewG3CCoverageAuditRecord(in)
		if err != nil {
			t.Fatalf("build %+v: %v", in, err)
		}
		if _, err := s.Append(rec); err != nil {
			t.Fatalf("append %+v: %v", in, err)
		}
	}
	if _, err := s.Append(AuditRecord{EventType: AuditEventTypeCheck, Source: model.DenialSourcePolicy, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Query(AuditQuery{TaskID: "t1", EventType: AuditEventTypeG3CCoverage})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 3 {
		t.Fatalf("query g3c events=%d, want 3", len(page.Events))
	}
	stats, err := s.G3CCoverageStats("")
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total != 4 || stats.Covered != 1 || stats.NotCovered != 1 || stats.Skipped != 1 || stats.Error != 1 {
		t.Fatalf("stats=%+v", stats)
	}
	if stats.SampleCount != 5 || stats.CoveredSampleCount != 2 || stats.LastTimestamp == "" {
		t.Fatalf("sample stats=%+v", stats)
	}
	t1, err := s.G3CCoverageStats("t1")
	if err != nil {
		t.Fatal(err)
	}
	if t1.Total != 3 || t1.Covered != 1 || t1.Skipped != 1 {
		t.Fatalf("t1 stats=%+v", t1)
	}
	mem := []AuditRecord{
		{EventType: AuditEventTypeG3CCoverage, Timestamp: "2026-12-16T00:00:00Z", Payload: map[string]any{"g3c_status": "covered", "g3c_sample_count": 2, "g3c_covered_count": 2}},
		{EventType: AuditEventTypeCheck, Payload: map[string]any{"g3c_status": "covered"}},
	}
	ms := SummarizeG3CCoverage(mem)
	if ms.Total != 1 || ms.Covered != 1 || ms.SampleCount != 2 || ms.CoveredSampleCount != 2 {
		t.Fatalf("memory summarize=%+v", ms)
	}
}

func TestG3CCoverage_RecorderFailureNonBlockingHealth(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	secret := "sk-G3CFAILSECRET1234567890"
	sink := g3cFailSink{err: errors.New("write failed token=" + secret)}
	recorder := NewG3CCoverageRecorder(true, sink, zap.New(core))
	rec, recorded := recorder.Record(G3CCoverageInput{Status: G3CCoverageStatusCovered, SampleCount: 1, CoveredCount: 1})
	if recorded || rec.EventType != AuditEventTypeG3CCoverage {
		t.Fatalf("write failure should be non-blocking and return record: recorded=%v rec=%+v", recorded, rec)
	}
	h := recorder.Health()
	if !h.Enabled || !h.Degraded || h.Attempts != 1 || h.Recorded != 0 || h.Failures != 1 || h.LastError == "" || h.LastFailureAt == "" {
		t.Fatalf("health after failure=%+v", h)
	}
	if strings.Contains(h.LastError, secret) {
		t.Fatalf("health last_error leaked secret: %q", h.LastError)
	}
	if logs.Len() != 1 {
		t.Fatalf("expected one warn log, got %d", logs.Len())
	}
	if strings.Contains(logs.All()[0].Message, secret) {
		t.Fatalf("warn log leaked secret: %+v", logs.All()[0])
	}

	qrec := NewG3CCoverageRecorder(true, g3cQueueFullSink{}, zap.NewNop())
	if _, ok := qrec.Record(G3CCoverageInput{Status: G3CCoverageStatusCovered}); ok {
		t.Fatal("queue full should be reported as not recorded")
	}
	if qh := qrec.Health(); qh.Failures != 1 || !qh.Degraded {
		t.Fatalf("queue full health=%+v", qh)
	}

	nilSink := NewG3CCoverageRecorder(true, nil, zap.NewNop())
	if _, ok := nilSink.Record(G3CCoverageInput{Status: G3CCoverageStatusCovered}); ok {
		t.Fatal("nil sink must not report recorded")
	}
	if nh := nilSink.Health(); nh.Failures != 1 || !nh.Degraded || !strings.Contains(nh.LastError, "sink") {
		t.Fatalf("nil sink health=%+v", nh)
	}

	bad := NewG3CCoverageRecorder(true, NewMemoryAuditSink(), zap.NewNop())
	if _, ok := bad.Record(G3CCoverageInput{Status: "bogus"}); ok {
		t.Fatal("invalid input must not report recorded")
	}
	if bh := bad.Health(); bh.Failures != 1 || !bh.Degraded {
		t.Fatalf("invalid input health=%+v", bh)
	}

	goodSink := NewMemoryAuditSink()
	good := NewG3CCoverageRecorder(true, goodSink, zap.NewNop())
	if _, ok := good.Record(G3CCoverageInput{Status: G3CCoverageStatusCovered, SampleCount: 1, CoveredCount: 1}); !ok {
		t.Fatal("successful record should report recorded")
	}
	gh := good.Health()
	if gh.Attempts != 1 || gh.Recorded != 1 || gh.Failures != 0 || gh.Degraded {
		t.Fatalf("good health=%+v", gh)
	}
	if goodSink.Count() != 1 || goodSink.Events()[0].EventType != AuditEventTypeG3CCoverage {
		t.Fatalf("sink events=%+v", goodSink.Events())
	}
}
