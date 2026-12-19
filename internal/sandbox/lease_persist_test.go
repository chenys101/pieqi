package sandbox

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/store"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

type memLeaseRepo struct {
	mu       sync.Mutex
	rows     []store.SandboxLeaseRow
	revision uint64
	failSave error
	failList error
}

func (r *memLeaseRepo) ListSandboxLeases() ([]store.SandboxLeaseRow, uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failList != nil {
		return nil, 0, r.failList
	}
	rows := append([]store.SandboxLeaseRow(nil), r.rows...)
	return rows, r.revision, nil
}

func (r *memLeaseRepo) SaveSandboxLeases(rows []store.SandboxLeaseRow, revision uint64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failSave != nil {
		return r.failSave
	}
	r.rows = append([]store.SandboxLeaseRow(nil), rows...)
	r.revision = revision
	return nil
}

func persistTestGrant(id, logical, task string, attempt int, root string) LeaseGrant {
	return LeaseGrant{
		LeaseID: id, LogicalTaskID: logical, TaskID: task, Attempt: attempt,
		Principal: AttemptPrincipal(task, attempt),
		Resource:  Resource{Kind: "path", Value: root},
		Operation: OperationWrite, TTL: time.Minute, PolicyVersion: model.SandboxPolicyVersion,
	}
}

func TestPersistentLeaseManager_PersistReloadAndHandshakeAlignment(t *testing.T) {
	repo := &memLeaseRepo{}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	m, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts := NewAttemptRegistry()
	m.SetAttemptRegistry(attempts)
	if err := attempts.Activate(NewAttemptIdentity("lt1", "t1", 1)); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	g := persistTestGrant("l1", "lt1", "t1", 1, work)
	rev, err := m.Grant(g)
	if err != nil || rev != 1 {
		t.Fatalf("grant rev=%d err=%v", rev, err)
	}
	rows, savedRev, err := repo.ListSandboxLeases()
	if err != nil || savedRev != 1 || len(rows) != 1 {
		t.Fatalf("repo rows=%d rev=%d err=%v", len(rows), savedRev, err)
	}
	if rows[0].State != string(LeaseActive) || rows[0].TTLSeconds != 60 ||
		rows[0].ContractVersion != "1" || rows[0].Backend != "srt-win" {
		t.Fatalf("row persisted wrong: %+v", rows[0])
	}

	m2, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if m2.CurrentRevision() != 1 {
		t.Fatalf("reloaded revision=%d want 1", m2.CurrentRevision())
	}
	if plan := m2.Plan(); plan.Revision != 1 || len(plan.Grants) != 1 || plan.Grants[0].LeaseID != "l1" {
		t.Fatalf("reloaded plan=%+v", plan)
	}
	if err := m2.ValidateApplied(1); err != nil {
		t.Fatalf("validate applied: %v", err)
	}
	check := m2.CheckLease(LeaseCheckRequest{
		LogicalTaskID: "lt1", TaskID: "t1", Attempt: 1, Principal: AttemptPrincipal("t1", 1),
		Resource: g.Resource, Operation: OperationWrite, Now: now,
	})
	if !check.Allowed || check.Verdict != InLease {
		t.Fatalf("check after reload=%+v", check)
	}

	cplan, err := m2.ContractPlan()
	if err != nil {
		t.Fatalf("ContractPlan: %v", err)
	}
	if cplan.Revision != 1 || len(cplan.Grants) != 1 || cplan.Grants[0].TTLSeconds != 60 {
		t.Fatalf("contract plan=%+v", cplan)
	}
	if werr := contract.ValidateLeasePlan(cplan); werr != nil {
		t.Fatalf("contract validate: %+v", werr)
	}
	digest, err := contract.PlanDigest(cplan)
	if err != nil {
		t.Fatal(err)
	}
	state, werr := contract.ApplyLeasePlanState(
		contract.AppliedLeasePlanState{Revision: 1, Digest: digest},
		contract.ApplyLeasePlanRequest{RequestID: "hs-1", Plan: cplan, ExpectedAppliedRevision: 1})
	if werr != nil || state.Revision != 1 || state.Digest != digest {
		t.Fatalf("handshake state=%+v err=%+v", state, werr)
	}

	// 亚秒 TTL 与 M5-1 wire ttl_seconds 不兼容：fail-closed 且不推进 revision。
	badTTL := persistTestGrant("l-sub", "lt1", "t1", 1, work)
	badTTL.TTL = 1500 * time.Millisecond
	if _, err := m2.Grant(badTTL); err == nil {
		t.Fatal("subsecond TTL must fail closed")
	}
	if m2.CurrentRevision() != 1 {
		t.Fatalf("revision changed on failed grant: %d", m2.CurrentRevision())
	}

	// 持久化写失败：内存回滚、revision 不变、repo 不变。
	repo.failSave = errors.New("disk full")
	g2 := persistTestGrant("l2", "lt1", "t1", 1, work)
	g2.LeaseID = "l2"
	if _, err := m2.Grant(g2); err == nil || LeaseStoreErrorCode(err) != LeaseStoreCodePersistFailed {
		t.Fatalf("persist failure err=%v code=%q", err, LeaseStoreErrorCode(err))
	}
	if m2.CurrentRevision() != 1 || len(m2.Plan().Grants) != 1 {
		t.Fatalf("state not rolled back: rev=%d plan=%+v", m2.CurrentRevision(), m2.Plan())
	}
	repo.failSave = nil

	if _, err := m2.Revoke("l1"); err != nil {
		t.Fatal(err)
	}
	m3, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := m3.LeaseStatusOf("l1"); !ok || st.State != LeaseRevoked {
		t.Fatalf("revoked state not persisted: %+v ok=%v", st, ok)
	}
	if len(m3.Plan().Grants) != 0 || m3.CurrentRevision() != 2 {
		t.Fatalf("plan after reload=%+v rev=%d", m3.Plan(), m3.CurrentRevision())
	}
}

