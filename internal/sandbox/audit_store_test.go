package sandbox

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/model"
)

func openTestAuditStore(t *testing.T, opts AuditStoreOptions) *AuditStore {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	s, err := OpenAuditStore(opts)
	if err != nil {
		t.Fatalf("OpenAuditStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestAuditStore_OpenPragmasAndSingleWriterLock(t *testing.T) {
	dir := t.TempDir()
	s := openTestAuditStore(t, AuditStoreOptions{Dir: dir, BusyTimeout: 2 * time.Second})

	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode=%q, want wal", mode)
	}
	var syncMode int
	if err := s.db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatalf("synchronous: %v", err)
	}
	if syncMode != 2 {
		t.Fatalf("synchronous=%d, want 2 (FULL)", syncMode)
	}
	var busy int
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}
	if busy != 2000 {
		t.Fatalf("busy_timeout=%d, want 2000", busy)
	}

	// 单写者进程锁：同目录二次打开必须失败。
	if _, err := OpenAuditStore(AuditStoreOptions{Dir: dir}); !errors.Is(err, ErrAuditStoreLocked) {
		t.Fatalf("second open err=%v, want ErrAuditStoreLocked", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// 关闭后释放锁可重开（WAL/迁移幂等）。
	s2, err := OpenAuditStore(AuditStoreOptions{Dir: dir})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if err := migrateAuditSchema(s2.db); err != nil {
		t.Fatalf("idempotent migrate: %v", err)
	}
}

func TestAuditStore_MigrationFromFrozenSchemaIdempotent(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, AuditDBFileName)
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	frozen := `
CREATE TABLE sandbox_audit_events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  ts TEXT NOT NULL,
  logical_task_id TEXT,
  task_id TEXT,
  attempt INTEGER,
  principal TEXT,
  event_type TEXT NOT NULL,
  denial_source TEXT NOT NULL,
  resource_json TEXT,
  operation TEXT,
  verdict TEXT,
  reason_code TEXT,
  lease_id TEXT,
  applied_revision INTEGER,
  policy_version TEXT,
  parser_version TEXT,
  backend TEXT,
  contract_version TEXT,
  payload_json TEXT
);`
	if _, err := raw.Exec(frozen); err != nil {
		t.Fatalf("create frozen schema: %v", err)
	}
	oldTS := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if _, err := raw.Exec(`INSERT INTO sandbox_audit_events (event_id, ts, logical_task_id, task_id, attempt, principal, event_type, denial_source, payload_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"old-ev-1", oldTS, "lt-1", "t1", 1, "attempt:t1:1", "check", "policy", "{}"); err != nil {
		t.Fatalf("insert frozen row: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := OpenAuditStore(AuditStoreOptions{Dir: dir})
	if err != nil {
		t.Fatalf("open after frozen schema: %v", err)
	}
	defer s.Close()
	cols, err := auditTableColumns(s.db, "sandbox_audit_events")
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"event_time", "event_ts_ns", "ingest_time", "source_channel", "source_record_id", "acked_at"} {
		if _, ok := cols[col]; !ok {
			t.Fatalf("migrated schema missing column %q", col)
		}
	}
	if err := migrateAuditSchema(s.db); err != nil {
		t.Fatalf("repeat migrate: %v", err)
	}
	page, err := s.Query(AuditQuery{TaskID: "t1"})
	if err != nil {
		t.Fatalf("query old row: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].EventID != "old-ev-1" {
		t.Fatalf("old row not readable after migration: %+v", page.Events)
	}
	if _, err := s.Append(AuditRecord{EventType: "check", TaskID: "t1", Attempt: 1}); err != nil {
		t.Fatalf("append after migration: %v", err)
	}
}

func TestAuditStore_AppendDedupeEventIDAndSourceNormalize(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})

	rec := AuditRecord{
		EventID: "ev-1", EventType: "check", Source: model.DenialSourceWindowsAudit,
		TaskID: "t1", Attempt: 1, SourceChannel: "Security", SourceRecordID: "4624:1",
		Payload: map[string]any{"verdict": "deny"},
	}
	first, err := s.Append(rec)
	if err != nil {
		t.Fatalf("append first: %v", err)
	}
	if first.Seq == 0 || first.EventID != "ev-1" {
		t.Fatalf("stored=%+v", first)
	}
	// 同 (channel, EventRecordID) 重放（event_id 不同）必须幂等返回既有行。
	replay := rec
	replay.EventID = "ev-replay"
	second, err := s.Append(replay)
	if err != nil {
		t.Fatalf("source dedupe replay should be nil: %v", err)
	}
	if second.Seq != first.Seq {
		t.Fatalf("source dedupe returned seq=%d want %d", second.Seq, first.Seq)
	}
	page, err := s.Query(AuditQuery{TaskID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 {
		t.Fatalf("dedupe count=%d, want 1", len(page.Events))
	}

	// event_id 唯一：重复 event_id 返回结构化错误。
	_, err = s.Append(AuditRecord{EventID: "ev-1", EventType: "check", TaskID: "t2"})
	if AuditErrorCode(err) != AuditCodeDuplicateEventID {
		t.Fatalf("duplicate event_id err=%v code=%q, want %s", err, AuditErrorCode(err), AuditCodeDuplicateEventID)
	}
	// 空 event_type 拒绝。
	if _, err := s.Append(AuditRecord{EventType: "  "}); AuditErrorCode(err) != AuditCodeInvalidRecord {
		t.Fatalf("empty event_type err=%v", err)
	}
	// 未知 source 保守归一为 tool_best_effort，不当作权威 OS。
	stored, err := s.Append(AuditRecord{EventType: "check", TaskID: "t3", Source: "bogus", Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Source != model.DenialSourceToolBestEffort || stored.Source.IsAuthoritativeOS() {
		t.Fatalf("normalized source=%q authoritative=%v", stored.Source, stored.Source.IsAuthoritativeOS())
	}
}

func TestAuditStore_QueryFiltersCursorAndAck(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})
	base := time.Now().UTC()
	for i := 0; i < 5; i++ {
		rec := AuditRecord{
			EventType:     AuditEventTypePermissionDecision,
			Source:        model.DenialSourcePolicy,
			TaskID:        "t1",
			LogicalTaskID: "lt1",
			Attempt:       1,
			Timestamp:     base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			Payload:       map[string]any{"decision": "auto", "tool_name": "Read"},
		}
		if i >= 3 {
			rec.TaskID = "t2"
			rec.EventType = AuditEventTypeToolDenial
			rec.Source = model.DenialSourceToolBestEffort
		}
		if _, err := s.Append(rec); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	// limit + cursor 分页。
	p1, err := s.Query(AuditQuery{TaskID: "t1", Attempt: 1, EventType: AuditEventTypePermissionDecision, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(p1.Events) != 2 || !p1.HasMore || p1.NextCursor != int64(p1.Events[1].Seq) {
		t.Fatalf("page1=%+v", p1)
	}
	p2, err := s.Query(AuditQuery{TaskID: "t1", Attempt: 1, EventType: AuditEventTypePermissionDecision, AfterSeq: p1.NextCursor, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Events) != 1 || p2.HasMore {
		t.Fatalf("page2=%+v", p2)
	}
	if p2.Events[0].Seq <= p1.Events[1].Seq {
		t.Fatalf("cursor did not advance: p1=%d p2=%d", p1.Events[1].Seq, p2.Events[0].Seq)
	}
	// t2 过滤 + source 过滤。
	p3, err := s.Query(AuditQuery{TaskID: "t2", Source: model.DenialSourceToolBestEffort})
	if err != nil {
		t.Fatal(err)
	}
	if len(p3.Events) != 2 {
		t.Fatalf("t2 count=%d, want 2", len(p3.Events))
	}
	// ack / cursor / unacked。
	acked, err := s.Ack(int64(p1.Events[1].Seq))
	if err != nil || acked != 2 {
		t.Fatalf("ack n=%d err=%v, want 2", acked, err)
	}
	cur, err := s.Cursor()
	if err != nil || cur != int64(p1.Events[1].Seq) {
		t.Fatalf("cursor=%d err=%v", cur, err)
	}
	unacked, err := s.Query(AuditQuery{UnackedOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(unacked.Events) != 3 {
		t.Fatalf("unacked count=%d, want 3", len(unacked.Events))
	}
	again, err := s.Ack(int64(p1.Events[1].Seq))
	if err != nil || again != 0 {
		t.Fatalf("idempotent ack n=%d err=%v, want 0", again, err)
	}
}

func TestAuditStore_RetentionCleanupProtectsUnackedAndActive(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})
	now := time.Now().UTC()
	old := now.Add(-60 * 24 * time.Hour).Format(time.RFC3339Nano)
	recent := now.Add(-time.Hour).Format(time.RFC3339Nano)

	evA, err := s.Append(AuditRecord{EventType: "check", TaskID: "active", LogicalTaskID: "lt-active", Attempt: 1, Timestamp: old})
	if err != nil {
		t.Fatal(err)
	}
	evB, err := s.Append(AuditRecord{EventType: "check", TaskID: "inactive", LogicalTaskID: "lt-inactive", Attempt: 1, Timestamp: old})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ack(int64(evB.Seq)); err != nil {
		t.Fatalf("ack: %v", err)
	}
	// evC 在 Ack 之后追加，保持未 ack（old）。
	evC, err := s.Append(AuditRecord{EventType: "check", TaskID: "inactive", LogicalTaskID: "lt-inactive", Attempt: 1, Timestamp: old})
	if err != nil {
		t.Fatal(err)
	}
	evD, err := s.Append(AuditRecord{EventType: "check", TaskID: "inactive", LogicalTaskID: "lt-inactive", Attempt: 1, Timestamp: recent})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.Cleanup(AuditRetentionOptions{RetentionDays: 30, Now: now, ActiveTaskIDs: []string{"active"}})
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("deleted=%d, want 1 (only acked+inactive+old evB)", res.Deleted)
	}
	if res.RetainedUnacked < 1 || res.RetainedActive < 1 {
		t.Fatalf("retained counts=%+v", res)
	}
	all, err := s.Query(AuditQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, e := range all.Events {
		ids[e.EventID] = true
	}
	if !ids[evA.EventID] || !ids[evC.EventID] || !ids[evD.EventID] {
		t.Fatalf("protected events missing: want evA=%s evC=%s evD=%s, got ids=%v", evA.EventID, evC.EventID, evD.EventID, ids)
	}
	if ids[evB.EventID] {
		t.Fatalf("expired acked inactive evB=%s must be deleted", evB.EventID)
	}
	actions, err := s.Query(AuditQuery{EventType: AuditEventTypeRetentionCleanup})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions.Events) != 1 || actions.Events[0].EventID != res.ActionEventID {
		t.Fatalf("cleanup action audit missing: %+v res=%+v", actions.Events, res)
	}
	if actions.Events[0].Payload["audited_action"] != "retention_cleanup" {
		t.Fatalf("cleanup action payload=%+v", actions.Events[0].Payload)
	}

	// 重复清理幂等：不再删；动作继续留痕。
	res2, err := s.Cleanup(AuditRetentionOptions{RetentionDays: 30, Now: now, ActiveTaskIDs: []string{"active"}})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Deleted != 0 {
		t.Fatalf("repeat cleanup deleted=%d, want 0", res2.Deleted)
	}
	actions2, err := s.Query(AuditQuery{EventType: AuditEventTypeRetentionCleanup})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions2.Events) != 2 {
		t.Fatalf("cleanup action count=%d, want 2", len(actions2.Events))
	}
}

func TestAuditStore_ExportLeavesActionAuditAndRedacts(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})
	secret := "sk-exportSECRET1234567890"
	_, err := s.Append(AuditRecord{
		EventType: "check", TaskID: "t1", Attempt: 1,
		Payload: map[string]any{
			"tool_name": "Bash",
			"command":   "curl -H Authorization:Bearer " + secret + " https://example.com/x?token=abc",
			"stderr":    "AccessDenied:10013 " + secret,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Append(AuditRecord{EventType: "check", TaskID: "t2", Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	n, err := s.Export(AuditQuery{TaskID: "t1"}, &buf)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if n != 1 {
		t.Fatalf("exported=%d, want 1", n)
	}
	if strings.Contains(buf.String(), secret) || strings.Contains(buf.String(), "token=abc") {
		t.Fatalf("export leaked secret: %s", buf.String())
	}
	var rec AuditRecord
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("export jsonl invalid: %v", err)
	}
	if rec.Payload["command_sha256"] == nil || rec.Payload["stderr_sha256"] == nil {
		t.Fatalf("command/stderr not digest-only: %+v", rec.Payload)
	}
	if _, raw := rec.Payload["command"]; raw {
		t.Fatalf("raw command leaked in payload: %+v", rec.Payload)
	}
	actions, err := s.Query(AuditQuery{EventType: AuditEventTypeExport})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions.Events) != 1 || actions.Events[0].Payload["audited_action"] != "export" {
		t.Fatalf("export action audit=%+v", actions.Events)
	}
	if actions.Events[0].Payload["export_count"] != float64(1) {
		t.Fatalf("export_count=%v, want 1", actions.Events[0].Payload["export_count"])
	}
}

func TestAuditStore_WriteFailureAsyncDropAndHealth(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir(), QueueSize: 1})
	entered := make(chan struct{}, 1)
	block := make(chan struct{})
	var calls atomic.Int32
	s.writeHook = func(op string) error {
		if op != "append" {
			return nil
		}
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			<-block
		}
		return nil
	}
	rec := AuditRecord{EventType: AuditEventTypeToolDenial, TaskID: "t1", Attempt: 1}
	if err := s.Enqueue(rec); err != nil {
		t.Fatalf("enqueue first: %v", err)
	}
	<-entered
	if err := s.Enqueue(rec); err != nil {
		t.Fatalf("enqueue second: %v", err)
	}
	err := s.Enqueue(rec)
	if !errors.Is(err, ErrAuditQueueFull) {
		t.Fatalf("enqueue third err=%v, want ErrAuditQueueFull", err)
	}
	h := s.Health()
	if h.Dropped < 1 || !h.Degraded || h.QueueCap != 1 {
		t.Fatalf("health after drop=%+v", h)
	}
	close(block)
	deadline := time.Now().Add(2 * time.Second)
	for {
		page, qerr := s.Query(AuditQuery{EventType: AuditEventTypeToolDenial})
		if qerr == nil && len(page.Events) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued events not drained: page=%+v err=%v", page, qerr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 同步写失败：返回结构化错误 + 健康计数；错误/健康文本脱敏。
	s.writeHook = func(op string) error { return errors.New("disk full token=secret123") }
	_, err = s.Append(AuditRecord{EventType: "check", TaskID: "t9"})
	if AuditErrorCode(err) != AuditCodeWriteFailed {
		t.Fatalf("append err=%v, want %s", err, AuditCodeWriteFailed)
	}
	if strings.Contains(err.Error(), "secret123") {
		t.Fatalf("error leaked secret: %v", err)
	}
	h = s.Health()
	if h.WriteFailures < 1 || !h.Degraded || strings.Contains(h.LastError, "secret123") {
		t.Fatalf("health after write failure=%+v", h)
	}
}

func TestAuditStore_CrashReopenWALRecovery(t *testing.T) {
	dir := t.TempDir()
	s := openTestAuditStore(t, AuditStoreOptions{Dir: dir})
	for i := 0; i < 3; i++ {
		if _, err := s.Append(AuditRecord{EventType: "check", TaskID: "t1", Attempt: 1,
			Payload: map[string]any{"verdict": "deny"}}); err != nil {
			t.Fatal(err)
		}
	}
	// 复制在库文件打开的 WAL/SHM 状态到新目录，模拟崩溃后重开恢复（不做正常关闭 checkpoint）。
	crashDir := t.TempDir()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		src := filepath.Join(dir, AuditDBFileName+suffix)
		b, err := os.ReadFile(src)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatalf("read %s: %v", src, err)
		}
		if err := os.WriteFile(filepath.Join(crashDir, AuditDBFileName+suffix), b, 0o600); err != nil {
			t.Fatalf("write copy: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close original: %v", err)
	}
	s2, err := OpenAuditStore(AuditStoreOptions{Dir: crashDir})
	if err != nil {
		t.Fatalf("reopen crash copy: %v", err)
	}
	defer s2.Close()
	page, err := s2.Query(AuditQuery{TaskID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 3 {
		t.Fatalf("recovered events=%d, want 3", len(page.Events))
	}
	// 原目录正常重开也应读到全部已提交事件。
	s3, err := OpenAuditStore(AuditStoreOptions{Dir: dir})
	if err != nil {
		t.Fatalf("reopen original: %v", err)
	}
	defer s3.Close()
	page3, err := s3.Query(AuditQuery{TaskID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page3.Events) != 3 {
		t.Fatalf("reopened original events=%d, want 3", len(page3.Events))
	}
}

func TestAuditStore_CorruptDBAndClosedFailStructured(t *testing.T) {
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, AuditDBFileName), []byte("not a sqlite database file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := OpenAuditStore(AuditStoreOptions{Dir: badDir}); err == nil {
		_ = st.Close()
		t.Fatal("corrupt DB must fail open")
	} else if AuditErrorCode(err) == "" {
		t.Fatalf("corrupt DB err not structured: %v", err)
	}

	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := s.Append(AuditRecord{EventType: "check"}); AuditErrorCode(err) != AuditCodeStoreClosed {
		t.Fatalf("append after close err=%v, want %s", err, AuditCodeStoreClosed)
	}
	if _, err := s.Query(AuditQuery{}); AuditErrorCode(err) != AuditCodeStoreClosed {
		t.Fatalf("query after close err=%v", err)
	}
	if err := s.Enqueue(AuditRecord{EventType: "check"}); AuditErrorCode(err) != AuditCodeStoreClosed {
		t.Fatalf("enqueue after close err=%v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close must be idempotent: %v", err)
	}
}

func TestAuditStore_FaultInjectionOnWriteAndCleanup(t *testing.T) {
	s := openTestAuditStore(t, AuditStoreOptions{Dir: t.TempDir()})
	s.writeHook = func(op string) error {
		if op == "cleanup" {
			return errors.New("disk full")
		}
		return nil
	}
	if _, err := s.Cleanup(AuditRetentionOptions{RetentionDays: 30, Now: time.Now()}); AuditErrorCode(err) != AuditCodeCleanupFailed {
		t.Fatalf("cleanup fault err=%v, want %s", err, AuditCodeCleanupFailed)
	}
	s.writeHook = func(op string) error {
		if op == "append" {
			return errors.New("lock timeout")
		}
		return nil
	}
	if _, err := s.Append(AuditRecord{EventType: "check"}); AuditErrorCode(err) != AuditCodeWriteFailed {
		t.Fatalf("append fault err=%v, want %s", err, AuditCodeWriteFailed)
	}
	if err := s.Checkpoint(); err != nil {
		t.Fatalf("checkpoint should still work: %v", err)
	}
}
