package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/model"
)

func writeSecretDir(t *testing.T, base, name string) string {
	t.Helper()
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSecretDenyManager_SyncHolderAndHolderMatches(t *testing.T) {
	base := t.TempDir()
	dirA := writeSecretDir(t, base, "a")
	dirB := writeSecretDir(t, base, "b")
	backend := NewFakeACLBackend()
	mgr := NewSecretDenyManager(backend)
	holder := "task:t-sync:1"
	specA := DenySpec{Path: dirA, DenyRead: true, DenyWrite: true, Reason: "a"}
	specB := DenySpec{Path: dirB, DenyWrite: true, Reason: "b"}

	if !mgr.HolderMatches(holder) {
		t.Fatal("holder with no targets must match empty specs")
	}
	if _, err := mgr.SyncHolder(holder, specA); err != nil {
		t.Fatalf("SyncHolder A: %v", err)
	}
	if !mgr.HolderMatches(holder, specA) {
		t.Fatalf("holder does not match applied spec A: %+v", mgr.Snapshot())
	}
	if mgr.HolderMatches(holder) {
		t.Fatal("HolderMatches(empty) must reject holder that still owns deny targets")
	}
	if mgr.HolderMatches(holder, specB) {
		t.Fatal("HolderMatches(B) must reject holder with A only")
	}

	// Shrink/replace A -> B: prune A (revoke backend deny when last holder leaves) + add B.
	if _, err := mgr.SyncHolder(holder, specB); err != nil {
		t.Fatalf("SyncHolder B: %v", err)
	}
	if !mgr.HolderMatches(holder, specB) {
		t.Fatalf("holder does not match spec B after sync: %+v", mgr.Snapshot())
	}
	if mgr.HolderMatches(holder, specA) || mgr.HolderMatches(holder) {
		t.Fatal("stale spec A still matched after shrink")
	}
	snap := mgr.Snapshot()
	if len(snap) != 1 || snap[0].Path != dirB {
		t.Fatalf("snapshot after shrink=%+v want only %s", snap, dirB)
	}
	if len(backend.Entries()) != 1 || backend.Entries()[0].Path != dirB {
		t.Fatalf("backend deny entries after shrink=%+v want only %s", backend.Entries(), dirB)
	}

	// Empty specs releases holder and removes last target/backend ACE.
	if _, err := mgr.SyncHolder(holder); err != nil {
		t.Fatalf("SyncHolder empty: %v", err)
	}
	if len(mgr.Snapshot()) != 0 || len(backend.Entries()) != 0 {
		t.Fatalf("empty sync left targets: snap=%+v entries=%+v", mgr.Snapshot(), backend.Entries())
	}
	if !mgr.HolderMatches(holder) {
		t.Fatal("holder with no targets should match empty specs after release")
	}

	// Backend prune failure is fail-closed and keeps previous holder state.
	if _, err := mgr.SyncHolder(holder, specA); err != nil {
		t.Fatalf("resync A: %v", err)
	}
	entriesBefore := append([]ACLEntry(nil), backend.Entries()...)
	snapBefore := mgr.Snapshot()
	backend.SetFailure(func(op, principal, path string) error {
		if op == ACLOpRevokeDenyWrite {
			return errors.New("revoke deny-write failed")
		}
		return nil
	})
	if _, err := mgr.SyncHolder(holder); err == nil {
		t.Fatal("SyncHolder empty must fail when backend prune fails")
	}
	backend.SetFailure(nil)
	if !mgr.HolderMatches(holder, specA) {
		t.Fatalf("failed sync changed holder state: %+v entries=%+v", mgr.Snapshot(), backend.Entries())
	}
	if !sameACLEntries(entriesBefore, backend.Entries()) {
		t.Fatalf("failed sync did not roll back backend entries: before=%+v after=%+v", entriesBefore, backend.Entries())
	}
	if len(snapBefore) != len(mgr.Snapshot()) || snapBefore[0].Path != mgr.Snapshot()[0].Path || snapBefore[0].DenyRead != mgr.Snapshot()[0].DenyRead || snapBefore[0].DenyWrite != mgr.Snapshot()[0].DenyWrite {
		t.Fatalf("failed sync changed snapshot: before=%+v after=%+v", snapBefore, mgr.Snapshot())
	}

	// 多 holder 共享同一 target：一个 holder 清空不得撤销其他 holder 仍持有的 backend deny。
	holder2 := "task:t-sync:2"
	if _, err := mgr.SyncHolder(holder2, specA); err != nil {
		t.Fatalf("second holder sync A: %v", err)
	}
	if _, err := mgr.SyncHolder(holder); err != nil {
		t.Fatalf("first holder sync empty with second sharing: %v", err)
	}
	if mgr.HolderMatches(holder, specA) || !mgr.HolderMatches(holder2, specA) {
		t.Fatalf("multi-holder convergence wrong: %+v", mgr.Snapshot())
	}
	if !sameACLEntries(entriesBefore, backend.Entries()) {
		t.Fatalf("shared target backend deny dropped while second holder active: before=%+v after=%+v", entriesBefore, backend.Entries())
	}
	if _, err := mgr.SyncHolder(holder2); err != nil {
		t.Fatalf("second holder sync empty: %v", err)
	}
	if len(mgr.Snapshot()) != 0 || len(backend.Entries()) != 0 {
		t.Fatalf("last holder release left state: snap=%+v entries=%+v", mgr.Snapshot(), backend.Entries())
	}
}

func sameACLEntries(a, b []ACLEntry) bool {
	// FakeACLBackend.Entries 按历史 order 遍历，撤销后重授同一 ACE 可能重复列出同一
	// 逻辑键；这里按 Key 去重比较实际生效 ACE 集合。
	set := func(in []ACLEntry) map[string]ACLEntry {
		m := make(map[string]ACLEntry, len(in))
		for _, e := range in {
			m[e.Key()] = e
		}
		return m
	}
	ma, mb := set(a), set(b)
	if len(ma) != len(mb) {
		return false
	}
	for k, ea := range ma {
		if eb, ok := mb[k]; !ok || ea != eb {
			return false
		}
	}
	return true
}

func TestLeaseApplyService_IsPlanMaterializedAndSecretSpecSync(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	secretA := writeSecretDir(t, base, "sa")
	secretB := writeSecretDir(t, base, "sb")
	specA := DenySpec{Path: secretA, DenyRead: true, Reason: "a"}
	specB := DenySpec{Path: secretB, DenyWrite: true, Reason: "b"}
	task := planTestTask("t-mat-reuse", 1, work)
	plan, specs, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return []DenySpec{specA}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	if err := reg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	backend := NewFakeACLBackend()
	secrets := NewSecretDenyManager(backend)
	svc := NewLeaseApplyService(mgr, backend)
	svc.Secrets = secrets
	svc.Attempts = reg
	holder := SecretHolder(task.ID, 1)

	if _, err := svc.MaterializePlanWithSecrets(plan, map[string][]DenySpec{holder: specs}); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	existing := mgr.Plan()
	if !svc.IsPlanMaterialized(existing) {
		t.Fatal("IsPlanMaterialized false right after materialize")
	}
	badID := existing
	badID.Grants = append([]LeaseGrant(nil), existing.Grants...)
	badID.Grants[0].LeaseID = "lease:other"
	if svc.IsPlanMaterialized(badID) {
		t.Fatal("IsPlanMaterialized must reject changed grant")
	}
	badRev := existing
	badRev.Revision++
	if svc.IsPlanMaterialized(badRev) {
		t.Fatal("IsPlanMaterialized must reject revision mismatch")
	}
	if svc.IsPlanMaterialized(LeasePlan{}) {
		t.Fatal("IsPlanMaterialized must reject empty plan")
	}

	// ApplyPlanWithSecrets(existing) must add new spec B and prune stale A.
	if _, err := svc.ApplyPlanWithSecrets(existing, map[string][]DenySpec{holder: {specB}}); err != nil {
		t.Fatalf("ApplyPlanWithSecrets B: %v", err)
	}
	if !secrets.HolderMatches(holder, specB) || secrets.HolderMatches(holder, specA) {
		t.Fatalf("spec change not converged: %+v", secrets.Snapshot())
	}
	if snap := secrets.Snapshot(); len(snap) != 1 || snap[0].Path != secretB {
		t.Fatalf("snapshot after spec sync=%+v want only %s", snap, secretB)
	}
	// Empty specs must release stale holder/targets (not fast-path as no-op).
	if _, err := svc.ApplyPlanWithSecrets(mgr.Plan(), map[string][]DenySpec{holder: nil}); err != nil {
		t.Fatalf("ApplyPlanWithSecrets empty: %v", err)
	}
	if !secrets.HolderMatches(holder) || len(secrets.Snapshot()) != 0 {
		t.Fatalf("empty specs did not release holder: %+v", secrets.Snapshot())
	}
	// Plan still materialized; only secrets changed.
	if !svc.IsPlanMaterialized(mgr.Plan()) {
		t.Fatal("plan materialization lost after secret spec sync")
	}
	// RevokeTask invalidates fast path.
	if _, err := svc.RevokeTask(task.ID, 1); err != nil {
		t.Fatalf("RevokeTask: %v", err)
	}
	if svc.IsPlanMaterialized(mgr.Plan()) || svc.IsPlanMaterialized(existing) {
		t.Fatal("IsPlanMaterialized must be false after lease revocation")
	}
}