func TestPersistentLeaseManager_StartupReconcileReclaimsOrphansKeepsActive(t *testing.T) {
	repo := &memLeaseRepo{}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	m, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts := NewAttemptRegistry()
	m.SetAttemptRegistry(attempts)
	for _, id := range []AttemptIdentity{NewAttemptIdentity("t1", "t1", 1), NewAttemptIdentity("t9", "t9", 1)} {
		if err := attempts.Activate(id); err != nil {
			t.Fatal(err)
		}
	}
	work1, work9 := t.TempDir(), t.TempDir()
	if _, err := m.Grant(persistTestGrant("l1", "t1", "t1", 1, work1)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Grant(persistTestGrant("l9", "t9", "t9", 1, work9)); err != nil {
		t.Fatal(err)
	}
	backend := NewFakeACLBackend()
	for _, p := range []string{"attempt:t1:1", "attempt:t9:1", "host:admin"} {
		if err := backend.GrantWrite(p, work1); err != nil {
			t.Fatal(err)
		}
	}
	revBefore := m.CurrentRevision()

	// 模拟重启：重新加载持久化租约，用新的 AttemptRegistry/Reaper 对账。
	m2, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	attempts2 := NewAttemptRegistry()
	m2.SetAttemptRegistry(attempts2)
	reaper2 := NewReaper(backend, m2)
	reaper2.Attempts = attempts2
	report, err := ReconcileLeasesOnStartup(context.Background(), m2, attempts2, reaper2, []ActiveAttempt{{TaskID: "t1", Attempt: 1}})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if report.Loaded != 2 || len(report.OrphanLeases) != 1 || report.OrphanLeases[0] != "l9" {
		t.Fatalf("report=%+v", report)
	}
	if !backend.HasPrincipal("attempt:t1:1") || backend.HasPrincipal("attempt:t9:1") || !backend.HasPrincipal("host:admin") {
		t.Fatalf("reaper touched wrong principals: %v", backend.Entries())
	}
	if st, ok := m2.LeaseStatusOf("l9"); !ok || st.State != LeaseOrphan {
		t.Fatalf("l9 state=%+v ok=%v", st, ok)
	}
	if st, ok := m2.LeaseStatusOf("l1"); !ok || st.State != LeaseActive {
		t.Fatalf("active l1 harmed: %+v ok=%v", st, ok)
	}
	if m2.CurrentRevision() <= revBefore {
		t.Fatalf("orphan mark must bump revision: before=%d after=%d", revBefore, m2.CurrentRevision())
	}
	if !attempts2.IsActive(NewAttemptIdentity("t1", "t1", 1)) {
		t.Fatal("active attempt must stay active")
	}
	if attempts2.IsActive(NewAttemptIdentity("t9", "t9", 1)) || !attempts2.Known(NewAttemptIdentity("t9", "t9", 1)) {
		t.Fatal("orphan attempt must be retired/known")
	}
	roots := attempts2.RootsOf(NewAttemptIdentity("t1", "t1", 1))
	if len(roots) == 0 {
		t.Fatal("active attempt root not reconstructed")
	}

	// 重启后持久化状态保持；重复对账幂等且不误伤活跃。
	m3, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := m3.LeaseStatusOf("l9"); st.State != LeaseOrphan {
		t.Fatalf("orphan not persisted: %+v", st)
	}
	attempts3 := NewAttemptRegistry()
	m3.SetAttemptRegistry(attempts3)
	reaper3 := NewReaper(backend, m3)
	reaper3.Attempts = attempts3
	report2, err := ReconcileLeasesOnStartup(context.Background(), m3, attempts3, reaper3, []ActiveAttempt{{TaskID: "t1", Attempt: 1}})
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if len(report2.OrphanLeases) != 0 || report2.Reclaimed.Count != 0 {
		t.Fatalf("repeat reconcile not idempotent: %+v", report2)
	}
	if !backend.HasPrincipal("attempt:t1:1") || !backend.HasPrincipal("host:admin") {
		t.Fatal("repeat reconcile harmed active/non-attempt principal")
	}

	// 取消上下文 fail-closed。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReconcileLeasesOnStartup(ctx, m3, attempts3, reaper3, nil); err == nil {
		t.Fatal("canceled reconcile must fail")
	}
}
