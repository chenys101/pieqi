package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAttemptFields_JSONAndOmitEmpty(t *testing.T) {
	plain, _ := json.Marshal(&Task{ID: "t1"})
	if strings.Contains(string(plain), "attempt_base_ref") || strings.Contains(string(plain), "superseded_by_task_id") {
		t.Fatalf("default task must omit attempt formalization fields: %s", plain)
	}
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	task := &Task{
		ID: "t2", LogicalTaskID: "lt-1", Attempt: 2,
		AttemptBaseRef: &AttemptBaseRef{
			BaseRef: "feature/20261216/abcd1234", Commit: "abc123",
			SourceTaskID: "t1", SourceAttempt: 1, NodeID: "N1",
			NodeStatus: TaskFailed, NodeCompleted: false, CapturedAt: now,
		},
		SupersededByTaskID:    "t3",
		AttemptIdempotencyKey: "key-1",
		Events:                []TaskEvent{{Seq: 1, LogicalTaskID: "lt-1", Attempt: 2, Type: EventText, Text: "hi"}},
	}
	b, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	for _, want := range []string{
		`"logical_task_id":"lt-1"`, `"attempt":2`,
		`"attempt_base_ref":{"base_ref":"feature/20261216/abcd1234","commit":"abc123"`,
		`"source_task_id":"t1"`, `"node_status":"failed"`,
		`"superseded_by_task_id":"t3"`, `"attempt_idempotency_key":"key-1"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("JSON missing %s: %s", want, body)
		}
	}
	var back Task
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.AttemptBaseRef == nil || back.AttemptBaseRef.Commit != "abc123" || back.AttemptBaseRef.SourceTaskID != "t1" {
		t.Fatalf("AttemptBaseRef round-trip failed: %+v", back.AttemptBaseRef)
	}
	if len(back.Events) != 1 || back.Events[0].LogicalTaskID != "lt-1" || back.Events[0].Attempt != 2 {
		t.Fatalf("event identity round-trip failed: %+v", back.Events)
	}
}
