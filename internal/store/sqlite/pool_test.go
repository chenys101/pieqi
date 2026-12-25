package sqlite

import (
	"testing"

	"pieqi/internal/store"
)

func TestSandboxPoolRepo_RoundTripAndCAS(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	row := store.SandboxPoolLeaseRow{
		LeaseID: "lease-1", State: "building", PoolKey: `{"project_path":"D:\\repo","agent":"codebuddy"}`,
		OwnerKind: "pool", OwnerID: "pool", ProjectPath: `D:\repo`, WorktreePath: `D:\repo`,
		PrivateRoot: `C:\data\private\lease-1`, Generation: 1, Attempt: 1,
		CreatedAt: "2026-12-25T08:00:00Z", UpdatedAt: "2026-12-25T08:00:00Z",
	}
	if err := db.InsertSandboxPoolLease(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := db.InsertSandboxPoolLease(row); err == nil {
		t.Fatal("duplicate lease id must error")
	}
	rows, err := db.ListSandboxPoolLeases()
	if err != nil || len(rows) != 1 {
		t.Fatalf("list rows=%d err=%v", len(rows), err)
	}
	if rows[0].LeaseID != "lease-1" || rows[0].Generation != 1 || rows[0].State != "building" {
		t.Fatalf("row = %+v", rows[0])
	}

	next := row
	next.State = "ready"
	next.Generation = 2
	next.ExpiresAt = "2026-12-25T08:10:00Z"
	ok, err := db.UpdateSandboxPoolLeaseCAS(next, "building", 1)
	if err != nil || !ok {
		t.Fatalf("cas building/1: ok=%v err=%v", ok, err)
	}
	// 状态或 generation 任一不匹配都必须拒绝。
	if ok, err := db.UpdateSandboxPoolLeaseCAS(next, "building", 1); err != nil || ok {
		t.Fatalf("stale state cas: ok=%v err=%v, want false", ok, err)
	}
	if ok, err := db.UpdateSandboxPoolLeaseCAS(next, "ready", 1); err != nil || ok {
		t.Fatalf("stale generation cas: ok=%v err=%v, want false", ok, err)
	}
	rows, err = db.ListSandboxPoolLeases()
	if err != nil || len(rows) != 1 || rows[0].State != "ready" || rows[0].Generation != 2 || rows[0].ExpiresAt == "" {
		t.Fatalf("after cas rows=%+v err=%v", rows, err)
	}

	// 重开库保留行。
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	rows, err = db2.ListSandboxPoolLeases()
	if err != nil || len(rows) != 1 || rows[0].LeaseID != "lease-1" || rows[0].State != "ready" {
		t.Fatalf("reopen rows=%+v err=%v", rows, err)
	}
	if err := db2.DeleteSandboxPoolLease("lease-1"); err != nil {
		t.Fatal(err)
	}
	rows, err = db2.ListSandboxPoolLeases()
	if err != nil || len(rows) != 0 {
		t.Fatalf("after delete rows=%+v err=%v", rows, err)
	}
}
