package sqlite

import (
	"testing"

	"pieqi/internal/store"
)

func TestSandboxLeaseSharedRoundTripAndMigration(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	rows := []store.SandboxLeaseRow{{
		LeaseID: "lease:t1:1:write:C:/proj", LogicalTaskID: "t1", TaskID: "t1", Attempt: 1,
		Principal: "attempt:t1:1", Resource: "path:C:/proj", Operation: "write",
		PolicyVersion: "v5", TTLSeconds: 60, Revision: 1, AppliedRevision: 1,
		State: "active", Backend: "srt-win", ContractVersion: "1",
		CreatedAt: "2026-12-25T00:00:00Z", UpdatedAt: "2026-12-25T00:00:00Z", Shared: true,
	}}
	if err := db.SaveSandboxLeases(rows, 1); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, rev, err := db.ListSandboxLeases()
	if err != nil || rev != 1 || len(got) != 1 {
		t.Fatalf("list: rows=%d rev=%d err=%v", len(got), rev, err)
	}
	if !got[0].Shared {
		t.Fatalf("shared flag lost after round trip: %+v", got[0])
	}
	// 模拟旧库（无 shared 列）：删表按旧 schema 重建，再 Open 应补列且可读写。
	if _, err := db.db.Exec(`DROP TABLE sandbox_leases`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	if _, err := db.db.Exec(`CREATE TABLE sandbox_leases (
  lease_id TEXT PRIMARY KEY, logical_task_id TEXT NOT NULL, task_id TEXT NOT NULL,
  attempt INTEGER NOT NULL DEFAULT 1, principal TEXT NOT NULL, resource TEXT NOT NULL,
  operation TEXT NOT NULL, policy_version TEXT NOT NULL, ttl_seconds INTEGER NOT NULL,
  max_uses INTEGER NOT NULL DEFAULT 0, used_count INTEGER NOT NULL DEFAULT 0,
  revision INTEGER NOT NULL, applied_revision INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL, backend TEXT NOT NULL, contract_version TEXT NOT NULL,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL, expires_at TEXT
)`); err != nil {
		t.Fatalf("create old schema: %v", err)
	}
	_ = db.Close()
	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen with old schema: %v", err)
	}
	defer db2.Close()
	if err := db2.SaveSandboxLeases(rows, 2); err != nil {
		t.Fatalf("save after migration: %v", err)
	}
	got2, rev2, err := db2.ListSandboxLeases()
	if err != nil || rev2 != 2 || len(got2) != 1 || !got2[0].Shared {
		t.Fatalf("list after migration: rows=%+v rev=%d err=%v", got2, rev2, err)
	}
}
